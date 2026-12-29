package desktop

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
)

const gr65GqlMaxDisplayItems = 50

// gr65GqlCompletionState stores per-tab GraphQL completion state without
// modifying gqlTabState in graphql.go. Entries are keyed weakly so closed tabs
// can be collected immediately.
type gr65GqlCompletionState struct {
	ed           *editor.State
	hooksEd      *editor.State
	prevInput    func(ui.InputEvent) bool
	prevComplete func(editor.CompletionRequest)

	open         bool
	focusPending bool
	selected     int
	version      uint64
	anchor       int
	head         int
	schemaDigest string
	result       core.GraphQLCompletionResult
	notice       string
	noticeTone   uikit.NoticeTone
}

// gr65GqlStateByTab keeps one completion state per live gqlTabState without
// adding fields to graphql.go. Keys are weak pointers and runtime.AddCleanup
// deletes the entry once st is unreachable; values do not reference st.
var gr65GqlStateByTab = struct {
	mu sync.Mutex
	m  map[weak.Pointer[gqlTabState]]*gr65GqlCompletionState
}{m: map[weak.Pointer[gqlTabState]]*gr65GqlCompletionState{}}

func gr65GqlStateFor(st *gqlTabState) *gr65GqlCompletionState {
	if st == nil {
		return nil
	}
	key := weak.Make(st)
	gr65GqlStateByTab.mu.Lock()
	defer gr65GqlStateByTab.mu.Unlock()
	if s := gr65GqlStateByTab.m[key]; s != nil {
		return s
	}
	s := &gr65GqlCompletionState{}
	gr65GqlStateByTab.m[key] = s
	runtime.AddCleanup(st, func(k weak.Pointer[gqlTabState]) {
		gr65GqlStateByTab.mu.Lock()
		delete(gr65GqlStateByTab.m, k)
		gr65GqlStateByTab.mu.Unlock()
	}, key)
	return s
}

func gr65GqlSchemaDigest(model *core.GraphQLSchemaModel) string {
	if model == nil {
		return ""
	}
	return model.Digest
}

// gr65GqlFormatFieldSignature formats a core.GraphQLSchemaFieldInfo using the
// exact explorer shape: "name(arg: Type = def): ReturnType".
func gr65GqlFormatFieldSignature(f core.GraphQLSchemaFieldInfo) string {
	sig := f.Name
	if len(f.Args) > 0 {
		args := make([]string, 0, len(f.Args))
		for _, arg := range f.Args {
			args = append(args, arg.Name+": "+arg.Type+schemaDefault(arg.DefaultValue))
		}
		sig += "(" + strings.Join(args, ", ") + ")"
	}
	return sig + ": " + f.Type
}

// gr65GqlInstallCompletionHooks installs Ctrl+Space / typing completion and
// keyboard list navigation on st.docEditor exactly once per editor instance.
// Callbacks capture weak pointers so editors never pin App or Tab.
func (a *App) gr65GqlInstallCompletionHooks(tab *Tab, st *gqlTabState) {
	if a == nil || tab == nil || st == nil || st.docEditor == nil {
		return
	}
	s := gr65GqlStateFor(st)
	ed := st.docEditor
	if s.hooksEd == ed {
		return
	}
	s.hooksEd = ed
	s.prevInput = ed.OnInput
	s.prevComplete = ed.OnCompletion

	weakApp := weak.Make(a)
	weakTab := weak.Make(tab)
	ed.OnCompletion = func(req editor.CompletionRequest) {
		app := weakApp.Value()
		tb := weakTab.Value()
		if app == nil || tb == nil {
			return
		}
		if s.prevComplete != nil {
			s.prevComplete(req)
		}
		if req.Explicit {
			app.gr65GqlTriggerCompletion(tb)
			return
		}
		// Keep typing updates live only while the user already opened completion
		// so pressing Enter after a complete field name still inserts a newline.
		if s.open {
			app.gr65GqlRefreshCompletion(tb, false)
		}
	}
	ed.OnInput = func(ev ui.InputEvent) bool {
		app := weakApp.Value()
		tb := weakTab.Value()
		if app != nil && tb != nil && app.gr65GqlHandleInput(tb, ev) {
			return true
		}
		return s.prevInput != nil && s.prevInput(ev)
	}
}

func (a *App) gr65GqlHandleInput(tab *Tab, ev ui.InputEvent) bool {
	if tab == nil || tab.gql == nil || tab.gql.docEditor == nil {
		return false
	}
	st := tab.gql
	s := gr65GqlStateFor(st)
	if !s.open || ev.Kind != ui.InputKeyDown || ev.Mods != 0 {
		return false
	}
	a.gr65GqlSyncCompletion(tab, st)
	if !s.open {
		return false
	}
	visible := min(len(s.result.Items), gr65GqlMaxDisplayItems)
	if visible == 0 {
		return false
	}
	switch ev.Key {
	case ui.KeyDown:
		s.selected = (s.selected + 1) % visible
		return true
	case ui.KeyUp:
		s.selected = (s.selected - 1 + visible) % visible
		return true
	case ui.KeyEscape:
		s.open = false
		s.selected = 0
		s.result = core.GraphQLCompletionResult{}
		return true
	case ui.KeyEnter, ui.KeyTab:
		if st.docEditor.ReadOnly {
			s.notice = a.gqlMsg().CompletionReadOnly
			s.noticeTone = uikit.NoticeWarning
			return true
		}
		idx := max(0, min(s.selected, visible-1))
		a.gr65GqlApplyCompletion(tab, s.result.Items[idx].Name)
		return true
	}
	return false
}

// gr65GqlTriggerCompletion opens local schema-aware field completion for the
// active tab's GraphQL document editor at its current caret/selection.
func (a *App) gr65GqlTriggerCompletion(tab *Tab) {
	if a == nil || tab == nil {
		return
	}
	st := tab.ensureGQLState()
	if st == nil {
		return
	}
	if st.docEditor == nil {
		st.docEditor = &editor.State{Buffer: editor.NewBuffer(st.document)}
	}
	a.gr65GqlInstallCompletionHooks(tab, st)
	a.gr65GqlRefreshCompletion(tab, true)
	gr65GqlStateFor(st).focusPending = true
}

func (a *App) gr65GqlRefreshCompletion(tab *Tab, explicit bool) {
	if a == nil || tab == nil || tab.gql == nil || tab.gql.docEditor == nil {
		return
	}
	st := tab.gql
	s := gr65GqlStateFor(st)
	m := a.gqlMsg()
	ed := st.docEditor
	doc := ed.Buffer.String()
	sel := ed.Selection()
	s.ed = ed
	s.version = ed.Buffer.Version()
	s.anchor = sel.Anchor
	s.head = sel.Head
	s.schemaDigest = gr65GqlSchemaDigest(st.schema)

	res := core.CompleteGraphQLDocument(st.schema, doc, sel.Anchor, sel.Head)
	s.result = res
	s.selected = 0

	if res.Status != core.GraphQLCompletionOK {
		s.open = false
		if explicit {
			s.notice, s.noticeTone = gr65GqlStatusNotice(m, res)
		} else {
			s.notice = ""
			s.noticeTone = uikit.NoticeNeutral
		}
		return
	}
	if len(res.Items) == 0 {
		s.open = false
		s.notice = fmt.Sprintf(m.CompletionNoMatchFmt, res.ParentType, res.Prefix)
		s.noticeTone = uikit.NoticeNeutral
		return
	}
	if ed.ReadOnly && explicit {
		s.open = false
		s.notice = m.CompletionReadOnly
		s.noticeTone = uikit.NoticeWarning
		return
	}
	s.open = true
	s.notice = gr65GqlSummaryLabel(m, res)
	s.noticeTone = uikit.NoticeInfo
}

// gr65GqlSyncCompletion keeps the completion panel consistent when the editor
// instance, buffer text, selection or bound schema changes.
func (a *App) gr65GqlSyncCompletion(tab *Tab, st *gqlTabState) {
	if a == nil || tab == nil || st == nil || st.docEditor == nil {
		return
	}
	s := gr65GqlStateFor(st)
	curDigest := gr65GqlSchemaDigest(st.schema)
	if s.ed != st.docEditor {
		s.ed = st.docEditor
		s.open = false
		s.selected = 0
		s.result = core.GraphQLCompletionResult{}
		s.notice = ""
		s.noticeTone = uikit.NoticeNeutral
		s.schemaDigest = curDigest
		return
	}
	if s.schemaDigest != curDigest {
		s.schemaDigest = curDigest
		s.open = false
		s.selected = 0
		s.result = core.GraphQLCompletionResult{}
		s.notice = ""
		s.noticeTone = uikit.NoticeNeutral
		return
	}
	if !s.open {
		return
	}
	ver := st.docEditor.Buffer.Version()
	sel := st.docEditor.Selection()
	if ver != s.version || sel.Anchor != s.anchor || sel.Head != s.head {
		a.gr65GqlRefreshCompletion(tab, false)
	}
	visible := min(len(s.result.Items), gr65GqlMaxDisplayItems)
	if visible == 0 {
		s.open = false
		s.selected = 0
	} else if s.selected >= visible {
		s.selected = visible - 1
	} else if s.selected < 0 {
		s.selected = 0
	}
}

// gr65GqlApplyCompletion replaces only the resolved GraphQL token via an
// editor transaction, preserving undo, dirty state and editor focus.
func (a *App) gr65GqlApplyCompletion(tab *Tab, fieldName string) bool {
	if a == nil || tab == nil || tab.gql == nil || tab.gql.docEditor == nil || fieldName == "" {
		return false
	}
	st := tab.gql
	s := gr65GqlStateFor(st)
	m := a.gqlMsg()
	ed := st.docEditor
	if ed.ReadOnly {
		s.open = false
		s.notice = m.CompletionReadOnly
		s.noticeTone = uikit.NoticeWarning
		s.focusPending = true
		return false
	}
	if st.schema == nil {
		s.open = false
		s.notice = m.CompletionNoSchema
		s.noticeTone = uikit.NoticeWarning
		s.focusPending = true
		return false
	}

	before := ed.Buffer.String()
	sel := ed.Selection()
	ver := ed.Buffer.Version()
	curDigest := gr65GqlSchemaDigest(st.schema)
	res := s.result
	if !s.open || s.ed != ed || s.version != ver || s.anchor != sel.Anchor || s.head != sel.Head || s.schemaDigest != curDigest {
		res = core.CompleteGraphQLDocument(st.schema, before, sel.Anchor, sel.Head)
	}
	if res.Status != core.GraphQLCompletionOK {
		s.open = false
		s.notice, s.noticeTone = gr65GqlStatusNotice(m, res)
		s.focusPending = true
		return false
	}
	found := false
	for _, it := range res.Items {
		if it.Name == fieldName {
			found = true
			break
		}
	}
	if !found || res.TokenStart < 0 || res.TokenStart > res.TokenEnd || res.TokenEnd > len(before) {
		s.open = false
		s.notice = m.CompletionNoContext
		s.noticeTone = uikit.NoticeWarning
		s.focusPending = true
		return false
	}

	if before[res.TokenStart:res.TokenEnd] == fieldName {
		ed.Select(res.TokenEnd, res.TokenEnd)
	} else {
		ed.Select(res.TokenStart, res.TokenEnd)
		ed.Insert(fieldName)
	}
	after := ed.Buffer.String()
	if after != before {
		st.document = after
		st.parsedDoc = ""
		tab.Dirty = true
	}

	s.open = false
	s.selected = 0
	s.result = core.GraphQLCompletionResult{}
	s.version = ed.Buffer.Version()
	newSel := ed.Selection()
	s.anchor = newSel.Anchor
	s.head = newSel.Head
	s.schemaDigest = curDigest
	s.focusPending = true
	s.notice = fmt.Sprintf(m.CompletionAppliedFmt, fieldName)
	s.noticeTone = uikit.NoticeSuccess
	return true
}

func (a *App) gr65GqlRenderCompletionBar(c *ui.Context, t *ui.Theme, tab *Tab, st *gqlTabState, m *gqlMessages, p uikit.Palette) {
	s := gr65GqlStateFor(st)
	ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		trigger := ui.Button(c, m.CompletionTrigger).Key("gr65-gql-complete-btn").
			Label(m.CompletionTrigger).KeepFocus()
		if uikit.ActionCursor(trigger).Clicked() {
			a.gr65GqlTriggerCompletion(tab)
		}
		if s.notice != "" {
			fg, _, _ := uikit.NoticeColors(p, s.noticeTone)
			ui.Text(c, s.notice).FontSize(11).TextColor(fg).SingleLine().Shrink(1)
		}
	})
	if !s.open || len(s.result.Items) == 0 {
		return
	}
	shown := s.result.Items
	if len(shown) > gr65GqlMaxDisplayItems {
		shown = shown[:gr65GqlMaxDisplayItems]
	}
	chosen := -1
	closePanel := false

	ui.Column(c).Key("gr65-gql-complete-panel").FillWidth().Gap(4).Padding(6, 8).
		Radius(6).Background(p.Sidebar).BorderWidth(1).BorderColor(p.Hairline).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, gr65GqlSummaryLabel(m, s.result)).FontSize(11).Bold().TextColor(p.Text).SingleLine().Grow(1)
			closeBtn := ui.Button(c, m.CompletionClose).Key("gr65-gql-complete-close").
				Label(m.CompletionClose).KeepFocus()
			if uikit.ActionCursor(closeBtn).Clicked() {
				closePanel = true
			}
		})
		if s.result.ParentFieldsTruncated {
			ui.Text(c, m.CompletionParentTruncated).FontSize(10).TextColor(p.Warning).SingleLine()
		}
		ui.Scroll(c).Key("gr65-gql-complete-scroll").FillWidth().MaxHeight(168).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for i, it := range shown {
					row := ui.ButtonBase(c).
						Key(fmt.Sprintf("gr65-gql-cand-%d-%s", i, it.Name)).
						Role(ui.RoleListItem).
						Label(it.Name).
						Selected(i == s.selected).
						KeepFocus().
						FillWidth().
						Row().
						Justify(ui.Start).
						AlignItems(ui.Center).
						Gap(8).
						Padding(4, 8).
						Radius(4)
					if i == s.selected {
						row = row.Background(p.Accent.Alpha(0.18))
					}
					if uikit.ActionCursor(row).Clicked() {
						chosen = i
					}
					nameColor := p.Text
					if it.Deprecated {
						nameColor = p.Warning
					}
					row.Children(func() {
						nameText := ui.Text(c, it.Name).Font("monospace").FontSize(12).TextColor(nameColor).SingleLine()
						if i == s.selected {
							nameText.Bold()
						}
						if it.ArgsSummary != "" {
							ui.Text(c, it.ArgsSummary).Font("monospace").FontSize(11).TextColor(p.Faint).SingleLine().Shrink(1)
						}
						if it.Deprecated {
							ui.Text(c, m.CompletionDeprecated).FontSize(10).TextColor(p.Warning).SingleLine()
						}
						ui.Text(c, it.Type).Font("monospace").FontSize(11).TextColor(p.Muted).SingleLine().Margin(0, 0, 0, ui.Auto)
					})
				}
			})
		})
		ui.Text(c, m.CompletionShortcutHint).FontSize(10).TextColor(p.Faint).SingleLine()
	})

	if closePanel {
		s.open = false
		s.selected = 0
		s.result = core.GraphQLCompletionResult{}
		s.focusPending = true
		return
	}
	if chosen >= 0 && chosen < len(shown) {
		a.gr65GqlApplyCompletion(tab, shown[chosen].Name)
	}
}

func (a *App) gr65GqlFinishEditorFocus(st *gqlTabState, edElem ui.Element) {
	if st == nil {
		return
	}
	s := gr65GqlStateFor(st)
	if s.focusPending {
		s.focusPending = false
		edElem.Focus()
	}
}

func gr65GqlSummaryLabel(m *gqlMessages, res core.GraphQLCompletionResult) string {
	shown := min(len(res.Items), gr65GqlMaxDisplayItems)
	if res.Truncated || len(res.Items) > gr65GqlMaxDisplayItems {
		return fmt.Sprintf(m.CompletionTruncatedFmt, res.ParentType, shown, res.TotalMatches)
	}
	return fmt.Sprintf(m.CompletionHeaderFmt, res.ParentType, res.TotalMatches)
}

func gr65GqlStatusNotice(m *gqlMessages, res core.GraphQLCompletionResult) (string, uikit.NoticeTone) {
	switch res.Status {
	case core.GraphQLCompletionNoSchema:
		return m.CompletionNoSchema, uikit.NoticeWarning
	case core.GraphQLCompletionInString:
		return m.CompletionInString, uikit.NoticeNeutral
	case core.GraphQLCompletionInComment:
		return m.CompletionInComment, uikit.NoticeNeutral
	case core.GraphQLCompletionInvalidSelection:
		return m.CompletionInvalidSelection, uikit.NoticeWarning
	case core.GraphQLCompletionTooLarge:
		return m.CompletionTooLarge, uikit.NoticeWarning
	case core.GraphQLCompletionNoContext:
		if label := gr65GqlReasonLabel(m, res.Reason); label != "" {
			return fmt.Sprintf(m.CompletionNoContextFmt, label), uikit.NoticeNeutral
		}
		return m.CompletionNoContext, uikit.NoticeNeutral
	default:
		return "", uikit.NoticeNeutral
	}
}

func gr65GqlReasonLabel(m *gqlMessages, reason string) string {
	switch reason {
	case "root_type_missing":
		return m.CompletionReasonRootMissing
	case "union_requires_fragment":
		return m.CompletionReasonUnion
	case "scalar_parent", "non_composite_parent":
		return m.CompletionReasonScalar
	case "unknown_field":
		return m.CompletionReasonUnknownField
	case "unknown_type":
		return m.CompletionReasonUnknownType
	case "inside_arguments":
		return m.CompletionReasonArgs
	case "variable_definition":
		return m.CompletionReasonVarDefs
	case "directive":
		return m.CompletionReasonDirective
	case "fragment_header", "fragment_spread", "type_condition":
		return m.CompletionReasonFragment
	case "alias_name":
		return m.CompletionReasonAlias
	case "selection_spans_context":
		return m.CompletionReasonSpan
	case "outside_selection":
		return m.CompletionReasonOutside
	case "invalid_token":
		return m.CompletionReasonInvalidToken
	default:
		return ""
	}
}
