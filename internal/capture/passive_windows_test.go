//go:build windows

package capture

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The platform port must match the shared GR61 signature exactly.
var _ func(context.Context, int, func([]byte, time.Time)) (Service, error) = openPassiveSource

const (
	gr61GUID   = "{01234567-89AB-CDEF-0123-456789ABCDEF}"
	gr61Device = `\Device\NPF_{01234567-89AB-CDEF-0123-456789ABCDEF}`
)

func gr61Iface() *net.Interface {
	return &net.Interface{
		Index:        7,
		Flags:        net.FlagUp,
		HardwareAddr: net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01},
	}
}

func gr61IPv4() []net.Addr {
	return []net.Addr{&net.IPNet{IP: net.IPv4(192, 0, 2, 10), Mask: net.CIDRMask(24, 32)}}
}

func gr61Frame(fill byte) []byte {
	frame := make([]byte, 60)
	for i := 0; i < 12; i++ {
		frame[i] = byte(i + 1)
	}
	frame[12], frame[13] = 0x08, 0x00
	for i := 14; i < len(frame); i++ {
		frame[i] = fill
	}
	return frame
}

func gr61Packet(frame []byte, sec, usec int32) npcapPacket {
	return npcapPacket{sec: sec, usec: usec, caplen: uint32(len(frame)), wireLen: uint32(len(frame)), data: frame}
}

type gr61Session struct {
	mu      sync.Mutex
	link    int
	linkErr error
	setErr  error
	frames  []npcapPacket
	errAt   int
	calls   int
	closes  int
	first   chan struct{}
	firstDo sync.Once
	empty   chan struct{}
	emptyDo sync.Once
}

func newGR61Session(frames ...npcapPacket) *gr61Session {
	return &gr61Session{
		link:   npcapLinkEthernet,
		frames: frames,
		first:  make(chan struct{}),
		empty:  make(chan struct{}),
	}
}

func (s *gr61Session) datalink() (int, error) { return s.link, s.linkErr }
func (s *gr61Session) setNonblock() error     { return s.setErr }

func (s *gr61Session) next() (int32, npcapPacket) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	if s.errAt > 0 && call >= s.errAt {
		s.mu.Unlock()
		s.firstDo.Do(func() { close(s.first) })
		return -1, npcapPacket{}
	}
	if len(s.frames) > 0 {
		pkt := s.frames[0]
		s.frames = s.frames[1:]
		s.mu.Unlock()
		s.firstDo.Do(func() { close(s.first) })
		return 1, pkt
	}
	s.mu.Unlock()
	s.firstDo.Do(func() { close(s.first) })
	s.emptyDo.Do(func() { close(s.empty) })
	return 0, npcapPacket{}
}

func (s *gr61Session) close() {
	s.mu.Lock()
	s.closes++
	s.mu.Unlock()
}

func (s *gr61Session) counts() (calls, closes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.closes
}

type gr61Backend struct {
	mu        sync.Mutex
	device    string
	openErr   error
	session   npcapSession
	openCalls int
	unloads   int
	unloadErr error
}

func (b *gr61Backend) open(device string) (npcapSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.device, b.openCalls = device, b.openCalls+1
	if b.openErr != nil {
		return nil, b.openErr
	}
	if b.session == nil {
		return nil, ErrDeviceUnavailable
	}
	return b.session, nil
}

func (b *gr61Backend) unload() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unloads++
	return b.unloadErr
}

func (b *gr61Backend) state() (device string, opens, unloads int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.device, b.openCalls, b.unloads
}

func gr61DepsWith(
	ifaceByIndex func(int) (*net.Interface, error),
	addrs func(*net.Interface) ([]net.Addr, error),
	name func(int) (string, error),
	open func() (npcapBackend, error),
) passiveDeps {
	return passiveDeps{
		interfaceByIndex: ifaceByIndex,
		interfaceAddrs:   addrs,
		adapterName:      name,
		openBackend:      open,
	}
}

func gr61DepsOK(backend npcapBackend) passiveDeps {
	return gr61DepsWith(
		func(int) (*net.Interface, error) { return gr61Iface(), nil },
		func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
		func(int) (string, error) { return gr61GUID, nil },
		func() (npcapBackend, error) { return backend, nil },
	)
}

func TestGR61NpcapDevicePath(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		ok   bool
	}{
		{gr61GUID, gr61Device, true},
		{strings.ToLower(gr61GUID), gr61Device, true},
		{"{01234567-89ab-CDEF-0123-456789abcdef}", gr61Device, true},
		{"rpcap://eth0", "", false},
		{`\Device\NPF_{01234567-89AB-CDEF-0123-456789ABCDEF}`, "", false},
		{"{01234567x89AB-CDEF-0123-456789ABCDEF}", "", false},
		{"{01234567-89AB-CDEF-0123-456789ABCDE}", "", false},
		{"{01234567-89AB-CDEF-0123-456789ABCDEF0}", "", false},
		{"01234567-89AB-CDEF-0123-456789ABCDEF}", "", false},
		{"{01234567-89AB-CDEF-0123-456789ABCDEG}", "", false},
		{gr61GUID + "\x00", "", false},
		{"", "", false},
	} {
		got, err := npcapDevicePath(tc.name)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Fatalf("path %q: got %q, %v", tc.name, got, err)
			}
		} else if err == nil || got != "" {
			t.Fatalf("path %q accepted as %q", tc.name, got)
		}
	}
}

func TestGR61PassiveRejectsInvalidArguments(t *testing.T) {
	used := false
	deps := gr61DepsWith(
		func(int) (*net.Interface, error) { used = true; return gr61Iface(), nil },
		func(*net.Interface) ([]net.Addr, error) { used = true; return gr61IPv4(), nil },
		func(int) (string, error) { used = true; return gr61GUID, nil },
		func() (npcapBackend, error) { used = true; return &gr61Backend{}, nil },
	)
	emit := func([]byte, time.Time) {}
	for _, tc := range []struct {
		name  string
		index int
		emit  func([]byte, time.Time)
	}{
		{"zero index", 0, emit},
		{"negative index", -4, emit},
		{"nil emit", 7, nil},
	} {
		svc, err := deps.open(context.Background(), tc.index, tc.emit)
		if svc != nil || !errors.Is(err, ErrDeviceUnavailable) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if used {
		t.Fatal("platform lookups ran for invalid arguments")
	}
}

func TestGR61PassiveInterfaceChecks(t *testing.T) {
	base := gr61Iface()
	down := *base
	down.Flags = 0
	loop := *base
	loop.Flags = net.FlagUp | net.FlagLoopback
	pointToPoint := *base
	pointToPoint.Flags = net.FlagUp | net.FlagPointToPoint
	other := *base
	other.Index = 9
	ipv6Only := []net.Addr{&net.IPNet{IP: net.ParseIP("2001:db8::1"), Mask: net.CIDRMask(64, 128)}}

	session := newGR61Session()
	backend := &gr61Backend{session: session}
	emit := func([]byte, time.Time) {}
	cases := []struct {
		name string
		deps passiveDeps
	}{
		{"lookup error", gr61DepsWith(
			func(int) (*net.Interface, error) { return nil, errors.New("missing") },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"nil interface", gr61DepsWith(
			func(int) (*net.Interface, error) { return nil, nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"index mismatch", gr61DepsWith(
			func(int) (*net.Interface, error) { return &other, nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"down", gr61DepsWith(
			func(int) (*net.Interface, error) { return &down, nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"loopback", gr61DepsWith(
			func(int) (*net.Interface, error) { return &loop, nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"point to point", gr61DepsWith(
			func(int) (*net.Interface, error) { return &pointToPoint, nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"no ipv4", gr61DepsWith(
			func(int) (*net.Interface, error) { return gr61Iface(), nil },
			func(*net.Interface) ([]net.Addr, error) { return ipv6Only, nil },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"addrs error", gr61DepsWith(
			func(int) (*net.Interface, error) { return gr61Iface(), nil },
			func(*net.Interface) ([]net.Addr, error) { return nil, errors.New("addrs") },
			func(int) (string, error) { return gr61GUID, nil },
			func() (npcapBackend, error) { return backend, nil })},
		{"adapter name error", gr61DepsWith(
			func(int) (*net.Interface, error) { return gr61Iface(), nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return "", errors.New("name") },
			func() (npcapBackend, error) { return backend, nil })},
		{"forged adapter name", gr61DepsWith(
			func(int) (*net.Interface, error) { return gr61Iface(), nil },
			func(*net.Interface) ([]net.Addr, error) { return gr61IPv4(), nil },
			func(int) (string, error) { return "rpcap://eth0", nil },
			func() (npcapBackend, error) { return backend, nil })},
	}
	for _, tc := range cases {
		svc, err := tc.deps.open(context.Background(), 7, emit)
		if svc != nil || !errors.Is(err, ErrDeviceUnavailable) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if _, opens, _ := backend.state(); opens != 0 {
		t.Fatal("backend opened for invalid selection")
	}
}

func TestGR61PassiveOpenBindsAdapter(t *testing.T) {
	session := newGR61Session()
	backend := &gr61Backend{session: session}
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if device, opens, _ := backend.state(); opens != 1 || device != gr61Device {
		t.Fatalf("device %q opens %d", device, opens)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("handle not closed")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded")
	}
}

func TestGR61PassiveOpenFailureCleanup(t *testing.T) {
	emit := func([]byte, time.Time) {}

	deps := gr61DepsOK(nil)
	deps.openBackend = func() (npcapBackend, error) { return nil, ErrComponent }
	if svc, err := deps.open(context.Background(), 7, emit); svc != nil || !errors.Is(err, ErrComponent) {
		t.Fatalf("missing library: %v", err)
	}

	session := newGR61Session()
	backend := &gr61Backend{session: session, openErr: ErrPermission}
	if svc, err := gr61DepsOK(backend).open(context.Background(), 7, emit); svc != nil || !errors.Is(err, ErrPermission) {
		t.Fatalf("permission: %v", err)
	}
	if _, closes := session.counts(); closes != 0 {
		t.Fatal("unopened handle closed")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded after open error")
	}

	session = newGR61Session()
	session.link = 105 // DLT_IEEE802_11 is not Ethernet.
	backend = &gr61Backend{session: session}
	if svc, err := gr61DepsOK(backend).open(context.Background(), 7, emit); svc != nil || !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("link type: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("wrong-link handle not closed")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded after link error")
	}

	session = newGR61Session()
	session.setErr = ErrDeviceUnavailable
	backend = &gr61Backend{session: session}
	if svc, err := gr61DepsOK(backend).open(context.Background(), 7, emit); svc != nil || !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("non-blocking: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("handle not closed after non-blocking error")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded after non-blocking error")
	}
}

func TestGR61PassiveCanceledOpen(t *testing.T) {
	emit := func([]byte, time.Time) {}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	backend := &gr61Backend{session: newGR61Session()}
	if svc, err := gr61DepsOK(backend).open(ctx, 7, emit); svc != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before open: %v", err)
	}

	session := newGR61Session()
	backend = &gr61Backend{session: session}
	ctx, cancel = context.WithCancel(context.Background())
	deps := gr61DepsOK(backend)
	deps.openBackend = func() (npcapBackend, error) {
		cancel()
		return backend, nil
	}
	if svc, err := deps.open(ctx, 7, emit); svc != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled during open: %v", err)
	}
	if _, opens, unloads := backend.state(); opens != 0 || unloads != 1 {
		t.Fatalf("opens %d unloads %d", opens, unloads)
	}
}

func TestGR61PassiveServeBothDirections(t *testing.T) {
	outbound := gr61Frame(0xA1)
	inbound := gr61Frame(0xB2)
	ctx, cancel := context.WithCancel(context.Background())
	session := newGR61Session(
		gr61Packet(outbound, 1700000000, 125000),
		gr61Packet(inbound, 1700000001, 250000),
	)
	backend := &gr61Backend{session: session}
	var frames [][]byte
	var stamps []time.Time
	svc, err := gr61DepsOK(backend).open(ctx, 7, func(frame []byte, ts time.Time) {
		frames = append(frames, bytes.Clone(frame))
		stamps = append(stamps, ts)
		if len(frames) == 2 {
			cancel()
		}
	})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.Serve(ctx); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if len(frames) != 2 || !bytes.Equal(frames[0], outbound) || !bytes.Equal(frames[1], inbound) {
		t.Fatal("frames in both directions")
	}
	if !stamps[0].Equal(time.Unix(1700000000, 125000000)) ||
		!stamps[1].Equal(time.Unix(1700000001, 250000000)) {
		t.Fatal("capture timestamps")
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("handle not closed after serve")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded after serve")
	}
}

func TestGR61PassiveFrameValidation(t *testing.T) {
	valid := gr61Frame(0x7E)
	frames := []npcapPacket{
		{sec: 1, usec: 0, caplen: 0, wireLen: 0},
		{sec: 1, usec: 0, caplen: 13, wireLen: 13, data: gr61Frame(0x11)[:13]},
		{sec: 1, usec: 0, caplen: 40, wireLen: 60, data: gr61Frame(0x22)[:40]},
		{sec: 1, usec: 0, caplen: 60, wireLen: 60, data: gr61Frame(0x33)[:40]},
		{sec: 1, usec: 1000000, caplen: 60, wireLen: 60, data: gr61Frame(0x44)},
		{sec: -1, usec: 0, caplen: 60, wireLen: 60, data: gr61Frame(0x55)},
		gr61Packet(valid, 1700000002, 0),
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := newGR61Session(frames...)
	backend := &gr61Backend{session: session}
	var emitted int
	svc, err := gr61DepsOK(backend).open(ctx, 7, func([]byte, time.Time) {
		emitted++
		cancel()
	})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.Serve(ctx); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if emitted != 1 {
		t.Fatalf("emitted %d frames, want only the valid one", emitted)
	}
}

func TestGR61PassiveSnaplenBoundary(t *testing.T) {
	if npcapSnaplen < 65535+18 {
		t.Fatalf("snaplen %d does not cover max IPv4 + Ethernet/VLAN headers", npcapSnaplen)
	}
	full := make([]byte, npcapSnaplen)
	full[12], full[13] = 0x08, 0x00
	if !passiveFrameOK(npcapPacket{sec: 1, caplen: npcapSnaplen, wireLen: npcapSnaplen, data: full}) {
		t.Fatal("frame at the snaplen boundary rejected")
	}
	over := make([]byte, npcapSnaplen+1)
	over[12], over[13] = 0x08, 0x00
	if passiveFrameOK(npcapPacket{sec: 1, caplen: npcapSnaplen + 1, wireLen: npcapSnaplen + 1, data: over}) {
		t.Fatal("frame beyond snaplen accepted")
	}
}

func TestGR61PassiveServeError(t *testing.T) {
	session := newGR61Session()
	session.errAt = 1
	backend := &gr61Backend{session: session}
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.Serve(context.Background()); !errors.Is(err, ErrDeviceUnavailable) {
		t.Fatalf("serve: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("handle not closed after driver error")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("library not unloaded after driver error")
	}
}

func TestGR61PassiveCloseLifecycle(t *testing.T) {
	session := newGR61Session()
	backend := &gr61Backend{session: session}
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("duplicate handle close")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("duplicate unload")
	}
	if err := svc.Serve(context.Background()); err != nil {
		t.Fatalf("serve after close: %v", err)
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("serve after close touched the handle")
	}
}

func TestGR61PassiveIdleClose(t *testing.T) {
	session := newGR61Session()
	backend := &gr61Backend{session: session}
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.Serve(context.Background()) }()
	<-session.empty
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not unblock idle Serve")
	}
}

func TestGR61PassiveCancelUnblocksServe(t *testing.T) {
	session := newGR61Session()
	backend := &gr61Backend{session: session}
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := gr61DepsOK(backend).open(ctx, 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.Serve(ctx) }()
	<-session.empty
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not unblock idle Serve")
	}
}

func TestGR61PassiveCloseDuringServe(t *testing.T) {
	frames := make([]npcapPacket, 32)
	for i := range frames {
		frames[i] = gr61Packet(gr61Frame(byte(i)), int32(1700000000+i), 0)
	}
	session := newGR61Session(frames...)
	backend := &gr61Backend{session: session}
	var emitted atomic.Int64
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) { emitted.Add(1) })
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.Serve(context.Background()) }()
	<-session.first
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	after := emitted.Load()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not stop")
	}
	if emitted.Load() != after {
		t.Fatal("callback ran after Close returned")
	}
	if _, closes := session.counts(); closes != 1 {
		t.Fatal("handle close count")
	}
	if _, _, unloads := backend.state(); unloads != 1 {
		t.Fatal("unload count")
	}
}

func TestGR61PassiveUnloadFailure(t *testing.T) {
	session := newGR61Session()
	backend := &gr61Backend{session: session, unloadErr: ErrCleanup}
	svc, err := gr61DepsOK(backend).open(context.Background(), 7, func([]byte, time.Time) {})
	if err != nil || svc == nil {
		t.Fatalf("open: %v", err)
	}
	if err := svc.Close(); !errors.Is(err, ErrCleanup) {
		t.Fatalf("close: %v", err)
	}
}
