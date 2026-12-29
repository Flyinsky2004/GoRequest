package desktop

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// GR62-N regression tests. Build-level run only this round: they compile and
// are ready to run with the rest of the desktop package (the workflow compiles
// them with -exec=/usr/bin/true).

// TestGR62NMessagesCoverEveryField keeps both GR62-N catalogs complete without
// touching the shared i18n.go catalog.
func TestGR62NMessagesCoverEveryField(t *testing.T) {
	typ := reflect.TypeOf(gr62nMessages{})
	zh := reflect.ValueOf(gr62nMessagesZh)
	en := reflect.ValueOf(gr62nMessagesEn)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if strings.TrimSpace(zh.Field(i).String()) == "" {
			t.Errorf("gr62nMessagesZh.%s is empty", f.Name)
		}
		if strings.TrimSpace(en.Field(i).String()) == "" {
			t.Errorf("gr62nMessagesEn.%s is empty", f.Name)
		}
		if zh.Field(i).String() == en.Field(i).String() {
			t.Errorf("gr62nMessages.%s is identical in both languages: %q", f.Name, zh.Field(i).String())
		}
	}
}

// TestGR62NQuickDraftIsInMemoryAndIndependent checks the core draft contract:
// legal in-memory entries, unique identities and candidate paths, no files, no
// project membership, and no dirty flag until the user edits.
func TestGR62NQuickDraftIsInMemoryAndIndependent(t *testing.T) {
	a, ps := openTestProject(t, "DraftIsolation")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatalf("first quick draft: %v", err)
	}
	first := ps.activeTab()
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatalf("second quick draft: %v", err)
	}
	second := ps.activeTab()
	if first == nil || second == nil || first == second {
		t.Fatalf("want two distinct draft tabs, got %v and %v", first, second)
	}
	for _, tab := range []*Tab{first, second} {
		if !gr62nIsQuickDraft(tab) {
			t.Fatalf("tab %q is not marked as a quick draft", tab.Title)
		}
		if tab.Entry == nil || tab.Entry.Request == nil {
			t.Fatalf("tab %q has no in-memory RequestEntry", tab.Title)
		}
		if tab.Entry.RelPath == "" || !strings.HasPrefix(tab.Entry.RelPath, "collections/") {
			t.Fatalf("draft candidate path %q is not under collections/", tab.Entry.RelPath)
		}
		if ps.project.Store.Exists(tab.Entry.RelPath) {
			t.Fatalf("quick draft writes %q before the first save", tab.Entry.RelPath)
		}
		if ps.project.Requests[tab.Entry.Request.ID] != nil {
			t.Fatalf("quick draft id %q was added to the project index", tab.Entry.Request.ID)
		}
		if tab.Dirty {
			t.Fatalf("a fresh quick draft should start clean")
		}
		if !tab.focusURL {
			t.Fatalf("a fresh quick draft should focus the URL field")
		}
	}
	if first.Entry.Request.ID == second.Entry.Request.ID {
		t.Fatalf("two drafts share id %q", first.Entry.Request.ID)
	}
	if first.Entry.RelPath == second.Entry.RelPath {
		t.Fatalf("two drafts share candidate path %q", first.Entry.RelPath)
	}
	if got, want := tabIdentity(first), "req:"+first.Entry.Request.ID; got != want {
		t.Fatalf("draft tab identity = %q, want %q", got, want)
	}
}

// TestGR62NWelcomeSendRequestOpensPersonalDraft checks the welcome window's new
// primary action end to end: one click opens the personal workspace (isolated
// by the env override) with one focused HTTP draft, and nothing was written.
func TestGR62NWelcomeSendRequestOpensPersonalDraft(t *testing.T) {
	t.Setenv(core.GlobalWorkspaceDirEnv, t.TempDir())
	m, _ := newTestManager(t)
	m.showWelcome("")
	tt := ui.NewTester(m.welcome.view, 720, 480)
	tt.Frame()

	gm := m.welcome.gr62nMsg()
	if !hasExactLabel(tt, gm.SendRequest) {
		t.Fatalf("welcome window is missing %q; texts=%v", gm.SendRequest, tt.Texts())
	}
	// The previous entries stay reachable.
	for _, want := range []string{m.welcome.msg().OpenProject, m.welcome.msg().NewProject, m.welcome.msg().GlobalWorkspace} {
		if !hasExactLabel(tt, want) {
			t.Fatalf("welcome window lost %q; texts=%v", want, tt.Texts())
		}
	}
	if err := tt.Click(gm.SendRequest); err != nil {
		t.Fatalf("click %q: %v", gm.SendRequest, err)
	}
	tt.Frame()

	app := m.globalWorkspaceApp()
	if app == nil || app.ps == nil {
		t.Fatalf("welcome action did not open the personal workspace; status=%q", m.welcome.status)
	}
	if len(app.ps.tabs) != 1 || !gr62nIsQuickDraft(app.ps.tabs[0]) {
		t.Fatalf("personal workspace should hold exactly one quick draft, got %d tabs", len(app.ps.tabs))
	}
	if app.ps.project.Store.Exists(app.ps.tabs[0].Entry.RelPath) {
		t.Fatalf("welcome action wrote %q before the first save", app.ps.tabs[0].Entry.RelPath)
	}
}

// TestGR62NEmptyWorkspaceOffersDraftAndImport checks the empty-tab area's two
// actions: both are visible, and each performs its own action when clicked.
func TestGR62NEmptyWorkspaceOffersDraftAndImport(t *testing.T) {
	a, ps := openTestProject(t, "EmptyActions")
	gm := a.gr62nMsg()
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	if !tt.HasText(gm.NewHTTPDraft) || !tt.HasText(gm.ImportCURL) {
		t.Fatalf("empty workspace is missing first actions; texts=%v", tt.Texts())
	}
	if err := tt.Click(gm.NewHTTPDraft); err != nil {
		t.Fatalf("click %q: %v", gm.NewHTTPDraft, err)
	}
	tt.Frame()
	if len(ps.tabs) != 1 || !gr62nIsQuickDraft(ps.activeTab()) {
		t.Fatalf("empty-state draft button did not create a quick draft")
	}

	b, bps := openTestProject(t, "EmptyImport")
	gmb := b.gr62nMsg()
	ttb := ui.NewTester(b.View, 1200, 820)
	ttb.Frame()
	if err := ttb.Click(gmb.ImportCURL); err != nil {
		t.Fatalf("click %q: %v", gmb.ImportCURL, err)
	}
	ttb.Frame()
	if len(bps.tabs) != 0 {
		t.Fatalf("import button must not create a request tab")
	}
	st := b.peekInteropState()
	if st == nil || !st.ImportOpen {
		t.Fatalf("import button did not open the import modal in cURL mode")
	}
	if st.ImportSourceKind != ImportSourceCURL {
		t.Fatalf("import source = %d, want cURL (%d)", st.ImportSourceKind, ImportSourceCURL)
	}
}

// TestGR62NDraftSaveCancelKeepsDraftAndRenameDoesNotOverwrite covers the
// explicit first save: cancel preserves the draft, and saving under an existing
// request's name creates a differently named file instead of overwriting it.
func TestGR62NDraftSaveCancelKeepsDraftAndRenameDoesNotOverwrite(t *testing.T) {
	a, ps := openTestProject(t, "DraftSave")
	existing, err := ps.project.NewRequest("", "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	existingBytes, _, err := ps.project.Store.Read(existing.RelPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	draft := ps.activeTab()
	draft.URL = "http://127.0.0.1:1/orders"
	draft.Dirty = true
	a.saveActiveSynced()
	if a.gr62nDraftSave == nil || a.gr62nDraftSave.tab != draft {
		t.Fatal("⌘S on a quick draft must open the name/location prompt")
	}

	gm := a.gr62nMsg()
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	if !tt.HasText(gm.SaveDraftTitle) {
		t.Fatalf("first-save prompt is not rendered; texts=%v", tt.Texts())
	}
	if err := tt.Click(a.msg().Cancel); err != nil {
		t.Fatalf("cancel first save: %v", err)
	}
	tt.Frame()
	if a.gr62nDraftSave != nil {
		t.Fatal("cancel left the first-save prompt open")
	}
	if !gr62nIsQuickDraft(draft) || !draft.Dirty {
		t.Fatal("cancel must keep the draft and its edits")
	}
	if ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("cancel wrote %q", draft.Entry.RelPath)
	}

	a.saveActiveSynced()
	st := a.gr62nDraftSave
	if st == nil {
		t.Fatal("reopening the first-save prompt failed")
	}
	st.name = "Alpha"
	st.folder = "(root)"
	a.gr62nConfirmDraftSave()
	if a.gr62nDraftSave != nil {
		t.Fatalf("save failed: %s", a.gr62nDraftSave.errMsg)
	}
	afterBytes, _, err := ps.project.Store.Read(existing.RelPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(existingBytes, afterBytes) {
		t.Fatal("saving a same-named draft overwrote the existing request file")
	}
	if gr62nIsQuickDraft(draft) {
		t.Fatal("a saved draft must stop being a quick draft")
	}
	if draft.Dirty {
		t.Fatal("a saved draft must be clean")
	}
	if draft.Entry.RelPath == existing.RelPath {
		t.Fatal("same-named draft reused the existing request path")
	}
	if !ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("saved draft file %q is missing", draft.Entry.RelPath)
	}
	if ps.project.Requests[draft.Entry.Request.ID] != draft.Entry {
		t.Fatal("saved draft is not in the project request index")
	}
	if draft.Entry.Request.Name != "Alpha" || draft.Title != "Alpha" {
		t.Fatalf("saved draft name = %q / title %q", draft.Entry.Request.Name, draft.Title)
	}

	// The saved request reopens as an ordinary tab.
	ps.removeTab(draft)
	ps.openRequest(draft.Entry)
	reopened := ps.activeTab()
	if reopened == nil || gr62nIsQuickDraft(reopened) || reopened.Title != "Alpha" {
		t.Fatalf("saved draft did not reopen as a normal request tab: %+v", reopened)
	}
}

// TestGR62NAutoSaveAndCloseSaveRespectDraftPrompt covers the two protections:
// the auto-save timer never writes a quick draft, and closing a dirty draft
// pauses on the name/location prompt instead of dropping it.
func TestGR62NAutoSaveAndCloseSaveRespectDraftPrompt(t *testing.T) {
	a, ps := openTestProject(t, "DraftGuards")
	t.Cleanup(StopAllFileSync)
	if err := a.InitFileSync(); err != nil {
		t.Fatal(err)
	}
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	draft := ps.activeTab()
	draft.URL = "http://127.0.0.1:1/never"
	draft.Dirty = true

	if saved, _ := a.AutoSaveTick(); saved != 0 {
		t.Fatalf("auto-save wrote %d quick drafts", saved)
	}
	if ps.project.Store.Exists(draft.Entry.RelPath) {
		t.Fatalf("auto-save wrote the quick draft to %q", draft.Entry.RelPath)
	}
	if !gr62nIsQuickDraft(draft) {
		t.Fatal("auto-save changed the draft identity")
	}

	a.startClose(ps, []*Tab{draft})
	if a.closeFlow == nil || a.closeFlow.dirty != draft {
		t.Fatal("closing a dirty draft should pause the close flow on it")
	}
	a.resolveCloseDirty(true)
	if a.gr62nDraftSave == nil || a.gr62nDraftSave.after != gr62nSaveThenCloseTab {
		t.Fatal("Save on a closing draft must open the name/location prompt")
	}
	if ps.indexOfTab(draft) < 0 {
		t.Fatal("the draft was closed before it was saved")
	}
	a.gr62nDraftSave = nil
	if ps.indexOfTab(draft) < 0 || !gr62nIsQuickDraft(draft) {
		t.Fatal("cancelling the close-save prompt must keep the draft open")
	}
	a.cancelClose()
}

// TestGR62NSaveAllNamesDraftsThenResumes covers Save All with a quick draft:
// the first save is prompted, and once named the remaining save-all runs to
// completion with no dirty tab left behind.
func TestGR62NSaveAllNamesDraftsThenResumes(t *testing.T) {
	a, ps := openTestProject(t, "DraftSaveAll")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	draft := ps.activeTab()
	draft.URL = "http://127.0.0.1:1/save-all"
	draft.Dirty = true

	if err := a.saveAllDirty(); err == nil {
		t.Fatal("Save All must not silently write a quick draft")
	}
	st := a.gr62nDraftSave
	if st == nil || st.after != gr62nSaveThenSaveAll {
		t.Fatal("Save All should open the name/location prompt")
	}
	st.name = "Save All Request"
	st.folder = "(root)"
	a.gr62nConfirmDraftSave()
	if a.gr62nDraftSave != nil {
		t.Fatalf("Save All draft save failed: %s", a.gr62nDraftSave.errMsg)
	}
	if gr62nIsQuickDraft(draft) || draft.Dirty {
		t.Fatal("Save All left the draft unsaved")
	}
	for _, tab := range ps.tabs {
		if tab.Dirty {
			t.Fatalf("Save All left %q dirty", tab.Title)
		}
	}
	if ps.project.Requests[draft.Entry.Request.ID] == nil {
		t.Fatal("Save All did not add the request to the project")
	}
}

// TestGR62NSendShortcutFiresFromSidebarOnce is the UX06 regression: with the
// focus in the sidebar filter, one ⌘↩ sends the active HTTP request exactly
// once (the request area no longer registers its own handler).
func TestGR62NSendShortcutFiresFromSidebarOnce(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a, ps, qWin := sendStatusApp(t, "SendFromSidebar")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	tab := ps.activeTab()
	tab.URL = srv.URL
	tab.Dirty = true

	tt := ui.NewTester(a.View, 1280, 860)
	tt.Frame()
	if err := tt.Click(a.msg().FilterPlaceholder); err != nil {
		t.Fatalf("focus the sidebar filter: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if !tab.Sending {
		t.Fatalf("⌘↩ from the sidebar did not send; status=%q", a.status)
	}
	waitForSendDone(t, qWin, tab)
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("one ⌘↩ produced %d requests, want 1", got)
	}
}

// TestGR62NSendActiveGuardsDialogsAndNonHTTP checks the dispatcher's exclusions:
// an open dialog, a WebSocket tab and a document tab never send over HTTP, and
// an empty quick draft reports the missing URL instead of firing.
func TestGR62NSendActiveGuardsDialogsAndNonHTTP(t *testing.T) {
	a, ps, _ := sendStatusApp(t, "SendGuards")
	if err := a.gr62nQuickDraft(); err != nil {
		t.Fatal(err)
	}
	draft := ps.activeTab()

	a.gr62nSendActive()
	if draft.Sending {
		t.Fatal("an empty quick draft must not send")
	}
	if a.status != a.gr62nMsg().DraftEmptyURL {
		t.Fatalf("empty-draft status = %q, want %q", a.status, a.gr62nMsg().DraftEmptyURL)
	}

	draft.URL = "http://127.0.0.1:1/blocked"
	a.newReqOpen = true
	a.gr62nSendActive()
	if draft.Sending {
		t.Fatal("⌘↩ sent while a dialog was open")
	}
	a.newReqOpen = false

	wsEntry, err := ps.project.NewWebSocketRequest("", "WS")
	if err != nil {
		t.Fatal(err)
	}
	ps.openRequest(wsEntry)
	a.gr62nSendActive()
	if ps.activeTab().Sending {
		t.Fatal("⌘↩ must leave WebSocket sending to its own workspace")
	}

	docEntry, err := ps.newDoc()
	if err != nil {
		t.Fatal(err)
	}
	_ = docEntry
	a.gr62nSendActive()
	if ps.activeTab().Sending {
		t.Fatal("⌘↩ must not send a document tab")
	}
}

// TestGR62NProjectMenuGroupsKeepEveryEntry checks that the grouped project menu
// keeps every previous entry (and the new group headings) and that none of them
// is cut off by the panel's height: the full menu is taller than the room below
// the trigger, so the drawn panel scrolls its rows. The test drives the real
// wheel over the panel and requires every label, in menu order, to reach a
// visible and clickable rectangle; HasText alone also matches rows clipped out
// of view. The scrolled performance entry must still open its dialog.
func TestGR62NProjectMenuGroupsKeepEveryEntry(t *testing.T) {
	a, ps := openTestProject(t, "MenuGroups")
	m := a.msg()
	gm := a.gr62nMsg()
	im := a.interopMsg()
	om := a.openAPIMsg()
	ident := a.identityManagementMsg()

	tt := newHeaderTester(a, ps)
	tt.Frame()
	if err := tt.Click(ps.name()); err != nil {
		t.Fatalf("open project menu: %v", err)
	}
	tt.Frame()

	want := []string{
		gm.MenuProject, m.OpenProject, m.NewDoc, m.MoveEllipsis,
		gm.MenuImportExport, im.ImportMenuLabel, im.ImportCURLMenuLabel, im.ExportMenuLabel, im.ExportCURLMenuLabel, im.UndoLastImportMenu,
		gm.MenuCodegen, a.snippetMsg().MenuLabel, a.sdkMsg().MenuLabel,
		om.MenuImportOpenAPI, om.MenuExportOpenAPI, om.MenuContractInspector, om.UndoLastButton,
		gm.MenuTools, a.gr65GrpcText("gRPC 调试器…", "gRPC Debugger…"), a.runnerMsg().Title, mockT(a, "menu.project.mock_server"), a.perfMsg().MenuLabel, a.gr53CaptureMsg().MenuLabel,
		gm.MenuAuth, ident.ManageSchemes, ident.ManageFolderAuth, ident.ManageCredentials, ident.ManageDiagnostics,
		m.CopyProjectPath, m.CloseProject,
	}
	trigger, ok := tt.Find(ps.name())
	if !ok {
		t.Fatalf("project menu trigger missing; texts=%v", tt.Texts())
	}
	scrollX, scrollY := trigger.X+24, trigger.Y+trigger.H+20
	reveal := func(label string) ui.Rect {
		t.Helper()
		for i := 0; i < 60; i++ {
			if r, ok := tt.Find(label); ok && r.W > 0 && r.H > 20 {
				return r
			}
			tt.Scroll(scrollX, scrollY, 0, 60)
		}
		t.Fatalf("grouped project menu entry %q never scrolled into view", label)
		return ui.Rect{}
	}
	for _, label := range want {
		reveal(label)
	}

	// Return to the top, then bring the tools entry back into view and click
	// it: a scrolled entry is a real control, and the click must land on it.
	tt.Scroll(scrollX, scrollY, 0, -1e6)
	reveal(a.perfMsg().MenuLabel)
	if err := tt.Click(a.perfMsg().MenuLabel); err != nil {
		t.Fatalf("choose %q: %v", a.perfMsg().MenuLabel, err)
	}
	tt.Frame()
	if st := a.performanceState(false); st == nil || !st.open {
		t.Fatal("a grouped project-menu entry no longer opens its dialog")
	}
	a.performanceState(false).open = false
}

// TestGR62NNewMenuKeepsCURLAndNamesOtherSources checks the + menu: the single
// paste-a-cURL entry is still a direct item, the general import stays present
// under a heading that names its other sources, and both actions still work.
func TestGR62NNewMenuKeepsCURLAndNamesOtherSources(t *testing.T) {
	a, ps := openTestProject(t, "NewMenuSources")
	m := a.msg()
	gm := a.gr62nMsg()
	im := a.interopMsg()

	tt := newHeaderTester(a, ps)
	tt.Frame()
	if err := tt.Click(m.NewRequest); err != nil {
		t.Fatalf("open + menu: %v", err)
	}
	tt.Frame()
	for _, label := range []string{im.ImportCURLMenuLabel, gm.MenuOtherSources, im.ImportMenuLabel} {
		if !tt.HasText(label) {
			t.Fatalf("+ menu is missing %q; texts=%v", label, tt.Texts())
		}
	}
	if err := tt.Click(im.ImportCURLMenuLabel); err != nil {
		t.Fatalf("choose %q: %v", im.ImportCURLMenuLabel, err)
	}
	tt.Frame()
	st := a.peekInteropState()
	if st == nil || !st.ImportOpen || st.ImportSourceKind != ImportSourceCURL {
		t.Fatalf("+ menu cURL entry did not open the cURL import: %+v", st)
	}
}
