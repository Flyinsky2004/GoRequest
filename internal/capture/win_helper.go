//go:build windows

package capture

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Dedicated exit codes distinguish an acknowledged rollback from a crashed
// helper (including an unexpected zero exit).
const (
	winClosed = 70 + iota
	winDenied
	winMissing
	winBusy
	winUnavailable
	winDirty
)

func winResult(code uint32) error {
	switch code {
	case winClosed:
		return nil
	case winDenied:
		return ErrPermission
	case winMissing:
		return ErrComponent
	case winBusy:
		return ErrConflict
	case winUnavailable:
		return ErrDeviceUnavailable
	default:
		return ErrCleanup
	}
}

// RunWindowsTUNHelper is the sole entry point for the standalone executable.
// No caller-controlled paths, shell, interface IDs to modify or arbitrary
// forwarding rules. A disconnected peer owns no persistent configuration.
func RunWindowsTUNHelper() int {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return winDenied
	}
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		return winMissing
	}
	b, err := winVerifyBundle(winHelper)
	if err != nil {
		return winMissing
	}
	defer b.close()
	p, err := winConnect(b)
	if err != nil {
		return winDenied
	}
	defer windows.CloseHandle(p.peer)
	defer p.close()
	switch winServe(p, filepath.Join(b.dir, winDLL)) {
	case nil:
		return winClosed
	case ErrPermission:
		return winDenied
	case ErrComponent:
		return winMissing
	case ErrConflict:
		return winBusy
	case ErrCleanup:
		return winDirty
	default:
		return winUnavailable
	}
}

var winPeek = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// Before the packet workers start, also detect cancellation by a desktop
// that is still running but has closed this particular pipe.
func (p *winPipe) connected() bool {
	var available uint32
	ok, _, _ := winPeek.Call(uintptr(p.handle), 0, 0, 0, uintptr(unsafe.Pointer(&available)), 0)
	return ok != 0 && p.alive()
}

func winServe(p *winPipe, path string) (err error) {
	var request [21]byte
	count, err := p.message(winRead, request[:], winHandshakeMS)
	if err != nil {
		return ErrPermission
	}
	spec, err := winRequestSpec(request[:count])
	if err != nil {
		return err
	}
	local, err := winChooseLocal(spec.target, spec.upstream)
	if err != nil {
		return err
	}

	tun, err := winLoad(path)
	if err != nil {
		return err
	}
	var network winNetwork
	defer func() {
		removeErr := network.remove()
		if tun.close() != nil || removeErr != nil {
			err = ErrCleanup
		}
	}()
	if !p.connected() {
		return ErrPermission
	}
	luid, err := tun.open(p)
	if err != nil {
		return err
	}
	if spec.allPublic {
		if err = network.installPublic(p, luid, spec.original, spec.upstream, local, spec.bypassSystemDNS); err != nil {
			return err
		}
	} else {
		if err = network.install(p, luid, spec.original, spec.target, local); err != nil {
			return err
		}
	}
	if _, err = p.message(winWrite, local[:], winHandshakeMS); err != nil {
		return err
	}

	// The pipe reader sees EOF even when the ring is idle. In either
	// direction a failure wakes the other worker, then both are joined
	// before any route, borrowed event or ring buffer is released.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer p.interrupt()
		tun.receiveScoped(p, local, spec.allPublic, spec.target, spec.upstream)
	}()
	tun.sendScoped(p, local, spec.allPublic, spec.target, spec.upstream)
	p.interrupt()
	<-done
	return nil
}
