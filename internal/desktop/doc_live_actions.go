package desktop

import (
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"gorequest/internal/docedit"
	"gorequest/internal/doctable"
	docmd "gorequest/internal/markdown"
)

// This file continues the canvas with formatting actions, the U07 table
// replacement callback, asset insertion and the save/mode flush points.

// --- formatting -----------------------------------------------------------

// docBlockWrap wraps the active editor's selection, one local edit that the
// next frame commits as one undo step.
func (a *App) docBlockWrap(be *docBlockEdit, left, right string) {
	if be == nil || be.ed == nil || be.kind == docmd.CodeBlock {
		return
	}
	be.rememberCaret()
	sel := be.ed.Selection()
	start, end := sel.Start(), sel.End()
	text := be.ed.Buffer.Slice(start, end)
	be.ed.Select(start, end)
	be.ed.Insert(left + text + right)
	be.ed.Select(start+len(left), start+len(left)+len(text))
}

// docWrapSelection routes the Insert menu's bold/italic to the active block
// when the canvas is editing one.
func (a *App) docWrapSelection(tab *Tab, st *docViewState, left, right string) {
	if st != nil && st.live != nil && st.live.block != nil {
		a.docBlockWrap(st.live.block, left, right)
		return
	}
	wrapDocSelection(tab, left, right)
}

// docInsertLink routes the Insert menu's link to the active block.
func (a *App) docInsertLink(tab *Tab, st *docViewState) {
	if st == nil || st.live == nil || st.live.block == nil {
		insertDocLink(tab)
		return
	}
	be := st.live.block
	if be.kind == docmd.CodeBlock {
		return
	}
	be.rememberCaret()
	sel := be.ed.Selection()
	start, end := sel.Start(), sel.End()
	text := be.ed.Buffer.Slice(start, end)
	if strings.TrimSpace(text) == "" {
		text = "text"
	}
	prefix := "[" + text + "]("
	be.ed.Select(start, end)
	be.ed.Insert(prefix + "url)")
	be.ed.Select(start+len(prefix), start+len(prefix)+3)
}

func docTableTemplateBody(before, after string) (string, bool) {
	if before != "" {
		return "", false
	}
	body := strings.TrimPrefix(after, "\r\n")
	if body == after {
		body = strings.TrimPrefix(after, "\n")
	}
	if !strings.HasPrefix(body, "|") {
		return "", false
	}
	if _, err := doctable.Parse(body); err != nil {
		return "", false
	}
	return body, true
}

func docTableTrailingSep(src string, at int, body string) string {
	if at >= len(src) || !strings.HasSuffix(body, "\n") {
		return ""
	}
	nextEnd := docedit.LineEnd(src, at)
	if strings.TrimSpace(src[at:nextEnd]) != "" {
		return "\n"
	}
	return ""
}

// docInsertTemplate routes the Insert menu's code/table templates to the
// active block. When the active block projects away heading, quote or list
// markers, a block-level template opens a new block directly after it instead
// of embedding fences or table pipes inside the projected prefix.
func (a *App) docInsertTemplate(tab *Tab, st *docViewState, before, after string) {
	tableBody, isTable := docTableTemplateBody(before, after)
	if st == nil || st.live == nil || st.live.block == nil {
		if isTable && tab != nil && tab.DocEditor != nil && tab.Section == docSectionCanvas {
			src := tab.DocEditor.Buffer.String()
			cur := max(0, min(tab.DocEditor.Cursor(), len(src)))
			prefix := ""
			if cur > 0 {
				if src[cur-1] == '\n' {
					prefix = "\n"
				} else {
					prefix = "\n\n"
				}
			}
			suffix := docTableTrailingSep(src, cur, tableBody)
			if cur < len(src) && src[cur] != '\n' {
				suffix = "\n"
			}
			tab.DocEditor.Buffer.Edit(editor.Edit{Start: cur, End: cur, Text: prefix + tableBody + suffix})
			tab.DocEditor.Select(cur+len(prefix), cur+len(prefix))
			tab.Dirty = tab.DocEditor.Buffer.Modified()
			return
		}
		insertDocTemplate(tab, before, after)
		return
	}
	be := st.live.block
	if be.kind == docmd.CodeBlock {
		return
	}
	if isTable && be.kind != docmd.Table {
		if docBlockComposing(be) {
			return
		}
		a.commitDocBlock(tab, st)
		be = st.live.block
		if be == nil {
			a.docInsertTemplate(tab, st, before, after)
			return
		}
		if be.kind == docmd.CodeBlock {
			return
		}
		if be.kind != docmd.Table {
			src := tab.DocEditor.Buffer.String()
			if be.synthetic {
				prefix := ""
				if be.start > 0 && src[be.start-1] != '\n' {
					prefix = "\n"
				}
				suffix := docTableTrailingSep(src, be.start, tableBody)
				tab.DocEditor.Buffer.Edit(editor.Edit{Start: be.start, End: be.start, Text: prefix + tableBody + suffix})
				tab.Dirty = tab.DocEditor.Buffer.Modified()
				a.relocateDocBlock(tab, st, be.start+len(prefix))
				a.releaseDocTableBlock(tab, st, docLiveFor(st).blocksFor(tab.DocEditor.Buffer.String()))
				return
			}
			if be.proj.Active() || be.ed == nil || be.ed.Cursor() >= be.ed.Buffer.Len() {
				sep := "\n"
				if be.terminator == "" {
					sep = "\n\n"
				}
				insertAt := be.end
				suffix := docTableTrailingSep(src, insertAt, tableBody)
				tab.DocEditor.Buffer.Edit(editor.Edit{Start: insertAt, End: insertAt, Text: sep + tableBody + suffix})
				tab.Dirty = tab.DocEditor.Buffer.Modified()
				a.relocateDocBlock(tab, st, insertAt+len(sep))
				a.releaseDocTableBlock(tab, st, docLiveFor(st).blocksFor(tab.DocEditor.Buffer.String()))
				return
			}
			local := be.ed.Buffer.String()
			cur := max(0, min(be.ed.Cursor(), len(local)))
			pos := be.start + be.proj.SourceOffset(local, cur)
			prefix := ""
			if cur > 0 {
				if local[cur-1] == '\n' {
					prefix = "\n"
				} else {
					prefix = "\n\n"
				}
			}
			suffix := ""
			if local[cur] != '\n' {
				suffix = "\n"
			}
			tab.DocEditor.Buffer.Edit(editor.Edit{Start: pos, End: pos, Text: prefix + tableBody + suffix})
			tab.Dirty = tab.DocEditor.Buffer.Modified()
			a.relocateDocBlock(tab, st, pos+len(prefix))
			a.releaseDocTableBlock(tab, st, docLiveFor(st).blocksFor(tab.DocEditor.Buffer.String()))
			return
		}
	}
	if be.proj.Active() {
		a.commitDocBlock(tab, st)
		be = st.live.block
		if be == nil {
			insertDocTemplate(tab, before, after)
			return
		}
		sep := "\n"
		if be.terminator == "" {
			sep = "\n\n"
		}
		lead := strings.TrimPrefix(before, "\n")
		text := sep + lead + after
		insertAt := be.end
		tab.DocEditor.Buffer.Edit(editor.Edit{Start: insertAt, End: insertAt, Text: text})
		tab.Dirty = tab.DocEditor.Buffer.Modified()
		a.relocateDocBlock(tab, st, insertAt+len(sep)+len(lead))
		return
	}
	cur := be.ed.Cursor()
	be.ed.Select(cur, cur)
	be.ed.Insert(before + after)
	be.ed.Select(cur+len(before), cur+len(before))
}

// --- table integration ----------------------------------------------------

// replaceDocBlockSource applies a U07 table edit as one minimal transaction.
func (a *App) replaceDocBlockSource(tab *Tab, st *docViewState, b docedit.Block, newSource string) {
	a.commitDocBlock(tab, st)
	src := tab.DocEditor.Buffer.String()
	blocks := docLiveFor(st).blocksFor(src)
	nb, ok := docedit.BlockAt(blocks, b.Start)
	if !ok {
		return
	}
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: nb.Start, End: nb.End, Text: newSource})
	if st.live != nil && st.live.block != nil && st.live.block.start == nb.Start {
		a.relocateDocBlock(tab, st, nb.Start)
	}
}

// --- asset insertion ------------------------------------------------------

// chooseDocAssetAt is chooseDocAsset for the canvas: the picked image is
// inserted into the active block when it is still active, else at the
// document caret.
func (a *App) chooseDocAssetAt(tab *Tab, st *docViewState, targetDir string) {
	be := (*docBlockEdit)(nil)
	if st != nil && st.live != nil {
		be = st.live.block
	}
	a.chooseDocAssetWith(tab, targetDir, func(md string) {
		if st != nil && st.live != nil && st.live.block == be && be != nil {
			cur := be.ed.Cursor()
			be.ed.Select(cur, cur)
			be.ed.Insert(md)
			return
		}
		if tab.DocEditor == nil {
			return
		}
		cur := tab.DocEditor.Cursor()
		tab.DocEditor.Select(cur, cur)
		tab.DocEditor.Insert(md)
	})
}

// flushDocCanvas commits a pending block edit, so saving and mode switches
// keep the last keystroke.
func (a *App) flushDocCanvas(tab *Tab, st *docViewState) {
	if st == nil || st.live == nil {
		return
	}
	a.commitDocBlock(tab, st)
}

// closeDocSlash closes the slash menu without touching the active block.
func (a *App) closeDocSlash(st *docViewState) {
	if st == nil || st.live == nil {
		return
	}
	if st.live.slashOpen {
		st.live.slashDismissed = st.live.slashQuery
		st.live.slashDismissedSet = true
	}
	st.live.slashOpen = false
	st.live.slashMode = 0
	st.live.slashIndex = 0
}
