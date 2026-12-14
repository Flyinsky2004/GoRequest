package desktop

// GR62-I: simplified single-cURL import preview.
//
// The first screen now leads with a bounded, redacted summary (method, target,
// query, headers and body shape) produced by the same staged plan. File changes
// and ID mappings stay available behind an explicit toggle; conflicts, secret
// slots and losses remain visible before confirmation. A successful import
// offers "View request", which closes the modal and focuses the imported tab.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
)

// gr62iInvalidateStagedPreview drops a staged plan after the command, target or
// conflict strategy changed, so the confirm button can never apply a plan whose
// summary no longer matches the inputs. It also invalidates the previous
// success shortcut; the undo receipt is kept independently.
func (a *App) gr62iInvalidateStagedPreview() {
	if a == nil {
		return
	}
	st := a.peekInteropState()
	if st == nil {
		return
	}
	hadPlan := st.StagedPlan != nil
	st.StagedPlan = nil
	st.ImportErr = ""
	// Editing the command or a target starts a new attempt: the previous
	// import's "View request" shortcut no longer describes what the user is
	// doing. Undo keeps LastReceipt and stays available.
	st.LastImportedIDs = nil
	if hadPlan {
		st.PreviewStale = true
	}
}

// gr62iAppliedRequestIDs keeps only request IDs that this import actually
// created or updated. Skipped or blocked mappings must never be opened as the
// result of a confirmed import.
func gr62iAppliedRequestIDs(prev core.ImportPreview, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	hasRequestMapping := false
	allowed := map[string]bool{}
	for _, m := range prev.IDMappings {
		if m.EntityKind != "request" {
			continue
		}
		hasRequestMapping = true
		switch m.Action {
		case "create", "update", "rename":
			if m.TargetID != "" {
				allowed[m.TargetID] = true
			}
		}
	}
	if !hasRequestMapping {
		// Importers that do not publish request mappings keep the historical
		// behavior: the staged IDs are the imported requests.
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			if id != "" {
				out = append(out, id)
			}
		}
		return out
	}
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		if id != "" && allowed[id] && !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out
}

// gr62iViewLastImportedRequest closes the import modal and focuses the tab of
// the most recently confirmed import. It never creates or overwrites a request.
func (a *App) gr62iViewLastImportedRequest() {
	if a == nil || a.ps == nil || a.ps.project == nil {
		return
	}
	st := a.Interop()
	if len(st.LastImportedIDs) == 0 {
		return
	}
	gm := a.gr62iMsg()
	id := st.LastImportedIDs[0]
	st.ImportOpen = false
	entry := a.ps.project.Requests[id]
	if entry == nil {
		st.ImportErr = gm.ViewRequestMissing
		a.status = gm.ViewRequestMissing
		return
	}
	a.ps.openRequest(entry)
	a.ps.sel = "req:" + id
	if entry.RelPath != "" {
		a.ps.expandChain(filepath.ToSlash(filepath.Dir(entry.RelPath)))
	}
}

// gr62iCURLSummaryPanel renders the safe first-screen summary for a cURL plan.
func (a *App) gr62iCURLSummaryPanel(c *ui.Context, p uikit.Palette, sum core.CURLPreviewSummary) {
	gm := a.gr62iMsg()
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, gm.SummaryHeading).FontSize(12).FontWeight(600).TextColor(p.Text)
		target := strings.TrimSpace(sum.Method)
		if sum.URL != "" {
			if target != "" {
				target += "  "
			}
			target += sum.URL
		}
		if target != "" {
			ui.Text(c, target).Font("monospace").FontSize(12).TextColor(p.Text)
		}
		if len(sum.Query) > 0 {
			ui.Text(c, fmt.Sprintf(gm.SummaryQueryLabel, len(sum.Query))).FontSize(11).TextColor(p.Muted)
			ui.Text(c, a.gr62iSummaryList(gm, sum.Query, sum.OmittedQuery, gm.SummaryQueryPairFmt)).
				Font("monospace").FontSize(11).TextColor(p.Text)
		}
		if len(sum.Headers) > 0 {
			ui.Text(c, fmt.Sprintf(gm.SummaryHeadersLabel, len(sum.Headers))).FontSize(11).TextColor(p.Muted)
			ui.Text(c, a.gr62iSummaryList(gm, sum.Headers, sum.OmittedHeaders, gm.SummaryItemFmt)).
				Font("monospace").FontSize(11).TextColor(p.Text)
		}
		bodyLine := a.gr62iBodySummaryLine(gm, sum.Body)
		if bodyLine != "" {
			ui.Text(c, fmt.Sprintf(gm.SummaryItemFmt, gm.SummaryBodyLabel, bodyLine)).
				FontSize(11).TextColor(p.Text)
		}
	})
}

// gr62iSummaryList joins redacted items and appends the hidden-item count.
func (a *App) gr62iSummaryList(gm *gr62iMessages, items []core.CURLSummaryItem, omitted int, pairFmt string) string {
	parts := make([]string, 0, len(items)+1)
	for _, item := range items {
		value := item.Value
		if value == "" {
			value = gm.SummaryNoValue
		}
		parts = append(parts, fmt.Sprintf(pairFmt, item.Name, value))
	}
	if omitted > 0 {
		parts = append(parts, fmt.Sprintf(gm.SummaryMoreFmt, omitted))
	}
	return strings.Join(parts, gm.SummaryListSep)
}

// gr62iBodySummaryLine renders the body shape: kind, bounded size, safe field
// names and a logical local file slot.
func (a *App) gr62iBodySummaryLine(gm *gr62iMessages, body core.CURLSummaryBody) string {
	kind := gr62iBodyKindLabel(gm, body.Kind)
	if kind == "" {
		return ""
	}
	parts := []string{kind}
	if body.ByteLen > 0 {
		parts = append(parts, fmt.Sprintf(gm.BodySizeFmt, formatByteSize(int64(body.ByteLen))))
	}
	if len(body.Fields) > 0 {
		fields := strings.Join(body.Fields, gm.SummaryListSep)
		if body.OmittedFields > 0 {
			fields += gm.SummaryListSep + fmt.Sprintf(gm.SummaryMoreFmt, body.OmittedFields)
		}
		parts = append(parts, fmt.Sprintf(gm.BodyFieldsFmt, fields))
	}
	if body.LocalSlot != "" {
		parts = append(parts, fmt.Sprintf(gm.BodyLocalSlotFmt, body.LocalSlot))
	}
	return strings.Join(parts, " · ")
}

func gr62iBodyKindLabel(gm *gr62iMessages, kind string) string {
	switch kind {
	case core.BodyNone, "":
		return gm.BodyNone
	case core.BodyJSON:
		return gm.BodyJSON
	case core.BodyText:
		return gm.BodyText
	case core.BodyXML:
		return gm.BodyXML
	case core.BodyURLEncoded:
		return gm.BodyURLEncoded
	case core.BodyFormData:
		return gm.BodyFormData
	case core.BodyBinary:
		return gm.BodyBinary
	default:
		return gm.BodyUnsupported
	}
}
