//go:build darwin

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"os"
	"strings"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	"gorequest/internal/maclocal"
)

const daemonSocket = "/var/run/local.gorequest.desktop.tun-mac.sock"

// launch_activate_socket transfers both the malloc'ed array and the fds.
// Never bind, unlink or recreate the launchd-owned endpoint.
func activatedListener() int {
	activateSym, err := purego.Dlsym(purego.RTLD_DEFAULT, "launch_activate_socket")
	if err != nil {
		return -1
	}
	freeSym, err := purego.Dlsym(purego.RTLD_DEFAULT, "free")
	if err != nil {
		return -1
	}
	var activate func(string, **int32, *uintptr) int32
	var free func(*int32)
	purego.RegisterFunc(&activate, activateSym)
	purego.RegisterFunc(&free, freeSym)
	var fds *int32
	var count uintptr
	if activate("Listener", &fds, &count) != 0 || fds == nil {
		return -1
	}
	defer free(fds)
	if count != 1 {
		for _, fd := range unsafe.Slice(fds, count) {
			unix.Close(int(fd))
		}
		return -1
	}
	fd := int(*fds)
	if !validListener(fd) || !prepareControl(fd) {
		unix.Close(fd)
		return -1
	}
	return fd
}

func validListener(fd int) bool {
	path := daemonSocket
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if exe == maclocal.Executable {
		path = maclocal.Socket
	}
	// launchd may bind under a private name and rename the socket into
	// place. Check the published node independently of the kernel name.
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || st.Uid != 0 || st.Mode != unix.S_IFSOCK|0666 || st.Nlink != 1 {
		return false
	}
	return validLaunchSocket(fd, path)
}

func launchSocketName(name, published string) bool {
	if name == published {
		return true
	}
	const prefix = "/var/run/com.apple.launchd."
	token, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	token, ok = strings.CutSuffix(token, "/Listener")
	if !ok || token == "" {
		return false
	}
	for _, ch := range token {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9') {
			return false
		}
	}
	return true
}

// Only called for the single Listener descriptor obtained directly from
// launch_activate_socket. Never accept a path or fd supplied by a client.
func validLaunchSocket(fd int, published string) bool {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return false
	}
	sa, err := unix.Getsockname(fd)
	addr, ok := sa.(*unix.SockaddrUnix)
	if err != nil || !ok || !launchSocketName(addr.Name, published) {
		return false
	}
	typ, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || typ != unix.SOCK_STREAM {
		return false
	}
	listening, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err == unix.ENOPROTOOPT {
		// Darwin can define SO_ACCEPTCONN but reject getsockopt for AF_UNIX.
		// Exclude connected streams here. Only a successful Accept in
		// runDaemon can produce a control connection.
		_, err = unix.Getpeername(fd)
		return err == unix.ENOTCONN
	}
	return err == nil && listening != 0
}

func prepareControl(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC)
	return err == nil && unix.SetNonblock(fd, true) == nil
}

func readable(fd int, until time.Time) bool {
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		left := time.Until(until)
		if left <= 0 {
			return false
		}
		n, err := unix.Poll(poll, int(left/time.Millisecond)+1)
		if err != unix.EINTR {
			return err == nil && n == 1 && poll[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0
		}
	}
}

func runDaemon() int {
	// Serialize route setup, bound bursts and leave queued connections to
	// launchd on exit. The watchdog also covers a stalled system call.
	watchdog := time.AfterFunc(75*time.Second, func() { os.Exit(unavailable) })
	defer watchdog.Stop()
	listener := activatedListener()
	if listener < 0 {
		return incompatible
	}
	defer unix.Close(listener)
	end := time.Now().Add(time.Minute)
	for i := 0; i < 64 && time.Now().Before(end); i++ {
		until := time.Now().Add(10 * time.Second)
		if until.After(end) {
			until = end
		}
		if !readable(listener, until) {
			break
		}
		fd, _, err := unix.Accept(listener)
		if err == unix.EINTR || err == unix.ECONNABORTED || err == unix.EAGAIN {
			continue
		}
		if err != nil {
			return unavailable
		}
		serveControl(fd)
	}
	return 0
}

func serveControl(fd int) {
	defer unix.Close(fd)
	if !prepareControl(fd) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if code := daemonRequest(ctx, fd); code != 0 {
		// The only failure payload is a private exit code. No diagnostic,
		// process or account data is part of the protocol.
		unix.SendmsgN(fd, []byte{byte(code)}, nil, nil, unix.MSG_NOSIGNAL)
	}
}

func daemonRequest(ctx context.Context, fd int) int {
	caller, ok := daemonPeer(fd)
	if !ok || !caller.signed(ctx) {
		return denied
	}
	live := func() bool {
		now, ok := daemonPeer(fd)
		return ok && now == caller && ctx.Err() == nil
	}
	if !live() {
		return denied
	}

	// The first write identifies the accepting process on the launchd
	// socket. Bind the request to this check so it cannot be prequeued
	// before an exec or reused on a new connection.
	var hello [20]byte
	copy(hello[:], "GRD1")
	rand.Read(hello[4:])
	if n, err := unix.SendmsgN(fd, hello[:], nil, nil, unix.MSG_NOSIGNAL); err != nil || n != len(hello) {
		return unavailable
	}
	deadline, _ := ctx.Deadline()
	frame, ok := readRequestFrame(deadline, fd, 25)
	if !ok {
		return incompatible
	}
	treq, code := daemonTunnelRequest(frame, [16]byte(hello[4:]))
	if code != 0 {
		return code
	}
	if !live() || !caller.signed(ctx) || !live() {
		return denied
	}
	if treq.passive {
		return transferBPFReq(fd, treq.ifindex, live)
	}
	return transferTunnelReq(fd, treq, live)
}

func daemonTarget(request [24]byte, nonce [16]byte) ([4]byte, int) {
	if subtle.ConstantTimeCompare(request[8:], nonce[:]) != 1 || string(request[:4]) != "GRM1" {
		return [4]byte{}, incompatible
	}
	target, ok := parseTarget(request[:8])
	if !ok {
		return [4]byte{}, conflict
	}
	return target, 0
}

func daemonTunnelRequest(frame []byte, nonce [16]byte) (tunnelReq, int) {
	switch len(frame) {
	case 24:
		var req [24]byte
		copy(req[:], frame)
		// GRB1 is a separate passive-tap request. It is never interpreted
		// as GRM1, and old helpers reject it as incompatible.
		if string(req[:4]) == "GRB1" {
			index, code := daemonBPFRequest(req, nonce)
			if code != 0 {
				return tunnelReq{}, code
			}
			return tunnelReq{passive: true, ifindex: index}, 0
		}
		target, code := daemonTarget(req, nonce)
		if code != 0 {
			return tunnelReq{}, code
		}
		return tunnelReq{target: target}, 0
	case 25:
		if subtle.ConstantTimeCompare(frame[9:], nonce[:]) != 1 || string(frame[:4]) != "GRM2" {
			return tunnelReq{}, incompatible
		}
		return parseTunnelRequest(frame[:9])
	default:
		return tunnelReq{}, incompatible
	}
}

// readRequestFrame reads a single bounded frame (up to maxBytes) followed
// immediately by EOF, rejecting any attached file descriptors or extra bytes.
func readRequestFrame(deadline time.Time, fd int, maxBytes int) ([]byte, bool) {
	buf := make([]byte, maxBytes+1)
	total := 0
	var oob [65536]byte
	for {
		if !deadline.IsZero() && !readable(fd, deadline) {
			return nil, false
		}
		n, size, flags, _, err := unix.Recvmsg(fd, buf[total:], oob[:], unix.MSG_DONTWAIT)
		if size > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:size])
			for _, msg := range msgs {
				msg.Data = msg.Data[:len(msg.Data)/4*4]
				rights, _ := unix.ParseUnixRights(&msg)
				for _, right := range rights {
					unix.Close(right)
				}
			}
			return nil, false
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
			return nil, false
		}
		if n == 0 {
			if total == 0 || total > maxBytes {
				return nil, false
			}
			return buf[:total], true
		}
		total += n
		if total > maxBytes {
			return nil, false
		}
	}
}

// Require EOF immediately after exactly one frame. A zero deadline means
// the sudo caller must have queued everything before exec. No client can
// supply descriptors, even with an otherwise well-formed request.
func readRequest(deadline time.Time, fd int, dst []byte) bool {
	var extra [1]byte
	var oob [65536]byte
	for {
		if !deadline.IsZero() && !readable(fd, deadline) {
			return false
		}
		buf := dst
		if len(buf) == 0 {
			buf = extra[:]
		}
		n, size, flags, _, err := unix.Recvmsg(fd, buf, oob[:], unix.MSG_DONTWAIT)
		if size > 0 {
			msgs, _ := unix.ParseSocketControlMessage(oob[:size])
			for _, msg := range msgs {
				// Even a rejected message may contain complete rights.
				msg.Data = msg.Data[:len(msg.Data)/4*4]
				rights, _ := unix.ParseUnixRights(&msg)
				for _, right := range rights {
					unix.Close(right)
				}
			}
			return false
		}
		if err == unix.EINTR {
			continue
		}
		if err != nil || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || n > len(dst) {
			return false
		}
		if n == 0 {
			return len(dst) == 0
		}
		dst = dst[n:]
	}
}
