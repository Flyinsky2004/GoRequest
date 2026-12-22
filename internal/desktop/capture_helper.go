package desktop

import (
	"context"
	"runtime"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// Only the UI thread reads and writes this state. A request pointer also
// identifies the visit, so a queued completion cannot update a later visit.
type captureHelper struct {
	state   capture.HelperState
	err     error
	pending *captureHelperRequest

	// GR64 UI-thread-only lifecycle state for the unified Settings sheet's
	// Capture category and one-shot Helper recovery prompts. visitMode tracks
	// which Helper-requiring mode owns the current check/prompt lifecycle so
	// switching TUN <-> Passive starts a fresh visit.
	visitMode        capture.Mode
	settingsActive   bool
	prompted         bool
	promptedStartErr bool
	promptedAsyncGen uint64
}

type captureHelperRequest struct {
	action capture.HelperAction
	cancel context.CancelFunc
}

func (h *captureHelper) leave() {
	active := h.settingsActive
	if h.pending != nil {
		h.pending.cancel()
	}
	*h = captureHelper{settingsActive: active}
}

// switchMode establishes a fresh Helper visit when the user explicitly moves
// between Helper-requiring modes (TUN <-> Passive) or leaves them for Proxy.
// It preserves settingsActive so the open Capture category stays active, and
// returns true when the previous visit was reset.
func (h *captureHelper) switchMode(mode capture.Mode) bool {
	if mode != capture.ModeTUN && mode != capture.ModePassive {
		h.leave()
		return true
	}
	if h.visitMode != "" && h.visitMode != mode {
		h.leave()
		h.visitMode = mode
		return true
	}
	h.visitMode = mode
	return false
}

func (h *captureHelper) allows(action capture.HelperAction) bool {
	if h.pending != nil {
		return false
	}
	switch action {
	case capture.HelperInspect:
		return true
	case capture.HelperInstall:
		return h.state == capture.HelperNotRegistered || h.state == capture.HelperLocalInstall || h.state == capture.HelperLocalInactive
	case capture.HelperOpenSettings:
		return h.state == capture.HelperNeedsApproval || h.state == capture.HelperLocalInactive
	default:
		return false
	}
}

func (h *captureHelper) begin(action capture.HelperAction) (context.Context, *captureHelperRequest) {
	if !h.allows(action) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	h.pending = &captureHelperRequest{action: action, cancel: cancel}
	h.err = nil
	return ctx, h.pending
}

func (h *captureHelper) finish(req *captureHelperRequest, state capture.HelperState, err error) bool {
	if req == nil || req != h.pending {
		return false
	}
	req.cancel()
	h.pending = nil
	h.state, h.err = state, err
	return true
}

// Check once per entry into the TUN page, never on a periodic repaint. Entering
// the capture page also refreshes the history sidebar and makes the one
// asynchronous attempt to load the installed IP database. When Capture settings
// are opened from the Requests page, helper checks and passive interface scans
// run without switching the main page or reloading the capture history sidebar.
func (a *App) capturePageChanged() {
	if a.captureSelected() || a.captureSettingsActive() {
		a.gr60EnsureGeoLoaded()
		if a.captureSelected() {
			a.gr59CaptureReloadHistory()
		}
		mode := a.capture.selectedMode()
		if mode == capture.ModePassive && !a.capture.isFrozen() {
			// Entering the passive draft re-scans selectable interfaces; a
			// frozen session keeps the interface it opened.
			a.capture.refreshPassiveInterfaces()
		}
		if mode == capture.ModeTUN || mode == capture.ModePassive {
			a.capture.helper.switchMode(mode)
			a.manageCaptureHelper(capture.HelperInspect)
		} else {
			// Leaving TUN/passive ends the helper visit even when the settings
			// sheet stays open. A late reply must not affect a later visit.
			a.capture.helper.leave()
		}
		return
	}
	if a.capture != nil {
		a.capture.helper.settingsActive = false
		a.capture.helper.leave()
		// Window-level capture sheets belong to the capture page; close them
		// on the way out so returning does not resurrect a stale dialog.
		a.capture.settingsOpen = false
		a.capture.inspectModalOpen = false
	}
}

func (a *App) manageCaptureHelper(action capture.HelperAction) {
	if runtime.GOOS != "darwin" || a.closed || !a.captureHelperSurfaceActive() || a.win == nil || a.win.IsDestroyed() {
		return
	}
	ctrl := a.capture
	mode := ctrl.selectedMode()
	if ctrl.destroyed || (mode != capture.ModeTUN && mode != capture.ModePassive) ||
		(ctrl.isFrozen() && action != capture.HelperInspect) {
		return
	}
	ctrl.helper.visitMode = mode
	ctx, req := ctrl.helper.begin(action)
	if req == nil {
		return
	}
	key, win := weak.Make(a), a.win
	go func() {
		state, err := capture.ManageHelper(ctx, action)
		if ctx.Err() == context.Canceled || win.IsDestroyed() {
			return
		}
		if ctx.Err() == context.DeadlineExceeded {
			state, err = capture.HelperUnavailable, context.DeadlineExceeded
		}
		win.Update(func() {
			owner := key.Value()
			if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() || !owner.captureHelperSurfaceActive() {
				return
			}
			if owner.capture.selectedMode() != mode {
				return
			}
			if !owner.capture.helper.finish(req, state, err) {
				return
			}
			owner.gr64HandleHelperFinished(action)
		})
	}()
}

func (h *captureHelper) ready() bool {
	return h.pending == nil && h.err == nil && (h.state == capture.HelperEnabled || h.state == capture.HelperLegacy)
}

func (h *captureHelper) message(m *gr53CaptureMessages) string {
	if h.pending != nil {
		switch h.pending.action {
		case capture.HelperInstall:
			return m.HelperInstalling
		case capture.HelperOpenSettings:
			return m.HelperOpening
		default:
			return m.HelperChecking
		}
	}
	switch h.state {
	case capture.HelperLegacy:
		return m.HelperLegacy
	case capture.HelperUntrusted:
		return m.HelperUntrusted
	case capture.HelperMisplaced:
		return m.HelperMisplaced
	case capture.HelperMissing:
		return m.HelperMissing
	case capture.HelperLocalInactive:
		return m.HelperLocalInactive
	case capture.HelperLocalInstall:
		return m.HelperLocalInstall
	case capture.HelperLocalPending:
		return m.HelperLocalPending
	case capture.HelperNotRegistered:
		return m.HelperNotRegistered
	case capture.HelperNeedsApproval:
		return m.HelperNeedsApproval
	case capture.HelperEnabled:
		if h.err == nil {
			return m.HelperEnabled
		}
	}
	return m.HelperUnavailable
}

func (a *App) captureHelperPanel(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	w, _ := c.Size()
	a.captureHelperPanelForWidth(c, p, m, ctrl, w < gr64CaptureConfigNarrowWidth)
}

func (a *App) captureHelperPanelForWidth(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController, narrow bool) {
	h := &ctrl.helper
	ui.Column(c).FillWidth().Gap(7).Padding(12).Background(p.Sidebar).Radius(8).Children(func() {
		ui.Text(c, m.HelperTitle).TextColor(p.Text).FontSize(13).FontWeight(600)
		ui.Text(c, h.message(m)).FontSize(12).TextColor(p.Text)
		if h.err != nil {
			uikit.HintText(c, p, uikit.NoticeDanger, m.HelperFailed)
		}
		button := func(label string, action capture.HelperAction) {
			disabled := !h.allows(action) || (ctrl.isFrozen() && action != capture.HelperInspect)
			btn := ui.Button(c, label)
			if narrow {
				btn.FillWidth()
			}
			b := uikit.ActionCursor(btn.Disabled(disabled))
			if b.Clicked() {
				a.manageCaptureHelper(action)
			}
		}
		actions := func() {
			// Wait for an in-app registration state before showing Install.
			// macOS 12 uses only the administrator-provisioned helper.
			switch h.state {
			case capture.HelperLocalInstall, capture.HelperLocalPending, capture.HelperLocalInactive, capture.HelperUntrusted, capture.HelperMisplaced, capture.HelperMissing,
				capture.HelperNotRegistered, capture.HelperNeedsApproval, capture.HelperEnabled:
				button(m.InstallHelper, capture.HelperInstall)
			}
			button(m.RefreshHelper, capture.HelperInspect)
		}
		if narrow {
			ui.Column(c).FillWidth().Gap(6).Children(actions)
		} else {
			ui.Row(c).Gap(6).Children(actions)
		}
		if h.state == capture.HelperNeedsApproval || h.state == capture.HelperLocalInactive {
			ui.Text(c, m.HelperSteps).FontSize(12).TextColor(p.Muted)
			button(m.OpenSettings, capture.HelperOpenSettings)
		}
	})
}
