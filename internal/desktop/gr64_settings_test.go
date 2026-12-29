package desktop

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// gr64ScrollSettingsRightTo scrolls the unified Settings sheet's right pane
// until label lies comfortably inside the pane's visible clip.
func gr64ScrollSettingsRightTo(t *testing.T, tt *ui.Tester, width, height int, label string) ui.Rect {
	t.Helper()
	g := settingsGeometryFor(float32(width), float32(height))
	panelW := g.width + settingsModalChrome
	panelH := g.height + settingsModalChrome
	panelX := (float32(width) - panelW) / 2
	panelY := (float32(height) - panelH) / 2
	pad := float32(settingsModalChrome) / 2
	paneTop := panelY + pad + 34
	paneBottom := panelY + panelH - pad - 44
	scrollX := panelX + pad + g.leftW + 12 + (g.width-g.leftW-12)/2
	scrollY := panelY + panelH/2
	for step := 0; step < 24; step++ {
		if r, ok := tt.Find(label); ok && r.W > 0 && r.H >= 12 && r.Y >= paneTop && r.Y+r.H <= paneBottom {
			return r
		}
		tt.Move(scrollX, scrollY)
		tt.Scroll(scrollX, scrollY, 0, 80)
		tt.Frame()
	}
	r, ok := tt.Find(label)
	t.Fatalf("settings control %q not scrolled into view at %dx%d: rect=%+v ok=%v", label, width, height, r, ok)
	return ui.Rect{}
}

// gr64ProjectSettingsView keeps the same modal order as App.View.
func gr64ProjectSettingsView(a *App, w *gr53CaptureTestWindow) func(*ui.Context) {
	return func(c *ui.Context) {
		w.do(func() {
			th := c.Theme()
			if a.mgr != nil && a.mgr.cfg != nil {
				applyAppearance(c, a.mgr.cfg)
				th = c.Theme()
			}
			p := uikit.PaletteFor(th)
			if a.captureSelected() {
				a.captureWorkspace(c, p)
			} else {
				ui.Text(c, a.msg().RequestsGroup)
			}
			a.renderProjectSettings(c, th)
			a.gr60CaptureModals(c, th)
		})
	}
}

func TestGR64ProjectCategoriesWelcomeCompatibilityAndAboutRedirect(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		lang := lang
		t.Run(string(lang), func(t *testing.T) {
			installed := "0.0.1-dev"
			clock := fixedClock()
			m, u, _ := newUpdateTestManager(t, &fakeUpdateChecker{}, &fakeUpdateDownloader{}, clock.Now, &installed, func(string) error { return nil })
			m.cfg.cfg.Language = string(lang)
			m.newWindow = func(s windowSpec) window { return newGR53CaptureTestWindow(s.Title) }
			if err := m.openProject(writeProject(t, "GR64 Categories")); err != nil {
				t.Fatal(err)
			}
			a := m.workspaces[0]
			w := a.win.(*gr53CaptureTestWindow)

			// Welcome keeps the original seven categories without Capture.
			welcomeCats := settingsCategoriesFor(nil)
			if len(welcomeCats) != int(settingsCategoryCount) {
				t.Fatalf("welcome categories = %d, want %d", len(welcomeCats), settingsCategoryCount)
			}
			for _, cat := range welcomeCats {
				if cat == settingsCategoryCapture {
					t.Fatal("welcome window must not include project-only Capture category")
				}
			}

			// Project adds Capture right before About and keeps About last.
			projectCats := settingsCategoriesFor(a)
			projectTitles := settingsCategoryTitlesFor(lang, a)
			if len(projectCats) != int(settingsCategoryCount)+1 ||
				projectCats[len(projectCats)-2] != settingsCategoryCapture ||
				projectCats[len(projectCats)-1] != settingsCategoryAbout {
				t.Fatalf("unexpected project categories: %+v", projectCats)
			}
			if settingsCategoryIcon(settingsCategoryCapture) == nil {
				t.Fatal("Capture category icon is nil")
			}

			tt := ui.NewTester(gr64ProjectSettingsView(a, w), 1200, 820)
			w.do(func() { a.openCaptureSettings() })
			tt.Frame()
			tt.Frame()
			cm := a.gr53CaptureMsg()
			if !a.showSettings || a.capture.settingsOpen || !tt.HasText(cm.SettingsTitle) {
				t.Fatalf("openCaptureSettings did not land once on Capture: show=%v flag=%v texts=%v",
					a.showSettings, a.capture.settingsOpen, tt.Texts())
			}

			// All project rail items stay spaced at 34 DIP and fit inside 1200x820.
			rects := make([]ui.Rect, len(projectTitles))
			for i, title := range projectTitles {
				r, ok := tt.Find(title)
				if !ok || r.W <= 0 || r.H <= 0 {
					t.Fatalf("project category %q not laid out: %+v ok=%v", title, r, ok)
				}
				rects[i] = r
			}
			for i := 1; i < len(rects); i++ {
				pitch := rects[i].Y - rects[i-1].Y
				if pitch < 33.5 || pitch > 35.5 {
					t.Fatalf("project category pitch %q->%q = %g DIP, want 34",
						projectTitles[i-1], projectTitles[i], pitch)
				}
			}

			// User can freely switch away after the one-shot target is consumed.
			appearanceLabel := settingsCategoryTitle(lang, settingsCategoryAppearance)
			if err := tt.Click(appearanceLabel); err != nil {
				t.Fatalf("switch to Appearance: %v", err)
			}
			tt.Frame()
			tt.Frame()
			if tt.HasText(cm.ModeLabel) || !tt.HasText(a.msg().AppearanceLabel) {
				t.Fatalf("one-shot Capture target snapped back or failed to switch: texts=%v", tt.Texts())
			}

			// The last target wins in this window. Check every frame so an
			// unconsumed Capture request cannot take over on the next one.
			w.do(func() {
				a.openCaptureSettings()
				u.openSettings()
			})
			for frame := 1; frame <= 3; frame++ {
				tt.Frame()
				if u.aboutHost != nil || a.capture.settingsOpen || a.captureSettingsActive() ||
					!tt.HasText(aboutContactEmail) || !tt.HasText(updateMessagesFor(lang).CheckNow) || hasExactLabel(tt, cm.SettingsTitle) {
					t.Fatalf("frame %d lost About or retained a redirect: host=%v capture=%v texts=%v",
						frame, u.aboutHost, a.capture.settingsOpen, tt.Texts())
				}
			}
			if err := tt.Click(appearanceLabel); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText(a.msg().AppearanceSystem) || tt.HasText(aboutContactEmail) {
				t.Fatal("About redirect overrode the next rail selection")
			}

			// Reverse the order at narrow width, then redirect away from an
			// active Capture visit with a pending, simulated Helper check.
			tt.SetSize(540, 760)
			w.do(func() {
				u.openSettings()
				a.openCaptureSettings()
			})
			tt.Frame()
			tt.Frame()
			if u.aboutHost != nil || !a.captureSettingsActive() || !hasExactLabel(tt, cm.SettingsTitle) || tt.HasText(aboutContactEmail) {
				t.Fatal("later Capture action did not supersede About")
			}
			var ctx context.Context
			var req *captureHelperRequest
			w.do(func() {
				ctx, req = a.capture.helper.begin(capture.HelperInspect)
				if req == nil {
					t.Fatal("could not seed Helper check")
				}
				t.Cleanup(req.cancel)
				a.GR53CaptureSetMode(capture.ModeTUN)
				a.openCaptureSettings()
				u.openSettings()
				if ctx.Err() != nil {
					t.Fatal("Helper was already canceled before the redirect")
				}
			})
			tt.Frame()
			w.do(func() {
				h := &a.capture.helper
				if !errors.Is(ctx.Err(), context.Canceled) || h.pending != nil || h.settingsActive ||
					h.finish(req, capture.HelperMissing, nil) {
					t.Fatal("About redirect did not end the Requests page Helper visit")
				}
			})
			tt.Frame()
			if !tt.HasText(aboutContactEmail) || a.captureSelected() || a.capture.session != nil {
				t.Fatal("redirect changed workspace, started capture or failed to stay on About")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if a.showSettings || a.capture.settingsOpen || u.aboutHost != nil || a.settingsSelection != int(settingsCategoryAppearance) {
				t.Fatal("closing About left a pending redirect or selection")
			}

			// A project action must not consume the welcome window's request.
			m.showWelcome("")
			u.openSettings()
			w.do(func() {
				a.GR53CaptureSetMode(capture.ModeProxy)
				a.openCaptureSettings()
			})
			tt.Frame()
			if u.aboutHost != m.welcome.win || !a.captureSettingsActive() {
				t.Fatal("project consumed the welcome window's About request")
			}
			welcome := ui.NewTester(m.welcome.view, 720, 640)
			welcome.Frame()
			if u.aboutHost != nil || !welcome.HasText(aboutContactEmail) ||
				hasExactLabel(welcome, settingsCategoryTitle(lang, settingsCategoryCapture)) || hasExactLabel(welcome, cm.SettingsTitle) {
				t.Fatalf("unexpected welcome settings: %v", welcome.Texts())
			}
		})
	}
}

func TestGR64CaptureGearEntriesMutexDismissAndShortcutGuard(t *testing.T) {
	for _, tc := range []struct {
		lang  language
		width int
	}{
		{langEnglish, 1240}, {langEnglish, 540},
		{langSimplifiedChinese, 1240}, {langSimplifiedChinese, 540},
	} {
		t.Run(fmt.Sprintf("%s/w%d", tc.lang, tc.width), func(t *testing.T) {
			width := tc.width
			a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("GR64 Entry %d", width))
			a.mgr.cfg.cfg.Language = string(tc.lang)
			m := a.gr53CaptureMsg()
			sm := a.msg()
			a.mgr.cfg.setCaptureInspectModal(true)
			rec := capture.Record{ID: 1, Target: "api.example:80", Protocol: capture.HTTP, AppProto: capture.AppHTTP}
			var ctrl *gr53CaptureController
			w.do(func() {
				a.GR53OpenCapture()
				ctrl = a.gr53Capture(false)
				ctrl.snapshot.Records = []capture.Record{rec}
			})

			tt := ui.NewTester(gr64ProjectSettingsView(a, w), width, 760)
			openDetail := func() {
				t.Helper()
				if err := tt.Click(rec.Target); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if !ctrl.inspectModalOpen || !hasExactLabel(tt, m.InspectTitle) || a.showSettings || !a.gr62nModalBlocksSend() {
					t.Fatalf("flow click did not open a blocking detail modal: %v", tt.Texts())
				}
			}
			assertClosed := func() {
				t.Helper()
				for frame := 1; frame <= 2; frame++ {
					tt.Frame()
					if a.showSettings || ctrl.settingsOpen || ctrl.helper.settingsActive || ctrl.inspectModalOpen ||
						hasExactLabel(tt, m.InspectTitle) || hasExactLabel(tt, m.SettingsTitle) || a.gr62nModalBlocksSend() {
						t.Fatalf("frame %d retained a modal or send guard: %v", frame, tt.Texts())
					}
				}
			}
			tt.Frame()
			openDetail()
			// MyGo routes the pointer to the top modal, even when Find can
			// locate the gear behind it. Dismiss details before using the gear.
			tt.Key(0, ui.KeyEscape)
			assertClosed()

			// Both wide and narrow capture entries use the shared Settings label,
			// and Capture settings always show the auto-save preference just
			// like the Requests entry point.
			if err := tt.Click(sm.Settings); err != nil {
				t.Fatalf("click capture gear %q: %v", sm.Settings, err)
			}
			tt.Frame()
			tt.Frame()
			if !a.captureSettingsActive() || ctrl.settingsOpen || !hasExactLabel(tt, m.SettingsTitle) {
				t.Fatalf("unified settings did not open on Capture: show=%v flag=%v", a.showSettings, ctrl.settingsOpen)
			}
			if got := gr62cCountExactText(tt, m.AutoSaveLabel); got != 2 {
				t.Fatalf("expected AutoSaveLabel on both capture page and Settings modal, got %d", got)
			}
			autoSaveModalLabel := gr64CaptureSettingsAutoSaveLabel(m)
			gr64ScrollSettingsRightTo(t, tt, width, 760, autoSaveModalLabel)
			if err := tt.Click(autoSaveModalLabel); err != nil {
				t.Fatalf("toggle modal auto-save at width %d: %v", width, err)
			}
			tt.Frame()
			if !a.showSettings || !a.mgr.cfg.captureAutoSaveHistory() {
				t.Fatalf("modal auto-save toggle failed at width %d: show=%v auto=%v",
					width, a.showSettings, a.mgr.cfg.captureAutoSaveHistory())
			}
			// The settings layout preference also says "Flow details" in
			// English. Only the detail panel has the packet filter input.
			if ctrl.inspectModalOpen || hasExactLabel(tt, m.InspectSearchPlaceholder) {
				t.Fatalf("detail modal stayed visible behind unified settings: %v", tt.Texts())
			}
			if !a.gr62nModalBlocksSend() {
				t.Fatal("open unified settings must block window-level Cmd+Enter")
			}

			// Escape dismisses Settings cleanly.
			tt.Key(0, ui.KeyEscape)
			assertClosed()

			// A controller redirect (e.g. Helper recovery) can arrive while
			// details are open. It replaces the modal without losing its data.
			openDetail()
			if err := tt.Click(m.InspectSearchPlaceholder); err != nil {
				t.Fatal(err)
			}
			tt.Type("PSH")
			w.do(func() {
				if ctrl.packetQuery != "PSH" {
					t.Fatal("packet filter did not receive input before redirect")
				}
				a.openCaptureSettings()
				if ctrl.inspectModalOpen || !a.showSettings {
					t.Fatal("direct redirect left both modal flags set")
				}
			})
			tt.Frame()
			tt.Frame()
			if !a.captureSettingsActive() || ctrl.settingsOpen || !hasExactLabel(tt, m.SettingsTitle) ||
				ctrl.inspectModalOpen || hasExactLabel(tt, m.InspectSearchPlaceholder) || !a.gr62nModalBlocksSend() {
				t.Fatalf("direct redirect did not replace details with Settings: %v", tt.Texts())
			}

			// Outside click dismisses Settings cleanly.
			tt.ClickAt(2, 2)
			assertClosed()
			if !ctrl.hasSelFlow || !gr59SameFlow(ctrl.selFlow, rec) || ctrl.packetQuery != "PSH" || !a.gr60InspectModalPref() {
				t.Fatal("direct redirect lost the flow, packet filter or modal preference")
			}

			// Done dismisses Settings cleanly, and ctrl.settingsOpen alone no
			// longer blocks send once unified Settings is closed.
			w.do(func() { a.openCaptureSettings() })
			tt.Frame()
			if err := tt.Click(sm.Done); err != nil {
				t.Fatalf("click Done: %v", err)
			}
			assertClosed()
			w.do(func() { ctrl.settingsOpen = true })
			if a.gr62nModalBlocksSend() {
				t.Fatal("closed unified settings must not block send via one-shot ctrl.settingsOpen")
			}
			assertClosed()
		})
	}
}

func TestGR65SettingsBlocksSendUntilDismissed(t *testing.T) {
	// An empty draft makes dispatch observable without starting any network I/O.
	a, ps, _ := sendStatusApp(t, "Settings shortcut")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.View, 1200, 820)
	a.openCaptureSettings()
	tt.Frame()
	before := a.status
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if !a.captureSettingsActive() || a.status != before || ps.activeTab().Sending {
		t.Fatal("send shortcut escaped the Capture settings sheet")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click(a.msg().Settings); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.showSettings || a.captureSettingsActive() || !tt.HasText(a.msg().AppearanceSystem) {
		t.Fatal("ordinary Settings entry reused the previous Capture redirect")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click(a.msg().FilterPlaceholder); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if a.showSettings || a.status != a.gr62nMsg().DraftEmptyURL {
		t.Fatal("send shortcut did not reach the empty draft after dismissal")
	}
}

func TestGR64NarrowCaptureSettingsScrollAndDoneReachable(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		for _, tc := range []struct{ w, h int }{
			{540, 640},
			{420, 360},
		} {
			lang, tc := lang, tc
			t.Run(fmt.Sprintf("%s/%dx%d", lang, tc.w, tc.h), func(t *testing.T) {
				a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("GR64 Narrow %s %dx%d", lang, tc.w, tc.h))
				a.mgr.cfg.cfg.Language = string(lang)
				a.mgr.cfg.path = ""
				m := a.gr53CaptureMsg()
				sm := a.msg()
				w.do(func() { a.openCaptureSettings() })
				tt := ui.NewTester(gr64ProjectSettingsView(a, w), tc.w, tc.h)
				tt.Frame()
				tt.Frame()

				// Mode choices stack vertically on narrow panes instead of crowding one row.
				proxyRect, okProxy := tt.Find(m.ModeProxy)
				tunRect, okTUN := tt.Find(m.ModeTUN)
				passiveRect, okPassive := tt.Find(m.ModePassive)
				if !okProxy || !okTUN || !okPassive {
					t.Fatalf("missing mode options: proxy=%v tun=%v passive=%v texts=%v",
						okProxy, okTUN, okPassive, tt.Texts())
				}
				if !(proxyRect.Y+proxyRect.H <= tunRect.Y+0.5 && tunRect.Y+tunRect.H <= passiveRect.Y+0.5) {
					t.Fatalf("narrow mode options are not stacked vertically: proxy=%+v tun=%+v passive=%+v",
						proxyRect, tunRect, passiveRect)
				}

				done, ok := tt.Find(sm.Done)
				if !ok || done.W <= 0 || done.H <= 0 || done.Y < -0.5 || done.Y+done.H > float32(tc.h)+0.5 {
					t.Fatalf("Done unreachable in %dx%d: %+v ok=%v", tc.w, tc.h, done, ok)
				}
				assertNoHorizontalOverflow(t, tt, tc.w)
				if err := tt.Click(sm.Done); err != nil {
					t.Fatalf("Done not clickable: %v", err)
				}
				if a.showSettings {
					t.Fatal("Done did not close narrow Capture settings")
				}
			})
		}
	}
}

func TestGR64RequestsSettingsCaptureCategoryAndCleanup(t *testing.T) {
	a, _, w := openGR53CaptureTestProject(t, "GR64 Requests Settings")
	m := a.gr53CaptureMsg()
	tt := ui.NewTester(gr64ProjectSettingsView(a, w), 1200, 820)
	if a.captureSelected() {
		t.Fatal("precondition: expected Requests page")
	}

	// Open Settings -> Capture from the Requests page without changing page or
	// starting a capture session.
	w.do(func() { a.openCaptureSettings() })
	tt.Frame()
	tt.Frame()
	ctrl := a.gr53Capture(false)
	if ctrl == nil || !ctrl.helper.settingsActive || a.captureSelected() || ctrl.session != nil {
		t.Fatalf("unexpected Requests->Settings->Capture state: ctrl=%v active=%v capturePage=%v",
			ctrl != nil, ctrl != nil && ctrl.helper.settingsActive, a.captureSelected())
	}
	for _, want := range []string{m.SettingsTitle, m.ModeProxy, m.AutoSaveLabel, m.GeoTitle} {
		if !tt.HasText(want) {
			t.Fatalf("Requests Capture settings missing %q; texts=%v", want, tt.Texts())
		}
	}
	if got := gr62cCountExactText(tt, m.AutoSaveLabel); got != 1 {
		t.Fatalf("Requests Capture settings should show AutoSaveLabel once, got %d", got)
	}

	// Pre-seed a pending Helper check before entering passive mode so no real
	// platform Helper is ever invoked while testing lifecycle cancellation.
	var ctx context.Context
	var req *captureHelperRequest
	w.do(func() {
		ctx, req = ctrl.helper.begin(capture.HelperInspect)
		a.GR53CaptureSetMode(capture.ModePassive)
		ctrl.passiveIfaces = []capture.PassiveInterface{
			{Index: 11, Name: "en0", IPv4: []string{"192.0.2.5"}},
		}
		ctrl.passiveIfaceIndex = 11
	})
	defer req.cancel()
	tt.Frame()
	if !tt.HasText("en0 · 192.0.2.5") || a.captureSelected() || ctrl.session != nil {
		t.Fatalf("Requests passive config failed or navigated away: texts=%v", tt.Texts())
	}

	// Switching away to Appearance on Requests cancels the pending Helper check
	// and discards late completions.
	if err := tt.Click(settingsCategoryTitle(a.mgr.cfg.language(), settingsCategoryAppearance)); err != nil {
		t.Fatalf("switch to Appearance: %v", err)
	}
	tt.Frame()
	if !errors.Is(ctx.Err(), context.Canceled) || ctrl.helper.pending != nil || ctrl.helper.settingsActive {
		t.Fatalf("leaving Capture category did not cancel helper visit: err=%v pending=%v active=%v",
			ctx.Err(), ctrl.helper.pending != nil, ctrl.helper.settingsActive)
	}
	if ctrl.helper.finish(req, capture.HelperEnabled, nil) || ctrl.helper.ready() {
		t.Fatal("stale completion after leaving Capture settings was accepted")
	}

	// Closing Settings directly from Capture category also cleans up.
	w.do(func() {
		a.openCaptureSettings()
		ctx, req = ctrl.helper.begin(capture.HelperInspect)
	})
	defer req.cancel()
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.showSettings || !errors.Is(ctx.Err(), context.Canceled) || ctrl.helper.pending != nil || ctrl.helper.settingsActive {
		t.Fatalf("closing Requests Settings did not clean up helper visit: show=%v err=%v active=%v",
			a.showSettings, ctx.Err(), ctrl.helper.settingsActive)
	}
}

func TestGR64HeaderModeDropdownWidthsSwitchingFreezeAndMissingInterface(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		for _, width := range []int{540, 840, 1320} {
			lang, width := lang, width
			t.Run(fmt.Sprintf("%s/w%d", lang, width), func(t *testing.T) {
				a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("GR64 Header %s %d", lang, width))
				a.mgr.cfg.cfg.Language = string(lang)
				m := a.gr53CaptureMsg()
				a.GR53OpenCapture()
				ctrl := a.gr53Capture(false)
				tt := ui.NewTester(gr64ProjectSettingsView(a, w), width, 760)
				tt.Frame()

				for _, label := range []string{m.ModeProxy, m.Start, m.Stop, m.Clear, m.CopyDiagnostics} {
					r, ok := tt.Find(label)
					if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > float32(width)+0.5 {
						t.Fatalf("header control %q out of bounds at %d: %+v ok=%v", label, width, r, ok)
					}
				}

				// Pre-seed a pending request so switching to TUN/Passive never
				// invokes the real platform Helper.
				var req *captureHelperRequest
				w.do(func() {
					_, req = ctrl.helper.begin(capture.HelperInspect)
				})
				defer req.cancel()

				if err := tt.Click(m.ModeProxy); err != nil {
					t.Fatalf("open mode dropdown: %v", err)
				}
				tt.Frame()
				if err := tt.Click(m.ModePassive); err != nil {
					t.Fatalf("choose passive mode: %v", err)
				}
				tt.Frame()
				if ctrl.selectedMode() != capture.ModePassive || ctrl.session != nil {
					t.Fatalf("dropdown did not switch to passive without starting: mode=%s sess=%v",
						ctrl.selectedMode(), ctrl.session != nil)
				}

				// Unselected passive interface offers a direct path to Capture settings.
				w.do(func() {
					ctrl.passiveIfaces = nil
					ctrl.passiveIfaceIndex = 0
				})
				tt.Frame()
				r, ok := tt.Find(m.SelectInterface)
				if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > float32(width)+0.5 {
					t.Fatalf("missing-interface action out of bounds at %d: %+v ok=%v", width, r, ok)
				}
				if err := tt.Click(m.SelectInterface); err != nil {
					t.Fatalf("click missing-interface action: %v", err)
				}
				tt.Frame()
				tt.Frame()
				if !a.showSettings || !tt.HasText(m.PassiveInterfaceLabel) {
					t.Fatalf("Select interface did not open Capture settings: show=%v texts=%v",
						a.showSettings, tt.Texts())
				}
				tt.Key(0, ui.KeyEscape)
				tt.Frame()

				// Return to proxy and start a stub session to verify the dropdown freezes.
				w.do(func() {
					a.GR53CaptureSetMode(capture.ModeProxy)
					ctrl.refreshInterval = 20 * time.Millisecond
					ctrl.startFn = func(parent context.Context, cfg capture.Config) (gr53CaptureSession, error) {
						return newGR53CaptureTestStubSession(parent, cfg, capture.Snapshot{
							State:      capture.Running,
							ListenAddr: "127.0.0.1:8080",
						}), nil
					}
					a.GR53CaptureStart()
				})
				tt.Frame()
				if !ctrl.isFrozen() {
					t.Fatal("stub session did not freeze capture header")
				}
				if err := tt.Click(m.ModeProxy); err != nil {
					t.Fatalf("click disabled mode dropdown: %v", err)
				}
				tt.Frame()
				if tt.HasText(m.ModeTUN) || ctrl.selectedMode() != capture.ModeProxy {
					t.Fatalf("frozen mode dropdown opened or changed mode: mode=%s texts=%v",
						ctrl.selectedMode(), tt.Texts())
				}
				w.do(func() { a.GR53CaptureStop() })
				gr53CaptureWaitCond(t, w, "stopped header test session", func() bool { return ctrl.session == nil })
			})
		}
	}
}

func TestGR64HelperAutoOpenPoliciesAndStartErrors(t *testing.T) {
	// Pure decision matrix for async Helper inspection completions.
	for _, tc := range []struct {
		name     string
		goos     string
		action   capture.HelperAction
		mode     capture.Mode
		state    capture.HelperState
		err      error
		pending  bool
		open     bool
		prompted bool
		want     bool
	}{
		{"enabled ready", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperEnabled, nil, false, false, false, false},
		{"legacy ready", "darwin", capture.HelperInspect, capture.ModePassive, capture.HelperLegacy, nil, false, false, false, false},
		{"still checking", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperNeedsApproval, nil, true, false, false, false},
		{"proxy ignored", "darwin", capture.HelperInspect, capture.ModeProxy, capture.HelperNeedsApproval, nil, false, false, false, false},
		{"non-darwin ignored", "windows", capture.HelperInspect, capture.ModeTUN, capture.HelperNeedsApproval, nil, false, false, false, false},
		{"unsupported ignored", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperUnsupported, nil, false, false, false, false},
		{"already open ignored", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperNeedsApproval, nil, false, true, false, false},
		{"already prompted ignored", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperNeedsApproval, nil, false, false, true, false},
		{"install action ignored", "darwin", capture.HelperInstall, capture.ModeTUN, capture.HelperNeedsApproval, nil, false, false, false, false},
		{"needs approval prompts", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperNeedsApproval, nil, false, false, false, true},
		{"not registered prompts", "darwin", capture.HelperInspect, capture.ModePassive, capture.HelperNotRegistered, nil, false, false, false, true},
		{"untrusted prompts", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperUntrusted, nil, false, false, false, true},
		{"unavailable prompts", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperUnavailable, nil, false, false, false, true},
		{"error on enabled prompts", "darwin", capture.HelperInspect, capture.ModeTUN, capture.HelperEnabled, capture.ErrPermission, false, false, false, true},
	} {
		t.Run("inspect/"+tc.name, func(t *testing.T) {
			h := &captureHelper{state: tc.state, err: tc.err, prompted: tc.prompted}
			if tc.pending {
				h.pending = &captureHelperRequest{action: capture.HelperInspect, cancel: func() {}}
			}
			if got := gr64ShouldPromptForHelper(tc.goos, tc.action, tc.mode, h, tc.open); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}

	// Only explicit macOS Helper start errors in TUN/Passive mode trigger recovery.
	for _, tc := range []struct {
		name string
		goos string
		mode capture.Mode
		err  error
		want bool
	}{
		{"helper timeout", "darwin", capture.ModeTUN, capture.ErrHelperTimeout, true},
		{"permission passive", "darwin", capture.ModePassive, capture.ErrPermission, true},
		{"component wrapped", "darwin", capture.ModeTUN, fmt.Errorf("open: %w", capture.ErrComponent), true},
		{"non-darwin permission", "windows", capture.ModeTUN, capture.ErrPermission, false},
		{"proxy permission", "darwin", capture.ModeProxy, capture.ErrPermission, false},
		{"listen port error", "darwin", capture.ModeProxy, capture.ErrListen, false},
		{"invalid target", "darwin", capture.ModeTUN, capture.ErrTarget, false},
		{"invalid upstream", "darwin", capture.ModeTUN, capture.ErrUpstream, false},
		{"loop blocked", "darwin", capture.ModeTUN, capture.ErrLoop, false},
		{"invalid interface", "darwin", capture.ModePassive, capture.ErrInterface, false},
		{"device unavailable", "darwin", capture.ModePassive, capture.ErrDeviceUnavailable, false},
		{"route conflict", "darwin", capture.ModeTUN, capture.ErrConflict, false},
		{"canceled", "darwin", capture.ModeTUN, context.Canceled, false},
	} {
		t.Run("start/"+tc.name, func(t *testing.T) {
			if got := gr64IsHelperStartError(tc.goos, tc.mode, tc.err); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}

	if runtime.GOOS != "darwin" {
		return // The controller below uses the host OS, unlike the matrix above.
	}
	// End-to-end controller check: closing after an auto-prompt must not loop,
	// and a stale request never triggers a prompt.
	a, _, w := openGR53CaptureTestProject(t, "GR64 Helper Once")
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)
	w.do(func() {
		ctrl.modeIndex = 1
		_, stale := ctrl.helper.begin(capture.HelperInspect)
		_, current := ctrl.helper.begin(capture.HelperInspect)
		if current != nil {
			t.Fatal("accepted concurrent inspect")
		}
		ctrl.helper.leave()
		if ctrl.helper.finish(stale, capture.HelperNeedsApproval, nil) {
			t.Fatal("stale request completed after leave")
		}
		if a.showSettings {
			t.Fatal("stale failure opened Settings")
		}

		// Simulate an explicit non-ready completion for the current visit.
		_, active := ctrl.helper.begin(capture.HelperInspect)
		if !ctrl.helper.finish(active, capture.HelperNeedsApproval, nil) {
			t.Fatal("active request did not finish")
		}
		a.gr64HandleHelperFinished(capture.HelperInspect)
	})
	tt := ui.NewTester(gr64ProjectSettingsView(a, w), 1200, 820)
	tt.Frame()
	if !a.showSettings || ctrl.settingsOpen || !ctrl.helper.prompted {
		t.Fatalf("non-ready inspect did not open Capture settings once: show=%v flag=%v prompted=%v",
			a.showSettings, ctrl.settingsOpen, ctrl.helper.prompted)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	w.do(func() { a.gr64HandleHelperFinished(capture.HelperInspect) })
	tt.Frame()
	if a.showSettings {
		t.Fatal("dismissed Helper prompt reopened in a loop")
	}

	// Non-Helper start failure never opens Settings; Helper failure opens once.
	w.do(func() {
		ctrl.startErr = capture.ErrTarget
		a.gr64ObserveHelperStartError(ctrl)
	})
	if a.showSettings {
		t.Fatal("ordinary target error opened Capture settings")
	}
	w.do(func() {
		ctrl.startErr = nil
		a.gr64ObserveHelperStartError(ctrl)
		ctrl.startErr = capture.ErrHelperTimeout
		a.gr64ObserveHelperStartError(ctrl)
	})
	if !a.showSettings {
		t.Fatal("Helper timeout start error did not open Capture settings")
	}
	w.do(func() {
		a.showSettings = false
		a.gr64ObserveHelperStartError(ctrl)
	})
	if a.showSettings {
		t.Fatal("dismissed Helper start error reopened in a loop")
	}
	// Clicking Start again with a synchronous Helper error prompts once more.
	w.do(func() {
		a.gr64AfterCaptureStart(ctrl)
	})
	if !a.showSettings {
		t.Fatal("repeated Start click with Helper error did not open Capture settings")
	}
}

func TestGR64HelperMissingTopPlacementAndScrollReset(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Helper UI is darwin-only")
	}
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		for _, tc := range []struct{ w, h int }{
			{540, 640},
			{1200, 820},
		} {
			lang, tc := lang, tc
			t.Run(fmt.Sprintf("%s/%dx%d", lang, tc.w, tc.h), func(t *testing.T) {
				a, _, w := openGR53CaptureTestProject(t, fmt.Sprintf("GR64 HelperTop %s %dx%d", lang, tc.w, tc.h))
				a.mgr.cfg.cfg.Language = string(lang)
				a.GR53OpenCapture()
				ctrl := a.gr53Capture(false)
				m := a.gr53CaptureMsg()
				// Seed an explicit HelperMissing state so no real ManageHelper
				// call is issued when the Capture category mounts.
				w.do(func() {
					ctrl.modeIndex = 1
					ctrl.helper.visitMode = capture.ModeTUN
					ctrl.helper.state = capture.HelperMissing
					a.openCaptureSettings()
				})
				tt := ui.NewTester(gr64ProjectSettingsView(a, w), tc.w, tc.h)
				tt.Frame()
				tt.Frame()

				helperRect, okHelper := tt.Find(m.HelperTitle)
				reasonRect, okReason := tt.Find(m.HelperMissing)
				installRect, okInstall := tt.Find(m.InstallHelper)
				refreshRect, okRefresh := tt.Find(m.RefreshHelper)
				modeRect, okMode := tt.Find(m.ModeLabel)
				if !okHelper || !okReason || !okInstall || !okRefresh || !okMode {
					t.Fatalf("missing Helper/config nodes: helper=%v reason=%v install=%v refresh=%v mode=%v texts=%v",
						okHelper, okReason, okInstall, okRefresh, okMode, tt.Texts())
				}
				if helperRect.Y >= modeRect.Y {
					t.Fatalf("unready Helper panel must appear above config card: helper=%+v mode=%+v", helperRect, modeRect)
				}
				g := settingsGeometryFor(float32(tc.w), float32(tc.h))
				panelH := g.height + settingsModalChrome
				panelY := (float32(tc.h) - panelH) / 2
				pad := float32(settingsModalChrome) / 2
				paneBottom := panelY + panelH - pad - 44
				if helperRect.H <= 0 || reasonRect.H <= 0 || installRect.H <= 0 || refreshRect.H <= 0 ||
					refreshRect.Y+refreshRect.H > paneBottom+0.5 {
					t.Fatalf("HelperMissing details/actions not visible on first screen at %dx%d: helper=%+v reason=%+v install=%+v refresh=%+v paneBottom=%.1f",
						tc.w, tc.h, helperRect, reasonRect, installRect, refreshRect, paneBottom)
				}

				// Scrolling down hides the top Helper panel; a new auto-target
				// resets the right pane scroll back to the top.
				gr64ScrollSettingsRightTo(t, tt, tc.w, tc.h, gr64CaptureSettingsAutoSaveLabel(m))
				if afterScroll, ok := tt.Find(m.HelperTitle); ok && afterScroll.H >= helperRect.H {
					t.Fatalf("expected scrolling to move HelperTitle off the top: before=%+v after=%+v", helperRect, afterScroll)
				}
				w.do(func() { a.openCaptureSettings() })
				tt.Frame()
				tt.Frame()
				resetHelper, ok := tt.Find(m.HelperTitle)
				resetRefresh, okRef := tt.Find(m.RefreshHelper)
				if !ok || !okRef || resetHelper.Y != helperRect.Y || resetRefresh.Y != refreshRect.Y || resetRefresh.H <= 0 {
					t.Fatalf("auto-target did not reset right pane scroll to top: before=%+v/%+v after=%+v/%+v",
						helperRect, refreshRect, resetHelper, resetRefresh)
				}
			})
		}
	}
}

func TestGR64HelperModeSwitchResetsLifecycle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Helper prompts")
	}
	a, _, w := openGR53CaptureTestProject(t, "GR64 Helper ModeSwitch")
	a.GR53OpenCapture()
	ctrl := a.gr53Capture(false)

	w.do(func() {
		// Initial TUN inspection fails and opens Capture settings once.
		ctrl.modeIndex = 1
		ctrl.helper.visitMode = capture.ModeTUN
		_, tunReq := ctrl.helper.begin(capture.HelperInspect)
		if !ctrl.helper.finish(tunReq, capture.HelperMissing, nil) {
			t.Fatal("TUN inspect did not finish")
		}
		a.gr64HandleHelperFinished(capture.HelperInspect)
		if !a.showSettings || !ctrl.helper.prompted {
			t.Fatalf("TUN HelperMissing did not prompt once: show=%v prompted=%v", a.showSettings, ctrl.helper.prompted)
		}
		// User closes Settings; same-mode check stays suppressed.
		a.showSettings = false
		if ctrl.helper.switchMode(capture.ModeTUN) {
			t.Fatal("same-mode switchMode unexpectedly reset lifecycle")
		}
		if !ctrl.helper.prompted {
			t.Fatal("same-mode check cleared dismissed prompted flag")
		}
		a.gr64HandleHelperFinished(capture.HelperInspect)
		if a.showSettings {
			t.Fatal("dismissed TUN prompt reopened without switching mode")
		}

		// Explicit TUN -> Passive resets prompted/state and allows a fresh
		// inspection that can open Settings once for Passive.
		ctrl.helper.settingsActive = true
		ctrl.modeIndex = 2
		if !ctrl.helper.switchMode(capture.ModePassive) {
			t.Fatal("TUN -> Passive did not reset Helper lifecycle")
		}
		if ctrl.helper.prompted || ctrl.helper.state != "" || ctrl.helper.visitMode != capture.ModePassive || !ctrl.helper.settingsActive {
			t.Fatalf("unexpected Helper state after TUN -> Passive: %+v", ctrl.helper)
		}
		ctrl.helper.settingsActive = false
		passiveCtx, passiveReq := ctrl.helper.begin(capture.HelperInspect)
		if passiveReq == nil {
			t.Fatal("Passive inspect was blocked after mode switch")
		}
		if !ctrl.helper.finish(passiveReq, capture.HelperMissing, nil) {
			t.Fatal("Passive inspect did not finish")
		}
		a.gr64HandleHelperFinished(capture.HelperInspect)
		if !a.showSettings || !ctrl.helper.prompted {
			t.Fatalf("Passive HelperMissing after TUN switch did not prompt once: show=%v prompted=%v", a.showSettings, ctrl.helper.prompted)
		}
		a.showSettings = false

		// Explicit Passive -> TUN while a Passive check is pending cancels the
		// stale request, rejects its late completion, and lets TUN start fresh.
		passiveCtx, passiveReq = ctrl.helper.begin(capture.HelperInspect)
		ctrl.modeIndex = 1
		if !ctrl.helper.switchMode(capture.ModeTUN) {
			t.Fatal("Passive -> TUN did not reset Helper lifecycle")
		}
		if !errors.Is(passiveCtx.Err(), context.Canceled) || ctrl.helper.pending != nil {
			t.Fatalf("Passive -> TUN did not cancel pending request: err=%v pending=%v", passiveCtx.Err(), ctrl.helper.pending != nil)
		}
		if ctrl.helper.finish(passiveReq, capture.HelperEnabled, nil) || ctrl.helper.ready() {
			t.Fatal("stale Passive completion polluted the new TUN visit")
		}
		tunCtx, freshTUNReq := ctrl.helper.begin(capture.HelperInspect)
		if freshTUNReq == nil {
			t.Fatal("new TUN inspect was blocked by stale Passive request")
		}
		if !ctrl.helper.finish(freshTUNReq, capture.HelperMissing, nil) {
			t.Fatal("fresh TUN inspect did not finish")
		}
		a.gr64HandleHelperFinished(capture.HelperInspect)
		if !a.showSettings {
			t.Fatal("fresh TUN HelperMissing did not prompt once")
		}
		_ = tunCtx

		// Proxy switch still cancels and clears visitMode while preserving settingsActive.
		a.showSettings = true
		ctrl.helper.settingsActive = true
		tunCtx, freshTUNReq = ctrl.helper.begin(capture.HelperInspect)
		ctrl.modeIndex = 0
		if !ctrl.helper.switchMode(capture.ModeProxy) {
			t.Fatal("TUN -> Proxy did not reset Helper lifecycle")
		}
		if !errors.Is(tunCtx.Err(), context.Canceled) || ctrl.helper.pending != nil ||
			ctrl.helper.visitMode != "" || ctrl.helper.prompted || !ctrl.helper.settingsActive || !a.showSettings {
			t.Fatalf("TUN -> Proxy violated visit cleanup: err=%v visitMode=%q prompted=%v active=%v show=%v",
				tunCtx.Err(), ctrl.helper.visitMode, ctrl.helper.prompted, ctrl.helper.settingsActive, a.showSettings)
		}
		if ctrl.helper.finish(freshTUNReq, capture.HelperEnabled, nil) {
			t.Fatal("stale TUN completion accepted after Proxy switch")
		}
	})
}

func TestGR64HelperRedirectSurvivesDropdownDismissal(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Helper prompts")
	}
	a := &App{mgr: &Manager{cfg: newConfigStore("")}}
	ctrl := a.gr53Capture(true)
	a.pages.Push("/capture")
	m := a.gr53CaptureMsg()
	// A nil native window prevents dispatching real Helper requests.
	tt := ui.NewTester(func(c *ui.Context) {
		applyAppearance(c, a.mgr.cfg)
		a.captureWorkspace(c, uikit.PaletteFor(c.Theme()))
		a.settingsModal(c, c.Theme())
	}, 1100, 710)
	tt.Frame()
	for _, label := range []string{m.ModeProxy, m.ModeTUN} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	ctrl.helper.state = capture.HelperMissing
	a.gr64HandleHelperFinished(capture.HelperInspect)
	for frame := 0; frame < 4; frame++ {
		tt.Frame()
		if !a.captureSettingsActive() || !tt.HasText(m.HelperMissing) {
			t.Fatalf("frame %d lost Helper recovery after selecting TUN", frame)
		}
	}
}
