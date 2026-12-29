package desktop

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// GR62-N acceptance round 1: close-flow regressions (Save prompts, Discard
// never writes, the actual close completes), focus-routing static analysis for
// ⌘↩, the quick-draft shortcut entry, and modal non-send. Compiled-only this
// round; no test body is executed.

// gr62nNewDirtyDraft creates one quick draft with unsaved URL text.
func gr62nNewDirtyDraft(t *testing.T, a *App, ps *projectState, url string) *Tab {
	t.Helper()
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatalf("quick draft: %v", err)
	}
	tab := ps.activeTab()
	if !gr62nIsQuickDraft(tab) {
		t.Fatal("quick draft was not created")
	}
	tab.URL = url
	tab.Dirty = true
	return tab
}

// TestGR62NDiscardDirtyDraftClosesWithoutWriting is the round-1 regression:
// Discard (resolveCloseDirty(false)) must never open the first-save prompt,
// must not write, and must continue the close queue.
func TestGR62NDiscardDirtyDraftClosesWithoutWriting(t *testing.T) {
	a, ps := openTestProject(t, "DraftDiscard")
	draft := gr62nNewDirtyDraft(t, a, ps, "http://127.0.0.1:1/discard")
	a.startClose(ps, []*Tab{draft})
	if a.closeFlow == nil || a.closeFlow.dirty != draft {
		t.Fatal("closing a dirty draft should pause the close flow on it")
	}

	a.resolveCloseDirty(false)
	if a.gr62nDraftSave != nil {
		t.Fatal("Discard opened the name/location prompt")
	}
	if ps.indexOfTab(draft) >= 0 {
		t.Fatal("Discard left the draft tab open")
	}
	if a.closeFlow != nil {
		t.Fatal("Discard did not continue the close queue")
	}
	if ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("Discard wrote the draft to %q", draft.Entry.RelPath)
	}
	if ps.project.Requests[draft.Entry.Request.ID] != nil {
		t.Fatal("Discard registered the draft in the project")
	}
}

// TestGR62NCloseSavePromptCancelKeepsDraft checks that cancelling the
// first-save prompt (the modal clears its state) leaves the tab and the paused
// close flow intact and writes nothing.
func TestGR62NCloseSavePromptCancelKeepsDraft(t *testing.T) {
	a, ps := openTestProject(t, "DraftCloseCancel")
	draft := gr62nNewDirtyDraft(t, a, ps, "http://127.0.0.1:1/cancel")
	a.startClose(ps, []*Tab{draft})
	a.resolveCloseDirty(true)
	if a.gr62nDraftSave == nil || a.gr62nDraftSave.after != gr62nSaveThenCloseTab {
		t.Fatal("Save on a closing draft must open the name/location prompt")
	}

	a.gr62nDraftSave = nil // the modal's Cancel/Escape outcome
	if ps.indexOfTab(draft) < 0 || !gr62nIsQuickDraft(draft) || !draft.Dirty {
		t.Fatal("cancelling the prompt must keep the draft and its edits")
	}
	if a.closeFlow == nil || a.closeFlow.dirty != draft {
		t.Fatal("cancelling the prompt must leave the close flow paused on the draft")
	}
	if ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("cancelling the prompt wrote %q", draft.Entry.RelPath)
	}
	a.cancelClose()
}

// TestGR62NCloseSaveConfirmSavesThenCloses drives the real close decision: Save
// names the draft, the first save writes once, and the tab then closes with the
// queue finished.
func TestGR62NCloseSaveConfirmSavesThenCloses(t *testing.T) {
	a, ps := openTestProject(t, "DraftCloseSave")
	draft := gr62nNewDirtyDraft(t, a, ps, "http://127.0.0.1:1/close-save")
	a.startClose(ps, []*Tab{draft})
	a.resolveCloseDirty(true)
	st := a.gr62nDraftSave
	if st == nil {
		t.Fatal("Save did not open the name/location prompt")
	}
	st.name = "Closed Draft"
	st.folder = "(root)"
	a.gr62nConfirmDraftSave()
	if a.gr62nDraftSave != nil {
		t.Fatalf("first save failed: %s", a.gr62nDraftSave.errMsg)
	}
	if ps.indexOfTab(draft) >= 0 {
		t.Fatal("a saved-and-closed draft is still open")
	}
	if a.closeFlow != nil {
		t.Fatal("the close queue did not finish")
	}
	if draft.gr62nQuickDraft || draft.Dirty {
		t.Fatal("the closed draft kept its draft flags")
	}
	if !ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("saved draft file %q is missing", draft.Entry.RelPath)
	}
	if ps.project.Requests[draft.Entry.Request.ID] != draft.Entry {
		t.Fatal("saved draft is not registered in the project")
	}
}

// gr62nCallSite is one method call found by the static focus-routing scan.
type gr62nCallSite struct {
	File string
	Line int
	Name string
	Recv string
	Args []string
}

// gr62nExprString renders the small expression forms the scan compares (idents
// and selectors); anything else renders empty and cannot match a rule.
func gr62nExprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return gr62nExprString(x.X) + "." + x.Sel.Name
	case *ast.ParenExpr:
		return gr62nExprString(x.X)
	}
	return ""
}

// gr62nScanPackageCalls parses the non-test desktop sources and records every
// selector call with its receiver and arguments.
func gr62nScanPackageCalls(t *testing.T) []gr62nCallSite {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	var sites []gr62nCallSite
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") ||
			strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := entry.Name()
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			site := gr62nCallSite{
				File: path,
				Line: fset.Position(call.Pos()).Line,
				Name: sel.Sel.Name,
				Recv: gr62nExprString(sel.X),
			}
			for _, arg := range call.Args {
				site.Args = append(site.Args, gr62nExprString(arg))
			}
			sites = append(sites, site)
			return true
		})
	}
	return sites
}

// TestGR62NCommandEnterIsWindowScoped is the focus-targeted static analysis for
// UX06. MyGo v0.7.4 routes a key to the innermost focused element with an exact
// (mods,key) shortcut first, then the overlay, then the window (id 0). Sidebar
// controls (segmented tabs, the filter input, tree rows) register no Cmd+Enter,
// and plain Enter registrations cannot match Cmd+Enter because the modifier set
// is compared exactly. Therefore the single Cmd+Enter handler must stay
// window-level (c.OnShortcut in shortcuts.go) and must be installed by App.View;
// any element-scoped Cmd+Enter registration could swallow the key before the
// window sees it. A second handler in the request view would also send twice.
func TestGR62NCommandEnterIsWindowScoped(t *testing.T) {
	calls := gr62nScanPackageCalls(t)
	var cmdEnter, registrations []gr62nCallSite
	for _, c := range calls {
		if c.Name == "OnShortcut" && len(c.Args) >= 2 &&
			c.Args[0] == "ui.Cmd" && c.Args[1] == "ui.KeyEnter" {
			cmdEnter = append(cmdEnter, c)
		}
		if c.Name == "registerShortcuts" {
			registrations = append(registrations, c)
		}
	}
	var windowSite *gr62nCallSite
	var unexpected []gr62nCallSite
	for i := range cmdEnter {
		site := cmdEnter[i]
		// These two views own their protocol-specific send handlers. They
		// never render the HTTP request form, so neither is a duplicate.
		switch filepath.Base(site.File) {
		case "graphql_ui.go", "websocket_ui.go":
			continue
		}
		if filepath.Base(site.File) == "shortcuts.go" && site.Recv == "c" {
			if windowSite == nil {
				windowSite = &cmdEnter[i]
				continue
			}
		}
		unexpected = append(unexpected, site)
	}
	if len(unexpected) != 0 {
		t.Fatalf("HTTP Cmd+Enter must only be registered at window level: %+v", unexpected)
	}
	if windowSite == nil {
		t.Fatalf("no window-level Cmd+Enter shortcut found: %+v", cmdEnter)
	}
	if len(registrations) != 1 {
		t.Fatalf("want exactly one registerShortcuts call, found %d: %+v", len(registrations), registrations)
	}
	if filepath.Base(registrations[0].File) != "app.go" || registrations[0].Recv != "a" {
		t.Fatalf("App.View must install the window shortcuts, got %s:%d %s.registerShortcuts",
			registrations[0].File, registrations[0].Line, registrations[0].Recv)
	}
}

// TestGR62NQuickDraftShortcutFromSidebar proves the ⌘T entry still fires with
// the focus in the sidebar filter, where the request area is not focused.
func TestGR62NQuickDraftShortcutFromSidebar(t *testing.T) {
	a, ps := openTestProject(t, "QuickShortcut")
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	if err := tt.Click(a.msg().FilterPlaceholder); err != nil {
		t.Fatalf("focus the sidebar filter: %v", err)
	}
	tt.Frame()
	if !tt.Focused(a.msg().FilterPlaceholder) {
		t.Fatal("the sidebar filter did not take the focus")
	}
	tt.Key(ui.Cmd, ui.KeyT)
	// The window shortcut runs after its frame was built, so this frame renders
	// the new draft and lets its URL row consume the one-shot focus request.
	tt.Frame()
	if len(ps.tabs) != 1 || !gr62nIsQuickDraft(ps.activeTab()) {
		t.Fatalf("⌘T from the sidebar did not create a quick draft")
	}
	if ps.activeTab().focusURL {
		t.Fatal("the draft still holds a focus request after its URL input rendered")
	}
	if !tt.Focused("request URL") {
		t.Fatalf("the quick draft did not focus its URL input; texts=%v", tt.Texts())
	}
}

// TestGR62NSendShortcutIgnoredWhileDialogOpen routes one real ⌘↩ through the
// focused sidebar while the new-request dialog is open: the window-level
// dispatcher must not send behind the modal.
func TestGR62NSendShortcutIgnoredWhileDialogOpen(t *testing.T) {
	a, ps, _ := sendStatusApp(t, "SendDialog")
	draft := gr62nNewDirtyDraft(t, a, ps, "http://127.0.0.1:1/dialog")

	tt := ui.NewTester(a.View, 1280, 860)
	tt.Frame()
	if err := tt.Click(a.msg().FilterPlaceholder); err != nil {
		t.Fatalf("focus the sidebar filter: %v", err)
	}
	tt.Frame()
	a.openNewRequest()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if draft.Sending {
		t.Fatal("⌘↩ sent while the new-request dialog was open")
	}
}

// TestGR62NReservedIdentitiesCoverUnsavedTabs checks that ID/path reservation
// includes every unsaved tab (quick drafts and capture drafts alike), so no two
// in-memory drafts ever share an identity before either reaches disk.
func TestGR62NReservedIdentitiesCoverUnsavedTabs(t *testing.T) {
	a, ps := openTestProject(t, "ReservedIdentities")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	draft := ps.activeTab()
	captureLike := &Tab{
		Kind:  "request",
		Owner: ps,
		Entry: &core.RequestEntry{
			Request: &core.Request{ID: "capture-draft-abcd"},
			RelPath: "collections/capture-draft-abcd.request.yaml",
		},
	}
	ps.tabs = append(ps.tabs, captureLike)

	ids, paths := gr62nReservedIdentities(ps, draft)
	if ids[draft.Entry.Request.ID] || paths[draft.Entry.RelPath] {
		t.Fatal("the excluded tab was still treated as reserved")
	}
	if !ids["capture-draft-abcd"] {
		t.Fatal("another unsaved tab's in-memory ID is not reserved")
	}
	if !paths["collections/capture-draft-abcd.request.yaml"] {
		t.Fatal("another unsaved tab's candidate path is not reserved")
	}
	idsAll, pathsAll := gr62nReservedIdentities(ps, nil)
	if !idsAll[draft.Entry.Request.ID] || !pathsAll[draft.Entry.RelPath] {
		t.Fatal("the quick draft itself is not reserved for a new sibling")
	}

	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	second := ps.activeTab()
	if second.Entry.Request.ID == draft.Entry.Request.ID ||
		second.Entry.RelPath == draft.Entry.RelPath ||
		second.Entry.Request.ID == captureLike.Entry.Request.ID ||
		second.Entry.RelPath == captureLike.Entry.RelPath {
		t.Fatalf("second draft reused an unsaved identity: %q / %q",
			second.Entry.Request.ID, second.Entry.RelPath)
	}
}
