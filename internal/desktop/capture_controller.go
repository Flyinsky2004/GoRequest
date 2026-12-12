package desktop

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
)

const (
	gr53CaptureDefaultListenPort      = "8080"
	gr53CaptureDefaultRefreshInterval = 250 * time.Millisecond
	gr53CaptureMaxRenderRows          = 100
)

// gr53CaptureSession is the subset of *capture.Session consumed by the desktop
// controller. Production always uses capture.Start directly; tests may inject a
// stub implementing this interface to exercise async lifecycle transitions
// without starting real listeners or platform devices.
type gr53CaptureSession interface {
	Config() capture.Config
	Snapshot() capture.Snapshot
	Clear()
	Stop() error
	Done() <-chan struct{}
}

func gr53CaptureDefaultStart(ctx context.Context, cfg capture.Config) (gr53CaptureSession, error) {
	s, err := capture.Start(ctx, cfg)
	if err != nil || s == nil {
		return nil, err
	}
	return s, nil
}

// gr53CaptureController owns per-window state for the GR53 capture workspace.
// It is stored directly on App (no global map, no persistence, no shared
// project mutation) and its fields are mutated exclusively on the owning
// window's UI thread.
type gr53CaptureController struct {
	helper                                  captureHelper
	configScroll, recordsScroll, pageScroll ui.ScrollState

	// Editable draft inputs (frozen while session != nil).
	modeIndex      int    // 0 = ModeProxy, 1 = ModeTUN
	tunScopeIndex  int    // 0 = ScopeSingleIPv4, 1 = ScopeAllPublicIPv4
	listenPortText string // used only in ModeProxy
	targetIPv4Text string // used only in ModeTUN + ScopeSingleIPv4
	exitIndex      int    // 0 = Direct, 1 = HTTPProxy, 2 = SOCKS5
	upstreamText   string // used only in HTTPProxy / SOCKS5

	// Target filter applied to rendered results (always editable).
	filterText string

	// Most recent redacted diagnostics record, retained across stop, failure,
	// Clear, and draft mode/egress/scope switches until the next real session
	// start or synchronous validation/start failure replaces it.
	lastDiag        capture.Diagnostics
	hasLastDiag     bool
	diagFeedback    string
	diagFeedbackErr bool

	// Active session lifecycle state.
	generation     uint64
	session        gr53CaptureSession
	sessionCancel  context.CancelFunc
	stopPolling    chan struct{}
	abortWatch     chan struct{}
	clearEpoch     *atomic.Uint64
	stopping       bool
	stopDispatched bool
	stopTimedOut   bool
	cleanupFailed  bool
	frozenCfg      capture.Config
	hasFrozenCfg   bool
	snapshot       capture.Snapshot
	startErr       error

	// Window ownership and teardown tracking.
	hookedWin window
	destroyed bool

	// Test-only hooks; always nil / zero in production.
	startFn          func(context.Context, capture.Config) (gr53CaptureSession, error)
	refreshInterval  time.Duration
	writeClipboardFn func(*ui.Context, string) bool
}

func newGR53CaptureController() *gr53CaptureController {
	return &gr53CaptureController{
		listenPortText: gr53CaptureDefaultListenPort,
	}
}

func (a *App) gr53Capture(create bool) *gr53CaptureController {
	if a == nil {
		return nil
	}
	if a.capture == nil {
		if !create {
			return nil
		}
		a.capture = newGR53CaptureController()
	}
	a.capture.ensureWindowHook(a)
	return a.capture
}

func (c *gr53CaptureController) ensureWindowHook(a *App) {
	if a == nil || a.win == nil || c.hookedWin == a.win {
		return
	}
	win := a.win
	c.hookedWin = win
	key := weak.Make(a)
	win.OnClosed(func() {
		owner := key.Value()
		if owner == nil || owner.win != win {
			return
		}
		owner.gr53CaptureOnWindowClosed()
	})
}

// isFrozen reports whether configuration changes and new starts are locked
// because a session is starting, running, or still cleaning up.
func (c *gr53CaptureController) isFrozen() bool {
	return c != nil && (c.session != nil || c.destroyed)
}

func (c *gr53CaptureController) selectedMode() capture.Mode {
	if c != nil && c.hasFrozenCfg && c.session != nil {
		return c.frozenCfg.Mode
	}
	if c != nil && c.modeIndex == 1 {
		return capture.ModeTUN
	}
	return capture.ModeProxy
}

func (c *gr53CaptureController) selectedExit() capture.Exit {
	if c != nil && c.hasFrozenCfg && c.session != nil {
		return c.frozenCfg.Exit
	}
	if c == nil {
		return capture.Direct
	}
	switch c.exitIndex {
	case 1:
		return capture.HTTPProxy
	case 2:
		return capture.SOCKS5
	default:
		return capture.Direct
	}
}

// selectedScope reports the TUN routing scope currently shown. While a session
// is active the frozen scope wins so the UI cannot imply a scope change that
// the running session did not take.
func (c *gr53CaptureController) selectedScope() capture.Scope {
	if c != nil && c.hasFrozenCfg && c.session != nil && c.frozenCfg.Mode == capture.ModeTUN {
		if c.frozenCfg.EffectiveScope() == capture.ScopeAllPublicIPv4 {
			return capture.ScopeAllPublicIPv4
		}
		return capture.ScopeSingleIPv4
	}
	if c != nil && c.tunScopeIndex == 1 {
		return capture.ScopeAllPublicIPv4
	}
	return capture.ScopeSingleIPv4
}

func (c *gr53CaptureController) selectedScopeIndex() int {
	if c.selectedScope() == capture.ScopeAllPublicIPv4 {
		return 1
	}
	return 0
}

func (c *gr53CaptureController) displayListenPort() string {
	if c != nil && c.hasFrozenCfg && c.session != nil && c.frozenCfg.Mode == capture.ModeProxy {
		return strconv.Itoa(c.frozenCfg.ListenPort)
	}
	if c == nil {
		return gr53CaptureDefaultListenPort
	}
	return c.listenPortText
}

func (c *gr53CaptureController) displayTargetIPv4() string {
	if c != nil && c.hasFrozenCfg && c.session != nil && c.frozenCfg.Mode == capture.ModeTUN {
		return c.frozenCfg.TargetIPv4
	}
	if c == nil {
		return ""
	}
	return c.targetIPv4Text
}

func (c *gr53CaptureController) displayUpstream() string {
	if c != nil && c.hasFrozenCfg && c.session != nil {
		return c.frozenCfg.Upstream
	}
	if c == nil {
		return ""
	}
	return c.upstreamText
}

func (c *gr53CaptureController) displayState() capture.State {
	if c == nil {
		return ""
	}
	if c.session != nil {
		if c.stopping {
			return capture.Stopping
		}
		if c.snapshot.State != "" {
			return c.snapshot.State
		}
		return capture.Starting
	}
	if c.snapshot.State != "" {
		return c.snapshot.State
	}
	if c.startErr != nil {
		return capture.Failed
	}
	return ""
}

func (c *gr53CaptureController) displayError() error {
	if c == nil {
		return nil
	}
	if c.startErr != nil {
		return c.startErr
	}
	return c.snapshot.Error
}

// buildConfig constructs an immutable capture.Config from the currently
// visible mode and egress inputs and validates it via capture.Config.Validate.
func (c *gr53CaptureController) buildConfig() (capture.Config, error) {
	if c == nil {
		return capture.Config{}, capture.ErrMode
	}
	var cfg capture.Config
	switch c.modeIndex {
	case 0:
		port, err := gr53CaptureParsePort(c.listenPortText)
		if err != nil {
			return capture.Config{}, err
		}
		cfg.Mode = capture.ModeProxy
		cfg.ListenPort = port
	case 1:
		cfg.Mode = capture.ModeTUN
		if c.selectedScope() == capture.ScopeAllPublicIPv4 {
			cfg.Scope = capture.ScopeAllPublicIPv4
			cfg.TargetIPv4 = ""
		} else {
			cfg.Scope = capture.ScopeSingleIPv4
			cfg.TargetIPv4 = strings.TrimSpace(c.targetIPv4Text)
		}
	default:
		return capture.Config{}, capture.ErrMode
	}

	switch c.exitIndex {
	case 0:
		cfg.Exit = capture.Direct
	case 1:
		cfg.Exit = capture.HTTPProxy
		cfg.Upstream = strings.TrimSpace(c.upstreamText)
	case 2:
		cfg.Exit = capture.SOCKS5
		cfg.Upstream = strings.TrimSpace(c.upstreamText)
	default:
		return capture.Config{}, capture.ErrExit
	}

	if err := cfg.Validate(); err != nil {
		return capture.Config{}, err
	}
	return cfg, nil
}

func gr53CaptureParsePort(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 5 || s[0] == '0' {
		return 0, capture.ErrListen
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, capture.ErrListen
		}
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, capture.ErrListen
	}
	return p, nil
}

func (a *App) captureSelected() bool {
	return a.capture != nil && !a.capture.destroyed && a.pages.Location() == "/capture"
}

// GR53OpenCapture selects this window's capture page without starting a session.
func (a *App) GR53OpenCapture() {
	if a == nil || a.closed {
		return
	}
	c := a.gr53Capture(true)
	if c == nil || c.destroyed || a.captureSelected() {
		return
	}
	if a.pages.CanGoForward() {
		a.pages.Forward()
	} else {
		a.pages.Push("/capture")
	}
	a.capturePageChanged()
}

// GR53CaptureSetMode switches the draft capture mode when no session is active.
// Switching never starts a session implicitly.
func (a *App) GR53CaptureSetMode(mode capture.Mode) {
	c := a.gr53Capture(true)
	if c == nil || c.isFrozen() {
		return
	}
	next := 0
	if mode == capture.ModeTUN {
		next = 1
	} else if mode != capture.ModeProxy {
		return
	}
	if c.modeIndex != next {
		c.modeIndex = next
		a.capturePageChanged()
		c.startErr = nil
		if c.session == nil && !errors.Is(c.snapshot.Error, capture.ErrCleanup) {
			c.snapshot.Error = nil
			if c.snapshot.State == capture.Failed {
				c.snapshot.State = ""
			}
		}
	}
}

// GR53CaptureSetExit switches the draft egress mode when no session is active.
// Switching never starts a session implicitly.
func (a *App) GR53CaptureSetExit(exit capture.Exit) {
	c := a.gr53Capture(true)
	if c == nil || c.isFrozen() {
		return
	}
	var next int
	switch exit {
	case capture.Direct:
		next = 0
	case capture.HTTPProxy:
		next = 1
	case capture.SOCKS5:
		next = 2
	default:
		return
	}
	if c.exitIndex != next {
		c.exitIndex = next
		c.startErr = nil
	}
}

// GR53CaptureSetScope switches the draft TUN routing scope when no session is
// active. Switching never starts a session and never discards the retained
// diagnostics record of the previous session.
func (a *App) GR53CaptureSetScope(scope capture.Scope) {
	c := a.gr53Capture(true)
	if c == nil || c.isFrozen() {
		return
	}
	var next int
	switch scope {
	case capture.ScopeSingleIPv4:
		next = 0
	case capture.ScopeAllPublicIPv4:
		next = 1
	default:
		return
	}
	if c.tunScopeIndex != next {
		c.tunScopeIndex = next
		c.startErr = nil
	}
}

// GR53CaptureStart validates and freezes the current configuration, calls
// capture.Start with a cancelable parent context, and observes the session off
// the UI thread. Re-entrant calls while a session is active are ignored.
func (a *App) GR53CaptureStart() {
	if a == nil || a.closed || a.win == nil || a.win.IsDestroyed() {
		return
	}
	c := a.gr53Capture(true)
	if c == nil || c.isFrozen() {
		return
	}
	cfg, err := c.buildConfig()
	if err != nil {
		c.startErr = err
		// A new synchronous validation failure replaces the retained record;
		// only sanitized booleans/tokens from the draft enter Diagnostics.
		c.recordDiag(c.diagDraftRecord(capture.Failed, capture.StageValidate, err, "validate"))
		return
	}

	startFn := c.startFn
	if startFn == nil {
		startFn = gr53CaptureDefaultStart
	}
	parentCtx, cancel := context.WithCancel(context.Background())
	sess, err := startFn(parentCtx, cfg)
	if err != nil || sess == nil {
		cancel()
		if err == nil {
			err = capture.ErrService
		}
		c.startErr = err
		c.recordDiag(capture.NewDiagnostics(cfg, capture.Failed, capture.StageValidate, err, "start_failed"))
		return
	}

	c.generation++
	gen := c.generation
	c.session = sess
	c.sessionCancel = cancel
	c.stopPolling = make(chan struct{})
	c.abortWatch = make(chan struct{})
	c.clearEpoch = &atomic.Uint64{}
	c.stopping = false
	c.stopDispatched = false
	c.stopTimedOut = false
	c.cleanupFailed = false
	c.startErr = nil
	c.frozenCfg = sess.Config()
	c.hasFrozenCfg = true

	snap := sess.Snapshot()
	if snap.State != capture.Running {
		snap.ListenAddr = ""
	}
	c.snapshot = snap
	c.adoptSnapshotDiag(snap)

	ownerKey := weak.Make(a)
	win := a.win
	interval := c.refreshInterval
	if interval <= 0 {
		interval = gr53CaptureDefaultRefreshInterval
	}
	go gr53CaptureObserveSession(
		sess,
		cancel,
		gen,
		ownerKey,
		win,
		interval,
		c.stopPolling,
		c.abortWatch,
		c.clearEpoch,
	)
}

// GR53CaptureStop cancels the active session's parent context first and calls
// Session.Stop off the UI thread. Idempotent and safe to call during Starting,
// Running, or Stopping.
func (a *App) GR53CaptureStop() {
	if a == nil {
		return
	}
	c := a.gr53Capture(false)
	if c == nil || c.session == nil {
		return
	}
	if c.sessionCancel != nil {
		c.sessionCancel()
	}
	c.closeStopPolling()
	c.stopping = true
	c.snapshot.State = capture.Stopping
	c.snapshot.ListenAddr = ""

	if c.stopDispatched {
		return
	}
	c.stopDispatched = true
	sess := c.session
	gen := c.generation
	ownerKey := weak.Make(a)
	win := a.win
	go gr53CaptureStopWorker(sess, gen, ownerKey, win)
}

// GR53CaptureClear atomically clears the active session's record log (if any)
// and empties the currently displayed records immediately.
func (a *App) GR53CaptureClear() {
	if a == nil {
		return
	}
	c := a.gr53Capture(false)
	if c == nil {
		return
	}
	if c.session != nil {
		c.session.Clear()
		if c.clearEpoch != nil {
			c.clearEpoch.Add(1)
		}
	}
	c.snapshot.Records = nil
}

// GR53CaptureCopyDiagnostics copies the most recent redacted diagnostics
// record, using an idle draft record before the first session. It reports
// success only after the text reached the clipboard hook or ui.Context, and
// records localized feedback for both outcomes so failure is never silent or
// misreported as success.
func (a *App) GR53CaptureCopyDiagnostics(c *ui.Context) bool {
	if a == nil {
		return false
	}
	m := a.gr53CaptureMsg()
	ctrl := a.gr53Capture(false)
	text := ""
	if ctrl != nil {
		text = ctrl.diagnosticsReport()
	}
	ok := false
	if text != "" {
		switch {
		case ctrl != nil && ctrl.writeClipboardFn != nil:
			ok = ctrl.writeClipboardFn(c, text)
		case c != nil:
			c.WriteClipboard(text)
			ok = true
		}
	}
	if ctrl != nil {
		ctrl.diagFeedbackErr = !ok
		if ok {
			ctrl.diagFeedback = m.CopyDiagSuccess
		} else {
			ctrl.diagFeedback = m.CopyDiagFailed
		}
	}
	if ok {
		a.notifySuccess(m.CopyDiagSuccess)
	} else {
		a.notifyError(m.CopyDiagFailed, "")
	}
	return ok
}

// recordDiag stores a sanitized diagnostics record as the retained last
// session summary.
func (c *gr53CaptureController) recordDiag(d capture.Diagnostics) {
	if c == nil {
		return
	}
	c.lastDiag = d
	c.hasLastDiag = true
}

// adoptSnapshotDiag keeps the controller's retained record in step with the
// active session. Test stubs may return a zero-value Diagnostics (OS empty);
// those are synthesized from the frozen config and snapshot instead so the
// report still carries state, cause, cleanup, and counters.
func (c *gr53CaptureController) adoptSnapshotDiag(snap capture.Snapshot) {
	if c == nil {
		return
	}
	d := snap.Diagnostics
	if d.OS == "" {
		d = c.synthesizeDiag(snap)
	}
	c.recordDiag(d)
}

// synthesizeDiag builds a redacted record for a session that did not provide
// Diagnostics. It only copies fixed tokens, booleans, and counters.
func (c *gr53CaptureController) synthesizeDiag(snap capture.Snapshot) capture.Diagnostics {
	cfg := c.diagDraftConfig()
	if c.hasFrozenCfg {
		cfg = c.frozenCfg
	}
	stage := capture.StageIdle
	switch snap.State {
	case capture.Starting:
		stage = capture.StageValidate
	case capture.Running:
		stage = capture.StageRunning
	case capture.Stopping:
		stage = capture.StageStopping
	case capture.Stopped, capture.Failed:
		stage = capture.StageFinished
	}
	d := capture.NewDiagnostics(cfg, snap.State, stage, snap.Error, "")
	d.FlowsActive = max(0, snap.Active)
	if d.FlowsActive == 0 && len(snap.ActiveFlows) > 0 {
		d.FlowsActive = len(snap.ActiveFlows)
	}
	d.RecordsStored = len(snap.Records)
	switch {
	case snap.State == capture.Stopping:
		d.CleanupState = capture.CleanupPending
	case snap.State == capture.Failed && errors.Is(snap.Error, capture.ErrCleanup):
		d.CleanupState = capture.CleanupFailed
	case snap.State == capture.Stopped || snap.State == capture.Failed:
		d.CleanupState = capture.CleanupOK
	}
	if c.stopTimedOut {
		d.StopTimedOut = true
	}
	return d
}

// diagDraftConfig mirrors buildConfig's mode/scope/egress selection without
// any editable address, port, or upstream text.
func (c *gr53CaptureController) diagDraftConfig() capture.Config {
	cfg := capture.Config{Mode: capture.ModeProxy, Exit: capture.Direct}
	if c == nil {
		return cfg
	}
	if c.modeIndex == 1 {
		cfg.Mode = capture.ModeTUN
		cfg.Scope = c.selectedScope()
	}
	switch c.exitIndex {
	case 1:
		cfg.Exit = capture.HTTPProxy
	case 2:
		cfg.Exit = capture.SOCKS5
	}
	return cfg
}

// diagDraftRecord builds a redacted diagnostics record from the current draft
// selection. Configured flags are pure booleans derived from the visible
// fields; the address, port, and upstream text never enter the record.
func (c *gr53CaptureController) diagDraftRecord(state capture.State, stage capture.DiagStage, err error, detail string) capture.Diagnostics {
	cfg := c.diagDraftConfig()
	d := capture.NewDiagnostics(cfg, state, stage, err, detail)
	d.TargetConfigured = cfg.Mode == capture.ModeTUN &&
		cfg.EffectiveScope() == capture.ScopeSingleIPv4 &&
		strings.TrimSpace(c.displayTargetIPv4()) != ""
	d.UpstreamConfigured = c.selectedExit() != capture.Direct &&
		strings.TrimSpace(c.displayUpstream()) != ""
	return d
}

// diagnosticsReport renders the retained session record with the current
// Helper status refreshed, or an idle draft record before the first session.
// It never contains raw IPs, ports, hostnames, paths, payloads, or err.Error().
func (c *gr53CaptureController) diagnosticsReport() string {
	if c == nil {
		return ""
	}
	var d capture.Diagnostics
	if c.hasLastDiag {
		d = c.lastDiag
		if c.session != nil {
			d.State = c.displayState()
			d.FlowsActive = max(0, c.snapshot.Active)
			if d.FlowsActive == 0 && len(c.snapshot.ActiveFlows) > 0 {
				d.FlowsActive = len(c.snapshot.ActiveFlows)
			}
			d.RecordsStored = len(c.snapshot.Records)
			// Stop closes the polling channel before teardown completes, so
			// the retained record must reflect the pending cleanup and a stop
			// timeout without waiting for another snapshot.
			if c.stopping && d.CleanupState == capture.CleanupNotRun {
				d.CleanupState = capture.CleanupPending
			}
			if c.stopTimedOut {
				d.StopTimedOut = true
			}
		}
	} else {
		d = c.diagDraftRecord("", capture.StageIdle, nil, "")
	}
	d.HelperState = c.helper.state
	d.HelperError = capture.ErrorCode(c.helper.err)
	return d.Format()
}

// GR53CaptureClose returns to Requests. Only Stop or window teardown owns
// session cancellation. The helper probe belongs to the visible TUN page.
func (a *App) GR53CaptureClose() {
	if a == nil || !a.captureSelected() {
		return
	}
	a.pages.Back()
	a.capturePageChanged()
}

// gr53CaptureOnWindowClosed cancels and tears down this window's capture
// session when the owning window is closed or destroyed. Idempotent.
func (a *App) gr53CaptureOnWindowClosed() {
	if a == nil || a.capture == nil {
		return
	}
	c := a.capture
	if c.destroyed {
		return
	}
	c.destroyed = true
	c.helper.leave()
	c.generation++
	c.closeStopPolling()
	c.closeAbortWatch()
	if c.sessionCancel != nil {
		c.sessionCancel()
		c.sessionCancel = nil
	}
	if sess := c.session; sess != nil {
		c.session = nil
		if !c.stopDispatched {
			c.stopDispatched = true
			go func(s gr53CaptureSession) { _ = s.Stop() }(sess)
		}
	}
}

func (c *gr53CaptureController) closeStopPolling() {
	if c != nil && c.stopPolling != nil {
		close(c.stopPolling)
		c.stopPolling = nil
	}
}

func (c *gr53CaptureController) closeAbortWatch() {
	if c != nil && c.abortWatch != nil {
		close(c.abortWatch)
		c.abortWatch = nil
	}
}

func (c *gr53CaptureController) applySnapshotOnUI(owner *App, snap capture.Snapshot, epoch uint64, finished bool) {
	if !finished {
		if c.stopping {
			return
		}
		if c.clearEpoch != nil && epoch != c.clearEpoch.Load() {
			return
		}
		if snap.State != capture.Running {
			snap.ListenAddr = ""
		}
		c.snapshot = snap
		c.adoptSnapshotDiag(snap)
		return
	}

	c.closeStopPolling()
	c.closeAbortWatch()
	if c.sessionCancel != nil {
		c.sessionCancel()
		c.sessionCancel = nil
	}
	c.session = nil
	c.stopping = false
	c.stopDispatched = false
	c.stopTimedOut = false
	if snap.State != capture.Running {
		snap.ListenAddr = ""
	}
	c.snapshot = snap
	c.adoptSnapshotDiag(snap)
	if errors.Is(snap.Error, capture.ErrCleanup) {
		c.cleanupFailed = true
		if owner != nil && !owner.captureSelected() {
			owner.status = owner.gr53CaptureMsg().CleanupFailedNotice
		}
	}
}

func (c *gr53CaptureController) applyStopTimeoutOnUI() {
	if c.session == nil {
		return
	}
	c.stopTimedOut = true
}

// gr53CaptureMailbox coalesces periodic Snapshot updates onto the owning
// window's UI thread while guaranteeing that the terminal Done snapshot is
// never dropped and never overwritten by a stale tick.
type gr53CaptureMailbox struct {
	ownerKey weak.Pointer[App]
	win      window
	gen      uint64
	sess     gr53CaptureSession

	mu         sync.Mutex
	scheduled  bool
	hasSnap    bool
	snap       capture.Snapshot
	snapEpoch  uint64
	hasFinal   bool
	finalSnap  capture.Snapshot
	finalEpoch uint64
}

func newGR53CaptureMailbox(ownerKey weak.Pointer[App], win window, gen uint64, sess gr53CaptureSession) *gr53CaptureMailbox {
	return &gr53CaptureMailbox{
		ownerKey: ownerKey,
		win:      win,
		gen:      gen,
		sess:     sess,
	}
}

func (m *gr53CaptureMailbox) publish(snap capture.Snapshot, epoch uint64, finished bool) {
	if m.win == nil || m.win.IsDestroyed() {
		return
	}
	m.mu.Lock()
	if finished {
		m.hasFinal = true
		m.finalSnap = snap
		m.finalEpoch = epoch
	} else if !m.hasFinal {
		m.hasSnap = true
		m.snap = snap
		m.snapEpoch = epoch
	}
	schedule := !m.scheduled
	m.scheduled = true
	m.mu.Unlock()
	if !schedule {
		return
	}
	m.win.Update(func() {
		m.mu.Lock()
		isFinal := m.hasFinal
		deliverSnap := m.snap
		deliverEpoch := m.snapEpoch
		if isFinal {
			deliverSnap = m.finalSnap
			deliverEpoch = m.finalEpoch
		}
		hasAny := m.hasSnap || m.hasFinal
		m.hasSnap = false
		m.hasFinal = false
		m.scheduled = false
		m.mu.Unlock()
		if !hasAny {
			return
		}
		owner := m.ownerKey.Value()
		if owner == nil || owner.closed || owner.win != m.win || m.win.IsDestroyed() {
			return
		}
		c := owner.capture
		if c == nil || c.destroyed || c.generation != m.gen || c.session != m.sess {
			return
		}
		c.applySnapshotOnUI(owner, deliverSnap, deliverEpoch, isFinal)
	})
}

func gr53CaptureObserveSession(
	sess gr53CaptureSession,
	cancel context.CancelFunc,
	gen uint64,
	ownerKey weak.Pointer[App],
	win window,
	interval time.Duration,
	stopPolling <-chan struct{},
	abortWatch <-chan struct{},
	clearEpoch *atomic.Uint64,
) {
	mailbox := newGR53CaptureMailbox(ownerKey, win, gen, sess)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	polling := true
	for {
		if polling {
			select {
			case <-sess.Done():
				epoch := clearEpoch.Load()
				mailbox.publish(sess.Snapshot(), epoch, true)
				return
			case <-abortWatch:
				return
			case <-stopPolling:
				ticker.Stop()
				polling = false
			case <-ticker.C:
				if win == nil || win.IsDestroyed() {
					if cancel != nil {
						cancel()
					}
					return
				}
				epoch := clearEpoch.Load()
				snap := sess.Snapshot()
				if snap.State == capture.Stopping {
					ticker.Stop()
					polling = false
				}
				mailbox.publish(snap, epoch, false)
			}
		} else {
			select {
			case <-sess.Done():
				epoch := clearEpoch.Load()
				mailbox.publish(sess.Snapshot(), epoch, true)
				return
			case <-abortWatch:
				return
			}
		}
	}
}

func gr53CaptureStopWorker(sess gr53CaptureSession, gen uint64, ownerKey weak.Pointer[App], win window) {
	err := sess.Stop()
	if win == nil || win.IsDestroyed() {
		return
	}
	if errors.Is(err, capture.ErrStopTimeout) {
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
				return
			}
			c := owner.capture
			if c == nil || c.destroyed || c.generation != gen || c.session != sess {
				return
			}
			c.applyStopTimeoutOnUI()
		})
		return
	}
	snap := sess.Snapshot()
	if err != nil && snap.Error == nil {
		snap.Error = err
		snap.State = capture.Failed
	}
	win.Update(func() {
		owner := ownerKey.Value()
		if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
			return
		}
		c := owner.capture
		if c == nil || c.destroyed || c.generation != gen {
			return
		}
		if c.session == sess {
			c.applySnapshotOnUI(owner, snap, 0, true)
		} else if errors.Is(err, capture.ErrCleanup) {
			c.cleanupFailed = true
			if c.snapshot.Error == nil {
				c.snapshot.Error = capture.ErrCleanup
				c.snapshot.State = capture.Failed
			}
			if !owner.captureSelected() {
				owner.status = owner.gr53CaptureMsg().CleanupFailedNotice
			}
		}
	})
}

// gr53CaptureVisibleRecords filters snapshot records by case-insensitive
// substring match on Target, orders newest-first, and caps rendered rows at
// limit. It returns the capped rows and the total number of matching records.
func gr53CaptureVisibleRecords(records []capture.Record, targetFilter string, limit int) (visible []capture.Record, matched int) {
	if limit <= 0 {
		limit = gr53CaptureMaxRenderRows
	}
	q := strings.ToLower(strings.TrimSpace(targetFilter))
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if q != "" && !strings.Contains(strings.ToLower(rec.Target), q) {
			continue
		}
		matched++
		if len(visible) < limit {
			visible = append(visible, rec)
		}
	}
	return visible, matched
}
