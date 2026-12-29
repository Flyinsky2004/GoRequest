package desktop

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/core"
)

// gr53CaptureTestWindow is a race-safe headless window for capture controller
// tests. uiMu serializes UI callbacks with Tester frames; destroyed is atomic
// so background observers can check IsDestroyed without racing.
type gr53CaptureTestWindow struct {
	uiMu      sync.Mutex
	cbMu      sync.Mutex
	title     string
	shown     atomic.Bool
	destroyed atomic.Bool
	onClose   []func(*mygo.CloseEvent)
	onClosed  []func()
	changed   chan struct{}
}

func newGR53CaptureTestWindow(title string) *gr53CaptureTestWindow {
	return &gr53CaptureTestWindow{
		title:   title,
		changed: make(chan struct{}, 256),
	}
}

func (w *gr53CaptureTestWindow) Show() {
	if !w.destroyed.Load() {
		w.shown.Store(true)
	}
}

func (w *gr53CaptureTestWindow) Hide()  { w.shown.Store(false) }
func (w *gr53CaptureTestWindow) Focus() {}
func (w *gr53CaptureTestWindow) SetTitle(t string) {
	w.cbMu.Lock()
	w.title = t
	w.cbMu.Unlock()
}

func (w *gr53CaptureTestWindow) Update(fn func()) {
	if w.destroyed.Load() {
		return
	}
	w.uiMu.Lock()
	if !w.destroyed.Load() {
		fn()
	}
	w.uiMu.Unlock()
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

func (w *gr53CaptureTestWindow) OnClose(fn func(*mygo.CloseEvent)) func() {
	w.cbMu.Lock()
	w.onClose = append(w.onClose, fn)
	w.cbMu.Unlock()
	return func() {}
}

func (w *gr53CaptureTestWindow) OnClosed(fn func()) func() {
	w.cbMu.Lock()
	w.onClosed = append(w.onClosed, fn)
	w.cbMu.Unlock()
	return func() {}
}

func (w *gr53CaptureTestWindow) IsDestroyed() bool { return w.destroyed.Load() }
func (w *gr53CaptureTestWindow) IsVisible() bool   { return w.shown.Load() }

func (w *gr53CaptureTestWindow) Close() {
	if w.destroyed.Load() {
		return
	}
	w.cbMu.Lock()
	closeCbs := make([]func(*mygo.CloseEvent), len(w.onClose))
	copy(closeCbs, w.onClose)
	w.cbMu.Unlock()
	ev := &mygo.CloseEvent{}
	for _, fn := range closeCbs {
		fn(ev)
	}
	if ev.DefaultPrevented() {
		return
	}
	if !w.destroyed.CompareAndSwap(false, true) {
		return
	}
	w.shown.Store(false)
	w.cbMu.Lock()
	closedCbs := make([]func(), len(w.onClosed))
	copy(closedCbs, w.onClosed)
	w.cbMu.Unlock()
	w.uiMu.Lock()
	for _, fn := range closedCbs {
		fn()
	}
	w.uiMu.Unlock()
}

func (w *gr53CaptureTestWindow) view(a *App) func(*ui.Context) {
	return func(c *ui.Context) {
		w.uiMu.Lock()
		defer w.uiMu.Unlock()
		a.View(c)
	}
}

func (w *gr53CaptureTestWindow) do(fn func()) {
	w.uiMu.Lock()
	defer w.uiMu.Unlock()
	fn()
}

func gr53CaptureWaitCond(t *testing.T, w *gr53CaptureTestWindow, what string, cond func() bool) {
	t.Helper()
	var met bool
	w.do(func() { met = cond() })
	if met {
		return
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-w.changed:
			w.do(func() { met = cond() })
			if met {
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func openGR53CaptureTestProject(t *testing.T, name string) (*App, *projectState, *gr53CaptureTestWindow) {
	t.Helper()
	m, _ := newTestManager(t)
	var last *gr53CaptureTestWindow
	m.newWindow = func(s windowSpec) window {
		last = newGR53CaptureTestWindow(s.Title)
		return last
	}
	dir := writeProject(t, name)
	if err := m.openProject(dir); err != nil {
		t.Fatalf("openProject: %v", err)
	}
	a := m.workspaces[len(m.workspaces)-1]
	return a, a.ps, last
}

// gr60OpenCaptureSettings opens the unified Settings sheet through the capture
// page's gear entry, which targets the Capture category once.
func gr60OpenCaptureSettings(t *testing.T, tt *ui.Tester, a *App, m *gr53CaptureMessages) *gr53CaptureController {
	t.Helper()
	if err := tt.Click(a.msg().Settings); err != nil {
		t.Fatalf("open capture settings: %v", err)
	}
	tt.Frame()
	ctrl := a.gr53Capture(false)
	if ctrl == nil || !a.showSettings {
		t.Fatal("capture settings sheet did not open")
	}
	return ctrl
}

// gr53CaptureTestStubSession is a thread-safe test stub implementing
// gr53CaptureSession so tests can verify UI lifecycle, cancellation, timeouts,
// auth errors, and record filtering without opening host sockets or devices.
type gr53CaptureTestStubSession struct {
	cfg       capture.Config
	parentCtx context.Context
	done      chan struct{}
	doneOnce  sync.Once

	mu        sync.Mutex
	snap      capture.Snapshot
	packets   []capture.PacketRecord
	exchanges map[uint64]*capture.HTTPExchange

	stopFn     func(*gr53CaptureTestStubSession) error
	stopCalls  atomic.Int32
	clearCalls atomic.Int32
}

func newGR53CaptureTestStubSession(parent context.Context, cfg capture.Config, initial capture.Snapshot) *gr53CaptureTestStubSession {
	return &gr53CaptureTestStubSession{
		cfg:       cfg,
		parentCtx: parent,
		done:      make(chan struct{}),
		snap:      initial,
	}
}

func (s *gr53CaptureTestStubSession) Config() capture.Config { return s.cfg }
func (s *gr53CaptureTestStubSession) Done() <-chan struct{}  { return s.done }

func (s *gr53CaptureTestStubSession) Snapshot() capture.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.snap
	if len(s.snap.Records) > 0 {
		cp.Records = append([]capture.Record(nil), s.snap.Records...)
	}
	return cp
}

func (s *gr53CaptureTestStubSession) Clear() {
	s.clearCalls.Add(1)
	s.mu.Lock()
	s.snap.Records = nil
	s.mu.Unlock()
}

func (s *gr53CaptureTestStubSession) Stop() error {
	s.stopCalls.Add(1)
	if s.stopFn != nil {
		return s.stopFn(s)
	}
	s.finish(capture.Stopped, nil)
	return nil
}

func (s *gr53CaptureTestStubSession) setSnapshot(snap capture.Snapshot) {
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
}

func (s *gr53CaptureTestStubSession) finish(state capture.State, err error) {
	s.mu.Lock()
	s.snap.State = state
	s.snap.Error = err
	s.snap.ListenAddr = ""
	s.snap.Active = 0
	s.mu.Unlock()
	s.doneOnce.Do(func() { close(s.done) })
}

func (s *gr53CaptureTestStubSession) Packets(flowID uint64) []capture.PacketRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gr59LocalFilterPackets(s.clonePacketsLocked(), capture.PacketFilter{FlowID: flowID})
}

func (s *gr53CaptureTestStubSession) AllPackets(f capture.PacketFilter) []capture.PacketRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gr59LocalFilterPackets(s.clonePacketsLocked(), f)
}

func (s *gr53CaptureTestStubSession) HTTPExchange(flowID uint64) *capture.HTTPExchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchanges[flowID].Clone()
}

func (s *gr53CaptureTestStubSession) PacketCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.packets)
}

func (s *gr53CaptureTestStubSession) clonePacketsLocked() []capture.PacketRecord {
	if len(s.packets) == 0 {
		return nil
	}
	out := make([]capture.PacketRecord, len(s.packets))
	for i := range s.packets {
		out[i] = s.packets[i].Clone()
	}
	return out
}

func (s *gr53CaptureTestStubSession) setInspectData(packets []capture.PacketRecord, exchanges map[uint64]*capture.HTTPExchange) {
	s.mu.Lock()
	s.packets = packets
	s.exchanges = exchanges
	s.mu.Unlock()
}

func TestGR53CaptureMessagesCoverEveryField(t *testing.T) {
	typ := reflect.TypeOf(gr53CaptureMessages{})
	zh := reflect.ValueOf(gr53CaptureMessagesZh)
	en := reflect.ValueOf(gr53CaptureMessagesEn)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		if strings.TrimSpace(zh.Field(i).String()) == "" {
			t.Errorf("gr53CaptureMessagesZh.%s is empty", f.Name)
		}
		if strings.TrimSpace(en.Field(i).String()) == "" {
			t.Errorf("gr53CaptureMessagesEn.%s is empty", f.Name)
		}
	}

	sentinels := []error{
		capture.ErrMode,
		capture.ErrListen,
		capture.ErrTarget,
		capture.ErrExit,
		capture.ErrUpstream,
		capture.ErrLoop,
		capture.ErrProxyUnavailable,
		capture.ErrStackUnavailable,
		capture.ErrHelperTimeout,
		capture.ErrDeviceUnavailable,
		capture.ErrPermission,
		capture.ErrConflict,
		capture.ErrComponent,
		capture.ErrCleanup,
		capture.ErrService,
		capture.ErrStopTimeout,
		capture.ErrBusy,
		capture.ErrUDPBlocked,
		capture.ErrDial,
		capture.ErrTransfer,
		context.Canceled,
		context.DeadlineExceeded,
	}
	for name, cat := range map[string]*gr53CaptureMessages{
		"en": &gr53CaptureMessagesEn,
		"zh": &gr53CaptureMessagesZh,
	} {
		for _, err := range sentinels {
			got := gr53CaptureErrorText(cat, err)
			if got == "" || got == cat.ErrUnknown {
				t.Errorf("%s: sentinel %v fell back to %q", name, err, got)
			}
		}
		const privateMarker = "opaque-private-diagnostic-marker"
		gotUnknown := gr53CaptureErrorText(cat, errors.New(privateMarker))
		if gotUnknown != cat.ErrUnknown || strings.Contains(gotUnknown, privateMarker) {
			t.Errorf("%s: raw error leaked: %q", name, gotUnknown)
		}
		gotRowUnknown := gr53CaptureRowErrorLabel(cat, errors.New(privateMarker))
		if gotRowUnknown != cat.RowErrUnknown || strings.Contains(gotRowUnknown, privateMarker) {
			t.Errorf("%s: raw row error leaked: %q", name, gotRowUnknown)
		}
	}
}

func TestGR53CaptureMenuReachabilityAndBilingual(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "Capture Menu "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()

			tt := ui.NewTester(w.view(a), 1280, 900)
			tt.Frame()
			if err := tt.Click(a.ps.name()); err != nil {
				t.Fatalf("open project menu: %v", err)
			}
			tt.Frame()
			if !tt.HasText(m.MenuLabel) {
				t.Fatalf("project menu missing %q; texts=%v", m.MenuLabel, tt.Texts())
			}
			if err := tt.Click(m.MenuLabel); err != nil {
				t.Fatalf("click capture menu item: %v", err)
			}
			tt.Frame()
			for _, want := range []string{m.Title, m.Start, m.Stop, m.Clear, m.CaptureTab, m.SettingsLabel} {
				if !tt.HasText(want) {
					t.Fatalf("capture page missing %q; texts=%v", want, tt.Texts())
				}
			}
			// Risk and scope notices moved into the settings sheet; they must
			// still be reachable from the page's settings entry.
			gr60OpenCaptureSettings(t, tt, a, m)
			if !tt.HasText(m.ScopeHTTPSNotice) {
				t.Fatalf("settings sheet missing %q; texts=%v", m.ScopeHTTPSNotice, tt.Texts())
			}
			if a.capture == nil || !a.captureSelected() || a.capture.session != nil {
				t.Fatalf("opening page must not implicitly start a session: %+v", a.capture)
			}
		})
	}
}

func TestGR53CaptureModeExitVisibilityAndFrozenConfig(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "Capture Mode Freeze")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.refreshInterval = 15 * time.Millisecond

	tt := ui.NewTester(w.view(a), 1200, 860)
	tt.Frame()
	// Capture configuration lives in the settings sheet in GR60.
	gr60OpenCaptureSettings(t, tt, a, m)

	// Proxy + Direct: Listen Port visible; Target IPv4 & Upstream hidden.
	if !tt.HasText(m.ListenPortLabel) {
		t.Fatal("proxy mode missing listen port input")
	}
	if tt.HasText(m.TargetIPv4Label) || tt.HasText(m.UpstreamLabel) {
		t.Fatal("proxy+direct must hide TUN target and upstream inputs")
	}

	// Switch to TUN + HTTP Proxy: does not start implicitly; shows Target IPv4,
	// Upstream, TUN scope, and UDP direct-only warning; hides Listen Port.
	w.do(func() {
		a.GR53CaptureSetMode(capture.ModeTUN)
		a.GR53CaptureSetExit(capture.HTTPProxy)
		ctrl.targetIPv4Text = "192.0.2.10"
		ctrl.upstreamText = "192.0.2.2:3128"
	})
	if ctrl.session != nil {
		t.Fatal("switching mode/exit must not implicitly start a session")
	}
	tt.Frame()
	if tt.HasText(m.ListenPortLabel) {
		t.Fatal("TUN mode must hide listen port input")
	}
	for _, want := range []string{m.TargetIPv4Label, m.UpstreamLabel, m.ScopeTUNNotice, m.ScopeTUNUDPProxyNotice} {
		if !tt.HasText(want) {
			t.Fatalf("TUN+HTTPProxy missing %q", want)
		}
	}

	// Start a stub running session and verify config is frozen and re-entry blocked.
	var startCount atomic.Int32
	var stub *gr53CaptureTestStubSession
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		startCount.Add(1)
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running})
		return stub, nil
	}

	w.do(func() {
		a.GR53CaptureStart()
		a.GR53CaptureStart() // re-entrant call must be ignored
	})
	if startCount.Load() != 1 {
		t.Fatalf("startCount = %d, want 1", startCount.Load())
	}
	if !ctrl.isFrozen() {
		t.Fatal("active session must freeze configuration")
	}
	w.do(func() {
		a.GR53CaptureSetMode(capture.ModeProxy)
		a.GR53CaptureSetExit(capture.Direct)
	})
	if ctrl.selectedMode() != capture.ModeTUN || ctrl.selectedExit() != capture.HTTPProxy {
		t.Fatalf("frozen config mutated: mode=%s exit=%s", ctrl.selectedMode(), ctrl.selectedExit())
	}
	tt.Frame()
	if !tt.HasText(m.ConfigFrozenHint) {
		t.Fatal("missing frozen configuration hint while running")
	}

	// Explicit Stop unfreezes after Done.
	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "stopped session", func() bool {
		return ctrl.session == nil && ctrl.displayState() == capture.Stopped
	})
	if ctrl.isFrozen() {
		t.Fatal("configuration remained frozen after stop completed")
	}
	w.do(func() {
		a.GR53CaptureSetMode(capture.ModeProxy)
		a.GR53CaptureSetExit(capture.Direct)
	})
	if ctrl.selectedMode() != capture.ModeProxy || ctrl.selectedExit() != capture.Direct || ctrl.session != nil {
		t.Fatal("failed to switch cleanly after explicit stop")
	}
}

func TestGR53CaptureValidationBlocksInvalidConfig(t *testing.T) {
	a, _, _ := openGR53CaptureTestProject(t, "Capture Validation")
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)

	cases := []struct {
		name     string
		mode     capture.Mode
		port     string
		target   string
		exit     capture.Exit
		upstream string
		wantErr  error
	}{
		{name: "zero port", mode: capture.ModeProxy, port: "0", exit: capture.Direct, wantErr: capture.ErrListen},
		{name: "leading zero port", mode: capture.ModeProxy, port: "08080", exit: capture.Direct, wantErr: capture.ErrListen},
		{name: "overflow port", mode: capture.ModeProxy, port: "70000", exit: capture.Direct, wantErr: capture.ErrListen},
		{name: "proxy loopback loop", mode: capture.ModeProxy, port: "8080", exit: capture.HTTPProxy, upstream: "127.0.0.1:8080", wantErr: capture.ErrLoop},
		{name: "proxy invalid upstream url", mode: capture.ModeProxy, port: "8080", exit: capture.HTTPProxy, upstream: "http://127.0.0.1:3128", wantErr: capture.ErrUpstream},
		{name: "tun loopback target", mode: capture.ModeTUN, target: "127.0.0.1", exit: capture.Direct, wantErr: capture.ErrTarget},
		{name: "tun dns upstream", mode: capture.ModeTUN, target: "192.0.2.10", exit: capture.SOCKS5, upstream: "proxy.example:1080", wantErr: capture.ErrUpstream},
		{name: "tun routed upstream loop", mode: capture.ModeTUN, target: "192.0.2.10", exit: capture.SOCKS5, upstream: "192.0.2.10:1080", wantErr: capture.ErrLoop},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.GR53CaptureSetMode(tc.mode)
			a.GR53CaptureSetExit(tc.exit)
			ctrl.listenPortText = tc.port
			ctrl.targetIPv4Text = tc.target
			ctrl.upstreamText = tc.upstream
			a.GR53CaptureStart()
			if ctrl.session != nil {
				t.Fatalf("invalid config %s unexpectedly started a session", tc.name)
			}
			if !errors.Is(ctrl.displayError(), tc.wantErr) {
				t.Fatalf("error = %v, want %v", ctrl.displayError(), tc.wantErr)
			}
		})
	}
}

func TestGR53CaptureCancelStartEscapeWindowDestroyAndIsolation(t *testing.T) {
	t.Run("cancel-during-starting", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Cancel Start")
		ctrl := a.gr53Capture(true)
		t.Cleanup(func() { gr65InspectDrainLocalIO(t, w, a, ctrl) })
		a.GR53OpenCapture()
		ctrl.refreshInterval = 15 * time.Millisecond

		var stub *gr53CaptureTestStubSession
		ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Starting})
			return stub, nil
		}

		w.do(func() {
			a.GR53CaptureStart()
			if ctrl.displayState() != capture.Starting || ctrl.snapshot.ListenAddr != "" {
				t.Fatalf("unexpected starting state: state=%s addr=%q", ctrl.displayState(), ctrl.snapshot.ListenAddr)
			}
		})

		w.do(func() { a.GR53CaptureStop() })
		select {
		case <-stub.parentCtx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("parent context was not canceled on Stop during Starting")
		}
		gr53CaptureWaitCond(t, w, "starting cancel stopped", func() bool {
			return ctrl.session == nil && ctrl.displayState() == capture.Stopped
		})
		select {
		case <-stub.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("stub session Done did not close after Stop during Starting")
		}
		if stub.stopCalls.Load() != 1 {
			t.Fatalf("stopCalls = %d, want 1", stub.stopCalls.Load())
		}
		gr65InspectWaitLocalIO(t, w, a, ctrl)
	})

	t.Run("escape-and-page-switch-preserve-session", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Escape")
		ctrl := a.gr53Capture(true)
		t.Cleanup(func() { gr65InspectDrainLocalIO(t, w, a, ctrl) })
		a.GR53OpenCapture()
		// Wait for the initial history/geo load before returning to Capture
		// triggers a second reload so overlapping reloads cannot outlive TempDir.
		gr65InspectWaitLocalIO(t, w, a, ctrl)
		ctrl.refreshInterval = 15 * time.Millisecond

		var stub *gr53CaptureTestStubSession
		ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
				State:      capture.Running,
				ListenAddr: cfg.ListenAddr(),
			})
			return stub, nil
		}
		w.do(func() { a.GR53CaptureStart() })

		tt := ui.NewTester(w.view(a), 1100, 820)
		tt.Frame()
		tt.Key(0, ui.KeyEscape)
		tt.Frame()

		m := a.gr53CaptureMsg()
		tt.ClickAt(1090, 805)
		if !a.captureSelected() || !tt.HasText(m.Title) {
			t.Fatal("Escape or a background click dismissed the capture page")
		}
		if err := tt.Click(a.msg().RequestsGroup); err != nil {
			t.Fatal(err)
		}
		if a.captureSelected() || !tt.HasText(m.StateRunning) || tt.HasText(m.Title) {
			t.Fatal("request page lost the running indicator or still draws the capture page")
		}
		if stub.parentCtx.Err() != nil || stub.stopCalls.Load() != 0 {
			t.Fatal("page switch canceled the running session")
		}
		if err := tt.Click(m.CaptureTab); err != nil {
			t.Fatal(err)
		}
		w.do(func() {
			if ctrl.session != stub || !a.captureSelected() {
				t.Fatal("returning did not preserve the original session")
			}
		})
		if err := tt.Click(m.Stop); err != nil {
			t.Fatal(err)
		}
		gr53CaptureWaitCond(t, w, "explicit stop", func() bool {
			return ctrl.session == nil && ctrl.displayState() == capture.Stopped
		})
		select {
		case <-stub.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("stub session Done did not close after explicit stop")
		}
		if stub.parentCtx.Err() == nil || stub.stopCalls.Load() != 1 {
			t.Fatal("explicit stop did not cancel and release the session exactly once")
		}
		gr65InspectWaitLocalIO(t, w, a, ctrl)
	})

	t.Run("window-destroy-and-multi-window-isolation", func(t *testing.T) {
		appA, _, winA := openGR53CaptureTestProject(t, "Capture Window A")
		appB, _, winB := openGR53CaptureTestProject(t, "Capture Window B")
		ctrlA := appA.gr53Capture(true)
		ctrlB := appB.gr53Capture(true)
		t.Cleanup(func() {
			gr65InspectDrainLocalIO(t, winA, appA, ctrlA)
			gr65InspectDrainLocalIO(t, winB, appB, ctrlB)
		})

		appA.GR53OpenCapture()
		appB.GR53OpenCapture()
		ctrlA.refreshInterval = 15 * time.Millisecond
		ctrlB.refreshInterval = 15 * time.Millisecond

		var stubA, stubB *gr53CaptureTestStubSession
		ctrlA.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stubA = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running, ListenAddr: cfg.ListenAddr()})
			return stubA, nil
		}
		ctrlB.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stubB = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running, ListenAddr: cfg.ListenAddr()})
			return stubB, nil
		}

		winA.do(func() { appA.GR53CaptureStart() })
		winB.do(func() {
			ctrlB.listenPortText = "8081"
			appB.GR53CaptureStart()
		})

		// Finish local history/geo tasks before destroying either window so
		// OpenHistoryStore/List and ipgeo.Load cannot race t.TempDir cleanup
		// once win.Update stops running.
		gr65InspectWaitLocalIO(t, winA, appA, ctrlA)
		gr65InspectWaitLocalIO(t, winB, appB, ctrlB)

		// Even while Requests is visible, destroying A stops only its session.
		winA.do(appA.GR53CaptureClose)
		if stubA.parentCtx.Err() != nil {
			t.Fatal("selecting Requests stopped session A")
		}
		winA.Close()
		select {
		case <-stubA.parentCtx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("window A destroy did not cancel session A")
		}
		select {
		case <-stubA.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("window A destroy did not stop session A")
		}
		if !ctrlA.destroyed || ctrlA.session != nil {
			t.Fatalf("window A controller not torn down: destroyed=%v session=%v", ctrlA.destroyed, ctrlA.session)
		}
		if ctrlB.destroyed || ctrlB.session == nil || stubB.parentCtx.Err() != nil {
			t.Fatal("destroying window A affected window B's independent capture session")
		}

		// Cleanly tear down window B as well.
		winB.Close()
		select {
		case <-stubB.parentCtx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("window B destroy did not cancel session B")
		}
		select {
		case <-stubB.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("window B destroy did not stop session B")
		}
		if !ctrlB.destroyed || ctrlB.session != nil {
			t.Fatalf("window B controller not torn down: destroyed=%v session=%v", ctrlB.destroyed, ctrlB.session)
		}
		appA.mgr.WaitCaptureWrites(5 * time.Second)
		appB.mgr.WaitCaptureWrites(5 * time.Second)
	})
}

func TestGR53CaptureAuthFailureStopTimeoutAndCleanupFailure(t *testing.T) {
	t.Run("sync-backend-unavailable-and-conflict", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Unavailable")
		m := a.gr53CaptureMsg()
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)

		for _, tc := range []struct {
			err  error
			want string
		}{
			{capture.ErrProxyUnavailable, m.ErrProxyUnavailable},
			{capture.ErrStackUnavailable, m.ErrStackUnavailable},
			{capture.ErrDeviceUnavailable, m.ErrDeviceUnavailable},
			{capture.ErrHelperTimeout, m.ErrHelperTimeout},
			{capture.ErrConflict, m.ErrConflict},
			{capture.ErrComponent, m.ErrComponent},
		} {
			ctrl.startFn = func(context.Context, capture.Config) (gr53CaptureSession, error) {
				return nil, tc.err
			}
			w.do(func() { a.GR53CaptureStart() })
			if ctrl.session != nil || !errors.Is(ctrl.displayError(), tc.err) {
				t.Fatalf("err=%v state=%s", ctrl.displayError(), ctrl.displayState())
			}
			tt := ui.NewTester(w.view(a), 1100, 820)
			tt.Frame()
			if !tt.HasText(tc.want) {
				t.Fatalf("missing localized banner %q for %v", tc.want, tc.err)
			}
		}
	})

	t.Run("async-permission-denied", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Auth Fail")
		m := a.gr53CaptureMsg()
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		ctrl.refreshInterval = 15 * time.Millisecond
		a.GR53CaptureSetMode(capture.ModeTUN)
		ctrl.targetIPv4Text = "192.0.2.10"

		var stub *gr53CaptureTestStubSession
		ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Starting})
			return stub, nil
		}
		w.do(func() { a.GR53CaptureStart() })
		stub.finish(capture.Failed, capture.ErrPermission)

		gr53CaptureWaitCond(t, w, "permission failure", func() bool {
			return ctrl.session == nil && errors.Is(ctrl.displayError(), capture.ErrPermission)
		})
		tt := ui.NewTester(w.view(a), 1100, 820)
		tt.Frame()
		if !tt.HasText(m.ErrPermission) {
			t.Fatalf("missing localized permission error banner; texts=%v", tt.Texts())
		}
	})

	t.Run("stop-timeout-then-cleanup-failure", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Cleanup Fail")
		m := a.gr53CaptureMsg()
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
		ctrl.refreshInterval = 15 * time.Millisecond
		a.GR53CaptureSetMode(capture.ModeTUN)
		ctrl.targetIPv4Text = "192.0.2.10"

		var stub *gr53CaptureTestStubSession
		ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
			stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running})
			stub.stopFn = func(*gr53CaptureTestStubSession) error {
				return capture.ErrStopTimeout
			}
			return stub, nil
		}
		w.do(func() { a.GR53CaptureStart() })
		w.do(func() { a.GR53CaptureStop() })

		gr53CaptureWaitCond(t, w, "stop timeout notice", func() bool {
			return ctrl.stopTimedOut && ctrl.session != nil
		})
		if !ctrl.isFrozen() {
			t.Fatal("configuration must remain frozen while cleanup is still pending")
		}
		tt := ui.NewTester(w.view(a), 1100, 820)
		tt.Frame()
		if !tt.HasText(m.StopTimeoutNotice) {
			t.Fatalf("missing stop timeout notice; texts=%v", tt.Texts())
		}

		// Cleanup finishes late with ErrCleanup; Done closes and UI warns to verify routes.
		stub.finish(capture.Failed, capture.ErrCleanup)
		gr53CaptureWaitCond(t, w, "cleanup failure observed", func() bool {
			return ctrl.session == nil && ctrl.cleanupFailed && !ctrl.stopTimedOut
		})
		tt.Frame()
		if !tt.HasText(m.CleanupFailedNotice) {
			t.Fatalf("missing cleanup failure route-check warning; texts=%v", tt.Texts())
		}
	})
}

func TestGR53CaptureRecordsFilterCapClearNarrowAndThemes(t *testing.T) {
	now := time.Date(2026, 12, 12, 14, 5, 6, 0, time.UTC)
	records := make([]capture.Record, 0, 150)
	for i := 0; i < 150; i++ {
		rec := capture.Record{
			Started:    now.Add(time.Duration(i) * time.Second),
			Duration:   25 * time.Millisecond,
			Mode:       capture.ModeProxy,
			Exit:       capture.HTTPProxy,
			Protocol:   capture.HTTP,
			Target:     fmt.Sprintf("api-%03d.example:80", i),
			UpBytes:    512,
			DownBytes:  2048,
			StatusCode: 200,
		}
		if i == 149 {
			rec.Protocol = capture.CONNECT
			rec.Target = "TLS.Example.Net:443"
			rec.StatusCode = 0
		}
		if i == 148 {
			rec.Protocol = capture.UDP
			rec.Target = "192.0.2.10:53"
			rec.StatusCode = 0
			rec.Error = capture.ErrUDPBlocked
		}
		records = append(records, rec)
	}

	vis, matched := gr53CaptureVisibleRecords(records, "", gr53CaptureMaxRenderRows)
	if matched != 150 || len(vis) != gr53CaptureMaxRenderRows {
		t.Fatalf("visible=%d matched=%d, want %d/150", len(vis), matched, gr53CaptureMaxRenderRows)
	}
	if vis[0].Target != "TLS.Example.Net:443" {
		t.Fatalf("expected newest-first order, got %q", vis[0].Target)
	}

	filtered, fMatched := gr53CaptureVisibleRecords(records, "tls.example", gr53CaptureMaxRenderRows)
	if fMatched != 1 || len(filtered) != 1 || filtered[0].Target != "TLS.Example.Net:443" {
		t.Fatalf("target filter failed: matched=%d visible=%+v", fMatched, filtered)
	}

	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("narrow-dark=%t", dark), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("Capture Theme %t", dark))
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			ctrl.refreshInterval = 50 * time.Millisecond

			var stub *gr53CaptureTestStubSession
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
					State:      capture.Running,
					ListenAddr: cfg.ListenAddr(),
					Active:     2,
					Records:    records,
				})
				return stub, nil
			}
			w.do(func() { a.GR53CaptureStart() })

			tt := ui.NewTester(w.view(a), 540, 680)
			tt.SetDark(dark)
			tt.Frame()

			// Pinned header buttons and the always-available diagnostics copy
			// must remain reachable inside the narrow viewport.
			for _, label := range []string{m.Start, m.Stop, m.Clear, m.CopyDiagnostics, m.CaptureTab, a.msg().RequestsGroup} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > 540 || r.Y < 0 || r.Y+r.H > 680 {
					t.Fatalf("dark=%v control %q outside narrow viewport: %+v", dark, label, r)
				}
			}
			gr60OpenCaptureSettings(t, tt, a, m)
			for _, text := range []string{
				fmt.Sprintf(m.ListenAddrActiveFmt, "127.0.0.1:8080"),
				fmt.Sprintf(m.RenderCapFmt, gr53CaptureMaxRenderRows, 150, capture.MaxRecords),
				"TLS.Example.Net:443",
				m.RowErrUDPBlock,
			} {
				if !tt.HasText(text) {
					t.Fatalf("dark=%v missing %q", dark, text)
				}
			}

			// Clear empties records immediately and invokes Session.Clear.
			w.do(func() {
				a.GR53CaptureClear()
				if stub.clearCalls.Load() != 1 || len(ctrl.snapshot.Records) != 0 {
					t.Fatalf("clearCalls=%d records=%d", stub.clearCalls.Load(), len(ctrl.snapshot.Records))
				}
			})

			winClose := func() { w.Close() }
			winClose()
			select {
			case <-stub.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("session did not exit on window close")
			}
		})
	}
}

func TestGR58CaptureCopyDiagnosticsRetentionAndFeedback(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "Capture Diagnostics "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			ctrl.refreshInterval = 15 * time.Millisecond

			const (
				targetCanary   = "198.51.100.77"
				upstreamCanary = "203.0.113.9:3128"
				listenCanary   = "18080"
				errorCanary    = "opaque-private-diagnostic-marker"
			)
			var written string
			recordClipboard := func(_ *ui.Context, text string) bool {
				written = text
				return true
			}
			ctrl.writeClipboardFn = recordClipboard

			// copyNow runs the copy on the UI thread while pretending to be
			// inside View, so queued feedback neither deadlocks on win.Update
			// nor races the controller's snapshot state.
			copyNow := func() (string, bool) {
				var text string
				var ok bool
				w.do(func() {
					prev := a.inView
					a.inView = true
					defer func() { a.inView = prev }()
					ok = a.GR53CaptureCopyDiagnostics(nil)
					text = written
				})
				return text, ok
			}
			assertSanitized := func(text string) {
				t.Helper()
				for _, canary := range []string{targetCanary, upstreamCanary, listenCanary, errorCanary} {
					if strings.Contains(text, canary) {
						t.Fatalf("diagnostics leaked %q:\n%s", canary, text)
					}
				}
			}
			assertContains := func(text string, wants ...string) {
				t.Helper()
				for _, want := range wants {
					if !strings.Contains(text, want) {
						t.Fatalf("diagnostics missing %q:\n%s", want, text)
					}
				}
			}

			// Never started: a sanitized idle draft record is still copyable.
			w.do(func() {
				a.GR53CaptureSetMode(capture.ModeTUN)
				a.GR53CaptureSetExit(capture.HTTPProxy)
				ctrl.targetIPv4Text = targetCanary
				ctrl.upstreamText = upstreamCanary
				ctrl.listenPortText = listenCanary
			})
			text, ok := copyNow()
			if !ok {
				t.Fatal("idle draft diagnostics were not copied")
			}
			assertContains(text, "GoRequest Capture Diagnostics v1", "config.mode=tun",
				"config.scope=single_ipv4", "config.exit=http", "config.target_configured=true",
				"config.upstream_configured=true", "session.stage=idle", "helper.state=unchecked")
			assertSanitized(text)
			if ctrl.diagFeedbackErr || ctrl.diagFeedback != m.CopyDiagSuccess {
				t.Fatalf("success feedback = %q err=%v", ctrl.diagFeedback, ctrl.diagFeedbackErr)
			}

			// A real session start replaces the draft record; a zero-value
			// stub Diagnostics is synthesized from the frozen config/snapshot.
			var stub *gr53CaptureTestStubSession
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
					State:   capture.Running,
					Records: []capture.Record{{Target: targetCanary + ":443"}},
				})
				return stub, nil
			}
			w.do(func() { a.GR53CaptureStart() })
			if !ctrl.hasLastDiag || ctrl.lastDiag.OS == "" {
				t.Fatal("start must adopt a sanitized diagnostics record")
			}
			text, ok = copyNow()
			if !ok {
				t.Fatal("running diagnostics were not copied")
			}
			assertContains(text, "session.state=running", "cause.primary_error=none", "counts.records_buffered=1")
			assertSanitized(text)

			// Failure retains the first cause and terminal state.
			stub.finish(capture.Failed, errors.New(errorCanary))
			gr53CaptureWaitCond(t, w, "failed diagnostics session", func() bool {
				return ctrl.session == nil && ctrl.displayState() == capture.Failed
			})
			text, ok = copyNow()
			if !ok {
				t.Fatal("failed-session diagnostics were not copied")
			}
			assertContains(text, "session.state=failed", "cause.primary_error=unknown",
				"cause.terminal_error=unknown", "cleanup.state=ok")
			assertSanitized(text)

			// Clipboard failure is reported as failure, never success.
			ctrl.writeClipboardFn = func(*ui.Context, string) bool { return false }
			_, ok = copyNow()
			if ok || !ctrl.diagFeedbackErr || ctrl.diagFeedback != m.CopyDiagFailed {
				t.Fatalf("failure feedback mismatch: ok=%v text=%q err=%v", ok, ctrl.diagFeedback, ctrl.diagFeedbackErr)
			}
			tt := ui.NewTester(w.view(a), 1200, 860)
			tt.Frame()
			if !tt.HasText(m.CopyDiagFailed) {
				t.Fatalf("missing visible failure feedback %q", m.CopyDiagFailed)
			}
			ctrl.writeClipboardFn = nil
			w.do(func() {
				prev := a.inView
				a.inView = true
				defer func() { a.inView = prev }()
				if a.GR53CaptureCopyDiagnostics(nil) {
					t.Fatal("nil context without a clipboard hook must not report success")
				}
			})
			if !ctrl.diagFeedbackErr {
				t.Fatal("nil context copy did not record failure feedback")
			}
			ctrl.writeClipboardFn = recordClipboard

			// Clear and draft mode/egress switches must not erase the last
			// session's first cause.
			w.do(func() { a.GR53CaptureClear() })
			text, ok = copyNow()
			if !ok {
				t.Fatal("cleared-session diagnostics were not copied")
			}
			assertContains(text, "session.state=failed", "cause.primary_error=unknown", "cleanup.state=ok")
			w.do(func() {
				a.GR53CaptureSetMode(capture.ModeProxy)
				a.GR53CaptureSetExit(capture.Direct)
			})
			text, ok = copyNow()
			if !ok {
				t.Fatal("switched-draft diagnostics were not copied")
			}
			assertContains(text, "session.state=failed", "cause.primary_error=unknown")
			assertSanitized(text)

			// A new synchronous validation failure replaces the retained
			// record. The configured flags stay truthful booleans while the
			// target/upstream text never enters the report.
			w.do(func() {
				a.GR53CaptureSetMode(capture.ModeTUN)
				a.GR53CaptureSetScope(capture.ScopeSingleIPv4)
				a.GR53CaptureSetExit(capture.HTTPProxy)
				ctrl.targetIPv4Text = targetCanary
				ctrl.upstreamText = targetCanary + ":3128"
				a.GR53CaptureStart()
			})
			text, ok = copyNow()
			if !ok {
				t.Fatal("validation-failure diagnostics were not copied")
			}
			assertContains(text, "session.state=failed", "cause.primary_stage=validate",
				"cause.primary_error=loop", "config.target_configured=true",
				"config.upstream_configured=true")
			if strings.Contains(text, "cause.primary_error=unknown") {
				t.Fatalf("stale session record survived a new validation failure:\n%s", text)
			}
			assertSanitized(text)

			// Stopping closes the poll channel. A stop timeout must still be
			// visible in the copied record while the session is alive.
			var timeoutStub *gr53CaptureTestStubSession
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				timeoutStub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running})
				timeoutStub.stopFn = func(*gr53CaptureTestStubSession) error {
					return capture.ErrStopTimeout
				}
				return timeoutStub, nil
			}
			w.do(func() {
				a.GR53CaptureSetExit(capture.Direct)
				a.GR53CaptureStart()
			})
			if ctrl.session != timeoutStub {
				t.Fatal("stop-timeout session did not start")
			}
			w.do(func() { a.GR53CaptureStop() })
			gr53CaptureWaitCond(t, w, "stop timeout diagnostics", func() bool {
				return ctrl.session != nil && ctrl.stopTimedOut
			})
			text, ok = copyNow()
			if !ok {
				t.Fatal("stop-timeout diagnostics were not copied")
			}
			assertContains(text, "session.state=stopping", "cleanup.state=pending", "timing.stop_timed_out=true")
			assertSanitized(text)
			timeoutStub.finish(capture.Stopped, nil)
			gr53CaptureWaitCond(t, w, "stop-timeout session done", func() bool {
				return ctrl.session == nil
			})

			// The header button itself copies and shows success feedback.
			tt.Frame()
			if err := tt.Click(m.CopyDiagnostics); err != nil {
				t.Fatalf("click copy diagnostics: %v", err)
			}
			tt.Frame()
			if ctrl.diagFeedbackErr || ctrl.diagFeedback != m.CopyDiagSuccess {
				t.Fatalf("button success feedback = %q err=%v", ctrl.diagFeedback, ctrl.diagFeedbackErr)
			}
			if !tt.HasText(m.CopyDiagSuccess) {
				t.Fatalf("missing visible success feedback %q", m.CopyDiagSuccess)
			}
			assertSanitized(written)
		})
	}
}

func TestGR58CaptureActiveFlowsAndAllPublicScope(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "Capture Active Flows")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.refreshInterval = 15 * time.Millisecond

	now := time.Now()
	activeOld := capture.Record{
		Started: now.Add(-3 * time.Second), Duration: 3 * time.Second,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
		Target: "api-old.example:80", UpBytes: 10, DownBytes: 20, Active: true,
	}
	activeNew := capture.Record{
		Started: now.Add(-time.Second), Duration: time.Second,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
		Target: "api-new.example:80", UpBytes: 30, DownBytes: 40, Active: true,
	}
	ended := capture.Record{
		Started: now.Add(-9 * time.Second), Duration: 50 * time.Millisecond,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
		Target: "api-done.example:80", UpBytes: 1, DownBytes: 2, StatusCode: 200,
	}

	var startCount atomic.Int32
	var stub *gr53CaptureTestStubSession
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		startCount.Add(1)
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
			State:       capture.Running,
			Active:      2,
			ActiveFlows: []capture.Record{activeOld, activeNew},
			Records:     []capture.Record{ended},
		})
		return stub, nil
	}
	w.do(func() { a.GR53CaptureStart() })
	if startCount.Load() != 1 {
		t.Fatalf("startCount = %d, want 1", startCount.Load())
	}

	tt := ui.NewTester(w.view(a), 1200, 860)
	tt.Frame()
	if !tt.HasText(m.ActiveTag) {
		t.Fatalf("active flow status tag missing; texts=%v", tt.Texts())
	}
	for _, target := range []string{activeOld.Target, activeNew.Target, ended.Target} {
		if !tt.HasText(target) {
			t.Fatalf("missing flow target %q; texts=%v", target, tt.Texts())
		}
	}
	newRect, okNew := tt.Find(activeNew.Target)
	oldRect, okOld := tt.Find(activeOld.Target)
	doneRect, okDone := tt.Find(ended.Target)
	if !okNew || !okOld || !okDone {
		t.Fatalf("flow rows not found: new=%v old=%v done=%v", okNew, okOld, okDone)
	}
	if !(newRect.Y < oldRect.Y && oldRect.Y < doneRect.Y) {
		t.Fatalf("active flows must be newest-first above records: new=%+v old=%+v done=%+v", newRect, oldRect, doneRect)
	}

	// The target filter applies to live flows and retained records alike.
	w.do(func() { ctrl.filterText = "api-new" })
	tt.Frame()
	if !tt.HasText(activeNew.Target) {
		t.Fatal("matching active flow hidden by filter")
	}
	if tt.HasText(activeOld.Target) || tt.HasText(ended.Target) {
		t.Fatal("filter did not apply to active flows and records")
	}
	w.do(func() { ctrl.filterText = "" })
	tt.Frame()

	// Live flows alone must not show the "no records yet" empty state.
	stub.setSnapshot(capture.Snapshot{
		State:       capture.Running,
		Active:      1,
		ActiveFlows: []capture.Record{activeNew},
	})
	gr53CaptureWaitCond(t, w, "active-only snapshot", func() bool {
		return len(ctrl.snapshot.Records) == 0 && len(ctrl.snapshot.ActiveFlows) == 1
	})
	tt.Frame()
	if tt.HasText(m.NoRecords) {
		t.Fatal("active-only session showed the no-records empty state")
	}
	if !tt.HasText(m.ActiveTag) || !tt.HasText(activeNew.Target) {
		t.Fatal("active-only session did not render its live flow")
	}
	if tt.HasText(m.ResultOK) {
		t.Fatal("in-flight flow must not show a premature success outcome")
	}

	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "stopped active-flow session", func() bool {
		return ctrl.session == nil && ctrl.displayState() == capture.Stopped
	})

	// TUN scope defaults to a single IPv4 target and keeps the target input.
	// Scope, target and egress controls live in the settings sheet in GR60.
	w.do(func() {
		a.GR53CaptureSetMode(capture.ModeTUN)
		ctrl.targetIPv4Text = "192.0.2.10"
	})
	tt.Frame()
	gr60OpenCaptureSettings(t, tt, a, m)
	for _, want := range []string{m.ScopeLabel, m.ScopeSingleLabel, m.ScopeAllPublicLabel, m.TargetIPv4Label} {
		if !tt.HasText(want) {
			t.Fatalf("single-IPv4 scope missing %q", want)
		}
	}
	if ctrl.selectedScope() != capture.ScopeSingleIPv4 {
		t.Fatalf("default scope = %s, want %s", ctrl.selectedScope(), capture.ScopeSingleIPv4)
	}

	// All-public scope hides the target input, explains DNS/UDP behavior, and
	// builds a config without a single target.
	w.do(func() {
		a.GR53CaptureSetScope(capture.ScopeAllPublicIPv4)
		a.GR53CaptureSetExit(capture.HTTPProxy)
		ctrl.upstreamText = "192.0.2.2:3128"
	})
	tt.Frame()
	if ctrl.selectedScope() != capture.ScopeAllPublicIPv4 {
		t.Fatalf("scope = %s, want %s", ctrl.selectedScope(), capture.ScopeAllPublicIPv4)
	}
	if tt.HasText(m.TargetIPv4Label) {
		t.Fatal("all-public scope must hide the single target input")
	}
	for _, want := range []string{m.ScopeTUNAllPublicNotice, m.ScopeAllPublicUDPProxyNotice, m.TUNTargetAllPublicHint} {
		if !tt.HasText(want) {
			t.Fatalf("all-public scope missing %q", want)
		}
	}
	cfg, err := ctrl.buildConfig()
	if err != nil {
		t.Fatalf("all-public buildConfig: %v", err)
	}
	if cfg.EffectiveScope() != capture.ScopeAllPublicIPv4 || cfg.TargetIPv4 != "" || !cfg.BypassSystemDNS() {
		t.Fatalf("all-public config = %+v (bypassDNS=%v)", cfg, cfg.BypassSystemDNS())
	}

	// Starting freezes the scope; switching must be ignored and never start.
	var startedCfg capture.Config
	startCount.Store(0)
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		startCount.Add(1)
		startedCfg = cfg
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running})
		return stub, nil
	}
	w.do(func() { a.GR53CaptureStart() })
	if startCount.Load() != 1 {
		t.Fatalf("startCount = %d, want 1", startCount.Load())
	}
	if startedCfg.EffectiveScope() != capture.ScopeAllPublicIPv4 || startedCfg.TargetIPv4 != "" || !startedCfg.BypassSystemDNS() {
		t.Fatalf("started all-public config = %+v", startedCfg)
	}
	w.do(func() { a.GR53CaptureSetScope(capture.ScopeSingleIPv4) })
	if ctrl.selectedScope() != capture.ScopeAllPublicIPv4 {
		t.Fatal("scope changed while the session was frozen")
	}
	if startCount.Load() != 1 {
		t.Fatal("scope switch implicitly started a session")
	}
	tt.Frame()
	if tt.HasText(m.TargetIPv4Label) {
		t.Fatal("frozen all-public session showed the single target input")
	}

	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "stopped all-public session", func() bool {
		return ctrl.session == nil
	})
	w.do(func() { a.GR53CaptureSetScope(capture.ScopeSingleIPv4) })
	if ctrl.selectedScope() != capture.ScopeSingleIPv4 {
		t.Fatal("scope did not unfreeze after the session stopped")
	}
	if startCount.Load() != 1 {
		t.Fatal("post-stop scope switch implicitly started a session")
	}
}

func TestGR53CaptureDoesNotMutateProjectOrPersist(t *testing.T) {
	a, ps, w := openGR53CaptureTestProject(t, "Capture No Persistence")
	beforeReqs := len(ps.project.Requests)
	beforeDocs := len(ps.project.Docs)

	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.refreshInterval = 15 * time.Millisecond
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		return newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
			State:      capture.Running,
			ListenAddr: cfg.ListenAddr(),
		}), nil
	}

	w.do(func() {
		a.GR53CaptureStart()
		a.GR53CaptureStop()
	})
	gr53CaptureWaitCond(t, w, "no-persist stop", func() bool {
		return ctrl.session == nil
	})
	w.do(func() { a.GR53CaptureClose() })

	if ps.hasDirty() {
		t.Fatal("capture workflow dirtied project tabs")
	}
	if len(ps.project.Requests) != beforeReqs || len(ps.project.Docs) != beforeDocs {
		t.Fatal("capture workflow mutated project entries")
	}
	if a.mockState(false) != nil {
		t.Fatal("capture workflow touched Mock server state")
	}
}

// gr59TestHistoryStore is an in-memory capture.HistoryStore used to exercise
// the local history panel without touching the user's config directory.
type gr59TestHistoryStore struct {
	mu       sync.Mutex
	dir      string
	entries  []capture.HistoryEntry
	archives map[string]*capture.CaptureArchive
	nextID   int

	saves, imports, renames, deletes int
}

func newGR59TestHistoryStore(dir string) *gr59TestHistoryStore {
	return &gr59TestHistoryStore{dir: dir, archives: map[string]*capture.CaptureArchive{}}
}

func (s *gr59TestHistoryStore) Dir() string { return s.dir }

func (s *gr59TestHistoryStore) List() ([]capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]capture.HistoryEntry(nil), s.entries...), nil
}

func (s *gr59TestHistoryStore) addEntryLocked(name string, mode capture.Mode, scope, source string, flowCount, packetCount int, size int64) capture.HistoryEntry {
	s.nextID++
	entry := capture.HistoryEntry{
		ID:          fmt.Sprintf("hist-%d", s.nextID),
		Name:        name,
		CreatedAt:   time.Date(2026, 12, 13, 10, 30, 0, 0, time.UTC),
		Mode:        mode,
		Scope:       scope,
		FlowCount:   flowCount,
		PacketCount: packetCount,
		FileSize:    size,
		Source:      source,
	}
	s.entries = append(s.entries, entry)
	return entry
}

func (s *gr59TestHistoryStore) Save(name string, mode capture.Mode, scope, source string, records []capture.Record, packets []capture.PacketRecord) (capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.addEntryLocked(name, mode, scope, source, len(records), len(packets), int64(1024+len(packets)*64))
	s.archives[entry.ID] = &capture.CaptureArchive{
		Name:      name,
		CreatedAt: entry.CreatedAt,
		Records:   append([]capture.Record(nil), records...),
		Packets:   append([]capture.PacketRecord(nil), packets...),
		Exchanges: map[uint64]*capture.HTTPExchange{},
	}
	s.saves++
	return entry, nil
}

func (s *gr59TestHistoryStore) ImportFile(name, srcPath, source string) (capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.addEntryLocked(name, capture.ModeProxy, string(capture.ScopeSingleIPv4), source, 1, 1, 1024)
	s.archives[entry.ID] = &capture.CaptureArchive{Name: name, CreatedAt: entry.CreatedAt, SourcePath: srcPath}
	s.imports++
	return entry, nil
}

func (s *gr59TestHistoryStore) Load(id string) (*capture.CaptureArchive, capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.entries {
		if entry.ID != id {
			continue
		}
		arc := s.archives[id]
		if arc == nil {
			return nil, entry, capture.ErrHistoryNotFound
		}
		cp := *arc
		return &cp, entry, nil
	}
	return nil, capture.HistoryEntry{}, capture.ErrHistoryNotFound
}

func (s *gr59TestHistoryStore) Rename(id, newName string) (capture.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id {
			s.entries[i].Name = newName
			s.renames++
			return s.entries[i], nil
		}
	}
	return capture.HistoryEntry{}, capture.ErrHistoryNotFound
}

func (s *gr59TestHistoryStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.entries[:0]
	found := false
	for _, entry := range s.entries {
		if entry.ID == id {
			found = true
			continue
		}
		kept = append(kept, entry)
	}
	if !found {
		return capture.ErrHistoryNotFound
	}
	s.entries = kept
	delete(s.archives, id)
	s.deletes++
	return nil
}

func (s *gr59TestHistoryStore) snapshot() []capture.HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]capture.HistoryEntry(nil), s.entries...)
}

func (s *gr59TestHistoryStore) counters() (saves, imports, renames, deletes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves, s.imports, s.renames, s.deletes
}

func TestGR59CaptureInspectFlowPacketsAndHex(t *testing.T) {
	a, ps, w := openGR53CaptureTestProject(t, "Capture Inspect")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.refreshInterval = 15 * time.Millisecond

	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	httpRec := capture.Record{
		ID: 7, Started: now, Duration: 20 * time.Millisecond,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
		AppProto: capture.AppHTTP, Target: "api.example.com:80", StatusCode: 200,
		Sniff: &capture.SniffInfo{
			Proto: capture.AppHTTP, Version: "HTTP/1.1", Host: "api.example.com",
			Method: "GET", Path: "/v1/items", Summary: "GET /v1/items",
		},
	}
	httpsRec := capture.Record{
		ID: 8, Started: now.Add(time.Second), Active: true,
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.CONNECT,
		Target: "secure.example.net:443",
		Sniff: &capture.SniffInfo{
			Proto: capture.AppHTTPS, Version: "TLS 1.3",
			SNI: "secure.example.net", ALPN: "h2", Summary: "SNI: secure.example.net · h2",
		},
	}
	tcpRec := capture.Record{
		ID: 9, Started: now.Add(2 * time.Second),
		Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.TCP,
		AppProto: capture.AppTCP, Target: "10.0.0.9:9000",
	}
	packet := capture.PacketRecord{
		Seq: 1, FlowID: 8, Timestamp: now, Direction: capture.DirUp,
		Src: "10.0.0.2:52000", Dst: "93.184.216.34:443",
		L4Proto: capture.TCP, AppProto: capture.AppHTTPS,
		TotalLen: 100, CapturedLen: 44, TCPFlags: 0x18,
		Raw:     []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"),
		Summary: "PSH,ACK",
	}
	exchange := &capture.HTTPExchange{
		FlowID: 7, Scheme: "http", Method: "GET", Host: "api.example.com",
		Path: "/v1/items", URL: "http://api.example.com/v1/items", Proto: "HTTP/1.1",
		RequestHeaders:  []capture.HTTPHeader{{Name: "X-Demo", Value: "1"}},
		StatusCode:      200,
		StatusText:      "OK",
		ResponseHeaders: []capture.HTTPHeader{{Name: "Content-Type", Value: "text/plain"}},
		ResponseBody:    []byte("ok"),
	}

	var stub *gr53CaptureTestStubSession
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
			State:       capture.Running,
			ListenAddr:  cfg.ListenAddr(),
			Active:      1,
			ActiveFlows: []capture.Record{httpsRec},
			Records:     []capture.Record{httpRec, tcpRec},
		})
		stub.setInspectData([]capture.PacketRecord{packet}, map[uint64]*capture.HTTPExchange{7: exchange})
		return stub, nil
	}
	w.do(func() { a.GR53CaptureStart() })
	if stub == nil {
		t.Fatal("capture session did not start")
	}

	tt := ui.NewTester(w.view(a), 1240, 900)
	tt.Frame()
	for _, want := range []string{
		httpsRec.Target, httpRec.Target, tcpRec.Target,
		"SNI: secure.example.net · h2", "GET /v1/items",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts=%v", want, tt.Texts())
		}
	}

	// The application-protocol filter applies to active flows and records.
	if err := tt.Click(m.AppHTTPS); err != nil {
		t.Fatalf("click HTTPS filter: %v", err)
	}
	tt.Frame()
	if !tt.HasText(httpsRec.Target) {
		t.Fatal("HTTPS filter hid the sniffed HTTPS flow")
	}
	if tt.HasText(httpRec.Target) || tt.HasText(tcpRec.Target) {
		t.Fatal("HTTPS filter did not hide other protocols")
	}
	if err := tt.Click(m.ClearFilter); err != nil {
		t.Fatalf("reset protocol filter: %v", err)
	}
	tt.Frame()
	for _, target := range []string{httpsRec.Target, httpRec.Target, tcpRec.Target} {
		if !tt.HasText(target) {
			t.Fatalf("reset did not restore %q", target)
		}
	}

	// Selecting a flow opens the inspection panel with its packets.
	if err := tt.Click(httpsRec.Target); err != nil {
		t.Fatalf("select HTTPS flow: %v", err)
	}
	tt.Frame()
	if !ctrl.hasSelFlow || ctrl.selFlow.ID != httpsRec.ID {
		t.Fatalf("flow selection = %+v", ctrl.selFlow)
	}
	for _, want := range []string{m.InspectTitle, m.InspectPacketsTitle, "#1", m.InspectTabHex, m.InspectNoHTTP} {
		if !tt.HasText(want) {
			t.Fatalf("inspection panel missing %q; texts=%v", want, tt.Texts())
		}
	}

	// Hex/ASCII switches between the raw dump and the payload text preview.
	if err := tt.Click(m.InspectTabHex); err != nil {
		t.Fatalf("open Hex tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText("48 54 54 50") {
		t.Fatalf("raw hex dump missing; texts=%v", tt.Texts())
	}
	if err := tt.Click(m.InspectHexText); err != nil {
		t.Fatalf("switch to payload text: %v", err)
	}
	tt.Frame()
	if !tt.HasText("HTTP/1.1 200 OK") {
		t.Fatalf("payload text preview missing; texts=%v", tt.Texts())
	}

	// Closing the panel restores the full record list for the next selection.
	if err := tt.Click(m.InspectClose); err != nil {
		t.Fatalf("close inspection panel: %v", err)
	}
	tt.Frame()
	if ctrl.hasSelFlow || tt.HasText(m.InspectTitle) {
		t.Fatal("inspection panel did not close")
	}

	// A flow without packets explains why the list is empty.
	if err := tt.Click(tcpRec.Target); err != nil {
		t.Fatalf("select packet-less flow: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.InspectNoPackets) {
		t.Fatalf("missing empty-packet hint; texts=%v", tt.Texts())
	}
	if err := tt.Click(m.InspectClose); err != nil {
		t.Fatalf("close packet-less inspection panel: %v", err)
	}
	tt.Frame()

	// The plaintext HTTP flow exposes the HTTP tab and the request handoff.
	if err := tt.Click(httpRec.Target); err != nil {
		t.Fatalf("select HTTP flow: %v", err)
	}
	w.do(func() { ctrl.packetTab = 2 })
	tt.Frame()
	for _, want := range []string{
		"GET /v1/items HTTP/1.1", "X-Demo: 1", "200 OK",
		"Content-Type: text/plain", "ok",
	} {
		if !tt.HasText(want) {
			t.Fatalf("HTTP exchange missing %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText(m.InspectNoHTTP) {
		t.Fatal("plaintext HTTP flow still shows the no-plaintext hint")
	}

	beforeReqs := len(ps.project.Requests)
	if err := tt.Click(m.InspectOpenInRequests); err != nil {
		t.Fatalf("open captured exchange in Requests: %v", err)
	}
	tt.Frame()
	if a.captureSelected() {
		t.Fatal("Open in Requests did not return to the Requests page")
	}
	if len(ps.tabs) == 0 {
		t.Fatal("Open in Requests did not create a draft tab")
	}
	tab := ps.tabs[len(ps.tabs)-1]
	if tab.Kind != "request" || tab.Method != "GET" || tab.URL != exchange.URL || !tab.Dirty {
		t.Fatalf("draft tab = %+v", tab)
	}
	if tab.Entry == nil || tab.Entry.Request == nil {
		t.Fatal("draft tab must own an in-memory request entry")
	}
	draft := tab.Entry.Request
	const draftIDPrefix = "capture-draft-"
	if !strings.HasPrefix(draft.ID, draftIDPrefix) || len(draft.ID) != len(draftIDPrefix)+8 {
		t.Fatalf("draft request id = %q", draft.ID)
	}
	if draft.SchemaVersion != core.SupportedSchemaVersion || draft.Protocol != core.ProtocolHTTP {
		t.Fatalf("draft request metadata = schema %d protocol %q", draft.SchemaVersion, draft.Protocol)
	}
	if _, exists := ps.project.Requests[draft.ID]; exists {
		t.Fatal("draft request id was inserted into project.Requests")
	}
	if len(ps.project.Requests) != beforeReqs {
		t.Fatal("Open in Requests modified the project's requests")
	}
	wantPrefix := "collections/"
	if !strings.HasPrefix(tab.Entry.RelPath, wantPrefix) || !strings.HasSuffix(tab.Entry.RelPath, ".request.yaml") {
		t.Fatalf("draft rel path = %q", tab.Entry.RelPath)
	}
	if tab.Entry.BaselineDigest != "" || tab.Baseline != "" {
		t.Fatalf("draft baselines must stay empty: entry=%q tab=%q", tab.Entry.BaselineDigest, tab.Baseline)
	}
	if ps.project.Store != nil && ps.project.Store.Exists(tab.Entry.RelPath) {
		t.Fatalf("draft wrote %q to disk before an explicit save", tab.Entry.RelPath)
	}
	if _, err := requestFromTab(tab); err != nil {
		t.Fatalf("draft tab cannot be sent/saved: %v", err)
	}
	foundHeader := false
	for _, row := range tab.HeaderRows {
		if row != nil && row.Name == "X-Demo" && row.Value == "1" {
			foundHeader = true
		}
	}
	if !foundHeader {
		t.Fatal("draft tab lost the captured request headers")
	}
}

func TestGR59CaptureExportOpenPCAPAndHistory(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "Capture PCAP "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			m := a.gr53CaptureMsg()
			a.GR53OpenCapture()
			ctrl := a.gr53Capture(false)
			ctrl.refreshInterval = 15 * time.Millisecond

			now := time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)
			rec := capture.Record{
				ID: 4, Started: now, Duration: 30 * time.Millisecond,
				Mode: capture.ModeProxy, Exit: capture.Direct, Protocol: capture.HTTP,
				AppProto: capture.AppHTTP, Target: "192.0.2.10:80", StatusCode: 200,
			}
			packet := capture.PacketRecord{
				Seq: 1, FlowID: 4, Timestamp: now, Direction: capture.DirUp,
				Src: "10.0.0.2:50000", Dst: "192.0.2.10:80", L4Proto: capture.TCP,
				AppProto: capture.AppHTTP, TotalLen: 60, CapturedLen: 20,
				TCPFlags: 0x18, Raw: []byte("GET / HTTP/1.1\r\n"),
			}
			var stub *gr53CaptureTestStubSession
			ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
				stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
					State: capture.Running, ListenAddr: cfg.ListenAddr(),
					Records: []capture.Record{rec},
				})
				stub.setInspectData([]capture.PacketRecord{packet}, nil)
				return stub, nil
			}
			w.do(func() { a.GR53CaptureStart() })

			store := newGR59TestHistoryStore(t.TempDir())
			ctrl.historyStoreFn = func() (capture.HistoryStore, error) { return store, nil }

			var exportPath string
			var exportPackets atomic.Int32
			exportDir := t.TempDir()
			exportFile := filepath.Join(exportDir, "gorequest-capture-test.pcap")
			ctrl.saveDialogFn = func() (string, error) { return exportFile, nil }
			ctrl.exportPCAPFn = func(path string, packets []capture.PacketRecord) (int, error) {
				exportPath = path
				exportPackets.Store(int32(len(packets)))
				return len(packets), nil
			}

			tt := ui.NewTester(w.view(a), 1240, 900)
			tt.Frame()
			for _, want := range []string{m.ExportPCAP, m.OpenPCAP, m.SaveHistory, m.AutoSaveLabel, m.SettingsLabel} {
				if !tt.HasText(want) {
					t.Fatalf("missing toolbar action %q; texts=%v", want, tt.Texts())
				}
			}
			if err := tt.Click(m.ExportPCAP); err != nil {
				t.Fatalf("export PCAP: %v", err)
			}
			gr53CaptureWaitCond(t, w, "PCAP export and history import", func() bool {
				_, imports, _, _ := store.counters()
				return !ctrl.exporting && exportPackets.Load() == 1 && imports == 1
			})
			if exportPath != exportFile || !strings.HasSuffix(exportPath, ".pcap") {
				t.Fatalf("export path = %q", exportPath)
			}

			// Opening an external capture enters offline browsing without
			// stopping the live session underneath.
			offlineRec := capture.Record{
				ID: 21, Started: now, Mode: capture.ModeProxy, Exit: capture.Direct,
				Protocol: capture.HTTP, AppProto: capture.AppHTTP, Target: "offline.example:8080",
			}
			offlineArchive := &capture.CaptureArchive{
				Name:    "offline.pcap",
				Records: []capture.Record{offlineRec},
				Packets: []capture.PacketRecord{{Seq: 5, FlowID: 21, Timestamp: now,
					Direction: capture.DirUp, Src: "10.0.0.2:1", Dst: "10.0.0.3:8080",
					L4Proto: capture.TCP, AppProto: capture.AppHTTP, TotalLen: 40, CapturedLen: 40}},
				Exchanges: map[uint64]*capture.HTTPExchange{},
			}
			ctrl.openDialogFn = func() (string, error) { return "/tmp/offline.pcap", nil }
			ctrl.openPCAPFn = func(string) (*capture.CaptureArchive, error) { return offlineArchive, nil }
			if err := tt.Click(m.OpenPCAP); err != nil {
				t.Fatalf("open PCAP: %v", err)
			}
			gr53CaptureWaitCond(t, w, "offline archive opened", func() bool {
				return !ctrl.opening && ctrl.archive != nil
			})
			tt.Frame()
			banner := fmt.Sprintf(m.OfflineBannerFmt, "offline.pcap", 1, 1)
			if !tt.HasText(m.OfflineBadge) || !tt.HasText(banner) || !tt.HasText(m.BackToLive) {
				t.Fatalf("offline banner missing; texts=%v", tt.Texts())
			}
			if !tt.HasText(offlineRec.Target) {
				t.Fatal("offline archive record not rendered")
			}
			if stub == nil || stub.parentCtx.Err() != nil {
				t.Fatal("offline browsing disturbed the live session")
			}
			if err := tt.Click(m.BackToLive); err != nil {
				t.Fatalf("back to live: %v", err)
			}
			gr53CaptureWaitCond(t, w, "back to live", func() bool { return ctrl.archive == nil })
			tt.Frame()
			if !tt.HasText(rec.Target) || tt.HasText(offlineRec.Target) {
				t.Fatal("Back to Live did not restore the live record list")
			}

			// Saving the live capture to local history.
			if err := tt.Click(m.SaveHistory); err != nil {
				t.Fatalf("save history: %v", err)
			}
			gr53CaptureWaitCond(t, w, "capture saved to history", func() bool {
				saves, _, _, _ := store.counters()
				return !ctrl.historyBusy && saves == 1
			})

			// The always-visible history sidebar lists the saved and exported
			// archives after their actions refresh it.
			gr53CaptureWaitCond(t, w, "history listed", func() bool {
				return !ctrl.historyBusy && len(ctrl.historyEntries) == 2
			})
			tt.Frame()
			entries := store.snapshot()
			if len(entries) != 2 {
				t.Fatalf("history entries = %d, want 2", len(entries))
			}
			for _, entry := range entries {
				if !tt.HasText(entry.Name) {
					t.Fatalf("history row %q missing; texts=%v", entry.Name, tt.Texts())
				}
			}
			if !tt.HasText(m.HistoryPanelTitle) || !tt.HasText(m.HistoryNote) {
				t.Fatalf("history panel chrome missing; texts=%v", tt.Texts())
			}

			// Inline rename persists through the store and refreshes the row.
			if err := tt.Click(m.HistoryRename); err != nil {
				t.Fatalf("start rename: %v", err)
			}
			tt.Frame()
			if ctrl.historyRenameID == "" {
				t.Fatal("rename editor did not open")
			}
			w.do(func() { ctrl.historyRenameText = "renamed-archive" })
			tt.Frame()
			if err := tt.Click(m.HistoryRenameConfirm); err != nil {
				t.Fatalf("confirm rename: %v", err)
			}
			gr53CaptureWaitCond(t, w, "history renamed", func() bool {
				_, _, renames, _ := store.counters()
				return renames == 1 && !ctrl.historyBusy && ctrl.historyRenameID == ""
			})
			tt.Frame()
			if !tt.HasText("renamed-archive") {
				t.Fatalf("renamed history row missing; texts=%v", tt.Texts())
			}

			// Opening a stored archive enters offline browsing.
			if err := tt.Click(m.HistoryOpen); err != nil {
				t.Fatalf("open history archive: %v", err)
			}
			gr53CaptureWaitCond(t, w, "history archive opened", func() bool {
				return !ctrl.historyBusy && ctrl.archive != nil
			})
			tt.Frame()
			if !tt.HasText(m.OfflineBadge) || ctrl.archive == nil || !tt.HasText(ctrl.archive.Name) {
				t.Fatalf("history archive banner missing; texts=%v", tt.Texts())
			}
			if err := tt.Click(m.BackToLive); err != nil {
				t.Fatalf("back to live from history: %v", err)
			}
			gr53CaptureWaitCond(t, w, "back to live from history", func() bool { return ctrl.archive == nil })

			// Delete removes rows from the always-visible sidebar; deleting both
			// empties the list again.
			gr53CaptureWaitCond(t, w, "history still listed", func() bool {
				return !ctrl.historyBusy && len(ctrl.historyEntries) == 2
			})
			for want := 2; want >= 1; want-- {
				if err := tt.Click(m.HistoryDelete); err != nil {
					t.Fatalf("delete history row: %v", err)
				}
				wantLeft := want - 1
				gr53CaptureWaitCond(t, w, "history row deleted", func() bool {
					_, _, _, deletes := store.counters()
					return !ctrl.historyBusy && deletes == 2-wantLeft && len(ctrl.historyEntries) == wantLeft
				})
				tt.Frame()
			}
			if !tt.HasText(m.HistoryEmpty) {
				t.Fatalf("empty history hint missing; texts=%v", tt.Texts())
			}
		})
	}
}
