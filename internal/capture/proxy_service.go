package capture

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

const (
	// Bound accepted sockets above MaxFlows so overflow requests can still
	// receive a clean 503 ErrBusy refusal instead of stalling in Accept.
	proxyMaxConns              = MaxFlows * 2
	proxyMaxHeaderBytes        = 64 << 10
	proxyReadHeaderTimeout     = 15 * time.Second
	proxyIdleTimeout           = 60 * time.Second
	proxyDialTimeout           = 15 * time.Second
	proxyResponseHeaderTimeout = 30 * time.Second
	proxyWriteDeadline         = 30 * time.Second
	proxyConnectFlushTimeout   = 15 * time.Second
)

func init() {
	registerProxy(openProxy)
}

func openProxy(ctx context.Context, s *Session) (Service, error) {
	if s == nil {
		return nil, ErrProxyUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := s.Config()
	if cfg.Mode != ModeProxy || cfg.ListenPort < 1 || cfg.ListenPort > 65535 {
		return nil, ErrListen
	}
	addr := cfg.ListenAddr()
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp4", addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, ErrPermission
		}
		return nil, ErrProxyUnavailable
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !tcpAddr.IP.Equal(net.IPv4(127, 0, 0, 1)) || tcpAddr.Port != cfg.ListenPort {
		_ = ln.Close()
		return nil, ErrProxyUnavailable
	}
	if err := ctx.Err(); err != nil {
		_ = ln.Close()
		return nil, err
	}
	svc, err := newProxyService(s, ln)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return svc, nil
}

type proxyService struct {
	session               *Session
	ctx                   context.Context
	cancel                context.CancelFunc
	ln                    *proxyListener
	server                *http.Server
	dialTimeout           time.Duration
	responseHeaderTimeout time.Duration
	writeDeadline         time.Duration
	connectFlushTimeout   time.Duration

	mu              sync.Mutex
	closing         bool
	handlers        int
	handlersDrained chan struct{}
	conns           map[*proxyConn]struct{}

	closeOnce sync.Once
	closeErr  error
}

func newProxyService(s *Session, raw net.Listener) (*proxyService, error) {
	if s == nil || raw == nil {
		return nil, ErrProxyUnavailable
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &proxyService{
		session:               s,
		ctx:                   ctx,
		cancel:                cancel,
		dialTimeout:           proxyDialTimeout,
		responseHeaderTimeout: proxyResponseHeaderTimeout,
		writeDeadline:         proxyWriteDeadline,
		connectFlushTimeout:   proxyConnectFlushTimeout,
		conns:                 make(map[*proxyConn]struct{}),
	}
	p.ln = &proxyListener{
		raw:    raw,
		owner:  p,
		sem:    make(chan struct{}, proxyMaxConns),
		closed: make(chan struct{}),
	}
	protos := new(http.Protocols)
	protos.SetHTTP1(true)
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: proxyReadHeaderTimeout,
		IdleTimeout:       proxyIdleTimeout,
		MaxHeaderBytes:    proxyMaxHeaderBytes,
		ErrorLog:          log.New(io.Discard, "", 0),
		BaseContext:       func(net.Listener) context.Context { return p.ctx },
		Protocols:         protos,
	}
	return p, nil
}

func (p *proxyService) Serve(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || p.isClosing() {
		closeErr := p.Close()
		p.waitHandlers()
		return closeErr
	}

	var watchWG sync.WaitGroup
	watchWG.Add(1)
	stopWatch := context.AfterFunc(ctx, func() {
		defer watchWG.Done()
		_ = p.Close()
	})

	serveErr := p.server.Serve(p.ln)

	wasClosing := p.isClosing()
	closeErr := p.Close()
	p.waitHandlers()

	if stopWatch() {
		watchWG.Done()
	}
	watchWG.Wait()

	if closeErr != nil {
		return closeErr
	}
	if wasClosing || ctx.Err() != nil || errors.Is(serveErr, http.ErrServerClosed) {
		return nil
	}
	return ErrService
}

// Close stops accepting new sockets, cancels active requests/dials/relays,
// closes the listener and closes all tracked connections (including hijacked
// CONNECT sockets that http.Server.Close does not track).
func (p *proxyService) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closing = true
		p.mu.Unlock()

		p.cancel()

		// Close the http.Server first so inShutdown is set before the listener
		// unblocks Serve, then close the listener idempotently in case Serve
		// was never called.
		_ = p.server.Close()
		lnErr := p.ln.Close()

		// Server.Close has waited for Serve's accept loop to exit and p.closing
		// is true, so no further connections can be added to p.conns.
		p.mu.Lock()
		conns := make([]*proxyConn, 0, len(p.conns))
		for c := range p.conns {
			conns = append(conns, c)
		}
		clear(p.conns)
		p.mu.Unlock()

		for _, c := range conns {
			_ = c.Close()
		}

		if lnErr != nil && !errors.Is(lnErr, net.ErrClosed) {
			p.closeErr = ErrCleanup
		}
	})
	return p.closeErr
}

func (p *proxyService) isClosing() bool {
	p.mu.Lock()
	closing := p.closing
	p.mu.Unlock()
	return closing
}

func (p *proxyService) enterHandler() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing {
		return false
	}
	p.handlers++
	return true
}

func (p *proxyService) leaveHandler() {
	p.mu.Lock()
	p.handlers--
	if p.closing && p.handlers == 0 && p.handlersDrained != nil {
		close(p.handlersDrained)
		p.handlersDrained = nil
	}
	p.mu.Unlock()
}

func (p *proxyService) waitHandlers() {
	p.mu.Lock()
	if p.handlers == 0 {
		p.mu.Unlock()
		return
	}
	ch := p.handlersDrained
	if ch == nil {
		ch = make(chan struct{})
		p.handlersDrained = ch
	}
	p.mu.Unlock()
	<-ch
}

func (p *proxyService) trackConn(raw net.Conn, sem chan struct{}) (*proxyConn, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing {
		return nil, false
	}
	c := &proxyConn{Conn: raw, owner: p, sem: sem}
	p.conns[c] = struct{}{}
	return c, true
}

func (p *proxyService) untrackConn(c *proxyConn) {
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}

type proxyListener struct {
	raw       net.Listener
	owner     *proxyService
	sem       chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func (l *proxyListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}

	raw, err := l.raw.Accept()
	if err != nil {
		<-l.sem
		select {
		case <-l.closed:
			return nil, net.ErrClosed
		default:
			return nil, err
		}
	}

	conn, ok := l.owner.trackConn(raw, l.sem)
	if !ok {
		_ = raw.Close()
		<-l.sem
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (l *proxyListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.closed)
		l.closeErr = l.raw.Close()
	})
	return l.closeErr
}

func (l *proxyListener) Addr() net.Addr {
	return l.raw.Addr()
}

type proxyConn struct {
	net.Conn
	owner     *proxyService
	sem       chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func (c *proxyConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.Conn.Close()
		c.owner.untrackConn(c)
		<-c.sem
	})
	return c.closeErr
}

// CloseWrite preserves TCP half-close semantics for Relay on hijacked sockets.
func (c *proxyConn) CloseWrite() error {
	return closeWrite(c.Conn)
}
