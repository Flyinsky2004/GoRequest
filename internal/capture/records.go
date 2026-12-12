package capture

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	MaxFlows   = 128
	MaxRecords = 512
)

type Protocol string

const (
	HTTP    Protocol = "http"
	CONNECT Protocol = "connect"
	TCP     Protocol = "tcp"
	UDP     Protocol = "udp"
)

var (
	ErrBusy       = errors.New("capture flow limit reached")
	ErrUDPBlocked = errors.New("UDP requires direct exit")
	ErrDial       = errors.New("capture connection failed")
	ErrTransfer   = errors.New("capture transfer failed")
)

type Record struct {
	Started            time.Time
	Duration           time.Duration
	Mode               Mode
	Exit               Exit
	Protocol           Protocol
	Target             string
	UpBytes, DownBytes int64
	StatusCode         int
	Error              error
}

type Snapshot struct {
	State      State
	Error      error
	ListenAddr string
	Active     int
	Records    []Record
}

type recordLog struct {
	generation  uint64
	records     [MaxRecords]Record
	next, count int
}

func (l *recordLog) add(r Record) {
	l.records[l.next] = r
	l.next = (l.next + 1) % MaxRecords
	l.count = min(l.count+1, MaxRecords)
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := Snapshot{State: s.state, Error: s.failure, Active: s.active}
	if s.state == Running {
		v.ListenAddr = s.cfg.ListenAddr()
	}
	v.Records = make([]Record, s.log.count)
	for i := range v.Records {
		v.Records[i] = s.log.records[(s.log.next-s.log.count+i+MaxRecords)%MaxRecords]
	}
	return v
}

func (s *Session) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = recordLog{generation: s.log.generation + 1}
}

// Flow reserves one slot and exactly one outbound attempt until Finish.
type Flow struct {
	session    *Session
	ctx        context.Context
	cancel     context.CancelFunc
	address    string
	generation uint64
	record     Record
	dialMu     sync.Mutex
	used       bool
	closeConn  func()
	once       sync.Once
}

func (s *Session) checkTarget(proto Protocol, address string, r *Record) error {
	switch proto {
	case HTTP, CONNECT:
		if s.cfg.Mode != ModeProxy {
			return ErrTarget
		}
	case TCP, UDP:
		if s.cfg.Mode != ModeTUN {
			return ErrTarget
		}
	default:
		return ErrTarget
	}
	r.Protocol = proto
	host, port, ok := endpoint(address)
	if !ok || (s.cfg.Mode == ModeTUN && host != s.cfg.TargetIPv4) {
		return ErrTarget
	}
	r.Target = strings.Clone(address[:min(len(address), 128)])
	if s.cfg.self(host, port) || s.cfg.isUpstream(host, port) {
		return ErrLoop
	}
	if proto == UDP && s.cfg.Exit != Direct {
		return ErrUDPBlocked
	}
	return nil
}

// Begin logs refusals immediately. No unvalidated input enters the log.
func (s *Session) Begin(proto Protocol, address string) (*Flow, error) {
	r := Record{Mode: s.cfg.Mode, Exit: s.cfg.Exit, Started: time.Now()}
	r.Error = s.checkTarget(proto, address, &r)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != Running || s.ctx.Err() != nil {
		return nil, context.Canceled
	}
	if r.Error == nil && s.active >= MaxFlows {
		r.Error = ErrBusy
	}
	if r.Error != nil {
		s.log.add(r)
		return nil, r.Error
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.active++
	s.workers.Add(1)
	return &Flow{session: s, ctx: ctx, cancel: cancel, address: address, record: r, generation: s.log.generation}, nil
}

func (f *Flow) Finish(up, down int64, status int, err error) {
	f.once.Do(func() {
		f.cancel()
		// Transport may still be dialing after RoundTrip was canceled.
		f.dialMu.Lock()
		if f.closeConn != nil {
			f.closeConn()
		}
		f.dialMu.Unlock()
		r := f.record
		r.Duration = time.Since(r.Started)
		r.UpBytes, r.DownBytes = max(0, up), max(0, down)
		if status >= 100 && status <= 599 {
			r.StatusCode = status
		}
		if err != nil {
			r.Error = transferError(err, ErrTransfer)
		}
		s := f.session
		s.mu.Lock()
		s.active--
		if f.generation == s.log.generation {
			s.log.add(r)
		}
		s.mu.Unlock()
		s.workers.Done()
	})
}

func transferError(err, fallback error) error {
	for _, safe := range []error{context.Canceled, context.DeadlineExceeded, ErrDial, ErrTarget, ErrLoop} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return fallback
}
