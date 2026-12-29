package desktop

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"gorequest/internal/desktop/uikit"
	"gorequest/internal/docedit"
	"gorequest/internal/doctable"
	docmd "gorequest/internal/markdown"
)

// Integration hooks for the parallel U07 (tables) and U08 (mentions) modules.
// All modules are now wired. Variables let the renderer contract be exercised
// independently in tests; the defaults are the production implementations.
var (
	// docTableRenderer, when set by desktop/doc_table*.go (U07), renders an
	// editable GFM table for one complete table block. source is exactly the
	// block's Markdown; replace receives the block's new Markdown and the
	// canvas applies it as one minimal source-range transaction (undoable).
	docTableRenderer = renderDocTableStyled

	// installDocMentionHooks, when set by desktop/doc_mentions*.go (U08),
	// composes completion/hover callbacks onto the active editor. It must
	// wrap the editor's existing OnInput instead of replacing it.
	installDocMentionHooks = (*App).installDocMentionHooks

	// renderDocMentionTools, when set by U08, draws optional mention tools
	// beside the active editor.
	renderDocMentionTools = (*App).renderDocMentionTools
)

// --- block lifecycle ------------------------------------------------------

// adopt points the block editor state at parsed block b: its range, its
// projected content text and the markers that projection hides.
func (be *docBlockEdit) adopt(b docedit.Block) {
	opening := strings.TrimLeft(b.EditText(), " ")
	isFence := len(b.EditText())-len(opening) <= 3 && (strings.HasPrefix(opening, "```") || strings.HasPrefix(opening, "~~~"))
	if be.ed != nil && be.kind != docmd.CodeBlock && b.Kind == docmd.CodeBlock && isFence && !strings.Contains(b.EditText(), "\n") {
		be.codeEnterPending = true
	}
	be.synthetic = false
	be.start, be.end = b.Start, b.End
	be.proj = docedit.NewProjection(b)
	be.base = be.proj.Text()
	be.srcBase = b.EditText()
	be.terminator = b.Terminator()
	be.kind, be.level = b.Kind, b.Level
}

func docBlockComposing(be *docBlockEdit) bool {
	if be == nil {
		return false
	}
	if be.rich != nil && be.rich.marked {
		return true
	}
	return be.ed != nil && docCodeComposing(be.ed)
}

// releaseDocTableBlock hands a committed, renderable GFM table back to the
// table component before rendering so the generic block editor and table cells
// never hold input at the same time. Invalid, oversized, composing, or
// uncommitted blocks stay on the existing block editor path.
func (a *App) releaseDocTableBlock(tab *Tab, st *docViewState, blocks []docedit.Block) {
	if st == nil || st.live == nil || st.live.block == nil || docTableRenderer == nil {
		return
	}
	lv := st.live
	be := lv.block
	if be.synthetic || docBlockComposing(be) {
		return
	}
	if be.ed != nil && be.ed.Buffer.String() != be.base {
		return
	}
	b, ok := docedit.BlockAt(blocks, be.start)
	if !ok || b.Kind != docmd.Table || b.Start != be.start || b.EditText() != be.srcBase {
		return
	}
	if _, err := doctable.Parse(b.Source); err != nil {
		return
	}
	// GFM accepts a single dash and an omitted final pipe. While typing
	// a pipe-framed table the first dash in the last column is therefore
	// already parseable. Keep the input for the rest of that delimiter.
	header, delimiter, _ := strings.Cut(b.Source, "\n")
	if !strings.Contains(delimiter, "\n") && strings.HasSuffix(strings.TrimSpace(header), "|") &&
		!strings.HasSuffix(strings.TrimSpace(delimiter), "|") && be.ed != nil && be.ed.Cursor() == len(be.base) {
		return
	}
	delete(lv.textBlocks, b.Start)
	lv.block = nil
	lv.tableFocusPending = &b
	lv.slashOpen = false
	lv.slashMode = 0
	lv.slashIndex = 0
	lv.slashDismissed = ""
	lv.slashDismissedSet = false
}

// syncDocBlock reconciles the active block's transient editor with the
// canonical buffer before a frame draws it. It commits a pending local edit,
// adopts an external change (undo, another command), or drops a block that no
// longer exists.
func (a *App) syncDocBlock(tab *Tab, st *docViewState) {
	lv := st.live
	if lv == nil || lv.block == nil {
		return
	}
	be := lv.block
	if be.ed != nil {
		be.rememberCaret()
	}
	if be.kind == docmd.CodeBlock && be.ed != nil && docCodeComposing(be.ed) {
		return
	}
	if be.ed == nil {
		lv.block = nil
		return
	}
	src := tab.DocEditor.Buffer.String()
	blocks := lv.blocksFor(src)
	local := be.ed.Buffer.String()

	if be.synthetic {
		if be.start < 0 || be.start > len(src) || be.start != be.end {
			lv.block = nil
			return
		}
		lineEnd := docedit.LineEnd(src, be.start)
		if strings.TrimSpace(src[be.start:lineEnd]) != "" {
			if b, ok := docedit.BlockAt(blocks, be.start); ok {
				be.adopt(b)
				if local != be.base {
					be.ed.Buffer.Reset(be.base)
					be.ed.Select(0, 0)
				}
				return
			}
			lv.block = nil
			return
		}
		if local != "" {
			a.commitDocBlock(tab, st)
		}
		return
	}

	b, ok := docedit.BlockAt(blocks, be.start)
	if !ok {
		lv.block = nil
		return
	}
	be.start, be.end = b.Start, b.End
	if b.EditText() == be.srcBase {
		if local != be.base {
			a.commitDocBlock(tab, st)
		}
		return
	}
	// The canonical block changed under the editor: undo, a slash command,
	// or another view. Canonical wins; the local edit was already committed
	// when it mattered.
	caret := be.ed.Cursor()
	be.adopt(b)
	canon := be.base
	if local != canon {
		be.ed.Buffer.Reset(canon)
		off := max(0, min(caret, len(canon)))
		be.ed.Select(off, off)
	}
}

// commitDocBlock writes the active editor's text back into the canonical
// buffer as one minimal source-range edit. Untouched blocks keep every byte,
// and any directional selection in the block editor is mapped across.
func (a *App) commitDocBlock(tab *Tab, st *docViewState) {
	lv := st.live
	if lv == nil || lv.block == nil {
		return
	}
	be := lv.block
	if be.kind == docmd.CodeBlock && be.ed != nil && docCodeComposing(be.ed) {
		return
	}
	if be.ed == nil {
		return
	}
	local := be.ed.Buffer.String()
	if local == be.base {
		return
	}
	sel := be.ed.Selection()
	// The editor shows content only; the projection writes the block's
	// markers back so the saved Markdown keeps its structure.
	srcText := be.proj.Commit(local)
	srcAnchor := be.proj.SourceOffset(local, sel.Anchor)
	srcHead := be.proj.SourceOffset(local, sel.Head)
	newText := srcText
	if !be.synthetic {
		newText += be.terminator
	}
	oldText := tab.DocEditor.Buffer.Slice(be.start, be.end)
	if oldText == newText {
		return
	}
	tab.Dirty = true
	deltaStart, deltaEnd, replacement := docedit.MinimalChange(oldText, newText)
	buf := tab.DocEditor.Buffer
	lv.carets.sync(buf)
	before := editor.Selection{Anchor: be.start + deltaEnd, Head: be.start + deltaEnd}
	if be.caretBefore != nil {
		before = *be.caretBefore
	}
	after := editor.Selection{Anchor: be.start + srcAnchor, Head: be.start + srcHead}
	buf.Edit(editor.Edit{Start: be.start + deltaStart, End: be.start + deltaEnd, Text: replacement})
	lv.carets.record(buf, before, after)
	be.caretBefore = nil
	a.relocateDocBlockSelection(tab, st, be.start+srcAnchor, be.start+srcHead)
}

// relocateDocBlock points the active editor at the block that now holds
// canonicalCaret, resetting its transient text when the block split, merged
// or was replaced. A caret on a blank line becomes a synthetic empty block.
func (a *App) relocateDocBlock(tab *Tab, st *docViewState, canonicalCaret int) {
	a.relocateDocBlockSelection(tab, st, canonicalCaret, canonicalCaret)
}

func (a *App) relocateDocBlockSelection(tab *Tab, st *docViewState, canonicalAnchor, canonicalHead int) {
	be := st.live.block
	if be == nil {
		return
	}
	src := tab.DocEditor.Buffer.String()
	blocks := docLiveFor(st).blocksFor(src)
	if b, ok := docBlockAtCaret(blocks, canonicalHead); ok {
		wasSynthetic, oldStart, oldEnd := be.synthetic, be.start, be.end
		be.adopt(b)
		moved := wasSynthetic || oldStart != b.Start || oldEnd != b.End || be.ed.Buffer.String() != be.base
		if be.ed.Buffer.String() != be.base {
			be.ed.Buffer.Reset(be.base)
		}
		anchor := max(0, min(be.proj.ProjectedOffset(canonicalAnchor-b.Start), len(be.base)))
		head := max(0, min(be.proj.ProjectedOffset(canonicalHead-b.Start), len(be.base)))
		wantSel := editor.Selection{Anchor: anchor, Head: head}
		if be.ed.Selection() != wantSel {
			be.ed.SetSelections(wantSel)
		}
		if moved {
			be.focusPending = true
		}
		return
	}
	off := docedit.LineStart(src, canonicalHead)
	lineEnd := docedit.LineEnd(src, off)
	if strings.TrimSpace(src[off:lineEnd]) == "" {
		be.synthetic = true
		be.start, be.end = off, off
		be.base = ""
		be.srcBase = ""
		be.proj = docedit.Projection{}
		be.terminator = ""
		be.kind = docmd.Paragraph
		be.level = 0
		if be.ed.Buffer.String() != "" {
			be.ed.Buffer.Reset("")
		}
		if be.ed.Selection() != (editor.Selection{}) {
			be.ed.Select(0, 0)
		}
		be.focusPending = true
		return
	}
	st.live.block = nil
}

// activateDocBlock opens the in-place editor for b. clickY, relative to the
// rendered block, puts the caret near the line clicked.
func (a *App) activateDocBlock(t *ui.Theme, tab *Tab, st *docViewState, b docedit.Block, clickY float32, clickGeometry ...float32) {
	lv := docLiveFor(st)
	if lv.block != nil {
		a.commitDocBlock(tab, st)
	}
	be := &docBlockEdit{focusPending: true}
	be.adopt(b)
	be.ed = a.newDocBlockEditor(t, tab, st, be, be.base)
	line := 0
	if clickY > 0 {
		// A click lands on the line under it: the block's line height in
		// pixels, not the multiplier the editor state keeps.
		line = int(clickY / a.docBlockLinePixels(t, be.kind, be.level))
	}
	line = max(0, min(line, strings.Count(be.base, "\n")))
	off := docLineEndOffset(be.base, line)
	be.ed.Select(off, off)
	if len(clickGeometry) >= 2 && (docSharedTextBlock(b) || b.Kind == docmd.CodeBlock) {
		be.initialClick = &ui.Point{X: clickGeometry[0], Y: clickY}
		be.initialWidth = clickGeometry[1]
	}
	lv.block = be
	lv.slashOpen = false
	lv.slashMode = 0
	lv.slashIndex = 0
	lv.slashDismissed = ""
	lv.slashDismissedSet = false
}

// activateDocSynthetic opens an empty in-place block at off, the start of a
// blank line.
func (a *App) activateDocSynthetic(t *ui.Theme, tab *Tab, st *docViewState, off int) {
	lv := docLiveFor(st)
	if lv.block != nil {
		a.commitDocBlock(tab, st)
	}
	be := &docBlockEdit{
		start: off, end: off, base: "",
		kind: docmd.Paragraph, synthetic: true,
		focusPending: true,
	}
	be.ed = a.newDocBlockEditor(t, tab, st, be, "")
	lv.block = be
	lv.slashOpen = false
	lv.slashMode = 0
	lv.slashIndex = 0
	lv.slashDismissed = ""
	lv.slashDismissedSet = false
}

// docCanvasAppendOffset returns the offset at which a new final block starts,
// adding the blank line Markdown needs to open a new block.
func (a *App) docCanvasAppendOffset(tab *Tab) int {
	src := tab.DocEditor.Buffer.String()
	switch {
	case src == "":
		return 0
	case strings.HasSuffix(src, "\n\n"):
		return len(src)
	case strings.HasSuffix(src, "\n"):
		tab.DocEditor.Buffer.Edit(editor.Edit{Start: len(src), End: len(src), Text: "\n"})
		return len(src) + 1
	default:
		tab.DocEditor.Buffer.Edit(editor.Edit{Start: len(src), End: len(src), Text: "\n\n"})
		return len(src) + 2
	}
}

// newDocBlockEditor builds the transient editor of one block. It shares the
// document's input method handling, but not its buffer: the canonical buffer
// stays the only body text.
func (a *App) newDocBlockEditor(t *ui.Theme, tab *Tab, st *docViewState, be *docBlockEdit, text string) *editor.State {
	ed := &editor.State{
		Buffer:          editor.NewBuffer(text),
		Font:            a.docBlockFont(t, be.kind, be.level),
		LineHeight:      a.docBlockLineHeight(t, be.kind, be.level),
		TabSize:         4,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOff,
		NoFolding:       true,
		NoIndentGuides:  true,
		NoActiveLine:    true,
		NoScrollPastEnd: true,
		NoAutoClose:     true,
		FitContent:      true,
		Label:           "doc-canvas-block",
		Theme:           a.docCanvasEditorTheme(t, be.kind),
	}
	ed.OnInput = func(ev ui.InputEvent) bool { return a.docBlockInput(tab, st, be, ev) }
	if be.kind == docmd.CodeBlock {
		ed.SoftWrap = false
		ed.TabSize = docCodeTabSize(text)
		ed.Buffer.SetLanguage(editor.LanguageNamed(docCodeLanguage(be.srcBase)))
	}
	if be.kind != docmd.CodeBlock && installDocMentionHooks != nil {
		installDocMentionHooks(a, tab, ed)
	}
	return ed
}

// syncDocBlockTheme keeps the transient editor's font and colors in step
// with the block kind and the window theme.
func (a *App) syncDocBlockTheme(be *docBlockEdit, t *ui.Theme) {
	if be == nil || be.ed == nil {
		return
	}
	be.ed.Font = a.docBlockFont(t, be.kind, be.level)
	be.ed.LineHeight = a.docBlockLineHeight(t, be.kind, be.level)
	be.ed.Theme = a.docCanvasEditorTheme(t, be.kind)
	if be.kind == docmd.CodeBlock {
		be.ed.Buffer.SetLanguage(editor.LanguageNamed(docCodeLanguage(be.srcBase)))
		be.ed.SoftWrap = false
		be.ed.OnCompletion = nil
		be.ed.OnHover = nil
		be.ed.OnDefinition = nil
	}
}

// docBlockFont returns the editor font that matches the rendered block.
func (a *App) docBlockFont(t *ui.Theme, kind docmd.Kind, level int) ui.Font {
	th := a.docMarkdownTheme(t)
	f := ui.Font{Family: th.Font, Size: th.FontSize, Weight: 400}
	if f.Family == "" {
		f.Family = "system-ui"
	}
	switch kind {
	case docmd.CodeBlock:
		f.Family = th.CodeFont
		if f.Family == "" {
			f.Family = "monospace"
		}
		f.Size = th.FontSize * th.CodeSize
	case docmd.Heading:
		i := max(0, min(level-1, 5))
		f.Size = th.FontSize * th.Headings[i].Size
		f.Weight = th.Headings[i].Weight
	}
	return f
}

// docBlockLineHeight is the editor's line height, a multiple of the font
// size, matching the rendered block's leading.
func (a *App) docBlockLineHeight(t *ui.Theme, kind docmd.Kind, _ int) float32 {
	th := a.docMarkdownTheme(t)
	if kind == docmd.CodeBlock {
		return th.CodeLineHeight
	}
	return th.LineHeight
}

// docBlockLinePixels is one line of the block in DIPs: the font size times
// the line-height multiplier. It is what a click's vertical offset divides
// to find the line clicked.
func (a *App) docBlockLinePixels(t *ui.Theme, kind docmd.Kind, level int) float32 {
	f := a.docBlockFont(t, kind, level)
	lh := a.docBlockLineHeight(t, kind, level)
	if f.Size <= 0 || lh <= 0 {
		return 20
	}
	return f.Size * lh
}

// docMarkdownTheme resolves the user's Markdown preferences against the
// default theme, so the canvas and its in-place editors share one scale.
func (a *App) docMarkdownTheme(t *ui.Theme) *markdown.Theme {
	th := markdown.DefaultTheme(t)
	if a.mgr != nil {
		pol := a.mgr.workspacePrefs().markdownPolicy().theme(t)
		if pol.FontSize > 0 {
			th.FontSize = pol.FontSize
		}
		if pol.LineHeight > 0 {
			th.LineHeight = pol.LineHeight
		}
	}
	return th
}

// docCanvasEditorTheme colors a block editor so it sits invisibly on the
// canvas, with the app's selection and caret colors.
func (a *App) docCanvasEditorTheme(t *ui.Theme, kind docmd.Kind) *editor.Theme {
	p := uikit.PaletteFor(t)
	ct := editor.DefaultTheme(t)
	ct.Background = p.BG
	ct.Text = p.Text
	ct.ActiveLine = p.BG
	ct.LineNumber = p.BG
	ct.ActiveLineNumber = p.BG
	ct.IndentGuide = p.BG
	ct.ActiveIndentGuide = p.BG
	ct.WrapGuide = p.BG
	ct.Whitespace = p.BG
	ct.Selection = p.Accent.Alpha(0.25)
	ct.InactiveSelection = p.Accent.Alpha(0.14)
	ct.Cursor = p.Accent
	if kind == docmd.CodeBlock {
		th := a.docMarkdownTheme(t)
		code := *th.CodeColors
		ct = &code
		ct.Background = th.CodeBlockBackground.Over(p.BG)
		ct.Cursor = p.Accent
		ct.Selection = p.Accent.Alpha(0.25)
	}
	if kind == docmd.Quote {
		ct.Text = p.Muted
	}
	return ct
}

// docLineEndOffset returns the byte offset just past line in text, where a
// click on the block puts the caret so typing continues that line.
func docLineEndOffset(text string, line int) int {
	start := docLineOffset(text, line)
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		return start + i
	}
	return len(text)
}

// docLineOffset returns the byte offset of line in text.
func docLineOffset(text string, line int) int {
	if line <= 0 {
		return 0
	}
	off := 0
	for i := 0; i < line; i++ {
		j := strings.IndexByte(text[off:], '\n')
		if j < 0 {
			return len(text)
		}
		off += j + 1
	}
	return off
}

// --- input ----------------------------------------------------------------

// docBlockInput handles the keys the in-place editor must keep for the
// canvas: global undo/redo, block merge, slash menu navigation and escape.
// Everything else goes to the editor, whose input method composition is
// untouched (composition keys never reach OnInput).
func (a *App) docBlockInput(tab *Tab, st *docViewState, be *docBlockEdit, ev ui.InputEvent) bool {
	lv := st.live
	if lv == nil || lv.block != be {
		return false
	}
	// Push the text typed so far into the canonical buffer before this event
	// edits it, so a save or an external refresh that lands between frames
	// sees every keystroke but the one being handled.
	if docInputEdits(ev) {
		if tab.DocEditor.Buffer.Len() <= 256<<10 {
			a.commitDocBlock(tab, st)
		}
		be.rememberCaret()
	}
	// The transient edit is not in the canonical buffer until the next frame.
	// Mark the tab dirty as the key comes, so an external refresh in that
	// window goes through the conflict flow instead of replacing the edit.
	if ev.Kind == ui.InputText {
		be.codeEnterPending = false
		tab.Dirty = true
	}
	if ev.Kind == ui.InputKeyDown {
		switch ev.Key {
		case ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter, ui.KeyTab:
			tab.Dirty = true
		}
	}
	if ev.Kind == ui.InputCommand {
		switch ev.Text {
		case "undo":
			a.docBlockUndo(tab, st, false)
			return true
		case "redo":
			a.docBlockUndo(tab, st, true)
			return true
		case "bold":
			a.docBlockWrap(be, "**", "**")
			return true
		case "italic":
			a.docBlockWrap(be, "*", "*")
			return true
		}
	}
	// Menu keys are taken on the press when the editor sees it, so Enter does
	// not also insert a newline. Some keys are claimed by the window before
	// the editor (⌘Z is the app's toast undo); for those only the release
	// arrives, so the same handling runs there as a fallback.
	if ev.Kind == ui.InputKeyUp {
		if lv.keyUpIgnore == ev.Key {
			lv.keyUpIgnore = 0
			return false
		}
		if lv.slashOpen {
			switch ev.Key {
			case ui.KeyUp:
				a.docSlashMove(st, -1)
				return true
			case ui.KeyDown:
				a.docSlashMove(st, 1)
				return true
			case ui.KeyEnter:
				a.docSlashChoose(tab, st)
				return true
			case ui.KeyEscape:
				lv.slashDismissed = lv.slashQuery
				lv.slashDismissedSet = true
				lv.slashOpen = false
				lv.slashMode = 0
				return true
			}
		}
		if ev.Mods == 0 && ev.Key == ui.KeyEscape {
			a.commitDocBlock(tab, st)
			lv.block = nil
			return true
		}
		return false
	}
	if ev.Kind != ui.InputKeyDown {
		return false
	}
	if lv.slashOpen {
		switch ev.Key {
		case ui.KeyUp:
			lv.keyUpIgnore = ev.Key
			a.docSlashMove(st, -1)
			return true
		case ui.KeyDown:
			lv.keyUpIgnore = ev.Key
			a.docSlashMove(st, 1)
			return true
		case ui.KeyEnter:
			lv.keyUpIgnore = ev.Key
			a.docSlashChoose(tab, st)
			return true
		case ui.KeyEscape:
			lv.keyUpIgnore = ev.Key
			lv.slashDismissed = lv.slashQuery
			lv.slashDismissedSet = true
			lv.slashOpen = false
			lv.slashMode = 0
			return true
		}
	}
	if ev.Mods == 0 && ev.Key == ui.KeyEscape {
		lv.keyUpIgnore = ev.Key
		a.commitDocBlock(tab, st)
		lv.block = nil
		return true
	}
	switch {
	case (ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) && ev.Key == ui.KeyZ:
		a.docBlockUndo(tab, st, false)
		return true
	case (ev.Mods == (ui.Cmd|ui.Shift) || ev.Mods == (ui.Ctrl|ui.Shift)) && ev.Key == ui.KeyZ:
		a.docBlockUndo(tab, st, true)
		return true
	case ev.Mods == ui.Cmd && ev.Key == ui.KeyB:
		a.docBlockWrap(be, "**", "**")
		return true
	case ev.Mods == ui.Cmd && ev.Key == ui.KeyI:
		a.docBlockWrap(be, "*", "*")
		return true
	}
	if be.kind == docmd.CodeBlock {
		if be.codeEnterPending {
			be.codeEnterPending = false
			if ev.Mods == 0 && ev.Key == ui.KeyEnter {
				// Typing an opening fence reprojects its empty body immediately.
				// The first Enter enters that body rather than inserting a blank line.
				if be.terminator == "" {
					tab.DocEditor.Buffer.Edit(editor.Edit{Start: be.end, End: be.end, Text: "\n"})
					be.end++
					be.terminator = "\n"
				}
				return true
			}
		}
		return false
	}
	if ev.Mods == 0 && ev.Key == ui.KeyBackspace {
		sel := be.ed.Selection()
		if sel.Start() == 0 && sel.End() == 0 {
			if be.synthetic {
				return a.docBackspaceSynthetic(tab, st)
			}
			if be.proj.Active() {
				// The hidden marker is the block's identity: Backspace at
				// the start turns the block into plain text first, and only
				// a second press joins it to the block before.
				return a.docUnprojectBlock(tab, st)
			}
			return a.docMergePrevious(tab, st)
		}
	}
	if ev.Mods == 0 && ev.Key == ui.KeyDelete {
		sel := be.ed.Selection()
		if sel.Start() == sel.End() && sel.Head == be.ed.Buffer.Len() {
			return a.docMergeNext(tab, st)
		}
	}
	return false
}

// docInputEdits reports whether an input event changes the text, so the
// canvas commits the pending block text before it.
func docInputEdits(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputText:
		return true
	case ui.InputCommand:
		switch ev.Text {
		case "paste", "pasteAndMatchStyle", "cut", "delete":
			return true
		}
	case ui.InputKeyDown:
		switch ev.Key {
		case ui.KeyBackspace, ui.KeyDelete, ui.KeyEnter, ui.KeyTab:
			return true
		}
	}
	return false
}

// docBlockUndo routes undo and redo to the document's single history.
func (a *App) docBlockUndo(tab *Tab, st *docViewState, redo bool) {
	be := st.live.block
	if be == nil {
		return
	}
	a.commitDocBlock(tab, st)
	buf := tab.DocEditor.Buffer
	h := &st.live.carets
	h.sync(buf)
	step := h.current.undo
	if redo {
		step = h.current.redo
	}
	old := buf.String()
	var ok bool
	if redo {
		ok = buf.Redo()
	} else {
		ok = buf.Undo()
	}
	if !ok {
		return
	}
	src := buf.String()
	// Unknown transactions still target the actual changed source range. No
	// stale caret record is replayed after another view has changed history.
	start, _, replacement := docedit.MinimalChange(old, src)
	target := editor.Selection{Anchor: start + len(replacement), Head: start + len(replacement)}
	if step != nil {
		target = step.before
		h.current = step.from
		if redo {
			target = step.after
			h.current = step.to
		}
		h.version = buf.Version()
	} else {
		h.sync(buf)
	}
	be.caretBefore = nil
	be.initialClick = nil
	be.codeEnterPending = false
	a.relocateDocBlockSelection(tab, st, target.Anchor, target.Head)
	if st.live.block != nil {
		st.live.block.focusPending = true
		st.live.block.rememberCaret()
	}
	tab.DocEditor.Select(target.Anchor, target.Head)
	tab.Dirty = buf.Modified()
}

// docUnprojectBlock turns the active block into plain paragraph text: it
// commits any pending edit, then replaces the block's source with its
// content, dropping the heading, quote or list markers in one undoable edit.
func (a *App) docUnprojectBlock(tab *Tab, st *docViewState) bool {
	be := st.live.block
	if be == nil || be.synthetic || !be.proj.Active() {
		return false
	}
	a.commitDocBlock(tab, st)
	be = st.live.block
	if be == nil || !be.proj.Active() {
		return true
	}
	text := be.proj.Text() + be.terminator
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: be.start, End: be.end, Text: text})
	a.relocateDocBlock(tab, st, be.start)
	if st.live.block != nil {
		st.live.block.focusPending = true
	}
	return true
}

// docBackspaceSynthetic collapses an empty blank-line block back into the end
// of the preceding text block when Backspace is pressed at offset 0.
func (a *App) docBackspaceSynthetic(tab *Tab, st *docViewState) bool {
	be := st.live.block
	if be == nil || !be.synthetic || be.ed.Buffer.Len() != 0 || be.start <= 0 {
		return false
	}
	src := tab.DocEditor.Buffer.String()
	blocks := docLiveFor(st).blocksFor(src)
	prev, ok := docedit.PreviousBlock(blocks, be.start)
	if !ok || !docCanMergeText(prev) {
		return false
	}
	lineEnd := docedit.LineEnd(src, be.start)
	if strings.TrimSpace(src[prev.End:lineEnd]) != "" {
		return false
	}
	replacement := ""
	if lineEnd < len(src) {
		// Keep a single blank line before any block that follows.
		replacement = "\n"
		for lineEnd < len(src) && src[lineEnd] == '\n' {
			lineEnd++
		}
	}
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: prev.End, End: lineEnd, Text: replacement})
	caret := prev.End - len(prev.Terminator())
	a.relocateDocBlock(tab, st, caret)
	if st.live.block != nil {
		st.live.block.focusPending = true
	}
	return true
}

// docCanMergeText reports whether two adjacent blocks can join their prose
// without corrupting fences, tables, rules or front matter.
func docCanMergeText(b docedit.Block) bool {
	if b.FrontMatter {
		return false
	}
	switch b.Kind {
	case docmd.Paragraph, docmd.Heading, docmd.Quote, docmd.List:
		return true
	}
	return false
}

// docMergeTextBlocks merges right onto the end of left while preserving any
// projected markers (such as setext underlines, closing '#' or remaining list
// items).
func docMergeTextBlocks(left, right docedit.Block) (merged string, caretOffset int, ok bool) {
	if !docCanMergeText(left) || !docCanMergeText(right) {
		return "", 0, false
	}
	lp := docedit.NewProjection(left)
	rp := docedit.NewProjection(right)
	rightText := rp.Text()
	tail := ""
	if rp.Active() {
		if first, _, more := strings.Cut(rightText, "\n"); more {
			rightText = first
			srcBody := right.EditText()
			if nl := strings.IndexByte(srcBody, '\n'); nl >= 0 {
				tail = "\n\n" + srcBody[nl+1:]
			}
		}
	}
	joined := lp.Text() + rightText
	merged = lp.Commit(joined) + tail + right.Terminator()
	caretOffset = lp.SourceOffset(joined, len(lp.Text()))
	return merged, caretOffset, true
}

// docMergePrevious joins the active block into the block before it, as
// Backspace at the block's start does in a block editor.
func (a *App) docMergePrevious(tab *Tab, st *docViewState) bool {
	be := st.live.block
	if be == nil || be.synthetic {
		return false
	}
	a.commitDocBlock(tab, st)
	src := tab.DocEditor.Buffer.String()
	blocks := docLiveFor(st).blocksFor(src)
	cur, ok := docedit.BlockAt(blocks, be.start)
	if !ok {
		return false
	}
	prev, ok := docedit.PreviousBlock(blocks, cur.Start)
	if !ok {
		return false
	}
	merged, caretOff, ok := docMergeTextBlocks(prev, cur)
	if !ok {
		return false
	}
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: prev.Start, End: cur.End, Text: merged})
	a.relocateDocBlock(tab, st, prev.Start+caretOff)
	if st.live.block != nil {
		st.live.block.focusPending = true
	}
	return true
}

// docMergeNext joins the block after the active one into it, as Delete at
// the block's end does.
func (a *App) docMergeNext(tab *Tab, st *docViewState) bool {
	be := st.live.block
	if be == nil || be.synthetic {
		return false
	}
	a.commitDocBlock(tab, st)
	src := tab.DocEditor.Buffer.String()
	blocks := docLiveFor(st).blocksFor(src)
	cur, ok := docedit.BlockAt(blocks, be.start)
	if !ok {
		return false
	}
	next, ok := docedit.NextBlock(blocks, cur.End)
	if !ok {
		return false
	}
	merged, caretOff, ok := docMergeTextBlocks(cur, next)
	if !ok {
		return false
	}
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: cur.Start, End: next.End, Text: merged})
	a.relocateDocBlock(tab, st, cur.Start+caretOff)
	if st.live.block != nil {
		st.live.block.focusPending = true
	}
	return true
}
