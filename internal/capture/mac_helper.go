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
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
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

type macAuthSpec struct {
	allPublic       bool
	target          [4]byte
	upstream        [4]byte
	bypassSystemDNS bool
	// Passive requests the read-only BPF tap for the given interface index.
	// It is only served by the launchd daemon, never the sudo entry point.
	passive      bool
	passiveIndex uint32
}

const macFlagBypassDNS byte = 1 << 0

func macAuthorize(ctx context.Context, target [4]byte) (int, macExit, error) {
	return macAuthorizeSpec(ctx, macAuthSpec{target: target}, nil)
}

func macAuthorizeWithSink(ctx context.Context, target [4]byte, sink *diagSink) (int, macExit, error) {
	return macAuthorizeSpec(ctx, macAuthSpec{target: target}, sink)
}

func macAuthorizeSpec(ctx context.Context, spec macAuthSpec, sink *diagSink) (int, macExit, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		sink.recordOpenDetail("mac_auth_root_user")
		return -1, macExit{}, ErrPermission
	}
	exe, err := os.Executable()
	if err != nil {
		sink.recordOpenDetail("mac_auth_exe_path")
		return -1, macExit{}, ErrComponent
	}
	socket := macDaemonSocket
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if pair, ok := maclocal.Identify(ctx, app, macHelperPath(exe)); ok {
		installed, trusted := maclocal.Installed()
		if !trusted || pair != installed {
			sink.recordOpenDetail("mac_auth_local_uninstalled")
			return -1, macExit{}, ErrPermission
		}
		socket = maclocal.Socket
	}
	endpoint, err := macDaemonEndpoint(socket)
	if err != nil {
		sink.recordOpenDetail("mac_daemon_endpoint_err")
		return -1, macExit{}, err
	}
	if endpoint != nil {
		fd, route, err := macAuthorizeDaemonSpec(ctx, spec, endpoint, socket, sink)
		if ctx.Err() != nil {
			if fd >= 0 {
				unix.Close(fd)
			}
			if ctx.Err() == context.DeadlineExceeded {
				sink.recordOpenDetail("mac_daemon_timeout")
				return -1, macExit{}, ErrHelperTimeout
			}
			return -1, macExit{}, ctx.Err()
		}
		return fd, route, err
	}
	// Passive taps require the authorized launchd daemon. The one-shot sudo
	// helper has no BPF branch and must not be used as a fallback.
	if spec.passive {
		sink.recordOpenDetail("mac_passive_no_daemon")
		return -1, macExit{}, ErrPermission
	}
	// Only a missing endpoint permits the pre-provisioned sudo path.
	if socket == maclocal.Socket {
		sink.recordOpenDetail("mac_local_socket_missing")
		return -1, macExit{}, ErrPermission
	}
	path := macHelperPath(exe)
	if !macProtected(path) {
		sink.recordOpenDetail("mac_sudo_not_protected")
		return -1, macExit{}, ErrComponent
	}
	arch := "arm64"
	if runtime.GOARCH == "amd64" {
		arch = "x86_64"
	}
	const req = `=anchor apple generic and identifier "local.gorequest.desktop.tun-mac"`
	if macCommand(ctx, "/usr/bin/codesign", "--verify", "--strict", "--architecture", arch, "-R", req, path).Run() != nil {
		sink.recordOpenDetail("mac_sudo_codesign")
		return -1, macExit{}, ErrComponent
	}

	pair, err := macSocketPair()
	if err != nil {
		sink.recordOpenDetail("mac_sudo_socketpair")
		return -1, macExit{}, ErrDeviceUnavailable
	}
	defer unix.Close(pair[0])
	child := os.NewFile(uintptr(pair[1]), "tun-control")
	defer child.Close()
	request := macSudoRequest(spec)
	if n, err := unix.Write(pair[0], request); err != nil || n != len(request) || unix.Shutdown(pair[0], unix.SHUT_WR) != nil {
		sink.recordOpenDetail("mac_sudo_req_write")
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
			sink.recordOpenDetail(macHelperExitDetail("mac_sudo", exit.ExitCode()))
			return -1, macExit{}, macHelperError(exit.ExitCode())
		}
		sink.recordOpenDetail("mac_sudo_exec_err")
		return -1, macExit{}, ErrComponent
	}
	if ctx.Err() != nil {
		return -1, macExit{}, ctx.Err()
	}
	fd, exitInfo, err := macReceive(pair[0])
	if err != nil {
		sink.recordOpenDetail("mac_sudo_reply_err")
	}
	return fd, exitInfo, err
}

func macHelperExitDetail(prefix string, code int) string {
	switch code {
	case 1:
		return prefix + "_code_1"
	case 70:
		return prefix + "_code_70"
	case 71:
		return prefix + "_code_71"
	case 72:
		return prefix + "_code_72"
	case 73:
		return prefix + "_code_73"
	default:
		return prefix + "_code_other"
	}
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

// The one-shot process has exited and the entire reply must be queued.
func macReceive(control int) (int, macExit, error) {
	var reply [8]byte
	n, fd, err := macRecvPart(control, reply[:])
	if err != nil {
		return -1, macExit{}, ErrComponent
	}
	return macDecodeReply(reply[:n], fd)
}

// Never leave an installed descriptor exposed to fork, including on
// truncation or protocol errors. Collect all rights before checking count.
func macRecvPart(control int, dst []byte) (int, int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	var oob [65536]byte
	n, size, flags, _, err := unix.Recvmsg(control, dst, oob[:], unix.MSG_DONTWAIT)
	if err != nil && size == 0 {
		return 0, -1, err
	}
	if size == 0 && flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) == 0 {
		return n, -1, nil
	}
	var fds []int
	msgs, parseErr := unix.ParseSocketControlMessage(oob[:size])
	valid := err == nil && parseErr == nil && flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) == 0
	for _, msg := range msgs {
		// ParseUnixRights assumes an integral number of native int32s.
		if tail := len(msg.Data) % 4; tail != 0 {
			valid = false
			msg.Data = msg.Data[:len(msg.Data)-tail]
		}
		rights, _ := unix.ParseUnixRights(&msg)
		fds = append(fds, rights...)
	}
	if valid && len(msgs) == 1 && len(fds) == 1 && size == unix.CmsgSpace(4) {
		if _, err := unix.FcntlInt(uintptr(fds[0]), unix.F_SETFD, unix.FD_CLOEXEC); err == nil {
			return n, fds[0], nil
		}
	}
	for _, fd := range fds {
		unix.Close(fd)
	}
	return 0, -1, ErrComponent
}

func macDecodeReply(reply []byte, fd int) (int, macExit, error) {
	if fd < 0 {
		if len(reply) == 1 && reply[0] >= 70 && reply[0] <= 73 {
			return -1, macExit{}, macHelperError(int(reply[0]))
		}
		return -1, macExit{}, ErrComponent
	}
	// Check the kernel capability before changing shared file status flags.
	name, err := unix.GetsockoptString(fd, 2, 2) // SYSPROTO_CONTROL, UTUN_OPT_IFNAME
	if len(reply) != 7 || reply[0] != 1 || binary.BigEndian.Uint16(reply[1:3]) == 0 ||
		err != nil || !strings.HasPrefix(name, "utun") || unix.SetNonblock(fd, true) != nil {
		unix.Close(fd)
		return -1, macExit{}, ErrComponent
	}
	index := int(binary.BigEndian.Uint16(reply[1:3]))
	return fd, macExit{index, [4]byte(reply[3:7])}, nil
}
