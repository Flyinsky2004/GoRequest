package capture

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DialContext opens a CONNECT, TCP or connected UDP flow. The caller owns
// the connection. Finishing the flow or stopping the session also closes it.
func (f *Flow) DialContext(ctx context.Context) (net.Conn, error) {
	if f.record.Protocol == HTTP {
		return nil, ErrTarget
	}
	return f.dial(ctx)
}

func (f *Flow) dial(parent context.Context) (net.Conn, error) {
	f.dialMu.Lock()
	defer f.dialMu.Unlock()
	if f.used || f.ctx.Err() != nil {
		return nil, ErrDial
	}
	f.used = true
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	stop := context.AfterFunc(f.ctx, cancel)
	defer stop()
	conn, err := f.connect(ctx)
	if err != nil || conn == nil || ctx.Err() != nil || f.ctx.Err() != nil {
		if conn != nil {
			conn.Close()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, transferError(err, ErrDial)
	}
	f.closeConn = sync.OnceFunc(func() { conn.Close() })
	context.AfterFunc(f.ctx, f.closeConn)
	return conn, nil
}

type upstreamDialer interface {
	DialUpstream(context.Context, string) (net.Conn, error)
}

func (f *Flow) connect(ctx context.Context) (net.Conn, error) {
	s := f.session
	// Passive flows are observations only: never dial, rewrite or inject.
	if s.cfg.Mode == ModePassive {
		return nil, ErrTarget
	}
	var dialer net.Dialer
	switch s.cfg.Exit {
	case Direct:
		if s.cfg.Mode == ModeTUN {
			network := "tcp4"
			if f.record.Protocol == UDP {
				network = "udp4"
			}
			return s.device.DialContext(ctx, network, f.address)
		}
		return dialer.DialContext(ctx, "tcp", f.address)
	case HTTPProxy, SOCKS5:
		if f.record.Protocol == UDP {
			return nil, ErrUDPBlocked
		}
		var (
			conn net.Conn
			err  error
		)
		if s.cfg.Mode == ModeTUN && s.cfg.EffectiveScope() == ScopeAllPublicIPv4 {
			if upIP, ok := s.cfg.UpstreamIPv4(); ok && !netip.AddrFrom4(upIP).IsLoopback() {
				if ud, ok := s.device.(upstreamDialer); ok {
					conn, err = ud.DialUpstream(ctx, s.cfg.Upstream)
				} else {
					conn, err = dialer.DialContext(ctx, "tcp", s.cfg.Upstream)
				}
			} else {
				conn, err = dialer.DialContext(ctx, "tcp", s.cfg.Upstream)
			}
		} else {
			conn, err = dialer.DialContext(ctx, "tcp", s.cfg.Upstream)
		}
		if err != nil {
			return nil, err
		}
		// Ordinary HTTP uses absolute-form via Transport.Proxy below.
		if s.cfg.Exit == HTTPProxy && f.record.Protocol == HTTP {
			return conn, nil
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		if s.cfg.Exit == SOCKS5 {
			return conn, socksHandshake(conn, f.address)
		}
		return httpTunnel(conn, f.address)
	default:
		return nil, ErrExit
	}
}

// RoundTrip implements http.RoundTripper for a single plain HTTP request.
// Use the original request context for dialing: Transport can detach its own
// dial context from request cancellation. No shared pool or proxy environment.
func (f *Flow) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.record.Protocol != HTTP || req.URL == nil || req.URL.Scheme != "http" ||
		req.URL.User != nil || req.URL.Opaque != "" || req.Method == http.MethodConnect ||
		(req.URL.Host != f.address && req.URL.Host+":80" != f.address) {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, ErrTarget
	}
	out := req.Clone(req.Context())
	out.Host = out.URL.Host
	out.RequestURI = ""
	for _, headers := range []http.Header{out.Header, out.Trailer} {
		for name := range headers {
			if strings.EqualFold(name, "Proxy-Authorization") {
				delete(headers, name)
			}
		}
	}
	// Finish closes this flow's one connection. Forcing Connection: close
	// on the wire can replace a peer's Connection header and lose the list
	// of hop-by-hop fields that the proxy needs to remove.
	tr := &http.Transport{
		DisableCompression:    true,
		ResponseHeaderTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return f.dial(out.Context())
		},
	}
	if f.session.cfg.Exit == HTTPProxy {
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: f.session.cfg.Upstream})
	}
	res, err := tr.RoundTrip(out)
	if err != nil {
		return nil, transferError(err, ErrTransfer)
	}
	return res, nil
}

type tunnelConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *tunnelConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *tunnelConn) CloseWrite() error          { return closeWrite(c.Conn) }

func httpTunnel(conn net.Conn, target string) (net.Conn, error) {
	// target has passed endpoint validation. Never forward client headers.
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n"); err != nil {
		return conn, err
	}
	limit := &io.LimitedReader{R: conn, N: 64 << 10}
	r := bufio.NewReader(limit)
	resp, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return conn, ErrDial
	}
	// The tunnel begins immediately after the headers. Do not drain Body:
	// it can be the tunnel itself. Keep any already buffered application data.
	limit.N = math.MaxInt64
	return &tunnelConn{Conn: conn, reader: r}, nil
}

// Require SOCKS5 NO AUTH and consume exactly the variable-length bound
// address and port, leaving any following application bytes on the socket.
func socksHandshake(conn net.Conn, target string) error {
	var reply [4]byte
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:2]); err != nil || reply[0] != 5 || reply[1] != 0 {
		return ErrDial
	}
	host, port, _ := endpoint(target)
	request := []byte{5, 1, 0}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4() {
			request = append(request, 1)
		} else {
			request = append(request, 4)
		}
		request = append(request, ip.AsSlice()...)
	} else {
		request = append(request, 3, byte(len(host)))
		request = append(request, host...)
	}
	if _, err := conn.Write(binary.BigEndian.AppendUint16(request, uint16(port))); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:]); err != nil || reply[0] != 5 || reply[1] != 0 || reply[2] != 0 {
		return ErrDial
	}
	var n int64
	switch reply[3] {
	case 1:
		n = 4
	case 4:
		n = 16
	case 3:
		if _, err := io.ReadFull(conn, reply[:1]); err != nil || reply[0] == 0 {
			return ErrDial
		}
		n = int64(reply[0])
	default:
		return ErrDial
	}
	_, err := io.CopyN(io.Discard, conn, n+2)
	return err
}
