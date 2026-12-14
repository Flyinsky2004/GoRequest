package capture

import (
	"context"
	"errors"
	"net"
	"runtime"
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
	cfg       Config
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	startedAt time.Time
	device    Device // written under mu in open, never replaced

	mu            sync.Mutex
	state         State
	stage         DiagStage
	failure       error
	openMS        int64
	runningMS     int64
	firstErrorMS  int64
	stopReqMS     int64
	doneMS        int64
	stopTimedOut  bool
	primaryStage  DiagStage
	primaryErr    error
	primaryDetail string
	cleanupState  CleanupState
	cleanupDetail string

	active        int
	nextFlowID    uint64
	activeFlows   map[uint64]*Flow
	flowsStarted  uint64
	flowsFinished uint64
	flowsRejected uint64
	workers       sync.WaitGroup
	log           recordLog
	packets       packetStore
}

func (s *Session) Config() Config        { return s.cfg }
func (s *Session) Done() <-chan struct{} { return s.done }

// Packets returns captured packets belonging to flowID in sequence order.
func (s *Session) Packets(flowID uint64) []PacketRecord {
	if flowID == 0 {
		return nil
	}
	packets := s.packetSnapshot(flowID)
	for i := range packets {
		packets[i] = packets[i].Clone()
	}
	return packets
}

// AllPackets returns captured packets matching filter in sequence order.
func (s *Session) AllPackets(filter PacketFilter) []PacketRecord {
	packets := s.packetSnapshot(filter.FlowID)
	if inspectHooks.filterPkts != nil {
		packets = FilterPackets(packets, filter)
	} else {
		packets = filterSessionPackets(packets, filter)
	}
	out := make([]PacketRecord, len(packets))
	for i := range packets {
		out[i] = packets[i].Clone()
	}
	return out
}

// HTTPExchange returns the structured plain-HTTP request/response captured for
// flowID, or nil when unavailable (including for encrypted HTTPS/QUIC flows).
func (s *Session) HTTPExchange(flowID uint64) *HTTPExchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.packets.http[flowID].Clone()
}

// PacketCount reports the total number of packets currently buffered in this
// session's bounded ring buffer.
func (s *Session) PacketCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.packets.ring.Len()
}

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
	s := &Session{
		cfg:          cfg,
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		startedAt:    time.Now(),
		state:        Starting,
		stage:        StageValidate,
		openMS:       -1,
		runningMS:    -1,
		firstErrorMS: -1,
		stopReqMS:    -1,
		doneMS:       -1,
		cleanupState: CleanupNotRun,
	}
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

func (s *Session) setStage(stage DiagStage) {
	s.mu.Lock()
	s.stage = stage
	s.mu.Unlock()
}

// recordPrimary stores the first failure of the session without allowing
// subsequent teardown or secondary worker exits to overwrite it.
func (s *Session) recordPrimary(stage DiagStage, err error, detail string) {
	if err == nil {
		return
	}
	token := sanitizeDiagToken(detail)
	s.mu.Lock()
	if s.primaryErr == nil {
		s.primaryStage = stage
		s.primaryErr = err
		s.primaryDetail = token
		if s.firstErrorMS < 0 {
			s.firstErrorMS = elapsedMS(s.startedAt)
		}
	}
	s.mu.Unlock()
}

func (s *Session) open(b backends) (Service, DiagStage, string, error) {
	if s.cfg.Mode == ModeProxy {
		s.setStage(StageOpenProxy)
		svc, err := b.proxy(s.ctx, s)
		if err != nil || svc == nil {
			detail := "proxy_open_err"
			if errors.Is(err, ErrPermission) {
				detail = "proxy_bind_permission"
			} else if err == nil {
				detail = "proxy_nil_service"
			}
			return nil, StageOpenProxy, detail, err
		}
		return svc, StageOpenProxy, "", nil
	}
	if s.cfg.Mode == ModePassive {
		s.setStage(StageOpenPassive)
		svc, err := openPassiveSession(s.ctx, s)
		if err != nil || svc == nil {
			detail := "passive_open_err"
			switch {
			case errors.Is(err, ErrPermission):
				detail = "passive_open_permission"
			case errors.Is(err, ErrComponent):
				detail = "passive_open_component"
			case errors.Is(err, ErrInterface):
				detail = "passive_open_interface"
			case err == nil:
				detail = "passive_nil_service"
			}
			return nil, StageOpenPassive, detail, err
		}
		return svc, StageOpenPassive, "", nil
	}
	s.setStage(StageOpenDevice)
	sink := newDiagSink(s.recordPrimary)
	dev, err := b.device(withDiagSink(s.ctx, sink), s.cfg)
	s.mu.Lock()
	s.device = dev // even partial opens need Close
	s.mu.Unlock()
	if err != nil || dev == nil {
		detail := sink.openDetail()
		if detail == "" {
			detail = "device_open_err"
		}
		return nil, StageOpenDevice, detail, backendFailure(err, ErrDeviceUnavailable)
	}
	if err := s.ctx.Err(); err != nil {
		return nil, StageOpenDevice, "", err
	}
	s.setStage(StageOpenStack)
	svc, err := b.stack(s.ctx, s, dev)
	if err != nil || svc == nil {
		detail := "stack_open_err"
		if err == nil {
			detail = "stack_nil_service"
		}
		return nil, StageOpenStack, detail, err
	}
	return svc, StageOpenStack, "", nil
}

func (s *Session) run(b backends) {
	defer close(s.done)
	svc, openStage, openDetail, err := s.open(b)
	openElapsed := elapsedMS(s.startedAt)
	s.mu.Lock()
	s.openMS = openElapsed
	s.mu.Unlock()
	var serving <-chan error
	var failure error
	if s.ctx.Err() == nil {
		if err != nil || svc == nil {
			fallback := ErrProxyUnavailable
			switch s.cfg.Mode {
			case ModeTUN:
				fallback = ErrStackUnavailable
			case ModePassive:
				fallback = ErrDeviceUnavailable
			}
			failure = backendFailure(err, fallback)
			s.recordPrimary(openStage, failure, openDetail)
		} else {
			runElapsed := elapsedMS(s.startedAt)
			s.mu.Lock()
			s.state = Running
			s.stage = StageRunning
			s.runningMS = runElapsed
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
				serveStage := StageRunning
				serveDetail := "serve_terminated"
				if s.cfg.Mode == ModeProxy {
					serveStage = StageProxyServe
					serveDetail = "proxy_serve_err"
				}
				s.recordPrimary(serveStage, failure, serveDetail)
			}
		case <-s.ctx.Done():
		}
	}

	s.mu.Lock()
	s.state = Stopping
	s.stage = StageStopping
	s.cleanupState = CleanupPending
	s.mu.Unlock()
	s.cancel()

	s.setStage(StageCleanup)
	cleanupFailed := false
	cleanupDetail := ""
	if svc != nil && svc.Close() != nil {
		cleanupFailed = true
		cleanupDetail = "svc_close_err"
		failure = ErrCleanup
	}
	s.mu.Lock()
	dev := s.device
	s.mu.Unlock()
	if dev != nil && dev.Close() != nil {
		cleanupFailed = true
		if cleanupDetail == "" {
			cleanupDetail = "device_close_err"
			if dd, ok := dev.(diagnosticDevice); ok {
				if det := sanitizeDiagToken(dd.deviceDiag().CleanupDetail); det != "" && det != "none" {
					cleanupDetail = det
				}
			}
		}
		failure = ErrCleanup
	}
	if serving != nil {
		err = <-serving
	}
	if errors.Is(err, ErrCleanup) {
		cleanupFailed = true
		if cleanupDetail == "" {
			cleanupDetail = "serve_cleanup_err"
		}
		failure = ErrCleanup
	}
	if cleanupFailed {
		s.recordPrimary(StageCleanup, ErrCleanup, cleanupDetail)
	}
	s.workers.Wait()
	doneElapsed := elapsedMS(s.startedAt)
	s.mu.Lock()
	s.state, s.failure = Stopped, failure
	s.stage = StageFinished
	s.doneMS = doneElapsed
	if cleanupFailed {
		s.cleanupState = CleanupFailed
		s.cleanupDetail = sanitizeDiagToken(cleanupDetail)
	} else {
		s.cleanupState = CleanupOK
		s.cleanupDetail = "none"
	}
	if failure != nil {
		s.state = Failed
	}
	s.mu.Unlock()
}

// Stop is idempotent. A timeout is not proof of cleanup; Done stays open.
func (s *Session) Stop() error {
	s.mu.Lock()
	if s.stopReqMS < 0 {
		s.stopReqMS = elapsedMS(s.startedAt)
	}
	s.mu.Unlock()
	s.cancel()
	select {
	case <-s.done:
		return s.failure
	case <-time.After(5 * time.Second):
		s.mu.Lock()
		s.stopTimedOut = true
		s.mu.Unlock()
		return ErrStopTimeout
	}
}

// Diagnostics returns a redacted, copy-safe summary of this session.
func (s *Session) Diagnostics() Diagnostics {
	return s.buildDiagnostics()
}

func (s *Session) buildDiagnostics() Diagnostics {
	s.mu.Lock()
	cfg := s.cfg
	dev := s.device
	d := Diagnostics{
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		OSVersion:          platformOSVersion(),
		GoVersion:          sanitizeVersionToken(runtime.Version()),
		Mode:               cfg.Mode,
		Scope:              diagScope(cfg),
		Exit:               cfg.Exit,
		TargetConfigured:   cfg.TargetIPv4 != "",
		UpstreamConfigured: cfg.Upstream != "",
		HelperError:        "none",
		State:              s.state,
		Stage:              s.stage,
		OpenMS:             s.openMS,
		RunningMS:          s.runningMS,
		FirstErrorMS:       s.firstErrorMS,
		StopReqMS:          s.stopReqMS,
		DoneMS:             s.doneMS,
		StopTimedOut:       s.stopTimedOut,
		PrimaryStage:       s.primaryStage,
		PrimaryError:       ErrorCode(s.primaryErr),
		PrimaryDetail:      sanitizeDiagToken(s.primaryDetail),
		TerminalError:      ErrorCode(s.failure),
		CleanupState:       s.cleanupState,
		CleanupDetail:      sanitizeDiagToken(s.cleanupDetail),
		Device: DeviceDiag{
			Kind:            "none",
			LastHealth:      "unchecked",
			LastErrorStage:  StageIdle,
			LastErrorDetail: "none",
			CleanupDetail:   "none",
		},
		FlowsActive:   s.active,
		FlowsStarted:  s.flowsStarted,
		FlowsFinished: s.flowsFinished,
		FlowsRejected: s.flowsRejected,
		RecordsStored: s.log.count,
		RecordsCap:    MaxRecords,
	}
	if s.startedAt.IsZero() {
		d.OpenMS = -1
		d.RunningMS = -1
		d.FirstErrorMS = -1
		d.StopReqMS = -1
		d.DoneMS = -1
	}
	s.mu.Unlock()

	if dev != nil {
		if dd, ok := dev.(diagnosticDevice); ok {
			d.Device = dd.deviceDiag()
		} else {
			d.Device.Kind = "custom"
			d.Device.Open = d.State == Starting || d.State == Running || d.State == Stopping
		}
	}
	return d
}
