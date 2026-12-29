package desktop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gorequest/internal/core"
)

const gr65DesktopTestSDL = `type Query {
  alpha: String
  beta: Int
  gamma: Boolean
  user(id: ID!): User
  legacy: String @deprecated(reason: "Use user")
}

type User {
  id: ID!
  name: String
}
`

func gr65LoadTestSchema(t *testing.T, a *App, ps *projectState, tab *Tab, rel, sdl string) {
	t.Helper()
	if err := ps.project.Store.WriteAtomic(rel, []byte(sdl)); err != nil {
		t.Fatalf("WriteAtomic(%s): %v", rel, err)
	}
	a.gqlLoadSchemaPath(tab, filepath.Join(ps.project.Dir, rel))
	if tab.gql == nil || tab.gql.schema == nil {
		t.Fatalf("schema %s failed to load: err=%q", rel, tab.gql.schemaErr)
	}
}

func TestGR65GqlCompletionTriggerApplyUndoAndDirty(t *testing.T) {
	for _, lang := range []language{langEnglish, langSimplifiedChinese} {
		t.Run(string(lang), func(t *testing.T) {
			a, ps := openTestProject(t, "GQL Complete "+string(lang))
			a.mgr.cfg.cfg.Language = string(lang)
			tab := openGraphQLTab(t, ps, "Doc")
			gr65LoadTestSchema(t, a, ps, tab, "schemas/api.graphql", gr65DesktopTestSDL)

			st := tab.ensureGQLState()
			st.document = "query { us }"
			tab.Dirty = false
			m := a.gqlMsg()

			tt := ui.NewTester(func(c *ui.Context) { a.gqlTabView(c, c.Theme(), tab) }, 1200, 820)
			tt.Frame()
			pos := strings.Index(st.document, "us") + 2
			st.docEditor.Select(pos, pos)
			tt.Frame()

			if err := tt.Click(m.CompletionTrigger); err != nil {
				t.Fatalf("click trigger %q: %v", m.CompletionTrigger, err)
			}
			tt.Frame()
			if !tt.HasText("user") || !tt.HasText("User") {
				t.Fatalf("expected user completion in %v", tt.Texts())
			}

			if err := tt.Click("user"); err != nil {
				t.Fatalf("click candidate user: %v", err)
			}
			tt.Frame()
			if got := st.docEditor.Buffer.String(); got != "query { user }" {
				t.Fatalf("buffer = %q, want %q", got, "query { user }")
			}
			if st.document != "query { user }" {
				t.Fatalf("draft document = %q", st.document)
			}
			if !tab.Dirty {
				t.Fatal("expected tab.Dirty to be true after applying completion")
			}
			if !st.docEditor.Focused() {
				t.Fatal("expected document editor to keep/regain focus after applying completion")
			}

			if !st.docEditor.Run(editor.Undo) {
				t.Fatal("expected completion edit to be undoable")
			}
			tt.Frame()
			if got := st.docEditor.Buffer.String(); got != "query { us }" {
				t.Fatalf("buffer after undo = %q, want %q", got, "query { us }")
			}
			if st.document != "query { us }" {
				t.Fatalf("draft document after undo = %q", st.document)
			}

			// Re-applying an identical field name must not dirty a clean tab.
			st.document = "query { user }"
			st.docEditor.Buffer.Reset("query { user }")
			pos = strings.Index(st.document, "user") + 4
			st.docEditor.Select(pos, pos)
			tab.Dirty = false
			tt.Frame()
			if err := tt.Click(m.CompletionTrigger); err != nil {
				t.Fatalf("click trigger for no-op: %v", err)
			}
			tt.Frame()
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			if tab.Dirty {
				t.Fatal("no-op completion must not mark tab dirty")
			}

			// Verify dark theme and compact window keep rendering cleanly.
			tt.SetDark(true)
			tt.SetSize(640, 480)
			tt.Frame()
			if !tt.HasText(m.CompletionTrigger) {
				t.Fatalf("completion trigger missing in narrow dark view: %v", tt.Texts())
			}
		})
	}
}

func TestGR65GqlCompletionEmptySchemaAndNoAutoNetwork(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	a, ps := openTestProject(t, "GQL Empty Schema")
	a.mgr.cfg.cfg.Language = string(langEnglish)
	tab := openGraphQLTab(t, ps, "Empty")
	tab.URL = srv.URL
	st := tab.ensureGQLState()
	st.document = "query { }"
	m := a.gqlMsg()

	tt := ui.NewTester(func(c *ui.Context) { a.gqlTabView(c, c.Theme(), tab) }, 1200, 820)
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("click trigger: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.CompletionNoSchema) {
		t.Fatalf("expected empty-schema notice %q in %v", m.CompletionNoSchema, tt.Texts())
	}
	if hits.Load() != 0 {
		t.Fatalf("completion triggered %d unexpected network requests", hits.Load())
	}
}

func TestGR65GqlCompletionUnicodeSelectionAndPartialDoc(t *testing.T) {
	a, ps := openTestProject(t, "GQL Unicode")
	a.mgr.cfg.cfg.Language = string(langSimplifiedChinese)
	tab := openGraphQLTab(t, ps, "Unicode")
	gr65LoadTestSchema(t, a, ps, tab, "schemas/api.graphql", gr65DesktopTestSDL)

	doc := "# 中文注释\nquery {\n  user(id: \"你好🎉\") {\n    na\n  }\n}"
	st := tab.ensureGQLState()
	st.document = doc
	tab.Dirty = false
	m := a.gqlMsg()

	tt := ui.NewTester(func(c *ui.Context) { a.gqlTabView(c, c.Theme(), tab) }, 1200, 820)
	tt.Frame()

	// Select inside the Chinese/emoji string literal.
	strStart := strings.Index(doc, "你好")
	strEnd := strStart + len("你好🎉")
	st.docEditor.Select(strStart, strEnd)
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("click trigger in string: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.CompletionInString) {
		t.Fatalf("expected in-string notice %q in %v", m.CompletionInString, tt.Texts())
	}
	if st.docEditor.Buffer.String() != doc || tab.Dirty {
		t.Fatal("in-string completion must not modify the document")
	}

	// Select inside the Chinese comment.
	cmtStart := strings.Index(doc, "中文")
	cmtEnd := cmtStart + len("中文注释")
	st.docEditor.Select(cmtStart, cmtEnd)
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("click trigger in comment: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.CompletionInComment) {
		t.Fatalf("expected in-comment notice %q in %v", m.CompletionInComment, tt.Texts())
	}

	// Complete the partial field name inside the nested selection set.
	naEnd := strings.LastIndex(doc, "na") + 2
	st.docEditor.Select(naEnd, naEnd)
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("click trigger on na: %v", err)
	}
	tt.Frame()
	if !tt.HasText("name") || !tt.HasText("String") {
		t.Fatalf("expected name: String candidate in %v", tt.Texts())
	}
	if err := tt.Click("name"); err != nil {
		t.Fatalf("click name candidate: %v", err)
	}
	tt.Frame()
	want := "# 中文注释\nquery {\n  user(id: \"你好🎉\") {\n    name\n  }\n}"
	if got := st.docEditor.Buffer.String(); got != want {
		t.Fatalf("buffer = %q, want %q", got, want)
	}
	if !tab.Dirty {
		t.Fatal("expected tab.Dirty after completing partial field")
	}
}

func TestGR65GqlCompletionKeyboardNavigation(t *testing.T) {
	a, ps := openTestProject(t, "GQL Keys")
	a.mgr.cfg.cfg.Language = string(langEnglish)
	tab := openGraphQLTab(t, ps, "Keys")
	gr65LoadTestSchema(t, a, ps, tab, "schemas/api.graphql", gr65DesktopTestSDL)

	st := tab.ensureGQLState()
	st.document = "query {  }"
	m := a.gqlMsg()

	tt := ui.NewTester(func(c *ui.Context) { a.gqlTabView(c, c.Theme(), tab) }, 1200, 820)
	tt.Frame()
	pos := strings.Index(st.document, "{") + 2
	st.docEditor.Select(pos, pos)
	tt.Frame()

	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("click trigger: %v", err)
	}
	tt.Frame()
	// Items sorted alphabetically: alpha, beta, gamma, legacy, user.
	tt.Key(0, ui.KeyDown)  // beta
	tt.Key(0, ui.KeyDown)  // gamma
	tt.Key(0, ui.KeyUp)    // beta
	tt.Key(0, ui.KeyEnter) // accept beta
	tt.Frame()
	if got := st.docEditor.Buffer.String(); got != "query { beta }" {
		t.Fatalf("keyboard accepted buffer = %q, want %q", got, "query { beta }")
	}

	// Escape closes without editing; Enter then inserts a newline normally.
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("re-open trigger: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	beforeNL := st.docEditor.Buffer.String()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := st.docEditor.Buffer.String(); !strings.Contains(got, "\n") || got == beforeNL {
		t.Fatalf("Enter after Escape should insert a newline, got %q", got)
	}
}

func TestGR65GqlCompletionTabSwitchIsolationAndSchemaExplorerLink(t *testing.T) {
	a, ps := openTestProject(t, "GQL Switch")
	a.mgr.cfg.cfg.Language = string(langEnglish)
	tabA := openGraphQLTab(t, ps, "Tab A")
	tabB := openGraphQLTab(t, ps, "Tab B")
	gr65LoadTestSchema(t, a, ps, tabA, "schemas/a.graphql", "type Query { alphaOnly: String }")
	tabA.ensureGQLState().document = "query {  }"
	tabB.ensureGQLState().document = "query {  }"
	ps.active = 0
	m := a.gqlMsg()

	tt := ui.NewTester(func(c *ui.Context) {
		cur := ps.activeTab()
		a.gqlTabView(c, c.Theme(), cur)
	}, 1200, 820)
	tt.Frame()

	posA := strings.Index(tabA.gql.document, "{") + 2
	tabA.gql.docEditor.Select(posA, posA)
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("trigger tab A: %v", err)
	}
	tt.Frame()
	if !tt.HasText("alphaOnly") {
		t.Fatalf("tab A missing alphaOnly: %v", tt.Texts())
	}

	// Switch to tab B (no schema): tab A's candidates must never leak.
	ps.active = 1
	tt.Frame()
	if tt.HasText("alphaOnly") {
		t.Fatalf("tab A completion leaked onto tab B: %v", tt.Texts())
	}
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("trigger tab B: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.CompletionNoSchema) {
		t.Fatalf("tab B expected no-schema notice: %v", tt.Texts())
	}

	// Explorer button switches back to Document and opens completion.
	ps.active = 0
	tabA.gql.section = 2
	tabA.gql.schemaTypeSel = "Query"
	tt.Frame()
	if !tt.HasText("alphaOnly: String") {
		t.Fatalf("schema explorer missing alphaOnly: String: %v", tt.Texts())
	}
	if err := tt.Click(m.CompletionOpenInDoc); err != nil {
		t.Fatalf("click explorer complete button: %v", err)
	}
	tt.Frame()
	if tabA.gql.section != 0 {
		t.Fatalf("expected section 0 (Document), got %d", tabA.gql.section)
	}
	if !tt.HasText("alphaOnly") {
		t.Fatalf("expected alphaOnly completion after Explorer jump: %v", tt.Texts())
	}

	// Read-only editor declines modification honestly.
	tabA.gql.docEditor.ReadOnly = true
	tt.Frame()
	if err := tt.Click(m.CompletionTrigger); err != nil {
		t.Fatalf("trigger read-only: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.CompletionReadOnly) {
		t.Fatalf("expected read-only notice %q in %v", m.CompletionReadOnly, tt.Texts())
	}

	// Ensure gqlSchemaRef metadata and core types stay untouched.
	if tabB.gql.schema != nil {
		t.Fatal("tab B unexpectedly gained a schema")
	}
	if tabA.gql.schemaRef.Path != "schemas/a.graphql" || tabA.gql.schema.QueryType != "Query" {
		t.Fatalf("unexpected schema ref: %+v", tabA.gql.schemaRef)
	}
	_ = core.GraphQLCompletionOK
}
