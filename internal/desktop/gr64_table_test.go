package desktop

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gorequest/internal/doctable"
)

const gr64TableTemplate = "\n| Column | Column |\n| --- | --- |\n| Cell | Cell |\n"

func newGR64TableHarness(t *testing.T, source string, w, h int) (*docTableHarness, *ui.Tester, func() *docTableState) {
	t.Helper()
	harness := &docTableHarness{source: source}
	var state *docTableState
	view := func(c *ui.Context) {
		root := ui.Column(c).FillWidth().Label("table-block")
		renderDocTable(c, c.Theme(), root, harness.source, func(md string) {
			harness.history = append(harness.history, harness.source)
			harness.source = md
			harness.emitted = append(harness.emitted, md)
		})
		state = ui.Local(root, docTableKey{}, func() docTableState { return docTableState{} })
	}
	tt := ui.NewTester(view, w, h)
	tt.Frame()
	tt.Frame()
	return harness, tt, func() *docTableState { return state }
}

func TestGR64SlashTableRendersImmediatelyAndUndoRedo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lang  string
		hint  string
		query string
	}{
		{name: "en", lang: string(langEnglish), hint: "Type / to insert content, @ to reference a request", query: "/table"},
		{name: "zh", lang: string(langSimplifiedChinese), hint: "输入 / 插入内容，输入 @ 引用接口", query: "/表格"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := observeDocStates(t)
			a, ps := openTestProject(t, "GR64 Slash "+tc.name)
			a.mgr.cfg.cfg.Language = tc.lang
			tab := openDocForTest(t, ps, "docs/slash-table.md", "")
			tt := ui.NewTester(a.View, 1200, 820)
			tt.Frame()
			if err := tt.Click(tc.hint); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			tt.Type(tc.query)
			tt.Frame()
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			if st := observed[tab]; st != nil && st.live != nil {
				if st.live.block != nil {
					t.Fatalf("active block was not released after %s", tc.query)
				}
				if st.live.slashOpen {
					t.Fatalf("slash menu stayed open after %s", tc.query)
				}
			}
			if !tt.HasText("Table grid") || !tt.HasText("Table cell 1,1") {
				t.Fatalf("table grid did not render immediately; texts=%v", tt.Texts())
			}
			if tt.HasText("doc-canvas-editor") {
				t.Fatalf("generic canvas editor remained active; texts=%v", tt.Texts())
			}
			tt.Key(ui.Cmd, ui.KeyZ)
			tt.Frame()
			if got := tab.DocEditor.Buffer.String(); got != tc.query {
				t.Fatalf("undo after slash table = %q, want %q", got, tc.query)
			}
			tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
			tt.Frame()
			if !tt.HasText("Table grid") {
				t.Fatalf("redo did not restore table grid; texts=%v", tt.Texts())
			}
		})
	}
}

func TestGR64MenuTableInsertReleasesBlockAndKeepsNeighbors(t *testing.T) {
	t.Run("synthetic empty", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Menu Empty")
		tab := openDocForTest(t, ps, "docs/menu-empty.md", "")
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		if err := tt.Click(a.docLiveMsg().EmptyHint); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		a.docInsertTemplate(tab, observed[tab], "", gr64TableTemplate)
		tt.Frame()
		if observed[tab].live.block != nil {
			t.Fatal("active block was not released after menu table insert")
		}
		if !tt.HasText("Table grid") {
			t.Fatalf("table grid missing after menu insert; texts=%v", tt.Texts())
		}
		if strings.HasPrefix(tab.DocEditor.Buffer.String(), "\n") {
			t.Fatalf("unexpected leading blank line: %q", tab.DocEditor.Buffer.String())
		}
	})

	t.Run("projected heading", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Menu Heading")
		src := "# Title\n\nafter\n"
		tab := openDocForTest(t, ps, "docs/menu-heading.md", src)
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		if err := tt.Click(canvasBlockLabel(t, src, 0)); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		a.docInsertTemplate(tab, observed[tab], "", gr64TableTemplate)
		tt.Frame()
		got := tab.DocEditor.Buffer.String()
		if !strings.HasPrefix(got, "# Title\n") || !strings.HasSuffix(got, "\nafter\n") {
			t.Fatalf("surrounding blocks changed: %q", got)
		}
		if observed[tab].live.block != nil || !tt.HasText("Table grid") {
			t.Fatalf("heading insert did not hand off to table: block=%v texts=%v", observed[tab].live.block, tt.Texts())
		}
	})

	t.Run("middle of paragraph", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Menu Mid")
		src := "hello world\n"
		tab := openDocForTest(t, ps, "docs/menu-mid.md", src)
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		if err := tt.Click(canvasBlockLabel(t, src, 0)); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		observed[tab].live.block.ed.Select(5, 5)
		a.docInsertTemplate(tab, observed[tab], "", gr64TableTemplate)
		tt.Frame()
		got := tab.DocEditor.Buffer.String()
		if !strings.HasPrefix(got, "hello\n\n| Column | Column |") || !strings.HasSuffix(got, "\n\n world\n") {
			t.Fatalf("mid-paragraph insert = %q", got)
		}
		if observed[tab].live.block != nil || !tt.HasText("Table grid") {
			t.Fatalf("mid-paragraph insert did not render table immediately")
		}
	})

	t.Run("no active block", func(t *testing.T) {
		a, ps := openTestProject(t, "GR64 Menu Idle")
		src := "hello"
		tab := openDocForTest(t, ps, "docs/menu-idle.md", src)
		tab.DocEditor.Select(0, 0)
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		a.docInsertTemplate(tab, nil, "", gr64TableTemplate)
		tt.Frame()
		got := tab.DocEditor.Buffer.String()
		if !strings.HasPrefix(got, "| Column | Column |") || !strings.HasSuffix(got, "\n\nhello") {
			t.Fatalf("idle insert merged neighbor into table: %q", got)
		}
		if !tt.HasText("Table grid") {
			t.Fatalf("idle insert did not render table: texts=%v", tt.Texts())
		}
	})
}

func TestGR64HandTypedTableHandsOffAndKeepsExceptionsOnEditor(t *testing.T) {
	t.Run("complete hand-typed table", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Typed Table")
		tab := openDocForTest(t, ps, "docs/typed.md", "")
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		if err := tt.Click(a.docLiveMsg().EmptyHint); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Type("| A | B |")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if observed[tab].live.block == nil {
			t.Fatal("incomplete header alone released active block")
		}
		tt.Type("| --- | --- |")
		const want = "| A | B |\n| --- | --- |"
		for frame := 0; frame < 2; frame++ {
			if observed[tab].live.block != nil || tt.HasText("doc-canvas-editor") {
				t.Fatalf("frame %d: complete hand-typed table did not release active block", frame)
			}
			if _, active := tt.TextCaret(); !active || !tt.HasText("Table grid") || !tt.Focused("Table cell 1,1") || tab.DocEditor.Buffer.String() != want {
				t.Fatalf("frame %d: hand-typed table = %q; texts=%v", frame, tab.DocEditor.Buffer.String(), tt.Texts())
			}
			tt.Frame()
		}
		tt.Key(ui.Cmd, ui.KeyZ)
		tt.Frame()
		if got := tab.DocEditor.Buffer.String(); got != "| A | B |\n" || tt.HasText("Table grid") || !tt.Focused("doc-canvas-editor") {
			t.Fatalf("delimiter undo lost header or input: %q, %v", got, tt.Texts())
		}
		tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
		tt.Frame()
		if got := tab.DocEditor.Buffer.String(); got != want || !tt.HasText("Table grid") || observed[tab].live.block != nil {
			t.Fatalf("delimiter redo = %q, %v", got, tt.Texts())
		}
		tt.Key(0, ui.KeyTab)
		if !tt.Focused("Table cell 1,2") {
			t.Fatal("Tab did not move from the first header to the second")
		}
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type("新")
		if got := tab.DocEditor.Buffer.String(); got != "| A | 新 |\n| --- | --- |" {
			t.Fatalf("header edit changed delimiter: %q", got)
		}
	})

	t.Run("incremental delimiter with composition", func(t *testing.T) {
		a, ps := openTestProject(t, "GR65 Incremental")
		tab := openDocForTest(t, ps, "docs/incremental.md", "")
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		if err := tt.Click(a.docLiveMsg().EmptyHint); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Type("| 甲 | 乙 |")
		tt.Key(0, ui.KeyEnter)
		want := "| 甲 | 乙 |\n"
		for _, ch := range "| --- | --- " {
			tt.Type(string(ch))
			want += string(ch)
			if got := tab.DocEditor.Buffer.String(); got != want || tt.HasText("Table grid") || !tt.Focused("doc-canvas-editor") {
				t.Fatalf("partial delimiter %q became %q, %v", want, got, tt.Texts())
			}
		}
		tt.Compose("|", 1)
		tt.Frame()
		if got := tab.DocEditor.Buffer.String(); got != want || tt.HasText("Table grid") {
			t.Fatalf("preedit committed early: %q", got)
		}
		tt.Type("|")
		if got := tab.DocEditor.Buffer.String(); got != want+"|" || !tt.HasText("Table grid") {
			t.Fatalf("delimiter commit = %q, %v", got, tt.Texts())
		}
		tt.Key(ui.Cmd, ui.KeyZ)
		tt.Frame()
		if got := tab.DocEditor.Buffer.String(); got != want || !tt.Focused("doc-canvas-editor") {
			t.Fatalf("undo final pipe = %q, %v", got, tt.Texts())
		}
		tt.Type("|")
		if got := tab.DocEditor.Buffer.String(); got != want+"|" || !tt.HasText("Table grid") {
			t.Fatalf("retyped delimiter = %q, %v", got, tt.Texts())
		}
	})

	t.Run("composing blocks hand-off", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Composing")
		src := "| A | B |\n| --- | --- |\n| c | d |\n"
		tab := openDocForTest(t, ps, "docs/compose.md", src)
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		st := observed[tab]
		a.activateDocBlock(ui.LightTheme(), tab, st, st.live.blocksFor(src)[0], 0)
		st.live.block.rich = &docRichInput{ed: st.live.block.ed, marked: true, preedit: "拼音"}
		a.releaseDocTableBlock(tab, st, st.live.blocksFor(src))
		if st.live.block == nil {
			t.Fatal("composing table block was prematurely released")
		}
	})

	t.Run("oversized table stays on source editor", func(t *testing.T) {
		observed := observeDocStates(t)
		a, ps := openTestProject(t, "GR64 Oversized")
		cols := doctable.MaxColumns + 1
		header := "| " + strings.Repeat("c | ", cols) + "\n"
		sep := "| " + strings.Repeat("--- | ", cols) + "\n"
		src := header + sep
		tab := openDocForTest(t, ps, "docs/oversized.md", src)
		tt := ui.NewTester(a.View, 1200, 820)
		tt.Frame()
		st := observed[tab]
		a.activateDocBlock(ui.LightTheme(), tab, st, st.live.blocksFor(src)[0], 0)
		a.releaseDocTableBlock(tab, st, st.live.blocksFor(src))
		if st.live.block == nil {
			t.Fatal("oversized table should stay on raw source editor")
		}
	})
}

func TestGR65TableRangesKeepNeighborsAndEmptyRows(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		for _, rows := range []string{"", "|  |  |" + eol, "| c | d |" + eol + "|  |  |" + eol} {
			before := "intro" + eol
			table := "| a | b |" + eol + "| --- | --- |" + eol + rows
			after := "# Next" + eol
			src := before + table + after
			lv := &docLiveState{}
			blocks := lv.blocksFor(src)
			if len(blocks) != 3 || blocks[0].Source != before || blocks[1].Source != table || blocks[2].Source != after {
				t.Fatalf("unexpected table ranges for %q: %+v", src, blocks)
			}
			b, ok := docBlockAtCaret(blocks, len(before)+len(table)-len(eol))
			if !ok || b != blocks[1] || b.Start != len(before) || b.End != len(before)+len(table) {
				t.Fatalf("last caret not in table for %q: %+v", src, b)
			}
		}
	}
}

func TestGR64EmptyCellFullClickPaddingAndTyping(t *testing.T) {
	h, tt, getState := newGR64TableHarness(t, "| a | b |\n| --- | --- |\n|  |  |", 900, 600)
	cell, ok := tt.Find("Table cell 2,1")
	if !ok {
		t.Fatal("empty cell missing")
	}
	st := getState()
	if math.Abs(float64(cell.W-st.widths[0])) > 1 || math.Abs(float64(cell.H-st.heights[1])) > 1 {
		t.Fatalf("empty cell rect=%+v does not fill (%v x %v)", cell, st.widths[0], st.heights[1])
	}
	// Click inside the outer cell padding near the top-left corner.
	tt.ClickAt(cell.X+2, cell.Y+2)
	tt.Frame()
	if !tt.Focused("Table cell 2,1") {
		t.Fatal("clicking cell padding did not focus empty cell")
	}
	if len(h.emitted) != 0 || len(st.customHeights) != 0 || st.drag.kind != docTableDragNone {
		t.Fatal("padding click edited the source or resized the preceding row")
	}
	tt.Type("hello世界")
	tt.Frame()
	if got := h.last(t); got != "| a | b |\n| --- | --- |\n| hello世界 |  |" {
		t.Fatalf("edited empty cell = %q", got)
	}
	// IndexForPoint subtracts cellFill padding directly on the native entry point.
	w := st.rich[1][0]
	if idx, ok := w.IndexForPoint(ui.Point{X: 2, Y: 2}); !ok || idx != 0 {
		t.Fatalf("padding top-left IndexForPoint = (%d, %v), want (0, true)", idx, ok)
	}
	if idx, ok := w.IndexForPoint(ui.Point{X: cell.W - 2, Y: cell.H - 2}); !ok || idx != ui.UTF16Len("hello世界") {
		t.Fatalf("padding bottom-right IndexForPoint = (%d, %v), want (%d, true)", idx, ok, ui.UTF16Len("hello世界"))
	}
	midCaret := w.caret(ui.UTF16Len("he"))
	if idx, ok := w.IndexForPoint(ui.Point{X: w.padX + midCaret.X, Y: w.padY + midCaret.Y + midCaret.H/2}); !ok || idx != ui.UTF16Len("he") {
		t.Fatalf("padded mid-text IndexForPoint = (%d, %v), want (%d, true)", idx, ok, ui.UTF16Len("he"))
	}
	tt.ClickAt(cell.X+w.padX+midCaret.X, cell.Y+w.padY+midCaret.Y+midCaret.H/2)
	if got := w.ed.Cursor(); got != len("he") {
		t.Fatalf("native click put caret at %d, want 2", got)
	}
	// Enlarge row height manually and click in the empty vertical area below text.
	st.resizeRow(1, 96)
	tt.Frame()
	tall, ok := tt.Find("Table cell 2,2")
	if !ok {
		t.Fatal("tall empty cell missing")
	}
	tt.ClickAt(tall.X+tall.W/2, tall.Y+tall.H-8)
	tt.Frame()
	if !tt.Focused("Table cell 2,2") {
		t.Fatal("clicking lower area of tall empty cell did not focus it")
	}
	tt.Type("ok")
	tt.Frame()
	if got := h.last(t); got != "| a | b |\n| --- | --- |\n| hello世界 | ok |" {
		t.Fatalf("edited tall empty cell = %q", got)
	}
}

func TestGR64NewColumnWidthAndFocusAcrossAddColumn(t *testing.T) {
	h, tt, getState := newGR64TableHarness(t, "| A | B |\n| --- | --- |\n| 1 | 2 |", 900, 600)
	if err := tt.Click("Table cell 2,1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Add column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	st := getState()
	minAuto := docTableMinAutoColWidth(&st.style)
	if st.widths[1] < minAuto {
		t.Fatalf("new empty column width=%v, want >= %v", st.widths[1], minAuto)
	}
	if !tt.Focused("Table cell 2,2") {
		t.Fatal("new empty column cell did not receive focus")
	}
	for _, s := range []string{"ab", "cd", "中文"} {
		tt.Type(s)
		tt.Frame()
		if !tt.Focused("Table cell 2,2") {
			t.Fatalf("lost focus while typing %q into new column", s)
		}
	}
	if got := h.last(t); got != "| A |  | B |\n| --- | --- | --- |\n| 1 | abcd中文 | 2 |" {
		t.Fatalf("new column text = %q", got)
	}

	// Column minimums scale with font size and horizontal cell padding.
	th14 := markdown.DefaultTheme(ui.LightTheme())
	th21 := markdown.DefaultTheme(ui.LightTheme())
	th21.FontSize = 21
	if docTableStyledColumnWidth([]string{""}, th21) <= docTableStyledColumnWidth([]string{""}, th14) {
		t.Fatal("empty column width did not scale with font size")
	}
	thPad := markdown.DefaultTheme(ui.LightTheme())
	thPad.TableCellPadding[0] = 1.2
	if docTableStyledColumnWidth([]string{""}, thPad) <= docTableStyledColumnWidth([]string{""}, th14) {
		t.Fatal("empty column width did not scale with padding")
	}
}

func TestGR64DragResizeColumnsRowsCornerAndBounds(t *testing.T) {
	h, tt, getState := newGR64TableHarness(t, "| a | b |\n| --- | --- |\n| c | d |", 900, 600)
	st := getState()
	startCol0 := st.widths[0]
	startTotal := st.totalWidth()
	if err := tt.Click("Table cell 1,1"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Frame()

	// Column handle cursor and drag beyond the 6 DIP grip.
	col1Edge, ok := tt.Find("Resize column 1")
	if !ok {
		t.Fatal("missing Resize column 1 handle")
	}
	tt.Move(col1Edge.X+col1Edge.W/2, col1Edge.Y+8)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeColumn {
		t.Fatalf("column edge cursor = %v, want CursorResizeColumn", got)
	}
	tt.Press(col1Edge.X+col1Edge.W/2, col1Edge.Y+8)
	tt.Move(col1Edge.X+col1Edge.W/2+60, col1Edge.Y+48)
	tt.Frame()
	if got := st.widths[0]; math.Abs(float64(got-(startCol0+60))) > 0.5 {
		t.Fatalf("col 0 width after +60 drag = %v, want %v", got, startCol0+60)
	}
	if got := st.totalWidth(); math.Abs(float64(got-(startTotal+60))) > 0.5 {
		t.Fatalf("total width after +60 drag = %v, want %v", got, startTotal+60)
	}
	if !tt.Focused("Table cell 1,1") {
		t.Fatal("resizing lost cell focus")
	}
	if sel := st.rich[0][0].ed.Selection(); sel.Start() != 0 || sel.End() != 1 {
		t.Fatalf("resizing lost cell selection: %+v", sel)
	}
	tt.Release(col1Edge.X+col1Edge.W/2+60, col1Edge.Y+48)
	tt.Frame()
	afterRelease := st.widths[0]
	tt.Move(col1Edge.X+col1Edge.W/2+120, col1Edge.Y+48)
	tt.Frame()
	if st.widths[0] != afterRelease {
		t.Fatalf("width kept changing after release: %v -> %v", afterRelease, st.widths[0])
	}

	// Narrow clamp and overshoot recovery without drift (including single-step negative target).
	minCol := docTableMinDragColWidth(&st.style)
	col1Edge, ok = tt.Find("Resize column 1")
	if !ok {
		t.Fatal("missing Resize column 1 before narrow drag")
	}
	narrowStartW := st.widths[0]
	narrowX := col1Edge.X + col1Edge.W/2
	narrowY := col1Edge.Y + 8
	tt.Press(narrowX, narrowY)
	tt.Move(narrowX-300, narrowY)
	tt.Frame()
	if st.widths[0] != minCol {
		t.Fatalf("narrow clamp = %v, want %v", st.widths[0], minCol)
	}
	tt.Move(narrowX-280, narrowY)
	tt.Frame()
	if st.widths[0] != minCol {
		t.Fatalf("overshoot recovery moved width prematurely: %v (min %v)", st.widths[0], minCol)
	}
	// Pulling back past the minimum tracks 1:1 from startW + totalDX.
	backDX := -(narrowStartW - minCol) + 25
	tt.Move(narrowX+backDX, narrowY)
	tt.Frame()
	if math.Abs(float64(st.widths[0]-(minCol+25))) > 0.5 {
		t.Fatalf("pullback past min got %v, want %v", st.widths[0], minCol+25)
	}
	tt.Release(narrowX+backDX, narrowY)
	tt.Frame()

	// Outer last row handle cursor, drag down, and single-step negative drag clamping to content minimum.
	row2Edge, ok := tt.Find("Resize row 2")
	if !ok {
		t.Fatal("missing Resize row 2 handle")
	}
	startRow1 := st.heights[1]
	minRow1 := st.measureRowContentHeight(1)
	tt.Move(row2Edge.X+12, row2Edge.Y+row2Edge.H/2)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeRow {
		t.Fatalf("row edge cursor = %v, want CursorResizeRow", got)
	}
	tt.Press(row2Edge.X+12, row2Edge.Y+row2Edge.H/2)
	tt.Move(row2Edge.X+12, row2Edge.Y+row2Edge.H/2+45)
	tt.Frame()
	if got := st.heights[1]; math.Abs(float64(got-(startRow1+45))) > 0.5 {
		t.Fatalf("row 1 height after +45 drag = %v, want %v", got, startRow1+45)
	}
	tt.Move(row2Edge.X+12, row2Edge.Y+row2Edge.H/2-300)
	tt.Frame()
	if st.heights[1] != minRow1 {
		t.Fatalf("row narrow drag clamp = %v, want content min %v", st.heights[1], minRow1)
	}
	tt.Release(row2Edge.X+12, row2Edge.Y+row2Edge.H/2-300)
	tt.Frame()

	// Corner priority over both outer edges, plus single-step negative corner drag.
	corner, ok := tt.Find("Resize table corner")
	if !ok {
		t.Fatal("missing Resize table corner handle")
	}
	preW, preH := st.widths[1], st.heights[1]
	tt.Move(corner.X+corner.W/2, corner.Y+corner.H/2)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeNWSE {
		t.Fatalf("corner cursor = %v, want CursorResizeNWSE", got)
	}
	tt.Press(corner.X+corner.W/2, corner.Y+corner.H/2)
	tt.Move(corner.X+corner.W/2+30, corner.Y+corner.H/2+20)
	tt.Frame()
	if math.Abs(float64(st.widths[1]-(preW+30))) > 0.5 || math.Abs(float64(st.heights[1]-(preH+20))) > 0.5 {
		t.Fatalf("corner drag got (%v, %v), want (%v, %v)", st.widths[1], st.heights[1], preW+30, preH+20)
	}
	tt.Move(corner.X+corner.W/2-300, corner.Y+corner.H/2-300)
	tt.Frame()
	if st.widths[1] != minCol || st.heights[1] != minRow1 {
		t.Fatalf("corner negative drag got (%v, %v), want (%v, %v)", st.widths[1], st.heights[1], minCol, minRow1)
	}
	tt.Release(corner.X+corner.W/2-300, corner.Y+corner.H/2-300)
	tt.Frame()

	// Internal intersection prioritizes column resize deterministically.
	row1Edge, ok := tt.Find("Resize row 1")
	if !ok {
		t.Fatal("missing Resize row 1 handle")
	}
	col1Edge, ok = tt.Find("Resize column 1")
	if !ok {
		t.Fatal("missing Resize column 1 handle")
	}
	tt.Move(col1Edge.X+col1Edge.W/2, row1Edge.Y+row1Edge.H/2)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeColumn {
		t.Fatalf("internal intersection cursor = %v, want CursorResizeColumn", got)
	}

	// Resizing is view-only: never modifies Markdown or pushes Undo.
	if len(h.emitted) != 0 {
		t.Fatalf("resizing emitted Markdown edits: %v", h.emitted)
	}

	// Invalid indices and non-finite / non-positive inputs are ignored.
	snapW, snapH := st.widths[0], st.heights[1]
	for _, bad := range []float32{0, -10, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		st.resizeColumn(0, bad)
		st.resizeRow(1, bad)
	}
	st.resizeColumn(-1, 200)
	st.resizeColumn(99, 200)
	st.resizeRow(-1, 200)
	st.resizeRow(99, 200)
	if st.widths[0] != snapW || st.heights[1] != snapH {
		t.Fatalf("invalid resize input mutated dimensions: (%v,%v) != (%v,%v)", st.widths[0], st.heights[1], snapW, snapH)
	}
}

func TestGR64ManualSizesSurviveEditsWrapRemapAndExternalReset(t *testing.T) {
	src := "| A | B |\n| --- | --- |\n| " + strings.Repeat("长文本换行测试", 10) + " | y |"
	h, tt, getState := newGR64TableHarness(t, src, 900, 600)
	st := getState()
	st.resizeRow(1, 110)
	st.resizeColumn(0, docTableMinDragColWidth(&st.style))
	tt.Frame()
	contentMin := st.measureRowContentHeight(1)
	if st.heights[1] < max(contentMin, 110) {
		t.Fatalf("row height=%v below max(content=%v, manual=110)", st.heights[1], contentMin)
	}
	// Editing text in another cell keeps manual width and height.
	if err := tt.Click("Table cell 2,2"); err != nil {
		t.Fatal(err)
	}
	tt.Type("!")
	tt.Frame()
	if st.customHeights[1] != 110 || st.heights[1] < 110 {
		t.Fatalf("manual row height lost after edit: custom=%v actual=%v", st.customHeights[1], st.heights[1])
	}
	// Widening col 0 restores manual height 110 even when content shrinks.
	st.resizeColumn(0, 360)
	tt.Frame()
	if st.heights[1] != 110 {
		t.Fatalf("manual row height=%v after widening, want 110", st.heights[1])
	}
	// Inserting a column via toolbar shifts manual width from col 1 to col 2.
	st.resizeColumn(1, 260)
	if err := tt.Click("Table cell 1,1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Add column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if st.customWidths[1] != 0 || st.customWidths[2] != 260 {
		t.Fatalf("toolbar insert col remap = %v, want [.. 0 260]", st.customWidths)
	}
	// External column-count change clears customWidths while preserving customHeights
	// when the row count is unchanged; an external row-count change clears customHeights.
	h.source = "| only | two |\n| --- | --- |\n| 1 | 2 |"
	tt.Frame()
	if st.customWidths != nil {
		t.Fatalf("external col count change kept stale customWidths: %v", st.customWidths)
	}
	if len(st.customHeights) != 2 || st.customHeights[1] != 110 {
		t.Fatalf("same row count lost customHeights: %v", st.customHeights)
	}
	h.source = "| only | two |\n| --- | --- |\n| 1 | 2 |\n| 3 | 4 |"
	tt.Frame()
	if st.customHeights != nil {
		t.Fatalf("external row count change kept stale customHeights: %v", st.customHeights)
	}
}

func TestGR64TallRowContentMinBeatsMaxDragLimit(t *testing.T) {
	long := strings.Repeat("长文本测试", 200)
	src := "| A | B |\n| --- | --- |\n| " + long + " | y |"
	_, tt, getState := newGR64TableHarness(t, src, 900, 600)
	st := getState()
	st.resizeColumn(0, docTableMinDragColWidth(&st.style))
	tt.Frame()
	minH := st.measureRowContentHeight(1)
	limit := docTableMaxDragRowHeight(&st.style)
	if minH <= limit {
		t.Fatalf("fixture did not exceed max drag row height: minH=%v limit=%v", minH, limit)
	}
	st.resizeRow(1, 50)
	if st.heights[1] != minH || st.customHeights[1] != minH {
		t.Fatalf("resizeRow(50) clipped tall row: h=%v custom=%v want=%v", st.heights[1], st.customHeights[1], minH)
	}
	st.resizeRow(1, limit+10)
	if st.heights[1] != minH || st.customHeights[1] != minH {
		t.Fatalf("resizeRow(limit+10) clipped tall row: h=%v custom=%v want=%v", st.heights[1], st.customHeights[1], minH)
	}
}

func TestGR64TwoTablesIsolatedAndHorizontalScrollAligned(t *testing.T) {
	a, ps := openTestProject(t, "GR64 Two Tables")
	src := "| a | b |\n| --- | --- |\n| 1 | 2 |\n\n| c | d |\n| --- | --- |\n| 3 | 4 |\n"
	openDocForTest(t, ps, "docs/two.md", src)
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	if !tt.HasText(canvasBlockLabel(t, src, 0)) || !tt.HasText(canvasBlockLabel(t, src, 1)) {
		t.Fatalf("both canvas tables missing; texts=%v", tt.Texts())
	}
	// Two tables on one view keep independent ui.Local resize state.
	var firstW, secondW float32
	t1 := "| h1 | h2 | h3 | h4 | h5 |\n| --- | --- | --- | --- | --- |\n| 1 | 2 | 3 | 4 | 5 |"
	t2 := "| k1 | k2 | k3 | k4 | k5 |\n| --- | --- | --- | --- | --- |\n| 3 | 4 | 5 | 6 | 7 |"
	orig1, orig2 := t1, t2
	var s1, s2 *docTableState
	iso := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			r1 := ui.Column(c).Key("tbl-1").FillWidth()
			renderDocTable(c, c.Theme(), r1, t1, func(md string) { t1 = md })
			s1 = ui.Local(r1, docTableKey{}, func() docTableState { return docTableState{} })
			r2 := ui.Column(c).Key("tbl-2").FillWidth()
			renderDocTable(c, c.Theme(), r2, t2, func(md string) { t2 = md })
			s2 = ui.Local(r2, docTableKey{}, func() docTableState { return docTableState{} })
		})
	}, 360, 700)
	iso.Frame()
	iso.Frame()
	firstW, secondW = s1.widths[0], s2.widths[0]
	secondH := s2.heights[0]
	s1.resizeColumn(0, firstW+80)
	s1.resizeRow(0, s1.heights[0]+40)
	iso.Frame()
	if s2.widths[0] != secondW || s2.heights[0] != secondH {
		t.Fatalf("resizing table 1 mutated table 2: (%v,%v) -> (%v,%v)", secondW, secondH, s2.widths[0], s2.heights[0])
	}
	firstCell, secondCell := s1.rich[0][0].bounds, s2.rich[0][0].bounds
	if firstCell.W <= 0 || secondCell.W <= 0 || secondCell.Y <= firstCell.Y {
		t.Fatalf("expected two visible tables, got %+v and %+v", firstCell, secondCell)
	}
	iso.Scroll(firstCell.X+12, firstCell.Y+12, 64, 0)
	iso.Frame()
	if math.Abs(float64(s1.rich[0][0].bounds.X-firstCell.X+64)) > 0.5 || s2.rich[0][0].bounds != secondCell {
		t.Fatalf("first grid scroll moved wrong table: %+v, %+v", s1.rich[0][0].bounds, s2.rich[0][0].bounds)
	}
	iso.ClickAt(secondCell.X+2, secondCell.Y+2)
	iso.Key(ui.Cmd, ui.KeyA)
	iso.Type("更新")
	iso.Frame()
	if t1 != orig1 || t2 != strings.Replace(orig2, "k1", "更新", 1) || s1.focus.Active || !s2.focus.Active {
		t.Fatalf("second grid edit leaked across tables: %q, %q", t1, t2)
	}

	// Horizontal scroll keeps each column handle aligned with its cell border.
	wide := "| c1 | c2 | c3 | c4 | c5 |\n| --- | --- | --- | --- | --- |\n| 1 | 2 | 3 | 4 | 5 |"
	h, wt, state := newGR64TableHarness(t, wide, 360, 400)
	grid, ok := wt.Find("Table grid")
	if !ok || grid.W <= 0 || grid.H <= 0 {
		t.Fatal("missing wide table grid")
	}
	before, ok := wt.Find("Table cell 1,3")
	if !ok || before.W <= 0 {
		t.Fatalf("third column must start in view: %+v", before)
	}
	// Positive DX advances an LTR viewport. Find clips to that viewport,
	// even when the label of a completely off-screen grip is present.
	wt.Scroll(grid.X+grid.W/2, grid.Y+grid.H/2, 160, 0)
	wt.Frame()
	cell3, ok := wt.Find("Table cell 1,3")
	if !ok || math.Abs(float64(before.X-cell3.X-160)) > 0.5 || math.Abs(float64(cell3.W-state().widths[2])) > 0.5 {
		t.Fatalf("third column not scrolled fully into view: %+v -> %+v", before, cell3)
	}
	edge3, ok := wt.Find("Resize column 3")
	if !ok || math.Abs(float64(edge3.W-docTableResizeGrip)) > 0.5 {
		t.Fatalf("third column grip missing or clipped: %+v", edge3)
	}
	wantCenter := cell3.X + cell3.W + 0.5
	gotCenter := edge3.X + edge3.W/2
	if math.Abs(float64(gotCenter-wantCenter)) > 1.0 {
		t.Fatalf("handle center=%v misaligned with cell 1,3 right border=%v after scroll", gotCenter, wantCenter)
	}
	if !wt.HasText("横向滚动") {
		t.Fatalf("wide table missing scroll hint: %v", wt.Texts())
	}
	wt.ClickAt(cell3.X+2, cell3.Y+cell3.H/2)
	wt.Key(ui.Cmd, ui.KeyA)
	wt.Type("列")
	if h.source != strings.Replace(wide, "c3", "列", 1) || !wt.Focused("Table cell 1,3") {
		t.Fatalf("padding click after scroll edited wrong cell: %q", h.source)
	}
	y := edge3.Y + 8
	wt.Press(gotCenter, y)
	wt.Move(gotCenter+24, y)
	wt.Release(gotCenter+24, y)
	wt.Frame()
	resized, cellOK := wt.Find("Table cell 1,3")
	grip, gripOK := wt.Find("Resize column 3")
	if !cellOK || !gripOK || math.Abs(float64(resized.W-cell3.W-24)) > 0.5 ||
		math.Abs(float64(grip.X+grip.W/2-resized.X-resized.W-0.5)) > 1 ||
		!wt.Focused("Table cell 1,3") || len(h.emitted) != 1 {
		t.Fatalf("drag after scroll: cell=%+v grip=%+v edits=%v", resized, grip, h.emitted)
	}
}
