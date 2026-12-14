package desktop

import (
	"context"
	"time"
)

// GR62H keeps the history timing model and its display in one place: a failed
// send records the same frozen elapsed time the status bar shows, and both the
// row and the detail modal read one label helper that can tell "not captured"
// apart from a real (possibly sub-millisecond) zero.

// gr62hUntimedDuration marks the compatibility failure entry that has no
// end-event timestamp. It never reaches a persisted record: the elapsed time is
// clamped to zero and the timed marker stays false.
const gr62hUntimedDuration = time.Duration(-1)

// gr62hDurationLabel is the single duration label for the history row and the
// detail modal. A measured record shows its stored millisecond value, so a real
// zero (including a sub-millisecond send truncated to 0ms) reads 0ms. A legacy
// record without the marker keeps showing any nonzero duration it stored, and
// only a missing value reads as a dash.
func gr62hDurationLabel(r historyRecord) string {
	if r.DurationMs > 0 || r.DurationTimed {
		return formatDurationMs(float64(r.DurationMs))
	}
	return gr62hDurationUnknown
}

// gr62hActionOpacity shows the row's secondary actions only for a hovered row
// or one whose keyboard focus is inside the reserved action slot. The slot
// keeps its footprint either way, so rows never reflow and the actions stay in
// the Tab order; only their paint fades.
func gr62hActionOpacity(visible bool) float32 {
	if visible {
		return 1
	}
	return 0
}

// gr62hCanceledPhaseCtx returns the cancellation fact for a stream that ended
// in its canceled phase. The phase itself proves the send was canceled, so
// when the executor returned no error and the context reports no cancellation
// either, context.Canceled keeps the stored outcome aligned with the status
// line instead of recording a plain error. Otherwise ctxErr passes through
// unchanged.
func gr62hCanceledPhaseCtx(err, ctxErr error) error {
	if err == nil && ctxErr == nil {
		return context.Canceled
	}
	return ctxErr
}

// gr62hSameHistoryRecord reports whether two rows identify the same stored
// record. Records from different projects are never the same row. When both
// rows carry an id, the id alone decides: two different ids are two different
// sends even when they ended in the same millisecond. Only legacy records
// written before ids were stored fall back to the (nonzero) timestamp.
func gr62hSameHistoryRecord(a, b historyRecord) bool {
	if a.ProjectKey != "" && b.ProjectKey != "" && a.ProjectKey != b.ProjectKey {
		return false
	}
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	return !a.Ts.IsZero() && a.Ts.Equal(b.Ts)
}

// gr62hPruneHistoryDetail closes an open detail whose record left the current
// list (delete, retention cleanup or a scope change) and asks the filter box
// for the focus next frame, so focus is not left on a control that no longer
// exists. It runs after reloadHistory assigned the final records.
func (a *App) gr62hPruneHistoryDetail() {
	if !a.historyUI.detailOpen {
		return
	}
	for _, r := range a.historyRecords {
		if gr62hSameHistoryRecord(r, a.historyUI.detail) {
			return
		}
	}
	a.historyUI.detailOpen = false
	a.historyUI.gr62hFocusQuery = true
}
