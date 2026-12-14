package desktop

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/desktop/uikit"
)

// GR62-R response-panel pieces: the attempt provenance line, the pre-send
// "not sent this time" panel, and the transient expand/restore toggle. They
// are rendered only through responseView so the response body keeps using the
// one real rendering path (editor / JSON tree / binary inspector).

// gr62rFrame is the per-frame evaluation of the tab's provenance state: the
// live edit digest and everything derived from it, computed once per frame so
// a large body is hashed once even when several indicators render.
type gr62rFrame struct {
	sig     gr62rSig
	issue   *gr62rIssue
	changed bool
}

func gr62rFrameFor(tab *Tab) gr62rFrame {
	st := gr62rOf(tab)
	if st == nil {
		return gr62rFrame{}
	}
	// Hash the edit inputs only when a derived indicator can actually show:
	// a scoped pre-send issue, or the stale marker over a visible response.
	// A fresh tab with neither never pays for the body digest.
	if st.issue == nil && !(st.hasShown && tab.Resp != nil) {
		return gr62rFrame{}
	}
	sig := st.signature(tab)
	return gr62rFrame{
		sig:     sig,
		issue:   st.issueAt(sig),
		changed: st.changedAt(sig),
	}
}

// gr62rRenderProvenance draws the line that names the send behind the visible
// response: method, redacted path and time. While a newer send is in flight
// the retained body is explicitly tagged as the previous response; after an
// edit that would change the request, the line adds the stale marker.
func (a *App) gr62rRenderProvenance(c *ui.Context, tab *Tab, frame gr62rFrame, p uikit.Palette) {
	st := gr62rOf(tab)
	if st == nil || !st.hasShown || frame.issue != nil {
		return
	}
	if tab.Resp == nil {
		// Provenance names a response; a bare execution error is not one.
		return
	}
	if tab.Sending && tab.sse != nil && tab.sse.opened {
		// A connected event stream is the live body, not the retained one.
		return
	}
	gm := a.gr62rMsg()
	shown := st.shown
	ui.Row(c).FillWidth().Gap(10).Padding(2, 10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(gm.ResponseFromFmt, shown.method, shown.path,
			shown.at.Format("2006-01-02 15:04:05"))).
			FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Grow(1)
		switch {
		case tab.Sending:
			ui.Text(c, gm.PreviousResponse).FontSize(11).TextColor(p.Muted).SingleLine()
		case frame.changed:
			ui.Text(c, gm.ModifiedResponse).FontSize(11).TextColor(p.Warning).SingleLine()
		}
	})
}

// gr62rIssueReason returns the localized, user-actionable reason for a pre-send
// failure. Only the URL case names a concrete fragment; every other error keeps
// the generic hint and its redacted detail behind the disclosure.
func (a *App) gr62rIssueReason(issue *gr62rIssue) string {
	gm := a.gr62rMsg()
	switch {
	case issue == nil:
		return ""
	case issue.port != "":
		return fmt.Sprintf(gm.InvalidPortFmt, issue.port)
	case issue.urlErr:
		return gm.InvalidURLHint
	default:
		return gm.NotSentHint
	}
}

// gr62rRenderIssue shows the pre-send validation panel in the response area.
// The request never connected, so the panel names that state instead of
// reusing the retained response or its Retry entry; the safe, redacted
// technical detail stays available on demand. issue is the already-scoped
// value from the frame, so this renderer never re-derives the edit digest.
func (a *App) gr62rRenderIssue(c *ui.Context, t *ui.Theme, tab *Tab, issue *gr62rIssue) {
	if issue == nil {
		return
	}
	st := gr62rOf(tab)
	gm := a.gr62rMsg()
	p := uikit.PaletteFor(t)
	ui.Column(c).Grow(1).FillWidth().Padding(14, 16).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, gm.NotSent).FontSize(14).FontWeight(600).TextColor(p.Warning)
			ui.Text(c, issue.at.Format("15:04:05")).FontSize(11).
				FontFeatures("tnum").TextColor(p.Muted)
		})
		ui.Text(c, a.gr62rIssueReason(issue)).FontSize(13).TextColor(p.Text).MaxWidth(560)
		if issue.urlErr && issue.port == "" {
			ui.Text(c, gm.NotSentHint).FontSize(12).TextColor(p.Muted)
		}
		if issue.detail == "" {
			return
		}
		label := gm.TechnicalDetails
		if st != nil && st.detailOpen {
			label = gm.HideTechnicalDetails
		}
		btn := uikit.ActionCursor(ui.Button(c, label)).Shrink(0)
		if btn.Clicked() && st != nil {
			st.detailOpen = !st.detailOpen
		}
		if st != nil && st.detailOpen {
			ui.Scroll(c).MaxWidth(600).MaxHeight(160).Children(func() {
				ui.Text(c, issue.detail).FontSize(11).Font("monospace").Selectable().TextColor(p.Muted)
			})
		}
	})
}

// gr62rRenderURLHint shows the localized invalid-address hint directly below
// the URL row, the field the user must fix. Non-URL failures render nothing
// here so an unrelated error is never blamed on the address. It reads the
// frame's already-scoped issue and never re-derives the edit digest.
func (a *App) gr62rRenderURLHint(c *ui.Context, t *ui.Theme, tab *Tab, frame gr62rFrame) {
	issue := frame.issue
	if issue == nil || !issue.urlErr {
		return
	}
	p := uikit.PaletteFor(t)
	ui.Row(c).Gap(4).Padding(0, 2).Children(func() {
		ui.Text(c, a.gr62rIssueReason(issue)).FontSize(12).TextColor(p.Danger).SingleLine()
	})
}

// gr62rRenderExpandToggle is the accessible, tooltip-labeled response-height
// toggle. It flips only the tab's transient expanded flag: the stored split
// preference, config and the splitter's own ratio handling are untouched.
func (a *App) gr62rRenderExpandToggle(c *ui.Context, p uikit.Palette, tab *Tab) {
	st := gr62rOf(tab)
	if st == nil {
		return
	}
	gm := a.gr62rMsg()
	label := gm.ExpandResponse
	ic := gr62rIconExpand
	if st.expanded {
		label = gm.RestoreLayout
		ic = gr62rIconRestore
	}
	if b := uikit.IconButton(c, p, ic, label).Label(label).Cursor(ui.CursorPointer); b.Clicked() {
		st.expanded = !st.expanded
	}
}

// GR62-R icons on the same 24×24 grid and stroke rules as uikit's set. They are
// defined here because the card must not edit uikit/icons.go; ParseSVG returns
// nil on malformed markup, which IconButton simply draws as no glyph.
var gr62rIconExpand = gr62rSVG(`<polyline points="15 3 21 3 21 9"/><polyline points="9 21 3 21 3 15"/><line x1="21" y1="3" x2="14" y2="10"/><line x1="3" y1="21" x2="10" y2="14"/>`)
var gr62rIconRestore = gr62rSVG(`<polyline points="4 14 10 14 10 20"/><polyline points="20 10 14 10 14 4"/><line x1="14" y1="10" x2="21" y2="3"/><line x1="3" y1="21" x2="10" y2="14"/>`)

func gr62rSVG(body string) *ui.SVG {
	const open = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">`
	const close = `</svg>`
	svg, err := ui.ParseSVG([]byte(open + body + close))
	if err != nil {
		return nil
	}
	return svg
}
