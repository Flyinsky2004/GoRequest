package capture

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"gvisor.dev/gvisor/pkg/tcpip/header"
)

func TestGR59PacketLimits(t *testing.T) {
	for _, size := range []int{1, MaxPacketCaptureBytes + 1} {
		s := &Session{}
		ps := &s.packets
		raw := bytes.Repeat([]byte{42}, size)
		for i := range MaxSessionPackets + 1 {
			g := ps.group(uint64(i/MaxFlowPackets) + 1)
			ps.add(g, PacketRecord{Raw: raw})
		}
		raw[0] = 0
		if s.PacketCount() != MaxSessionPackets || ps.bytes != MaxSessionPackets*min(size, MaxPacketCaptureBytes) || ps.bytes > MaxSessionPacketBytes {
			t.Fatalf("cap: %d packets, %d bytes", s.PacketCount(), ps.bytes)
		}
		p := s.Packets(1)
		if len(p) != MaxFlowPackets-1 || p[0].Seq != 2 || p[0].TotalLen != size || p[0].CapturedLen != min(size, MaxPacketCaptureBytes) || p[0].Raw[0] != 42 {
			t.Fatal("unexpected capture or eviction")
		}
		p[0].Raw[0] = 0
		if s.Packets(1)[0].Raw[0] != 42 {
			t.Fatal("aliased raw")
		}
		ps.add(ps.group(2), PacketRecord{Raw: raw})
		if p := s.Packets(2); len(p) != MaxFlowPackets || p[0].Seq != MaxFlowPackets+2 || p[len(p)-1].Seq != MaxSessionPackets+2 {
			t.Fatal("per-flow eviction")
		}
		if s.Packets(1)[0].Seq != 2 {
			t.Fatal("evicted other flow")
		}
		s.Clear()
		if s.PacketCount() != 0 || ps.bytes != 0 || len(s.Packets(2)) != 0 {
			t.Fatal("clear")
		}
	}
}

func gr59Flow(t *testing.T, s *Session, proto Protocol, addr string) *Flow {
	t.Helper()
	f, err := s.Begin(proto, addr)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGR59TupleAndPlainHTTP(t *testing.T) {
	s := &Session{cfg: Config{Mode: ModeTUN, TargetIPv4: stackTestTarget, Exit: Direct}, ctx: t.Context(), state: Running}
	frags := make(stackFragments)
	syn := stackTestSegment(33, 17, header.TCPFlagSyn, "")
	p, ok := frags.parse(syn, DirUp)
	if !ok || p.TCPSeq != 33 || p.TCPAck != 17 || p.TCPFlags != 2 || p.TCPWindow != 32768 || p.PayloadOffset != 40 {
		t.Fatalf("tcp: %+v", p)
	}
	s.captureIP(p)
	f := gr59Flow(t, s, TCP, stackTestTarget+":4321")
	f.bindTuple("192.0.2.20:50000")
	s.captureIP(PacketRecord{Src: p.Dst, Dst: p.Src, Direction: DirDown, L4Proto: TCP, Raw: []byte("reply")})
	up, down := f.observeTCP(DirUp, ""), f.observeTCP(DirDown, "")
	up([]byte("PO"))
	up([]byte("ST /private?q=sample HTTP/1.1\r\nHost: api."))
	if r := s.Snapshot().ActiveFlows[0]; r.Sniff == nil || r.Sniff.Host != "" || r.HasHTTP {
		t.Fatal("published an incomplete Host header")
	}
	up([]byte("example.com\r\nContent-Length: 5\r\nX-Test: top\r\n\r\nh"))
	up([]byte("elloGET /second HTTP/1.1\r\n\r\n"))
	down([]byte("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 201 Created\r\nTransfer-Encoding: chunked\r\n\r"))
	down([]byte("\n3\r\nabc\r\n2;ext=1\r"))
	down([]byte("\nde\r\n0\r\n\r\nHTTP/1.1 200 OK\r\n\r\n"))
	r := s.Snapshot().ActiveFlows[0]
	if r.PacketCount != 2 || r.AppProto != AppHTTP || !r.HasHTTP || r.Sniff == nil || r.Sniff.Host != "api.example.com" || r.Target != stackTestTarget+":4321" {
		t.Fatalf("active: %+v / %+v", r, r.Sniff)
	}
	r.Sniff.Host = "changed"
	f.Finish(5, 5, 0, nil)
	if r := s.Snapshot().Records[0]; r.Sniff.Host != "api.example.com" || r.PacketCount != 2 || r.Active {
		t.Fatal("snapshot alias or lost info")
	}
	e := s.HTTPExchange(f.ID())
	if e == nil || e.StatusCode != 201 || e.StatusText != "Created" || e.URL != "http://api.example.com/private?q=sample" || string(e.RequestBody) != "hello" || string(e.ResponseBody) != "abcde" || len(e.RequestHeaders) == 0 {
		t.Fatalf("exchange: %+v", e)
	}
	e.RequestHeaders[0].Value = "changed"
	e.ResponseBody[0] = 0
	if fresh := s.HTTPExchange(f.ID()); fresh.RequestHeaders[0].Value == "changed" || string(fresh.ResponseBody) != "abcde" {
		t.Fatal("exchange alias")
	}
	filter := PacketFilter{FlowID: f.ID(), Direction: DirUp, Endpoint: p.Dst, AppProto: AppHTTP, Query: "private", Limit: 1}
	got := s.AllPackets(filter)
	if len(got) != 1 || got[0].Seq != 1 || got[0].FlowID != f.ID() {
		t.Fatalf("filter: %+v", got)
	}
	got[0].Raw[0] = 0
	if s.Packets(f.ID())[0].Raw[0] != syn[0] {
		t.Fatal("AllPackets alias")
	}
	if strings.Contains(s.Diagnostics().Format(), "private") {
		t.Fatal("path in diagnostics")
	}
	for range MaxRecords {
		gr59Flow(t, s, TCP, stackTestTarget+":80").Finish(0, 0, 0, nil)
	}
	if s.HTTPExchange(f.ID()) != nil {
		t.Fatal("exchange retained after record eviction")
	}
}

func TestGR59UDPAndTunnel(t *testing.T) {
	s := &Session{cfg: Config{Mode: ModeTUN, TargetIPv4: stackTestTarget, Exit: Direct}, ctx: t.Context(), state: Running}
	hello := gr59Hello(true, true, "h3")
	packet := gr59Initial(t, true, append([]byte{6, 0, 0x40, byte(len(hello))}, hello...), 0)
	p, ok := make(stackFragments).parse(stackTestDatagram(string(packet)), DirUp)
	if !ok || p.PayloadOffset != 28 || p.L4Proto != UDP {
		t.Fatal("udp headers")
	}
	s.captureIP(p)
	f := gr59Flow(t, s, UDP, p.Dst)
	f.bindTuple(p.Src)
	f.observeUDP(DirUp)(packet)
	f.Finish(int64(len(packet)), 0, 0, nil)
	if r := s.Snapshot().Records[0]; r.AppProto != AppQUIC || r.Sniff == nil || r.Sniff.ALPN != "h3" || r.PacketCount != 1 || s.HTTPExchange(f.ID()) != nil {
		t.Fatalf("udp: %+v", r)
	}

	s = &Session{cfg: Config{Mode: ModeProxy, ListenPort: 8080, Exit: Direct}, ctx: t.Context(), state: Running}
	f = gr59Flow(t, s, CONNECT, "example.com:443")
	up, down := f.observeTCP(DirUp, "client"), f.observeTCP(DirDown, "client")
	data := gr59TLS(gr59Hello(true, true, "h2"))
	up(data[:5])
	up(data[5:])
	down([]byte("response"))
	down([]byte("later"))
	up([]byte("GET / HTTP/1.1\r\n\r\n"))
	f.Finish(100, 20, 0, nil)
	rec := s.Snapshot().Records[0]
	if rec.AppProto != AppHTTPS || rec.Sniff == nil || rec.Sniff.SNI != "api.example.com" || rec.HasHTTP || rec.StatusCode != 0 || s.HTTPExchange(f.ID()) != nil || strings.Contains(s.Diagnostics().Format(), "api.example.com") {
		t.Fatalf("tunnel: %+v", rec)
	}
	packets := s.Packets(f.ID())
	if len(packets) != 2 || !bytes.Equal(packets[0].Raw, data[:5]) || packets[0].AppProto != AppHTTPS || packets[1].Direction != DirDown {
		t.Fatalf("tunnel packets: %+v", packets)
	}
}

func TestGR59ProxyExchange(t *testing.T) {
	body := bytes.Repeat([]byte("x"), MaxHTTPBodyCaptureBytes+42)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(data, body) {
			t.Error("request modified")
		}
		w.Header().Add("X-Sample", "yes")
		w.WriteHeader(201)
		_, _ = w.Write(data)
	}))
	defer origin.Close()
	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: Direct})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	client := proxyTestClient(proxyTestWaitRunning(t, s))
	url := origin.URL + "/path?marker=one"
	resp, err := client.Post(url, "text/plain", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(data, body) {
		t.Fatal("response modified")
	}
	r := proxyTestWaitRecords(t, s, 1)[0]
	e := s.HTTPExchange(r.ID)
	if !r.HasHTTP || r.AppProto != AppHTTP || r.PacketCount != 2 || r.Target != origin.Listener.Addr().String() || r.StatusCode != 201 || e == nil || e.URL != url || e.StatusCode != 201 || len(e.RequestHeaders) == 0 || len(e.ResponseHeaders) == 0 || !e.RequestTruncated || !e.ResponseTruncated || len(e.RequestBody) != MaxHTTPBodyCaptureBytes || len(e.ResponseBody) != MaxHTTPBodyCaptureBytes {
		t.Fatal("missing metadata or caps")
	}
	s.Clear()
	if s.PacketCount() != 0 || s.HTTPExchange(r.ID) != nil || len(s.Snapshot().Records) != 0 || s.Diagnostics().FlowsFinished != 1 {
		t.Fatal("clear or diagnostic retention")
	}
}

func TestGR59StoreConcurrentClear(t *testing.T) {
	s := &Session{cfg: Config{Mode: ModeProxy, ListenPort: 8080, Exit: Direct}, ctx: t.Context(), state: Running}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 48 {
				f, err := s.Begin(HTTP, "example.org:80")
				if err != nil {
					t.Error(err)
					return
				}
				req := httptest.NewRequest("POST", "http://example.org/input", nil)
				f.captureRequest(req, "local")
				f.captureBody(DirUp, []byte("abc"))
				s.HTTPExchange(f.ID())
				s.Packets(f.ID())
				s.AllPackets(PacketFilter{Limit: 2})
				f.Finish(3, 0, 200, nil)
			}
		})
	}
	wg.Go(func() {
		for range 48 {
			s.Snapshot()
			s.PacketCount()
			s.Clear()
		}
	})
	wg.Wait()
	f := gr59Flow(t, s, HTTP, "example.org:80")
	s.Clear()
	f.captureRequest(httptest.NewRequest("GET", "http://example.org/", nil), "local")
	f.Finish(0, 0, 200, nil)
	if s.PacketCount() != 0 || len(s.Snapshot().Records) != 0 || s.HTTPExchange(f.ID()) != nil {
		t.Fatal("stale publication")
	}
}
