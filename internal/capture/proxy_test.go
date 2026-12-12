package capture

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func proxyTestFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate loopback port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func proxyTestWaitRunning(t *testing.T, s *Session) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := s.Snapshot()
		switch snap.State {
		case Running:
			return snap.ListenAddr
		case Failed, Stopped:
			t.Fatalf("session ended before Running: state=%s err=%v", snap.State, snap.Error)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session did not reach Running; last state=%s", s.Snapshot().State)
	return ""
}

func proxyTestWaitRecords(t *testing.T, s *Session, want int) []Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recs := s.Snapshot().Records
		if len(recs) >= want {
			return recs
		}
		time.Sleep(5 * time.Millisecond)
	}
	recs := s.Snapshot().Records
	t.Fatalf("got %d records, want at least %d", len(recs), want)
	return nil
}

func proxyTestClient(proxyAddr string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:              http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr}),
			DisableCompression: true,
			DisableKeepAlives:  true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Timeout: 5 * time.Second,
	}
}

func proxyTestRawHTTP(t *testing.T, addr, rawReq, method string) (*http.Response, string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(conn, rawReq); err != nil {
		t.Fatalf("write raw request: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil {
		t.Fatalf("read raw response: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read raw response body: %v", err)
	}
	return resp, string(body)
}

func proxyTestStartEchoServer(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	var hits atomic.Int64
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
				_ = closeWrite(conn)
			}(c)
		}
	}()
	return ln.Addr().String(), &hits
}

type proxyTestHTTPUpstream struct {
	addr       string
	hits       atomic.Int64
	lastAuth   atomic.Value
	lastReqURI atomic.Value
}

func proxyTestStartHTTPUpstream(t *testing.T, earlyConnectPayload string, reject bool) *proxyTestHTTPUpstream {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock http upstream: %v", err)
	}
	u := &proxyTestHTTPUpstream{addr: ln.Addr().String()}
	u.lastAuth.Store("")
	u.lastReqURI.Store("")

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				u.hits.Add(1)
				u.lastAuth.Store(req.Header.Get("Proxy-Authorization"))
				u.lastReqURI.Store(req.RequestURI)

				if reject {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
					return
				}
				if req.Method == http.MethodConnect {
					remote, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", req.RequestURI)
					if err != nil {
						_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
						return
					}
					if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"+earlyConnectPayload); err != nil {
						_ = remote.Close()
						return
					}
					_, _, _ = Relay(ctx, c, remote, br)
					return
				}

				req.RequestURI = ""
				tr := &http.Transport{
					DisableCompression: true,
				}
				defer tr.CloseIdleConnections()
				resp, err := tr.RoundTrip(req.WithContext(ctx))
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
					return
				}
				defer resp.Body.Close()
				_ = resp.Write(c)
			}(conn)
		}
	}()
	return u
}

type proxyTestSOCKS5Upstream struct {
	addr string
	hits atomic.Int64
}

func proxyTestStartSOCKS5Upstream(t *testing.T, earlyPayload string, rejectAuth bool) *proxyTestSOCKS5Upstream {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5 upstream: %v", err)
	}
	u := &proxyTestSOCKS5Upstream{addr: ln.Addr().String()}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				u.hits.Add(1)

				var hdr [2]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 5 {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				if rejectAuth {
					_, _ = c.Write([]byte{5, 0xff})
					return
				}
				if _, err := c.Write([]byte{5, 0}); err != nil {
					return
				}

				var reqHdr [4]byte
				if _, err := io.ReadFull(c, reqHdr[:]); err != nil || reqHdr[0] != 5 || reqHdr[1] != 1 {
					return
				}
				var host string
				switch reqHdr[3] {
				case 1:
					var ip [4]byte
					if _, err := io.ReadFull(c, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				case 3:
					var lnBuf [1]byte
					if _, err := io.ReadFull(c, lnBuf[:]); err != nil {
						return
					}
					dom := make([]byte, lnBuf[0])
					if _, err := io.ReadFull(c, dom); err != nil {
						return
					}
					host = string(dom)
				case 4:
					var ip [16]byte
					if _, err := io.ReadFull(c, ip[:]); err != nil {
						return
					}
					host = net.IP(ip[:]).String()
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(c, portBuf[:]); err != nil {
					return
				}
				port := binary.BigEndian.Uint16(portBuf[:])
				target := net.JoinHostPort(host, strconv.Itoa(int(port)))

				remote, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", target)
				if err != nil {
					_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				reply := append([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}, earlyPayload...)
				if _, err := c.Write(reply); err != nil {
					_ = remote.Close()
					return
				}
				_, _, _ = Relay(ctx, c, remote, nil)
			}(conn)
		}
	}()
	return u
}

func TestProxyRegisteredAndLifecycle(t *testing.T) {
	if installed.proxy == nil {
		t.Fatal("proxy backend not registered by init")
	}
	port := proxyTestFreePort(t)
	cfg := Config{Mode: ModeProxy, ListenPort: port, Exit: Direct}

	s1, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatalf("Start session 1: %v", err)
	}
	listenAddr := proxyTestWaitRunning(t, s1)
	if want := cfg.ListenAddr(); listenAddr != want {
		t.Fatalf("ListenAddr = %q, want %q", listenAddr, want)
	}
	if err := s1.Stop(); err != nil {
		t.Fatalf("Stop session 1: %v", err)
	}
	snap1 := s1.Snapshot()
	if snap1.State != Stopped || snap1.ListenAddr != "" || snap1.Active != 0 {
		t.Fatalf("unexpected stopped snapshot: %+v", snap1)
	}

	// Reusing the same loopback port in a fresh session must succeed cleanly.
	s2, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatalf("Start session 2: %v", err)
	}
	defer s2.Stop()
	if got := proxyTestWaitRunning(t, s2); got != cfg.ListenAddr() {
		t.Fatalf("session 2 ListenAddr = %q, want %q", got, cfg.ListenAddr())
	}
	if recs := s2.Snapshot().Records; len(recs) != 0 {
		t.Fatalf("session 2 polluted with %d records", len(recs))
	}
}

func TestProxyOpenCancelAndCloseBeforeServe(t *testing.T) {
	port := proxyTestFreePort(t)
	cfg := Config{Mode: ModeProxy, ListenPort: port, Exit: Direct}
	s := &Session{cfg: cfg, ctx: t.Context(), state: Starting}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if svc, err := openProxy(canceled, s); svc != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("openProxy(canceled) = (%v, %v), want (nil, context.Canceled)", svc, err)
	}

	svc, err := openProxy(t.Context(), s)
	if err != nil || svc == nil {
		t.Fatalf("openProxy failed: (%v, %v)", svc, err)
	}
	// Closing before Serve starts must still release the bound listener and unblock Serve.
	if err := svc.Close(); err != nil {
		t.Fatalf("Close before Serve: %v", err)
	}
	if err := svc.Serve(t.Context()); err != nil {
		t.Fatalf("Serve after Close: %v", err)
	}

	ln, err := net.Listen("tcp4", cfg.ListenAddr())
	if err != nil {
		t.Fatalf("listener not released after Close before Serve: %v", err)
	}
	_ = ln.Close()
}

func TestProxyListenPortConflict(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port

	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: port, Exit: Direct})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-s.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("port conflict session did not terminate")
	}
	if err := s.Stop(); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("Stop error = %v, want %v", err, ErrProxyUnavailable)
	}
	if snap := s.Snapshot(); snap.State != Failed || snap.ListenAddr != "" {
		t.Fatalf("unexpected failed snapshot: %+v", snap)
	}
}

func TestProxyHTTPThreeExits(t *testing.T) {
	const (
		proxyAuthMarker = "Basic dGVzdDp0ZXN0"
		originAuth      = "Bearer origin-demo-value"
	)

	for _, exit := range []Exit{Direct, HTTPProxy, SOCKS5} {
		t.Run(string(exit), func(t *testing.T) {
			var (
				gotRawURI     atomic.Value
				gotProxyAuth  atomic.Value
				gotOriginAuth atomic.Value
				gotHopHeader  atomic.Value
				gotForwarded  atomic.Value
				gotReqRepeat  atomic.Value
			)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotRawURI.Store(r.RequestURI)
				gotProxyAuth.Store(r.Header.Get("Proxy-Authorization"))
				gotOriginAuth.Store(r.Header.Get("Authorization"))
				gotHopHeader.Store(r.Header.Get("X-Hop-Drop"))
				gotForwarded.Store(r.Header.Get("X-Forwarded-For") + r.Header.Get("X-Forwarded-Host") + r.Header.Get("X-Forwarded-Proto") + r.Header.Get("Forwarded"))
				gotReqRepeat.Store(strings.Join(r.Header.Values("X-Req-Repeat"), "|"))

				body, _ := io.ReadAll(r.Body)
				w.Header().Add("Set-Cookie", "a=1; Path=/")
				w.Header().Add("Set-Cookie", "b=2; Path=/")
				w.Header().Add("X-Resp-Repeat", "first")
				w.Header().Add("X-Resp-Repeat", "second")
				w.Header().Set("Proxy-Authenticate", `Basic realm="upstream-drop"`)
				w.Header().Set("Connection", "X-Resp-Hop")
				w.Header().Set("X-Resp-Hop", "must-strip")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("echo:"))
				_, _ = w.Write(body)
			}))
			defer origin.Close()

			originURL, _ := url.Parse(origin.URL)
			cfg := Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: exit}
			var httpUp *proxyTestHTTPUpstream
			var socksUp *proxyTestSOCKS5Upstream
			switch exit {
			case HTTPProxy:
				httpUp = proxyTestStartHTTPUpstream(t, "", false)
				cfg.Upstream = httpUp.addr
			case SOCKS5:
				socksUp = proxyTestStartSOCKS5Upstream(t, "", false)
				cfg.Upstream = socksUp.addr
			}

			s, err := Start(t.Context(), cfg)
			if err != nil {
				t.Fatalf("Start(%s): %v", exit, err)
			}
			defer s.Stop()
			proxyAddr := proxyTestWaitRunning(t, s)

			// Send chunked POST with raw-encoded URL, repeated headers, hop headers and Proxy-Authorization.
			payload := "chunked-body-payload"
			pr, pw := io.Pipe()
			defer pr.Close()
			go func() {
				_, _ = io.WriteString(pw, payload[:7])
				_, _ = io.WriteString(pw, payload[7:])
				_ = pw.Close()
			}()

			reqURL := &url.URL{
				Scheme:   "http",
				Host:     originURL.Host,
				Path:     "/a/b",
				RawPath:  "/a%2Fb",
				RawQuery: "k=v%261&q=query-marker",
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, reqURL.String(), pr)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.URL = reqURL
			req.ContentLength = -1
			req.Header.Set("Proxy-Authorization", proxyAuthMarker)
			req.Header.Set("Authorization", originAuth)
			req.Header.Set("Connection", "keep-alive, X-Hop-Drop")
			req.Header.Set("X-Hop-Drop", "strip-me")
			req.Header.Add("X-Req-Repeat", "one")
			req.Header.Add("X-Req-Repeat", "two")

			resp, err := proxyTestClient(proxyAddr).Do(req)
			if err != nil {
				t.Fatalf("Do(%s): %v", exit, err)
			}
			respBody, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("status = %d, want 201", resp.StatusCode)
			}
			wantBody := "echo:" + payload
			if string(respBody) != wantBody {
				t.Fatalf("body = %q, want %q", string(respBody), wantBody)
			}
			if got := gotRawURI.Load().(string); got != "/a%2Fb?k=v%261&q=query-marker" {
				t.Fatalf("origin URI = %q, want raw encoded URI", got)
			}
			if got := gotProxyAuth.Load().(string); got != "" {
				t.Fatalf("Proxy-Authorization leaked to origin: %q", got)
			}
			if got := gotOriginAuth.Load().(string); got != originAuth {
				t.Fatalf("origin Authorization = %q, want %q", got, originAuth)
			}
			if got := gotHopHeader.Load().(string); got != "" {
				t.Fatalf("Connection-nominated hop header leaked: %q", got)
			}
			if got := gotForwarded.Load().(string); got != "" {
				t.Fatalf("reverse-proxy forwarding header injected: %q", got)
			}
			if got := gotReqRepeat.Load().(string); got != "one|two" {
				t.Fatalf("repeated request headers = %q, want one|two", got)
			}
			if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 2 {
				t.Fatalf("repeated Set-Cookie count = %d, want 2", len(cookies))
			}
			if vals := resp.Header.Values("X-Resp-Repeat"); len(vals) != 2 || vals[0] != "first" || vals[1] != "second" {
				t.Fatalf("repeated response headers = %v", vals)
			}
			if resp.Header.Get("Proxy-Authenticate") != "" || resp.Header.Get("X-Resp-Hop") != "" {
				t.Fatalf("response hop-by-hop headers not stripped: %v", resp.Header)
			}

			if httpUp != nil {
				if httpUp.hits.Load() != 1 {
					t.Fatalf("HTTP upstream hits = %d, want 1", httpUp.hits.Load())
				}
				if got := httpUp.lastAuth.Load().(string); got != "" {
					t.Fatalf("Proxy-Authorization leaked to HTTP upstream: %q", got)
				}
				if got := httpUp.lastReqURI.Load().(string); !strings.HasPrefix(got, "http://"+originURL.Host+"/a%2Fb") {
					t.Fatalf("HTTP upstream URI = %q, want absolute-form", got)
				}
			}
			if socksUp != nil && socksUp.hits.Load() != 1 {
				t.Fatalf("SOCKS5 upstream hits = %d, want 1", socksUp.hits.Load())
			}

			recs := proxyTestWaitRecords(t, s, 1)
			rec := recs[0]
			if rec.Mode != ModeProxy || rec.Exit != exit || rec.Protocol != HTTP || rec.Target != originURL.Host ||
				rec.StatusCode != http.StatusCreated || rec.Error != nil ||
				rec.UpBytes != int64(len(payload)) || rec.DownBytes != int64(len(wantBody)) {
				t.Fatalf("unexpected HTTP record: %+v", rec)
			}
		})
	}
}

func TestProxyConnectThreeExitsAndBufferedBytes(t *testing.T) {
	echoAddr, _ := proxyTestStartEchoServer(t)

	for _, tc := range []struct {
		exit          Exit
		earlyUpstream string
	}{
		{exit: Direct},
		{exit: HTTPProxy, earlyUpstream: "early-http|"},
		{exit: SOCKS5, earlyUpstream: "early-socks5|"},
	} {
		t.Run(string(tc.exit), func(t *testing.T) {
			cfg := Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: tc.exit}
			var httpUp *proxyTestHTTPUpstream
			switch tc.exit {
			case HTTPProxy:
				httpUp = proxyTestStartHTTPUpstream(t, tc.earlyUpstream, false)
				cfg.Upstream = httpUp.addr
			case SOCKS5:
				cfg.Upstream = proxyTestStartSOCKS5Upstream(t, tc.earlyUpstream, false).addr
			}

			s, err := Start(t.Context(), cfg)
			if err != nil {
				t.Fatalf("Start(%s): %v", tc.exit, err)
			}
			defer s.Stop()
			proxyAddr := proxyTestWaitRunning(t, s)

			conn, err := net.DialTimeout("tcp4", proxyAddr, 2*time.Second)
			if err != nil {
				t.Fatalf("dial proxy: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

			const firstPayload = "pipelined-first-bytes|"
			const secondPayload = "second-tunnel-chunk"
			rawConnect := "CONNECT " + echoAddr + " HTTP/1.1\r\n" +
				"Host: " + echoAddr + "\r\n" +
				"Proxy-Authorization: Basic dGVzdDp0ZXN0\r\n" +
				"\r\n" + firstPayload
			if _, err := io.WriteString(conn, rawConnect); err != nil {
				t.Fatalf("write CONNECT: %v", err)
			}

			br := bufio.NewReader(conn)
			resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
			if err != nil {
				t.Fatalf("read CONNECT response: %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("CONNECT status = %d, want 200", resp.StatusCode)
			}

			if _, err := io.WriteString(conn, secondPayload); err != nil {
				t.Fatalf("write tunnel payload: %v", err)
			}
			if err := closeWrite(conn); err != nil {
				t.Fatalf("half-close client: %v", err)
			}

			got, err := io.ReadAll(br)
			if err != nil {
				t.Fatalf("read tunnel echo: %v", err)
			}
			want := tc.earlyUpstream + firstPayload + secondPayload
			if string(got) != want {
				t.Fatalf("tunnel bytes = %q, want %q", string(got), want)
			}

			if httpUp != nil && httpUp.lastAuth.Load().(string) != "" {
				t.Fatalf("Proxy-Authorization leaked on CONNECT upstream")
			}

			recs := proxyTestWaitRecords(t, s, 1)
			rec := recs[0]
			wantUp := int64(len(firstPayload) + len(secondPayload))
			wantDown := int64(len(want))
			if rec.Protocol != CONNECT || rec.Exit != tc.exit || rec.Target != echoAddr ||
				rec.StatusCode != 0 || rec.Error != nil ||
				rec.UpBytes != wantUp || rec.DownBytes != wantDown {
				t.Fatalf("unexpected CONNECT record: %+v", rec)
			}
		})
	}
}

func TestProxyUpstreamFailureNoDirectFallback(t *testing.T) {
	var originHits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originHits.Add(1)
		_, _ = io.WriteString(w, "direct-must-not-run")
	}))
	t.Cleanup(func() {
		origin.CloseClientConnections()
		origin.Close()
	})
	originURL, _ := url.Parse(origin.URL)

	closedPort := proxyTestFreePort(t)
	closedAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(closedPort))
	rejectHTTP := proxyTestStartHTTPUpstream(t, "", true)
	rejectSOCKS := proxyTestStartSOCKS5Upstream(t, "", true)

	for _, tc := range []struct {
		name           string
		exit           Exit
		upstream       string
		wantHTTPStatus int
		wantHTTPErr    error
	}{
		{name: "http-closed", exit: HTTPProxy, upstream: closedAddr, wantHTTPStatus: 0, wantHTTPErr: ErrDial},
		{name: "http-reject", exit: HTTPProxy, upstream: rejectHTTP.addr, wantHTTPStatus: http.StatusBadGateway, wantHTTPErr: nil},
		{name: "socks5-closed", exit: SOCKS5, upstream: closedAddr, wantHTTPStatus: 0, wantHTTPErr: ErrDial},
		{name: "socks5-reject", exit: SOCKS5, upstream: rejectSOCKS.addr, wantHTTPStatus: 0, wantHTTPErr: ErrDial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: tc.exit, Upstream: tc.upstream}
			s, err := Start(t.Context(), cfg)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer s.Stop()
			proxyAddr := proxyTestWaitRunning(t, s)

			resp, err := proxyTestClient(proxyAddr).Get(origin.URL + "/check")
			if err != nil {
				t.Fatalf("HTTP Get: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("HTTP status = %d, want 502", resp.StatusCode)
			}

			rawConn := "CONNECT " + originURL.Host + " HTTP/1.1\r\nHost: " + originURL.Host + "\r\n\r\n"
			cResp, cBody := proxyTestRawHTTP(t, proxyAddr, rawConn, http.MethodConnect)
			if cResp.StatusCode != http.StatusBadGateway {
				t.Fatalf("CONNECT status = %d, want 502 (body=%q)", cResp.StatusCode, cBody)
			}

			if originHits.Load() != 0 {
				t.Fatalf("origin was contacted directly (%d hits) despite upstream failure", originHits.Load())
			}
			recs := proxyTestWaitRecords(t, s, 2)
			for _, rec := range recs {
				switch rec.Protocol {
				case HTTP:
					if rec.StatusCode != tc.wantHTTPStatus || !errors.Is(rec.Error, tc.wantHTTPErr) {
						t.Fatalf("HTTP record = %+v, want status=%d err=%v", rec, tc.wantHTTPStatus, tc.wantHTTPErr)
					}
				case CONNECT:
					if !errors.Is(rec.Error, ErrDial) || rec.StatusCode != 0 {
						t.Fatalf("CONNECT record = %+v, want status=0 err=ErrDial", rec)
					}
				}
			}
		})
	}
}

func TestProxyHTTPSemanticsNoRedirectNoDecompressAndTrailers(t *testing.T) {
	var (
		finalHits     atomic.Int64
		gotGzipAccept atomic.Value
		gotGzipUA     atomic.Value
		releaseChunk2 = make(chan struct{})
		releaseOnce   sync.Once
	)
	closeRelease := func() {
		releaseOnce.Do(func() { close(releaseChunk2) })
	}

	var gzipBuf bytes.Buffer
	gz := gzip.NewWriter(&gzipBuf)
	_, _ = gz.Write([]byte("compressed-origin-body"))
	_ = gz.Close()
	rawGzip := gzipBuf.Bytes()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			w.Header().Set("Location", "http://"+r.Host+"/final")
			w.WriteHeader(http.StatusFound)
		case "/final":
			finalHits.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/gzip":
			gotGzipAccept.Store(r.Header.Get("Accept-Encoding"))
			gotGzipUA.Store(r.Header.Get("User-Agent"))
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawGzip)
		case "/no-ct":
			w.Header()["Content-Type"] = nil
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "<html>no-sniff</html>")
		case "/head":
			w.Header().Set("Content-Length", "4096")
			w.WriteHeader(http.StatusOK)
		case "/nocontent":
			w.WriteHeader(http.StatusNoContent)
		case "/stream-trailer":
			w.Header().Set("Trailer", "X-Proxy-Trailer")
			w.Header().Set("Proxy-Authenticate", `Basic realm="strip"`)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "chunk-one|")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-releaseChunk2:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, "chunk-two")
			w.Header().Set("X-Proxy-Trailer", "trailer-ok")
		}
	}))
	t.Cleanup(func() {
		closeRelease()
		origin.CloseClientConnections()
		origin.Close()
	})
	originURL, _ := url.Parse(origin.URL)

	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: Direct})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Stop()
	proxyAddr := proxyTestWaitRunning(t, s)
	client := proxyTestClient(proxyAddr)

	// 1. Redirect is forwarded verbatim, never followed.
	rRedir, err := client.Get(origin.URL + "/redirect")
	if err != nil {
		t.Fatalf("GET /redirect: %v", err)
	}
	_ = rRedir.Body.Close()
	if rRedir.StatusCode != http.StatusFound || rRedir.Header.Get("Location") != "http://"+originURL.Host+"/final" {
		t.Fatalf("unexpected redirect response: status=%d location=%q", rRedir.StatusCode, rRedir.Header.Get("Location"))
	}
	if finalHits.Load() != 0 {
		t.Fatalf("proxy followed redirect (%d hits)", finalHits.Load())
	}

	// 2. Gzip body is not transparently decompressed and no default UA/Accept-Encoding injected.
	rawReq := "GET " + origin.URL + "/gzip HTTP/1.1\r\nHost: " + originURL.Host + "\r\nConnection: close\r\n\r\n"
	rGzip, gzipRespBody := proxyTestRawHTTP(t, proxyAddr, rawReq, http.MethodGet)
	if rGzip.StatusCode != http.StatusOK || rGzip.Header.Get("Content-Encoding") != "gzip" || !bytes.Equal([]byte(gzipRespBody), rawGzip) {
		t.Fatalf("gzip response altered: status=%d ce=%q len=%d want=%d", rGzip.StatusCode, rGzip.Header.Get("Content-Encoding"), len(gzipRespBody), len(rawGzip))
	}
	if got := gotGzipAccept.Load().(string); got != "" {
		t.Fatalf("proxy injected Accept-Encoding: %q", got)
	}
	if got := gotGzipUA.Load().(string); got != "" {
		t.Fatalf("proxy injected User-Agent: %q", got)
	}

	// 3. Missing Content-Type is not sniffed/synthesized.
	rNoCT, err := client.Get(origin.URL + "/no-ct")
	if err != nil {
		t.Fatalf("GET /no-ct: %v", err)
	}
	_ = rNoCT.Body.Close()
	if ct := rNoCT.Header.Get("Content-Type"); ct != "" {
		t.Fatalf("proxy sniffed Content-Type: %q", ct)
	}

	// 4. HEAD and 204 return zero response body bytes.
	rHead, err := client.Head(origin.URL + "/head")
	if err != nil {
		t.Fatalf("HEAD /head: %v", err)
	}
	headBody, _ := io.ReadAll(rHead.Body)
	_ = rHead.Body.Close()
	if rHead.StatusCode != http.StatusOK || len(headBody) != 0 || rHead.Header.Get("Content-Length") != "4096" {
		t.Fatalf("HEAD response mismatch: status=%d cl=%q bodyLen=%d", rHead.StatusCode, rHead.Header.Get("Content-Length"), len(headBody))
	}
	r204, err := client.Get(origin.URL + "/nocontent")
	if err != nil {
		t.Fatalf("GET /nocontent: %v", err)
	}
	_ = r204.Body.Close()
	if r204.StatusCode != http.StatusNoContent {
		t.Fatalf("204 status = %d", r204.StatusCode)
	}

	// 5. Chunked streaming flushes before EOF and forwards trailers without hop headers.
	reqStream, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, origin.URL+"/stream-trailer", nil)
	reqStream.Header.Set("Te", "trailers")
	rStream, err := client.Do(reqStream)
	if err != nil {
		t.Fatalf("GET /stream-trailer: %v", err)
	}
	defer rStream.Body.Close()
	if rStream.Header.Get("Proxy-Authenticate") != "" {
		t.Fatalf("Proxy-Authenticate leaked on streaming response")
	}
	firstChunk := make([]byte, len("chunk-one|"))
	if _, err := io.ReadFull(rStream.Body, firstChunk); err != nil {
		t.Fatalf("read streamed chunk 1 before chunk 2 released: %v", err)
	}
	closeRelease()
	rest, err := io.ReadAll(rStream.Body)
	if err != nil {
		t.Fatalf("read streamed chunk 2: %v", err)
	}
	if string(firstChunk)+string(rest) != "chunk-one|chunk-two" {
		t.Fatalf("streamed body = %q", string(firstChunk)+string(rest))
	}
	if got := rStream.Trailer.Get("X-Proxy-Trailer"); got != "trailer-ok" {
		t.Fatalf("response trailer = %q, want trailer-ok", got)
	}
}

func TestProxyRejectsUpgradeAnd101(t *testing.T) {
	var originHits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		origin.CloseClientConnections()
		origin.Close()
	})
	originURL, _ := url.Parse(origin.URL)

	// Raw TCP origin that unexpectedly replies 101 Switching Protocols.
	raw101Ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 101 origin: %v", err)
	}
	var raw101WG sync.WaitGroup
	t.Cleanup(func() {
		_ = raw101Ln.Close()
		raw101WG.Wait()
	})
	raw101WG.Add(1)
	go func() {
		defer raw101WG.Done()
		for {
			c, err := raw101Ln.Accept()
			if err != nil {
				return
			}
			raw101WG.Add(1)
			go func(conn net.Conn) {
				defer raw101WG.Done()
				defer conn.Close()
				br := bufio.NewReader(conn)
				_, _ = http.ReadRequest(br)
				_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: custom\r\nConnection: Upgrade\r\n\r\n")
			}(c)
		}
	}()

	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: Direct})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Stop()
	proxyAddr := proxyTestWaitRunning(t, s)

	for _, raw := range []string{
		"GET " + origin.URL + "/ws HTTP/1.1\r\nHost: " + originURL.Host + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n",
		"GET " + origin.URL + "/h2c HTTP/1.1\r\nHost: " + originURL.Host + "\r\nUpgrade: h2c\r\n\r\n",
		"GET " + origin.URL + "/bare HTTP/1.1\r\nHost: " + originURL.Host + "\r\nConnection: keep-alive, upgrade\r\n\r\n",
	} {
		resp, body := proxyTestRawHTTP(t, proxyAddr, raw, http.MethodGet)
		if resp.StatusCode != http.StatusNotImplemented {
			t.Fatalf("upgrade status = %d, want 501 (body=%q)", resp.StatusCode, body)
		}
	}
	if originHits.Load() != 0 {
		t.Fatalf("origin contacted on unsupported upgrade (%d hits)", originHits.Load())
	}

	raw101Req := "GET http://" + raw101Ln.Addr().String() + "/switch HTTP/1.1\r\nHost: " + raw101Ln.Addr().String() + "\r\nConnection: close\r\n\r\n"
	resp101, _ := proxyTestRawHTTP(t, proxyAddr, raw101Req, http.MethodGet)
	if resp101.StatusCode != http.StatusBadGateway {
		t.Fatalf("unexpected 101 status = %d, want 502", resp101.StatusCode)
	}

	recs := proxyTestWaitRecords(t, s, 4)
	for _, rec := range recs {
		if rec.StatusCode != 0 || !errors.Is(rec.Error, ErrTransfer) {
			t.Fatalf("expected StatusCode=0 and ErrTransfer for rejected upgrade/101, got %+v", rec)
		}
	}
}

func TestProxyValidationLoopsAndRedaction(t *testing.T) {
	const (
		authMarker     = "proxy-auth-marker"
		queryMarker    = "query-secret-marker"
		userinfoMarker = "userinfo-secret-marker"
	)

	upstream := proxyTestStartHTTPUpstream(t, "", false)
	listenPort := proxyTestFreePort(t)
	cfg := Config{Mode: ModeProxy, ListenPort: listenPort, Exit: HTTPProxy, Upstream: upstream.addr}
	s, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Stop()
	proxyAddr := proxyTestWaitRunning(t, s)

	upHost, upPort, _ := net.SplitHostPort(upstream.addr)
	mappedUpstream := "[::ffff:" + upHost + "]:" + upPort
	listenPortStr := strconv.Itoa(listenPort)

	cases := []struct {
		name       string
		method     string
		rawReq     string
		wantStatus int
		wantErr    error
	}{
		{
			name:       "origin-form-http",
			method:     http.MethodGet,
			rawReq:     "GET /path?token=" + queryMarker + " HTTP/1.1\r\nHost: example.org\r\nProxy-Authorization: Basic " + authMarker + "\r\nConnection: close\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "https-scheme-plain-http",
			method:     http.MethodGet,
			rawReq:     "GET https://example.org/secret?k=" + queryMarker + " HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "userinfo-http",
			method:     http.MethodGet,
			rawReq:     "GET http://user:" + userinfoMarker + "@example.org/path HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "connect-missing-port",
			method:     http.MethodConnect,
			rawReq:     "CONNECT example.org HTTP/1.1\r\nHost: example.org\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "connect-with-path",
			method:     http.MethodConnect,
			rawReq:     "CONNECT example.org:443/" + queryMarker + " HTTP/1.1\r\nHost: example.org:443\r\n\r\n",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "connect-with-body",
			method:     http.MethodConnect,
			rawReq:     "CONNECT example.org:443 HTTP/1.1\r\nHost: example.org:443\r\nContent-Length: 4\r\n\r\nbody",
			wantStatus: http.StatusBadRequest,
			wantErr:    ErrTarget,
		},
		{
			name:       "self-loop-http-ip",
			method:     http.MethodGet,
			rawReq:     "GET http://127.0.0.1:" + listenPortStr + "/?q=" + queryMarker + " HTTP/1.1\r\nHost: 127.0.0.1:" + listenPortStr + "\r\nConnection: close\r\n\r\n",
			wantStatus: http.StatusForbidden,
			wantErr:    ErrLoop,
		},
		{
			name:       "self-loop-connect-dns",
			method:     http.MethodConnect,
			rawReq:     "CONNECT localhost:" + listenPortStr + " HTTP/1.1\r\nHost: localhost:" + listenPortStr + "\r\n\r\n",
			wantStatus: http.StatusForbidden,
			wantErr:    ErrLoop,
		},
		{
			name:       "upstream-loop-http",
			method:     http.MethodGet,
			rawReq:     "GET http://" + upstream.addr + "/x HTTP/1.1\r\nHost: " + upstream.addr + "\r\nConnection: close\r\n\r\n",
			wantStatus: http.StatusForbidden,
			wantErr:    ErrLoop,
		},
		{
			name:       "upstream-loop-mapped-connect",
			method:     http.MethodConnect,
			rawReq:     "CONNECT " + mappedUpstream + " HTTP/1.1\r\nHost: " + mappedUpstream + "\r\n\r\n",
			wantStatus: http.StatusForbidden,
			wantErr:    ErrLoop,
		},
	}

	for _, tc := range cases {
		resp, body := proxyTestRawHTTP(t, proxyAddr, tc.rawReq, tc.method)
		if resp.StatusCode != tc.wantStatus {
			t.Errorf("%s: status = %d, want %d (body=%q)", tc.name, resp.StatusCode, tc.wantStatus, body)
		}
		for _, secret := range []string{authMarker, queryMarker, userinfoMarker} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: response body leaked marker %q", tc.name, secret)
			}
		}
	}

	if upstream.hits.Load() != 0 {
		t.Fatalf("upstream received %d requests for invalid/loop traffic", upstream.hits.Load())
	}

	recs := proxyTestWaitRecords(t, s, len(cases))
	for i, tc := range cases {
		rec := recs[i]
		if !errors.Is(rec.Error, tc.wantErr) {
			t.Errorf("%s: record error = %v, want %v", tc.name, rec.Error, tc.wantErr)
		}
		if rec.StatusCode != 0 {
			t.Errorf("%s: refused record StatusCode = %d, want 0", tc.name, rec.StatusCode)
		}
		if errors.Is(tc.wantErr, ErrTarget) && rec.Target != "" {
			t.Errorf("%s: invalid target stored in record: %q", tc.name, rec.Target)
		}
		for _, secret := range []string{authMarker, queryMarker, userinfoMarker} {
			if strings.Contains(rec.Target, secret) || (rec.Error != nil && strings.Contains(rec.Error.Error(), secret)) {
				t.Errorf("%s: record leaked marker %q: %+v", tc.name, secret, rec)
			}
		}
	}
}

func TestProxyTimeouts(t *testing.T) {
	// 1. Stalled upstream proxy handshake times out CONNECT with 504 + context.DeadlineExceeded.
	blackholeLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	var bhConns sync.WaitGroup
	bhDone := make(chan struct{})
	t.Cleanup(func() {
		close(bhDone)
		_ = blackholeLn.Close()
		bhConns.Wait()
	})
	bhConns.Add(1)
	go func() {
		defer bhConns.Done()
		for {
			c, err := blackholeLn.Accept()
			if err != nil {
				return
			}
			bhConns.Add(1)
			go func(conn net.Conn) {
				defer bhConns.Done()
				defer conn.Close()
				<-bhDone
			}(c)
		}
	}()

	fastBackend := backends{
		proxy: func(ctx context.Context, s *Session) (Service, error) {
			svc, err := openProxy(ctx, s)
			if err != nil {
				return nil, err
			}
			ps := svc.(*proxyService)
			ps.dialTimeout = 150 * time.Millisecond
			ps.responseHeaderTimeout = 150 * time.Millisecond
			return ps, nil
		},
	}

	sConn, err := fastBackend.start(t.Context(), Config{
		Mode:       ModeProxy,
		ListenPort: proxyTestFreePort(t),
		Exit:       HTTPProxy,
		Upstream:   blackholeLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("start CONNECT timeout session: %v", err)
	}
	defer sConn.Stop()
	connProxyAddr := proxyTestWaitRunning(t, sConn)

	cResp, cBody := proxyTestRawHTTP(t, connProxyAddr, "CONNECT 192.0.2.10:443 HTTP/1.1\r\nHost: 192.0.2.10:443\r\n\r\n", http.MethodConnect)
	if cResp.StatusCode != http.StatusGatewayTimeout || cBody != "capture gateway timeout\n" {
		t.Fatalf("CONNECT timeout response = (%d, %q), want (504, capture gateway timeout)", cResp.StatusCode, cBody)
	}
	connRecs := proxyTestWaitRecords(t, sConn, 1)
	if !errors.Is(connRecs[0].Error, context.DeadlineExceeded) || connRecs[0].StatusCode != 0 {
		t.Fatalf("CONNECT timeout record = %+v", connRecs[0])
	}

	// 2. Stalled HTTP origin response headers time out with 504 + context.DeadlineExceeded.
	slowOrigin := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(func() {
		slowOrigin.CloseClientConnections()
		slowOrigin.Close()
	})

	sHTTP, err := fastBackend.start(t.Context(), Config{
		Mode:       ModeProxy,
		ListenPort: proxyTestFreePort(t),
		Exit:       Direct,
	})
	if err != nil {
		t.Fatalf("start HTTP timeout session: %v", err)
	}
	defer sHTTP.Stop()
	httpProxyAddr := proxyTestWaitRunning(t, sHTTP)

	// 2. Stalled HTTP origin response headers time out for both GET and fixed-length POST.
	hResp, err := proxyTestClient(httpProxyAddr).Get(slowOrigin.URL + "/hang")
	if err != nil {
		t.Fatalf("HTTP GET timeout request: %v", err)
	}
	hBody, _ := io.ReadAll(hResp.Body)
	_ = hResp.Body.Close()
	if hResp.StatusCode != http.StatusGatewayTimeout || string(hBody) != "capture gateway timeout\n" {
		t.Fatalf("HTTP GET timeout response = (%d, %q), want (504, capture gateway timeout)", hResp.StatusCode, string(hBody))
	}

	postResp, err := proxyTestClient(httpProxyAddr).Post(slowOrigin.URL+"/hang-post", "text/plain", strings.NewReader("post-body"))
	if err != nil {
		t.Fatalf("HTTP POST timeout request: %v", err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusGatewayTimeout || string(postBody) != "capture gateway timeout\n" {
		t.Fatalf("HTTP POST timeout response = (%d, %q), want (504, capture gateway timeout)", postResp.StatusCode, string(postBody))
	}

	httpRecs := proxyTestWaitRecords(t, sHTTP, 2)
	for i, rec := range httpRecs {
		if !errors.Is(rec.Error, context.DeadlineExceeded) || rec.StatusCode != 0 {
			t.Fatalf("HTTP timeout record[%d] = %+v", i, rec)
		}
	}
	if httpRecs[1].UpBytes != int64(len("post-body")) {
		t.Fatalf("HTTP POST timeout UpBytes = %d, want %d", httpRecs[1].UpBytes, len("post-body"))
	}
}

func TestProxyShutdownClosesIdleActiveAndHijackedConns(t *testing.T) {
	streamStarted := make(chan struct{})
	streamCanceled := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/ping":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "pong")
		case "/stream":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "open|")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			close(streamStarted)
			<-r.Context().Done()
			close(streamCanceled)
		}
	}))
	t.Cleanup(func() {
		origin.CloseClientConnections()
		origin.Close()
	})
	originURL, _ := url.Parse(origin.URL)

	// Blocking CONNECT peer that reports when proxy closes the upstream leg.
	peerClosed := make(chan struct{})
	peerLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen peer: %v", err)
	}
	defer peerLn.Close()
	go func() {
		c, err := peerLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(io.Discard, c)
		close(peerClosed)
	}()

	port := proxyTestFreePort(t)
	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: port, Exit: Direct})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	proxyAddr := proxyTestWaitRunning(t, s)

	// 1. Open an idle HTTP/1.1 keep-alive connection.
	idleConn, err := net.DialTimeout("tcp4", proxyAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial idle: %v", err)
	}
	defer idleConn.Close()
	idleBR := bufio.NewReader(idleConn)
	if _, err := io.WriteString(idleConn, "GET "+origin.URL+"/ping HTTP/1.1\r\nHost: "+originURL.Host+"\r\nConnection: keep-alive\r\n\r\n"); err != nil {
		t.Fatalf("write idle ping: %v", err)
	}
	pingResp, err := http.ReadResponse(idleBR, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read idle ping: %v", err)
	}
	_, _ = io.Copy(io.Discard, pingResp.Body)
	_ = pingResp.Body.Close()

	// 2. Open an active streaming HTTP request.
	streamClient := proxyTestClient(proxyAddr)
	streamClient.Timeout = 0
	streamResp, err := streamClient.Get(origin.URL + "/stream")
	if err != nil {
		t.Fatalf("GET /stream: %v", err)
	}
	defer streamResp.Body.Close()
	var prefix [5]byte
	if _, err := io.ReadFull(streamResp.Body, prefix[:]); err != nil {
		t.Fatalf("read stream prefix: %v", err)
	}
	<-streamStarted

	// 3. Open a hijacked CONNECT tunnel.
	hijackConn, err := net.DialTimeout("tcp4", proxyAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial hijack: %v", err)
	}
	defer hijackConn.Close()
	hijackBR := bufio.NewReader(hijackConn)
	if _, err := io.WriteString(hijackConn, "CONNECT "+peerLn.Addr().String()+" HTTP/1.1\r\nHost: "+peerLn.Addr().String()+"\r\n\r\n"); err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}
	connResp, err := http.ReadResponse(hijackBR, &http.Request{Method: http.MethodConnect})
	if err != nil || connResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT establish: resp=%v err=%v", connResp, err)
	}

	// Stop the session and verify every connection type closes promptly.
	if err := s.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if snap := s.Snapshot(); snap.State != Stopped || snap.Active != 0 {
		t.Fatalf("unexpected snapshot after Stop: %+v", snap)
	}

	_ = idleConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := idleBR.ReadByte(); err == nil {
		t.Fatal("idle keep-alive connection stayed open after Stop")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("idle keep-alive connection timed out instead of closing on Stop")
	}

	_ = hijackConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := hijackBR.ReadByte(); err == nil {
		t.Fatal("hijacked CONNECT client stayed open after Stop")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("hijacked CONNECT client timed out instead of closing on Stop")
	}

	select {
	case <-peerClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("hijacked CONNECT upstream leg did not close after Stop")
	}
	select {
	case <-streamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("active HTTP streaming request was not canceled after Stop")
	}

	// Next session on the same port must not receive late callbacks from Session 1.
	s2, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: port, Exit: Direct})
	if err != nil {
		t.Fatalf("Start session 2: %v", err)
	}
	defer s2.Stop()
	_ = proxyTestWaitRunning(t, s2)
	if recs := s2.Snapshot().Records; len(recs) != 0 {
		t.Fatalf("session 2 polluted by late callbacks: %+v", recs)
	}
}

func TestProxyFlowLimitReturnsBusy(t *testing.T) {
	s, err := Start(t.Context(), Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: Direct})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Stop()
	proxyAddr := proxyTestWaitRunning(t, s)

	held := make([]*Flow, 0, MaxFlows)
	for range MaxFlows {
		f, err := s.Begin(CONNECT, "192.0.2.50:443")
		if err != nil {
			t.Fatalf("Begin held flow: %v", err)
		}
		held = append(held, f)
	}
	defer func() {
		for _, f := range held {
			f.Finish(0, 0, 0, nil)
		}
	}()

	httpResp, httpBody := proxyTestRawHTTP(t, proxyAddr, "GET http://192.0.2.51/busy HTTP/1.1\r\nHost: 192.0.2.51\r\nConnection: close\r\n\r\n", http.MethodGet)
	if httpResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("overflow HTTP status = %d, want 503 (body=%q)", httpResp.StatusCode, httpBody)
	}
	connResp, connBody := proxyTestRawHTTP(t, proxyAddr, "CONNECT 192.0.2.51:443 HTTP/1.1\r\nHost: 192.0.2.51:443\r\n\r\n", http.MethodConnect)
	if connResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("overflow CONNECT status = %d, want 503 (body=%q)", connResp.StatusCode, connBody)
	}

	recs := proxyTestWaitRecords(t, s, 2)
	for _, rec := range recs {
		if !errors.Is(rec.Error, ErrBusy) || rec.StatusCode != 0 {
			t.Fatalf("expected ErrBusy refusal record, got %+v", rec)
		}
	}
}

// Exercise the CONNECT tunnel with a verified TLS handshake. The proxy can
// observe the tunnel but must not report the status of the encrypted response.
func TestProxyTLSViaConnect(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "tls-response")
	}))
	defer origin.Close()
	for _, exit := range []Exit{Direct, HTTPProxy, SOCKS5} {
		t.Run(string(exit), func(t *testing.T) {
			cfg := Config{Mode: ModeProxy, ListenPort: proxyTestFreePort(t), Exit: exit}
			var hits *atomic.Int64
			switch exit {
			case HTTPProxy:
				u := proxyTestStartHTTPUpstream(t, "", false)
				cfg.Upstream, hits = u.addr, &u.hits
			case SOCKS5:
				u := proxyTestStartSOCKS5Upstream(t, "", false)
				cfg.Upstream, hits = u.addr, &u.hits
			}
			s, err := Start(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Stop()
			client := proxyTestClient(proxyTestWaitRunning(t, s))
			tr := client.Transport.(*http.Transport)
			tr.TLSClientConfig = origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			tr.DisableKeepAlives = false
			res, err := client.Get(origin.URL + "/private?test=marker")
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			client.CloseIdleConnections()
			if err != nil || res.StatusCode != http.StatusCreated || string(body) != "tls-response" {
				t.Fatalf("TLS response %d %q: %v", res.StatusCode, body, err)
			}
			if hits != nil && hits.Load() != 1 {
				t.Fatalf("upstream hits = %d", hits.Load())
			}
			rec := proxyTestWaitRecords(t, s, 1)[0]
			if rec.Protocol != CONNECT || rec.Exit != exit || rec.Target != origin.Listener.Addr().String() ||
				rec.StatusCode != 0 || rec.Error != nil || rec.UpBytes == 0 || rec.DownBytes == 0 {
				t.Fatalf("unexpected TLS tunnel record: %+v", rec)
			}
		})
	}
}
