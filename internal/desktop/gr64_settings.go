package desktop

import (
	"runtime"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

const (
	// Below this right-pane content width, multi-option capture controls stack
	// vertically so neither English nor Chinese labels are squeezed.
	gr64CaptureConfigNarrowWidth float32 = 420
	gr64InspectPrefNarrowWidth   float32 = 280
)

// openCaptureSettings opens the window's unified Settings sheet and requests a
// one-shot navigation to the Capture category. Subsequent frames leave rail
// selection under user control, so switching categories never snaps back.
func (a *App) openCaptureSettings() {
	if a == nil || a.closed {
		return
	}
	ctrl := a.gr53Capture(true)
	if ctrl == nil || ctrl.destroyed {
		return
	}
	if a.mgr != nil {
		a.mgr.update.gr65SettingsConsumeAbout(a.win)
	}
	// Match Escape in the detail sheet: retain the selected flow, packet
	// filter and layout preference, but don't reopen it when Settings closes.
	ctrl.inspectModalOpen = false
	ctrl.settingsOpen = true
	a.showSettings = true
}

// consumeCaptureSettingsTarget consumes the one-shot Capture navigation flag
// stored on ctrl.settingsOpen.
func (a *App) consumeCaptureSettingsTarget() bool {
	if a == nil || a.capture == nil || a.capture.destroyed || !a.capture.settingsOpen {
		return false
	}
	a.capture.settingsOpen = false
	return true
}

// renderProjectSettings renders the unified Settings modal for a project
// window, including the project-only Capture category and lifecycle cleanup
// when the modal closes.
func (a *App) renderProjectSettings(c *ui.Context, t *ui.Theme) {
	if a == nil || a.mgr == nil {
		return
	}
	if a.showSettings {
		ui.Modal(c, &a.showSettings, func() {
			settingsBodyForApp(c, t, a.mgr.cfg, a.mgr.workspacePrefs(), a.mgr.update, a.win, a, &a.showSettings, func(s string) { a.status = s })
		})
		// Settings can also open via About, or change the detail layout.
		// Neither action should queue a detail modal behind this sheet.
		if a.capture != nil {
			a.capture.inspectModalOpen = false
		}
	}
	if !a.showSettings {
		a.mgr.update.gr65SettingsConsumeAbout(a.win)
		a.settingsSelection = int(settingsCategoryAppearance)
		a.gr64ExitCaptureSettings()
	}
}

// renderCaptureSettingsContent renders the reusable capture settings sections
// inside the unified Settings sheet's Capture category. On darwin, when a
// Helper-requiring mode is not ready, the Helper status and recovery actions
// move to the top so they appear immediately without scrolling.
func (a *App) renderCaptureSettingsContent(c *ui.Context, p uikit.Palette, ctrl *gr53CaptureController, rightPaneW float32) {
	if a == nil || ctrl == nil || ctrl.destroyed {
		return
	}
	m := a.gr53CaptureMsg()
	narrow := rightPaneW < gr64CaptureConfigNarrowWidth
	needHelper := runtime.GOOS == "darwin" &&
		(ctrl.selectedMode() == capture.ModeTUN || ctrl.selectedMode() == capture.ModePassive)
	helperUnready := needHelper && !ctrl.helper.ready()
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, m.SettingsTitle).FontSize(12).FontWeight(600).TextColor(p.Muted).LetterSpacing(0.4)
		if helperUnready {
			a.captureHelperPanelForWidth(c, p, m, ctrl, narrow)
		}
		a.gr53RenderCaptureBanners(c, p, m, ctrl)
		a.gr64RenderCaptureConfigCard(c, p, m, ctrl, narrow)
		if needHelper && !helperUnready {
			a.captureHelperPanelForWidth(c, p, m, ctrl, narrow)
		}
		if runtime.GOOS == "windows" {
			uikit.NoticeBanner(c, p, uikit.NoticeWarning, m.WindowsTrustNotice)
		}
		a.gr53RenderCaptureScopeCard(c, p, m, ctrl)
		a.gr64RenderCaptureInspectLayoutPref(c, p, m, rightPaneW < gr64InspectPrefNarrowWidth)
		a.gr64RenderCaptureAutoSaveSetting(c, p, m)
		a.gr60RenderCaptureGeoSection(c, p, m, ctrl)
	})
}

// gr64CaptureSettingsAutoSaveLabel returns the accessible label for the
// auto-save checkbox inside Capture settings so screen readers and tests can
// target it unambiguously even when the capture page's own row is mounted
// behind the modal.
func gr64CaptureSettingsAutoSaveLabel(m *gr53CaptureMessages) string {
	return m.SettingsTitle + " · " + m.AutoSaveLabel
}

// gr64RenderCaptureAutoSaveSetting shows the auto-save preference inside
// Capture settings for every entry point (Requests and Capture alike),
// stacking the hint below the checkbox so narrow sheets do not clip it.
func (a *App) gr64RenderCaptureAutoSaveSetting(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages) {
	auto := a.mgr != nil && a.mgr.cfg != nil && a.mgr.cfg.captureAutoSaveHistory()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		cb := ui.Checkbox(c, &auto, m.AutoSaveLabel).Label(gr64CaptureSettingsAutoSaveLabel(m))
		if uikit.ActionCursor(cb).Changed() {
			if a.mgr != nil && a.mgr.cfg != nil {
				a.mgr.cfg.setCaptureAutoSaveHistory(auto)
			}
		}
		ui.Text(c, m.AutoSaveHint).FontSize(11).TextColor(p.Muted)
	})
}

// gr64RenderCaptureInspectLayoutPref renders the remembered flow-detail layout
// switch, stacking vertically when the settings pane is too narrow for two
// side-by-side segment labels.
func (a *App) gr64RenderCaptureInspectLayoutPref(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, narrow bool) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, m.InspectDefaultLabel).FontSize(12).FontWeight(600).TextColor(p.Text)
		idx := 0
		if a.gr60InspectModalPref() {
			idx = 1
		}
		if narrow {
			if gr64StackedChoices(c, p, &idx, []string{m.InspectDockLabel, m.InspectModalLabel}, false) {
				a.GR60CaptureSetInspectModal(idx == 1)
			}
			return
		}
		seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
			{Label: m.InspectDockLabel},
			{Label: m.InspectModalLabel},
		})
		seg.FillWidth()
		if changed {
			a.GR60CaptureSetInspectModal(idx == 1)
		}
	})
}

// gr64StackedChoices renders a single-column selectable option list used in
// narrow settings panes so labels never clip or crowd onto one row.
func gr64StackedChoices(c *ui.Context, p uikit.Palette, selected *int, labels []string, disabled bool) (changed bool) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for i, label := range labels {
			i := i
			active := i == *selected
			b := uikit.ActionCursor(ui.ButtonBase(c).FillWidth().Height(28).Radius(6).
				Padding(0, 10).AlignItems(ui.Center).Disabled(disabled)).Label(label)
			bg, fg, border := p.BG, p.Text, p.Hairline
			switch {
			case disabled && active:
				bg, fg, border = p.Hover, p.Muted, p.Hairline
			case disabled:
				bg, fg, border = p.Sidebar, p.Faint, p.Hairline
			case active:
				bg, fg, border = p.Accent, p.OnAccent, p.Accent
			case b.Pressed():
				bg = p.Press
			case b.Hovered():
				bg = p.Hover
			}
			b.Background(bg).BorderWidth(1).BorderColor(border)
			b.Children(func() {
				ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			})
			if b.Clicked() && !disabled && *selected != i {
				*selected = i
				changed = true
			}
		}
	})
	return changed
}

// gr64CaptureModeByLabel maps a localized mode label back to its capture.Mode.
func gr64CaptureModeByLabel(m *gr53CaptureMessages, label string) (capture.Mode, bool) {
	switch label {
	case m.ModeProxy:
		return capture.ModeProxy, true
	case m.ModeTUN:
		return capture.ModeTUN, true
	case m.ModePassive:
		return capture.ModePassive, true
	default:
		return "", false
	}
}

// gr64RenderHeaderModeSelect draws the compact native capture-mode drop-down
// beside the capture page title. It shares GR53CaptureSetMode with Settings,
// never writes modeIndex directly, never persists or auto-starts, and disables
// while a session is frozen.
func (a *App) gr64RenderHeaderModeSelect(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl == nil {
		return
	}
	frozen := ctrl.isFrozen()
	current := gr62cModeLabel(m, ctrl.selectedMode())
	options := []string{m.ModeProxy, m.ModeTUN, m.ModePassive}
	icons := uikit.IconMap(map[string]*ui.SVG{
		m.ModeProxy:   uikit.IconGlobe,
		m.ModeTUN:     uikit.IconShield,
		m.ModePassive: uikit.IconServer,
	})
	tip := m.ModeLabel
	if frozen {
		tip = m.ConfigFrozenHint
	}
	// Disable the wrapper too so Select sees IsDisabled() on the first frozen
	// frame before the chained Disabled call runs on the returned trigger.
	ui.Box(c).Shrink(0).Disabled(frozen).Children(func() {
		sel := uikit.ActionCursor(
			uikit.Select(c, &current, options, icons).
				Height(26).
				Padding(0, 8).
				Label(m.ModeLabel + " · " + current).
				Tooltip(tip).
				Disabled(frozen).
				Shrink(0),
		)
		if sel.Changed() && !frozen {
			if next, ok := gr64CaptureModeByLabel(m, current); ok {
				a.GR53CaptureSetMode(next)
			}
		}
	})
}

// gr64RenderPassiveMissingAction offers a direct route into Capture settings
// when passive mode is chosen without a selectable interface.
func (a *App) gr64RenderPassiveMissingAction(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	if ctrl == nil || ctrl.archive != nil || ctrl.selectedMode() != capture.ModePassive || ctrl.passiveReady() {
		return
	}
	if uikit.ActionCursor(ui.Button(c, m.SelectInterface).Height(26).Padding(0, 8)).Clicked() {
		a.openCaptureSettings()
	}
}
