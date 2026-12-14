package desktop

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
)

func TestGR61PassiveConfigBuildAndHistory(t *testing.T) {
	a, _, _ := openGR53CaptureTestProject(t, "GR61 Passive Config")
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	ctrl.modeIndex = 2
	ctrl.passiveIfaces = []capture.PassiveInterface{
		{Index: 9, Name: "test0", IPv4: []string{"192.168.1.20", "192.168.1.21"}},
	}
	ctrl.passiveIfaceIndex = 9
	ctrl.passiveTargetText = " 192.168.1.1 "

	cfg, err := ctrl.buildConfig()
	if err != nil {
		t.Fatalf("passive buildConfig: %v", err)
	}
	if cfg.Mode != capture.ModePassive || cfg.InterfaceIndex != 9 || cfg.TargetIPv4 != "192.168.1.1" ||
		cfg.Exit != capture.Direct || cfg.ListenPort != 0 || cfg.Scope != "" {
		t.Fatalf("unexpected passive config: %+v", cfg)
	}
	if ctrl.selectedMode() != capture.ModePassive || ctrl.selectedExit() != capture.Direct {
		t.Fatalf("passive selection: mode=%s exit=%s", ctrl.selectedMode(), ctrl.selectedExit())
	}
	if mode, scope := ctrl.historyModeAndScope(); mode != capture.ModePassive || scope != gr61PassiveHistoryScope {
		t.Fatalf("passive history identity: mode=%s scope=%s", mode, scope)
	}

	// The target filter is optional.
	ctrl.passiveTargetText = ""
	if _, err := ctrl.buildConfig(); err != nil {
		t.Fatalf("empty passive target rejected: %v", err)
	}
	// A missing interface never falls back to another one.
	ctrl.passiveIfaceIndex = 0
	if _, err := ctrl.buildConfig(); !errors.Is(err, capture.ErrInterface) {
		t.Fatalf("missing interface accepted: %v", err)
	}
	// Private and gateway peers are valid, multicast is not.
	ctrl.passiveIfaceIndex = 9
	ctrl.passiveTargetText = "192.168.1.1"
	if _, err := ctrl.buildConfig(); err != nil {
		t.Fatalf("gateway target rejected: %v", err)
	}
	ctrl.passiveTargetText = "224.0.0.1"
	if _, err := ctrl.buildConfig(); !errors.Is(err, capture.ErrTarget) {
		t.Fatalf("multicast target accepted: %v", err)
	}

	// History entries never claim proxy or TUN.
	msg := &gr53CaptureMessagesEn
	meta := gr59CaptureHistoryMeta(msg, capture.HistoryEntry{
		Mode:        capture.ModePassive,
		Scope:       gr61PassiveHistoryScope,
		CreatedAt:   time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		FlowCount:   1,
		PacketCount: 2,
		FileSize:    3,
	})
	if !strings.Contains(meta, msg.HistoryModePassive) || !strings.Contains(meta, msg.HistoryScopeInterface) {
		t.Fatalf("passive history meta misreports its mode: %q", meta)
	}
}

func TestGR61PassiveSettingsVisibilityAndFreeze(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR61 Passive UI")
	m := a.gr53CaptureMsg()
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	tt := ui.NewTester(w.view(a), 1200, 880)
	tt.Frame()
	gr60OpenCaptureSettings(t, tt, a, m)

	w.do(func() {
		a.GR53CaptureSetMode(capture.ModePassive)
		ctrl.passiveIfaces = []capture.PassiveInterface{
			{Index: 9, Name: "test0", IPv4: []string{"192.168.1.20"}},
		}
		ctrl.passiveIfaceIndex = 9
	})
	tt.Frame()
	for _, want := range []string{m.ModePassive, m.PassiveInterfaceLabel, m.PassiveTargetLabel, "test0 · 192.168.1.20", m.ScopePassiveNotice} {
		if !tt.HasText(want) {
			t.Fatalf("passive settings missing %q; texts=%v", want, tt.Texts())
		}
	}
	for _, hidden := range []string{m.ListenPortLabel, m.ScopeLabel, m.ExitLabel, m.UpstreamLabel, m.TargetIPv4Label} {
		if tt.HasText(hidden) {
			t.Fatalf("passive settings must hide %q; texts=%v", hidden, tt.Texts())
		}
	}

	var stub *gr53CaptureTestStubSession
	ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
		stub = newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{State: capture.Running})
		return stub, nil
	}
	w.do(func() { a.GR53CaptureStart() })
	if stub == nil {
		t.Fatal("passive start did not reach the session starter")
	}
	if cfg := stub.Config(); cfg.Mode != capture.ModePassive || cfg.InterfaceIndex != 9 ||
		cfg.Exit != capture.Direct || cfg.TargetIPv4 != "" {
		t.Fatalf("started cfg: %+v", cfg)
	}
	if !ctrl.isFrozen() {
		t.Fatal("passive session did not freeze configuration")
	}

	// Draft mutations and mode switches must not move the frozen selection.
	w.do(func() {
		ctrl.passiveIfaceIndex = 0
		a.GR53CaptureSetMode(capture.ModeProxy)
	})
	if got := ctrl.displayPassiveInterfaceIndex(); got != 9 {
		t.Fatalf("frozen interface index changed to %d", got)
	}
	if iface, ok := ctrl.selectedPassiveInterface(); !ok || iface.Index != 9 {
		t.Fatalf("frozen interface lookup: %+v ok=%v", iface, ok)
	}
	if ctrl.selectedMode() != capture.ModePassive {
		t.Fatalf("frozen mode changed to %s", ctrl.selectedMode())
	}
	tt.Frame()
	if !tt.HasText(m.ConfigFrozenHint) {
		t.Fatal("missing frozen configuration hint")
	}

	w.do(func() { a.GR53CaptureStop() })
	gr53CaptureWaitCond(t, w, "passive stop", func() bool {
		return ctrl.session == nil && ctrl.displayState() == capture.Stopped
	})
}

func TestGR61PassiveErrorsUseInterfaceGuidance(t *testing.T) {
	for _, m := range []*gr53CaptureMessages{&gr53CaptureMessagesEn, &gr53CaptureMessagesZh} {
		for err, want := range map[error]string{
			capture.ErrPermission:        m.PassivePermission,
			capture.ErrComponent:         m.PassiveComponent,
			capture.ErrDeviceUnavailable: m.PassiveDevice,
			capture.ErrCleanup:           m.PassiveCleanup,
		} {
			wrapped := errors.Join(err, errors.New("private device info"))
			if got := captureModeErrorText(m, capture.ModePassive, wrapped); got != want || strings.Contains(got, "TUN") || got == "" {
				t.Errorf("passive %v = %q, want %q", err, got, want)
			}
			if got := captureModeErrorText(m, capture.ModeTUN, wrapped); got != gr53CaptureErrorText(m, err) {
				t.Errorf("changed TUN error for %v", err)
			}
		}
	}
}
