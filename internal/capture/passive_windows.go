//go:build windows

package capture

import (
	"context"
	"net"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// npcapIdleWait spaces non-blocking polls so an idle adapter never becomes a
// busy loop while keeping cancellation latency low.
const npcapIdleWait = 10 * time.Millisecond

// npcapDevicePrefix with a canonical adapter GUID is the only device name
// this package ever constructs. rpcap URLs and arbitrary paths are rejected.
const npcapDevicePrefix = `\Device\NPF_`

// openPassiveSource binds the physical adapter identified by the Go
// net.Interface index for read-only Npcap capture. It implements the GR61
// passive-mode port shared with the Darwin implementation (selected here by
// build tag only; no common registry entry is touched).
//
// index must be a positive net.Interface.Index. emit must be non-nil and is
// called synchronously from Serve on one goroutine for every completed
// Ethernet frame, including the 14-byte link-layer header and its capture
// timestamp. The frame memory is borrowed only until emit returns, which must
// not call Close on this Service.
func openPassiveSource(ctx context.Context, index int, emit func([]byte, time.Time)) (Service, error) {
	return passiveWindowsDeps.open(ctx, index, emit)
}

// passiveDeps separates replaceable lookups from the platform calls so the
// regression tests never need a real driver.
type passiveDeps struct {
	interfaceByIndex func(int) (*net.Interface, error)
	interfaceAddrs   func(*net.Interface) ([]net.Addr, error)
	adapterName      func(int) (string, error)
	openBackend      func() (npcapBackend, error)
}

var passiveWindowsDeps = passiveDeps{
	interfaceByIndex: net.InterfaceByIndex,
	interfaceAddrs:   (*net.Interface).Addrs,
	adapterName:      winAdapterName,
	openBackend:      openNpcapBackend,
}

func (d passiveDeps) open(ctx context.Context, index int, emit func([]byte, time.Time)) (Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if index <= 0 || emit == nil || d.interfaceByIndex == nil || d.interfaceAddrs == nil ||
		d.adapterName == nil || d.openBackend == nil {
		return nil, ErrDeviceUnavailable
	}
	iface, err := d.interfaceByIndex(index)
	if err != nil || iface == nil || iface.Index != index || iface.Flags&net.FlagUp == 0 ||
		iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 {
		return nil, ErrDeviceUnavailable
	}
	addrs, err := d.interfaceAddrs(iface)
	if err != nil || !passiveHasIPv4(addrs) {
		return nil, ErrDeviceUnavailable
	}
	name, err := d.adapterName(index)
	if err != nil {
		return nil, ErrDeviceUnavailable
	}
	device, err := npcapDevicePath(name)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	backend, err := d.openBackend()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = backend.unload()
		return nil, err
	}
	session, err := backend.open(device)
	if err != nil {
		_ = backend.unload()
		return nil, err
	}
	link, err := session.datalink()
	if err == nil && link != npcapLinkEthernet {
		err = ErrDeviceUnavailable
	}
	if err == nil {
		err = session.setNonblock()
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		session.close()
		_ = backend.unload()
		return nil, err
	}
	return &passiveSource{
		emit:    emit,
		backend: backend,
		session: session,
		closed:  make(chan struct{}),
	}, nil
}

func passiveHasIPv4(addrs []net.Addr) bool {
	for _, addr := range addrs {
		switch a := addr.(type) {
		case *net.IPNet:
			if a.IP.To4() != nil {
				return true
			}
		case *net.IPAddr:
			if a.IP.To4() != nil {
				return true
			}
		}
	}
	return false
}

// npcapDevicePath accepts only the canonical {GUID} spelling returned by
// GetAdaptersAddresses.AdapterName and normalizes it to the uppercase NPF
// name, so no unchecked input reaches the DLL.
func npcapDevicePath(adapterName string) (string, error) {
	if len(adapterName) != 38 || adapterName[0] != '{' || adapterName[37] != '}' {
		return "", ErrDeviceUnavailable
	}
	var guid [38]byte
	guid[0], guid[37] = '{', '}'
	for i := 1; i < 37; i++ {
		c := adapterName[i]
		switch i {
		case 9, 14, 19, 24:
			if c != '-' {
				return "", ErrDeviceUnavailable
			}
			guid[i] = c
		default:
			switch {
			case c >= '0' && c <= '9':
				guid[i] = c
			case c >= 'A' && c <= 'F':
				guid[i] = c
			case c >= 'a' && c <= 'f':
				guid[i] = c - 'a' + 'A'
			default:
				return "", ErrDeviceUnavailable
			}
		}
	}
	return npcapDevicePrefix + string(guid[:]), nil
}

const npcapAdapterNameMax = 64

// winAdapterName resolves the interface index Go exposed to the adapter's
// AdapterName GUID. Friendly names are never matched.
func winAdapterName(index int) (string, error) {
	if index <= 0 {
		return "", ErrDeviceUnavailable
	}
	size := uint32(16 << 10)
	var buf []byte
	var addrs *windows.IpAdapterAddresses
	for attempt := 0; attempt < 3; attempt++ {
		buf = make([]byte, size)
		addrs = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER,
			0, addrs, &size)
		if err == nil {
			break
		}
		addrs = nil
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return "", ErrDeviceUnavailable
		}
	}
	if addrs == nil {
		return "", ErrDeviceUnavailable
	}
	name, nameErr := "", ErrDeviceUnavailable
	for aa := addrs; aa != nil; aa = aa.Next {
		if aa.IfIndex != uint32(index) {
			continue
		}
		name, nameErr = winCString(aa.AdapterName, npcapAdapterNameMax)
		break
	}
	runtime.KeepAlive(buf)
	return name, nameErr
}

func winCString(p *byte, max int) (string, error) {
	if p == nil || max <= 0 {
		return "", ErrDeviceUnavailable
	}
	out := make([]byte, 0, max)
	for i := 0; i < max; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			return string(out), nil
		}
		out = append(out, c)
	}
	return "", ErrDeviceUnavailable
}

// passiveSource serializes next, emit and close under mu so Close never
// returns while a callback is in flight and no callback starts afterwards.
// Serve defer-closes, which also covers open error paths and early exits.
type passiveSource struct {
	emit     func([]byte, time.Time)
	backend  npcapBackend
	closed   chan struct{}
	mu       sync.Mutex
	session  npcapSession
	closeErr error
	once     sync.Once
}

func passiveFrameOK(pkt npcapPacket) bool {
	if pkt.caplen < npcapEthernetMin || pkt.caplen != pkt.wireLen || pkt.caplen > npcapSnaplen {
		return false
	}
	if uint32(len(pkt.data)) != pkt.caplen {
		return false
	}
	return pkt.sec >= 0 && pkt.usec >= 0 && pkt.usec < 1_000_000
}

func (s *passiveSource) Serve(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	serveErr := s.serve(ctx)
	if closeErr := s.Close(); closeErr != nil {
		return closeErr
	}
	return serveErr
}

func (s *passiveSource) serve(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		select {
		case <-s.closed:
			return nil
		default:
		}

		s.mu.Lock()
		if s.session == nil {
			s.mu.Unlock()
			return nil
		}
		ret, pkt := s.session.next()
		if ret == 1 {
			if passiveFrameOK(pkt) {
				s.emit(pkt.data, time.Unix(int64(pkt.sec), int64(pkt.usec)*1000))
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Unlock()
		if ret != 0 {
			select {
			case <-s.closed:
				return nil
			case <-ctx.Done():
				return nil
			default:
				return ErrDeviceUnavailable
			}
		}

		timer := time.NewTimer(npcapIdleWait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-s.closed:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func (s *passiveSource) Close() error {
	s.once.Do(func() {
		close(s.closed)
		s.mu.Lock()
		session := s.session
		s.session = nil
		s.mu.Unlock()
		if session != nil {
			session.close()
		}
		if err := s.backend.unload(); err != nil {
			s.closeErr = ErrCleanup
		}
	})
	return s.closeErr
}
