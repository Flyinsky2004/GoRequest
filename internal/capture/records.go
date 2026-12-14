package capture

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorequest/internal/tunroute"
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
	ID                 uint64
	Started            time.Time
	Duration           time.Duration
	Mode               Mode
	Exit               Exit
	Protocol           Protocol
	AppProto           AppProto
	Sniff              *SniffInfo
	PacketCount        int
	HasHTTP            bool
	Target             string
	UpBytes, DownBytes int64
	StatusCode         int
	Error              error
	Active             bool
}

type Snapshot struct {
	State       State
	Error       error
	ListenAddr  string
	Active      int
	ActiveFlows []Record
	Records     []Record
	Diagnostics Diagnostics
}

type recordLog struct {
	generation  uint64
	records     [MaxRecords]Record
	next, count int
}

func (s *Session) addRecordLocked(r Record) {
	l := &s.log
	if l.count == MaxRecords {
		s.packets.forget(l.records[l.next].ID)
	}
	l.records[l.next] = r
	l.next = (l.next + 1) % MaxRecords
	l.count = min(l.count+1, MaxRecords)
}

func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	v := Snapshot{State: s.state, Error: s.failure, Active: s.active}
	if s.state == Running {
		v.ListenAddr = s.cfg.ListenAddr()
	}
	if len(s.activeFlows) > 0 {
		now := time.Now()
		type activeItem struct {
			id  uint64
			rec Record
		}
		items := make([]activeItem, 0, len(s.activeFlows))
		for id, f := range s.activeFlows {
			r := f.record
			r.PacketCount = s.packets.count(id)
			r.Active = true
			if !r.Started.IsZero() {
				d := now.Sub(r.Started)
				if d < 0 {
					d = 0
				}
				r.Duration = d
			}
			r.UpBytes = max(0, f.upBytes.Load())
			r.DownBytes = max(0, f.downBytes.Load())
			r.Sniff = r.Sniff.Clone()
			items = append(items, activeItem{id: id, rec: r})
		}
		slices.SortFunc(items, func(a, b activeItem) int {
			return cmp.Compare(a.id, b.id)
		})
		v.ActiveFlows = make([]Record, len(items))
		for i, item := range items {
			v.ActiveFlows[i] = item.rec
		}
	}
	v.Records = make([]Record, s.log.count)
	for i := range v.Records {
		rec := s.log.records[(s.log.next-s.log.count+i+MaxRecords)%MaxRecords]
		rec.PacketCount = s.packets.count(rec.ID)
		rec.Sniff = rec.Sniff.Clone()
		v.Records[i] = rec
	}
	s.mu.Unlock()
	v.Diagnostics = s.buildDiagnostics()
	return v
}

func (s *Session) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = recordLog{generation: s.log.generation + 1}
	// Retain only the tuple reservations of live TUN flows. Their late
	// packets must not be promoted into the next flow after tuple reuse.
	next := packetStore{seq: s.packets.seq}
	for _, f := range s.activeFlows {
		if g := s.packets.flows[f.id]; g != nil && g.tuple.proto != "" && s.packets.tuples[g.tuple] == g {
			if next.tuples == nil {
				next.tuples = make(map[packetTuple]*packetGroup)
			}
			reservation := next.group(f.id)
			reservation.tuple = g.tuple
			next.tuples[g.tuple] = reservation
		}
		f.record.HasHTTP = false
		f.record.AppProto, f.record.Sniff = AppUnknown, nil
	}
	s.packets = next
}

// Flow reserves one slot and exactly one outbound attempt until Finish.
type Flow struct {
	session    *Session
	id         uint64
	ctx        context.Context
	cancel     context.CancelFunc
	address    string
	generation uint64
	record     Record
	upBytes    atomic.Int64
	downBytes  atomic.Int64
	dialMu     sync.Mutex
	used       bool
	closeConn  func()
	once       sync.Once
}

// ID returns the unique per-session flow identifier assigned in Begin.
func (f *Flow) ID() uint64 {
	if f == nil {
		return 0
	}
	return f.id
}

// AddBytes increments live byte counters visible in Snapshot.ActiveFlows
// before Finish is called.
func (f *Flow) AddBytes(up, down int64) {
	if f == nil {
		return
	}
	if up > 0 {
		f.upBytes.Add(up)
	}
	if down > 0 {
		f.downBytes.Add(down)
	}
}

func (s *Session) checkTarget(proto Protocol, address string, r *Record) error {
	switch proto {
	case HTTP, CONNECT:
		if s.cfg.Mode != ModeProxy {
			return ErrTarget
		}
	case TCP, UDP:
		if s.cfg.Mode != ModeTUN && s.cfg.Mode != ModePassive {
			return ErrTarget
		}
	default:
		return ErrTarget
	}
	r.Protocol = proto
	host, port, ok := endpoint(address)
	if !ok {
		return ErrTarget
	}
	if s.cfg.Mode == ModePassive {
		// Passive flows name a remote peer observed on the selected interface.
		// Any unicast IPv4 peer qualifies, including LAN hosts and the gateway;
		// an optional target filter narrows it. Passive never dials.
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() || ip.As4()[0] == 0 || ip.As4()[0] >= 240 {
			return ErrTarget
		}
		if s.cfg.TargetIPv4 != "" && host != s.cfg.TargetIPv4 {
			return ErrTarget
		}
	}
	if s.cfg.Mode == ModeTUN {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() {
			return ErrTarget
		}
		if s.cfg.EffectiveScope() == ScopeAllPublicIPv4 {
			if s.cfg.isUpstreamIPv4(ip) {
				r.Target = strings.Clone(address[:min(len(address), 128)])
				return ErrLoop
			}
			if !tunroute.IsPublicUnicastIPv4(ip) {
				return ErrTarget
			}
		} else if host != s.cfg.TargetIPv4 {
			return ErrTarget
		}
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
		s.flowsRejected++
		s.addRecordLocked(r)
		return nil, r.Error
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.active++
	s.flowsStarted++
	s.nextFlowID++
	id := s.nextFlowID
	r.ID = id
	f := &Flow{session: s, id: id, ctx: ctx, cancel: cancel, address: address, record: r, generation: s.log.generation}
	if s.activeFlows == nil {
		s.activeFlows = make(map[uint64]*Flow)
	}
	s.activeFlows[id] = f
	s.workers.Add(1)
	return f, nil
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
		if err != nil {
			err = transferError(err, ErrTransfer)
		}
		s := f.session
		s.mu.Lock()
		r := f.record
		r.Active = false
		r.Duration = time.Since(r.Started)
		r.UpBytes, r.DownBytes = max(0, up), max(0, down)
		if status >= 100 && status <= 599 {
			r.StatusCode = status
		}
		r.Error = err
		s.active--
		s.flowsFinished++
		delete(s.activeFlows, f.id)
		if f.generation == s.log.generation {
			if g := s.packets.flows[f.id]; g != nil {
				g.ended = true
			}
			s.addRecordLocked(r)
		} else {
			s.packets.forget(f.id)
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
