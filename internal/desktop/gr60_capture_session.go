package desktop

import (
	"fmt"
	"sync/atomic"
	"time"
	"weak"

	"gorequest/internal/capture"
)

// GR60 final-session freezing. A stopped live session loses its controller
// handle, so the packets, flow records, plaintext exchanges and frozen config
// needed by inspection, export, manual save and auto-save are copied once, on
// the UI thread, before the session is released.

const gr60FinalExchangeMax = 16

type gr60FinalCapture struct {
	packets    []capture.PacketRecord
	records    []capture.Record
	exchanges  map[uint64]*capture.HTTPExchange
	cfg        capture.Config
	hasCfg     bool
	generation uint64

	// canceled is set by Clear so an auto-save that has not reached the store
	// yet abandons the cleared session instead of resurrecting it.
	canceled atomic.Bool
	// autoSaveDispatched is written on the UI thread before the goroutine
	// starts, so a session is saved at most once.
	autoSaveDispatched bool
}

// finalizeSession copies the terminal session state. It is idempotent: the
// first finisher wins and later Done/stop callbacks reuse the same frozen copy.
func (c *gr53CaptureController) finalizeSession(snap capture.Snapshot) *gr60FinalCapture {
	if c == nil || c.session == nil {
		return c.final
	}
	if c.final != nil {
		return c.final
	}
	sess := c.session
	f := &gr60FinalCapture{
		packets:    sess.AllPackets(capture.PacketFilter{}),
		records:    make([]capture.Record, 0, len(snap.ActiveFlows)+len(snap.Records)),
		exchanges:  make(map[uint64]*capture.HTTPExchange),
		cfg:        c.frozenCfg,
		hasCfg:     c.hasFrozenCfg,
		generation: c.generation,
	}
	f.records = append(f.records, snap.ActiveFlows...)
	f.records = append(f.records, snap.Records...)

	// Freeze a bounded set of plaintext exchanges so the selected flow and
	// recent HTTP records stay readable after stop without unbounded memory.
	add := func(rec capture.Record) {
		if len(f.exchanges) >= gr60FinalExchangeMax || !rec.HasHTTP || rec.ID == 0 {
			return
		}
		if _, ok := f.exchanges[rec.ID]; ok {
			return
		}
		if ex := sess.HTTPExchange(rec.ID); ex != nil {
			f.exchanges[rec.ID] = ex
		}
	}
	if c.hasSelFlow && c.selFlow.ID != 0 {
		add(c.selFlow)
	}
	for _, rec := range f.records {
		add(rec)
	}
	c.final = f
	return f
}

// gr60AfterSessionFinished honors the auto-save preference exactly once for a
// non-empty live session. It is called after the controller already froze the
// final data, from the UI thread of the owning window (or from window teardown,
// where the save still runs but no UI callback fires).
func (a *App) gr60AfterSessionFinished(ctrl *gr53CaptureController, final *gr60FinalCapture) {
	if a == nil || ctrl == nil || final == nil || final.autoSaveDispatched {
		return
	}
	if len(final.packets) == 0 {
		return
	}
	if a.mgr == nil || a.mgr.cfg == nil || !a.mgr.cfg.captureAutoSaveHistory() {
		return
	}
	final.autoSaveDispatched = true
	a.gr60SaveFinalAsync(ctrl, final)
}

// gr60SaveFinalAsync writes the frozen final capture to local history off the
// UI thread. The caller has already decided that this session should be saved.
func (a *App) gr60SaveFinalAsync(ctrl *gr53CaptureController, final *gr60FinalCapture) {
	if a == nil || ctrl == nil || final == nil || len(final.packets) == 0 {
		return
	}
	mode := capture.ModeProxy
	scope := string(capture.ScopeSingleIPv4)
	if final.hasCfg {
		mode = final.cfg.Mode
		switch mode {
		case capture.ModeTUN:
			scope = string(final.cfg.EffectiveScope())
		case capture.ModePassive:
			scope = gr61PassiveHistoryScope
		}
	}
	records := append([]capture.Record(nil), final.records...)
	packets := append([]capture.PacketRecord(nil), final.packets...)
	name := gr59CaptureArchiveName(time.Now())
	storeFn := ctrl.historyStoreFn
	ownerKey, win := weak.Make(a), a.win
	m := a.gr53CaptureMsg()
	ctrl.autoSaving = true
	a.gr60GoCaptureWrite(func() {
		if final.canceled.Load() {
			gr60ClearAutoSaving(ownerKey, win, ctrl, final.generation)
			return
		}
		store, err := gr59OpenHistoryStore(storeFn)
		if err == nil && store == nil {
			err = capture.ErrHistoryUnavailable
		}
		var entry capture.HistoryEntry
		if err == nil && !final.canceled.Load() {
			entry, err = store.Save(name, mode, scope, "auto", records, packets)
			if err == nil && final.canceled.Load() {
				// Clear won the race after the write began: remove the entry so
				// the cleared capture does not reappear in history.
				_ = store.Delete(entry.ID)
			}
		}
		if win == nil || win.IsDestroyed() {
			return
		}
		win.Update(func() {
			owner := ownerKey.Value()
			if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
				return
			}
			c := owner.gr53Capture(false)
			if c == nil || c.destroyed || c != ctrl {
				return
			}
			if c.generation != final.generation {
				// A new session already owns the controller. The finished
				// archive is still valid, so refresh the history list, but
				// never touch the new session's status, error or busy flags.
				if owner.captureSelected() {
					owner.gr59CaptureReloadHistory()
				}
				return
			}
			c.autoSaving = false
			if final.canceled.Load() {
				return
			}
			if err != nil {
				c.historyErr = m.AutoSaveFailed
				owner.status = m.AutoSaveFailed
				owner.gr59FeedbackOnUI(m.AutoSaveFailed, "", "error")
				return
			}
			title := fmt.Sprintf(m.AutoSaveSuccessFmt, entry.PacketCount)
			owner.status = title
			owner.gr59FeedbackOnUI(title, "", "success")
			if owner.captureSelected() {
				owner.gr59CaptureReloadHistory()
			}
		})
	})
}

func gr60ClearAutoSaving(ownerKey weak.Pointer[App], win window, ctrl *gr53CaptureController, gen uint64) {
	if win == nil || win.IsDestroyed() {
		return
	}
	win.Update(func() {
		owner := ownerKey.Value()
		if owner == nil || owner.closed || owner.win != win || win.IsDestroyed() {
			return
		}
		if c := owner.gr53Capture(false); c != nil && c == ctrl && c.generation == gen {
			c.autoSaving = false
		}
	})
}
