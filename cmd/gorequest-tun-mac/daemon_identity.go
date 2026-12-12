//go:build darwin

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
)

// Keep the privileged binary independent of the desktop's packet stack.
// Unlike the sudo entry point, launchd has no desktop ancestor.
type daemonCaller struct {
	peer
	uid             uint32
	token           auditToken
	desktop, helper string
}

// audit_token_t is opaque. Let libbsm decode it, including the login
// identity, which need not match a process's current effective UID.
type auditToken struct{ Val [8]uint32 }

func (t auditToken) matches(pid int, uid uint32) bool {
	lib, err := purego.Dlopen("/usr/lib/libbsm.0.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return false
	}
	defer purego.Dlclose(lib)
	for _, field := range []struct {
		name string
		want uint32
	}{
		{"audit_token_to_pid", uint32(pid)},
		{"audit_token_to_auid", uid},
		{"audit_token_to_euid", uid},
		{"audit_token_to_ruid", uid},
	} {
		sym, err := purego.Dlsym(lib, field.name)
		if err != nil {
			return false
		}
		var value func(auditToken) uint32
		purego.RegisterFunc(&value, sym)
		if value(t) != field.want {
			return false
		}
	}
	return true
}

func sameApp(desktop, helper string) bool {
	if filepath.Clean(desktop) != desktop || !strings.HasPrefix(desktop, "/Applications/") {
		return false
	}
	contents := filepath.Dir(filepath.Dir(desktop))
	return filepath.Base(filepath.Dir(desktop)) == "MacOS" && filepath.Base(contents) == "Contents" &&
		strings.HasSuffix(filepath.Dir(contents), ".app") &&
		helper == filepath.Join(contents, "Resources", "gorequest-tun-mac")
}

func consoleCaller(uid uint32, proc *unix.KinfoProc, console uint32) bool {
	return uid != 0 && uid == console && proc.Eproc.Ucred.Uid == uid &&
		proc.Eproc.Pcred.P_ruid == uid && proc.Eproc.Pcred.P_svuid == uid
}

func daemonPeer(fd int) (daemonCaller, bool) {
	var zero daemonCaller
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil || cred.Uid == 0 {
		return zero, false
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil || pid <= 1 {
		return zero, false
	}
	var console unix.Stat_t
	proc, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(proc.Proc.P_pid) != pid || proc.Proc.P_starttime.Sec <= 0 ||
		unix.Stat("/dev/console", &console) != nil || !consoleCaller(cred.Uid, proc, console.Uid) {
		return zero, false
	}
	c := daemonCaller{peer: peer{pid, proc.Proc.P_starttime}, uid: cred.Uid}
	// proc_pidpath_audittoken binds the path lookup to the kernel's
	// process incarnation. Recheck the entire token across verification.
	get, err := purego.Dlsym(purego.RTLD_DEFAULT, "getsockopt")
	if err != nil {
		return zero, false
	}
	path, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_pidpath_audittoken")
	if err != nil {
		return zero, false
	}
	var getToken func(int32, int32, int32, *auditToken, *uint32) int32
	var getPath func(*auditToken, *byte, uint32) int32
	purego.RegisterFunc(&getToken, get)
	purego.RegisterFunc(&getPath, path)
	var buf [4096]byte
	size := uint32(32)
	if getToken(int32(fd), unix.SOL_LOCAL, unix.LOCAL_PEERTOKEN, &c.token, &size) != 0 || size != 32 ||
		!c.token.matches(pid, c.uid) || getPath(&c.token, &buf[0], uint32(len(buf))) <= 0 {
		return zero, false
	}
	c.desktop = unix.ByteSliceToString(buf[:])
	c.helper, err = os.Executable()
	local := c.helper == maclocal.Executable && strings.HasPrefix(c.desktop, "/Applications/") &&
		strings.HasSuffix(filepath.Dir(c.desktop), ".app/Contents/MacOS")
	if err != nil || (!local && !sameApp(c.desktop, c.helper)) {
		return zero, false
	}
	again, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	return c, err == nil && again == pid
}

func (c daemonCaller) signed(ctx context.Context) bool {
	for _, name := range []string{c.desktop, c.helper} {
		if real, err := filepath.EvalSymlinks(name); err != nil || real != name {
			return false
		}
	}
	if c.helper == maclocal.Executable {
		p, ok := maclocal.Installed()
		app := filepath.Dir(filepath.Dir(filepath.Dir(c.desktop)))
		return ok && p.UID == c.uid && p.Verify(ctx, c.pid, app, os.Getpid(), c.helper)
	}
	info, err := verifier(ctx, "--display", "--verbose=4", c.helper).CombinedOutput()
	team := signingTeam(string(info))
	if err != nil || team == "" {
		return false
	}
	// The displayed team is only a candidate. Require both live processes
	// and the installed bundle and helper to satisfy the same policy.
	verify := func(pid int, id, installed string) bool {
		req := `=anchor apple generic and identifier "` + id + `" and certificate leaf[subject.OU] = "` + team + `"`
		return verifier(ctx, "--verify", "--strict", "-R", req, strconv.Itoa(pid), installed).Run() == nil
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(c.desktop)))
	return verify(os.Getpid(), "local.gorequest.desktop.tun-mac", c.helper) &&
		verify(c.pid, "local.gorequest.desktop", app)
}
