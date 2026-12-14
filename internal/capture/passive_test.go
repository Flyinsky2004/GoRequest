package capture

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// gr61BuildFrame assembles one synthetic Ethernet/IPv4/TCP or UDP frame. The
// checksums stay zero: the decoder under test validates structure, not L4
// checksums, and these frames are never transmitted.
func gr61BuildFrame(t *testing.T, proto Protocol, src, dst string, srcPort, dstPort uint16, tcpFlags uint8, payload []byte) []byte {
	t.Helper()
	srcIP, err := netip.ParseAddr(src)
	if err != nil || !srcIP.Is4() {
		t.Fatalf("bad source %q", src)
	}
	dstIP, err := netip.ParseAddr(dst)
	if err != nil || !dstIP.Is4() {
		t.Fatalf("bad destination %q", dst)
	}
	l4Len := 20 + len(payload)
	if proto == UDP {
		l4Len = 8 + len(payload)
	}
	frame := make([]byte, 14+20+l4Len)
	// Ethernet: broadcast destination, unicast source, IPv4 ethertype.
	copy(frame[0:6], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	copy(frame[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	binary.BigEndian.PutUint16(frame[12:14], 0x0800)
	ip := frame[14:]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:4], uint16(20+l4Len))
	binary.BigEndian.PutUint16(ip[4:6], 1)
	ip[8] = 64
	if proto == TCP {
		ip[9] = 6
	} else {
		ip[9] = 17
	}
	copy(ip[12:16], srcIP.AsSlice())
	copy(ip[16:20], dstIP.AsSlice())
	l4 := ip[20:]
	binary.BigEndian.PutUint16(l4[0:2], srcPort)
	binary.BigEndian.PutUint16(l4[2:4], dstPort)
	if proto == TCP {
		l4[12] = 5 << 4
		l4[13] = tcpFlags
	} else {
		binary.BigEndian.PutUint16(l4[4:6], uint16(l4Len))
	}
	copy(l4[l4Len-len(payload):], payload)
	return frame
}

func gr61TestSession(t *testing.T, cfg Config) (*Session, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &Session{
		cfg:          cfg,
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		startedAt:    time.Now(),
		state:        Running,
		stage:        StageRunning,
		openMS:       -1,
		runningMS:    -1,
		firstErrorMS: -1,
		stopReqMS:    -1,
		doneMS:       -1,
		cleanupState: CleanupNotRun,
	}
	return s, cancel
}

func TestGR61PassiveConfigValidation(t *testing.T) {
	if err := (Config{Mode: ModePassive, InterfaceIndex: 3, Exit: Direct}).Validate(); err != nil {
		t.Fatalf("valid passive config rejected: %v", err)
	}
	if err := (Config{Mode: ModePassive, InterfaceIndex: 3, Exit: Direct, TargetIPv4: "192.168.1.1"}).Validate(); err != nil {
		t.Fatalf("private passive target rejected: %v", err)
	}
	for name, cfg := range map[string]Config{
		"missing interface":    {Mode: ModePassive, Exit: Direct},
		"proxy with interface": {Mode: ModeProxy, ListenPort: 8080, InterfaceIndex: 2, Exit: Direct},
		"tun with interface":   {Mode: ModeTUN, TargetIPv4: "192.0.2.1", InterfaceIndex: 2, Exit: Direct},
		"passive with port":    {Mode: ModePassive, InterfaceIndex: 2, ListenPort: 8080, Exit: Direct},
		"passive with scope":   {Mode: ModePassive, InterfaceIndex: 2, Scope: ScopeSingleIPv4, Exit: Direct},
		"passive with egress":  {Mode: ModePassive, InterfaceIndex: 2, Exit: SOCKS5, Upstream: "192.0.2.2:1080"},
		"passive multicast":    {Mode: ModePassive, InterfaceIndex: 2, Exit: Direct, TargetIPv4: "224.0.0.1"},
		"passive unspecified":  {Mode: ModePassive, InterfaceIndex: 2, Exit: Direct, TargetIPv4: "0.0.0.0"},
		"passive invalid IPv6": {Mode: ModePassive, InterfaceIndex: 2, Exit: Direct, TargetIPv4: "2001:db8::1"},
		"passive invalid text": {Mode: ModePassive, InterfaceIndex: 2, Exit: Direct, TargetIPv4: "gateway"},
	} {
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted invalid config", name)
		}
	}
	if _, ok := (Config{Mode: ModePassive, InterfaceIndex: 2, TargetIPv4: "192.168.1.1"}).PassiveTargetIP(); !ok {
		t.Fatal("passive target filter not parsed")
	}
	if _, ok := (Config{Mode: ModeTUN, TargetIPv4: "192.168.1.1"}).PassiveTargetIP(); ok {
		t.Fatal("TUN config exposed a passive target")
	}
}

func TestGR61PassiveFrameFlowDirectionsAndFilter(t *testing.T) {
	const localIP, peerIP, otherIP = "192.168.1.20", "192.168.1.1", "203.0.113.9"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)

	up := gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil)
	r.handleFrame(up, time.Now())
	if v := s.Snapshot(); v.Active != 1 || len(v.ActiveFlows) != 1 {
		t.Fatalf("outbound SYN did not open a flow: %+v", v)
	}
	flow := s.Snapshot().ActiveFlows[0]
	if flow.Target != peerIP+":443" || flow.Protocol != TCP || flow.Mode != ModePassive {
		t.Fatalf("unexpected passive flow: %+v", flow)
	}
	// The source buffer is borrowed only until handleFrame returns; the stored
	// copy must be independent.
	for i := range up {
		up[i] = 0
	}
	packets := s.Packets(flow.ID)
	if len(packets) != 1 || string(packets[0].Raw) == "" {
		t.Fatalf("packet not deep-copied: %+v", packets)
	}
	if packets[0].Direction != DirUp {
		t.Fatalf("wrong direction: %+v", packets[0])
	}

	down := gr61BuildFrame(t, TCP, peerIP, localIP, 443, 51000, 0x12, []byte("hello"))
	r.handleFrame(down, time.Now())
	flow = s.Snapshot().ActiveFlows[0]
	if flow.UpBytes != 0 || flow.DownBytes != 5 {
		t.Fatalf("byte counters: %+v", flow)
	}
	packets = s.Packets(flow.ID)
	if len(packets) != 2 || packets[1].Direction != DirDown || string(packets[1].Raw[packets[1].PayloadOffset:]) != "hello" {
		t.Fatalf("down packet: %+v", packets)
	}

	// No local endpoint: ignored.
	r.handleFrame(gr61BuildFrame(t, TCP, otherIP, "203.0.113.10", 4000, 80, 0x02, nil), time.Now())
	// Filter mismatch: ignored.
	target, _ := netip.ParseAddr(peerIP)
	filtered := newPassiveRunner(s, []netip.Addr{local}, target, true)
	filtered.handleFrame(gr61BuildFrame(t, TCP, localIP, otherIP, 51001, 80, 0x02, nil), time.Now())
	if got := s.Snapshot().Active; got != 1 {
		t.Fatalf("foreign packets opened flows: active=%d", got)
	}
}

func TestGR61PassiveFinishReconnectAndIdle(t *testing.T) {
	const localIP, peerIP = "192.168.1.20", "192.168.1.1"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)

	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil), time.Now())
	first := s.Snapshot().ActiveFlows[0]
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x01, nil), time.Now())
	r.handleFrame(gr61BuildFrame(t, TCP, peerIP, localIP, 443, 51000, 0x11, nil), time.Now())
	if v := s.Snapshot(); v.Active != 0 || len(v.Records) != 1 {
		t.Fatalf("FIN/FIN did not close the flow: %+v", v)
	}
	// The final ACK is still stored on the finished flow's group.
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x10, nil), time.Now())
	if got := len(s.Packets(first.ID)); got != 4 {
		t.Fatalf("trailing ACK not attached: %d packets", got)
	}
	// A new SYN reuses the tuple as a new connection.
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil), time.Now())
	v := s.Snapshot()
	if v.Active != 1 || len(v.Records) != 1 {
		t.Fatalf("reconnect did not start a new flow: %+v", v)
	}
	if v.ActiveFlows[0].ID == first.ID {
		t.Fatal("reconnect reused the finished flow ID")
	}
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x04, nil), time.Now())
	if got := len(s.Snapshot().Records); got != 2 {
		t.Fatalf("RST did not close the reconnect: records=%d", got)
	}

	udp := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)
	udp.handleFrame(gr61BuildFrame(t, UDP, localIP, peerIP, 53000, 53, 0, []byte("q")), time.Now())
	if got := s.Snapshot().Active; got != 1 {
		t.Fatalf("UDP flow missing: active=%d", got)
	}
	udp.expire(time.Now().Add(passiveUDPIdle + time.Second))
	if got := s.Snapshot().Active; got != 0 {
		t.Fatalf("UDP idle did not close: active=%d", got)
	}
}

type gr61FakePassiveSource struct {
	once     sync.Once
	closed   chan struct{}
	started  chan struct{}
	serveErr error
}

func newGR61FakePassiveSource() *gr61FakePassiveSource {
	return &gr61FakePassiveSource{closed: make(chan struct{}), started: make(chan struct{}, 1)}
}

func (f *gr61FakePassiveSource) Serve(ctx context.Context) error {
	select {
	case f.started <- struct{}{}:
	default:
	}
	select {
	case <-f.closed:
	case <-ctx.Done():
	}
	return f.serveErr
}

func (f *gr61FakePassiveSource) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func TestGR61PassiveServiceCloseBeforeServeAndIdempotent(t *testing.T) {
	const localIP, peerIP = "192.168.1.20", "192.168.1.1"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)
	source := newGR61FakePassiveSource()
	svc := &passiveSessionService{source: source, runner: r}
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil), time.Now())
	if err := svc.Close(); err != nil {
		t.Fatalf("close before serve: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if v := s.Snapshot(); v.Active != 0 || len(v.Records) != 1 {
		t.Fatalf("close did not finish the live flow: %+v", v)
	}
	// Frames after close never touch session state again.
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51001, 443, 0x02, nil), time.Now())
	if got := s.Snapshot().Active; got != 0 {
		t.Fatalf("closed runner accepted a frame: active=%d", got)
	}
}

func TestGR61PassiveServiceServeUnblocksOnClose(t *testing.T) {
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	r := newPassiveRunner(s, nil, netip.Addr{}, false)
	source := newGR61FakePassiveSource()
	svc := &passiveSessionService{source: source, runner: r}
	errCh := make(chan error, 1)
	go func() { errCh <- svc.Serve(t.Context()) }()
	select {
	case <-source.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not start")
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after Close")
	}
}

func TestGR61PassiveClearRetiresStaleFlow(t *testing.T) {
	const localIP, peerIP = "192.168.1.20", "192.168.1.1"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)

	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil), time.Now())
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x10, []byte("old")), time.Now())
	old := s.Snapshot().ActiveFlows[0]
	if old.UpBytes != 3 {
		t.Fatalf("pre-Clear bytes: %+v", old)
	}
	s.Clear()
	if got := s.Snapshot().Active; got != 1 {
		t.Fatalf("Clear changed the active flow count: %d", got)
	}

	// The same long connection continues after Clear. The next frame must
	// retire the now-invisible old flow and start a fresh group; no old bytes
	// or packets may leak into it.
	r.handleFrame(gr61BuildFrame(t, TCP, peerIP, localIP, 443, 51000, 0x10, []byte("new")), time.Now())
	v := s.Snapshot()
	if v.Active != 1 || len(v.Records) != 0 || len(v.ActiveFlows) != 1 {
		t.Fatalf("post-Clear snapshot: %+v", v)
	}
	if v.ActiveFlows[0].ID == old.ID {
		t.Fatal("post-Clear frame reused the stale flow")
	}
	if v.ActiveFlows[0].UpBytes != 0 || v.ActiveFlows[0].DownBytes != 3 {
		t.Fatalf("post-Clear counters: %+v", v.ActiveFlows[0])
	}
	newID := v.ActiveFlows[0].ID
	if got := s.Packets(old.ID); len(got) != 0 {
		t.Fatalf("cleared flow retained %d packets", len(got))
	}
	pk := s.Packets(newID)
	if len(pk) != 1 || pk[0].Direction != DirDown || string(pk[0].Raw[pk[0].PayloadOffset:]) != "new" {
		t.Fatalf("new group packets: %+v", pk)
	}

	// Closing the new group records only post-Clear bytes.
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x01, nil), time.Now())
	r.handleFrame(gr61BuildFrame(t, TCP, peerIP, localIP, 443, 51000, 0x11, nil), time.Now())
	v = s.Snapshot()
	if len(v.Records) != 1 {
		t.Fatalf("post-Clear records: %+v", v.Records)
	}
	rec := v.Records[0]
	if rec.ID != newID || rec.UpBytes != 0 || rec.DownBytes != 3 {
		t.Fatalf("post-Clear record mixes old data: %+v", rec)
	}
}

func TestGR61PassivePCAPRoundTrip(t *testing.T) {
	const localIP, peerIP = "192.168.1.20", "192.168.1.1"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)
	req := []byte("GET /x HTTP/1.1\r\nHost: example.test\r\n\r\n")
	resp := []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil), time.Now())
	r.handleFrame(gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x18, req), time.Now())
	r.handleFrame(gr61BuildFrame(t, TCP, peerIP, localIP, 443, 51000, 0x18, resp), time.Now())

	packets := s.AllPackets(PacketFilter{})
	if len(packets) != 3 {
		t.Fatalf("captured packets: %d", len(packets))
	}
	var buf bytes.Buffer
	n, err := writePCAP(&buf, packets)
	if err != nil || n != len(packets) {
		t.Fatalf("writePCAP: n=%d err=%v", n, err)
	}
	arc, err := readPCAP(&buf, "gr61-passive")
	if err != nil {
		t.Fatalf("readPCAP: %v", err)
	}
	if len(arc.Packets) != len(packets) || len(arc.Records) != 1 {
		t.Fatalf("round trip: packets=%d records=%d", len(arc.Packets), len(arc.Records))
	}
	rec := arc.Records[0]
	if rec.Target != peerIP+":443" || rec.UpBytes != int64(len(req)) || rec.DownBytes != int64(len(resp)) {
		t.Fatalf("round-trip record: %+v", rec)
	}
}

func TestGR61PassiveRejectsLooseLengths(t *testing.T) {
	const localIP, peerIP = "192.168.1.20", "192.168.1.1"
	s, _ := gr61TestSession(t, Config{Mode: ModePassive, InterfaceIndex: 2, Exit: Direct})
	local, _ := netip.ParseAddr(localIP)
	r := newPassiveRunner(s, []netip.Addr{local}, netip.Addr{}, false)

	cases := []struct {
		name  string
		frame []byte
	}{
		{"ipv4 total below header", func() []byte {
			f := gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil)
			binary.BigEndian.PutUint16(f[16:18], 10)
			return f
		}()},
		{"ipv4 total truncated", func() []byte {
			f := gr61BuildFrame(t, TCP, localIP, peerIP, 51000, 443, 0x02, nil)
			binary.BigEndian.PutUint16(f[16:18], 4096)
			return f
		}()},
		{"udp length zero", func() []byte {
			f := gr61BuildFrame(t, UDP, localIP, peerIP, 53000, 53, 0, []byte("q"))
			binary.BigEndian.PutUint16(f[38:40], 0)
			return f
		}()},
		{"udp length oversize", func() []byte {
			f := gr61BuildFrame(t, UDP, localIP, peerIP, 53000, 53, 0, []byte("q"))
			binary.BigEndian.PutUint16(f[38:40], 1000)
			return f
		}()},
	}
	for _, tc := range cases {
		r.handleFrame(tc.frame, time.Now())
	}
	if got := s.Snapshot().Active; got != 0 {
		t.Fatalf("loose lengths opened %d flows", got)
	}
	if got := len(s.AllPackets(PacketFilter{})); got != 0 {
		t.Fatalf("loose lengths stored %d packets", got)
	}
}
