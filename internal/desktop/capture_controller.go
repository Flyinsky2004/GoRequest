package desktop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/ipgeo"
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
	Packets(uint64) []capture.PacketRecord
	AllPackets(capture.PacketFilter) []capture.PacketRecord
	HTTPExchange(uint64) *capture.HTTPExchange
	PacketCount() int
}

func gr53CaptureDefaultStart(ctx context.Context, cfg capture.Config) (gr53CaptureSession, error) {
	s, err := capture.Start(ctx, cfg)
	if err != nil || s == nil {
		return nil, err
	}
	return s, nil
}

// gr53CaptureController owns per-window state for the GR53 capture workspace.
// It is stored directly on App (no global map, no persistence of its own, no
// shared project mutation) and its fields are mutated exclusively on the
// owning window's UI thread. Only the draft mode is seeded once from the
// shared config preference when the controller is created.
type gr53CaptureController struct {
	helper                    captureHelper
	recordsScroll, pageScroll ui.ScrollState

	// Editable draft inputs (frozen while session != nil).
	modeIndex         int    // 0 = ModeProxy, 1 = ModeTUN, 2 = ModePassive
	tunScopeIndex     int    // 0 = ScopeSingleIPv4, 1 = ScopeAllPublicIPv4
	listenPortText    string // used only in ModeProxy
	targetIPv4Text    string // used only in ModeTUN + ScopeSingleIPv4
	exitIndex         int    // 0 = Direct, 1 = HTTPProxy, 2 = SOCKS5
	upstreamText      string // used only in HTTPProxy / SOCKS5
	passiveIfaceIndex int    // 0 = none; otherwise net.Interface.Index
	passiveIfaces     []capture.PassiveInterface
	passiveTargetText string // optional remote IPv4 filter in ModePassive

	// Target filter applied to rendered results (always editable). In general
	// mode it matches the visible record summary via gr62cMatchesQuery; when a
	// protocol-specific field is chosen it inspects only that metadata field.
	filterText  string
	searchField gr63SearchField

	// GR62-C temporary results layout: record-row density (0 compact,
	// 1 comfortable) and the docked detail split. These are per-window UI
	// state and are never persisted. dockSplitRef measures the committed split
	// height; recordsPaneRef/inspectPaneRef expose the two panes for tests.
	density          int
	dockPct          float32
	dockPctEffective float32
	dockSplitRef     ui.Handle
	recordsPaneRef   ui.Handle
	inspectPaneRef   ui.Handle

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

	// GR59 flow inspection, offline archive and local history state. Every
	// field is mutated on the owning window's UI thread only.
	selFlow           capture.Record
	hasSelFlow        bool
	packetQuery       string
	selPacketSeq      uint64
	hasSelPacket      bool
	packetTab         int
	hexMode           int
	appFilterIndex    int
	archive           *capture.CaptureArchive
	livePacketCount   int
	exporting         bool
	opening           bool
	historyEntries    []capture.HistoryEntry
	historyErr        string
	historyRenameID   string
	historyRenameText string
	historyBusy       bool
	historyNarrowOpen bool
	historyScroll     ui.ScrollState
	historyGeneration uint64

	// GR60 window-level state: the settings sheet, the flow-detail window, a
	// session state frozen at stop so its packets stay inspectable, and the
	// async auto-save marker. All mutated on the owning window's UI thread.
	settingsOpen     bool
	inspectModalOpen bool
	autoSaving       bool
	final            *gr60FinalCapture
	geo              gr60GeoState

	// Test-only hooks; always nil / zero in production.
	startFn          func(context.Context, capture.Config) (gr53CaptureSession, error)
	refreshInterval  time.Duration
	writeClipboardFn func(*ui.Context, string) bool
	saveDialogFn     func() (string, error)
	openDialogFn     func() (string, error)
	historyStoreFn   func() (capture.HistoryStore, error)
	exportPCAPFn     func(string, []capture.PacketRecord) (int, error)
	openPCAPFn       func(string) (*capture.CaptureArchive, error)
	geoDirFn         func() string
	geoLoadFn        func(string) (*ipgeo.Database, error)
	geoDownloadFn    func(context.Context, string) (*ipgeo.Database, error)
}

func newGR53CaptureController() *gr53CaptureController {
	return &gr53CaptureController{
		listenPortText: gr53CaptureDefaultListenPort,
		dockPct:        gr62cDefaultDockPct,
	}
}

// gr60GoCaptureWrite dispatches work that may mutate capture-history files,
// tracked so Manager.WaitCaptureWrites can give it a bounded chance to finish
// when the application event loop returns. Completion is signaled by defer in
// the goroutine, not by a UI callback.
func (a *App) gr60GoCaptureWrite(fn func()) {
	if a != nil && a.mgr != nil {
		a.mgr.goCaptureWrite(fn)
		return
	}
	go fn()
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
		// Seed the draft mode from the user's last explicit choice. This runs
		// only when the controller is first created, so an existing window's
		// draft stays independent and restoring never starts a session.
		if a.mgr != nil && a.mgr.cfg != nil {
			a.capture.modeIndex = gr53CaptureModeIndex(a.mgr.cfg.captureMode())
		}
		// Keep local capture history beside the app config (the same
		// GoRequest/capture-history directory in production) and share one
		// store instance per Manager: every OpenHistoryStore call creates a
		// separate localHistoryStore with its own mutex, so independent
		// instances could overwrite index.json under concurrent saves from
		// several windows or background tasks.
		dir := a.gr60CaptureDataDir("capture-history")
		mgr := a.mgr
		a.capture.historyStoreFn = func() (capture.HistoryStore, error) {
			if mgr != nil {
				return mgr.captureHistoryStore(dir)
			}
			return capture.OpenHistoryStore(dir)
		}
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

// gr53CaptureModeIndex maps a stable capture.Mode to the window-local draft
// index (0 = proxy, 1 = TUN, 2 = passive). Unknown modes map to proxy, which
// is also the safe default for an absent or old preference.
func gr53CaptureModeIndex(mode capture.Mode) int {
	switch mode {
	case capture.ModeTUN:
		return 1
	case capture.ModePassive:
		return 2
	default:
		return 0
	}
}

func (c *gr53CaptureController) selectedMode() capture.Mode {
	if c != nil && c.hasFrozenCfg && c.session != nil {
		return c.frozenCfg.Mode
	}
	if c != nil {
		switch c.modeIndex {
		case 1:
			return capture.ModeTUN
		case 2:
			return capture.ModePassive
		}
	}
	return capture.ModeProxy
}

func (c *gr53CaptureController) selectedExit() capture.Exit {
	if c != nil && c.hasFrozenCfg && c.session != nil {
		return c.frozenCfg.Exit
	}
	if c == nil || c.modeIndex == 2 {
		// Passive mode has no egress choice; Direct is a placeholder only.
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
	case 2:
		cfg.Mode = capture.ModePassive
		cfg.InterfaceIndex = c.passiveIfaceIndex
		cfg.TargetIPv4 = strings.TrimSpace(c.passiveTargetText)
		cfg.Exit = capture.Direct
		if err := cfg.Validate(); err != nil {
			return capture.Config{}, err
		}
		return cfg, nil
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
	switch mode {
	case capture.ModeTUN:
		next = 1
	case capture.ModePassive:
		next = 2
	case capture.ModeProxy:
	default:
		return
	}
	// A legal explicit choice is the single place the preference is written.
	// The store ignores an unchanged value, so re-selecting the current mode
	// does not rewrite the file, and a failed save never blocks the switch.
	if a.mgr != nil && a.mgr.cfg != nil {
		a.mgr.cfg.setCaptureMode(mode)
	}
	if c.modeIndex != next {
		c.modeIndex = next
		if next == 2 && !a.captureSelected() {
			c.refreshPassiveInterfaces()
		}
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
	// A new live session releases the frozen packets of the previous one, as
	// the in-memory caps intend; the previous session's auto-save, if any, has
	// its own copy and is not affected.
	c.final = nil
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
	c.autoSaving = false
	c.frozenCfg = sess.Config()
	c.hasFrozenCfg = true

	snap := sess.Snapshot()
	if snap.State != capture.Running {
		snap.ListenAddr = ""
	}
	c.snapshot = snap
	c.livePacketCount = max(0, sess.PacketCount())
	c.hasSelFlow = false
	c.hasSelPacket = false
	c.selPacketSeq = 0
	c.packetQuery = ""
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
	c.livePacketCount = 0
	// Clear drops the frozen copy too, so cleared records cannot reappear and
	// an auto-save that has not reached the store yet is abandoned.
	if c.final != nil {
		c.final.canceled.Store(true)
		c.final = nil
	}
	c.hasSelFlow = false
	c.hasSelPacket = false
	c.selPacketSeq = 0
	c.packetQuery = ""
	c.inspectModalOpen = false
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
	switch c.modeIndex {
	case 1:
		cfg.Mode = capture.ModeTUN
		cfg.Scope = c.selectedScope()
	case 2:
		cfg.Mode = capture.ModePassive
		cfg.InterfaceIndex = c.passiveIfaceIndex
	}
	switch c.exitIndex {
	case 1:
		cfg.Exit = capture.HTTPProxy
	case 2:
		cfg.Exit = capture.SOCKS5
	}
	if cfg.Mode == capture.ModePassive {
		cfg.Exit = capture.Direct
	}
	return cfg
}

// diagDraftRecord builds a redacted diagnostics record from the current draft
// selection. Configured flags are pure booleans derived from the visible
// fields; the address, port, and upstream text never enter the record.
func (c *gr53CaptureController) diagDraftRecord(state capture.State, stage capture.DiagStage, err error, detail string) capture.Diagnostics {
	cfg := c.diagDraftConfig()
	d := capture.NewDiagnostics(cfg, state, stage, err, detail)
	d.TargetConfigured = (cfg.Mode == capture.ModeTUN &&
		cfg.EffectiveScope() == capture.ScopeSingleIPv4 &&
		strings.TrimSpace(c.displayTargetIPv4()) != "") ||
		(cfg.Mode == capture.ModePassive && strings.TrimSpace(c.displayPassiveTarget()) != "")
	// Passive mode has no egress, so a stale proxy upstream draft must never
	// be reported as configured.
	d.UpstreamConfigured = cfg.Mode != capture.ModePassive &&
		c.selectedExit() != capture.Direct &&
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
	c.gr60CancelGeo()
	c.generation++
	c.closeStopPolling()
	c.closeAbortWatch()
	if c.sessionCancel != nil {
		c.sessionCancel()
		c.sessionCancel = nil
	}
	// Closing the window ends the live session. Freeze what is still needed
	// only when auto-save is enabled: the window is going away, so no
	// inspection can use the copy afterwards. A session that already stopped
	// was finalized by its Done path.
	if c.final == nil && c.session != nil &&
		a.mgr != nil && a.mgr.cfg != nil && a.mgr.cfg.captureAutoSaveHistory() {
		final := c.finalizeSession(c.session.Snapshot())
		a.gr60AfterSessionFinished(c, final)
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
		c.cacheLivePacketCount()
		c.adoptSnapshotDiag(snap)
		return
	}

	c.closeStopPolling()
	c.closeAbortWatch()
	if c.sessionCancel != nil {
		c.sessionCancel()
		c.sessionCancel = nil
	}
	// Freeze the final packets and records before the session handle is
	// released: inspection, export, manual save and auto-save then all read
	// the same stopped snapshot.
	final := c.finalizeSession(snap)
	c.session = nil
	c.livePacketCount = 0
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
	if owner != nil {
		owner.gr60AfterSessionFinished(c, final)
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

// gr53CaptureVisibleRecords filters snapshot records by the visible record
// summary (target, HTTP method/path/status, DNS fields and sniff summary, see
// gr62cMatchesQuery), orders newest-first, and caps rendered rows at limit. It
// returns the capped rows and the total number of matching records.
func gr53CaptureVisibleRecords(records []capture.Record, targetFilter string, limit int) (visible []capture.Record, matched int) {
	return gr63CaptureVisibleRecordsForField(records, targetFilter, gr63FieldAll, limit)
}

// --- GR59 flow inspection, offline archives and local history ---------------

// gr59CaptureAppFilters is the ordered application-protocol filter shown in
// the records filter bar. The first entry means "all protocols".
var gr59CaptureAppFilters = []capture.AppProto{
	capture.AppUnknown,
	capture.AppHTTP,
	capture.AppHTTPS,
	capture.AppQUIC,
	capture.AppDNS,
	capture.AppTCP,
	capture.AppUDP,
}

func (c *gr53CaptureController) selectedAppFilter() capture.AppProto {
	if c == nil || c.appFilterIndex <= 0 || c.appFilterIndex >= len(gr59CaptureAppFilters) {
		return capture.AppUnknown
	}
	return gr59CaptureAppFilters[c.appFilterIndex]
}

func (c *gr53CaptureController) selectedSearchField() gr63SearchField {
	if c == nil {
		return gr63FieldAll
	}
	return gr63NormalizeSearchField(c.selectedAppFilter(), c.searchField)
}

// setAppFilterIndex switches the protocol filter and keeps the current search
// field only if it still applies to the new protocol; otherwise it falls back
// to general search while preserving filterText.
func (c *gr53CaptureController) setAppFilterIndex(idx int) {
	if c == nil {
		return
	}
	if idx < 0 || idx >= len(gr59CaptureAppFilters) {
		idx = 0
	}
	c.appFilterIndex = idx
	c.searchField = gr63NormalizeSearchField(c.selectedAppFilter(), c.searchField)
}

func (c *gr53CaptureController) setSearchField(field gr63SearchField) {
	if c == nil {
		return
	}
	c.searchField = gr63NormalizeSearchField(c.selectedAppFilter(), field)
}

func (c *gr53CaptureController) resetCaptureFilters() {
	if c == nil {
		return
	}
	c.filterText = ""
	c.appFilterIndex = 0
	c.searchField = gr63FieldAll
}

func (c *gr53CaptureController) hasActiveSearchFilters() bool {
	if c == nil {
		return false
	}
	return strings.TrimSpace(c.filterText) != "" || c.selectedAppFilter() != capture.AppUnknown
}

func (c *gr53CaptureController) canResetSearchFilters() bool {
	if c == nil {
		return false
	}
	return c.filterText != "" || c.selectedAppFilter() != capture.AppUnknown || c.selectedSearchField() != gr63FieldAll
}

// gr59RecordAppProto resolves the effective application protocol of a flow
// for filtering: sniffed metadata wins, then an explicit AppProto, then the
// transport protocol. A CONNECT tunnel counts as HTTPS because it is an
// encrypted TLS tunnel even before SNI is sniffed.
func gr59RecordAppProto(rec capture.Record) capture.AppProto {
	if rec.Sniff != nil && rec.Sniff.Proto != capture.AppUnknown {
		return rec.Sniff.Proto
	}
	if rec.AppProto != capture.AppUnknown {
		return rec.AppProto
	}
	switch rec.Protocol {
	case capture.HTTP:
		return capture.AppHTTP
	case capture.CONNECT:
		return capture.AppHTTPS
	case capture.TCP:
		return capture.AppTCP
	case capture.UDP:
		return capture.AppUDP
	default:
		return capture.AppUnknown
	}
}

func gr59RecordMatchesApp(rec capture.Record, filter capture.AppProto) bool {
	if filter == capture.AppUnknown {
		return true
	}
	ap := gr59RecordAppProto(rec)
	switch filter {
	case capture.AppTCP:
		return ap == capture.AppTCP || ap == capture.AppSSH
	default:
		return ap == filter
	}
}

// gr59FilterRecordsByApp keeps the records matching the selected application
// protocol. It never mutates the snapshot slices it receives.
func gr59FilterRecordsByApp(records []capture.Record, filter capture.AppProto) []capture.Record {
	if filter == capture.AppUnknown || len(records) == 0 {
		return records
	}
	out := make([]capture.Record, 0, len(records))
	for _, rec := range records {
		if gr59RecordMatchesApp(rec, filter) {
			out = append(out, rec)
		}
	}
	return out
}

func gr59SameFlow(a, b capture.Record) bool {
	if a.ID != 0 || b.ID != 0 {
		return a.ID == b.ID && a.Target == b.Target
	}
	return a.Target != "" && a.Target == b.Target
}

// cacheLivePacketCount refreshes the cheap packet counter used to enable the
// export/save actions. It runs on the UI thread while a session is attached.
func (c *gr53CaptureController) cacheLivePacketCount() {
	if c == nil {
		return
	}
	if c.session == nil {
		c.livePacketCount = 0
		return
	}
	c.livePacketCount = max(0, c.session.PacketCount())
}

// packetCount reports the number of bytes-carrying packets currently available
// for export or history saving: the offline archive while browsing, otherwise
// the live session's bounded ring.
func (c *gr53CaptureController) packetCount() int {
	if c == nil {
		return 0
	}
	if c.archive != nil {
		return len(c.archive.Packets)
	}
	if c.session != nil {
		return max(0, c.livePacketCount)
	}
	if c.final != nil {
		return len(c.final.packets)
	}
	return 0
}

// packetsForActions returns an owned copy of the packets the PCAP/history
// actions operate on. Copying on the UI thread keeps the background goroutine
// from touching live session state.
func (c *gr53CaptureController) packetsForActions() []capture.PacketRecord {
	if c == nil {
		return nil
	}
	if c.archive != nil {
		if len(c.archive.Packets) == 0 {
			return nil
		}
		return append([]capture.PacketRecord(nil), c.archive.Packets...)
	}
	if c.session != nil {
		return c.session.AllPackets(capture.PacketFilter{})
	}
	if c.final != nil {
		return append([]capture.PacketRecord(nil), c.final.packets...)
	}
	return nil
}

// recordsForHistory returns the flow records that accompany packetsForActions.
func (c *gr53CaptureController) recordsForHistory() []capture.Record {
	if c == nil {
		return nil
	}
	if c.archive != nil {
		return append([]capture.Record(nil), c.archive.Records...)
	}
	if c.session == nil && c.final != nil {
		return append([]capture.Record(nil), c.final.records...)
	}
	out := make([]capture.Record, 0, len(c.snapshot.ActiveFlows)+len(c.snapshot.Records))
	out = append(out, c.snapshot.ActiveFlows...)
	out = append(out, c.snapshot.Records...)
	return out
}

func (c *gr53CaptureController) historyModeAndScope() (capture.Mode, string) {
	// The frozen configuration of the session that produced the packets wins
	// after stop; the draft inputs may already show a different mode.
	if c != nil && c.session == nil && c.final != nil && c.final.hasCfg {
		mode := c.final.cfg.Mode
		scope := string(capture.ScopeSingleIPv4)
		switch mode {
		case capture.ModeTUN:
			scope = string(c.final.cfg.EffectiveScope())
		case capture.ModePassive:
			scope = gr61PassiveHistoryScope
		}
		return mode, scope
	}
	mode := c.selectedMode()
	scope := string(capture.ScopeSingleIPv4)
	switch mode {
	case capture.ModeTUN:
		scope = string(c.selectedScope())
	case capture.ModePassive:
		scope = gr61PassiveHistoryScope
	}
	return mode, scope
}

// flowPackets resolves the packets belonging to the selected flow: by FlowID
// first, then by the flow's target endpoint. Frozen capture.FilterPackets is
// the filter of record; a local fallback keeps inspection usable before the
// backend registration lands, and the search box always calls FilterPackets.
func (c *gr53CaptureController) flowPackets() []capture.PacketRecord {
	if c == nil || !c.hasSelFlow {
		return nil
	}
	if c.archive != nil {
		if c.selFlow.ID != 0 {
			if got := gr59FilterPackets(c.archive.Packets, capture.PacketFilter{FlowID: c.selFlow.ID}); len(got) > 0 {
				return got
			}
		}
		if c.selFlow.Target != "" {
			return gr59FilterPackets(c.archive.Packets, capture.PacketFilter{Endpoint: c.selFlow.Target})
		}
		return nil
	}
	if c.session == nil {
		if c.final == nil {
			return nil
		}
		if c.selFlow.ID != 0 {
			if got := gr59FilterPackets(c.final.packets, capture.PacketFilter{FlowID: c.selFlow.ID}); len(got) > 0 {
				return got
			}
		}
		if c.selFlow.Target != "" {
			return gr59FilterPackets(c.final.packets, capture.PacketFilter{Endpoint: c.selFlow.Target})
		}
		return nil
	}
	if c.selFlow.ID != 0 {
		if got := c.session.Packets(c.selFlow.ID); len(got) > 0 {
			return got
		}
	}
	if c.selFlow.Target != "" {
		if got := c.session.AllPackets(capture.PacketFilter{Endpoint: c.selFlow.Target}); len(got) > 0 {
			return got
		}
		return gr59LocalFilterPackets(c.session.AllPackets(capture.PacketFilter{}), capture.PacketFilter{Endpoint: c.selFlow.Target})
	}
	return nil
}

func (c *gr53CaptureController) flowExchange() *capture.HTTPExchange {
	if c == nil || !c.hasSelFlow {
		return nil
	}
	if c.archive != nil {
		if ex := c.archive.Exchanges[c.selFlow.ID]; ex != nil {
			return ex.Clone()
		}
		return nil
	}
	if c.session == nil {
		if c.final == nil {
			return nil
		}
		if ex := c.final.exchanges[c.selFlow.ID]; ex != nil {
			return ex.Clone()
		}
		return nil
	}
	return c.session.HTTPExchange(c.selFlow.ID)
}

func gr59FilterPackets(packets []capture.PacketRecord, f capture.PacketFilter) []capture.PacketRecord {
	if len(packets) == 0 {
		return nil
	}
	if out := capture.FilterPackets(packets, f); out != nil {
		return out
	}
	return gr59LocalFilterPackets(packets, f)
}

// gr59LocalFilterPackets mirrors PacketFilter for the packet list while the
// frozen capture hooks are not yet registered in this worktree.
func gr59LocalFilterPackets(packets []capture.PacketRecord, f capture.PacketFilter) []capture.PacketRecord {
	q := strings.ToLower(strings.TrimSpace(f.Query))
	limit := f.Limit
	var out []capture.PacketRecord
	for _, pkt := range packets {
		if f.FlowID != 0 && pkt.FlowID != f.FlowID {
			continue
		}
		if f.Endpoint != "" && pkt.Src != f.Endpoint && pkt.Dst != f.Endpoint {
			continue
		}
		if f.AppProto != capture.AppUnknown && pkt.AppProto != f.AppProto {
			continue
		}
		if f.Direction != "" && pkt.Direction != f.Direction {
			continue
		}
		if q != "" {
			hay := strings.ToLower(pkt.Summary + " " + pkt.Src + " " + pkt.Dst + " " + string(pkt.AppProto) + " " + string(pkt.Direction))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, pkt)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// GR59CaptureSelectFlow selects one flow record for the inspection panel. A
// second click on a visible selected row closes the panel; clicking a still
// selected row while the detail is hidden reopens it in the preferred place.
func (a *App) GR59CaptureSelectFlow(rec capture.Record) {
	c := a.gr53Capture(false)
	if c == nil || c.destroyed {
		return
	}
	modal := a.gr60InspectModalPref()
	if c.hasSelFlow && gr59SameFlow(c.selFlow, rec) {
		if a.gr60InspectShown(c) {
			a.GR59CaptureCloseInspect()
		} else {
			c.inspectModalOpen = modal
		}
		return
	}
	c.selFlow = rec
	c.hasSelFlow = true
	c.packetQuery = ""
	c.selPacketSeq = 0
	c.hasSelPacket = false
	c.packetTab = 0
	c.hexMode = 0
	c.inspectModalOpen = modal
}

// GR59CaptureCloseInspect hides the flow detail panel and closes the large
// detail window without changing the saved layout preference.
func (a *App) GR59CaptureCloseInspect() {
	c := a.gr53Capture(false)
	if c == nil {
		return
	}
	c.hasSelFlow = false
	c.hasSelPacket = false
	c.selPacketSeq = 0
	c.packetQuery = ""
	c.inspectModalOpen = false
}

// gr60InspectModalPref reports the saved detail layout preference.
func (a *App) gr60InspectModalPref() bool {
	return a != nil && a.mgr != nil && a.mgr.cfg != nil && a.mgr.cfg.captureInspectModal()
}

// gr60InspectShown reports whether the selected flow's details are currently
// on screen (docked or in the large window).
func (a *App) gr60InspectShown(c *gr53CaptureController) bool {
	if c == nil || !c.hasSelFlow {
		return false
	}
	if a.gr60InspectModalPref() {
		return c.inspectModalOpen
	}
	return true
}

// GR60CaptureSetInspectModal switches the detail layout and remembers it. The
// selection, packet, filter and tab state are preserved across the switch.
func (a *App) GR60CaptureSetInspectModal(modal bool) {
	c := a.gr53Capture(false)
	if c == nil || c.destroyed {
		return
	}
	if a.mgr != nil && a.mgr.cfg != nil {
		a.mgr.cfg.setCaptureInspectModal(modal)
	}
	c.inspectModalOpen = modal && c.hasSelFlow
}

// GR59CaptureSelectPacket selects one packet of the inspected flow.
func (a *App) GR59CaptureSelectPacket(seq uint64) {
	c := a.gr53Capture(false)
	if c == nil {
		return
	}
	c.selPacketSeq = seq
	c.hasSelPacket = true
}

// GR59CaptureBackToLive leaves offline archive browsing without touching the
// live session, which keeps running in the background.
func (a *App) GR59CaptureBackToLive() {
	c := a.gr53Capture(false)
	if c == nil {
		return
	}
	c.archive = nil
	c.hasSelFlow = false
	c.hasSelPacket = false
	c.selPacketSeq = 0
	c.packetQuery = ""
}

func gr59PCAPDefaultName(now time.Time) string {
	return "gorequest-capture-" + now.Format("20060102-150405") + ".pcap"
}

func gr59CaptureArchiveName(now time.Time) string {
	return "gorequest-capture-" + now.Format("20060102-150405")
}

func gr59OpenHistoryStore(fn func() (capture.HistoryStore, error)) (capture.HistoryStore, error) {
	if fn != nil {
		return fn()
	}
	return capture.OpenHistoryStore("")
}

func (a *App) gr59DialogParent() *mygo.Window {
	if a == nil || a.win == nil {
		return nil
	}
	if nw, ok := a.win.(nativeWindower); ok {
		return nw.nativeWindow()
	}
	return nil
}

// gr59FeedbackOnUI records a toast from inside a win.Update callback. queueFeedback
// would schedule a nested Update when the view is not running; the enclosing
// Update already requests the next frame, so the pending toast is enough.
func (a *App) gr59FeedbackOnUI(title, detail, kind string) {
	if a == nil || title == "" {
		return
	}
	a.feedbackPending = &feedbackToast{title: title, description: detail, kind: kind}
}

// GR59CaptureExportPCAP opens a native save dialog and writes the current
// packets asynchronously. Successful exports are imported into local history
// when possible; an import failure never turns the export into a failure.
func (a *App) GR59CaptureExportPCAP() {
	if a == nil {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.exporting || ctrl.packetCount() == 0 {
		return
	}
	packets := ctrl.packetsForActions()
	if len(packets) == 0 {
		return
	}
	m := a.gr53CaptureMsg()
	parent := a.gr59DialogParent()
	save := ctrl.saveDialogFn
	export := ctrl.exportPCAPFn
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	ctrl.exporting = true
	a.gr60GoCaptureWrite(func() {
		path := ""
		var err error
		if save != nil {
			path, err = save()
		} else {
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      parent,
				Title:       m.ExportPCAP,
				DefaultPath: gr59PCAPDefaultName(time.Now()),
				ButtonLabel: m.ExportPCAP,
				Filters:     []mygo.FileFilter{{Name: "PCAP", Extensions: []string{"pcap", "cap"}}},
			})
		}
		path = strings.TrimSpace(path)
		if err != nil || path == "" {
			if win == nil || win.IsDestroyed() {
				return
			}
			win.Update(func() {
				owner := ownerKey.Value()
				if owner == nil || owner.closed || owner.win != win {
					return
				}
				if c := owner.gr53Capture(false); c != nil {
					c.exporting = false
				}
				if err != nil {
					owner.status = m.ExportPCAPFailed
					owner.gr59FeedbackOnUI(m.ExportPCAPFailed, "", "error")
				}
			})
			return
		}
		exportFn := export
		if exportFn == nil {
			exportFn = capture.ExportPCAPFile
		}
		n, exportErr := exportFn(path, packets)
		if exportErr == nil {
			if store, serr := gr59OpenHistoryStore(storeFn); serr == nil && store != nil {
				_, _ = store.ImportFile(filepath.Base(path), path, "exported")
			}
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.exporting = false
			if exportErr != nil {
				owner.status = m.ExportPCAPFailed
				owner.gr59FeedbackOnUI(m.ExportPCAPFailed, "", "error")
				return
			}
			title := fmt.Sprintf(m.ExportPCAPSuccessFmt, n)
			owner.status = title
			owner.gr59FeedbackOnUI(title, "", "success")
			// The history sidebar is always present while the capture page is
			// open; refresh it so the imported archive appears at once.
			if owner.captureSelected() {
				owner.gr59CaptureReloadHistory()
			}
		})
	})
}

// GR59CaptureOpenPCAP opens an external .pcap/.cap file asynchronously and
// enters offline browsing without touching the live session.
func (a *App) GR59CaptureOpenPCAP() {
	if a == nil {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.opening {
		return
	}
	m := a.gr53CaptureMsg()
	parent := a.gr59DialogParent()
	openDlg := ctrl.openDialogFn
	openFile := ctrl.openPCAPFn
	ownerKey, win := weak.Make(a), a.win
	ctrl.opening = true
	go func() {
		path := ""
		var err error
		if openDlg != nil {
			path, err = openDlg()
		} else {
			var paths []string
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:  parent,
				Title:   m.OpenPCAP,
				Filters: []mygo.FileFilter{{Name: "PCAP", Extensions: []string{"pcap", "cap"}}},
			})
			if len(paths) > 0 {
				path = paths[0]
			}
		}
		path = strings.TrimSpace(path)
		var arc *capture.CaptureArchive
		if err == nil && path != "" {
			openFn := openFile
			if openFn == nil {
				openFn = capture.OpenPCAPFile
			}
			arc, err = openFn(path)
			if err == nil && arc == nil {
				err = capture.ErrInvalidPCAP
			}
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.opening = false
			if err != nil {
				owner.status = m.OpenPCAPFailed
				owner.gr59FeedbackOnUI(m.OpenPCAPFailed, "", "error")
				return
			}
			if arc == nil || path == "" {
				return
			}
			if arc.Name == "" {
				arc.Name = filepath.Base(path)
			}
			if arc.SourcePath == "" {
				arc.SourcePath = path
			}
			c.archive = arc
			c.historyErr = ""
			c.hasSelFlow = false
			c.hasSelPacket = false
			c.selPacketSeq = 0
			c.packetQuery = ""
			c.inspectModalOpen = false
			title := fmt.Sprintf(m.OpenPCAPSuccessFmt, arc.Name)
			owner.status = title
			owner.gr59FeedbackOnUI(title, "", "success")
		})
	}()
}

// GR59CaptureSaveHistory stores the current packets and flow records in the
// local capture history.
func (a *App) GR59CaptureSaveHistory() {
	if a == nil {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.historyBusy || ctrl.packetCount() == 0 {
		return
	}
	packets := ctrl.packetsForActions()
	if len(packets) == 0 {
		return
	}
	records := ctrl.recordsForHistory()
	mode, scope := ctrl.historyModeAndScope()
	name := gr59CaptureArchiveName(time.Now())
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	ctrl.historyBusy = true
	a.gr60GoCaptureWrite(func() {
		store, err := gr59OpenHistoryStore(storeFn)
		if err == nil && store == nil {
			err = capture.ErrHistoryUnavailable
		}
		var entry capture.HistoryEntry
		if err == nil {
			entry, err = store.Save(name, mode, scope, "saved", records, packets)
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.historyBusy = false
			if err != nil {
				c.historyErr = m.SaveHistoryFailed
				owner.status = m.SaveHistoryFailed
				owner.gr59FeedbackOnUI(m.SaveHistoryFailed, "", "error")
				return
			}
			title := fmt.Sprintf(m.SaveHistorySuccessFmt, entry.PacketCount)
			owner.status = title
			owner.gr59FeedbackOnUI(title, "", "success")
			if owner.captureSelected() {
				owner.gr59CaptureReloadHistory()
			}
		})
	})
}

// GR59CaptureToggleHistory expands or collapses the narrow history section. The
// wide layout keeps the history sidebar open all the time.
func (a *App) GR59CaptureToggleHistory() {
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed {
		return
	}
	ctrl.historyNarrowOpen = !ctrl.historyNarrowOpen
	if ctrl.historyNarrowOpen {
		a.gr59CaptureReloadHistory()
	}
}

// gr59CaptureReloadHistory lists the local history store off the UI thread.
func (a *App) gr59CaptureReloadHistory() {
	if a == nil || a.win == nil || a.win.IsDestroyed() {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed {
		return
	}
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	ctrl.historyGeneration++
	gen := ctrl.historyGeneration
	ctrl.historyBusy = true
	go func() {
		store, err := gr59OpenHistoryStore(storeFn)
		var entries []capture.HistoryEntry
		if err == nil && store != nil {
			entries, err = store.List()
		} else if err == nil {
			err = capture.ErrHistoryUnavailable
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil || c.historyGeneration != gen {
				// A newer reload already owns the list; never overwrite it
				// with a stale snapshot read before it.
				return
			}
			c.historyBusy = false
			if err != nil {
				c.historyErr = m.HistoryLoadFailed
				c.historyEntries = nil
				return
			}
			c.historyErr = ""
			c.historyEntries = entries
		})
	}()
}

// GR59CaptureOpenHistoryEntry loads one locally stored archive into offline
// browsing.
func (a *App) GR59CaptureOpenHistoryEntry(id string) {
	if a == nil || id == "" {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.historyBusy {
		return
	}
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	ctrl.historyBusy = true
	go func() {
		store, err := gr59OpenHistoryStore(storeFn)
		var (
			arc   *capture.CaptureArchive
			entry capture.HistoryEntry
		)
		if err == nil && store != nil {
			arc, entry, err = store.Load(id)
		} else if err == nil {
			err = capture.ErrHistoryUnavailable
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.historyBusy = false
			if err != nil || arc == nil {
				c.historyErr = m.HistoryLoadFailed
				return
			}
			if arc.Name == "" {
				arc.Name = entry.Name
			}
			c.archive = arc
			c.historyErr = ""
			c.hasSelFlow = false
			c.hasSelPacket = false
			c.selPacketSeq = 0
			c.packetQuery = ""
			c.inspectModalOpen = false
		})
	}()
}

// GR59CaptureStartHistoryRename starts the inline rename of one history row.
func (a *App) GR59CaptureStartHistoryRename(entry capture.HistoryEntry) {
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed {
		return
	}
	ctrl.historyRenameID = entry.ID
	ctrl.historyRenameText = entry.Name
	ctrl.historyErr = ""
}

// GR59CaptureCancelHistoryRename discards the inline rename draft.
func (a *App) GR59CaptureCancelHistoryRename() {
	ctrl := a.gr53Capture(false)
	if ctrl == nil {
		return
	}
	ctrl.historyRenameID = ""
	ctrl.historyRenameText = ""
}

// GR59CaptureCommitHistoryRename persists the inline rename draft.
func (a *App) GR59CaptureCommitHistoryRename() {
	if a == nil {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.historyBusy {
		return
	}
	id := ctrl.historyRenameID
	name := strings.TrimSpace(ctrl.historyRenameText)
	m := a.gr53CaptureMsg()
	if id == "" {
		return
	}
	if name == "" {
		ctrl.historyErr = m.HistoryRenameEmpty
		return
	}
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	ctrl.historyBusy = true
	a.gr60GoCaptureWrite(func() {
		store, err := gr59OpenHistoryStore(storeFn)
		if err == nil && store == nil {
			err = capture.ErrHistoryUnavailable
		}
		if err == nil {
			_, err = store.Rename(id, name)
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.historyBusy = false
			if err != nil {
				c.historyErr = m.HistoryActionFailed
				return
			}
			c.historyErr = ""
			c.historyRenameID = ""
			c.historyRenameText = ""
			// A reload that read the index before this rename must not apply
			// its older snapshot over the renamed row.
			c.historyGeneration++
			for i := range c.historyEntries {
				if c.historyEntries[i].ID == id {
					c.historyEntries[i].Name = name
					break
				}
			}
		})
	})
}

// GR59CaptureDeleteHistoryEntry removes one locally stored archive.
func (a *App) GR59CaptureDeleteHistoryEntry(id string) {
	if a == nil || id == "" {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed || ctrl.historyBusy {
		return
	}
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	ctrl.historyBusy = true
	a.gr60GoCaptureWrite(func() {
		store, err := gr59OpenHistoryStore(storeFn)
		if err == nil && store == nil {
			err = capture.ErrHistoryUnavailable
		}
		if err == nil {
			err = store.Delete(id)
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil {
				return
			}
			c.historyBusy = false
			if err != nil {
				c.historyErr = m.HistoryActionFailed
				return
			}
			c.historyErr = ""
			if c.historyRenameID == id {
				c.historyRenameID = ""
				c.historyRenameText = ""
			}
			// Invalidate any reload that may have read the index before this
			// delete, so its stale snapshot cannot resurrect the row.
			c.historyGeneration++
			kept := c.historyEntries[:0]
			for _, entry := range c.historyEntries {
				if entry.ID != id {
					kept = append(kept, entry)
				}
			}
			c.historyEntries = kept
		})
	})
}
