package desktop

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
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

// gr53CaptureTestStubSession is a thread-safe test stub implementing
// gr53CaptureSession so tests can verify UI lifecycle, cancellation, timeouts,
// auth errors, and record filtering without opening host sockets or devices.
type gr53CaptureTestStubSession struct {
	cfg       capture.Config
	parentCtx context.Context
	done      chan struct{}
	doneOnce  sync.Once

	mu   sync.Mutex
	snap capture.Snapshot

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
			for _, want := range []string{m.Title, m.Start, m.Stop, m.Clear, m.CaptureTab, m.ScopeHTTPSNotice} {
				if !tt.HasText(want) {
					t.Fatalf("capture page missing %q; texts=%v", want, tt.Texts())
				}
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
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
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
		if stub.stopCalls.Load() != 1 {
			t.Fatalf("stopCalls = %d, want 1", stub.stopCalls.Load())
		}
	})

	t.Run("escape-and-page-switch-preserve-session", func(t *testing.T) {
		a, _, w := openGR53CaptureTestProject(t, "Capture Escape")
		a.GR53OpenCapture()
		ctrl := a.gr53Capture(false)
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
		if stub.parentCtx.Err() == nil || stub.stopCalls.Load() != 1 {
			t.Fatal("explicit stop did not cancel and release the session exactly once")
		}
	})

	t.Run("window-destroy-and-multi-window-isolation", func(t *testing.T) {
		appA, _, winA := openGR53CaptureTestProject(t, "Capture Window A")
		appB, _, winB := openGR53CaptureTestProject(t, "Capture Window B")

		appA.GR53OpenCapture()
		appB.GR53OpenCapture()
		ctrlA := appA.gr53Capture(false)
		ctrlB := appB.gr53Capture(false)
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
		case <-stubB.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("window B destroy did not stop session B")
		}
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

			// Pinned header buttons must remain reachable inside the narrow viewport.
			for _, label := range []string{m.Start, m.Stop, m.Clear, m.CaptureTab, a.msg().RequestsGroup} {
				r, ok := tt.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > 540 || r.Y < 0 || r.Y+r.H > 680 {
					t.Fatalf("dark=%v control %q outside narrow viewport: %+v", dark, label, r)
				}
			}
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
