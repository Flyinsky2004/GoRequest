package desktop

import (
	"fmt"
	"os"
	"strings"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
)

// largeResponseThreshold is the point (2 MB) past which the response body is
// shown as plain text instead of a syntax-highlighted, foldable JSON tree, so a
// big response cannot stall rendering (§5.9).
const largeResponseThreshold = 2 << 20

// JSON tree collapse/expand chevron metrics. The chevron gets a compact square
// hit target close to the row's text height instead of the theme button's wide
// padding (which made a single glyph float in a large box). Non-container rows
// reserve the same width and height so keys stay in one aligned column, row to
// row. Kept as constants so the container toggle and the placeholder cannot
// drift apart.
const (
	jsonTreeToggleSize  float32 = 20 // square hit target (px) for the chevron
	jsonTreeToggleGlyph float32 = 16 // SVG chevron size (px); visibly larger than the 12px row text
)

// Accessible labels (also used by tests to locate the toggle) for the
// expanded / collapsed state of a container row.
const (
	jsonTreeToggleExpandedLabel  = "json-tree-toggle:expanded"
	jsonTreeToggleCollapsedLabel = "json-tree-toggle:collapsed"
)

// headerRow is one response header line shown read-only. Duplicate names stay
// as separate rows and are never collapsed into a map that would drop them.
type headerRow struct {
	Name      string
	Value     string
	Sensitive bool
}

// sensitiveHeader reports whether a response header's value must be masked
// before display, so switching between Body and Headers never leaks
// Authorization or Set-Cookie.
func sensitiveHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "authorization", "proxy-authorization", "set-cookie", "cookie":
		return true
	}
	return false
}

// headerRows flattens a response's ordered headers for display, preserving
// duplicates and masking sensitive values.
func headerRows(res *core.ExecResult) []headerRow {
	if res == nil {
		return nil
	}
	rows := make([]headerRow, 0, len(res.Headers))
	for _, h := range res.Headers {
		name, val := h[0], h[1]
		sensitive := sensitiveHeader(name)
		if sensitive {
			val = "***"
		}
		rows = append(rows, headerRow{Name: name, Value: val, Sensitive: sensitive})
	}
	return rows
}

// responseBodyIsJSON reports whether the response body was valid JSON, which
// Execute records by populating Pretty.
func responseBodyIsJSON(res *core.ExecResult) bool {
	return res != nil && res.Pretty != ""
}

// responseBodyText returns only the response body for the Pretty/Raw toggle:
// Pretty uses the pre-parsed indented JSON, Raw the original bytes. It never
// contains headers or the status line, and never appends a truncation notice,
// so the body stays valid JSON/text.
func responseBodyText(res *core.ExecResult, raw bool) string {
	if res == nil {
		return ""
	}
	if !raw && res.Pretty != "" {
		return res.Pretty
	}
	return string(res.Body)
}

// responseBytesForSave returns the exact byte slice to write when saving a
// response to disk. Binary responses and Raw mode always preserve the exact
// raw bytes (res.Body) without UTF-8 conversion or formatting.
func responseBytesForSave(res *core.ExecResult, raw bool) []byte {
	if res == nil {
		return nil
	}
	if res.IsBinary || raw || res.Pretty == "" {
		return res.Body
	}
	return []byte(res.Pretty)
}

// defaultSaveFilename returns the suggested filename for saving a response.
func defaultSaveFilename(res *core.ExecResult) string {
	if res != nil && strings.TrimSpace(res.SuggestedFilename) != "" {
		return strings.TrimSpace(res.SuggestedFilename)
	}
	if res != nil && res.IsBinary {
		return "response.bin"
	}
	if responseBodyIsJSON(res) {
		return "response.json"
	}
	return "response.txt"
}

// saveResponseToPath writes a response payload to destPath, preserving raw
// binary bytes when res.IsBinary or raw is true.
func saveResponseToPath(res *core.ExecResult, raw bool, destPath string) error {
	if res == nil {
		return fmt.Errorf("no response to save")
	}
	if strings.TrimSpace(destPath) == "" {
		return fmt.Errorf("destination path is empty")
	}
	data := responseBytesForSave(res, raw)
	return os.WriteFile(destPath, data, 0o644)
}

// truncationNotice returns the out-of-band truncation message, empty when the
// response was not truncated. It is shown beside the status, never inside the
// body editor.
func truncationNotice(res *core.ExecResult) string {
	if res != nil && res.Truncated {
		return "[truncated at 32 MB]"
	}
	return ""
}

// transferSizeSummary returns a human-readable comparison of wire transfer
// bytes vs decompressed body bytes when the response was compressed or when
// transfer size differs from body size.
func transferSizeSummary(res *core.ExecResult, nm *networkMessages) string {
	if res == nil || nm == nil {
		return ""
	}
	if res.TransferSize <= 0 {
		return ""
	}
	if !res.Decompressed && res.TransferSize == res.BodySize && res.ContentEncoding == "" {
		return ""
	}
	enc := res.ContentEncoding
	if enc == "" {
		enc = "identity"
	}
	return fmt.Sprintf(nm.TransferVsBodyFmt,
		formatByteSize(res.TransferSize),
		formatByteSize(res.BodySize),
		enc,
	)
}

// isCanceledErr reports whether a request error was a user cancellation.
func isCanceledErr(msg string) bool { return strings.Contains(msg, "canceled") }

// responseView draws the response panel: one wrapping tool row whose first
// position is the status group (status-code capsule, protocol, duration and
// size as rolling tabular figures, plus wire vs decompressed size and
// redirect/TLS badges), followed by the Body/Headers/Cookies/Network view
// switch and find/copy/save. The row ends with one right-aligned terminal
// action group holding the expand/restore toggle and, when the body format
// applies, the Pretty/Raw/Tree switch in that order, so the format switch
// stays the last control at the pane's right edge. The Cookies view carries
// the project Cookie Jar entry and the Network view carries the Network/TLS
// settings entry, so there is no second settings row. Below it: a send
// progress line and skeleton while a request is in flight, an inline error
// with a Retry pill, and the body as a read-only code view, interactive JSON
// tree, or binary inspector.
func (a *App) responseView(c *ui.Context, t *ui.Theme, tab *Tab) {
	// Direct callers (and tests) evaluate the provenance frame here; requestView
	// computes one frame per pass and hands it to gr62rResponseView, so a
	// request frame hashes the edit inputs at most once.
	a.gr62rResponseView(c, t, tab, gr62rFrameFor(tab))
}

// gr62rResponseView is responseView with the provenance frame already
// evaluated, so one request pass never derives the edit digest twice.
func (a *App) gr62rResponseView(c *ui.Context, t *ui.Theme, tab *Tab, frame gr62rFrame) {
	m := a.msg()
	nm := a.networkMsg()
	p := uikit.PaletteFor(t)
	ps := a.ps
	if tab != nil && tab.Owner != nil {
		ps = tab.Owner
	}
	jar := a.cookieJarFor(ps)

	ui.Column(c).Grow(1).FillHeight().Background(p.BG).Children(func() {
		// One wrapping tool row. The status group is its first child, so the
		// status capsule, protocol, duration and size keep the leading position
		// on the first line at every width; the view switch, find and copy/save
		// follow in reading order. The row ends with one terminal group — the
		// expand/restore toggle, then the body-format switch — whose automatic
		// left margin takes the line's free space, so the group sits at the
		// right edge and, when the wrapping row moves it to its own line at a
		// narrow width, right-aligns there too instead of overflowing. There is
		// no second settings row: the Cookie Jar lives in the Cookies view and
		// the Network/TLS settings live inside the Network view, so neither can
		// push the status off its anchor.
		ui.Row(c).FillWidth().Wrap().Gap(8).Padding(6, 10).AlignItems(ui.Center).
			BorderWidth(1, 0, 0, 0).BorderColor(p.Hairline).Children(func() {
			// Status elements are direct children (not one non-wrapping group)
			// so a long status can wrap at narrow widths without overflowing.
			a.responseStatus(c, tab, m, p, frame.issue)
			if tab.Resp != nil && !tab.Sending && tab.RespErr == "" && frame.issue == nil &&
				tab.Resp.Stream != nil &&
				tab.Resp.Stream.Phase != core.StreamPhaseCompleted {
				// A canceled, timed-out or disconnected stream keeps its events;
				// this offers a truthful retry without hiding what arrived.
				if b := uikit.IconButton(c, p, uikit.IconRetry, m.Retry).Label(m.Retry).Cursor(ui.CursorPointer); b.Clicked() {
					a.trySend(tab)
				}
			}
			showRespTools := tab.Resp != nil && !tab.Sending && tab.RespErr == "" && frame.issue == nil
			if showRespTools {
				uikit.NativeSegmented(c, &tab.RespSection, m.BodySection, m.HeadersSection,
					cookieSectionLabel(nm, jar.Count()), nm.NetworkSection)
				if tab.RespSection == 0 && !tab.Resp.IsBinary {
					if b := uikit.IconButton(c, p, uikit.IconSearch, m.FindPlaceholder).Label(m.FindPlaceholder).Cursor(ui.CursorPointer); b.Clicked() {
						tab.respFindOpen = !tab.respFindOpen
						if tab.respFindOpen {
							tab.respFindFocus = true
						}
					}
				}
				ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					if b := uikit.IconButton(c, p, uikit.IconCopy, m.CopyResponse).Label(m.CopyResponse).Cursor(ui.CursorPointer); b.Clicked() {
						a.copyToClipboard(c, responseBodyText(tab.Resp, tab.RespRawIdx == 1))
					}
					if b := uikit.IconButton(c, p, uikit.IconFile, m.SaveResponse).Label(m.SaveResponse).Cursor(ui.CursorPointer); b.Clicked() {
						a.saveResponse(tab)
					}
				})
			}
			// GR62-R: the expand/restore toggle and the body-format switch form
			// one terminal group. Its automatic left margin takes the line's free
			// space, so the group hugs the pane's right edge; the toggle leads,
			// keeping the format switch the row's last control. The toggle renders
			// in every state (an expanded pane survives an error or an empty
			// response); the format switch only where a body format applies.
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Margin(0, 0, 0, ui.Auto).Children(func() {
				a.gr62rRenderExpandToggle(c, p, tab)
				if showRespTools && tab.RespSection == 0 && !tab.Resp.IsBinary && tab.Resp.Stream == nil {
					if responseBodyIsJSON(tab.Resp) && tab.Resp.BodySize <= largeResponseThreshold {
						uikit.NativeSegmented(c, &tab.RespRawIdx, m.Pretty, m.Raw, nm.TreeMode)
					} else {
						if tab.RespRawIdx > 1 {
							tab.RespRawIdx = 0
						}
						uikit.NativeSegmented(c, &tab.RespRawIdx, m.Pretty, m.Raw)
					}
				}
			})
		})

		// GR62-R: name the send behind the retained response, and tag it as the
		// previous one while a newer send runs or as stale after an edit.
		a.gr62rRenderProvenance(c, tab, frame, p)

		// In flight: progress line over the previous response at 40%, or a
		// skeleton when there is nothing yet.
		if tab.Sending {
			if tab.sse != nil && tab.sse.opened {
				// A connected event stream is live content, not a pending
				// request: show the events as they arrive instead of dimming a
				// previous response under a progress bar.
				a.responseBodyArea(c, t, tab, m, p)
				a.cookieJarModal(c, t, tab)
				a.networkSettingsModal(c, t, tab)
				return
			}
			uikit.SendProgress(c, p)
			if tab.Resp != nil {
				ui.Box(c).Grow(1).FillWidth().Opacity(0.4).Children(func() {
					a.responseBodyArea(c, t, tab, m, p)
				})
			} else {
				ui.Column(c).Grow(1).FillWidth().Children(func() {
					uikit.SkeletonLines(c, p, 12)
				})
			}
			a.cookieJarModal(c, t, tab)
			a.networkSettingsModal(c, t, tab)
			return
		}

		// GR62-R: a plan-build failure never connected. It replaces the stale
		// response and any old Retry entry with a localized "not sent" panel;
		// the previous response stays available through its provenance only.
		if frame.issue != nil {
			clearStaleJSONTreeFor(tab)
			a.gr62rRenderIssue(c, t, tab, frame.issue)
			a.cookieJarModal(c, t, tab)
			a.networkSettingsModal(c, t, tab)
			return
		}

		if tab.RespErr != "" {
			clearStaleJSONTreeFor(tab)
			a.responseError(c, t, tab, m, p)
			a.cookieJarModal(c, t, tab)
			a.networkSettingsModal(c, t, tab)
			return
		}
		if tab.Resp == nil {
			clearStaleJSONTreeFor(tab)
			// One empty state only (§7/D9): icon + one line + shortcut hint.
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconSend).FontSize(28).TextColor(p.Faint)
				ui.Text(c, m.NoResponseHint).FontSize(13).TextColor(p.Muted)
				ui.Text(c, m.SendShortcutHint).FontSize(12).TextColor(p.Faint)
			})
			a.cookieJarModal(c, t, tab)
			a.networkSettingsModal(c, t, tab)
			return
		}
		switch tab.RespSection {
		case 1:
			clearStaleJSONTreeFor(tab)
			a.responseHeaders(c, t, tab.Resp, p)
		case 2:
			clearStaleJSONTreeFor(tab)
			a.responseCookiesView(c, t, tab, p)
		case 3:
			clearStaleJSONTreeFor(tab)
			a.responseNetworkView(c, t, tab, tab.Resp, p)
		default:
			a.responseFindBar(c, t, tab)
			a.responseStreamNotice(c, tab, p)
			a.responseBodyArea(c, t, tab, m, p)
		}
		a.cookieJarModal(c, t, tab)
		a.networkSettingsModal(c, t, tab)
	})
}

// findMatches returns the start offsets of query in text, case-insensitively.
// It is capped so a pathological query cannot stall a frame.
func findMatches(text, query string) []int {
	out, _ := findMatchesBounded(text, query, core.MaxResponseSearchMatches)
	return out
}

// findMatchesBounded returns up to maxMatches start offsets of query in text
// (case-insensitively) and reports whether additional matches were capped.
func findMatchesBounded(text, query string, maxMatches int) (out []int, capped bool) {
	if query == "" {
		return nil, false
	}
	if maxMatches <= 0 {
		maxMatches = core.MaxResponseSearchMatches
	}
	lower, q := strings.ToLower(text), strings.ToLower(query)
	for i := 0; i <= len(lower)-len(q); {
		j := strings.Index(lower[i:], q)
		if j < 0 {
			break
		}
		if len(out) >= maxMatches {
			return out, true
		}
		at := i + j
		out = append(out, at)
		i = at + len(q)
	}
	return out, false
}

// lineOf returns the 0-based line number containing offset in text.
func lineOf(text string, offset int) int {
	if offset < 0 {
		return 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	return strings.Count(text[:offset], "\n")
}

// responseFindBar is the small in-panel find strip (§7): a query field, match
// count, and previous/next buttons. It selects the match in the read-only
// response editor (or filters the JSON tree when Tree mode is active), never
// opening a system dialog or the editor's own bar.
func (a *App) responseFindBar(c *ui.Context, t *ui.Theme, tab *Tab) {
	if !tab.respFindOpen {
		return
	}
	m := a.msg()
	nm := a.networkMsg()
	p := uikit.PaletteFor(t)

	inTreeMode := tab.Resp != nil && !tab.Resp.IsBinary &&
		tab.RespRawIdx == 2 && responseBodyIsJSON(tab.Resp) &&
		tab.Resp.BodySize <= largeResponseThreshold

	var st *editor.State
	var body string
	if !inTreeMode {
		st = a.responseEditorFor(t, tab)
		body = responseBodyText(tab.Resp, tab.RespRawIdx == 1)
	}

	ui.Row(c).FillWidth().Wrap().Gap(6).Padding(4, 10).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Hairline).Children(func() {
		ui.Icon(c, uikit.IconSearch).FontSize(13).TextColor(p.Muted)
		in := ui.TextInput(c, &tab.respFindQuery).Width(220).Placeholder(m.FindPlaceholder)
		if tab.respFindFocus {
			in.Focus()
			tab.respFindFocus = false
		}
		in.OnShortcut(0, ui.KeyEscape, func() { tab.respFindOpen = false })
		if in.Changed() {
			tab.respFindIdx = 0
			tab.respFindJump = true
		}

		var matchCount int
		var matches []int
		var capped bool
		if inTreeMode {
			_, _, matchCount, capped = a.flattenedJSONTreeFor(tab)
		} else {
			matches, capped = findMatchesBounded(body, tab.respFindQuery, core.MaxResponseSearchMatches)
			matchCount = len(matches)
		}

		ui.Box(c).Grow(1)
		if matchCount > 0 {
			if ui.Button(c, "↑").Cursor(ui.CursorPointer).Clicked() {
				tab.respFindIdx--
				tab.respFindJump = true
			}
			if ui.Button(c, "↓").Cursor(ui.CursorPointer).Clicked() {
				tab.respFindIdx++
				tab.respFindJump = true
			}
			// Clamp after the buttons so a click never indexes out of range.
			if tab.respFindIdx >= matchCount {
				tab.respFindIdx = 0
			}
			if tab.respFindIdx < 0 {
				tab.respFindIdx = matchCount - 1
			}
			ui.Textf(c, m.FindCount, tab.respFindIdx+1, matchCount).FontSize(11).
				FontFeatures("tnum").TextColor(p.Faint)
			if capped {
				ui.Text(c, fmt.Sprintf(nm.SearchCappedNote, core.MaxResponseSearchMatches)).
					FontSize(11).TextColor(p.Muted)
			}
		} else {
			tab.respFindIdx = 0
			if tab.respFindQuery != "" {
				ui.Text(c, m.FindNone).FontSize(11).TextColor(p.Faint)
			}
		}
		if b := uikit.IconButton(c, p, uikit.IconClose, m.Cancel).Label(m.Cancel).Cursor(ui.CursorPointer); b.Clicked() {
			tab.respFindOpen = false
		}
		// Jump only when the query or the chosen match changed, so the user's
		// own selection in the body is left alone on later frames.
		if !inTreeMode && tab.respFindJump && len(matches) > 0 && st != nil {
			start := matches[tab.respFindIdx]
			st.Select(start, start+len(tab.respFindQuery))
			st.ScrollTo(lineOf(body, start))
			tab.respFindJump = false
		} else if inTreeMode && tab.respFindJump {
			tab.respFindJump = false
		}
	})
}

// saveResponse writes the response body to a user-chosen local file. The native
// save dialog runs off the UI thread; the result is posted back through the
// owning window's Update, so no UI state is touched from a goroutine.
// Binary responses and Raw mode always write exact raw bytes without corruption.
func (a *App) saveResponse(tab *Tab) {
	if tab == nil || tab.Resp == nil {
		return
	}
	res := tab.Resp
	raw := tab.RespRawIdx == 1 || res.IsBinary
	defaultFile := defaultSaveFilename(res)
	m := a.msg()
	win := a.win
	var parent *mygo.Window
	if nw, ok := win.(nativeWindower); ok {
		parent = nw.nativeWindow()
	}
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      parent,
			Title:       m.SaveResponse,
			DefaultPath: defaultFile,
			ButtonLabel: m.Save,
		})
		if err != nil || path == "" {
			return
		}
		if err := saveResponseToPath(res, raw, path); err != nil {
			if win != nil && !win.IsDestroyed() {
				win.Update(func() {
					a.status = fmt.Sprintf("%s: %v", m.SaveResponse, err)
					a.notifyError(a.feedbackMsg().SaveFailed, err.Error())
				})
			}
			return
		}
		if win != nil && !win.IsDestroyed() {
			win.Update(func() {
				a.status = translate(m.SavedResponse, path)
				a.notifySuccess(a.feedbackMsg().SaveSuccess)
			})
		}
	}()
}

// responseStatus draws the status line's left part. A pre-send issue takes the
// slot: the retained response (or its canceled/error label) must never read as
// the result of the request that never started.
func (a *App) responseStatus(c *ui.Context, tab *Tab, m *messages, p uikit.Palette, issue *gr62rIssue) {
	nm := a.networkMsg()
	sm := a.sseMsg()
	if issue != nil {
		ui.Text(c, a.gr62rMsg().NotSent).FontSize(12).TextColor(p.Warning)
		return
	}
	switch {
	case tab.Sending && tab.sse != nil && tab.sse.opened:
		// The stream is connected and events are arriving: show progress by
		// event count instead of the generic sending label.
		ui.Text(c, translate(sm.StreamingFmt, tab.sse.eventCount)).FontSize(12).TextColor(p.Info)
	case tab.Sending:
		ui.Text(c, m.SendingLabel).FontSize(12).TextColor(p.Muted)
	case tab.RespErr != "":
		if isCanceledErr(tab.RespErr) {
			ui.Text(c, m.CanceledLabel).FontSize(12).TextColor(p.Muted)
		} else {
			ui.Text(c, m.ErrorLabel).FontSize(12).TextColor(uikit.MethodColor("DELETE", p))
		}
	case tab.Resp != nil:
		uikit.StatusPill(c, p, tab.Resp.Status)
		ui.Text(c, tab.Resp.Proto).FontSize(12).TextColor(p.Muted)
		// Duration and size roll to their new values (§6.4).
		host := ui.Box(c).Width(0).Height(0)
		durMs := host.AnimateTo("resp-dur", float32(tab.Resp.Duration.Microseconds())/1000.0, uikit.SpringNumber)
		sizeB := host.AnimateTo("resp-size", float32(tab.Resp.BodySize), uikit.SpringNumber)
		ui.Textf(c, "%s · %s", formatDurationMs(float64(durMs)), formatByteSize(int64(sizeB))).
			FontSize(12).FontFeatures("tnum").TextColor(p.Muted)
		if summary := transferSizeSummary(tab.Resp, nm); summary != "" {
			ui.Text(c, summary).FontSize(11).FontFeatures("tnum").TextColor(p.Muted)
		}
		if len(tab.Resp.Redirects) > 0 {
			ui.Text(c, fmt.Sprintf(nm.RedirectsBadgeFmt, len(tab.Resp.Redirects))).
				FontSize(11).FontFeatures("tnum").TextColor(p.Info)
		}
		if tab.Resp.Trace != nil && tab.Resp.Trace.TLSInsecureSkipVerify {
			ui.Text(c, nm.TLSInsecureBadge).
				FontSize(11).FontWeight(600).TextColor(uikit.MethodColor("DELETE", p))
		}
		if tab.Resp.Truncated && tab.Resp.Stream == nil {
			ui.Text(c, m.TruncatedNotice).FontSize(12).TextColor(uikit.MethodColor("POST", p))
		}
		if tab.Resp.Stream != nil {
			ui.Text(c, streamPhaseText(sm, tab.Resp.Stream)).FontSize(11).
				TextColor(streamPhaseColor(tab.Resp.Stream.Phase, p))
		}
	default:
		// No response yet: the single centered empty state below carries the
		// message, so the status line stays blank here (§7/D9).
	}
}

// streamPhaseText is the localized, count-bearing label for a stream's phase.
func streamPhaseText(sm *sseMessages, st *core.StreamInfo) string {
	if st == nil {
		return ""
	}
	switch st.Phase {
	case core.StreamPhaseOpen:
		return translate(sm.StreamingFmt, st.EventCount)
	case core.StreamPhaseCompleted:
		return translate(sm.CompletedFmt, st.EventCount)
	case core.StreamPhaseCanceled:
		return translate(sm.CanceledFmt, st.EventCount)
	case core.StreamPhaseTimeout:
		return translate(sm.TimeoutFmt, st.EventCount)
	case core.StreamPhaseFailed:
		return translate(sm.FailedFmt, st.EventCount)
	}
	return ""
}

// streamPhaseColor keeps the phase legible without relying on color alone: the
// text above always names the phase, and the color only reinforces it.
func streamPhaseColor(phase core.StreamPhase, p uikit.Palette) ui.Color {
	switch phase {
	case core.StreamPhaseOpen:
		return p.Info
	case core.StreamPhaseTimeout:
		return uikit.MethodColor("POST", p)
	case core.StreamPhaseFailed:
		return uikit.MethodColor("DELETE", p)
	default:
		return p.Muted
	}
}

// responseStreamNotice is the one-line explanation shown above the retained
// events after a stream was canceled, timed out, disconnected or truncated.
func (a *App) responseStreamNotice(c *ui.Context, tab *Tab, p uikit.Palette) {
	if tab == nil || tab.Resp == nil || tab.Resp.Stream == nil {
		return
	}
	st := tab.Resp.Stream
	sm := a.sseMsg()
	var text string
	var col ui.Color
	switch st.Phase {
	case core.StreamPhaseCanceled:
		text, col = translate(sm.CanceledFmt, st.EventCount), p.Muted
	case core.StreamPhaseTimeout:
		text, col = translate(sm.TimeoutFmt, st.EventCount), uikit.MethodColor("POST", p)
	case core.StreamPhaseFailed:
		text, col = translate(sm.FailedFmt, st.EventCount), uikit.MethodColor("DELETE", p)
	default:
		if !st.Truncated {
			return
		}
		text, col = sm.Truncated, uikit.MethodColor("POST", p)
	}
	ui.Row(c).FillWidth().Padding(4, 10).Children(func() {
		ui.Text(c, text).FontSize(11).TextColor(col)
	})
}

// responseError shows a centered error with an accent Retry pill, never a
// dialog and never a red-tinted panel.
func (a *App) responseError(c *ui.Context, t *ui.Theme, tab *Tab, m *messages, p uikit.Palette) {
	ui.Column(c).Grow(1).FillWidth().Center().Gap(12).Children(func() {
		ui.Text(c, tab.RespErr).FontSize(13).TextColor(p.Muted).MaxWidth(460).TextAlign(ui.Center)
		if b := uikit.PillButton(c, p, uikit.PillPrimary, m.Retry, uikit.IconRetry).Cursor(ui.CursorPointer); b.Clicked() {
			// Retry runs the same pre-send guard as the Send button, so an
			// undefined-variable confirmation is never bypassed.
			a.trySend(tab)
		}
	})
}

// responseBodyArea draws the body: binary payload inspector for binary
// responses, interactive JSON tree when Tree mode is selected, a large-response
// plain-text fallback with a note, or the read-only code view.
func (a *App) responseBodyArea(c *ui.Context, t *ui.Theme, tab *Tab, m *messages, p uikit.Palette) {
	if tab.Resp != nil && tab.Resp.IsBinary {
		clearStaleJSONTreeFor(tab)
		a.responseBinaryView(c, t, tab, p)
		return
	}
	if responseBodyText(tab.Resp, tab.RespRawIdx == 1) == "" {
		clearStaleJSONTreeFor(tab)
		if tab.Resp != nil && tab.Resp.Stream != nil && tab.Resp.Stream.Phase == core.StreamPhaseOpen {
			// Connected but the server has not pushed an event yet: say so
			// instead of claiming the response body is empty.
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, a.sseMsg().Waiting).FontSize(12).TextColor(p.Muted)
			})
			return
		}
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, m.BodyEmpty).TextColor(p.Muted)
		})
		return
	}
	if tab.Resp != nil && tab.Resp.BodySize > largeResponseThreshold {
		clearStaleJSONTreeFor(tab)
		ui.Row(c).Padding(4, 10).Children(func() {
			ui.Text(c, m.LargeResponseNote).FontSize(11).TextColor(p.Muted)
		})
	} else if tab.Resp != nil && tab.RespRawIdx == 2 && responseBodyIsJSON(tab.Resp) {
		a.responseJSONTreeView(c, t, tab, p)
		return
	} else {
		clearStaleJSONTreeFor(tab)
	}
	editor.View(c, a.responseEditorFor(t, tab)).Grow(1).FillWidth()
}

// responseBinaryView renders the safe Binary Payload Inspector with MIME type,
// raw byte length, SHA-256 digest, bounded hex+ASCII preview, and raw binary
// file download trigger.
func (a *App) responseBinaryView(c *ui.Context, t *ui.Theme, tab *Tab, p uikit.Palette) {
	nm := a.networkMsg()
	res := tab.Resp
	if res == nil {
		return
	}
	shaHex, hexDump := core.FormatBinaryPreview(res.Body, 512)
	mimeLabel := res.ContentType
	if mimeLabel == "" {
		mimeLabel = "application/octet-stream"
	}

	ui.Column(c).Grow(1).FillWidth().Padding(10, 12).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.Text(c, nm.BinaryPayloadTitle).FontSize(13).FontWeight(600).TextColor(p.Text)
			ui.Box(c).Grow(1)
			if uikit.PrimaryButton(c, nm.SaveBinaryBtn).Cursor(ui.CursorPointer).Clicked() {
				a.saveResponse(tab)
			}
		})
		ui.Text(c, fmt.Sprintf(nm.BinaryInfoFmt, mimeLabel, formatByteSize(res.BodySize), shaHex)).
			FontSize(11).Font("monospace").FontFeatures("tnum").Selectable().TextColor(p.Muted)
		if hexDump != "" {
			ui.Text(c, nm.BinaryPreviewLabel).FontSize(11).TextColor(p.Muted)
			ui.Scroll(c).Grow(1).FillWidth().BorderWidth(1).BorderColor(p.Hairline).Radius(6).Padding(6, 8).Children(func() {
				ui.Text(c, hexDump).FontSize(11).Font("monospace").Selectable().TextColor(p.Text)
			})
		}
	})
}

func (ts *tabNetworkState) invalidateJSONTreeFlat() {
	if ts == nil {
		return
	}
	ts.flatValid = false
	ts.flatRawQuery = ""
	ts.flatNormQuery = ""
	ts.flatRows = nil
	ts.flatMatchCount = 0
	ts.flatCapped = false
}

func (ts *tabNetworkState) resetJSONTree() {
	if ts == nil {
		return
	}
	if !ts.hasBuiltTree && ts.jsonTreeRoot == nil && ts.jsonTreeErr == "" &&
		len(ts.collapsedPaths) == 0 && !ts.flatValid && len(ts.flatRows) == 0 {
		return
	}
	ts.hasBuiltTree = false
	ts.builtResp = weak.Pointer[core.ExecResult]{}
	ts.builtRespVer = 0
	ts.jsonTreeRoot = nil
	ts.jsonTreeTrunc = false
	ts.jsonTreeErr = ""
	if len(ts.collapsedPaths) > 64 {
		ts.collapsedPaths = make(map[string]bool)
	} else {
		clear(ts.collapsedPaths)
	}
	ts.invalidateJSONTreeFlat()
}

func (ts *tabNetworkState) expandAllJSONTree() {
	if ts == nil || len(ts.collapsedPaths) == 0 {
		return
	}
	clear(ts.collapsedPaths)
	ts.invalidateJSONTreeFlat()
}

func (ts *tabNetworkState) collapseAllJSONTree() {
	if ts == nil || ts.jsonTreeRoot == nil {
		return
	}
	if ts.collapsedPaths == nil {
		ts.collapsedPaths = make(map[string]bool)
	}
	if collapseAllContainers(ts.jsonTreeRoot, ts.collapsedPaths) {
		ts.invalidateJSONTreeFlat()
	}
}

func (ts *tabNetworkState) setJSONTreeCollapsed(path string, collapsed bool) {
	if ts == nil {
		return
	}
	if collapsed {
		if ts.collapsedPaths == nil {
			ts.collapsedPaths = make(map[string]bool)
		}
		if !ts.collapsedPaths[path] {
			ts.collapsedPaths[path] = true
			ts.invalidateJSONTreeFlat()
		}
		return
	}
	if _, ok := ts.collapsedPaths[path]; ok {
		delete(ts.collapsedPaths, path)
		ts.invalidateJSONTreeFlat()
	}
}

// clearStaleJSONTreeFor releases cached JSON tree nodes and flattened rows when
// a tab's response was cleared, errored, replaced, or switched to a non-tree
// payload, without allocating a tabNetworkState entry for tabs that never built
// a tree. Switching between Pretty/Raw/Tree on the same JSON response keeps the
// cache warm.
func clearStaleJSONTreeFor(tab *Tab) {
	if tab == nil {
		return
	}
	tabNetMu.Lock()
	ts := tabNetByWeak[weak.Make(tab)]
	tabNetMu.Unlock()
	if ts == nil || !ts.hasBuiltTree {
		return
	}
	if tab.RespErr != "" || tab.Resp == nil || tab.Resp.IsBinary || tab.Resp.Stream != nil ||
		tab.Resp.BodySize > largeResponseThreshold || !responseBodyIsJSON(tab.Resp) ||
		ts.builtRespVer != tab.respVersion || ts.builtResp.Value() != tab.Resp {
		ts.resetJSONTree()
	}
}

func (a *App) ensureJSONTreeFor(tab *Tab) *tabNetworkState {
	ts := tabNetStateFor(tab)
	if tab == nil || tab.Resp == nil {
		ts.resetJSONTree()
		return ts
	}
	if ts.hasBuiltTree && ts.builtRespVer == tab.respVersion && ts.builtResp.Value() == tab.Resp {
		return ts
	}
	ts.resetJSONTree()
	root, trunc, err := core.ParseJSONTree(tab.Resp.Body, core.MaxJSONTreeNodes)
	ts.hasBuiltTree = true
	ts.builtRespVer = tab.respVersion
	ts.builtResp = weak.Make(tab.Resp)
	ts.jsonTreeRoot = root
	ts.jsonTreeTrunc = trunc
	if err != nil {
		ts.jsonTreeErr = err.Error()
	} else {
		ts.jsonTreeErr = ""
	}
	return ts
}

// flattenedJSONTreeFor returns the cached visible rows and search match stats
// for tab's current JSON tree, find query, and collapse state. Both
// responseFindBar and responseJSONTreeView share this entry point so unchanged
// frames reuse the flattened slice with zero allocations. The returned rows
// slice is owned by tabNetworkState and must be treated as read-only.
func (a *App) flattenedJSONTreeFor(tab *Tab) (*tabNetworkState, []core.FlatJSONRow, int, bool) {
	ts := a.ensureJSONTreeFor(tab)
	if ts == nil || ts.jsonTreeRoot == nil {
		return ts, nil, 0, false
	}
	query := tab.respFindQuery
	if ts.flatValid && query == ts.flatRawQuery {
		return ts, ts.flatRows, ts.flatMatchCount, ts.flatCapped
	}
	normQ := strings.ToLower(strings.TrimSpace(query))
	if ts.flatValid && normQ == ts.flatNormQuery {
		ts.flatRawQuery = query
		return ts, ts.flatRows, ts.flatMatchCount, ts.flatCapped
	}
	rows, matchCount, capped := core.FlattenJSONTree(
		ts.jsonTreeRoot,
		ts.collapsedPaths,
		normQ,
		core.MaxResponseSearchMatches,
	)
	ts.flatValid = true
	ts.flatRawQuery = query
	ts.flatNormQuery = normQ
	ts.flatRows = rows
	ts.flatMatchCount = matchCount
	ts.flatCapped = capped
	return ts, rows, matchCount, capped
}

// responseJSONTreeView renders the interactive collapsible JSON Tree with
// JSONPath inspection, Expand/Collapse All, search match auto-expansion, and
// Copy Path / Copy Value actions.
func (a *App) responseJSONTreeView(c *ui.Context, t *ui.Theme, tab *Tab, p uikit.Palette) {
	nm := a.networkMsg()
	ts, rows, _, _ := a.flattenedJSONTreeFor(tab)
	if ts == nil || ts.jsonTreeRoot == nil {
		editor.View(c, a.responseEditorFor(t, tab)).Grow(1).FillWidth()
		return
	}

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(8).Padding(4, 10).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Hairline).Children(func() {
			if ui.Button(c, nm.ExpandAllBtn).Cursor(ui.CursorPointer).Clicked() {
				ts.expandAllJSONTree()
			}
			if ui.Button(c, nm.CollapseAllBtn).Cursor(ui.CursorPointer).Clicked() {
				ts.collapseAllJSONTree()
			}
			if ts.jsonTreeTrunc {
				ui.Text(c, fmt.Sprintf(nm.TreeTruncatedNote, core.MaxJSONTreeNodes)).
					FontSize(11).TextColor(uikit.MethodColor("POST", p))
			}
		})

		ui.Scroll(c).Grow(1).FillWidth().Padding(4, 10).Children(func() {
			ui.Column(c).Gap(2).FillWidth().Children(func() {
				for i, row := range rows {
					row := row
					n := row.Node
					indent := float32(n.Depth * 16)
					isCurrentMatch := row.Matched && row.MatchIndex == tab.respFindIdx

					r := ui.Row(c).Key(i).Gap(6).Padding(2, 4).AlignItems(ui.Center).FillWidth().Radius(4)
					if isCurrentMatch {
						r = r.Background(p.Hover)
					}
					r.Children(func() {
						if indent > 0 {
							ui.Box(c).Width(indent).Height(1)
						}
						if n.IsContainer() {
							label, rot := jsonTreeToggleExpandedLabel, float32(0)
							if !row.Expanded {
								label, rot = jsonTreeToggleCollapsedLabel, -90
							}
							// A look-free ButtonBase keeps the pointer/keyboard
							// behavior of Button but drops its wide theme padding,
							// so the chevron sits in a compact square instead of
							// floating in a large box.
							toggle := ui.ButtonBase(c).
								Size(jsonTreeToggleSize, jsonTreeToggleSize).
								Radius(4).Cursor(ui.CursorPointer).Label(label)
							toggle.Children(func() {
								// Shared SVG chevron (points down = expanded, rotated
								// -90° = collapsed) centered in the hit target.
								ui.Icon(c, uikit.IconChevron).FontSize(jsonTreeToggleGlyph).
									TextColor(p.Text).Rotate(rot)
							})
							if toggle.Clicked() {
								ts.setJSONTreeCollapsed(n.Path, row.Expanded)
							}
						} else {
							ui.Box(c).Width(jsonTreeToggleSize).Height(jsonTreeToggleSize)
						}

						if n.Key != "" {
							ui.Text(c, n.Key+":").FontSize(12).Font("monospace").FontWeight(600).SingleLine().Selectable().TextColor(p.Text)
						}
						valColor := jsonKindColor(n.Kind, p)
						if row.Matched {
							valColor = p.Focus
						}
						ui.Text(c, n.Value).FontSize(12).Font("monospace").SingleLine().Selectable().TextColor(valColor)
						ui.Text(c, n.Path).FontSize(10).Font("monospace").SingleLine().TextColor(p.Faint)
						ui.Box(c).Grow(1)

						if ui.Button(c, nm.CopyJSONPathBtn).Cursor(ui.CursorPointer).Clicked() {
							a.copyToClipboard(c, n.Path)
						}
						if ui.Button(c, nm.CopyValueBtn).Cursor(ui.CursorPointer).Clicked() {
							a.copyToClipboard(c, n.RawValue)
						}
					})
				}
			})
		})
	})
}

func collapseAllContainers(n *core.JSONTreeNode, collapsed map[string]bool) bool {
	if n == nil {
		return false
	}
	changed := false
	for _, c := range n.Children {
		if c.IsContainer() {
			if !collapsed[c.Path] {
				collapsed[c.Path] = true
				changed = true
			}
			if collapseAllContainers(c, collapsed) {
				changed = true
			}
		}
	}
	return changed
}

func jsonKindColor(kind core.JSONNodeKind, p uikit.Palette) ui.Color {
	switch kind {
	case core.JSONNodeString:
		return uikit.MethodColor("GET", p)
	case core.JSONNodeNumber:
		return uikit.MethodColor("POST", p)
	case core.JSONNodeBool:
		return uikit.MethodColor("PUT", p)
	case core.JSONNodeNull:
		return p.Muted
	default:
		return p.Text
	}
}

func (a *App) responseEditorFor(t *ui.Theme, tab *Tab) *editor.State {
	degraded := tab.Resp != nil && tab.Resp.BodySize > largeResponseThreshold
	if tab.respEditor != nil && tab.respBuiltVer == tab.respVersion &&
		tab.respBuiltIdx == tab.RespRawIdx && tab.respBuiltDegraded == degraded {
		// The buffer is unchanged; only a theme switch can make the cached
		// editor stale. Update its colors in place so it repaints immediately
		// without losing selection, scroll or undo history.
		a.syncEditorTheme(tab.respEditor, &tab.respBuiltGen, t)
		return tab.respEditor
	}
	st := &editor.State{
		Buffer:   editor.NewBuffer(responseBodyText(tab.Resp, tab.RespRawIdx == 1)),
		ReadOnly: true,
		// GR62-R: the accessible name lets keyboard and assistive-technology
		// users (and the expand/restore regression tests) locate the body.
		Label: "response body",
		// A read-only response is not an editing surface: the caret's line
		// must not get the editor's active-line wash (the first line would
		// otherwise show a grey band straight under the tool row), and the
		// fold-marker column only widens the gutter. The JSON Tree view
		// provides folding for structured bodies.
		NoActiveLine: true,
		NoFolding:    true,
		Theme:        uikit.EditorTheme(t),
	}
	if !degraded && responseBodyIsJSON(tab.Resp) {
		st.Buffer.SetLanguage(editor.LanguageNamed("json"))
	}
	tab.respEditor = st
	tab.respBuiltVer = tab.respVersion
	tab.respBuiltIdx = tab.RespRawIdx
	tab.respBuiltDegraded = degraded
	tab.respBuiltGen = a.themeGeneration()
	return st
}

// responseHeaders shows the response headers as a read-only Key/Value table
// that keeps duplicates, scrolls, and allows selection/copy.
func (a *App) responseHeaders(c *ui.Context, t *ui.Theme, res *core.ExecResult, p uikit.Palette) {
	m := a.msg()
	rows := headerRows(res)
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, m.NoResponseHeaders).TextColor(p.Muted)
		})
		return
	}
	ui.Row(c).Gap(12).Padding(4, 10).Children(func() {
		ui.Text(c, m.Key).FontSize(12).FontWeight(600).Width(200).TextColor(p.Muted)
		ui.Text(c, m.Value).FontSize(12).FontWeight(600).TextColor(p.Muted)
	})
	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).Gap(2).FillWidth().Children(func() {
			for i, h := range rows {
				ui.Row(c).Key(i).Gap(12).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, h.Name).Width(200).FontSize(12).SingleLine().Selectable().TextColor(p.Text)
					col := p.Text
					if h.Sensitive {
						col = p.Muted
					}
					ui.Text(c, h.Value).Grow(1).FontSize(12).Selectable().TextColor(col)
				})
			}
		})
	})
}
