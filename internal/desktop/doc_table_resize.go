package desktop

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gorequest/internal/desktop/uikit"
)

const (
	// docTableMinAutoColEm ensures newly inserted or empty columns start wide
	// enough to display multiple characters instead of wrapping one glyph per line.
	docTableMinAutoColEm float32 = 8
	// docTableMinDragColEm is the lower bound when manually narrowing a column.
	docTableMinDragColEm float32 = 4
	// docTableMinRowDIP guarantees a clickable row height even at tiny font sizes.
	docTableMinRowDIP float32 = 24
	// docTableResizeGrip is the interactive hot-zone thickness centered on each
	// column/row border.
	docTableResizeGrip float32 = 6
	docTableResizeHalf float32 = docTableResizeGrip / 2
	// docTableScrollGutter keeps the horizontal scrollbar clear of the bottom
	// row's resize handle when a wide table overflows horizontally.
	docTableScrollGutter float32 = 12
)

type docTableDragKind uint8

const (
	docTableDragNone docTableDragKind = iota
	docTableDragCol
	docTableDragRow
	docTableDragCorner
)

type docTableDrag struct {
	kind    docTableDragKind
	col     int
	row     int
	startW  float32
	startH  float32
	totalDX float32
	totalDY float32
}

func docTableFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func docTableFinitePositive(v float32) bool {
	return v > 0 && docTableFinite(v)
}

func docTableColPad(th *markdown.Theme) float32 {
	return 2*th.FontSize*th.TableCellPadding[0] + 1
}

func docTableMinAutoColWidth(th *markdown.Theme) float32 {
	em := docTableMinAutoColEm
	if th.TableMaxColumn > 0 {
		em = min(em, th.TableMaxColumn)
	}
	return max(1, em*th.FontSize+docTableColPad(th))
}

func docTableMinDragColWidth(th *markdown.Theme) float32 {
	em := docTableMinDragColEm
	if th.TableMaxColumn > 0 {
		em = min(em, th.TableMaxColumn)
	}
	return max(1, em*th.FontSize+docTableColPad(th))
}

func docTableMaxDragColWidth(th *markdown.Theme) float32 {
	return max(th.FontSize*th.TableMaxColumn*4, 1600)
}

func docTableMaxDragRowHeight(th *markdown.Theme) float32 {
	return max(th.FontSize*max(th.LineHeight, 1)*40, 1200)
}

func clampDocTableColWidth(w float32, th *markdown.Theme) float32 {
	return min(max(w, docTableMinDragColWidth(th)), docTableMaxDragColWidth(th))
}

// clampDocTableRowHeight keeps contentMinH above limit so tall wrapped rows
// are never clipped below their rendered text height.
func clampDocTableRowHeight(height, contentMinH float32, th *markdown.Theme) float32 {
	return max(contentMinH, min(height, docTableMaxDragRowHeight(th)))
}

func docTableClampDragColWidth(startW, totalDX float32, th *markdown.Theme) (float32, bool) {
	target := startW + totalDX
	if !docTableFinite(target) {
		return 0, false
	}
	return clampDocTableColWidth(target, th), true
}

func (st *docTableState) clampDragRowHeight(row int, startH, totalDY float32) (float32, bool) {
	if st == nil || st.table == nil || row < 0 || row >= st.table.RowCount() {
		return 0, false
	}
	target := startH + totalDY
	if !docTableFinite(target) {
		return 0, false
	}
	return clampDocTableRowHeight(target, st.measureRowContentHeight(row), &st.style), true
}

func (st *docTableState) effectiveColumnWidth(col int, autoW float32) float32 {
	if col >= 0 && col < len(st.customWidths) && docTableFinitePositive(st.customWidths[col]) {
		return clampDocTableColWidth(st.customWidths[col], &st.style)
	}
	return autoW
}

func (st *docTableState) effectiveRowHeight(row int, contentMinH float32) float32 {
	if row >= 0 && row < len(st.customHeights) && docTableFinitePositive(st.customHeights[row]) {
		return clampDocTableRowHeight(st.customHeights[row], contentMinH, &st.style)
	}
	return contentMinH
}

func (st *docTableState) updateRowHeights() {
	if st.table == nil {
		return
	}
	rows := st.table.RowCount()
	if len(st.heights) != rows {
		st.heights = make([]float32, rows)
	}
	for r := 0; r < rows; r++ {
		st.heights[r] = st.effectiveRowHeight(r, st.measureRowContentHeight(r))
	}
}

func (st *docTableState) totalHeight() float32 {
	var total float32
	for i, h := range st.heights {
		if i > 0 {
			total++
		}
		total += h
	}
	return total
}

// resizeColumn sets a view-only manual width for col, clamps it to safe bounds,
// and re-measures all row heights for the new wrapping width. Invalid indices
// and non-finite or non-positive widths are ignored.
func (st *docTableState) resizeColumn(col int, width float32) {
	if st == nil || st.table == nil || col < 0 || col >= st.table.Columns() || !docTableFinitePositive(width) {
		return
	}
	cols := st.table.Columns()
	if len(st.customWidths) != cols {
		next := make([]float32, cols)
		copy(next, st.customWidths)
		st.customWidths = next
	}
	if len(st.widths) != cols {
		st.measureWidths()
	}
	w := clampDocTableColWidth(width, &st.style)
	st.customWidths[col] = w
	st.widths[col] = w
	st.updateRowHeights()
}

// resizeRow sets a view-only manual height for row, bounded below by the row's
// current content height so text is never clipped. Invalid indices and
// non-finite or non-positive heights are ignored.
func (st *docTableState) resizeRow(row int, height float32) {
	if st == nil || st.table == nil || row < 0 || row >= st.table.RowCount() || !docTableFinitePositive(height) {
		return
	}
	rows := st.table.RowCount()
	if len(st.customHeights) != rows {
		next := make([]float32, rows)
		copy(next, st.customHeights)
		st.customHeights = next
	}
	if len(st.heights) != rows {
		st.updateRowHeights()
	}
	minH := st.measureRowContentHeight(row)
	h := clampDocTableRowHeight(height, minH, &st.style)
	st.customHeights[row] = h
	st.heights[row] = h
}

func (st *docTableState) syncCustomSizesOnExternalChange(oldRows, oldCols, newRows, newCols int) {
	if oldCols != newCols || len(st.customWidths) != newCols {
		st.customWidths = nil
	}
	if oldRows != newRows || len(st.customHeights) != newRows {
		st.customHeights = nil
	}
	if oldRows != newRows || oldCols != newCols {
		st.drag = docTableDrag{}
	}
}

func insertFloatAt(s []float32, at int, v float32) []float32 {
	if len(s) == 0 {
		return nil
	}
	at = max(0, min(at, len(s)))
	out := make([]float32, len(s)+1)
	copy(out, s[:at])
	out[at] = v
	copy(out[at+1:], s[at:])
	return out
}

func deleteFloatAt(s []float32, at int) []float32 {
	if len(s) == 0 || at < 0 || at >= len(s) {
		return s
	}
	out := make([]float32, len(s)-1)
	copy(out, s[:at])
	copy(out[at:], s[at+1:])
	return out
}

func (st *docTableState) remapInsertRow(at int) {
	if len(st.customHeights) > 0 {
		st.customHeights = insertFloatAt(st.customHeights, at, 0)
	}
	st.drag = docTableDrag{}
}

func (st *docTableState) remapDeleteRow(at int) {
	if len(st.customHeights) > 0 {
		st.customHeights = deleteFloatAt(st.customHeights, at)
	}
	st.drag = docTableDrag{}
}

func (st *docTableState) remapInsertCol(at int) {
	if len(st.customWidths) > 0 {
		st.customWidths = insertFloatAt(st.customWidths, at, 0)
	}
	st.drag = docTableDrag{}
}

func (st *docTableState) remapDeleteCol(at int) {
	if len(st.customWidths) > 0 {
		st.customWidths = deleteFloatAt(st.customWidths, at)
	}
	st.drag = docTableDrag{}
}

func (st *docTableState) remapGrowTo(rows, cols int) {
	if len(st.customWidths) > 0 && len(st.customWidths) < cols {
		next := make([]float32, cols)
		copy(next, st.customWidths)
		st.customWidths = next
	}
	if len(st.customHeights) > 0 && len(st.customHeights) < rows {
		next := make([]float32, rows)
		copy(next, st.customHeights)
		st.customHeights = next
	}
	st.drag = docTableDrag{}
}

// renderResizeHandles places narrow 6 DIP hit strips centered on every row
// and column boundary (including the outer right and bottom edges) inside the
// unclipped tableHost. Commit order gives columns deterministic priority over
// rows at internal intersections, and the outer bottom-right corner priority
// over both.
func (st *docTableState) renderResizeHandles(c *ui.Context, p uikit.Palette, total, totalH float32) {
	if st.table == nil {
		return
	}
	rows, cols := st.table.RowCount(), st.table.Columns()
	if rows == 0 || cols == 0 || len(st.widths) != cols || len(st.heights) != rows {
		return
	}
	switch st.drag.kind {
	case docTableDragCol:
		if st.drag.col < 0 || st.drag.col >= cols {
			st.drag = docTableDrag{}
		}
	case docTableDragRow:
		if st.drag.row < 0 || st.drag.row >= rows {
			st.drag = docTableDrag{}
		}
	case docTableDragCorner:
		if st.drag.col != cols-1 || st.drag.row != rows-1 {
			st.drag = docTableDrag{}
		}
	}

	y := float32(1)
	for r := 0; r < rows; r++ {
		if r > 0 {
			y++
		}
		y += st.heights[r]
		yEdge := y + 0.5
		row := r
		h := ui.Box(c).Key(fmt.Sprintf("doc-table-row-resize:%d", row)).
			Absolute().Left(0).Top(yEdge - docTableResizeHalf).
			Width(total + 2).Height(docTableResizeGrip).
			Cursor(ui.CursorResizeRow).Role(ui.RoleNone).KeepFocus().
			Label(fmt.Sprintf("Resize row %d", row+1))
		active := st.handleRowDrag(h, row)
		hovered := h.Hovered()
		h.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if hovered || active {
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y + rect.H/2 - 1, W: rect.W, H: 2}, p.Accent, 0)
			}
		})
	}

	x := float32(1)
	for col := 0; col < cols; col++ {
		if col > 0 {
			x++
		}
		x += st.widths[col]
		xEdge := x + 0.5
		ci := col
		h := ui.Box(c).Key(fmt.Sprintf("doc-table-col-resize:%d", ci)).
			Absolute().Left(xEdge - docTableResizeHalf).Top(0).
			Width(docTableResizeGrip).Height(totalH + 2).
			Cursor(ui.CursorResizeColumn).Role(ui.RoleNone).KeepFocus().
			Label(fmt.Sprintf("Resize column %d", ci+1))
		active := st.handleColDrag(h, ci)
		hovered := h.Hovered()
		h.Draw(func(painter *ui.Painter, rect ui.Rect) {
			if hovered || active {
				painter.Fill(ui.Rect{X: rect.X + rect.W/2 - 1, Y: rect.Y, W: 2, H: rect.H}, p.Accent, 0)
			}
		})
	}

	xEdge := 1 + total + 0.5
	yEdge := 1 + totalH + 0.5
	corner := ui.Box(c).Key("doc-table-corner-resize").
		Absolute().Left(xEdge - docTableResizeHalf).Top(yEdge - docTableResizeHalf).
		Width(docTableResizeGrip).Height(docTableResizeGrip).
		Cursor(ui.CursorResizeNWSE).Role(ui.RoleNone).KeepFocus().
		Label("Resize table corner")
	active := st.handleCornerDrag(corner, rows-1, cols-1)
	hovered := corner.Hovered()
	corner.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if hovered || active {
			painter.Fill(ui.Rect{X: rect.X + rect.W/2 - 1, Y: rect.Y, W: 2, H: rect.H/2 + 1}, p.Accent, 0)
			painter.Fill(ui.Rect{X: rect.X, Y: rect.Y + rect.H/2 - 1, W: rect.W/2 + 1, H: 2}, p.Accent, 0)
		}
	})
}

func (st *docTableState) handleColDrag(h ui.Element, col int) bool {
	dx, _, held := h.Dragged()
	if held {
		if st.drag.kind != docTableDragCol || st.drag.col != col {
			st.drag = docTableDrag{
				kind:   docTableDragCol,
				col:    col,
				startW: st.widths[col],
			}
		}
		if dx != 0 {
			st.drag.totalDX += dx
			if w, ok := docTableClampDragColWidth(st.drag.startW, st.drag.totalDX, &st.style); ok {
				st.resizeColumn(col, w)
			}
		}
		return true
	}
	if st.drag.kind == docTableDragCol && st.drag.col == col {
		st.drag = docTableDrag{}
	}
	return false
}

func (st *docTableState) handleRowDrag(h ui.Element, row int) bool {
	_, dy, held := h.Dragged()
	if held {
		if st.drag.kind != docTableDragRow || st.drag.row != row {
			st.drag = docTableDrag{
				kind:   docTableDragRow,
				row:    row,
				startH: st.heights[row],
			}
		}
		if dy != 0 {
			st.drag.totalDY += dy
			if h, ok := st.clampDragRowHeight(row, st.drag.startH, st.drag.totalDY); ok {
				st.resizeRow(row, h)
			}
		}
		return true
	}
	if st.drag.kind == docTableDragRow && st.drag.row == row {
		st.drag = docTableDrag{}
	}
	return false
}

func (st *docTableState) handleCornerDrag(h ui.Element, row, col int) bool {
	dx, dy, held := h.Dragged()
	if held {
		if st.drag.kind != docTableDragCorner || st.drag.row != row || st.drag.col != col {
			st.drag = docTableDrag{
				kind:   docTableDragCorner,
				row:    row,
				col:    col,
				startW: st.widths[col],
				startH: st.heights[row],
			}
		}
		if dx != 0 {
			st.drag.totalDX += dx
			if w, ok := docTableClampDragColWidth(st.drag.startW, st.drag.totalDX, &st.style); ok {
				st.resizeColumn(col, w)
			}
		}
		if dy != 0 {
			st.drag.totalDY += dy
			if h, ok := st.clampDragRowHeight(row, st.drag.startH, st.drag.totalDY); ok {
				st.resizeRow(row, h)
			}
		}
		return true
	}
	if st.drag.kind == docTableDragCorner && st.drag.row == row && st.drag.col == col {
		st.drag = docTableDrag{}
	}
	return false
}
