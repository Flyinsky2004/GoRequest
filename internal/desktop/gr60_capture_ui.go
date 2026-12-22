package desktop

import (
	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

// GR60 capture workspace chrome: the unified Settings entry, the history
// sidebar, the auto-save preference row and the large flow-detail window. The
// page itself keeps the primary session actions pinned in its header.

const (
	gr60CaptureHistorySidebarWidth float32 = 304
	gr60InspectSheetWidth          float32 = 980
	gr60InspectSheetHeight         float32 = 760
)

// gr60RenderCaptureAutoSaveRow is the explicit opt-in for saving a stopped
// session to local history. The default stays off and the text states that
// captured traffic metadata can be sensitive.
func (a *App) gr60RenderCaptureAutoSaveRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages) {
	auto := a.mgr != nil && a.mgr.cfg != nil && a.mgr.cfg.captureAutoSaveHistory()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if uikit.ActionCursor(ui.Checkbox(c, &auto, m.AutoSaveLabel)).Changed() {
			if a.mgr != nil && a.mgr.cfg != nil {
				a.mgr.cfg.setCaptureAutoSaveHistory(auto)
			}
		}
		ui.Text(c, m.AutoSaveHint).FontSize(11).TextColor(p.Muted).Grow(1).MinWidth(0).
			SingleLine().Ellipsis("…").Tooltip(m.AutoSaveHint)
	})
}

func (a *App) gr60SettingsButton(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) ui.Element {
	sm := a.msg()
	b := uikit.ActionCursor(ui.Button(c, "")).FillWidth().Tooltip(sm.OpenSettingsTip)
	b.Children(func() {
		ui.Icon(c, iconSettings).FontSize(15).TextColor(p.Muted)
		ui.Text(c, sm.Settings).SingleLine().Grow(1)
	})
	if b.Clicked() && ctrl != nil {
		a.openCaptureSettings()
	}
	return b
}

// gr60RenderCaptureHistorySidebar is the fixed left column on wide windows:
// settings entry on top, then the live capture-history list. History loads
// when the page is entered and refreshes after new archives are stored.
func (a *App) gr60RenderCaptureHistorySidebar(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	ui.Column(c).Key("capture-history-sidebar").Width(gr60CaptureHistorySidebarWidth).Shrink(0).
		FillHeight().Background(p.Sidebar).Children(func() {
		ui.Column(c).Padding(12, 12, 10, 12).Children(func() {
			a.gr60SettingsButton(c, p, m, ctrl)
		})
		ui.Box(c).Height(1).Shrink(0).FillWidth().Background(p.Hairline)
		ui.Scroll(c).Key("capture-history-scroll").Grow(1).MinHeight(0).FillWidth().
			TrackScroll(&ctrl.historyScroll).Children(func() {
			ui.Column(c).FillWidth().Padding(12).Children(func() {
				a.gr59RenderCaptureHistoryPanel(c, p, m, ctrl)
			})
		})
	})
}

// gr60RenderCaptureNarrowPanel keeps settings and history reachable in the
// single-scroll compact layout. Primary session actions never move here.
func (a *App) gr60RenderCaptureNarrowPanel(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			sm := a.msg()
			b := uikit.ActionCursor(ui.Button(c, "")).Grow(1).Tooltip(sm.OpenSettingsTip)
			b.Children(func() {
				ui.Icon(c, iconSettings).FontSize(15).TextColor(p.Muted)
				ui.Text(c, sm.Settings).SingleLine().Grow(1)
			})
			if b.Clicked() && ctrl != nil {
				a.openCaptureSettings()
			}
			if uikit.ActionCursor(ui.Button(c, m.HistoryButton)).Clicked() {
				a.GR59CaptureToggleHistory()
			}
		})
		if ctrl != nil && ctrl.historyNarrowOpen {
			a.gr59RenderCaptureHistoryPanel(c, p, m, ctrl)
		}
	})
}

// gr60RenderCaptureInspectLayoutPref lets the user choose the remembered detail
// location from the settings sheet; the same switch also lives in the detail
// panel title.
func (a *App) gr60RenderCaptureInspectLayoutPref(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages) {
	a.gr64RenderCaptureInspectLayoutPref(c, p, m, false)
}

// gr60CaptureModals renders the capture page's window-level flow-detail sheet.
// Capture configuration now lives inside the unified Settings modal.
func (a *App) gr60CaptureModals(c *ui.Context, t *ui.Theme) {
	if a == nil || !a.captureSelected() {
		return
	}
	ctrl := a.gr53Capture(false)
	if ctrl == nil || ctrl.destroyed {
		return
	}
	a.gr60CaptureInspectModal(c, t, ctrl)
}

// gr60CaptureInspectModal hosts the same detail panel as the docked view but in
// a window-scaled sheet with genuinely larger packet, Hex and HTTP regions.
// Closing it keeps the selection; re-selecting the record reopens it in the
// preferred location. It is never re-opened implicitly on the next frame.
func (a *App) gr60CaptureInspectModal(c *ui.Context, t *ui.Theme, ctrl *gr53CaptureController) {
	if ctrl == nil || ctrl.destroyed || a.showSettings || ctrl.settingsOpen ||
		!ctrl.hasSelFlow || !ctrl.inspectModalOpen || !a.gr60InspectModalPref() {
		return
	}
	m := a.gr53CaptureMsg()
	p := uikit.PaletteFor(t)
	width, height := c.Size()
	panelW := min(gr60InspectSheetWidth, width-80)
	if panelW < 420 {
		panelW = max(width-40, 320)
	}
	panelH := min(gr60InspectSheetHeight, height-100)
	if panelH < 380 {
		panelH = max(height-70, 300)
	}
	ui.Modal(c, &ctrl.inspectModalOpen, func() {
		ui.Column(c).Width(panelW).Height(panelH).Children(func() {
			ui.Scroll(c).Key("capture-inspect-modal-scroll").Grow(1).MinHeight(0).FillWidth().Children(func() {
				a.gr59RenderCaptureInspect(c, p, m, ctrl, false, true)
			})
		})
	})
}
