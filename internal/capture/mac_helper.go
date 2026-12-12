//go:build darwin

package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func macHelperPath(executable string) string {
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable {
		return ""
	}
	dir := filepath.Dir(executable)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		dir = filepath.Join(filepath.Dir(dir), "Resources")
	}
	return filepath.Join(dir, "gorequest-tun-mac")
}

// Signature verification alone cannot protect a pathname reopened by sudo.
// Require an administrator-provisioned file and a protected path all the way
// to /. Never fall back to a sibling when the bundle resource fails checks.
func macProtected(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for p := path; ; p = filepath.Dir(p) {
		var st unix.Stat_t
		if unix.Lstat(p, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return false
		}
		if p == path {
			if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&06000 != 0 ||
				st.Mode&0111 == 0 || st.Nlink != 1 {
				return false
			}
		} else if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return false
		}
		// Also reject ACL-granted writes for the calling account.
		if err := unix.Access(p, unix.W_OK); err != unix.EACCES && err != unix.EROFS {
			return false
		}
		if p == "/" {
			return true
		}
	}
}

func macCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C"}
	return cmd
}

type macExit struct {
	index  int
	source [4]byte
}

func macAuthorize(ctx context.Context, target [4]byte) (int, macExit, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		return -1, macExit{}, ErrPermission
	}
	exe, err := os.Executable()
	path := macHelperPath(exe)
	if err != nil || !macProtected(path) {
		return -1, macExit{}, ErrComponent
	}
	arch := "arm64"
	if runtime.GOARCH == "amd64" {
		arch = "x86_64"
	}
	const req = `=anchor apple generic and identifier "local.gorequest.desktop.tun-mac"`
	if macCommand(ctx, "/usr/bin/codesign", "--verify", "--strict", "--architecture", arch, "-R", req, path).Run() != nil {
		return -1, macExit{}, ErrComponent
	}

	pair, err := macSocketPair()
	if err != nil {
		return -1, macExit{}, ErrDeviceUnavailable
	}
	defer unix.Close(pair[0])
	child := os.NewFile(uintptr(pair[1]), "tun-control")
	defer child.Close()
	request := append([]byte("GRM1"), target[:]...)
	if n, err := unix.Write(pair[0], request); err != nil || n != len(request) || unix.Shutdown(pair[0], unix.SHUT_WR) != nil {
		return -1, macExit{}, ErrDeviceUnavailable
	}
	// Only Start(ModeTUN) reaches this point. Request a fresh, noninteractive
	// policy decision for this absolute path with no helper arguments.
	// No cached password, askpass, shell, PATH search or credential input.
	cmd := macCommand(ctx, "/usr/bin/sudo", "-n", "-k", "--", path)
	cmd.Stdin = child
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return -1, macExit{}, macHelperError(exit.ExitCode())
		}
		return -1, macExit{}, ErrComponent
	}
	if ctx.Err() != nil {
		return -1, macExit{}, ctx.Err()
	}
	return macReceive(pair[0])
}

func macHelperError(code int) error {
	switch code {
	case 1, 70:
		return ErrPermission
	case 71:
		return ErrConflict
	case 72:
		return ErrDeviceUnavailable
	default:
		return ErrComponent
	}
}

func macSocketPair() ([2]int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return pair, err
	}
	for _, fd := range pair {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			unix.Close(pair[0])
			unix.Close(pair[1])
			return pair, err
		}
	}
	return pair, nil
}

// The one-shot process has exited. No blocking recv or fork window while
// installing CLOEXEC on the single new descriptor.
func macReceive(control int) (int, macExit, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	var reply [8]byte
	oob := make([]byte, unix.CmsgSpace(4))
	n, size, flags, _, err := unix.Recvmsg(control, reply[:], oob, unix.MSG_DONTWAIT)
	if err != nil {
		return -1, macExit{}, ErrComponent
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:size])
	if err != nil || len(msgs) != 1 || len(msgs[0].Data) != 4 {
		return -1, macExit{}, ErrComponent
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		return -1, macExit{}, ErrComponent
	}
	fd := fds[0]
	index := int(binary.BigEndian.Uint16(reply[1:3]))
	_, err = unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC)
	if err != nil || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || n != 7 ||
		reply[0] != 1 || index == 0 || unix.SetNonblock(fd, true) != nil {
		unix.Close(fd)
		return -1, macExit{}, ErrComponent
	}
	return fd, macExit{index, [4]byte(reply[3:7])}, nil
}
