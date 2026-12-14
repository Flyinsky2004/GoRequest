//go:build darwin

package capture

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
)

const macDaemonSocket = "/var/run/local.gorequest.desktop.tun-mac.sock"

// /var is the system symlink to /private/var. Only absence of the final
// socket in the protected directory permits the legacy path.
func macDaemonEndpoint(socket string) (*unix.Stat_t, error) {
	dir, err := filepath.EvalSymlinks("/var/run")
	if err != nil || dir != "/private/var/run" {
		return nil, ErrComponent
	}
	var st unix.Stat_t
	for _, parent := range []string{"/private", "/private/var", dir} {
		if unix.Lstat(parent, &st) != nil || !macDaemonDirOK(parent, st) {
			return nil, ErrComponent
		}
		if err := unix.Access(parent, unix.W_OK); err != unix.EACCES && err != unix.EROFS {
			return nil, ErrComponent
		}
	}
	err = unix.Lstat(socket, &st)
	if err == unix.ENOENT {
		return nil, nil
	}
	if err != nil || !macDaemonSocketOK(st) {
		return nil, ErrComponent
	}
	return &st, nil
}

func macDaemonDirOK(parent string, st unix.Stat_t) bool {
	// Darwin ships /private/var/run as root:daemon (gid 1), mode 0775.
	// Still reject a caller with write access, including via an ACL.
	return st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Uid == 0 && st.Mode&0002 == 0 &&
		(st.Mode&0020 == 0 || parent == "/private/var/run" && st.Gid == 1)
}

func macDaemonSocketOK(st unix.Stat_t) bool {
	return st.Uid == 0 && st.Mode == unix.S_IFSOCK|0666 && st.Nlink == 1
}

type macRootPeer struct {
	pid   int
	start unix.Timeval
	token [8]uint32
}

// LOCAL_PEERCRED identifies the listener. Wait for the accepted socket's
// first write before querying its last owner and token. Neither launchd's
// PID nor a PID supplied in a message authenticates the helper.
func macDaemonPeer(fd int, helper string) (macRootPeer, bool) {
	var zero macRootPeer
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil || cred.Uid != 0 {
		return zero, false
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil || pid <= 1 {
		return zero, false
	}
	proc, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(proc.Proc.P_pid) != pid || proc.Proc.P_starttime.Sec <= 0 ||
		proc.Eproc.Ppid != 1 || proc.Eproc.Ucred.Uid != 0 || proc.Eproc.Pcred.P_ruid != 0 {
		return zero, false
	}
	p := macRootPeer{pid: pid, start: proc.Proc.P_starttime}
	get, err := purego.Dlsym(purego.RTLD_DEFAULT, "getsockopt")
	if err != nil {
		return zero, false
	}
	path, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_pidpath_audittoken")
	if err != nil {
		return zero, false
	}
	var getToken func(int32, int32, int32, *[8]uint32, *uint32) int32
	var getPath func(*[8]uint32, *byte, uint32) int32
	purego.RegisterFunc(&getToken, get)
	purego.RegisterFunc(&getPath, path)
	var buf [4096]byte
	size := uint32(32)
	if getToken(int32(fd), unix.SOL_LOCAL, unix.LOCAL_PEERTOKEN, &p.token, &size) != 0 || size != 32 ||
		getPath(&p.token, &buf[0], uint32(len(buf))) <= 0 || unix.ByteSliceToString(buf[:]) != helper {
		return zero, false
	}
	again, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	return p, err == nil && again == pid
}

func macDaemonTeam(info string) string {
	for line := range strings.SplitSeq(info, "\n") {
		if team, ok := strings.CutPrefix(line, "TeamIdentifier="); ok {
			if len(team) == 10 && strings.Trim(team, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") == "" {
				return team
			}
			break
		}
	}
	return ""
}

func macSignedPair(ctx context.Context, exe string, pid int) bool {
	const codesign = "/usr/bin/codesign"
	info, err := macCommand(ctx, codesign, "--display", "--verbose=4", exe).CombinedOutput()
	team := macDaemonTeam(string(info))
	if err != nil || team == "" {
		return false
	}
	verify := func(pid int, id, installed string) bool {
		req := `=anchor apple generic and identifier "` + id + `" and certificate leaf[subject.OU] = "` + team + `"`
		return macCommand(ctx, codesign, "--verify", "--strict", "-R", req, strconv.Itoa(pid), installed).Run() == nil
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	return verify(os.Getpid(), "local.gorequest.desktop", app) &&
		verify(pid, "local.gorequest.desktop.tun-mac", macHelperPath(exe))
}

func macAuthorizeDaemon(ctx context.Context, target [4]byte, endpoint *unix.Stat_t, socket string) (int, macExit, error) {
	return macAuthorizeDaemonSpec(ctx, macAuthSpec{target: target}, endpoint, socket, nil)
}

func macAuthorizeDaemonWithSink(ctx context.Context, target [4]byte, endpoint *unix.Stat_t, socket string, sink *diagSink) (int, macExit, error) {
	return macAuthorizeDaemonSpec(ctx, macAuthSpec{target: target}, endpoint, socket, sink)
}

func macAuthorizeDaemonSpec(ctx context.Context, spec macAuthSpec, endpoint *unix.Stat_t, socket string, sink *diagSink) (int, macExit, error) {
	exe, err := os.Executable()
	helper := macHelperPath(exe)
	if socket == maclocal.Socket {
		helper = maclocal.Executable
	}
	if err != nil || !strings.HasPrefix(exe, "/Applications/") ||
		!strings.HasSuffix(filepath.Dir(exe), ".app/Contents/MacOS") {
		sink.recordOpenDetail("mac_daemon_app_path")
		return -1, macExit{}, ErrComponent
	}
	for _, name := range []string{exe, helper} {
		if real, err := filepath.EvalSymlinks(name); err != nil || real != name {
			sink.recordOpenDetail("mac_daemon_symlink")
			return -1, macExit{}, ErrComponent
		}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		sink.recordOpenDetail("mac_daemon_dial")
		return -1, macExit{}, ErrComponent
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok || conn.SetDeadline(deadline) != nil {
		sink.recordOpenDetail("mac_daemon_deadline")
		return -1, macExit{}, ErrComponent
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()
	stream := conn.(*net.UnixConn)
	raw, err := stream.SyscallConn()
	if err != nil {
		sink.recordOpenDetail("mac_daemon_syscall_conn")
		return -1, macExit{}, ErrComponent
	}

	var hello [20]byte
	n, right, err := macReadFrame(raw, hello[:])
	if right >= 0 {
		unix.Close(right)
		sink.recordOpenDetail("mac_daemon_hello_rights")
		return -1, macExit{}, ErrComponent
	}
	if err == ErrHelperTimeout {
		sink.recordOpenDetail("mac_daemon_hello_timeout")
		return -1, macExit{}, err
	}
	if err == nil && n == 1 && hello[0] == 70 {
		sink.recordOpenDetail("mac_daemon_hello_denied")
		return -1, macExit{}, ErrPermission
	}
	if err != nil || n != len(hello) || string(hello[:4]) != "GRD1" {
		if err == nil && n == 0 {
			sink.recordOpenDetail("mac_daemon_hello_eof")
		} else {
			sink.recordOpenDetail("mac_daemon_hello_invalid")
		}
		return -1, macExit{}, ErrComponent
	}
	peer := func() (macRootPeer, bool) {
		var p macRootPeer
		var ok bool
		err := raw.Control(func(fd uintptr) { p, ok = macDaemonPeer(int(fd), helper) })
		return p, err == nil && ok
	}
	root, ok := peer()
	if !ok {
		sink.recordOpenDetail("mac_daemon_peer_invalid")
		return -1, macExit{}, ErrComponent
	}
	if socket == maclocal.Socket {
		p, trusted := maclocal.Installed()
		app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
		if !trusted || p.UID != uint32(os.Getuid()) || !p.Verify(ctx, os.Getpid(), app, root.pid, helper) {
			sink.recordOpenDetail("mac_daemon_verify_local")
			return -1, macExit{}, ErrComponent
		}
	} else if !macSignedPair(ctx, exe, root.pid) {
		sink.recordOpenDetail("mac_daemon_verify_team")
		return -1, macExit{}, ErrComponent
	}
	after, err := macDaemonEndpoint(socket)
	live, ok := peer()
	if err != nil || after == nil || after.Dev != endpoint.Dev || after.Ino != endpoint.Ino || !ok || live != root {
		sink.recordOpenDetail("mac_daemon_endpoint_changed")
		return -1, macExit{}, ErrComponent
	}
	if err := ctx.Err(); err != nil {
		return -1, macExit{}, err
	}
	request := macDaemonRequestFrame(spec, [16]byte(hello[4:]))
	if n, err := stream.Write(request); err != nil || n != len(request) || stream.CloseWrite() != nil {
		sink.recordOpenDetail("mac_daemon_req_write")
		return -1, macExit{}, ErrDeviceUnavailable
	}
	var reply [10]byte // one byte beyond the largest valid reply (BPF, 9), require EOF
	n, right, err = macReadFrame(raw, reply[:])
	if err != nil {
		if err == ErrHelperTimeout {
			sink.recordOpenDetail("mac_daemon_reply_timeout")
		} else {
			sink.recordOpenDetail("mac_daemon_reply_read")
		}
		return -1, macExit{}, err
	}
	var fd int
	var exitInfo macExit
	if spec.passive {
		fd, err = macDecodeBPFReply(reply[:n], right, int(spec.passiveIndex))
	} else {
		fd, exitInfo, err = macDecodeReply(reply[:n], right)
	}
	if err != nil {
		if right < 0 && n == 1 && reply[0] >= 70 && reply[0] <= 73 {
			sink.recordOpenDetail(macHelperExitDetail("mac_daemon_reply", int(reply[0])))
		} else {
			sink.recordOpenDetail("mac_daemon_reply_invalid")
		}
	}
	return fd, exitInfo, err
}

func macDaemonRequest(target [4]byte, nonce [16]byte) [24]byte {
	var request [24]byte
	copy(request[:], "GRM1")
	copy(request[4:8], target[:])
	copy(request[8:], nonce[:])
	return request
}

func macSudoRequest(spec macAuthSpec) []byte {
	if !spec.allPublic {
		return append([]byte("GRM1"), spec.target[:]...)
	}
	var flags byte
	if spec.bypassSystemDNS {
		flags |= macFlagBypassDNS
	}
	req := make([]byte, 9)
	copy(req[:4], "GRM2")
	req[4] = flags
	copy(req[5:9], spec.upstream[:])
	return req
}

func macDaemonRequestFrame(spec macAuthSpec, nonce [16]byte) []byte {
	if spec.passive {
		frame := macBPFRequest(spec.passiveIndex, nonce)
		return frame[:]
	}
	if !spec.allPublic {
		frame := macDaemonRequest(spec.target, nonce)
		return frame[:]
	}
	base := macSudoRequest(spec)
	return append(base, nonce[:]...)
}

// Read through the Go poller so the deadline also covers fragmented
// messages. A right is only permitted with the first byte of a frame.
func macReadFrame(raw syscall.RawConn, dst []byte) (int, int, error) {
	total, right := 0, -1
	for total < len(dst) {
		n, fd := 0, -1
		var recvErr error
		err := raw.Read(func(control uintptr) bool {
			n, fd, recvErr = macRecvPart(int(control), dst[total:])
			return recvErr != unix.EAGAIN && recvErr != unix.EINTR
		})
		if err != nil || recvErr != nil || fd >= 0 && (total != 0 || n == 0) {
			if right >= 0 {
				unix.Close(right)
			}
			if fd >= 0 {
				unix.Close(fd)
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return 0, -1, ErrHelperTimeout
			}
			return 0, -1, ErrComponent
		}
		if n == 0 {
			break
		}
		if fd >= 0 {
			right = fd
		}
		total += n
	}
	return total, right, nil
}
