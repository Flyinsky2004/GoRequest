package desktop

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/capture"
	"gorequest/internal/desktop/uikit"
)

// GR62-C capture results layout: the header access summary (UX10), the
// record-summary search (UX11), and the compact row / adjustable detail split
// (UX12). All state lives on the window's capture controller; nothing here is
// persisted or shared across windows.

const (
	// gr62cDefaultDockPct is the factory share of the docked results area taken
	// by the record list. The height clamp raises it whenever the window is
	// short enough that 45% would hide the fifth compact row, so the default
	// 1320×860 window shows five rows and gives the detail the rest.
	gr62cDefaultDockPct float32 = 45
	// gr62cMinDockPct and gr62cMaxDockPct bound the stored share.
	gr62cMinDockPct float32 = 35
	gr62cMaxDockPct float32 = 75
	// gr62cCompactRowHeight is the fixed height of a two-line compact record
	// row (border box, so padding and border are included); a fixed height
	// keeps the acceptance number of visible rows stable.
	gr62cCompactRowHeight float32 = 48
	// gr62cRecordRowGap matches the record column's row gap.
	gr62cRecordRowGap float32 = 6
	// gr62cMinRecordsPaneHeight keeps five compact rows in the record pane,
	// with one extra gap of rounding margin for the split's committed DIPs.
	gr62cMinRecordsPaneHeight float32 = 5*gr62cCompactRowHeight + 5*gr62cRecordRowGap
	// gr62cMinDetailPaneHeight keeps the docked detail header and its first
	// region reachable; the pane scrolls for everything below it.
	gr62cMinDetailPaneHeight float32 = 180
)

// gr62cModeLabel localizes the access mode shown beside the capture title.
func gr62cModeLabel(m *gr53CaptureMessages, mode capture.Mode) string {
	switch mode {
	case capture.ModeTUN:
		return m.ModeTUN
	case capture.ModePassive:
		return m.ModePassive
	default:
		return m.ModeProxy
	}
}

// gr62cCaptureAccess decides the access line shown beside the title. A running
// proxy session shows the snapshot's real listen address together with the
// copy action. An idle, stopped or failed proxy draft shows only the configured
// port. Starting, stopping, offline archives, TUN and passive sessions show no
// address at all, so a stopped or draft value can never masquerade as a live
// listener.
func gr62cCaptureAccess(m *gr53CaptureMessages, m2 *gr62cCaptureMessages, ctrl *gr53CaptureController) (text, addr string) {
	if ctrl == nil || ctrl.archive != nil {
		return "", ""
	}
	if ctrl.selectedMode() != capture.ModeProxy {
		return "", ""
	}
	state := ctrl.displayState()
	if state == capture.Running {
		addr = strings.TrimSpace(ctrl.snapshot.ListenAddr)
		if addr == "" {
			return "", ""
		}
		return fmt.Sprintf(m.ListenAddrActiveFmt, addr), addr
	}
	switch state {
	case "", capture.Stopped, capture.Failed:
		return fmt.Sprintf(m2.ConfiguredPortFmt, ctrl.displayListenPort()), ""
	}
	return "", ""
}

// gr62cRenderAccessInline draws the access line inside the wide title row.
func (a *App) gr62cRenderAccessInline(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	text, addr := gr62cCaptureAccess(m, a.gr62cMsg(), ctrl)
	if text == "" {
		return
	}
	col := p.Muted
	if addr != "" {
		col = p.Success
	}
	ui.Text(c, text).Font("monospace").FontSize(11).FontWeight(600).TextColor(col).
		MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").Tooltip(text)
	if addr != "" {
		a.copyAddrIconButton(c, p, m, addr)
	}
}

// gr62cRenderAccessRow draws the access line on its own compact-header row,
// keeping the copy action next to the value instead of at the row's far edge.
func (a *App) gr62cRenderAccessRow(c *ui.Context, p uikit.Palette, m *gr53CaptureMessages, ctrl *gr53CaptureController) {
	text, addr := gr62cCaptureAccess(m, a.gr62cMsg(), ctrl)
	if text == "" {
		return
	}
	col := p.Muted
	if addr != "" {
		col = p.Success
	}
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(11).FontWeight(600).TextColor(col).
			MinWidth(0).Shrink(1).SingleLine().Ellipsis("…").Tooltip(text)
		if addr != "" {
			a.copyAddrIconButton(c, p, m, addr)
		}
		ui.Box(c).Grow(1)
	})
}

// gr62cNoRecordsNext is the mode-specific next step for an empty record list.
// The caller keeps the existing privacy sentence below it.
func gr62cNoRecordsNext(m2 *gr62cCaptureMessages, mode capture.Mode) string {
	switch mode {
	case capture.ModeTUN:
		return m2.NoRecordsTUN
	case capture.ModePassive:
		return m2.NoRecordsPassive
	default:
		return m2.NoRecordsProxy
	}
}

// gr62cMatches reports whether one record's visible summary contains q,
// ignoring case and surrounding spaces. Only metadata already shown in the
// row/detail is read: target, HTTP method/path/host, status code, DNS fields
// and the compact sniff summary. Raw payload bytes and cookies are never
// consulted, and no packet or detail extraction runs per record.
func gr62cMatches(rec capture.Record, q string) bool {
	return gr62cMatchesQuery(rec, strings.ToLower(strings.TrimSpace(q)))
}

// gr62cMatchesQuery is gr62cMatches with an already lower-cased, trimmed
// query, so a single scan does not normalize the query once per record.
func gr62cMatchesQuery(rec capture.Record, lowerQuery string) bool {
	q := lowerQuery
	if q == "" {
		return true
	}
	contains := func(s string) bool {
		return s != "" && strings.Contains(strings.ToLower(s), q)
	}
	if contains(rec.Target) {
		return true
	}
	if rec.StatusCode >= 100 && rec.StatusCode <= 599 {
		code := strconv.Itoa(rec.StatusCode)
		if contains(code) || contains("http "+code) {
			return true
		}
	}
	if s := rec.Sniff; s != nil {
		for _, v := range [...]string{
			s.Method, s.Path, s.Host, s.SNI, s.ALPN,
			s.Version, s.DNSType, s.DNSQuery, s.Summary,
		} {
			if contains(v) {
				return true
			}
		}
		if s.Method != "" || s.Path != "" {
			if contains(strings.TrimSpace(s.Method + " " + s.Path)) {
				return true
			}
		}
	}
	// The row's protocol badge is visible summary too: sniffed app protocol,
	// or the transport/tunnel protocol when nothing was sniffed.
	if rec.AppProto != capture.AppUnknown && contains(string(rec.AppProto)) {
		return true
	}
	if rec.Protocol != "" && contains(string(rec.Protocol)) {
		return true
	}
	return false
}

// gr62cReplayable reports whether the selected flow has plaintext HTTP data
// that can become an unsaved request draft. Encrypted tunnels never qualify,
// even if a stub or archive carries an exchange for their flow id.
func gr62cReplayable(ctrl *gr53CaptureController, exchange *capture.HTTPExchange) bool {
	if ctrl == nil || !ctrl.hasSelFlow || exchange == nil {
		return false
	}
	if gr59FlowIsEncrypted(ctrl.selFlow) {
		return false
	}
	if strings.TrimSpace(exchange.Method) == "" {
		return false
	}
	if strings.TrimSpace(exchange.URL) == "" && strings.TrimSpace(exchange.Host) == "" {
		return false
	}
	return true
}

// gr62cRenderOpenInRequests puts the replay handoff in the detail panel's
// fixed title area. The HTTP tab no longer draws its own copy, so exactly one
// "Open in Requests" action is visible at a time.
func (a *App) gr62cRenderOpenInRequests(c *ui.Context, m *gr53CaptureMessages, ctrl *gr53CaptureController, exchange *capture.HTTPExchange) {
	if !gr62cReplayable(ctrl, exchange) {
		return
	}
	if uikit.ActionCursor(ui.Button(c, m.InspectOpenInRequests).Disabled(a.ps == nil || a.ps.project == nil)).Clicked() {
		a.GR59CaptureOpenInRequests()
	}
}

const (
	// gr63DensityLabelPad keeps each density label away from its segment
	// edges, so the two halves stay visually separate and neither label is
	// clipped. gr63DensityMinCell bounds the Chinese pair, whose labels are
	// shorter than the comfortable English one.
	gr63DensityLabelPad   float32 = 14
	gr63DensityMinCell    float32 = 60
	gr63DensityTrackInset float32 = 2
)

// gr63DensitySwitchWidth is the explicit width two equal segments need for
// the current language: the longer label plus horizontal breathing room in
// each cell, and the segmented track's own inset. The view never shrinks the
// switch below this width, so neither label can be truncated.
func gr63DensitySwitchWidth(c *ui.Context, m2 *gr62cCaptureMessages) float32 {
	measure := func(label string) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: label, Size: 13, Weight: 600})
		return w
	}
	cell := max(measure(m2.DensityCompact), measure(m2.DensityComfortable)) + 2*gr63DensityLabelPad
	cell = max(cell, gr63DensityMinCell)
	return 2*cell + 2*gr63DensityTrackInset
}

// gr63DensitySwitchElement builds the compact/comfortable switch and returns
// its track. The view entry point keeps gr62cRenderDensitySwitch's original
// signature; tests use the returned element to check the reserved width.
func (a *App) gr63DensitySwitchElement(c *ui.Context, p uikit.Palette, ctrl *gr53CaptureController) ui.Element {
	m2 := a.gr62cMsg()
	idx := 0
	if ctrl != nil && ctrl.density == 1 {
		idx = 1
	}
	seg, changed := uikit.Segments(c, p, &idx, []uikit.TabEntry{
		{Label: m2.DensityCompact},
		{Label: m2.DensityComfortable},
	})
	seg.Width(gr63DensitySwitchWidth(c, m2)).Shrink(0)
	if changed && ctrl != nil {
		ctrl.density = idx
	}
	return seg
}

// gr62cRenderDensitySwitch is the explicit compact/comfortable row switch.
// The controller remembers the user's choice for the window's lifetime; the
// view never forces a density back after the first frame.
func (a *App) gr62cRenderDensitySwitch(c *ui.Context, p uikit.Palette, ctrl *gr53CaptureController) {
	a.gr63DensitySwitchElement(c, p, ctrl)
}

// gr62cClampDockPct returns the record-pane share handed to the splitter. The
// split shares the measured height (minus the divider); the clamp keeps the
// record pane tall enough for five compact rows and the docked detail tall
// enough to stay operable. A window too short for both minimums falls back to
// an even split, where each pane still scrolls. The value is temporary: the
// stored preference is updated only from a real divider move.
func gr62cClampDockPct(pref, splitHeight float32) float32 {
	pref = gr62cClampDockPref(pref)
	panes := splitHeight - 1
	if panes <= 0 {
		return pref
	}
	maxShare := (panes - gr62cMinDetailPaneHeight) / panes * 100
	minShare := gr62cMinRecordsPaneHeight / panes * 100
	if maxShare < 0 {
		maxShare = 0
	}
	if minShare > 100 {
		minShare = 100
	}
	if minShare > maxShare {
		return 50
	}
	if pref < minShare {
		return minShare
	}
	if pref > maxShare {
		return maxShare
	}
	return pref
}

// gr62cClampDockPref bounds the stored record-pane share.
func gr62cClampDockPref(v float32) float32 {
	if v < gr62cMinDockPct {
		return gr62cMinDockPct
	}
	if v > gr62cMaxDockPct {
		return gr62cMaxDockPct
	}
	return v
}

// gr62cApplyDockMove folds a divider move into the stored share as a delta, so
// a temporary height clamp never becomes the preference.
func gr62cApplyDockMove(pref, passed, moved float32) float32 {
	return gr62cClampDockPref(pref + (moved - passed))
}
