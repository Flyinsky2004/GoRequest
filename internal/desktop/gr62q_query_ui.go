package desktop

import (
	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

// GR62-Q view helpers: the URL-inline parameters are drawn as the first rows
// of the existing Params table. A caption names the source, so the rows are
// distinguishable from the extra parameters without a second table or a map
// round-trip of the URL.

// gr62qSectionCaptionHeight is the caption row height in DIPs; captions are
// part of the scroll content so a long list keeps them with its group.
const gr62qSectionCaptionHeight float32 = 24

// gr62qIssueLimit bounds how many undecodable-item hints are printed; the rest
// are summarized so a hostile or broken URL cannot stretch the pane.
const gr62qIssueLimit = 3

// gr62qKVPanelHeight is kvPanelHeight extended by the inline rows and their
// section captions, clamped to the same floor and ceiling so the panel still
// hugs its content and scrolls past the ceiling.
func gr62qKVPanelHeight(explicitRows, inlineRows int) float32 {
	rows := explicitRows + inlineRows
	if rows < 0 {
		rows = 0
	}
	h := float32(rows)*kvRowHeight + kvPanelInset
	if inlineRows > 0 {
		h += 2 * gr62qSectionCaptionHeight
	}
	if h < kvPanelFloor {
		return kvPanelFloor
	}
	if h > kvPanelCeil {
		return kvPanelCeil
	}
	return h
}

// gr62qSectionCaption draws one muted group heading inside the Params panel.
func gr62qSectionCaption(c *ui.Context, p uikit.Palette, label string, urlSource bool) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Height(gr62qSectionCaptionHeight).Padding(0, 8).Children(func() {
		if urlSource {
			ui.Icon(c, uikit.IconLink).FontSize(11).TextColor(p.Faint)
		}
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(p.Muted).SingleLine()
	})
}

// gr62qInlineSection renders the source caption and every URL-inline row.
// firstExtraID is the first extra row's key, so Tab from the last inline value
// continues into the extra table.
func (a *App) gr62qInlineSection(c *ui.Context, t *ui.Theme, tab *Tab, proj *gr62qProjection, firstExtraID string) {
	if proj == nil || len(proj.rows) == 0 {
		return
	}
	p := uikit.PaletteFor(t)
	gr62qSectionCaption(c, p, a.gr62qMsg().InlineSection, true)
	for i, row := range proj.rows {
		nextID := firstExtraID
		if i+1 < len(proj.rows) {
			nextID = proj.rows[i+1].ID
		}
		prevID := ""
		if i > 0 {
			prevID = proj.rows[i-1].ID
		}
		a.gr62qInlineRow(c, t, tab, proj, row, prevID, nextID)
	}
}

// gr62qInlineRow draws one editable URL-inline parameter. Its key/value edits
// rewrite only this raw fragment of tab.URL; there is no Enabled checkbox and
// no drag handle because the URL owns membership and order.
func (a *App) gr62qInlineRow(c *ui.Context, t *ui.Theme, tab *Tab, proj *gr62qProjection, row *gr62qRow, prevID, nextID string) {
	m := a.msg()
	gm := a.gr62qMsg()
	p := uikit.PaletteFor(t)
	r := ui.Row(c).Key(row.ID).Height(kvRowHeight).Gap(8).AlignItems(ui.Center).FillWidth().Padding(0, 8)
	if r.Hovered() {
		r.Background(p.Hover)
	}
	r.Children(func() {
		marker := ui.Box(c).Width(14).Height(24).Center()
		marker.Children(func() {
			ui.Icon(c, uikit.IconLink).FontSize(12).TextColor(p.Faint)
		})
		marker.Tooltip(gm.InlineRowTip)
		// Keep the 16-wide checkbox column of the extra rows empty so the Key
		// and Value cells of both groups stay aligned.
		ui.Box(c).Width(16)
		keyPh, valPh := kvCellPlaceholders(m, false)
		keyEl := ui.Autocomplete(c, &row.Name, suggestionsFor(kvQuery)).Width(200).Placeholder(keyPh)
		if tab.kvFocusID == row.ID && !tab.kvFocusVal {
			keyEl.Focus()
			tab.kvFocusID = ""
		}
		keyEl.OnShortcut(0, ui.KeyTab, func() { tab.kvFocus(row.ID, true) })
		keyEl.OnShortcut(ui.Shift, ui.KeyTab, func() { tab.kvFocusPrevRowValue(prevID) })
		if keyEl.Changed() {
			gr62qApplyInlineEdit(tab, proj, row)
		}
		valEl := ui.Autocomplete(c, &row.Value, nil).Grow(1).Placeholder(valPh)
		if tab.kvFocusID == row.ID && tab.kvFocusVal {
			valEl.Focus()
			tab.kvFocusID = ""
		}
		valEl.OnShortcut(0, ui.KeyTab, func() { tab.kvFocusNextRowKey(nextID) })
		valEl.OnShortcut(ui.Shift, ui.KeyTab, func() { tab.kvFocus(row.ID, false) })
		valEl.OnShortcut(0, ui.KeyEnter, func() { tab.kvFocusNextRowKey(nextID) })
		if valEl.Changed() {
			gr62qApplyInlineEdit(tab, proj, row)
		}
		if uikit.ActionCursor(ui.Button(c, "✕")).Clicked() {
			gr62qDeleteInlineRow(tab, proj, row)
		}
	})
}

// gr62qIssueHints reports URL-inline items whose percent-encoding cannot be
// decoded. The items stay visible and editable; the hint explains that the
// raw text is kept until the row is repaired.
func (a *App) gr62qIssueHints(c *ui.Context, t *ui.Theme, proj *gr62qProjection) {
	if proj == nil {
		return
	}
	var bad []int
	for i, it := range proj.parts.Items {
		if it.Raw != "" && it.Err != nil {
			bad = append(bad, i)
		}
	}
	if len(bad) == 0 {
		return
	}
	gm := a.gr62qMsg()
	p := uikit.PaletteFor(t)
	errColor := uikit.MethodColor("DELETE", p)
	shown := bad
	if len(shown) > gr62qIssueLimit {
		shown = shown[:gr62qIssueLimit]
	}
	for _, i := range shown {
		it := proj.parts.Items[i]
		text := translate(gm.InlineParseIssue, i+1, it.Raw)
		ui.Text(c, text).FontSize(12).TextColor(errColor).Padding(2, 8).SingleLine().Tooltip(text)
	}
	if len(bad) > gr62qIssueLimit {
		more := translate(gm.MoreIssues, len(bad)-gr62qIssueLimit)
		ui.Text(c, more).FontSize(12).TextColor(errColor).Padding(2, 8).SingleLine().Tooltip(more)
	}
}

// gr62qScopeHint tells the user, while Text or Raw Encoded mode is open, that
// those editors only cover the extra rows and the URL still holds inline
// parameters that are not part of the buffer.
func (a *App) gr62qScopeHint(c *ui.Context, t *ui.Theme, proj *gr62qProjection) {
	if proj == nil {
		return
	}
	n := 0
	for _, it := range proj.parts.Items {
		if it.Raw != "" {
			n++
		}
	}
	if n == 0 {
		return
	}
	p := uikit.PaletteFor(t)
	text := translate(a.gr62qMsg().TextModeScope, n)
	ui.Text(c, text).FontSize(11).TextColor(p.Muted).Padding(2, 8).SingleLine().Tooltip(text)
}
