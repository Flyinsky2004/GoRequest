package desktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// gr65InspectBodyBounds returns the horizontal center and visible vertical
// clip bounds of the wide docked detail body scroll container
// (gr62c-inspect-body-scroll). The title row sits above the scroll container
// and stays fixed; the panel bottom matches the results pane's inner bottom.
func gr65InspectBodyBounds(t *testing.T, tt *ui.Tester, winW, winH int, m *gr53CaptureMessages) (scrollX, bodyTop, bodyBottom float32) {
	t.Helper()
	const panelInset = float32(10 + 1) // Padding(10) + BorderWidth(1)
	resultsLeft := gr60CaptureHistorySidebarWidth + gr63WideHistoryDivider + gr63WideResultsPadding
	innerLeft := resultsLeft + panelInset
	innerRight := float32(winW) - gr63WideResultsPadding - panelInset
	scrollX = (innerLeft + innerRight) / 2
	bodyBottom = float32(winH) - gr63WideResultsPadding - panelInset

	targetIcon, ok := tt.Find(m.InspectCopyTarget)
	if !ok || targetIcon.W <= 0 || targetIcon.H <= 0 {
		t.Fatalf("inspect fixed target copy icon missing or clipped: rect=%+v ok=%v texts=%v", targetIcon, ok, tt.Texts())
	}
	headerBottom := targetIcon.Y + targetIcon.H
	for _, lbl := range []string{m.InspectCopyRecord, m.InspectOpenInRequests, m.InspectOpenLarge, m.InspectDockBelow, m.InspectClose} {
		if r, found := tt.Find(lbl); found && r.X >= resultsLeft && r.W > 0 && r.H > 0 && r.Y+r.H > headerBottom {
			headerBottom = r.Y + r.H
		}
	}
	bodyTop = headerBottom + 8 // panel Gap(8) between fixed title row and body scroll
	if bodyBottom <= bodyTop {
		t.Fatalf("invalid inspect body bounds at %dx%d: top=%.1f bottom=%.1f", winW, winH, bodyTop, bodyBottom)
	}
	return scrollX, bodyTop, bodyBottom
}

// gr65InspectScrollTo scrolls the wide docked detail panel until label is
// unclipped inside the active scroll viewport (with minH and vertical margin).
// When inPage is true, the top bound accounts for the visible tab bar sitting
// above gr59-inspect-page so elements clipped inside the inner scroll are
// scrolled in the right direction.
func gr65InspectScrollTo(t *testing.T, tt *ui.Tester, winW, winH int, m *gr53CaptureMessages, label string, minH, margin float32, inPage bool) ui.Rect {
	t.Helper()
	scrollX, bodyTop, bodyBottom := gr65InspectBodyBounds(t, tt, winW, winH, m)
	for step := 0; step < 32; step++ {
		top := bodyTop
		if inPage {
			if seg, ok := tt.Find(m.InspectTabHex); ok && seg.H > 0 {
				if pageTop := seg.Y + seg.H + 8; pageTop > top {
					top = pageTop
				}
			}
		}
		if bodyBottom-top <= minH+2*margin {
			t.Fatalf("inspect scroll viewport too short for %q (minH=%.1f margin=%.1f): top=%.1f bottom=%.1f",
				label, minH, margin, top, bodyBottom)
		}
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("inspect element %q not found; texts=%v", label, tt.Texts())
		}
		if r.W > 0 && r.H >= minH && r.Y >= top+margin && r.Y+r.H <= bodyBottom-margin {
			return r
		}
		dy := float32(48)
		if r.H > 0 {
			dy = 24
		}
		if r.Y < top+margin || (r.Y <= top+margin+1 && r.H < minH) {
			dy = -dy
		}
		scrollY := bodyTop + 12
		if inPage {
			scrollY = (top + bodyBottom) / 2
		}
		tt.Move(scrollX, scrollY)
		tt.Scroll(scrollX, scrollY, 0, dy)
		tt.Frame()
	}
	r, ok := tt.Find(label)
	t.Fatalf("inspect element %q not scrolled into view at %dx%d: rect=%+v ok=%v body=[%.1f, %.1f]",
		label, winW, winH, r, ok, bodyTop, bodyBottom)
	return ui.Rect{}
}

// gr65InspectWaitLocalIO waits for capture history reload, initial IP database
// load, and any dispatched history writes to finish before window close or
// temp directory cleanup.
func gr65InspectWaitLocalIO(t *testing.T, w *gr53CaptureTestWindow, a *App, ctrl *gr53CaptureController) {
	t.Helper()
	if w != nil && !w.IsDestroyed() && ctrl != nil {
		gr53CaptureWaitCond(t, w, "capture local history and geo idle", func() bool {
			return !ctrl.historyBusy && !ctrl.geo.loading
		})
	}
	if a != nil && a.mgr != nil {
		a.mgr.WaitCaptureWrites(5 * time.Second)
	}
}

// gr65InspectDrainLocalIO is the t.Cleanup-safe counterpart to
// gr65InspectWaitLocalIO: it reports timeouts with t.Errorf instead of
// t.Fatalf and exits cleanly if the window was already destroyed.
func gr65InspectDrainLocalIO(t *testing.T, w *gr53CaptureTestWindow, a *App, ctrl *gr53CaptureController) {
	t.Helper()
	if w != nil && !w.IsDestroyed() && ctrl != nil {
		var idle bool
		w.do(func() { idle = !ctrl.historyBusy && !ctrl.geo.loading })
		if !idle {
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
		drain:
			for !idle && !w.IsDestroyed() {
				select {
				case <-w.changed:
					if w.IsDestroyed() {
						break drain
					}
					w.do(func() { idle = !ctrl.historyBusy && !ctrl.geo.loading })
				case <-timer.C:
					t.Errorf("timed out draining capture local history and geo tasks")
					break drain
				}
			}
		}
	}
	if a != nil && a.mgr != nil {
		a.mgr.WaitCaptureWrites(5 * time.Second)
	}
}
