package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gorequest/internal/docedit"
)

// gr64OpenDoc opens a document with English labels so the picker's control
// labels are deterministic, and returns the first two canvas frames.
func gr64OpenDoc(t *testing.T, name, src string) (*App, *projectState, *Tab, map[*Tab]*docViewState, *ui.Tester) {
	t.Helper()
	observed := observeDocStates(t)
	a, ps := openTestProject(t, name)
	a.mgr.cfg.cfg.Language = string(langEnglish)
	tab := openDocForTest(t, ps, "docs/gr64.md", src)
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	tt.Frame()
	return a, ps, tab, observed, tt
}

func gr64PickerLabel(display string) string {
	return docCodeLanguageControlLabel(true, display)
}

func TestGR64CodeWithLanguageRewritesOnlyTheOpeningToken(t *testing.T) {
	cases := []struct {
		name, src, lang, want string
		ok                    bool
	}{
		{"empty fence", "```\ncode\n```\n", "json", "```json\ncode\n```\n", true},
		{"replace token", "```go\nx\n```\n", "python", "```python\nx\n```\n", true},
		{"keep attributes", "```golang title=x\nx\n```\n", "go", "```go title=x\nx\n```\n", true},
		{"tilde fence", "~~~unknown attr=x\nx\n~~~\n", "yaml", "~~~yaml attr=x\nx\n~~~\n", true},
		{"indent and long run", "  ````js\nx\n````\n", "typescript", "  ````typescript\nx\n````\n", true},
		{"crlf", "```go\r\nx\r\n```\r\n", "sql", "```sql\r\nx\r\n```\r\n", true},
		{"trailing spaces", "```go   \nx\n```\n", "sql", "```sql   \nx\n```\n", true},
		{"tab gap", "```\tgo x\nx\n```\n", "json", "```\tjson x\nx\n```\n", true},
		{"bare fence with room", "```   \nx\n```\n", "go", "```   go\nx\n```\n", true},
		{"single line", "```go", "json", "```json", true},
		{"bare run", "````", "go", "````go", true},
		{"same language", "```go\nx\n```\n", "go", "", false},
		{"unclosed fence", "```go\nx\n", "yaml", "```yaml\nx\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := docCodeWithLanguage(tc.src, tc.lang)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGR64CodeWithLanguageClearsToPlainText(t *testing.T) {
	cases := []struct {
		name, src, want string
		ok              bool
	}{
		{"remove token", "```go\nx\n```\n", "```\nx\n```\n", true},
		{"keep attribute with text marker", "```go title=x\nx\n```\n", "```text title=x\nx\n```\n", true},
		{"keep gap with text marker", "```  go title=x\nx\n```\n", "```  text title=x\nx\n```\n", true},
		{"crlf attribute", "```go title=x\r\nbody\r\n```\r\n", "```text title=x\r\nbody\r\n```\r\n", true},
		{"drop trailing spaces", "```go   \nx\n```\n", "```\nx\n```\n", true},
		{"already plain", "```\nx\n```\n", "", false},
		{"already text marker", "```text title=x\nx\n```\n", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := docCodeWithLanguage(tc.src, "")
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGR64CodeWithLanguageRejectsWhatItCannotRewrite(t *testing.T) {
	cases := []struct {
		name, src, lang string
	}{
		{"indented code", "    code\n", "go"},
		{"indented fence", "    ```go\nx\n", "go"},
		{"two backticks", "``go\nx\n", "go"},
		{"plain text", "text\n", "go"},
		{"empty", "", "go"},
		{"backtick in info", "```go`\nx\n", "json"},
		{"space in token", "```go\nx\n", "go lang"},
		{"newline in token", "```go\nx\n", "go\n"},
		{"fence char in token", "```go\nx\n", "go`x"},
		{"tilde in token", "```go\nx\n", "go~x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := docCodeWithLanguage(tc.src, tc.lang); ok {
				t.Fatalf("accepted unsafe rewrite: %q", got)
			}
		})
	}
}

func TestGR64CodeLanguageCatalogMatchesLexers(t *testing.T) {
	for _, option := range docCodeLanguageCatalog {
		lang := editor.LanguageNamed(option.Token)
		if lang == nil {
			t.Fatalf("catalog token %q has no lexer", option.Token)
		}
		if lang.Name != option.Name {
			t.Fatalf("catalog name %q for %q, lexer is named %q", option.Name, option.Token, lang.Name)
		}
	}
	aliases := map[string]string{
		"golang": "go",
		"js":     "javascript",
		"ts":     "typescript",
		"py":     "python",
		"sh":     "shell",
		"yml":    "yaml",
		"md":     "markdown",
	}
	for alias, want := range aliases {
		got, ok := docCodeLanguageCanonical(alias)
		if !ok || got != want {
			t.Fatalf("alias %q => %q, %v; want %q", alias, got, ok, want)
		}
	}
	if _, ok := docCodeLanguageCanonical("mermaid"); ok {
		t.Fatal("mermaid must keep its dedicated renderer, not a catalog entry")
	}
	displays := map[string]string{
		"golang":  "Go",
		"js":      "JavaScript",
		"text":    "Plain text",
		"mermaid": "mermaid",
		"":        "Plain text",
	}
	for token, want := range displays {
		if got := docCodeLanguageDisplay(token, true); got != want {
			t.Fatalf("display %q => %q, want %q", token, got, want)
		}
	}
	if got := docCodeLanguageDisplay("", false); got != "纯文本" {
		t.Fatalf("Chinese plain label = %q", got)
	}
	for _, english := range []bool{false, true} {
		seen := map[string]bool{}
		for _, label := range docCodeLanguageMenu(english) {
			if seen[label] {
				t.Fatalf("duplicate menu label %q", label)
			}
			seen[label] = true
			token, ok := docCodeLanguageToken(label, english)
			if !ok {
				t.Fatalf("menu label %q does not map back to a token", label)
			}
			if token != "" {
				if _, ok := docCodeLanguageCanonical(token); !ok {
					t.Fatalf("menu token %q is not canonical", token)
				}
			}
		}
	}
	if _, ok := docCodeLanguageToken("go", true); ok {
		t.Fatal("the identifier was accepted as a menu label")
	}
}

func TestGR64CodeLanguagePickerWritesFenceAndLexer(t *testing.T) {
	a, ps, tab, observed, tt := gr64OpenDoc(t, "GR64 Picker", "```\nvalue\n```\n")
	st := observed[tab]
	be := st.live.codeBlocks[0]
	if be == nil || be.ed.Buffer.Language() != nil {
		t.Fatal("plain fence did not start without a lexer")
	}
	if err := tt.Click(gr64PickerLabel(docCodePlainLabel(true))); err != nil {
		t.Fatalf("open language picker: %v", err)
	}
	tt.Frame()
	if !tt.HasText("JSON") || !tt.HasText("YAML") {
		t.Fatalf("language options missing; texts=%v", tt.Texts())
	}
	if err := tt.Click("JSON"); err != nil {
		t.Fatalf("choose JSON: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```json\nvalue\n```\n" {
		t.Fatalf("document = %q", got)
	}
	if !tab.Dirty {
		t.Fatal("language choice did not dirty the document")
	}
	st = observed[tab]
	be = st.live.codeBlocks[0]
	if be == nil || be.ed.Buffer.Language() != editor.LanguageNamed("json") {
		t.Fatal("idle block was not re-lexed")
	}

	// Activating the block and switching again keeps the caret and uses the
	// same lexer in the active editor.
	r, ok := tt.Find("doc-canvas-editor")
	if !ok {
		t.Fatal("no code editor")
	}
	tt.ClickAt(r.X+5, r.Y+2)
	tt.Frame()
	tt.Frame()
	be = observed[tab].live.block
	if be == nil || be.ed.Buffer.Language() != editor.LanguageNamed("json") {
		t.Fatal("active editor did not highlight JSON")
	}
	be.ed.Select(len("value"), len("value"))
	tt.Frame()
	if err := tt.Click(gr64PickerLabel("JSON")); err != nil {
		t.Fatalf("open active picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Go"); err != nil {
		t.Fatalf("choose Go: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```go\nvalue\n```\n" {
		t.Fatalf("active switch document = %q", got)
	}
	be = observed[tab].live.block
	if be == nil || be.ed.Buffer.Language() != editor.LanguageNamed("go") {
		t.Fatal("active editor did not switch lexer")
	}
	if be.ed.Cursor() != len("value") {
		t.Fatalf("language switch moved caret to %d", be.ed.Cursor())
	}

	// One canonical edit: undo restores the previous fence, redo returns.
	a.docBlockUndo(tab, observed[tab], false)
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```json\nvalue\n```\n" {
		t.Fatalf("undo = %q", got)
	}
	if b := observed[tab].live.block; b == nil || b.ed.Buffer.Language() != editor.LanguageNamed("json") {
		t.Fatal("undo did not restore the previous lexer")
	}
	a.docBlockUndo(tab, observed[tab], true)
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```go\nvalue\n```\n" {
		t.Fatalf("redo = %q", got)
	}

	// Plain text clears the fence and the highlighting.
	if err := tt.Click(gr64PickerLabel("Go")); err != nil {
		t.Fatalf("open picker for plain text: %v", err)
	}
	tt.Frame()
	if err := tt.Click(docCodePlainLabel(true)); err != nil {
		t.Fatalf("choose plain text: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```\nvalue\n```\n" {
		t.Fatalf("plain text document = %q", got)
	}
	if b := observed[tab].live.block; b == nil || b.ed.Buffer.Language() != nil {
		t.Fatal("plain text kept a lexer")
	}
	if err := a.saveTabSynced(tab); err != nil {
		t.Fatal(err)
	}
	saved, _, err := ps.project.Store.Read(tab.DocRel)
	if err != nil || string(saved) != "```\nvalue\n```\n" {
		t.Fatalf("save = %q %v", saved, err)
	}
}

func TestGR64CodeLanguagePickerTouchesOnlyItsBlock(t *testing.T) {
	src := "```go\nA\n```\n\n```json\nB\n```\n"
	_, _, tab, observed, tt := gr64OpenDoc(t, "GR64 Two Blocks", src)
	blocks := docedit.Parse(src)
	if len(blocks) != 2 {
		t.Fatalf("fixture parsed %d blocks", len(blocks))
	}
	first := gr64PickerLabel("Go")
	second := gr64PickerLabel("JSON")
	r1, ok := tt.Find(first)
	if !ok {
		t.Fatal("first block has no picker")
	}
	r2, ok := tt.Find(second)
	if !ok {
		t.Fatal("second block has no picker")
	}
	if r1 == r2 {
		t.Fatal("both pickers share one identity")
	}
	if err := tt.Click(first); err != nil {
		t.Fatalf("open first picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Python"); err != nil {
		t.Fatalf("choose Python: %v", err)
	}
	tt.Frame()
	tt.Frame()
	want := "```python\nA\n```\n\n```json\nB\n```\n"
	if got := tab.DocEditor.Buffer.String(); got != want {
		t.Fatalf("document = %q, want %q", got, want)
	}
	// "go" -> "python" lengthens the first fence, so the second block moved.
	// Re-parse the live document instead of reusing the fixture offsets.
	blocks = docedit.Parse(tab.DocEditor.Buffer.String())
	if len(blocks) != 2 {
		t.Fatalf("rewritten document parsed %d blocks, want 2", len(blocks))
	}
	st := observed[tab]
	firstBlock := st.live.codeBlocks[blocks[0].Start]
	if firstBlock == nil || firstBlock.ed.Buffer.Language() != editor.LanguageNamed("python") {
		t.Fatal("first block did not switch lexer")
	}
	if got := firstBlock.ed.Buffer.String(); got != "A" {
		t.Fatalf("first block content = %q, want %q", got, "A")
	}
	secondBlock := st.live.codeBlocks[blocks[1].Start]
	if secondBlock == nil || secondBlock.ed.Buffer.Language() != editor.LanguageNamed("json") {
		t.Fatal("second block changed with the first")
	}
	if got := secondBlock.ed.Buffer.String(); got != "B" {
		t.Fatalf("second block content = %q, want %q", got, "B")
	}
}

func TestGR64CodeLanguageRefusesComposingAndStaleTargets(t *testing.T) {
	src := "```go\nbody\n```\n"
	a, _, tab, observed, tt := gr64OpenDoc(t, "GR64 IME", src)
	r, ok := tt.Find("doc-canvas-editor")
	if !ok {
		t.Fatal("no code editor")
	}
	tt.ClickAt(r.X+5, r.Y+2)
	tt.Frame()
	tt.Frame()
	be := observed[tab].live.block
	if be == nil {
		t.Fatal("code editor did not activate")
	}
	tt.Compose("zhong", 5)
	tt.Frame()
	if a.docCodeSetLanguage(tab, observed[tab], be, "json") {
		t.Fatal("language switched during IME composition")
	}
	if got := tab.DocEditor.Buffer.String(); got != src {
		t.Fatalf("composition text changed the document: %q", got)
	}
	tt.Compose("", 0)
	tt.Frame()

	// A picker from before the block disappeared must not write anywhere.
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: 0, End: len(src), Text: "plain\n"})
	tt.Frame()
	if a.docCodeSetLanguage(tab, observed[tab], be, "json") {
		t.Fatal("stale picker rewrote a removed block")
	}
	if got := tab.DocEditor.Buffer.String(); got != "plain\n" {
		t.Fatalf("stale picker touched document: %q", got)
	}

	// A prose block still composing must not be committed for a switch on
	// another block either: its unfinished preedit would reach the document.
	src2 := "para\n\n```go\ncode\n```\n"
	a2, _, tab2, observed2, tt2 := gr64OpenDoc(t, "GR64 IME Prose", src2)
	if err := tt2.Click(canvasBlockLabel(t, "para\n", 0)); err != nil {
		t.Fatal(err)
	}
	tt2.Frame()
	tt2.Frame()
	tt2.Compose("zhong", 5)
	tt2.Frame()
	frames := docedit.Parse(src2)
	if len(frames) != 2 {
		t.Fatalf("fixture parsed %d blocks", len(frames))
	}
	codeBe := observed2[tab2].live.codeBlocks[frames[1].Start]
	if codeBe == nil {
		t.Fatal("idle code block has no editor")
	}
	if a2.docCodeSetLanguage(tab2, observed2[tab2], codeBe, "json") {
		t.Fatal("switched while prose composition was pending")
	}
	if got := tab2.DocEditor.Buffer.String(); got != src2 {
		t.Fatalf("prose composition leaked into the document: %q", got)
	}
}

func TestGR64CodeLanguageCommitKeepsEarlierEdits(t *testing.T) {
	// A pending text edit before the target block moves its range; the
	// language transaction must commit first and use the new offsets.
	src := "para\n\n```go\ncode\n```\n"
	a, _, tab, observed, tt := gr64OpenDoc(t, "GR64 Offsets", src)
	if err := tt.Click(canvasBlockLabel(t, "para\n", 0)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	be := observed[tab].live.block
	if be == nil {
		t.Fatal("paragraph did not activate")
	}
	be.ed.Select(len("para"), len("para"))
	be.ed.Insert("XYZ")
	frames := docedit.Parse(src)
	if len(frames) != 2 {
		t.Fatalf("fixture parsed %d blocks", len(frames))
	}
	codeBe := observed[tab].live.codeBlocks[frames[1].Start]
	if codeBe == nil {
		t.Fatal("idle code block has no editor")
	}
	if !a.docCodeSetLanguage(tab, observed[tab], codeBe, "json") {
		t.Fatal("language transaction refused a valid target")
	}
	want := "paraXYZ\n\n```json\ncode\n```\n"
	if got := tab.DocEditor.Buffer.String(); got != want {
		t.Fatalf("document = %q, want %q", got, want)
	}
	if got := observed[tab].live.block.ed.Buffer.String(); got != "paraXYZ" {
		t.Fatalf("active editor lost pending text: %q", got)
	}
}

func TestGR64CodeIndentedBlockStaysReadOnly(t *testing.T) {
	_, _, _, _, tt := gr64OpenDoc(t, "GR64 Indented", "    one\n    two\n")
	if _, ok := tt.Find(gr64PickerLabel(docCodePlainLabel(true))); ok {
		t.Fatal("indented code block got a language picker")
	}
	if !tt.HasText(docCodePlainLabel(true)) {
		t.Fatalf("indented code lost its read-only label; texts=%v", tt.Texts())
	}
}

func TestGR64CodeNewFenceShowsPicker(t *testing.T) {
	observed := observeDocStates(t)
	a, ps := openTestProject(t, "GR64 New Fence")
	a.mgr.cfg.cfg.Language = string(langEnglish)
	tab := openDocForTest(t, ps, "docs/new.md", "plain\n")
	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	if err := tt.Click(canvasBlockLabel(t, "plain\n", 0)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	be := observed[tab].live.block
	if be == nil {
		t.Fatal("prose block did not activate")
	}
	be.ed.Select(0, be.ed.Buffer.Len())
	tt.Frame()
	tt.Type("```go")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Type("func main() {}")
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(gr64PickerLabel("Go")); !ok {
		t.Fatalf("new fence has no language picker; texts=%v", tt.Texts())
	}
}

func TestGR64CodeLanguagePickerKeepsActiveEditorFocus(t *testing.T) {
	_, _, tab, observed, tt := gr64OpenDoc(t, "GR64 Active Focus", "```json\nvalue\n```\n")
	r, ok := tt.Find("doc-canvas-editor")
	if !ok {
		t.Fatal("no code editor")
	}
	tt.ClickAt(r.X+5, r.Y+2)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("doc-canvas-editor") {
		t.Fatal("editor did not take focus")
	}
	be := observed[tab].live.block
	if be == nil {
		t.Fatal("code block did not activate")
	}
	be.ed.Select(2, 2)
	tt.Frame()
	before := be.ed.Selection()
	if err := tt.Click(gr64PickerLabel("JSON")); err != nil {
		t.Fatalf("open active picker: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Go"); err != nil {
		t.Fatalf("choose Go: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```go\nvalue\n```\n" {
		t.Fatalf("document = %q", got)
	}
	be = observed[tab].live.block
	if be == nil {
		t.Fatal("active code block was lost")
	}
	if !tt.Focused("doc-canvas-editor") {
		t.Fatalf("editor lost focus after the language change; texts=%v", tt.Texts())
	}
	if be.ed.Selection() != before {
		t.Fatalf("selection changed: %v => %v", before, be.ed.Selection())
	}
	// Continuous typing right after the real drop-down choice must reach the
	// code body at the preserved caret.
	tt.Type("x")
	tt.Frame()
	tt.Frame()
	if got := tab.DocEditor.Buffer.String(); got != "```go\nvaxlue\n```\n" {
		t.Fatalf("typing after the switch = %q", got)
	}
	if got := be.ed.Buffer.String(); got != "vaxlue" {
		t.Fatalf("editor buffer after typing = %q", got)
	}
}

func TestGR64CodeLanguageRefusesStaleBlockSource(t *testing.T) {
	src := "```go\nbody\n```\n"
	a, _, tab, observed, tt := gr64OpenDoc(t, "GR64 Stale Source", src)
	if _, ok := tt.Find("doc-canvas-editor"); !ok {
		t.Fatal("no code editor")
	}
	be := observed[tab].live.codeBlocks[0]
	if be == nil || be.srcBase != src[:len(src)-1] {
		t.Fatalf("unexpected idle block: %+v", be)
	}
	// Another code block now sits at the same offset; the stale picker must
	// not rename that block's fence.
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: 0, End: len(src), Text: "```json\nother\n```\n"})
	if a.docCodeSetLanguage(tab, observed[tab], be, "yaml") {
		t.Fatal("stale picker rewrote another block")
	}
	if got := tab.DocEditor.Buffer.String(); got != "```json\nother\n```\n" {
		t.Fatalf("stale picker touched document: %q", got)
	}
}

func TestGR64CodeLanguageExternalChangeUpdatesLexer(t *testing.T) {
	_, _, tab, observed, tt := gr64OpenDoc(t, "GR64 External", "```js\nx\n```\n")
	st := observed[tab]
	be := st.live.codeBlocks[0]
	if be == nil || be.ed.Buffer.Language() != editor.LanguageNamed("javascript") {
		t.Fatal("initial lexer wrong")
	}
	tab.DocEditor.Buffer.Edit(editor.Edit{Start: 0, End: len("```js"), Text: "```yaml"})
	tt.Frame()
	tt.Frame()
	be = observed[tab].live.codeBlocks[0]
	if be == nil || be.ed.Buffer.Language() != editor.LanguageNamed("yaml") {
		t.Fatal("external fence change did not update the idle lexer")
	}
	if _, ok := tt.Find(gr64PickerLabel("YAML")); !ok {
		t.Fatal("external fence change did not update the picker label")
	}
}
