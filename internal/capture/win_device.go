//go:build windows

package capture

import (
	"context"
	"encoding/binary"
	"io"
	"math/bits"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() { registerDevice(openWinDevice) }

const winMTU = 1500

type winIP = [4]byte

var winShellExecute = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

type winDevice struct {
	pipe          *winPipe
	target, local winIP
	original      winExit
	direct        bool
	once          sync.Once
	err           error

	sink           *diagSink
	open           atomic.Bool
	packetsRead    atomic.Uint64
	packetsWritten atomic.Uint64

	diagMu        sync.Mutex
	lastErrStage  DiagStage
	lastErrDetail string
	cleanupDetail string
}

func (d *winDevice) recordDiagError(stage DiagStage, err error, detail string) {
	token := sanitizeDiagToken(detail)
	d.diagMu.Lock()
	if d.lastErrDetail == "" {
		d.lastErrStage = stage
		d.lastErrDetail = token
	}
	d.diagMu.Unlock()
	if d.sink != nil {
		d.sink.recordFault(stage, err, token)
	}
}

func (d *winDevice) deviceDiag() DeviceDiag {
	d.diagMu.Lock()
	lastErrStage := d.lastErrStage
	if lastErrStage == "" {
		lastErrStage = StageIdle
	}
	lastErrDetail := d.lastErrDetail
	if lastErrDetail == "" {
		lastErrDetail = "none"
	}
	cleanupDetail := d.cleanupDetail
	if cleanupDetail == "" {
		cleanupDetail = "none"
	}
	d.diagMu.Unlock()
	return DeviceDiag{
		Kind:            "wintun",
		MTU:             winMTU,
		Open:            d.open.Load(),
		LastHealth:      "unchecked",
		PacketsRead:     d.packetsRead.Load(),
		PacketsWritten:  d.packetsWritten.Load(),
		LastErrorStage:  lastErrStage,
		LastErrorDetail: lastErrDetail,
		CleanupDetail:   cleanupDetail,
	}
}

func openWinDevice(ctx context.Context, cfg Config) (Device, error) {
	sink := diagSinkFromContext(ctx)
	if cfg.Mode != ModeTUN || cfg.Validate() != nil {
		sink.recordOpenDetail("win_open_validate")
		return nil, ErrTarget
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		sink.recordOpenDetail("win_open_already_elevated")
		return nil, ErrPermission
	}
	b, err := winVerifyBundle(winDesktop)
	if err != nil {
		sink.recordOpenDetail("win_open_bundle")
		return nil, err
	}
	target := netip.MustParseAddr(cfg.TargetIPv4).As4()
	exit, err := winOriginal(target)
	if err != nil || ctx.Err() != nil {
		b.close()
		if err != nil {
			sink.recordOpenDetail("win_open_route")
			return nil, err
		}
		return nil, ctx.Err()
	}
	p, err := winListen()
	if err != nil {
		b.close()
		sink.recordOpenDetail("win_open_pipe")
		return nil, err
	}
	// ShellExecuteEx may outlive cancellation while the secure desktop owns
	// the consent dialog. Close our endpoint immediately in that case. No
	// elevated operation is authorized until we send the request below.
	type launch struct {
		h   windows.Handle
		err error
	}
	started := make(chan launch)
	go func() {
		h, err := winElevate(ctx, b)
		select {
		case started <- launch{h, err}:
		case <-ctx.Done():
			b.close()
			if h != 0 {
				windows.CloseHandle(h)
			}
		}
	}()
	select {
	case <-ctx.Done():
		p.close()
		return nil, ctx.Err()
	case result := <-started:
		defer b.close()
		if result.err != nil {
			p.close()
			sink.recordOpenDetail("win_open_elevate")
			return nil, result.err
		}
		p.peer = result.h
	}
	stop := context.AfterFunc(ctx, p.interrupt)
	defer stop()
	d := &winDevice{pipe: p, target: target, original: exit, direct: cfg.Exit == Direct, sink: sink}
	d.open.Store(true)
	if err := d.handshake(cfg); err != nil {
		sink.recordOpenDetail("win_open_handshake")
		if closeErr := d.Close(); closeErr != nil {
			return nil, closeErr
		}
		return nil, err
	}
	return d, nil
}

// SHELLEXECUTEINFOW, with SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC |
// SEE_MASK_FLAG_NO_UI. No parameters, command interpreter or PATH lookup.
func winElevate(ctx context.Context, b *winBundle) (windows.Handle, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return 0, ErrComponent
	}
	defer windows.CoUninitialize()
	system, err := windows.GetSystemDirectory()
	if err != nil || ctx.Err() != nil {
		return 0, ErrPermission
	}
	var info struct {
		size, mask                 uint32
		window                     windows.Handle
		verb, file, args, dir      *uint16
		show                       int32
		instance, list, class, key uintptr
		hotkey                     uint32
		icon, process              windows.Handle
	}
	info.size = uint32(unsafe.Sizeof(info))
	info.mask = 0x40 | 0x100 | 0x400
	info.verb = windows.StringToUTF16Ptr("runas")
	info.file = windows.StringToUTF16Ptr(filepath.Join(b.dir, winHelper))
	info.dir = windows.StringToUTF16Ptr(system)
	ok, _, callErr := winShellExecute.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.process == 0 {
		if callErr == windows.ERROR_CANCELLED || callErr == windows.ERROR_ACCESS_DENIED {
			return 0, ErrPermission
		}
		return 0, ErrComponent
	}
	return info.process, nil
}

func (d *winDevice) handshake(cfg Config) error {
	p := d.pipe
	if _, err := p.message(winAccept, nil, winHandshakeMS); err != nil {
		return ErrPermission
	}
	var client uint32
	pid, err := windows.GetProcessId(p.peer)
	if err != nil || pid == 0 || windows.GetNamedPipeClientProcessId(p.handle, &client) != nil || client != pid {
		return ErrPermission
	}
	// Only the two IPv4 literals and original interface identity cross UAC.
	// The helper independently resolves the route before changing anything.
	var req [20]byte
	copy(req[:], d.target[:])
	if !d.direct {
		upstream := netip.MustParseAddrPort(cfg.Upstream).Addr().As4()
		copy(req[4:], upstream[:])
	}
	binary.LittleEndian.PutUint64(req[8:], d.original.luid)
	copy(req[16:], d.original.source[:])
	if _, err := p.message(winWrite, req[:], winHandshakeMS); err != nil {
		return err
	}
	n, err := p.message(winRead, d.local[:], winHandshakeMS)
	if err != nil || n != 4 || !winLocalIP(d.local, d.target, winIP(req[4:8])) {
		return ErrDeviceUnavailable
	}
	return nil
}

func (d *winDevice) MTU() int { return winMTU }

func winPacket(b []byte, src, dst winIP) bool {
	if len(b) < 20 || len(b) > winMTU || b[0]>>4 != 4 || int(binary.BigEndian.Uint16(b[2:])) != len(b) {
		return false
	}
	h := int(b[0]&15) * 4
	return h >= 20 && h <= len(b) && winIP(b[12:16]) == src && winIP(b[16:20]) == dst
}

func (d *winDevice) ReadPacket(b []byte) (int, error) {
	if len(b) < winMTU {
		return 0, io.ErrShortBuffer
	}
	n, err := d.pipe.message(winRead, b[:winMTU], windows.INFINITE)
	if err != nil {
		if d.open.Load() {
			d.recordDiagError(StageDeviceRead, ErrService, "win_read_pipe")
		}
		return 0, ErrService
	}
	if !winPacket(b[:n], d.local, d.target) {
		if d.open.Load() {
			d.recordDiagError(StageDeviceRead, ErrService, "win_read_invalid_packet")
		}
		return 0, ErrService
	}
	d.packetsRead.Add(1)
	return n, nil
}

func (d *winDevice) WritePacket(b []byte) error {
	if !winPacket(b, d.target, d.local) {
		if d.open.Load() {
			d.recordDiagError(StageDeviceWrite, ErrService, "win_write_target")
		}
		return ErrTarget
	}
	_, err := d.pipe.message(winWrite, b, windows.INFINITE)
	if err != nil {
		if d.open.Load() {
			d.recordDiagError(StageDeviceWrite, ErrService, "win_write_pipe")
		}
		return err
	}
	d.packetsWritten.Add(1)
	return nil
}

func (d *winDevice) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, ok := endpoint(addr)
	if !d.direct || !ok || host != netip.AddrFrom4(d.target).String() || network != "tcp4" && network != "udp4" {
		return nil, ErrLoop
	}
	src := net.IP(d.original.source[:])
	var local net.Addr = &net.TCPAddr{IP: src}
	if network == "udp4" {
		local = &net.UDPAddr{IP: src}
	}
	dial := net.Dialer{LocalAddr: local, Control: func(_, _ string, raw syscall.RawConn) error {
		d.pipe.mu.RLock()
		defer d.pipe.mu.RUnlock()
		if d.pipe.stop == 0 || !d.pipe.alive() {
			return ErrDial
		}
		// Interface indices can be reused after disconnect. Also verify the
		// original LUID and source and bind both before connect (including UDP).
		current, err := winBest(d.target, d.original.index)
		if err != nil || current != d.original {
			return ErrDial
		}
		var bindErr error
		if err := raw.Control(func(fd uintptr) {
			const ipUnicastIF = 31 // Winsock expects the DWORD in network byte order.
			bindErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIF, int(bits.ReverseBytes32(current.index)))
		}); err != nil || bindErr != nil {
			return ErrDial
		}
		return nil
	}}
	conn, err := dial.DialContext(ctx, network, addr)
	if err != nil {
		return nil, ErrDial
	}
	return conn, nil
}

func (d *winDevice) Close() error {
	d.once.Do(func() {
		d.open.Store(false)
		p := d.pipe
		p.close()
		defer windows.CloseHandle(p.peer)
		// The helper closes the owned route before acknowledging via exit.
		// K limits Stop latency separately and keeps Done open during cleanup.
		var code uint32
		state, err := windows.WaitForSingleObject(p.peer, windows.INFINITE)
		if err != nil || state != windows.WAIT_OBJECT_0 || windows.GetExitCodeProcess(p.peer, &code) != nil {
			d.err = ErrCleanup
			d.diagMu.Lock()
			d.cleanupDetail = "win_helper_wait_err"
			d.diagMu.Unlock()
		} else {
			d.err = winResult(code)
			if d.err != nil {
				d.diagMu.Lock()
				d.cleanupDetail = "win_helper_exit_" + ErrorCode(d.err)
				d.diagMu.Unlock()
			}
		}
	})
	return d.err
}
