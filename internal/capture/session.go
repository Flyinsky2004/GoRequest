package capture

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

// Service is bound and ready when returned. Close must unblock Serve, even
// if cancellation races its first instruction. Serve joins its workers.
type Service interface {
	Serve(context.Context) error
	Close() error
}

// Device owns the scoped route. Close unblocks packet I/O and restores it.
// DialContext always uses the original interface, including for UDP.
type Device interface {
	MTU() int
	ReadPacket([]byte) (int, error)
	WritePacket([]byte) error
	DialContext(context.Context, string, string) (net.Conn, error)
	Close() error
}

type backends struct {
	proxy  func(context.Context, *Session) (Service, error)
	stack  func(context.Context, *Session, Device) (Service, error)
	device func(context.Context, Config) (Device, error)
}

// Only written by package init functions.
var installed backends

func registerProxy(open func(context.Context, *Session) (Service, error)) {
	if open == nil || installed.proxy != nil {
		panic("invalid or duplicate capture proxy")
	}
	installed.proxy = open
}

func registerStack(open func(context.Context, *Session, Device) (Service, error)) {
	if open == nil || installed.stack != nil {
		panic("invalid or duplicate capture stack")
	}
	installed.stack = open
}

func registerDevice(open func(context.Context, Config) (Device, error)) {
	if open == nil || installed.device != nil {
		panic("invalid or duplicate capture device")
	}
	installed.device = open
}

type State string

const (
	Starting State = "starting"
	Running  State = "running"
	Stopping State = "stopping"
	Stopped  State = "stopped"
	Failed   State = "failed"
)

var (
	ErrProxyUnavailable  = errors.New("capture proxy unavailable")
	ErrStackUnavailable  = errors.New("capture stack unavailable")
	ErrHelperTimeout     = errors.New("capture helper timed out")
	ErrDeviceUnavailable = errors.New("capture device unavailable")
	ErrPermission        = errors.New("capture permission denied")
	ErrConflict          = errors.New("capture route conflict")
	ErrComponent         = errors.New("capture component missing or incompatible")
	ErrCleanup           = errors.New("capture cleanup failed")
	ErrService           = errors.New("capture service terminated")
	ErrStopTimeout       = errors.New("capture cleanup still pending")
)

type Session struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	device Device // set before Running, never replaced

	mu      sync.Mutex
	state   State
	failure error
	active  int
	workers sync.WaitGroup
	log     recordLog
}

func (s *Session) Config() Config        { return s.cfg }
func (s *Session) Done() <-chan struct{} { return s.done }

// Start validates synchronously. Binding, authorization and rollback happen
// off the caller's thread. Observe Snapshot for readiness and terminal errors.
func Start(parent context.Context, cfg Config) (*Session, error) {
	return installed.start(parent, cfg)
}

func (b backends) start(parent context.Context, cfg Config) (*Session, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	switch {
	case cfg.Mode == ModeProxy && b.proxy == nil:
		return nil, ErrProxyUnavailable
	case cfg.Mode == ModeTUN && b.stack == nil:
		return nil, ErrStackUnavailable
	case cfg.Mode == ModeTUN && b.device == nil:
		return nil, ErrDeviceUnavailable
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Session{cfg: cfg, ctx: ctx, cancel: cancel, done: make(chan struct{}), state: Starting}
	go s.run(b)
	return s, nil
}

// Never publish arbitrary errors from the OS, helper, or network.
func backendFailure(err, fallback error) error {
	for _, safe := range []error{ErrPermission, ErrConflict, ErrComponent, ErrHelperTimeout, ErrDeviceUnavailable, ErrCleanup} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return fallback
}

func (s *Session) open(b backends) (Service, error) {
	if s.cfg.Mode == ModeProxy {
		return b.proxy(s.ctx, s)
	}
	dev, err := b.device(s.ctx, s.cfg)
	s.device = dev // even partial opens need Close
	if err != nil || dev == nil {
		return nil, backendFailure(err, ErrDeviceUnavailable)
	}
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	return b.stack(s.ctx, s, dev)
}

func (s *Session) run(b backends) {
	defer close(s.done)
	svc, err := s.open(b)
	var serving <-chan error
	var failure error
	if s.ctx.Err() == nil {
		if err != nil || svc == nil {
			fallback := ErrProxyUnavailable
			if s.cfg.Mode == ModeTUN {
				fallback = ErrStackUnavailable
			}
			failure = backendFailure(err, fallback)
		} else {
			s.mu.Lock()
			s.state = Running
			s.mu.Unlock()
			result := make(chan error, 1)
			serving = result
			go func() { result <- svc.Serve(s.ctx) }()
		}
	}
	if serving != nil {
		select {
		case err = <-serving:
			serving = nil
			if s.ctx.Err() == nil {
				failure = backendFailure(err, ErrService)
			}
		case <-s.ctx.Done():
		}
	}

	s.mu.Lock()
	s.state = Stopping
	s.mu.Unlock()
	s.cancel()
	if svc != nil && svc.Close() != nil {
		failure = ErrCleanup
	}
	if s.device != nil && s.device.Close() != nil {
		failure = ErrCleanup
	}
	if serving != nil {
		err = <-serving
	}
	if errors.Is(err, ErrCleanup) {
		failure = ErrCleanup
	}
	s.workers.Wait()
	s.mu.Lock()
	s.state, s.failure = Stopped, failure
	if failure != nil {
		s.state = Failed
	}
	s.mu.Unlock()
}

// Stop is idempotent. A timeout is not proof of cleanup; Done stays open.
func (s *Session) Stop() error {
	s.cancel()
	select {
	case <-s.done:
		return s.failure
	case <-time.After(5 * time.Second):
		return ErrStopTimeout
	}
}
