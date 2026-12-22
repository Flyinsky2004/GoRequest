package desktop

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

func TestGR55WorkspaceSwitchAndShortcuts(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, ps, w := openGR53CaptureTestProject(t, "Switch")
			a.mgr.cfg.cfg.Language = string(lang)
			tabs := openRequestTabs(t, ps, "First", "Draft")
			draft := tabs[1]
			const url = "https://draft.invalid/unsaved"
			draft.URL, draft.Dirty, draft.Section = url, true, 2
			a.filterQuery = "Draft"
			ps.sel = "req:" + draft.Entry.Request.ID
			selection := ps.sel
			a.sidebarHidden = true
			m := a.gr53CaptureMsg()
			requests := a.msg().RequestsGroup
			tt := ui.NewTester(w.view(a), 540, 640)
			tt.SetTitleBar(ui.TitleBar{Left: 78, Right: 140, Height: 32})
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
			}
			for _, label := range []string{requests, m.CaptureTab} {
				r, ok := tt.Find(label)
				if !ok || r.Y < 32 || r.X < 0 || r.W <= 0 || r.X+r.W > 540 || windowDragAtLabel(t, tt, label) {
					t.Fatalf("unsafe tab %q: %+v", label, r)
				}
			}
			click(m.CaptureTab)
			if !a.captureSelected() || !tt.HasText(m.Title) || tt.HasText("request URL") || hasExactLabel(tt, m.TreeTab) {
				t.Fatalf("wrong workspace: %v", tt.Texts())
			}
			for _, k := range []ui.Key{ui.Key1, ui.KeyT, ui.KeyW, ui.KeyF, ui.KeyL, ui.KeyK, ui.KeyBackslash, ui.KeyS} {
				tt.Key(ui.Cmd, k)
			}
			if !a.sidebarHidden || a.filterFocus || draft.focusURL || a.newReqOpen || a.closeFlow != nil ||
				ps.activeTab() != draft || len(ps.tabs) != 2 || !draft.Dirty || draft.URL != url {
				t.Fatal("capture page dispatched a request shortcut")
			}
			ctrl := a.capture
			ctrl.listenPortText, ctrl.filterText = "8088", "target"
			a.GR53CaptureSetExit(capture.SOCKS5)
			ctrl.upstreamText = "127.0.0.1:1080"
			for range 60 {
				ctrl.snapshot.Records = append(ctrl.snapshot.Records, capture.Record{
					Target: "target.example:443", Protocol: capture.CONNECT, Exit: capture.SOCKS5,
				})
			}
			tt.Frame()
			if ctrl.pageScroll.MaxY < 100 {
				t.Fatal("narrow page does not scroll")
			}
			ctrl.pageScroll.Y = 100
			tt.Frame()
			click(requests)
			if a.captureSelected() || !tt.HasText("request URL") || !a.sidebarHidden ||
				ps.activeTab() != draft || draft.Section != 2 || !draft.Dirty || draft.URL != url || a.filterQuery != "Draft" || ps.sel != selection {
				t.Fatal("returning lost the selected request, draft or navigation state")
			}
			tt.Key(ui.Cmd, ui.KeyBackslash)
			if a.sidebarHidden || !hasExactLabel(tt, m.TreeTab) {
				t.Fatal("request shortcuts or sidebar did not return")
			}
			click(m.CaptureTab)
			if hasExactLabel(tt, m.TreeTab) || ctrl.pageScroll.Y != 100 || ctrl.listenPortText != "8088" ||
				ctrl.selectedExit() != capture.SOCKS5 || ctrl.upstreamText != "127.0.0.1:1080" ||
				ctrl.filterText != "target" || len(ctrl.snapshot.Records) != 60 {
				t.Fatal("narrow page lost its position, filters, records or parameters")
			}
			tt.SetSize(1440, 820)
			tt.Frame()
			filter, ok := tt.Find(m.FilterPlaceholder)
			// GR60 replaced the 356-DIP configuration column with a 304-DIP
			// history sidebar, so the result pane (and its filter) starts a
			// little further left but still fills the remaining viewport.
			if !ok || filter.X < 300 || filter.W < 700 || ctrl.recordsScroll.MaxY < 200 {
				t.Fatalf("records did not fill the remaining viewport: filter=%+v maxY=%g", filter, ctrl.recordsScroll.MaxY)
			}
			ctrl.recordsScroll.Y = 200
			tt.Frame()
			click(requests)
			click(m.CaptureTab)
			if ctrl.recordsScroll.Y != 200 {
				t.Fatal("wide records lost their own scroll position")
			}
		})
	}
}

func TestGR55RequestStripKeepsLocalScroll(t *testing.T) {
	a, ps, w := openGR53CaptureTestProject(t, "Scroll")
	a.sidebarHidden = true
	tabs := openRequestTabs(t, ps, "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight")
	tt := ui.NewTester(w.view(a), 640, 680)
	label := tabDisplayLabel(tabs[2])
	before, ok := tt.Find(label)
	if !ok || before.W <= 0 {
		t.Fatal("missing third tab")
	}
	tt.Scroll(before.X+before.W/2, before.Y+before.H/2, 72, 0)
	scrolled, ok := tt.Find(label)
	if !ok || scrolled.W <= 0 || scrolled.X >= before.X {
		t.Fatalf("strip did not move: before=%+v after=%+v", before, scrolled)
	}
	for range 2 {
		if err := tt.Click(a.gr53CaptureMsg().CaptureTab); err != nil {
			t.Fatal(err)
		}
		if hasExactLabel(tt, label) {
			t.Fatal("hidden request strip was rendered")
		}
		if err := tt.Click(a.msg().RequestsGroup); err != nil {
			t.Fatal(err)
		}
		after, ok := tt.Find(label)
		if !ok || after.X != scrolled.X || after.W != scrolled.W {
			t.Fatalf("request strip position changed: before=%+v after=%+v", scrolled, after)
		}
	}
}

func TestGR55HelperStatesAndActions(t *testing.T) {
	for _, m := range []*gr53CaptureMessages{&gr53CaptureMessagesEn, &gr53CaptureMessagesZh} {
		for _, tc := range []struct {
			state       capture.HelperState
			message     string
			action      capture.HelperAction
			ready       bool
			showInstall bool
		}{
			{capture.HelperUnsupported, m.HelperUnavailable, "", false, false},
			{capture.HelperLegacy, m.HelperLegacy, "", true, false},
			{capture.HelperUntrusted, m.HelperUntrusted, "", false, true},
			{capture.HelperMisplaced, m.HelperMisplaced, "", false, true},
			{capture.HelperMissing, m.HelperMissing, "", false, true},
			{capture.HelperLocalInstall, m.HelperLocalInstall, capture.HelperInstall, false, true},
			{capture.HelperLocalInactive, m.HelperLocalInactive, capture.HelperOpenSettings, false, true},
			{capture.HelperLocalPending, m.HelperLocalPending, "", false, true},
			{capture.HelperNotRegistered, m.HelperNotRegistered, capture.HelperInstall, false, true},
			{capture.HelperNeedsApproval, m.HelperNeedsApproval, capture.HelperOpenSettings, false, true},
			{capture.HelperEnabled, m.HelperEnabled, "", true, true},
			{capture.HelperUnavailable, m.HelperUnavailable, "", false, false},
		} {
			a := &App{capture: newGR53CaptureController()}
			ctrl := a.capture
			a.GR53OpenCapture()
			ctrl.modeIndex = 1
			h := &ctrl.helper
			_, req := h.begin(capture.HelperInspect)
			tt := ui.NewTester(func(c *ui.Context) {
				a.captureHelperPanel(c, uikit.PaletteFor(c.Theme()), m, ctrl)
			}, 324, 540)
			tt.Frame()
			if !tt.HasText(m.HelperChecking) || hasExactLabel(tt, m.InstallHelper) {
				t.Fatal("initial inspection must wait for platform support before showing Install")
			}
			h.finish(req, tc.state, nil)
			if h.ready() != tc.ready || !h.allows(capture.HelperInspect) ||
				h.allows(capture.HelperInstall) != (tc.action == capture.HelperInstall || tc.state == capture.HelperLocalInactive) ||
				h.allows(capture.HelperOpenSettings) != (tc.action == capture.HelperOpenSettings) {
				t.Fatalf("wrong action gates for %s", tc.state)
			}
			tt.Frame()
			approval := tc.action == capture.HelperOpenSettings
			if !tt.HasText(tc.message) || hasExactLabel(tt, m.InstallHelper) != tc.showInstall || !hasExactLabel(tt, m.RefreshHelper) ||
				tt.HasText(m.OpenSettings) != approval || tt.HasText(m.HelperSteps) != approval {
				t.Fatalf("wrong guidance for %s: %v", tc.state, tt.Texts())
			}
			if h.pending != nil || ctrl.session != nil || ctrl.displayState() != "" {
				t.Fatal("rendering the panel started an operation or a session")
			}
			h.err = errors.New("private-diagnostic")
			tt.Frame()
			if h.ready() || !tt.HasText(m.HelperFailed) || tt.HasText("private-diagnostic") {
				t.Fatal("failed action was accepted or leaked a diagnostic")
			}
		}
	}
}

func TestGR55HelperCancellationRejectsLateCompletions(t *testing.T) {
	for _, leave := range []string{"requests", "proxy", "window"} {
		t.Run(leave, func(t *testing.T) {
			a, _, w := openGR53CaptureTestProject(t, "Helper lifecycle")
			a.GR53OpenCapture()
			ctrl := a.capture
			ctrl.modeIndex = 1
			h := &ctrl.helper
			h.state = capture.HelperNotRegistered
			ctx, req := h.begin(capture.HelperInstall)
			if req == nil || h.message(a.gr53CaptureMsg()) != a.gr53CaptureMsg().HelperInstalling {
				t.Fatal("missing pending action")
			}
			for _, action := range []capture.HelperAction{capture.HelperInspect, capture.HelperInstall, capture.HelperOpenSettings} {
				if _, duplicate := h.begin(action); duplicate != nil {
					t.Fatal("accepted concurrent helper operations")
				}
			}
			switch leave {
			case "requests":
				a.GR53CaptureClose()
			case "proxy":
				a.GR53CaptureSetMode(capture.ModeProxy)
			case "window":
				w.Close()
			}
			if !errors.Is(ctx.Err(), context.Canceled) || h.pending != nil {
				t.Fatal("helper operation outlived its page or window")
			}
			h.finish(req, capture.HelperEnabled, nil)
			if h.ready() || h.state != "" {
				t.Fatal("stale approval after cancellation")
			}
			if leave != "requests" {
				return
			}
			_, fresh := h.begin(capture.HelperInspect)
			h.finish(req, capture.HelperEnabled, nil)
			if h.pending != fresh || h.ready() {
				t.Fatal("previous visit overwrote the new probe")
			}
			h.finish(fresh, capture.HelperNeedsApproval, nil)
			if !h.allows(capture.HelperOpenSettings) || h.ready() || ctrl.session != nil {
				t.Fatal("registration must wait for approval and explicit start")
			}
		})
	}
}

func TestGR55HelperOnlyInDarwinTUN(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "Helper visibility")
	defer w.Close()
	a.GR53OpenCapture()
	m := a.gr53CaptureMsg()
	tt := ui.NewTester(w.view(a), 1200, 820)
	if tt.HasText(m.HelperTitle) || hasExactLabel(tt, m.InstallHelper) {
		t.Fatal("proxy should not offer Helper installation")
	}
	// The Helper panel lives inside the unified Settings sheet's Capture category.
	w.do(func() {
		a.GR53CaptureSetMode(capture.ModeTUN)
		a.openCaptureSettings()
	})
	if runtime.GOOS == "darwin" {
		gr53CaptureWaitCond(t, w, "read-only inspection", func() bool {
			return a.capture.helper.pending == nil && a.capture.helper.state != ""
		})
	}
	tt.Frame()
	state := a.capture.helper.state
	wantInstall := runtime.GOOS == "darwin" && state != capture.HelperLegacy &&
		state != capture.HelperUnsupported && state != capture.HelperUnavailable
	if tt.HasText(m.HelperTitle) != (runtime.GOOS == "darwin") ||
		hasExactLabel(tt, m.InstallHelper) != wantInstall || a.capture.session != nil {
		t.Fatal("unexpected platform controls or automatic session start")
	}
	if runtime.GOOS == "windows" && !strings.Contains(m.ScopeTUNNotice, "UAC") {
		t.Fatal("missing Windows UAC guidance")
	}
}
