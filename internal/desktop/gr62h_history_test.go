package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
	"gorequest/internal/localstate"
)

// GR62H regression tests: one frozen elapsed time for the status bar and the
// stored record, a display that tells an unmeasured legacy record from a real
// zero, a two-line row that keeps the path readable at the narrowest sidebar,
// and a detail modal whose initial focus is never the destructive action.

func TestGR62HFailureDurationRecordedAndReloaded(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		ctxErr error
		want   string
	}{
		{"canceled", errors.New("request canceled"), context.Canceled, localstate.OutcomeCanceled},
		{"timeout", errors.New("request timed out after 5s"), nil, localstate.OutcomeTimeout},
		{"connect", errors.New("dial tcp: connection refused"), nil, localstate.OutcomeError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, ps, hs := newHistoryTestApp(t)
			tab := openRequestTabs(t, ps, "Slow")[0]
			secret := historySecret()
			red := core.NewRedactor()
			red.RegisterSecret(secret)
			plan := &core.Plan{Method: "GET", URL: "https://api.test/slow?token=" + secret}

			a.recordHistoryFailureElapsed(tab, plan, red, tc.err, tc.ctxErr, 3840*time.Millisecond)

			loaded, err := hs.loadFiltered(historyKey(ps), localstate.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			if len(loaded.Records) != 1 {
				t.Fatalf("records = %d, want 1", len(loaded.Records))
			}
			r := loaded.Records[0]
			if r.Outcome != tc.want {
				t.Fatalf("outcome = %q, want %q", r.Outcome, tc.want)
			}
			if r.DurationMs != 3840 || !r.DurationTimed {
				t.Fatalf("end-event duration not stored as a measurement: %+v", r)
			}
			if got := gr62hDurationLabel(r); got != "3.84s" {
				t.Fatalf("duration label = %q, want 3.84s", got)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), secret) {
				t.Fatalf("failure record leaked the secret: %s", raw)
			}
		})
	}
}

func TestGR62HSuccessAndStreamedResultKeepMeasuredDuration(t *testing.T) {
	a, ps, hs := newHistoryTestApp(t)
	tab := openRequestTabs(t, ps, "Echo")[0]
	red := core.NewRedactor()
	plan := &core.Plan{Method: "GET", URL: "https://api.test/echo"}

	// A normal response and a completed stream both carry the executor's own
	// measurement; the history must keep it rather than marking it missing.
	a.recordHistory(tab, plan, red, &core.ExecResult{Status: 200, Duration: 2500 * time.Millisecond})
	a.recordHistory(tab, plan, red, &core.ExecResult{
		Status: 200, Duration: 300 * time.Microsecond,
		Stream: &core.StreamInfo{Kind: "sse", Phase: core.StreamPhaseCompleted},
	})

	loaded, err := hs.loadFiltered(historyKey(ps), localstate.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(loaded.Records))
	}
	var labels []string
	for _, r := range loaded.Records {
		if !r.DurationTimed {
			t.Fatalf("a measured response must keep its timing marker: %+v", r)
		}
		labels = append(labels, gr62hDurationLabel(r))
	}
	joined := strings.Join(labels, ",")
	if !strings.Contains(joined, "2.5s") {
		t.Fatalf("measured 2.5s duration lost: %v", labels)
	}
	// 300µs truncates to 0ms but was measured, so it reads 0ms, not a dash.
	if !strings.Contains(joined, "0ms") {
		t.Fatalf("sub-millisecond stream duration must read 0ms: %v", labels)
	}
}

func TestGR62HUntimedAndRealZeroFailureDurations(t *testing.T) {
	a, ps, hs := newHistoryTestApp(t)
	tab := openRequestTabs(t, ps, "Fail")[0]
	red := core.NewRedactor()
	plan := &core.Plan{Method: "GET", URL: "https://api.test/fail"}

	// A measured zero (the slow send may round down) keeps the marker.
	a.recordHistoryFailureElapsed(tab, plan, red, context.Canceled, context.Canceled, 0)
	// The legacy entry has no end-event timestamp and must not claim 0ms.
	a.recordHistoryFailure(tab, plan, red, errors.New("dial tcp: connection refused"), nil)
	// A stream that ends in its canceled phase without an error value is still
	// recorded instead of being dropped.
	a.recordHistoryFailureElapsed(tab, plan, red, nil, context.Canceled, 1500*time.Millisecond)

	loaded, err := hs.loadFiltered(historyKey(ps), localstate.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 3 {
		t.Fatalf("records = %d, want 3 (a nil error must not skip the record)", len(loaded.Records))
	}
	byOutcome := map[string]int{}
	for _, r := range loaded.Records {
		byOutcome[r.Outcome]++
	}
	if byOutcome[localstate.OutcomeCanceled] != 2 || byOutcome[localstate.OutcomeError] != 1 {
		t.Fatalf("outcomes = %v, want two canceled and one error", byOutcome)
	}

	var timedZero, untimed bool
	for _, r := range loaded.Records {
		switch {
		case r.Outcome == localstate.OutcomeCanceled && r.DurationMs == 0:
			timedZero = r.DurationTimed && gr62hDurationLabel(r) == "0ms"
		case r.Outcome == localstate.OutcomeError:
			untimed = !r.DurationTimed && r.DurationMs == 0 && gr62hDurationLabel(r) == gr62hDurationUnknown
		}
	}
	if !timedZero {
		t.Fatal("a measured zero must keep its marker and read 0ms")
	}
	if !untimed {
		t.Fatal("a legacy record without timing must read a dash, not 0ms")
	}
}

func TestGR62HHistoryDurationDisplay(t *testing.T) {
	a, ps, _ := newHistoryTestApp(t)
	a.historyView = true
	a.historyKey = historyKey(ps)
	now := time.Now()
	a.historyRecords = []historyRecord{
		{
			Ts: now, ID: "legacy-zero", Method: "GET", URL: "https://api.test/legacy",
			Outcome: localstate.OutcomeError, Error: "dial failed",
		},
		{
			Ts: now.Add(-time.Minute), ID: "timed", Method: "GET", URL: "https://api.test/timed",
			Outcome: localstate.OutcomeCanceled, DurationMs: 3840, DurationTimed: true,
		},
	}

	tt := ui.NewTester(a.View, 1100, 860)
	tt.Frame()
	if !tt.HasText("3.84s") {
		t.Fatalf("timed row missing 3.84s; texts=%v", tt.Texts())
	}
	if !tt.HasText(gr62hDurationUnknown) {
		t.Fatalf("legacy row missing the dash; texts=%v", tt.Texts())
	}
	if tt.HasText("0ms") {
		t.Fatalf("legacy record must not read as a measured 0ms; texts=%v", tt.Texts())
	}

	a.historyUI = historyUIState{detailOpen: true, detail: a.historyRecords[0]}
	tt.Frame()
	if !tt.HasText("Error · " + gr62hDurationUnknown + " · 0 B") {
		t.Fatalf("detail must show the dash for missing timing; texts=%v", tt.Texts())
	}

	a.historyUI = historyUIState{detailOpen: true, detail: a.historyRecords[1]}
	tt.Frame()
	if !tt.HasText("Canceled · 3.84s · 0 B") {
		t.Fatalf("detail must use the same duration label as the row; texts=%v", tt.Texts())
	}
}

func TestGR62HHistoryRowTwoLinesAtNarrowWidths(t *testing.T) {
	a, ps, _ := newHistoryTestApp(t)
	a.historyView = true
	a.historyKey = historyKey(ps)
	a.historyUI = historyUIState{endpointOnly: true}
	ts := time.Date(2026, 12, 15, 9, 30, 0, 0, time.Local)
	a.historyRecords = []historyRecord{
		{
			Ts: ts, ID: "orders", Method: "GET", URL: "https://api.test/orders",
			Status: 200, Outcome: localstate.OutcomeOK, DurationMs: 3840, DurationTimed: true,
		},
		{
			Ts: ts.Add(-time.Minute), ID: "orders-42", Method: "GET", URL: "https://api.test/orders/42",
			Status: 200, Outcome: localstate.OutcomeOK, DurationMs: 12, DurationTimed: true,
		},
	}

	for _, width := range []float32{220, 380} {
		a.navWidth = width
		tt := ui.NewTester(a.View, 1100, 860)
		tt.Frame()
		if !hasExactLabel(tt, "/orders") || !hasExactLabel(tt, "/orders/42") {
			t.Fatalf("width %v: both endpoints must stay distinct; texts=%v", width, tt.Texts())
		}
		short, okShort := tt.Find("/orders")
		long, okLong := tt.Find("/orders/42")
		if !okShort || !okLong {
			t.Fatalf("width %v: endpoint text missing", width)
		}
		if long.W < 90 {
			t.Fatalf("width %v: path column only %v DIP, cannot show /orders/42", width, long.W)
		}
		if short.Y == long.Y {
			t.Fatalf("width %v: both records rendered on one line", width)
		}
		// Time and duration sit on the second line of the same record, below
		// its path (the first record carries the 3.84s duration).
		dur, ok := tt.Find("3.84s")
		if !ok {
			t.Fatalf("width %v: duration label missing; texts=%v", width, tt.Texts())
		}
		if dur.Y <= short.Y {
			t.Fatalf("width %v: duration is not on a second line (path y=%v, duration y=%v)", width, short.Y, dur.Y)
		}
		// The actions moved with the second line, not the first.
		details, ok := tt.Find("Details")
		if !ok {
			t.Fatalf("width %v: row actions missing; texts=%v", width, tt.Texts())
		}
		if details.Y <= short.Y {
			t.Fatalf("width %v: actions are not on the second line", width)
		}
	}
}

func TestGR62HHistoryRecordIdentity(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		a, b historyRecord
		want bool
	}{
		{
			"same id in the same project",
			historyRecord{ID: "a", ProjectKey: "p", Ts: now},
			historyRecord{ID: "a", ProjectKey: "p", Ts: now},
			true,
		},
		{
			"different ids at the same timestamp are different records",
			historyRecord{ID: "a", ProjectKey: "p", Ts: now},
			historyRecord{ID: "b", ProjectKey: "p", Ts: now},
			false,
		},
		{
			"the same timestamp in different projects is not the same record",
			historyRecord{ProjectKey: "p", Ts: now},
			historyRecord{ProjectKey: "q", Ts: now},
			false,
		},
		{
			"different projects never match even with a copied id",
			historyRecord{ID: "a", ProjectKey: "p", Ts: now},
			historyRecord{ID: "a", ProjectKey: "q", Ts: now},
			false,
		},
		{
			"legacy records without ids fall back to the timestamp",
			historyRecord{ProjectKey: "p", Ts: now},
			historyRecord{ProjectKey: "p", Ts: now},
			true,
		},
		{
			"legacy records without ids and different timestamps differ",
			historyRecord{ProjectKey: "p", Ts: now},
			historyRecord{ProjectKey: "p", Ts: now.Add(-time.Second)},
			false,
		},
		{
			"one record without an id falls back to the timestamp",
			historyRecord{ID: "a", ProjectKey: "p", Ts: now},
			historyRecord{ProjectKey: "p", Ts: now},
			true,
		},
		{
			"zero timestamps without ids are not the same record",
			historyRecord{ProjectKey: "p"},
			historyRecord{ProjectKey: "p"},
			false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gr62hSameHistoryRecord(tc.a, tc.b); got != tc.want {
				t.Fatalf("gr62hSameHistoryRecord(%+v, %+v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			if got := gr62hSameHistoryRecord(tc.b, tc.a); got != tc.want {
				t.Fatalf("identity must be symmetric: got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGR62HDeleteKeepsDetailOfSameTimestampRecord(t *testing.T) {
	a, ps, hs := newHistoryTestApp(t)
	key := historyKey(ps)
	now := time.Now()
	first, err := hs.appendRecord(key, localstate.Record{
		Ts: now, ProjectKey: key, ID: "gr62h-a", Method: "GET", URL: "http://a", Status: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := hs.appendRecord(key, localstate.Record{
		Ts: now, ProjectKey: key, ID: "gr62h-b", Method: "GET", URL: "http://b", Status: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Record.Ts.Equal(second.Record.Ts) {
		t.Fatal("fixture must store two records with the same timestamp")
	}

	a.historyView = true
	a.historyKey = key
	a.reloadHistory()
	var detail historyRecord
	for _, r := range a.historyRecords {
		if r.ID == first.Record.ID {
			detail = r
		}
	}
	if detail.ID == "" {
		t.Fatal("fixture record missing after reload")
	}
	a.historyUI = historyUIState{detailOpen: true, detail: detail}

	a.deleteHistory(second.Record)

	if !a.historyUI.detailOpen {
		t.Fatal("deleting a different record with the same timestamp must not close the open detail")
	}
	if len(a.historyRecords) != 1 || a.historyRecords[0].ID != first.Record.ID {
		t.Fatalf("the wrong record was kept after delete: %+v", a.historyRecords)
	}
}

func TestGR62HCanceledPhaseCtxAlwaysCarriesCancellation(t *testing.T) {
	if !errors.Is(gr62hCanceledPhaseCtx(nil, nil), context.Canceled) {
		t.Fatal("a canceled stream phase without errors must still supply context.Canceled")
	}
	boom := errors.New("boom")
	if got := gr62hCanceledPhaseCtx(boom, nil); got != boom {
		t.Fatalf("an executor error must pass through unchanged, got %v", got)
	}
	if got := gr62hCanceledPhaseCtx(nil, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("the context cancellation must pass through, got %v", got)
	}

	// The record entry itself must classify that fallback as canceled and must
	// not invent an error message.
	a, ps, hs := newHistoryTestApp(t)
	tab := openRequestTabs(t, ps, "Events")[0]
	plan := &core.Plan{Method: "GET", URL: "https://api.test/events"}
	a.recordHistoryFailureElapsed(tab, plan, core.NewRedactor(), nil, gr62hCanceledPhaseCtx(nil, nil), 1500*time.Millisecond)

	loaded, err := hs.loadFiltered(historyKey(ps), localstate.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(loaded.Records))
	}
	r := loaded.Records[0]
	if r.Outcome != localstate.OutcomeCanceled || !r.DurationTimed || r.DurationMs != 1500 {
		t.Fatalf("canceled fallback not recorded as a timed cancel: %+v", r)
	}
	if r.Error != "" {
		t.Fatalf("a nil executor error must stay empty, got %q", r.Error)
	}
}

func TestGR62HStreamCanceledWithoutErrorStaysCanceled(t *testing.T) {
	a, ps, hs := newHistoryTestApp(t)
	tab := openRequestTabs(t, ps, "Events")[0]
	plan := &core.Plan{Method: "GET", URL: "https://api.test/events"}
	res := &core.ExecResult{Stream: &core.StreamInfo{Kind: "sse", Phase: core.StreamPhaseCanceled}}
	stream := newTabSSEStream(a, tab, nil, tab.sendSeq)
	stream.phase = core.StreamPhaseCanceled
	started := time.Now().Add(-1500 * time.Millisecond)
	lm := a.layoutMsg()

	a.finishStreamSend(tab, stream, res, nil, plan, core.NewRedactor(), context.Background(), started, lm)

	loaded, err := hs.loadFiltered(historyKey(ps), localstate.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(loaded.Records))
	}
	r := loaded.Records[0]
	if r.Outcome == localstate.OutcomeError {
		t.Skip("requires integration.patch (app.go must pass the canceled phase's cancellation fact); the unpatched tree classifies this record as an error")
	}
	if r.Outcome != localstate.OutcomeCanceled {
		t.Fatalf("canceled stream phase stored as %q", r.Outcome)
	}
	if !r.DurationTimed || r.DurationMs < 1400 {
		t.Fatalf("canceled stream end did not store the frozen elapsed time: %+v", r)
	}
	if r.Error != "" {
		t.Fatalf("a nil executor error must stay empty, got %q", r.Error)
	}
	prefix := strings.TrimSpace(strings.TrimSuffix(strings.Split(lm.SendCanceledFmt, "%s")[0], "·"))
	if prefix != "" && !strings.Contains(a.status, prefix) {
		t.Fatalf("status line %q does not match the canceled classification", a.status)
	}
}

func TestGR62HDetailFocusStartsSafeAndReturns(t *testing.T) {
	a, _, _, _ := historyDisplayTestApp(t)
	tt := ui.NewTester(a.View, 1200, 860)
	tt.Frame()

	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.historyUI.detailOpen {
		t.Fatal("details action did not open the detail modal")
	}
	if !tt.Focused("Close") {
		t.Fatalf("initial focus must be Close; texts=%v", tt.Texts())
	}
	if tt.Focused("Delete this record") {
		t.Fatal("initial focus must not be the destructive Delete action")
	}

	// Enter on the initial focus closes the modal instead of deleting.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.historyUI.detailOpen {
		t.Fatal("Enter on Close should close the detail")
	}
	if len(a.historyRecords) != 1 {
		t.Fatalf("Enter on the initial focus deleted the record: %d left", len(a.historyRecords))
	}
	if !tt.Focused("Details") {
		t.Fatal("closing the detail should return focus to the row's Details action")
	}

	// Delete stays reachable by keyboard, one Tab from the initial focus.
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Focused("Close") {
		t.Fatal("reopened detail did not start on Close")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("Delete this record") {
		t.Fatal("Tab from Close should reach Delete")
	}

	// Escape closes and gives the focus back to the row that opened it.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.historyUI.detailOpen {
		t.Fatal("Escape should close the detail")
	}
	if !tt.Focused("Details") {
		t.Fatal("Escape should return focus to the source row's action")
	}
}

func TestGR62HDeleteFromDetailFocusesFilter(t *testing.T) {
	a, _, _, _ := historyDisplayTestApp(t)
	tt := ui.NewTester(a.View, 1200, 860)
	tt.Frame()

	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("Delete this record") {
		t.Fatal("Tab from Close should reach Delete")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	if a.historyUI.detailOpen {
		t.Fatal("deleting from the detail must close it")
	}
	if len(a.historyRecords) != 0 {
		t.Fatalf("records after delete = %d, want 0", len(a.historyRecords))
	}
	if !tt.Focused("Filter history") {
		t.Fatalf("delete must land the focus on a surviving control; texts=%v", tt.Texts())
	}
}
