package capture

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DiagStage identifies the fixed lifecycle phase where a capture session is
// running or where its primary fault occurred.
type DiagStage string

const (
	StageIdle          DiagStage = "idle"
	StageValidate      DiagStage = "validate"
	StageOpenProxy     DiagStage = "open_proxy"
	StageOpenDevice    DiagStage = "open_device"
	StageOpenPassive   DiagStage = "open_passive"
	StageOpenStack     DiagStage = "open_stack"
	StageRunning       DiagStage = "running"
	StageDeviceRead    DiagStage = "device_read"
	StageDeviceWrite   DiagStage = "device_write"
	StageDeviceMonitor DiagStage = "device_monitor"
	StageDeviceDial    DiagStage = "device_dial"
	StageStackRead     DiagStage = "stack_read"
	StageStackWrite    DiagStage = "stack_write"
	StageStackLink     DiagStage = "stack_link"
	StageProxyServe    DiagStage = "proxy_serve"
	StageStopping      DiagStage = "stopping"
	StageCleanup       DiagStage = "cleanup"
	StageFinished      DiagStage = "finished"
)

// CleanupState reports teardown progress independently of the primary fault.
type CleanupState string

const (
	CleanupNotRun  CleanupState = "not_run"
	CleanupPending CleanupState = "pending"
	CleanupOK      CleanupState = "ok"
	CleanupFailed  CleanupState = "failed"
)

// DeviceDiag holds fixed, redacted device status and packet counters.
// It never includes IP addresses, hostnames, MACs, paths, or raw OS text.
type DeviceDiag struct {
	Kind             string
	MTU              int
	Open             bool
	HealthChecks     uint64
	HealthRetries    uint64
	LastHealth       string
	PacketsRead      uint64
	PacketsNonIPv4   uint64
	PacketsFiltered  uint64
	ReadZeroIgnored  uint64
	PacketsWritten   uint64
	WriteDropsNoBufs uint64
	LastErrorStage   DiagStage
	LastErrorDetail  string
	CleanupDetail    string
}

// Diagnostics is a redacted, copy-safe summary of a capture session.
// Every string field is either a fixed enum token or a sanitized version;
// credentials, traffic payloads, real addresses, account paths, and raw
// system errors never enter this structure.
type Diagnostics struct {
	OS        string
	Arch      string
	OSVersion string
	GoVersion string

	Mode               Mode
	Scope              string
	Exit               Exit
	TargetConfigured   bool
	UpstreamConfigured bool

	HelperState HelperState
	HelperError string

	State State
	Stage DiagStage

	// Relative timestamps in milliseconds from session creation (-1 if unset).
	OpenMS       int64
	RunningMS    int64
	FirstErrorMS int64
	StopReqMS    int64
	DoneMS       int64
	StopTimedOut bool

	// Write-once primary fault, never overwritten by cleanup or secondary stops.
	PrimaryStage  DiagStage
	PrimaryError  string
	PrimaryDetail string

	TerminalError string
	CleanupState  CleanupState
	CleanupDetail string

	Device        DeviceDiag
	FlowsActive   int
	FlowsStarted  uint64
	FlowsFinished uint64
	FlowsRejected uint64
	RecordsStored int
	RecordsCap    int
}

// diagnosticDevice is an optional interface implemented by platform Device
// backends to expose redacted status and packet counters to Session.Snapshot.
type diagnosticDevice interface {
	deviceDiag() DeviceDiag
}

type diagSinkKey struct{}

// diagSink lets platform device open/runtime paths report fixed, write-once
// primary fault tokens directly to the owning Session before closing sockets.
type diagSink struct {
	mu       sync.Mutex
	onFault  func(stage DiagStage, err error, detail string)
	openStep string
}

func newDiagSink(onFault func(stage DiagStage, err error, detail string)) *diagSink {
	return &diagSink{onFault: onFault}
}

func withDiagSink(ctx context.Context, sink *diagSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, diagSinkKey{}, sink)
}

func diagSinkFromContext(ctx context.Context) *diagSink {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(diagSinkKey{}).(*diagSink)
	return sink
}

func (k *diagSink) recordOpenDetail(detail string) {
	if k == nil {
		return
	}
	token := sanitizeDiagToken(detail)
	if token == "" || token == "none" {
		return
	}
	k.mu.Lock()
	if k.openStep == "" {
		k.openStep = token
	}
	k.mu.Unlock()
}

func (k *diagSink) openDetail() string {
	if k == nil {
		return ""
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.openStep
}

func (k *diagSink) recordFault(stage DiagStage, err error, detail string) {
	if k == nil || k.onFault == nil {
		return
	}
	k.onFault(stage, err, sanitizeDiagToken(detail))
}

// ErrorCode maps known capture and context sentinel errors to fixed tokens.
// Raw err.Error() strings are never returned.
func ErrorCode(err error) string {
	if err == nil {
		return "none"
	}
	switch {
	case errors.Is(err, ErrMode):
		return "mode"
	case errors.Is(err, ErrListen):
		return "listen"
	case errors.Is(err, ErrTarget):
		return "target"
	case errors.Is(err, ErrExit):
		return "exit"
	case errors.Is(err, ErrUpstream):
		return "upstream"
	case errors.Is(err, ErrLoop):
		return "loop"
	case errors.Is(err, ErrInterface):
		return "interface"
	case errors.Is(err, ErrProxyUnavailable):
		return "proxy_unavailable"
	case errors.Is(err, ErrStackUnavailable):
		return "stack_unavailable"
	case errors.Is(err, ErrHelperTimeout):
		return "helper_timeout"
	case errors.Is(err, ErrDeviceUnavailable):
		return "device_unavailable"
	case errors.Is(err, ErrPermission):
		return "permission"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrComponent):
		return "component"
	case errors.Is(err, ErrCleanup):
		return "cleanup"
	case errors.Is(err, ErrService):
		return "service"
	case errors.Is(err, ErrStopTimeout):
		return "stop_timeout"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrUDPBlocked):
		return "udp_blocked"
	case errors.Is(err, ErrDial):
		return "dial"
	case errors.Is(err, ErrTransfer):
		return "transfer"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	default:
		return "unknown"
	}
}

func diagScope(cfg Config) string {
	switch cfg.Mode {
	case ModeProxy:
		return "loopback_proxy"
	case ModeTUN:
		if cfg.EffectiveScope() == ScopeAllPublicIPv4 {
			return string(ScopeAllPublicIPv4)
		}
		return string(ScopeSingleIPv4)
	case ModePassive:
		return "passive_interface"
	default:
		return "none"
	}
}

func diagModeToken(m Mode) string {
	switch m {
	case ModeProxy:
		return string(ModeProxy)
	case ModeTUN:
		return string(ModeTUN)
	case ModePassive:
		return string(ModePassive)
	default:
		return "none"
	}
}

func diagExitToken(e Exit) string {
	switch e {
	case Direct, HTTPProxy, SOCKS5:
		return string(e)
	default:
		return "none"
	}
}

func diagStateToken(st State) string {
	switch st {
	case Starting, Running, Stopping, Stopped, Failed:
		return string(st)
	default:
		return "idle"
	}
}

func diagStageToken(st DiagStage) string {
	switch st {
	case StageIdle, StageValidate, StageOpenProxy, StageOpenDevice, StageOpenPassive, StageOpenStack,
		StageRunning, StageDeviceRead, StageDeviceWrite, StageDeviceMonitor,
		StageDeviceDial, StageStackRead, StageStackWrite, StageStackLink,
		StageProxyServe, StageStopping, StageCleanup, StageFinished:
		return string(st)
	default:
		return string(StageIdle)
	}
}

func diagCleanupToken(st CleanupState) string {
	switch st {
	case CleanupNotRun, CleanupPending, CleanupOK, CleanupFailed:
		return string(st)
	default:
		return string(CleanupNotRun)
	}
}

func diagHelperStateToken(st HelperState) string {
	if st == "" {
		return "unchecked"
	}
	return string(sanitizeHelperState(st))
}

func sanitizeDiagToken(raw string) string {
	if raw == "" {
		return "none"
	}
	if len(raw) > 64 {
		return "unknown"
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return "unknown"
		}
	}
	return raw
}

func sanitizeVersionToken(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 32 {
		return "unknown"
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '.' || ch == '-' || ch == '_') {
			return "unknown"
		}
	}
	return s
}

// NewDiagnostics returns a redacted baseline Diagnostics record for pre-start,
// validation, or synchronous start-failure states.
func NewDiagnostics(cfg Config, state State, stage DiagStage, err error, detail string) Diagnostics {
	d := Diagnostics{
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		OSVersion:          platformOSVersion(),
		GoVersion:          sanitizeVersionToken(runtime.Version()),
		Mode:               cfg.Mode,
		Scope:              diagScope(cfg),
		Exit:               cfg.Exit,
		TargetConfigured:   strings.TrimSpace(cfg.TargetIPv4) != "",
		UpstreamConfigured: strings.TrimSpace(cfg.Upstream) != "",
		HelperError:        "none",
		State:              state,
		Stage:              stage,
		OpenMS:             -1,
		RunningMS:          -1,
		FirstErrorMS:       -1,
		StopReqMS:          -1,
		DoneMS:             -1,
		PrimaryStage:       StageIdle,
		PrimaryError:       "none",
		PrimaryDetail:      "none",
		TerminalError:      "none",
		CleanupState:       CleanupNotRun,
		CleanupDetail:      "none",
		Device: DeviceDiag{
			Kind:            "none",
			LastHealth:      "unchecked",
			LastErrorStage:  StageIdle,
			LastErrorDetail: "none",
			CleanupDetail:   "none",
		},
		RecordsCap: MaxRecords,
	}
	if err != nil {
		code := ErrorCode(err)
		d.PrimaryStage = stage
		d.PrimaryError = code
		d.PrimaryDetail = sanitizeDiagToken(detail)
		d.TerminalError = code
		d.FirstErrorMS = 0
	}
	return d
}

// Format renders Diagnostics into a fixed, redacted plain-text key=value block
// suitable for copying to the clipboard and sharing for troubleshooting.
func (d Diagnostics) Format() string {
	osName := sanitizeDiagToken(d.OS)
	if osName == "none" {
		osName = sanitizeDiagToken(runtime.GOOS)
	}
	archName := sanitizeDiagToken(d.Arch)
	if archName == "none" {
		archName = sanitizeDiagToken(runtime.GOARCH)
	}
	osVer := sanitizeVersionToken(d.OSVersion)
	goVer := sanitizeVersionToken(d.GoVersion)
	if goVer == "unknown" {
		goVer = sanitizeVersionToken(runtime.Version())
	}
	scope := sanitizeDiagToken(d.Scope)
	if scope == "none" && d.Mode != "" {
		scope = diagScope(Config{Mode: d.Mode})
	}
	helperErr := sanitizeDiagToken(d.HelperError)
	primaryErr := sanitizeDiagToken(d.PrimaryError)
	primaryDetail := sanitizeDiagToken(d.PrimaryDetail)
	terminalErr := sanitizeDiagToken(d.TerminalError)
	cleanupDetail := sanitizeDiagToken(d.CleanupDetail)
	devKind := sanitizeDiagToken(d.Device.Kind)
	devHealth := sanitizeDiagToken(d.Device.LastHealth)
	if devHealth == "none" {
		devHealth = "unchecked"
	}
	devErrDetail := sanitizeDiagToken(d.Device.LastErrorDetail)
	devCleanupDetail := sanitizeDiagToken(d.Device.CleanupDetail)
	recordsCap := d.RecordsCap
	if recordsCap <= 0 {
		recordsCap = MaxRecords
	}

	var b strings.Builder
	b.Grow(768)
	b.WriteString("GoRequest Capture Diagnostics v1\n")
	fmt.Fprintf(&b, "platform.os=%s\n", osName)
	fmt.Fprintf(&b, "platform.arch=%s\n", archName)
	fmt.Fprintf(&b, "platform.os_version=%s\n", osVer)
	fmt.Fprintf(&b, "platform.go=%s\n", goVer)
	fmt.Fprintf(&b, "config.mode=%s\n", diagModeToken(d.Mode))
	fmt.Fprintf(&b, "config.scope=%s\n", scope)
	fmt.Fprintf(&b, "config.exit=%s\n", diagExitToken(d.Exit))
	fmt.Fprintf(&b, "config.target_configured=%t\n", d.TargetConfigured)
	fmt.Fprintf(&b, "config.upstream_configured=%t\n", d.UpstreamConfigured)
	fmt.Fprintf(&b, "helper.state=%s\n", diagHelperStateToken(d.HelperState))
	fmt.Fprintf(&b, "helper.error=%s\n", helperErr)
	fmt.Fprintf(&b, "session.state=%s\n", diagStateToken(d.State))
	fmt.Fprintf(&b, "session.stage=%s\n", diagStageToken(d.Stage))
	fmt.Fprintf(&b, "timing.open_ms=%d\n", d.OpenMS)
	fmt.Fprintf(&b, "timing.running_ms=%d\n", d.RunningMS)
	fmt.Fprintf(&b, "timing.first_error_ms=%d\n", d.FirstErrorMS)
	fmt.Fprintf(&b, "timing.stop_requested_ms=%d\n", d.StopReqMS)
	fmt.Fprintf(&b, "timing.done_ms=%d\n", d.DoneMS)
	fmt.Fprintf(&b, "timing.stop_timed_out=%t\n", d.StopTimedOut)
	fmt.Fprintf(&b, "cause.primary_stage=%s\n", diagStageToken(d.PrimaryStage))
	fmt.Fprintf(&b, "cause.primary_error=%s\n", primaryErr)
	fmt.Fprintf(&b, "cause.primary_detail=%s\n", primaryDetail)
	fmt.Fprintf(&b, "cause.terminal_error=%s\n", terminalErr)
	fmt.Fprintf(&b, "cleanup.state=%s\n", diagCleanupToken(d.CleanupState))
	fmt.Fprintf(&b, "cleanup.detail=%s\n", cleanupDetail)
	fmt.Fprintf(&b, "device.kind=%s\n", devKind)
	fmt.Fprintf(&b, "device.mtu=%d\n", max(0, d.Device.MTU))
	fmt.Fprintf(&b, "device.open=%t\n", d.Device.Open)
	fmt.Fprintf(&b, "device.health_checks=%d\n", d.Device.HealthChecks)
	fmt.Fprintf(&b, "device.health_retries=%d\n", d.Device.HealthRetries)
	fmt.Fprintf(&b, "device.last_health=%s\n", devHealth)
	fmt.Fprintf(&b, "device.last_error_stage=%s\n", diagStageToken(d.Device.LastErrorStage))
	fmt.Fprintf(&b, "device.last_error_detail=%s\n", devErrDetail)
	fmt.Fprintf(&b, "device.cleanup_detail=%s\n", devCleanupDetail)
	fmt.Fprintf(&b, "device.packets_read=%d\n", d.Device.PacketsRead)
	fmt.Fprintf(&b, "device.packets_non_ipv4=%d\n", d.Device.PacketsNonIPv4)
	fmt.Fprintf(&b, "device.packets_filtered=%d\n", d.Device.PacketsFiltered)
	fmt.Fprintf(&b, "device.read_zero_ignored=%d\n", d.Device.ReadZeroIgnored)
	fmt.Fprintf(&b, "device.packets_written=%d\n", d.Device.PacketsWritten)
	fmt.Fprintf(&b, "device.write_drops_nobufs=%d\n", d.Device.WriteDropsNoBufs)
	fmt.Fprintf(&b, "counts.flows_active=%d\n", max(0, d.FlowsActive))
	fmt.Fprintf(&b, "counts.flows_started=%d\n", d.FlowsStarted)
	fmt.Fprintf(&b, "counts.flows_finished=%d\n", d.FlowsFinished)
	fmt.Fprintf(&b, "counts.flows_rejected=%d\n", d.FlowsRejected)
	fmt.Fprintf(&b, "counts.records_buffered=%d\n", max(0, d.RecordsStored))
	fmt.Fprintf(&b, "counts.records_cap=%d\n", recordsCap)
	return b.String()
}

func elapsedMS(since time.Time) int64 {
	if since.IsZero() {
		return -1
	}
	ms := time.Since(since).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}
