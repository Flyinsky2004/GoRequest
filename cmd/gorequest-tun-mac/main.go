//go:build darwin

// Command gorequest-tun-mac performs one authorized setup. No listener,
// configurable device name, packet handling or persistent state.
package main

import (
	"context"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Private exit codes shared with mac_helper.go. sudo itself can exit 1.
const (
	denied       = 70
	conflict     = 71
	unavailable  = 72
	incompatible = 73
)

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) != 1 || os.Geteuid() != 0 || os.Getuid() != 0 {
		return denied
	}
	// sudo supplies the invoking uid. An inherited stream socketpair
	// retains the credentials of its creator, not those of the exec'd tool.
	uid, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	if err != nil || uid == 0 {
		return denied
	}
	const control = 0
	typ, err := unix.GetsockoptInt(control, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || typ != unix.SOCK_STREAM {
		return denied
	}
	cred, err := unix.GetsockoptXucred(control, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil || cred.Uid != uint32(uid) {
		return denied
	}
	// The complete request and EOF must already be queued. Never wait
	// for an unprivileged client or accept a second transaction.
	if unix.SetNonblock(control, true) != nil {
		return unavailable
	}
	var req [9]byte
	n, err := io.ReadFull(os.Stdin, req[:])
	if err != io.ErrUnexpectedEOF || n != 8 {
		return incompatible
	}
	target, ok := parseTarget(req[:n])
	if !ok {
		return conflict
	}
	caller, ok := desktopPeer(control, uint32(uid))
	if !ok || !signedDesktop(caller.pid) {
		return denied
	}
	if live, ok := desktopPeer(control, uint32(uid)); !ok || live != caller {
		return denied
	}
	original, source, ok := originalRoute(target)
	if !ok {
		return conflict
	}
	fd, result := openTunnel(target, original, source)
	if result != 0 {
		return result
	}
	defer unix.Close(fd)
	if live, ok := desktopPeer(control, uint32(uid)); !ok || live != caller {
		return denied
	}

	// Only the desktop retains the utun socket. If either process dies
	// during handoff the remaining or queued reference is closed by XNU.
	reply := append([]byte{1, byte(original >> 8), byte(original)}, source[:]...)
	n, err = unix.SendmsgN(control, reply, unix.UnixRights(fd), nil, 0)
	if err != nil || n != len(reply) {
		return unavailable
	}
	return 0
}

type peer struct {
	pid   int
	start unix.Timeval
}

// The socket's writer must be the live app which launched us, either
// directly through exec or with sudo (and possibly its monitor) in between.
func desktopPeer(fd int, uid uint32) (peer, bool) {
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil || pid <= 1 {
		return peer{}, false
	}
	parent := os.Getppid()
	for range 3 {
		if parent <= 1 {
			break
		}
		proc, err := unix.SysctlKinfoProc("kern.proc.pid", parent)
		if err != nil || int(proc.Proc.P_pid) != parent {
			break
		}
		if parent == pid {
			return peer{pid, proc.Proc.P_starttime}, proc.Eproc.Ucred.Uid == uid
		}
		if proc.Eproc.Ucred.Uid != 0 {
			break
		}
		parent = int(proc.Eproc.Ppid)
	}
	return peer{}, false
}

func signingTeam(output string) string {
	for line := range strings.SplitSeq(output, "\n") {
		if team, ok := strings.CutPrefix(line, "TeamIdentifier="); ok {
			if len(team) != 10 || strings.Trim(team, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
				return ""
			}
			return team
		}
	}
	return ""
}

func signedDesktop(pid int) bool {
	self, err := os.Executable()
	if err != nil || !filepath.IsAbs(self) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	// Only the system verifier, never a client-selected program or path.
	// codesign treats a decimal operand as a live process for verification.
	verifier := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "/usr/bin/codesign", args...)
		cmd.Dir = "/"
		cmd.Env = []string{"LANG=C", "PATH=/usr/bin:/bin"}
		return cmd
	}
	info, err := verifier("--display", "--verbose=4", self).CombinedOutput()
	team := signingTeam(string(info))
	if err != nil || team == "" {
		return false
	}
	req := `=anchor apple generic and identifier "local.gorequest.desktop" and certificate leaf[subject.OU] = "` + team + `"`
	return verifier("--verify", "--strict", "-R", req, strconv.Itoa(pid)).Run() == nil
}

func parseTarget(req []byte) ([4]byte, bool) {
	if len(req) != 8 || string(req[:4]) != "GRM1" {
		return [4]byte{}, false
	}
	addr := [4]byte(req[4:])
	return addr, addr[0] != 0 && addr[0] < 240 && netip.AddrFrom4(addr).IsGlobalUnicast()
}
