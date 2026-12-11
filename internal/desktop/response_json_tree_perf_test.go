package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

var (
	benchRespRowsSink   []core.FlatJSONRow
	benchRespMatchSink  int
	benchRespCappedSink bool
)

// buildPerfJSONPayload matches internal/core/network_json_bench_test.go
// identically: 4,986 nodes (99.7% of core.MaxJSONTreeNodes = 5,000, untruncated).
func buildPerfJSONPayload(variant string) []byte {
	const itemCount = 311
	var b strings.Builder
	b.Grow(96 << 10)
	fmt.Fprintf(&b, `{"service":"orders-api","version":"2026.12","variant":%q,"meta":{"page":1,"pageSize":%d,"hasMore":false,"cursor":null},"items":[`, variant, itemCount)
	for i := 0; i < itemCount; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		status := "Pending"
		if i%2 == 0 {
			status = "Active"
		}
		verified := "false"
		if i%3 == 0 {
			verified = "true"
		}
		vip := "false"
		if i%7 == 0 {
			vip = "true"
		}
		note := "null"
		if i%25 == 0 {
			note = fmt.Sprintf(`"NeedleToken-%04d"`, i)
		}
		fmt.Fprintf(&b,
			`{"id":"%s-ord-%04d","status":%q,"amount":%d.%02d,"verified":%s,"note":%s,"tags":["alpha","tier-%d"],"customer":{"name":"Customer-%04d","region":"us-west-%d","email":"user%04d@example.test","flags":{"vip":%s,"riskScore":%d}}}`,
			variant, i, status, 100+i, i%100, verified, note, i%5, i, i%10, i, vip, (i*17)%100,
		)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func newPerfJSONExecResult(variant string) *core.ExecResult {
	body := buildPerfJSONPayload(variant)
	return &core.ExecResult{
		Status:   200,
		Proto:    "HTTP/1.1",
		Duration: 12 * time.Millisecond,
		Body:     body,
		Pretty:   string(body), // marks responseBodyIsJSON true without affecting ParseJSONTree(Body)
		BodySize: int64(len(body)),
	}
}

func newPerfJSONTreeTab(res *core.ExecResult, findOpen bool, query string) (*App, *Tab) {
	a := &App{}
	tab := &Tab{
		Resp:          res,
		respVersion:   1,
		RespRawIdx:    2, // Tree mode
		respFindOpen:  findOpen,
		respFindQuery: query,
	}
	return a, tab
}

// uncachedFlattenForTab mirrors the pre-cache response_view.go call sequence:
// ensureJSONTreeFor followed by an uncached core.FlattenJSONTree.
func uncachedFlattenForTab(a *App, tab *Tab) ([]core.FlatJSONRow, int, bool) {
	ts := a.ensureJSONTreeFor(tab)
	if ts == nil || ts.jsonTreeRoot == nil {
		return nil, 0, false
	}
	return core.FlattenJSONTree(ts.jsonTreeRoot, ts.collapsedPaths, tab.respFindQuery, core.MaxResponseSearchMatches)
}

func assertFlatJSONEqual(tb testing.TB, label string, gotRows []core.FlatJSONRow, gotMatches int, gotCapped bool, wantRows []core.FlatJSONRow, wantMatches int, wantCapped bool) {
	tb.Helper()
	if gotMatches != wantMatches || gotCapped != wantCapped || len(gotRows) != len(wantRows) {
		tb.Fatalf("%s: got (rows=%d matches=%d capped=%v), want (rows=%d matches=%d capped=%v)",
			label, len(gotRows), gotMatches, gotCapped, len(wantRows), wantMatches, wantCapped)
	}
	for i := range wantRows {
		g, w := gotRows[i], wantRows[i]
		if g.Expanded != w.Expanded || g.Matched != w.Matched || g.MatchIndex != w.MatchIndex {
			tb.Fatalf("%s: row[%d] state got=%+v want=%+v", label, i, g, w)
		}
		if (g.Node == nil) != (w.Node == nil) {
			tb.Fatalf("%s: row[%d] node nil mismatch", label, i)
		}
		if g.Node != nil && (g.Node.Path != w.Node.Path || g.Node.Key != w.Node.Key ||
			g.Node.Kind != w.Node.Kind || g.Node.Value != w.Node.Value ||
			g.Node.RawValue != w.Node.RawValue || g.Node.Depth != w.Node.Depth) {
			tb.Fatalf("%s: row[%d] node mismatch got=%+v want=%+v", label, i, g.Node, w.Node)
		}
	}
}

func BenchmarkResponseJSONTreeHotFrameFindAndTree(b *testing.B) {
	res := newPerfJSONExecResult("a")

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, true, "NeedleToken")
		rows, matches, capped := uncachedFlattenForTab(a, tab)
		if len(rows) != 28 || matches != 13 || capped {
			b.Fatalf("unexpected fixture output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, m, c := uncachedFlattenForTab(a, tab)
			r, _, _ := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, true, "NeedleToken")
		wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
		_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "HotFrameFindAndTree", gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, _, m, c := a.flattenedJSONTreeFor(tab)
			_, r, _, _ := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeHotTreeOnlyEmptyQuery(b *testing.B) {
	res := newPerfJSONExecResult("a")

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		rows, matches, capped := uncachedFlattenForTab(a, tab)
		if len(rows) != 4986 || matches != 0 || capped {
			b.Fatalf("unexpected fixture output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, m, c := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
		_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "HotTreeOnlyEmptyQuery", gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, r, m, c := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeHotTreeOnlyCollapsed(b *testing.B) {
	res := newPerfJSONExecResult("a")
	setupCollapsed := func(a *App, tab *Tab) {
		ts := a.ensureJSONTreeFor(tab)
		for i := 0; i < 311; i += 2 {
			ts.setJSONTreeCollapsed(fmt.Sprintf("$.items[%d]", i), true)
		}
	}

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		setupCollapsed(a, tab)
		rows, matches, capped := uncachedFlattenForTab(a, tab)
		if len(rows) != 2646 || matches != 0 || capped {
			b.Fatalf("unexpected fixture output: rows=%d matches=%d capped=%v", len(rows), matches, capped)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r, m, c := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		setupCollapsed(a, tab)
		wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
		_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "HotTreeOnlyCollapsed", gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_, r, m, c := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeQueryChangeFrame(b *testing.B) {
	res := newPerfJSONExecResult("a")
	queries := [2]string{"NeedleToken", "us-west-7"}

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, true, queries[0])
		rows0, m0, _ := uncachedFlattenForTab(a, tab)
		tab.respFindQuery = queries[1]
		rows1, m1, _ := uncachedFlattenForTab(a, tab)
		if len(rows0) != 28 || m0 != 13 || len(rows1) != 95 || m1 != 31 {
			b.Fatalf("unexpected query-change outputs: (%d,%d) vs (%d,%d)", len(rows0), m0, len(rows1), m1)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tab.respFindQuery = queries[i&1]
			_, m, c := uncachedFlattenForTab(a, tab)
			r, _, _ := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, true, queries[0])
		for _, q := range queries {
			tab.respFindQuery = q
			wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
			_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
			assertFlatJSONEqual(b, "QueryChange/"+q, gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tab.respFindQuery = queries[i&1]
			_, _, m, c := a.flattenedJSONTreeFor(tab)
			_, r, _, _ := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeCollapseToggleFrame(b *testing.B) {
	res := newPerfJSONExecResult("a")

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		ts := a.ensureJSONTreeFor(tab)
		rowsOpen, _, _ := uncachedFlattenForTab(a, tab)
		ts.setJSONTreeCollapsed("$.items[0]", true)
		rowsClosed, _, _ := uncachedFlattenForTab(a, tab)
		if len(rowsOpen) != 4986 || len(rowsClosed) != 4971 {
			b.Fatalf("unexpected toggle outputs: open=%d closed=%d", len(rowsOpen), len(rowsClosed))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ts.setJSONTreeCollapsed("$.items[0]", (i&1) == 0)
			r, m, c := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		ts := a.ensureJSONTreeFor(tab)
		for _, collapsed := range []bool{false, true} {
			ts.setJSONTreeCollapsed("$.items[0]", collapsed)
			wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
			_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
			assertFlatJSONEqual(b, fmt.Sprintf("CollapseToggle/%v", collapsed), gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ts.setJSONTreeCollapsed("$.items[0]", (i&1) == 0)
			_, r, m, c := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeCollapseAllExpandAllFrame(b *testing.B) {
	res := newPerfJSONExecResult("a")

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		ts := a.ensureJSONTreeFor(tab)
		ts.collapseAllJSONTree()
		rowsCollapsed, _, _ := uncachedFlattenForTab(a, tab)
		ts.expandAllJSONTree()
		rowsExpanded, _, _ := uncachedFlattenForTab(a, tab)
		if len(rowsCollapsed) != 6 || len(rowsExpanded) != 4986 {
			b.Fatalf("unexpected collapse/expand all outputs: collapsed=%d expanded=%d", len(rowsCollapsed), len(rowsExpanded))
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if (i & 1) == 0 {
				ts.collapseAllJSONTree()
			} else {
				ts.expandAllJSONTree()
			}
			r, m, c := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(res, false, "")
		ts := a.ensureJSONTreeFor(tab)
		ts.collapseAllJSONTree()
		wantC, wcM, wcCap := uncachedFlattenForTab(a, tab)
		_, gotC, gcM, gcCap := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "CollapseAll", gotC, gcM, gcCap, wantC, wcM, wcCap)
		ts.expandAllJSONTree()
		wantE, weM, weCap := uncachedFlattenForTab(a, tab)
		_, gotE, geM, geCap := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "ExpandAll", gotE, geM, geCap, wantE, weM, weCap)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if (i & 1) == 0 {
				ts.collapseAllJSONTree()
			} else {
				ts.expandAllJSONTree()
			}
			_, r, m, c := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeColdResponseReplaceFrame(b *testing.B) {
	resps := [2]*core.ExecResult{
		newPerfJSONExecResult("a"),
		newPerfJSONExecResult("b"),
	}

	b.Run("Uncached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(resps[0], false, "")
		rows, _, _ := uncachedFlattenForTab(a, tab)
		if len(rows) != 4986 {
			b.Fatalf("unexpected cold output: rows=%d", len(rows))
		}
		b.SetBytes(int64(len(resps[0].Body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tab.Resp = resps[i&1]
			tab.respVersion++
			r, m, c := uncachedFlattenForTab(a, tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})

	b.Run("Cached", func(b *testing.B) {
		a, tab := newPerfJSONTreeTab(resps[0], false, "")
		wantRows, wantMatches, wantCapped := uncachedFlattenForTab(a, tab)
		_, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
		assertFlatJSONEqual(b, "ColdResponseReplace", gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		b.SetBytes(int64(len(resps[0].Body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tab.Resp = resps[i&1]
			tab.respVersion++
			_, r, m, c := a.flattenedJSONTreeFor(tab)
			benchRespRowsSink = r
			benchRespMatchSink = m
			benchRespCappedSink = c
		}
	})
}

func BenchmarkResponseJSONTreeUIFrameFindActive(b *testing.B) {
	a, tab := newPerfJSONTreeTab(newPerfJSONExecResult("a"), true, "NeedleToken")
	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 1200, 820)
	// Warm initial frame (tree parsed, cache populated, layout settled).
	tt.Frame()
	if !tt.HasText("1 / 13") || !tt.HasText("$.items[0].note") {
		b.Fatalf("UI frame did not render expected filtered JSON tree")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

// TestResponseJSONTreeCacheEquivalenceAndInvalidation verifies exact output
// equivalence against core.FlattenJSONTree and exact cache invalidation across
// response replacement/respVersion, queries (empty, whitespace, case, clear),
// duplicate object keys, Expand/Collapse All, single-node collapse, invalid
// JSON fallback, nil/reset cleanup, and multi-tab isolation.
func TestResponseJSONTreeCacheEquivalenceAndInvalidation(t *testing.T) {
	rawA := []byte(`{"dup":{"x":"Needle-One","inner":[1,true,null]},"dup":{"y":"Other","z":"needle-two"},"plain":"alpha"}`)
	resA := &core.ExecResult{Status: 200, Body: rawA, Pretty: string(rawA), BodySize: int64(len(rawA))}
	rawB := []byte(`{"replaced":{"item":"BetaValue"}}`)
	resB := &core.ExecResult{Status: 200, Body: rawB, Pretty: string(rawB), BodySize: int64(len(rawB))}

	a, tab := newPerfJSONTreeTab(resA, true, "")
	checkSync := func(label string) (*tabNetworkState, []core.FlatJSONRow, int, bool) {
		t.Helper()
		ts, gotRows, gotMatches, gotCapped := a.flattenedJSONTreeFor(tab)
		wantRows, wantMatches, wantCapped := core.FlattenJSONTree(ts.jsonTreeRoot, ts.collapsedPaths, tab.respFindQuery, core.MaxResponseSearchMatches)
		assertFlatJSONEqual(t, label, gotRows, gotMatches, gotCapped, wantRows, wantMatches, wantCapped)
		return ts, gotRows, gotMatches, gotCapped
	}

	// 1. Initial empty query, whitespace-only query, mixed-case query, and clear.
	ts, rowsEmpty, mEmpty, _ := checkSync("empty")
	if len(rowsEmpty) == 0 || mEmpty != 0 {
		t.Fatalf("empty query: rows=%d matches=%d", len(rowsEmpty), mEmpty)
	}
	tab.respFindQuery = "   \t\n  "
	checkSync("whitespace-only")

	tab.respFindQuery = "NEEDLE"
	_, rowsNeedle, mNeedle, _ := checkSync("upper-query")
	if mNeedle != 2 {
		t.Fatalf("expected 2 matches for NEEDLE across duplicate keys, got %d", mNeedle)
	}
	tab.respFindQuery = " needle "
	_, rowsNeedleTrim, mNeedleTrim, _ := checkSync("trimmed-lower-query")
	if mNeedleTrim != 2 || len(rowsNeedleTrim) != len(rowsNeedle) {
		t.Fatalf("normalized query mismatch: got (%d,%d) want (%d,%d)", len(rowsNeedleTrim), mNeedleTrim, len(rowsNeedle), mNeedle)
	}

	// 2. Collapse All, single toggle, search auto-expand, and clear restoring collapse.
	tab.respFindQuery = ""
	ts.collapseAllJSONTree()
	_, rowsCollapsedAll, _, _ := checkSync("collapse-all")
	if len(rowsCollapsedAll) >= len(rowsEmpty) {
		t.Fatalf("collapse all did not reduce visible rows: %d >= %d", len(rowsCollapsedAll), len(rowsEmpty))
	}
	tab.respFindQuery = "Needle-One"
	_, rowsAutoExpand, mAuto, _ := checkSync("search-over-collapsed")
	if mAuto != 1 || len(rowsAutoExpand) == 0 {
		t.Fatalf("search over collapsed tree failed: rows=%d matches=%d", len(rowsAutoExpand), mAuto)
	}
	tab.respFindQuery = ""
	_, rowsRestoredCollapsed, _, _ := checkSync("clear-restores-collapsed")
	if len(rowsRestoredCollapsed) != len(rowsCollapsedAll) {
		t.Fatalf("clearing query did not restore collapsed rows: got %d want %d", len(rowsRestoredCollapsed), len(rowsCollapsedAll))
	}

	ts.expandAllJSONTree()
	_, rowsExpandedAll, _, _ := checkSync("expand-all")
	if len(rowsExpandedAll) != len(rowsEmpty) {
		t.Fatalf("expand all rows = %d, want %d", len(rowsExpandedAll), len(rowsEmpty))
	}
	ts.setJSONTreeCollapsed("$.dup", true)
	_, rowsSingleCollapsed, _, _ := checkSync("single-collapse")
	if len(rowsSingleCollapsed) >= len(rowsExpandedAll) {
		t.Fatalf("single collapse did not hide children: %d >= %d", len(rowsSingleCollapsed), len(rowsExpandedAll))
	}
	ts.setJSONTreeCollapsed("$.dup", false)
	_, rowsSingleReexpanded, _, _ := checkSync("single-reexpand")
	if len(rowsSingleReexpanded) != len(rowsExpandedAll) {
		t.Fatalf("single re-expand rows = %d, want %d", len(rowsSingleReexpanded), len(rowsExpandedAll))
	}

	// 3. Response replacement WITHOUT incrementing respVersion must still invalidate.
	tab.Resp = resB
	_, rowsB, _, _ := checkSync("replace-same-version")
	if len(rowsB) != 3 || rowsB[2].Node.Path != "$.replaced.item" {
		t.Fatalf("response replacement with same respVersion returned stale tree: %+v", rowsB)
	}

	// 4. In-place body mutation WITH incremented respVersion must invalidate.
	resB.Body = []byte(`{"updated":123}`)
	resB.Pretty = string(resB.Body)
	resB.BodySize = int64(len(resB.Body))
	tab.respVersion++
	_, rowsUpdated, _, _ := checkSync("mutate-bump-version")
	if len(rowsUpdated) != 2 || rowsUpdated[1].Node.Path != "$.updated" {
		t.Fatalf("respVersion bump returned stale tree: %+v", rowsUpdated)
	}

	// 5. Invalid JSON fallback preserves nil root and error without panicking.
	tab.Resp = &core.ExecResult{Status: 200, Body: []byte(`{"broken":`), Pretty: `{"broken":`, BodySize: 10}
	tab.respVersion++
	tsErr, rowsErr, mErr, capErr := a.flattenedJSONTreeFor(tab)
	if tsErr.jsonTreeRoot != nil || tsErr.jsonTreeErr == "" || rowsErr != nil || mErr != 0 || capErr {
		t.Fatalf("invalid JSON state unexpected: root=%v err=%q rows=%v matches=%d capped=%v",
			tsErr.jsonTreeRoot, tsErr.jsonTreeErr, rowsErr, mErr, capErr)
	}

	// 6. Nil response / reset clears cached tree and flattened rows (no retained nodes).
	tab.Resp = resA
	tab.respVersion++
	tsBeforeNil, _, _, _ := checkSync("restore-before-nil")
	if tsBeforeNil.jsonTreeRoot == nil || len(tsBeforeNil.flatRows) == 0 {
		t.Fatal("expected populated cache before nil reset")
	}
	tab.Resp = nil
	tsAfterNil, rowsNil, mNil, capNil := a.flattenedJSONTreeFor(tab)
	if tsAfterNil.jsonTreeRoot != nil || tsAfterNil.flatRows != nil || tsAfterNil.hasBuiltTree || rowsNil != nil || mNil != 0 || capNil {
		t.Fatalf("nil response did not release cached tree/rows: root=%v flatRows=%v built=%v",
			tsAfterNil.jsonTreeRoot, tsAfterNil.flatRows, tsAfterNil.hasBuiltTree)
	}

	// 7. clearStaleJSONTreeFor keeps cache warm on same JSON response, clears on non-JSON/error.
	tab.Resp = resA
	tab.respVersion++
	checkSync("warm-for-stale-check")
	clearStaleJSONTreeFor(tab)
	if !ts.hasBuiltTree || ts.jsonTreeRoot == nil {
		t.Fatal("clearStaleJSONTreeFor evicted warm cache for unchanged JSON response")
	}
	tab.RespErr = "request failed"
	clearStaleJSONTreeFor(tab)
	if ts.hasBuiltTree || ts.jsonTreeRoot != nil || ts.flatRows != nil {
		t.Fatal("clearStaleJSONTreeFor retained old tree nodes after error")
	}
	tab.RespErr = ""

	// 8. Multi-tab isolation: separate tabs do not share cache entries.
	otherTab := &Tab{Resp: resA, respVersion: 1, RespRawIdx: 2, respFindQuery: "alpha"}
	ts1, rows1, m1, _ := a.flattenedJSONTreeFor(tab)
	ts2, rows2, m2, _ := a.flattenedJSONTreeFor(otherTab)
	if ts1 == ts2 || m1 == m2 || len(rows1) == len(rows2) {
		t.Fatalf("tabs unexpectedly shared cache: sameTS=%v rows=(%d,%d) matches=(%d,%d)",
			ts1 == ts2, len(rows1), len(rows2), m1, m2)
	}
}
