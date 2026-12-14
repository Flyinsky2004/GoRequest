package desktop

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
	"gorequest/internal/desktop/uikit"
)

// GR62-N: first request without ceremony. A quick draft is an HTTP tab backed
// by a legal in-memory RequestEntry that is deliberately NOT part of the
// project yet: no file exists, no ID/path is reused, and its first explicit
// save asks for a name and location before anything is written. Capture drafts
// and other unsaved tabs are not quick drafts; only tabs created here carry
// Tab.gr62nQuickDraft.
//
// The workspace wiring for these helpers lives in integration.patch
// (workspace.go, app.go, tab.go); this file holds the logic and its views.

// gr62nDraftAfter names what to resume once a quick draft has been named and
// saved for the first time.
type gr62nDraftAfter int

const (
	gr62nSaveStandalone gr62nDraftAfter = iota
	gr62nSaveThenCloseTab
	gr62nSaveThenSaveAll
)

// gr62nDraftSaveState is the pending "name and choose a location" prompt of one
// quick draft. It is UI-thread state owned by the window (App.gr62nDraftSave).
type gr62nDraftSaveState struct {
	tab    *Tab
	after  gr62nDraftAfter
	name   string
	folder string // a folderChoices value: "(root)" or a collections-relative path
	errMsg string
}

// gr62nQuickDraft appends a new in-memory HTTP draft tab to the active project
// window, activates it and asks the next frame to focus its URL field. Nothing
// is written to disk and the request is not added to the project index.
func (a *App) gr62nQuickDraft() error {
	if a == nil {
		return fmt.Errorf("no window")
	}
	ps := a.ps
	if ps == nil || ps.project == nil {
		return fmt.Errorf("%s", a.gr62nMsg().NoProject)
	}
	if a.gr62nDraftSave != nil {
		// One first-save prompt at a time: the user should finish naming the
		// current draft before another one is created behind the dialog.
		return fmt.Errorf("%s", a.gr62nMsg().DraftNeedsName)
	}
	id, rel := gr62nNewDraftIdentity(ps)
	entry := &core.RequestEntry{
		Request: &core.Request{
			SchemaVersion: core.SupportedSchemaVersion,
			ID:            id,
			Name:          a.gr62nMsg().DraftDefaultName,
			Protocol:      core.ProtocolHTTP,
			HTTP:          &core.HTTPDef{Method: "GET", URL: ""},
		},
		RelPath: rel,
	}
	tab := &Tab{
		Kind:            "request",
		Title:           entry.Request.Name,
		Owner:           ps,
		Entry:           entry,
		RespSize:        320,
		gr62nQuickDraft: true,
	}
	fillTabFromRequest(tab, entry, ps.project)
	// A brand-new empty draft starts clean: closing it without input is
	// silent, and the normal input handlers mark it dirty on the first edit.
	tab.Dirty = false
	ps.tabs = append(ps.tabs, tab)
	ps.active = len(ps.tabs) - 1
	tab.focusURL = true
	// The draft belongs to the request workspace: leave the sidebar's history
	// or Git view and the capture page so the focused URL is actually visible.
	a.historyView = false
	a.gitView = false
	if a.captureSelected() {
		a.GR53CaptureClose()
	}
	a.status = a.gr62nMsg().DraftReadyStatus
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Update(func() {})
	}
	return nil
}

// gr62nIsQuickDraft reports whether tab is the in-memory quick draft created by
// gr62nQuickDraft, rather than a capture draft or an ordinary request tab.
func gr62nIsQuickDraft(tab *Tab) bool {
	return tab != nil && tab.Kind == "request" && tab.gr62nQuickDraft
}

// gr62nReservedIdentities collects the in-memory identities and candidate paths
// held by the window's unsaved tabs (quick drafts and capture drafts alike), so
// a new or newly saved draft never adopts the same ID or path as a sibling that
// has not reached disk yet. Persisted identities are already covered by the
// project index and store checks; including them again is harmless.
func gr62nReservedIdentities(ps *projectState, except *Tab) (ids, paths map[string]bool) {
	ids = map[string]bool{}
	paths = map[string]bool{}
	if ps == nil {
		return ids, paths
	}
	for _, tab := range ps.tabs {
		if tab == nil || tab == except || tab.Entry == nil || tab.Entry.Request == nil {
			continue
		}
		if id := tab.Entry.Request.ID; id != "" {
			ids[id] = true
		}
		if rel := tab.Entry.RelPath; rel != "" {
			paths[rel] = true
		}
	}
	return ids, paths
}

// gr62nNewDraftIdentity picks an unused quick-draft ID and candidate path. Both
// must be free in the project, on disk, and among the other unsaved tabs, so
// independent drafts never share an identity before either reaches disk.
func gr62nNewDraftIdentity(ps *projectState) (id, rel string) {
	reservedIDs, reservedPaths := gr62nReservedIdentities(ps, nil)
	free := func(candID, candRel string) bool {
		if reservedIDs[candID] || reservedPaths[candRel] {
			return false
		}
		if ps == nil || ps.project == nil {
			return true
		}
		if ps.project.Requests[candID] != nil {
			return false
		}
		return ps.project.Store == nil || !ps.project.Store.Exists(candRel)
	}
	candidate := func(hexID string) (string, string) {
		return "quick-draft-" + hexID,
			filepath.ToSlash(filepath.Join("collections", "quick-draft-"+hexID+".request.yaml"))
	}
	for i := 0; i < 32; i++ {
		var raw [4]byte
		if _, err := rand.Read(raw[:]); err != nil {
			break
		}
		id, rel = candidate(hex.EncodeToString(raw[:]))
		if free(id, rel) {
			return id, rel
		}
	}
	seed := uint32(time.Now().UnixNano())
	for i := uint32(0); i < 1<<16; i++ {
		id, rel = candidate(fmt.Sprintf("%08x", seed+i))
		if free(id, rel) {
			return id, rel
		}
	}
	return id, rel
}

// gr62nSendActive sends the active HTTP request once from anywhere in the
// workspace (sidebar, URL bar or parameters). It deliberately ignores document,
// WebSocket and GraphQL tabs, which keep their own send entries, and refuses to
// fire while a dialog, menu state or confirmation owns the interaction.
func (a *App) gr62nSendActive() {
	if a == nil || a.ps == nil || a.gr62nModalBlocksSend() {
		return
	}
	tab := a.ps.activeTab()
	if tab == nil || tab.Kind != "request" || tab.Sending {
		return
	}
	if isWebSocketTab(tab) || isGraphQLTab(tab) {
		return
	}
	if gr62nIsQuickDraft(tab) && strings.TrimSpace(tab.URL) == "" {
		a.status = a.gr62nMsg().DraftEmptyURL
		return
	}
	a.trySend(tab)
}

// gr62nModalBlocksSend lists the interaction states in which a window-level ⌘↩
// must not send: open dialogs, the send/close guards, the first-save prompt and
// the feature modals. MyGo does not expose its modal stack, so this is the
// best-effort union of the window's own modal state; menus and IME composition
// remain a real-device verification item (noted in result.txt).
func (a *App) gr62nModalBlocksSend() bool {
	if a == nil {
		return true
	}
	if a.showSettings || a.newReqOpen || a.newFolderOpen || a.moveOpen ||
		a.closeModalOpen || a.historyClearOpen || a.historyUI.detailOpen ||
		a.sendGuard != nil || a.transfer != nil || a.gr62nDraftSave != nil {
		return true
	}
	if a.closeGuard != nil && a.closeGuard.active {
		return true
	}
	if a.closeFlow != nil && a.closeFlow.dirty != nil {
		return true
	}
	if ps := a.ps; ps != nil && ps.envUI != nil && ps.envUI.open {
		return true
	}
	if st := a.peekInteropState(); st != nil && (st.ImportOpen || st.ExportOpen) {
		return true
	}
	if st := a.peekSnippetState(); st != nil && st.Open {
		return true
	}
	if st := a.peekSDKState(); st != nil && st.Open {
		return true
	}
	if st := a.peekOpenAPIState(); st != nil && st.ModalOpen {
		return true
	}
	if st := a.runnerState(false); st != nil && st.open {
		return true
	}
	if st := a.runnerEditorState(false); st != nil && st.open {
		return true
	}
	if st := a.suiteEditorState(false); st != nil && st.open {
		return true
	}
	if st := a.mockState(false); st != nil && (st.open || st.visible) {
		return true
	}
	if st := a.performanceState(false); st != nil && st.open {
		return true
	}
	if ps := a.ps; ps != nil {
		if st := identityMgmtFor(ps); st != nil && st.open {
			return true
		}
	}
	if ctrl := a.gr53Capture(false); ctrl != nil && (ctrl.inspectModalOpen || ctrl.settingsOpen) {
		return true
	}
	if ctrl := peekFileSync(a.ps); ctrl != nil && ctrl.modalOpen {
		return true
	}
	if a.git != nil && (a.git.commitOpen || a.git.diffOpen || a.git.confirmOpen) {
		return true
	}
	return false
}

// gr62nBeginDraftSave opens the first-save prompt for a quick draft. after
// selects what is resumed when the save succeeds. Only one prompt exists per
// window, and the draft keeps its identity and edits until the user confirms.
func (a *App) gr62nBeginDraftSave(ps *projectState, tab *Tab, after gr62nDraftAfter) {
	if a == nil || ps == nil || tab == nil || !gr62nIsQuickDraft(tab) || a.gr62nDraftSave != nil {
		return
	}
	name := strings.TrimSpace(tab.Title)
	if name == "" {
		name = a.gr62nMsg().DraftDefaultName
	}
	folder := "(root)"
	if rel := collectionRelOf(ps.selectedFolder()); rel != "" {
		folder = rel
	}
	a.gr62nDraftSave = &gr62nDraftSaveState{tab: tab, after: after, name: name, folder: folder}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Update(func() {})
	}
}

// gr62nConfirmDraftSave validates the prompt's input and performs the first
// save. A failure keeps the prompt (and the draft) open with the error.
func (a *App) gr62nConfirmDraftSave() {
	st := a.gr62nDraftSave
	if st == nil {
		return
	}
	tab := st.tab
	if !gr62nIsQuickDraft(tab) {
		a.gr62nDraftSave = nil
		return
	}
	ps := tab.Owner
	if ps == nil {
		ps = a.ps
	}
	if ps == nil {
		a.gr62nDraftSave = nil
		return
	}
	if err := a.gr62nSaveDraft(ps, tab, st.name, st.folder); err != nil {
		st.errMsg = translate(a.gr62nMsg().DraftSaveFailed, err.Error())
		return
	}
	after := st.after
	a.gr62nDraftSave = nil
	switch after {
	case gr62nSaveThenCloseTab:
		a.gr62nFinishDraftClose(tab)
	case gr62nSaveThenSaveAll:
		a.gr62nContinueSaveAll()
	}
}

// gr62nSaveDraft performs the explicit first save: validate the editable
// fields, atomically create the request through core (unique path, existing
// files never overwritten), write the edited content, and only then adopt the
// created entry on the tab. On failure the tab stays a draft with its edits.
func (a *App) gr62nSaveDraft(ps *projectState, tab *Tab, name, folderChoice string) error {
	if ps == nil || ps.project == nil || ps.project.Store == nil {
		return fmt.Errorf("%s", a.gr62nMsg().NoProject)
	}
	if !gr62nIsQuickDraft(tab) || tab.Entry == nil || tab.Entry.Request == nil {
		return fmt.Errorf("%s", a.gr62nMsg().DraftNeedsName)
	}
	if ps.indexOfTab(tab) < 0 {
		return fmt.Errorf("%s", a.gr62nMsg().DraftNeedsName)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%s", a.gr62nMsg().DraftNameRequired)
	}
	// Validate query/header/auth parsing before touching the disk. The first
	// save is one atomic create of the complete edited request: core writes the
	// file once with an empty baseline and only then updates the project index,
	// Order and tree. There is no placeholder and no cleanup step.
	req, err := requestFromTab(tab)
	if err != nil {
		return err
	}
	folderRel := collectionRelOf(folderChoiceToRel(folderChoice))
	reservedIDs, reservedPaths := gr62nReservedIdentities(ps, tab)
	entry, err := ps.project.CreateRequestFromDraft(folderRel, name, req, reservedIDs, reservedPaths)
	if err != nil {
		return err
	}
	tab.Entry = entry
	tab.Title = name
	tab.Baseline = entry.BaselineDigest
	tab.Dirty = false
	tab.gr62nQuickDraft = false
	ps.expandChain(folderChoiceToRel(folderChoice))
	ps.sel = "req:" + entry.Request.ID
	a.gr62nRecordLocalSave(ps, entry.RelPath)
	a.status = translate(a.msg().Saved, entry.RelPath)
	a.notifySuccess(a.feedbackMsg().SaveSuccess)
	return nil
}

// gr62nRecordLocalSave records the just-written request in the file-sync engine
// (as saveTabSynced does) so the watcher does not report our own write as an
// external change.
func (a *App) gr62nRecordLocalSave(ps *projectState, rel string) {
	if ps == nil || ps.project == nil || ps.project.Store == nil {
		return
	}
	ctrl := peekFileSync(ps)
	if ctrl == nil {
		return
	}
	if savedBytes, _, err := ps.project.Store.ReadBounded(rel, ps.project.Store.EffectiveLimits().MaxYAMLBytes); err == nil {
		ctrl.recordLocalSave(rel, savedBytes)
	}
}

// gr62nFinishDraftClose resumes a close flow whose Save decision became the
// draft's first-save prompt.
func (a *App) gr62nFinishDraftClose(tab *Tab) {
	f := a.closeFlow
	if f == nil || f.dirty != tab {
		return
	}
	f.dirty = nil
	f.err = ""
	f.project.removeTab(tab)
	a.advanceClose()
}

// gr62nContinueSaveAll resumes Save All after a draft's first save: the close
// guard (if any) runs its save/discard decision again, otherwise the remaining
// dirty tabs are saved directly. Another dirty draft opens the next prompt.
func (a *App) gr62nContinueSaveAll() {
	if a.closeGuard != nil && a.closeGuard.active {
		a.resolveCloseGuard(false)
		return
	}
	if err := a.saveAllDirty(); err != nil && a.gr62nDraftSave == nil {
		a.status = translate(a.msg().SaveFailedPrefix, err.Error())
	}
}

// gr62nSaveDraftModal draws the first-save prompt for a quick draft. Escape or
// an outside click cancels: the draft keeps its content and stays a draft.
func (a *App) gr62nSaveDraftModal(c *ui.Context, t *ui.Theme) {
	st := a.gr62nDraftSave
	if st == nil {
		return
	}
	ps := st.tab.Owner
	if ps == nil {
		ps = a.ps
	}
	if ps == nil {
		a.gr62nDraftSave = nil
		return
	}
	gm := a.gr62nMsg()
	m := a.msg()
	p := uikit.PaletteFor(t)
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(420).Gap(10).Padding(16).Children(func() {
			ui.Text(c, gm.SaveDraftTitle).Bold().FontSize(16).TextColor(p.Text)
			ui.Text(c, gm.DraftSaveHint).FontSize(12).TextColor(p.Muted)
			ui.Text(c, gm.DraftNameLabel).FontSize(12).TextColor(p.Muted)
			in := ui.TextInput(c, &st.name).FillWidth().Placeholder(gm.DraftNamePlaceholder).AutoFocus()
			if in.Submitted() {
				a.gr62nConfirmDraftSave()
			}
			ui.Text(c, gm.DraftFolderLabel).FontSize(12).TextColor(p.Muted)
			uikit.ActionCursor(uikit.Select(c, &st.folder, folderChoices(ps.project), uikit.SameIcon(uikit.IconFolder))).FillWidth()
			if st.errMsg != "" {
				ui.Text(c, st.errMsg).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if uikit.ActionCursor(ui.Button(c, m.Cancel)).Clicked() {
					a.gr62nDraftSave = nil
					open = false
				}
				if uikit.ActionCursor(uikit.PrimaryButton(c, m.Save)).Clicked() {
					a.gr62nConfirmDraftSave()
					open = a.gr62nDraftSave != nil
				}
			})
		})
	})
	if !open && a.gr62nDraftSave == st {
		a.gr62nDraftSave = nil
	}
}
