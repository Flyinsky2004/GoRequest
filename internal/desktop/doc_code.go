package desktop

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"gorequest/internal/desktop/uikit"
	"gorequest/internal/docedit"
	docmd "gorequest/internal/markdown"
)

func docCodeLanguage(source string) string {
	line, _, _ := strings.Cut(source, "\n")
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return ""
	}
	line = trimmed
	if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
		return ""
	}
	info := strings.TrimLeft(line, string(line[0]))
	fields := strings.Fields(info)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// Both states retain the same native editor, including its layout, pointer
// selection and horizontal scroll. Activation never translates a preview
// coordinate or replaces the input client after the first pointer press.
func (a *App) docCanvasCodeBlock(c *ui.Context, t *ui.Theme, tab *Tab, st *docViewState, b docedit.Block, be *docBlockEdit) {
	lv := docLiveFor(st)
	if lv.codeBlocks == nil {
		lv.codeBlocks = map[int]*docBlockEdit{}
	}
	if be == nil {
		be = lv.codeBlocks[b.Start]
		if be == nil || be.srcBase != b.EditText() {
			be = &docBlockEdit{}
			be.adopt(b)
			be.ed = a.newDocBlockEditor(t, tab, st, be, be.base)
			lv.codeBlocks[b.Start] = be
		}
	}
	lv.codeBlocks[be.start] = be
	a.syncDocBlockTheme(be, t)
	be.rich = nil
	be.initialClick = nil
	be.ed.ReadOnly = lv.block != be
	if lv.canvasOpts != nil {
		be.ed.SoftWrap = lv.canvasOpts.WrapCode
	}
	be.ed.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && lv.block != be {
			a.commitDocBlock(tab, st)
			lv.block = be
			be.focusPending = true
			lv.slashOpen = false
		}
		return a.docBlockInput(tab, st, be, ev)
	}
	th := a.docMarkdownTheme(t)
	pad := th.FontSize * th.CodeBlockPadding
	host := ui.Column(c).FillWidth().Padding(2, 8).Key(fmt.Sprintf("doc-code:%d", be.start))
	host.Label(docBlockLabel(docedit.Block{Start: be.start, Kind: be.kind}))
	host.Children(func() {
		ui.Column(c).FillWidth().Background(th.CodeBlockBackground.Over(uikit.PaletteFor(t).BG)).Border(1, th.CodeBlockBorder).Radius(th.CodeBlockRadius).Clip().Children(func() {
			ui.Row(c).Label("doc-code-header").FillWidth().AlignItems(ui.Center).Padding(th.FontSize*.35, th.FontSize*.4, 0, pad).Children(func() {
				a.docCodeLanguagePicker(c, t, tab, st, be)
				ui.Spacer(c)
				copyLabel := "复制"
				if a.interopLanguage() == langEnglish {
					copyLabel = "Copy"
				}
				copy := ui.ButtonBase(c).Label("doc-code-copy").Padding(th.FontSize*.2, th.FontSize*.45).Radius(5).Gap(th.FontSize * .3)
				if copy.Hovered() {
					copy.Background(th.Text.Alpha(.08))
				}
				copy.Children(func() {
					ui.Icon(c, uikit.IconCopy).Size(th.FontSize*.95, th.FontSize*.95).TextColor(th.Muted)
					ui.Text(c, copyLabel).FontSize(th.FontSize * .8).TextColor(th.Muted)
				})
				if copy.Clicked() {
					c.WriteClipboard(be.ed.Buffer.String())
				}
			})
			// editor.View contributes 4 DIP of text inset; compensate at the edge
			// so the code starts at the Markdown theme's padding in either state.
			ui.Column(c).FillWidth().Padding(th.FontSize*.25, max(0, pad-4), pad, max(0, pad-4)).Children(func() {
				view := editor.View(c, be.ed).FillWidth().Label("doc-canvas-editor")
				if be.focusPending {
					view.Focus()
					be.focusPending = false
					c.Invalidate()
				}
			})
		})
	})
}

// docCodeLanguagePicker draws one code block's language control in its header.
// A real fence gets the workbench's themed drop-down, compact so the copy
// button keeps its room; an indented code block cannot carry a language, so it
// keeps a read-only plain label and is never restructured. The control is
// labeled with the block's own language so several blocks stay distinguishable.
func (a *App) docCodeLanguagePicker(c *ui.Context, t *ui.Theme, tab *Tab, st *docViewState, be *docBlockEdit) {
	th := a.docMarkdownTheme(t)
	english := a.interopLanguage() == langEnglish
	token := docCodeLanguage(be.srcBase)
	display := docCodeLanguageDisplay(token, english)
	if _, ok := docCodeFenceLine(be.srcBase); !ok {
		ui.Text(c, display).FontSize(th.FontSize * .8).TextColor(th.Muted).Unselectable()
		return
	}
	choice := display
	sel := uikit.ActionCursor(uikit.Select(c, &choice, docCodeLanguageMenu(english), uikit.SameIcon(uikit.IconCode))).
		Height(max(th.FontSize*1.5, 22)).
		Padding(0, 6).
		MaxWidthPercent(60)
	sel.Label(docCodeLanguageControlLabel(english, display))
	if !sel.Changed() {
		return
	}
	// The popup took the keyboard focus and gives it back to its trigger, not
	// to the document; hand it to the active block's editor in this frame, so
	// the selection survives and the next keystrokes are not lost.
	if tab != nil && st != nil && st.live != nil && be == st.live.block {
		be.focusPending = true
	}
	lang, ok := docCodeLanguageToken(choice, english)
	if !ok {
		return
	}
	if a.docCodeSetLanguage(tab, st, be, lang) {
		c.Invalidate()
	}
}

// docBlockComposing reports whether a block's editor is in the middle of an
// input method composition. The native code editor keeps its preedit in the
// editor's buffer, while the rich document input tracks its own marked text;
// both must refuse a language switch, since committing either would write the
// unfinished preedit into the document.
func docBlockComposing(be *docBlockEdit) bool {
	if be == nil {
		return false
	}
	if be.rich != nil && be.rich.marked {
		return true
	}
	return be.ed != nil && docCodeComposing(be.ed)
}

// docCodeSetLanguage rewrites one code block's opening fence language as a
// single canonical-buffer edit, so the document keeps one history and saving
// needs no extra path. Pending text of the active block is committed first
// through the normal canvas flow, an unfinished IME composition refuses the
// switch, and the target is re-derived from the current source after that
// commit so no edit is written to a range from an earlier frame. The target
// block's body, fences, indentation, line endings and extra info are kept.
// Languages outside the picker's catalog are never written.
func (a *App) docCodeSetLanguage(tab *Tab, st *docViewState, be *docBlockEdit, lang string) bool {
	if tab == nil || be == nil || be.kind != docmd.CodeBlock || be.ed == nil {
		return false
	}
	if lang != "" {
		if _, ok := docCodeLanguageCanonical(lang); !ok {
			return false
		}
	}
	lv := docLiveFor(st)
	if docBlockComposing(be) {
		return false
	}
	frameSrc := tab.DocEditor.Buffer.String()
	target, ok := docedit.BlockAt(lv.blocksFor(frameSrc), be.start)
	if !ok || target.Start != be.start || target.Kind != docmd.CodeBlock || target.EditText() != be.srcBase {
		// The picker must still point at the exact block it showed; another
		// code block at the same offset is never rewritten.
		return false
	}
	active := lv.block
	if active != nil && active != be && docBlockComposing(active) {
		// Committing a block in the middle of an input method composition
		// would write its unfinished preedit; refuse until it finishes.
		return false
	}
	activeStart, activeEnd := 0, 0
	if active != nil {
		activeStart, activeEnd = active.start, active.end
		a.commitDocBlock(tab, st)
	}
	src := tab.DocEditor.Buffer.String()
	targetStart := target.Start
	if active != nil {
		switch {
		case active == be:
			// commitDocBlock relocated the active block; use its current range.
			if lv.block != be {
				return false
			}
			targetStart = be.start
		case activeEnd <= target.Start:
			// The commit lies before the target, which moved by its delta.
			targetStart += len(src) - len(frameSrc)
		case activeStart >= target.End:
			// The commit lies after the target, whose range is unchanged.
		default:
			return false
		}
	}
	current, ok := docedit.BlockAt(lv.blocksFor(src), targetStart)
	if !ok || current.Start != targetStart || current.Kind != docmd.CodeBlock {
		return false
	}
	if active != be && current.EditText() != target.EditText() {
		// Committing another block must never change the source the picker
		// showed; refuse anything else rather than editing the wrong block.
		return false
	}
	newText, ok := docCodeWithLanguage(current.EditText(), lang)
	if !ok || newText == current.EditText() {
		return false
	}
	oldText := tab.DocEditor.Buffer.Slice(current.Start, current.End)
	newFull := newText + current.Terminator()
	start, end, replacement := docedit.MinimalChange(oldText, newFull)
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: current.Start + start, End: current.Start + end, Text: replacement})
	tab.Dirty = true
	return true
}

// MyGo v0.7.4 keeps preedit in Buffer but exposes no State composition query.
// Read only this boolean through reflection (no unsafe, no private mutation).
// The version contract is exercised by TestM02NativeCompositionContract; remove
// this bridge when the upstream State exposes MarkedRange/Composing publicly.
func docCodeComposing(ed *editor.State) bool {
	return reflect.ValueOf(ed).Elem().FieldByName("ed").FieldByName("markedActive").Bool()
}

// Prefer the existing space indentation unit; tabs retain the usual four
// display columns. This changes typing behavior, never the saved whitespace.
func docCodeTabSize(text string) int {
	unit := 0
	for _, line := range strings.Split(text, "\n") {
		n := len(line) - len(strings.TrimLeft(line, " "))
		if n == 0 || strings.TrimSpace(line) == "" {
			continue
		}
		if unit == 0 {
			unit = n
		} else {
			for n != 0 {
				unit, n = n, unit%n
			}
		}
	}
	if unit >= 1 && unit <= 8 {
		return unit
	}
	return 4
}
