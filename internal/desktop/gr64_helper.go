package desktop

import (
	"errors"
	"runtime"

	"gorequest/internal/capture"
)

// captureSettingsActive reports whether the unified Settings sheet is
// currently showing the Capture category in this window.
func (a *App) captureSettingsActive() bool {
	return a != nil && a.showSettings && a.capture != nil && !a.capture.destroyed && a.capture.helper.settingsActive
}

// captureHelperSurfaceActive reports whether a Helper operation belongs to an
// active capture UI surface: either the Capture page or the open Capture
// settings category invoked from the Requests page.
func (a *App) captureHelperSurfaceActive() bool {
	return a.captureSelected() || a.captureSettingsActive()
}

// gr64EnterCaptureSettings initializes capture settings state once on entry to
// the Capture category without switching the main page or starting a session.
func (a *App) gr64EnterCaptureSettings() {
	if a == nil || a.closed {
		return
	}
	ctrl := a.gr53Capture(true)
	if ctrl == nil || ctrl.destroyed || ctrl.helper.settingsActive {
		return
	}
	ctrl.helper.settingsActive = true
	a.gr60EnsureGeoLoaded()
	mode := ctrl.selectedMode()
	if mode == capture.ModePassive && !ctrl.isFrozen() {
		ctrl.refreshPassiveInterfaces()
	}
	if mode == capture.ModeTUN || mode == capture.ModePassive {
		ctrl.helper.switchMode(mode)
		if !a.captureSelected() || (ctrl.helper.pending == nil && ctrl.helper.state == "" && ctrl.helper.err == nil) {
			a.manageCaptureHelper(capture.HelperInspect)
		}
	}
}

// gr64ExitCaptureSettings cleans up when leaving the Capture category or
// closing the unified Settings sheet. On the Requests page it cancels any
// in-flight Helper request so late results are discarded; on the Capture page
// it preserves completed Helper status so Start stays enabled while suppressing
// an unprompted reopen of a dismissed failure.
func (a *App) gr64ExitCaptureSettings() {
	if a == nil || a.capture == nil {
		return
	}
	ctrl := a.capture
	if !a.showSettings {
		ctrl.settingsOpen = false
	}
	if !ctrl.helper.settingsActive {
		return
	}
	ctrl.helper.settingsActive = false
	if !a.captureSelected() {
		ctrl.helper.leave()
		return
	}
	if ctrl.helper.pending != nil || (ctrl.helper.state != "" && !ctrl.helper.ready()) {
		ctrl.helper.prompted = true
	}
}

// gr64ShouldPromptForHelper reports whether a completed Helper inspection
// should open Capture settings once. Pending checks, proxy mode, non-darwin
// hosts, unsupported platforms, ready states, already-open Settings sheets and
// previously dismissed failures never trigger a redirect.
func gr64ShouldPromptForHelper(goos string, action capture.HelperAction, mode capture.Mode, h *captureHelper, settingsAlreadyOpen bool) bool {
	if goos != "darwin" || action != capture.HelperInspect || h == nil || settingsAlreadyOpen || h.prompted {
		return false
	}
	if mode != capture.ModeTUN && mode != capture.ModePassive {
		return false
	}
	if h.pending != nil || h.ready() {
		return false
	}
	if h.err == nil && (h.state == "" || h.state == capture.HelperUnsupported) {
		return false
	}
	return true
}

// gr64HandleHelperFinished runs on the UI thread only after the latest active
// Helper request completes for a valid window and active capture surface.
func (a *App) gr64HandleHelperFinished(action capture.HelperAction) {
	if a == nil || a.closed || a.capture == nil || a.capture.destroyed {
		return
	}
	ctrl := a.capture
	if ctrl.helper.ready() {
		ctrl.helper.prompted = false
		return
	}
	if gr64ShouldPromptForHelper(runtime.GOOS, action, ctrl.selectedMode(), &ctrl.helper, a.showSettings) {
		ctrl.helper.prompted = true
		a.openCaptureSettings()
	}
}

// gr64IsHelperStartError reports whether a capture start or session error
// clearly originates from the macOS privileged Helper rather than ordinary
// port, target, upstream, loop, interface, or unrelated runtime failures.
func gr64IsHelperStartError(goos string, mode capture.Mode, err error) bool {
	if goos != "darwin" || err == nil {
		return false
	}
	if mode != capture.ModeTUN && mode != capture.ModePassive {
		return false
	}
	return errors.Is(err, capture.ErrHelperTimeout) ||
		errors.Is(err, capture.ErrPermission) ||
		errors.Is(err, capture.ErrComponent)
}

// gr64AfterCaptureStart runs directly after clicking Start so a synchronous
// Helper failure opens Capture settings once, even on a repeat attempt with
// unchanged fields.
func (a *App) gr64AfterCaptureStart(ctrl *gr53CaptureController) {
	if a == nil || a.closed || ctrl == nil || ctrl.destroyed {
		return
	}
	if ctrl.startErr == nil {
		ctrl.helper.promptedStartErr = false
		return
	}
	if gr64IsHelperStartError(runtime.GOOS, ctrl.selectedMode(), ctrl.startErr) && !a.showSettings {
		ctrl.helper.promptedStartErr = true
		a.openCaptureSettings()
	}
}

// gr64ObserveHelperStartError handles Helper start errors initiated outside
// the Start button click (or arriving asynchronously when a session fails),
// prompting at most once per distinct failure so closing Settings never loops.
func (a *App) gr64ObserveHelperStartError(ctrl *gr53CaptureController) {
	if a == nil || a.closed || !a.captureSelected() || ctrl == nil || ctrl.destroyed {
		return
	}
	if ctrl.startErr == nil {
		ctrl.helper.promptedStartErr = false
	} else if !ctrl.helper.promptedStartErr {
		ctrl.helper.promptedStartErr = true
		if gr64IsHelperStartError(runtime.GOOS, ctrl.selectedMode(), ctrl.startErr) && !a.showSettings {
			a.openCaptureSettings()
			return
		}
	}
	if ctrl.session == nil && ctrl.snapshot.State == capture.Failed &&
		ctrl.snapshot.Error != nil && ctrl.generation > 0 &&
		ctrl.helper.promptedAsyncGen != ctrl.generation {
		ctrl.helper.promptedAsyncGen = ctrl.generation
		mode := ctrl.selectedMode()
		if ctrl.hasFrozenCfg && ctrl.frozenCfg.Mode != mode {
			return
		}
		if gr64IsHelperStartError(runtime.GOOS, mode, ctrl.snapshot.Error) && !a.showSettings {
			a.openCaptureSettings()
		}
	}
}
