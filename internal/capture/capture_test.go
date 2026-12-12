package capture

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestCaptureEndpoints(t *testing.T) {
	cfg := Config{Mode: ModeProxy, ListenPort: 8080, Exit: HTTPProxy}
	for _, upstream := range []string{
		":80", "proxy:65536", "a:0", "a:+80", "a: 80", "a:080", "a..b:80",
		"http://a:80", "user@a:80", "a/?q:80", "a\r\nb:80", "999.1.1.1:80",
		"127.0.0.1:8080", "localhost:8080", "[::ffff:127.0.0.1]:8080",
		"[::ffff:192.0.2.1%zone]:80", "[::]:80", "0.0.0.0:80",
	} {
		cfg.Upstream = upstream
		if cfg.Validate() == nil {
			t.Errorf("accepted invalid upstream %q", upstream)
		}
	}
	cfg.Upstream = "192.0.2.1:80"
	if cfg.Validate() != nil || !cfg.isUpstream("::ffff:192.0.2.1", 80) {
		t.Fatal("missed equivalent upstream")
	}
	cfg = Config{Mode: ModeTUN, TargetIPv4: "192.0.2.1", Exit: SOCKS5, Upstream: "192.0.2.1:1080"}
	if cfg.Validate() != ErrLoop {
		t.Fatal("routed upstream accepted")
	}
	cfg.Upstream = "example.org:1080"
	if cfg.Validate() != ErrUpstream {
		t.Fatal("TUN allows DNS upstream")
	}
	cfg.Upstream = "192.0.2.2:1080"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	s := &Session{cfg: cfg, ctx: t.Context(), state: Running}
	if _, err := s.Begin(UDP, "192.0.2.1:53"); err != ErrUDPBlocked {
		t.Fatal("UDP not blocked")
	}
	if _, err := s.Begin(TCP, "192.0.2.3:80"); err != ErrTarget {
		t.Fatal("out-of-scope target")
	}
	if s.Snapshot().Records[0].Error != ErrUDPBlocked {
		t.Fatal("missing refusal")
	}

	// ScopeAllPublicIPv4 validation and target checks.
	if err := (Config{Mode: ModeProxy, Scope: ScopeAllPublicIPv4, ListenPort: 8080, Exit: Direct}).Validate(); err != ErrListen {
		t.Fatalf("proxy accepted TUN scope: %v", err)
	}
	if err := (Config{Mode: ModeTUN, Scope: ScopeAllPublicIPv4, TargetIPv4: "192.0.2.1", Exit: Direct}).Validate(); err != ErrTarget {
		t.Fatalf("all_public_ipv4 accepted TargetIPv4: %v", err)
	}
	if err := (Config{Mode: ModeTUN, Scope: Scope("bad"), Exit: Direct}).Validate(); err != ErrTarget {
		t.Fatalf("unknown scope accepted: %v", err)
	}
	pubDirect := Config{Mode: ModeTUN, Scope: ScopeAllPublicIPv4, Exit: Direct}
	if err := pubDirect.Validate(); err != nil || pubDirect.BypassSystemDNS() {
		t.Fatalf("valid all-public direct config rejected: err=%v bypass=%v", err, pubDirect.BypassSystemDNS())
	}
	pubProxy := Config{Mode: ModeTUN, Scope: ScopeAllPublicIPv4, Exit: HTTPProxy, Upstream: "203.0.113.5:3128"}
	if err := pubProxy.Validate(); err != nil || !pubProxy.BypassSystemDNS() {
		t.Fatalf("valid all-public proxy config rejected: err=%v bypass=%v", err, pubProxy.BypassSystemDNS())
	}
	ps := &Session{cfg: pubProxy, ctx: t.Context(), state: Running}
	if _, err := ps.Begin(TCP, "192.168.1.10:443"); err != ErrTarget {
		t.Fatalf("private LAN target accepted in all-public mode: %v", err)
	}
	if _, err := ps.Begin(TCP, "203.0.113.5:443"); err != ErrLoop {
		t.Fatalf("upstream IPv4 accepted in all-public mode: %v", err)
	}
	if _, err := ps.Begin(UDP, "198.51.100.10:443"); err != ErrUDPBlocked {
		t.Fatalf("UDP not blocked under all-public proxy exit: %v", err)
	}
	f, err := ps.Begin(TCP, "198.51.100.10:443")
	if err != nil {
		t.Fatalf("public TCP target rejected in all-public mode: %v", err)
	}
	f.Finish(0, 0, 0, nil)
}

func TestCaptureLimitsAndClear(t *testing.T) {
	s := &Session{cfg: Config{Mode: ModeProxy, ListenPort: 8080, Exit: Direct}, ctx: t.Context(), state: Running}
	const target = "example.org:443"
	var flows []*Flow
	for range MaxFlows {
		f, err := s.Begin(CONNECT, target)
		if err != nil {
			t.Fatal(err)
		}
		flows = append(flows, f)
	}
	if _, err := s.Begin(CONNECT, target); err != ErrBusy {
		t.Fatal("limit not enforced")
	}
	s.Clear()
	for _, f := range flows {
		f.Finish(1, 2, 0, nil)
		f.Finish(3, 4, 0, nil)
	}
	if v := s.Snapshot(); v.Active != 0 || len(v.Records) != 0 {
		t.Fatal("stale completion")
	}
	for i := range MaxRecords + 1 {
		f, err := s.Begin(CONNECT, target)
		if err != nil {
			t.Fatal(err)
		}
		f.Finish(int64(i), 0, 0, errors.New("private diagnostic"))
	}
	v := s.Snapshot()
	if len(v.Records) != MaxRecords || v.Records[0].UpBytes != 1 || v.Records[0].Error != ErrTransfer {
		t.Fatal("ring or error mapping")
	}
	v.Records[0].Target = ""
	if s.Snapshot().Records[0].Target != target {
		t.Fatal("aliased snapshot")
	}
	if _, err := s.Begin(HTTP, "example.org:80/?q=omit"); err != ErrTarget || s.Snapshot().Records[MaxRecords-1].Target != "" {
		t.Fatal("unvalidated address recorded")
	}
}

type captureTestDevice struct {
	Device
	closed int
}

func (d *captureTestDevice) Close() error { d.closed++; return nil }

func TestCapturePartialStart(t *testing.T) {
	cfg := Config{Mode: ModeTUN, TargetIPv4: "192.0.2.1", Exit: Direct}
	dev := new(captureTestDevice)
	b := backends{device: func(context.Context, Config) (Device, error) { return dev, nil }}
	if _, err := b.start(t.Context(), cfg); err != ErrStackUnavailable {
		t.Fatal("missing stack")
	}
	b.stack = func(context.Context, *Session, Device) (Service, error) { return nil, errors.New("private diagnostic") }
	s, err := b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("cleanup stalled")
	}
	if s.Stop() != ErrStackUnavailable || s.Stop() != ErrStackUnavailable || dev.closed != 1 || s.Snapshot().State != Failed {
		t.Fatal("partial startup not rolled back")
	}
	entered := make(chan struct{})
	b.device = func(ctx context.Context, _ Config) (Device, error) {
		close(entered)
		<-ctx.Done()
		return dev, ctx.Err()
	}
	s, err = b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("device open stalled")
	}
	if s.Stop() != nil || dev.closed != 2 || s.Snapshot().State != Stopped {
		t.Fatal("open cancellation")
	}
}

func TestCaptureBufferedHandshake(t *testing.T) {
	for _, kind := range []Exit{HTTPProxy, SOCKS5} {
		t.Run(string(kind), func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			client.SetDeadline(time.Now().Add(time.Second))
			go func() {
				defer server.Close()
				if kind == HTTPProxy {
					r := bufio.NewReader(server)
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						if line == "\r\n" {
							break
						}
					}
					io.WriteString(server, "HTTP/1.1 200 OK\r\n\r\nfirst")
				} else {
					io.CopyN(io.Discard, server, 3)
					server.Write([]byte{5, 0})
					io.CopyN(io.Discard, server, 10)
					server.Write(append([]byte{5, 0, 0, 3, 1, 'a', 0, 80}, "first"...))
				}
			}()
			var err error
			if kind == HTTPProxy {
				client, err = httpTunnel(client, "192.0.2.1:80")
			} else {
				err = socksHandshake(client, "192.0.2.1:80")
			}
			if err != nil {
				t.Fatal(err)
			}
			var data strings.Builder
			if _, err := io.CopyN(&data, client, 5); err != nil || data.String() != "first" {
				t.Fatal("lost first payload")
			}
		})
	}
}
