//go:build windows

package capture

import (
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winHandshakeMS = 30_000

// One local message pipe per interactive user/session. Its name is public.
// The desktop pins the process returned by runas. The helper independently
// checks the server's SID, session, unelevated token and signed sibling image.
type winPipe struct {
	handle, peer, stop windows.Handle
	mu                 sync.RWMutex
}

func winIdentity() (*uint16, *windows.SID, uint32, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	var session uint32
	if err != nil || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil || session == 0 {
		return nil, nil, 0, ErrPermission
	}
	sid := user.User.Sid
	name := `\\.\pipe\GoRequest.TUN.v1.` + strconv.Itoa(int(session)) + "." + sid.String()
	return windows.StringToUTF16Ptr(name), sid, session, nil
}

func winListen() (*winPipe, error) {
	name, sid, _, err := winIdentity()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + sid.String() + ")")
	if err != nil {
		return nil, ErrPermission
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 64<<10, 64<<10, 0, &sa)
	if err != nil {
		return nil, ErrConflict
	}
	return winNewPipe(h, 0)
}

func winConnect(b *winBundle) (*winPipe, error) {
	name, sid, session, err := winIdentity()
	if err != nil {
		return nil, err
	}
	// A squatter must never get an impersonation token from the elevated client.
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
	if err != nil {
		return nil, ErrPermission
	}
	mode := uint32(windows.PIPE_READMODE_MESSAGE)
	var pid, otherSession uint32
	if windows.SetNamedPipeHandleState(h, &mode, nil, nil) != nil || windows.GetNamedPipeServerProcessId(h, &pid) != nil ||
		windows.ProcessIdToSessionId(pid, &otherSession) != nil || session != otherSession {
		windows.CloseHandle(h)
		return nil, ErrPermission
	}
	peer, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil || !winDesktopPeer(peer, sid, filepath.Join(b.dir, winDesktop)) {
		if err == nil {
			windows.CloseHandle(peer)
		}
		windows.CloseHandle(h)
		return nil, ErrPermission
	}
	return winNewPipe(h, peer)
}

func winDesktopPeer(peer windows.Handle, sid *windows.SID, path string) bool {
	var buf [windows.MAX_PATH]uint16
	n := uint32(len(buf))
	var token windows.Token
	if windows.QueryFullProcessImageName(peer, 0, &buf[0], &n) != nil || !strings.EqualFold(path, windows.UTF16ToString(buf[:n])) ||
		windows.OpenProcessToken(peer, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	var elevated, size uint32
	return err == nil && sid.Equals(user.User.Sid) &&
		windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elevated)), 4, &size) == nil && size == 4 && elevated == 0
}

func winNewPipe(h, peer windows.Handle) (*winPipe, error) {
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		if peer != 0 {
			windows.CloseHandle(peer)
		}
		return nil, ErrDeviceUnavailable
	}
	return &winPipe{handle: h, peer: peer, stop: stop}, nil
}

func (p *winPipe) interrupt() {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.stop != 0 {
		windows.SetEvent(p.stop)
	}
}

// Caller owns peer and may still need to wait for the helper's exit status.
func (p *winPipe) close() {
	p.interrupt()
	p.mu.Lock()
	defer p.mu.Unlock()
	windows.CloseHandle(p.handle)
	windows.CloseHandle(p.stop)
	p.stop = 0
}

func (p *winPipe) alive() bool {
	s, err := windows.WaitForMultipleObjects([]windows.Handle{p.stop, p.peer}, false, 0)
	return err == nil && s == uint32(windows.WAIT_TIMEOUT)
}

type winOperation uint8

const (
	winAccept winOperation = iota
	winRead
	winWrite
)

// One operation per message. Pending kernel I/O must complete, including
// cancellation completion, before either the event or Go storage can go away.
func (p *winPipe) message(op winOperation, buf []byte, timeout uint32) (int, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.stop == 0 || !p.alive() {
		return 0, ErrService
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, ErrService
	}
	defer windows.CloseHandle(event)
	ov := windows.Overlapped{HEvent: event}
	var pin runtime.Pinner
	pin.Pin(&ov)
	defer pin.Unpin()
	if len(buf) > 0 {
		pin.Pin(&buf[0])
	}
	var n uint32
	switch op {
	case winAccept:
		err = windows.ConnectNamedPipe(p.handle, &ov)
		if err == windows.ERROR_PIPE_CONNECTED {
			err = nil
		}
	case winRead:
		err = windows.ReadFile(p.handle, buf, &n, &ov)
	case winWrite:
		err = windows.WriteFile(p.handle, buf, &n, &ov)
	}
	if err == windows.ERROR_IO_PENDING {
		s, waitErr := windows.WaitForMultipleObjects([]windows.Handle{p.stop, p.peer, event}, false, timeout)
		if waitErr != nil || s != windows.WAIT_OBJECT_0+2 {
			windows.CancelIoEx(p.handle, &ov)
			windows.GetOverlappedResult(p.handle, &ov, &n, true)
			return 0, ErrService
		}
		err = windows.GetOverlappedResult(p.handle, &ov, &n, true)
	}
	if err != nil || op == winWrite && int(n) != len(buf) || op == winRead && n == 0 {
		return 0, ErrService
	}
	return int(n), nil
}
