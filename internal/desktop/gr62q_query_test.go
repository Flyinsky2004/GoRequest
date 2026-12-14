package desktop

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// GR62-Q tests: the URL-inline parameter projection must preserve raw bytes
// and order, edit exactly one fragment, send every parameter exactly once, and
// keep the Params preview equal to the wire target. They exercise the pure
// projection plus the real request-construction/execute path; they do not
// assert display-only text where the user-visible state can be checked
// instead.

func TestGR62QPartsPreserveOrderRawSlicesAndFragment(t *testing.T) {
	raw := "https://api.example.com/list?q=hello%20world&tag=a&tag=b&page=2&flag&empty=&enc=a%26b#frag?x=1&y=2"
	parts := gr62qParts(raw)
	if parts.Base != "https://api.example.com/list" {
		t.Fatalf("base = %q", parts.Base)
	}
	if parts.Fragment != "#frag?x=1&y=2" {
		t.Fatalf("fragment = %q", parts.Fragment)
	}
	if !parts.HasQuery || len(parts.Items) != 7 {
		t.Fatalf("hasQuery=%v items=%d, want true/7", parts.HasQuery, len(parts.Items))
	}
	if got := parts.Items[0]; got.Raw != "q=hello%20world" || got.Key != "q" || got.Value != "hello world" || got.Err != nil {
		t.Fatalf("item 0 = %+v", got)
	}
	if parts.Items[1].Value != "a" || parts.Items[2].Value != "b" {
		t.Fatalf("duplicate tag order changed: %q then %q", parts.Items[1].Value, parts.Items[2].Value)
	}
	if got := parts.Items[4]; got.Raw != "flag" || got.Key != "flag" || got.HasEq || got.Value != "" {
		t.Fatalf("no-equals item = %+v", got)
	}
	if got := parts.Items[5]; !got.HasEq || got.Key != "empty" || got.Value != "" {
		t.Fatalf("empty-value item = %+v", got)
	}
	if got := parts.Items[6]; got.Value != "a&b" {
		t.Fatalf("encoded ampersand decoded to %q, want %q", got.Value, "a&b")
	}
	if n := gr62qCount(&Tab{URL: raw}); n != 7 {
		t.Fatalf("gr62qCount = %d, want 7", n)
	}
	if n := gr62qCount(&Tab{URL: raw, QueryRows: rowsFromKV([]core.KV{{Name: "extra", Value: "1"}})}); n != 8 {
		t.Fatalf("gr62qCount with one extra row = %d, want 8", n)
	}
}

func TestGR62QEditReplacesOnlyTheTargetFragment(t *testing.T) {
	raw := "https://api.example.com/list?q=hello%20world&tag=a&tag=b&page=2&flag&empty=&enc=a%26b&case=x%2fy%2FY&tpl={{user.name}}#frag?x=1"
	got, err := gr62qEditItem(raw, 3, "page", "3")
	if err != nil {
		t.Fatalf("edit page: %v", err)
	}
	want := "https://api.example.com/list?q=hello%20world&tag=a&tag=b&page=3&flag&empty=&enc=a%26b&case=x%2fy%2FY&tpl={{user.name}}#frag?x=1"
	if got != want {
		t.Fatalf("edited URL = %q\nwant          %q", got, want)
	}
	// Editing only the key must leave the original value bytes (%20) alone.
	got, err = gr62qEditItem(raw, 0, "search", "hello world")
	if err != nil {
		t.Fatalf("edit key: %v", err)
	}
	if !strings.Contains(got, "search=hello%20world&") {
		t.Fatalf("untouched value bytes changed: %q", got)
	}
	// A no-equals item gains '=' only once a value is entered.
	got, err = gr62qEditItem(raw, 4, "flag", "1")
	if err != nil {
		t.Fatalf("edit no-equals item: %v", err)
	}
	if !strings.Contains(got, "&flag=1&") {
		t.Fatalf("no-equals item was not upgraded: %q", got)
	}
	// A template value edited to the same text must remain byte-identical.
	if same, err := gr62qEditItem(raw, 8, "tpl", "{{user.name}}"); err != nil || same != raw {
		t.Fatalf("unchanged template item was rewritten: %q err=%v", same, err)
	}
	// An empty value keeps its trailing '=' when only its key is edited.
	if got, err := gr62qEditItem(raw, 5, "blank", ""); err != nil || !strings.Contains(got, "&blank=&enc=") {
		t.Fatalf("empty value form lost: %q err=%v", got, err)
	}
	// An out-of-range edit must not touch the URL.
	if same, err := gr62qEditItem(raw, 99, "x", "y"); err == nil || same != raw {
		t.Fatalf("bad index: same=%q err=%v", same, err)
	}
	if same, err := gr62qEditItem(raw, -1, "x", "y"); err == nil || same != raw {
		t.Fatalf("negative index: same=%q err=%v", same, err)
	}
}

func TestGR62QMalformedEscapeKeepsItemsAndRepairFixesIt(t *testing.T) {
	raw := "https://example.com/p?a=%ZZ&ok=1"
	parts := gr62qParts(raw)
	if len(parts.Items) != 2 {
		t.Fatalf("items = %d, want 2 (nothing dropped)", len(parts.Items))
	}
	if parts.Items[0].Err == nil || parts.Items[0].Raw != "a=%ZZ" {
		t.Fatalf("malformed item = %+v, want kept raw with an error", parts.Items[0])
	}
	if n := gr62qCount(&Tab{URL: raw}); n != 2 {
		t.Fatalf("count with malformed item = %d, want 2", n)
	}
	got, err := gr62qEditItem(raw, 0, "a", "fixed value")
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if got != "https://example.com/p?a=fixed+value&ok=1" {
		t.Fatalf("repaired URL = %q", got)
	}
	if repaired := gr62qParts(got); repaired.Items[0].Err != nil {
		t.Fatalf("repair still invalid: %v", repaired.Items[0].Err)
	}
	// A malformed key stays visible and can be replaced.
	raw = "https://example.com/p?%ZZ=v"
	parts = gr62qParts(raw)
	if parts.Items[0].Err == nil || parts.Items[0].Key != "%ZZ" {
		t.Fatalf("malformed key = %+v", parts.Items[0])
	}
	got, err = gr62qEditItem(raw, 0, "k", "v")
	if err != nil || got != "https://example.com/p?k=v" {
		t.Fatalf("key repair = %q, err=%v", got, err)
	}
}

func TestGR62QDeleteInlineItem(t *testing.T) {
	got, err := gr62qDeleteItem("https://example.com/p?q=1&page=2&tag=a#frag", 1)
	if err != nil || got != "https://example.com/p?q=1&tag=a#frag" {
		t.Fatalf("delete middle = %q, err=%v", got, err)
	}
	got, err = gr62qDeleteItem("https://example.com/p?only=1", 0)
	if err != nil || got != "https://example.com/p" {
		t.Fatalf("delete last = %q, err=%v", got, err)
	}
	got, err = gr62qDeleteItem("https://example.com/p?a=1&&b=2", 0)
	if err != nil || got != "https://example.com/p?b=2" {
		t.Fatalf("delete with empty segment = %q, err=%v", got, err)
	}
	if same, err := gr62qDeleteItem("https://example.com/p?a=1", 5); err == nil || same != "https://example.com/p?a=1" {
		t.Fatalf("bad delete index: same=%q err=%v", same, err)
	}
}

func TestGR62QRebuildKeepsRowIdentityAcrossDelete(t *testing.T) {
	tab := &Tab{URL: "https://example.com/p?a=1&b=2&c=3"}
	p1 := gr62qProjectionFor(tab)
	if len(p1.rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(p1.rows))
	}
	idA, idB, idC := p1.rows[0].ID, p1.rows[1].ID, p1.rows[2].ID
	gr62qDeleteInlineRow(tab, p1, p1.rows[1])
	p2 := gr62qProjectionFor(tab)
	if len(p2.rows) != 2 {
		t.Fatalf("rows after delete = %d, want 2", len(p2.rows))
	}
	if p2.rows[0].ID != idA || p2.rows[1].ID != idC {
		t.Fatalf("surviving row IDs changed: %q/%q, want %q/%q", p2.rows[0].ID, p2.rows[1].ID, idA, idC)
	}
	if p2.rows[0].ID == idB {
		t.Fatal("deleted row ID was reused")
	}
}

func TestGR62QDuplicateFrontInsertKeepsRowIdentity(t *testing.T) {
	tab := &Tab{URL: "https://example.com/p?a=1&a=1&b=2"}
	p1 := gr62qProjectionFor(tab)
	if len(p1.rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(p1.rows))
	}
	idA, idB, idC := p1.rows[0].ID, p1.rows[1].ID, p1.rows[2].ID
	if idA == idB || idB == idC || idA == idC {
		t.Fatalf("duplicate rows share an ID: %q %q %q", idA, idB, idC)
	}
	// Insert a new first row. The two duplicate rows shift right; each must
	// keep its own ID instead of swapping with its same-index neighbour.
	tab.URL = "https://example.com/p?z=0&a=1&a=1&b=2"
	p2 := gr62qProjectionFor(tab)
	if len(p2.rows) != 4 {
		t.Fatalf("rows after insert = %d, want 4", len(p2.rows))
	}
	if p2.rows[0].ID == idA || p2.rows[0].ID == idB || p2.rows[0].ID == idC {
		t.Fatalf("inserted row reused an existing ID: %q", p2.rows[0].ID)
	}
	if p2.rows[1].ID != idA || p2.rows[2].ID != idB || p2.rows[3].ID != idC {
		t.Fatalf("duplicate row IDs moved: got %q/%q/%q, want %q/%q/%q",
			p2.rows[1].ID, p2.rows[2].ID, p2.rows[3].ID, idA, idB, idC)
	}
}

func TestGR62QDeleteFirstDuplicateKeepsSurvivorIDs(t *testing.T) {
	tab := &Tab{URL: "https://example.com/p?a=1&a=1&b=2"}
	p1 := gr62qProjectionFor(tab)
	idA, idB, idC := p1.rows[0].ID, p1.rows[1].ID, p1.rows[2].ID
	gr62qDeleteInlineRow(tab, p1, p1.rows[0])
	if tab.URL != "https://example.com/p?a=1&b=2" {
		t.Fatalf("URL after delete = %q", tab.URL)
	}
	p2 := gr62qProjectionFor(tab)
	if len(p2.rows) != 2 {
		t.Fatalf("rows after delete = %d, want 2", len(p2.rows))
	}
	if p2.rows[0].ID != idB || p2.rows[1].ID != idC {
		t.Fatalf("survivor IDs = %q/%q; deleted %q must not be reused", p2.rows[0].ID, p2.rows[1].ID, idA)
	}
	if p2.rows[0].Index != 0 || p2.rows[1].Index != 1 {
		t.Fatalf("survivor indexes = %d/%d, want 0/1", p2.rows[0].Index, p2.rows[1].Index)
	}
}

func TestGR62QLongListCountUsesCachedProjection(t *testing.T) {
	var b strings.Builder
	b.WriteString("https://example.com/p?")
	for i := 0; i < 300; i++ {
		if i > 0 {
			b.WriteByte('&')
		}
		fmt.Fprintf(&b, "k%d=v%d", i, i)
	}
	tab := &Tab{URL: b.String()}
	if n := gr62qCount(tab); n != 300 {
		t.Fatalf("count = %d, want 300", n)
	}
	cached := tab.gr62qInline
	if cached == nil || len(cached.rows) != 300 || cached.url != tab.URL {
		t.Fatalf("cold count did not build the projection cache")
	}
	// A steady frame counts the cache instead of reparsing or rebuilding it.
	if n := gr62qCount(tab); n != 300 || tab.gr62qInline != cached {
		t.Fatalf("cached count rebuilt the projection or lost the count")
	}
	ids := make([]string, len(cached.rows))
	for i, r := range cached.rows {
		ids[i] = r.ID
	}
	// Inserting one item after the first row shifts the rest; every unchanged
	// row keeps its own ID in linear rematching.
	tab.URL = strings.Replace(tab.URL, "k0=v0", "k0=v0&extra=1", 1)
	p := gr62qProjectionFor(tab)
	if len(p.rows) != 301 {
		t.Fatalf("rows after insert = %d, want 301", len(p.rows))
	}
	if p.rows[0].ID != ids[0] || p.rows[2].ID != ids[1] || p.rows[300].ID != ids[299] {
		t.Fatalf("long-list rematch moved IDs: %q/%q/%q, want %q/%q/%q",
			p.rows[0].ID, p.rows[2].ID, p.rows[300].ID, ids[0], ids[1], ids[299])
	}
	if p.rows[1].Name != "extra" {
		t.Fatalf("inserted row = %+v, want extra=1", p.rows[1])
	}
}

func TestGR62QClearingBothInlineCellsDeletesTheItem(t *testing.T) {
	tab := &Tab{URL: "https://example.com/p?a=1&b=2"}
	p := gr62qProjectionFor(tab)
	p.rows[0].Name = ""
	p.rows[0].Value = ""
	gr62qApplyInlineEdit(tab, p, p.rows[0])
	if tab.URL != "https://example.com/p?b=2" {
		t.Fatalf("clearing both cells did not remove the item: %q", tab.URL)
	}
	p2 := gr62qProjectionFor(tab)
	if len(p2.rows) != 1 || p2.rows[0].Name != "b" || p2.rows[0].Value != "2" {
		t.Fatalf("projection after clearing = %+v, want only b=2", p2.rows)
	}
	if !tab.Dirty {
		t.Fatal("clearing an inline parameter must dirty the tab")
	}
}

func TestGR62QInlineEditSendsSingleValueOnWire(t *testing.T) {
	var gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a, ps := openTestProject(t, "GR62Q Wire")
	tab := openRequestTabs(t, ps, "List")[0]
	tab.URL = srv.URL + "/list?q=hello%20world&tag=a&tag=b&page=2"

	proj := gr62qProjectionFor(tab)
	if len(proj.rows) != 4 {
		t.Fatalf("inline rows = %d, want 4", len(proj.rows))
	}
	pageRow := proj.rows[3]
	if pageRow.Name != "page" || pageRow.Value != "2" {
		t.Fatalf("row 3 = %+v, want page=2", pageRow)
	}
	pageRow.Value = "3"
	gr62qApplyInlineEdit(tab, proj, pageRow)
	if !tab.Dirty {
		t.Fatal("editing an inline parameter must dirty the tab")
	}
	if !strings.Contains(tab.URL, "page=3") || strings.Contains(tab.URL, "page=2") {
		t.Fatalf("address bar URL not updated in place: %q", tab.URL)
	}
	if !strings.Contains(tab.URL, "q=hello%20world") {
		t.Fatalf("untouched parameter bytes changed: %q", tab.URL)
	}

	req, plan, err := a.buildTabPlan(context.Background(), tab)
	if err != nil {
		t.Fatalf("buildTabPlan: %v", err)
	}
	if got := len(plan.Query); got != 0 {
		t.Fatalf("inline parameters leaked into plan.Query: %d entries", got)
	}
	if _, err := requestFromTab(tab); err != nil {
		t.Fatalf("requestFromTab: %v", err)
	}
	if req.HTTP == nil || len(req.HTTP.Query) != 0 {
		t.Fatalf("saved request carries inline parameters twice: %+v", req.HTTP)
	}
	if _, err := core.Execute(context.Background(), plan, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := "q=hello%20world&tag=a&tag=b&page=3"
	if gotRawQuery != want {
		t.Fatalf("wire query = %q, want %q", gotRawQuery, want)
	}
	if strings.Count(gotRawQuery, "page=") != 1 {
		t.Fatalf("page parameter duplicated on the wire: %q", gotRawQuery)
	}
}

func TestGR62QExplicitRowsAppendAndPreviewMatchesWire(t *testing.T) {
	var gotRequestURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequestURI = r.RequestURI
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a, ps := openTestProject(t, "GR62Q Mixed")
	tab := openRequestTabs(t, ps, "Mixed")[0]
	tab.URL = srv.URL + "/list?q=hello%20world&page=2"
	tab.QueryRows = rowsFromKV([]core.KV{
		{Name: "page", Value: "3"},
		{Name: "empty", Value: ""},
		{Name: "off", Value: "x", Enabled: core.BoolPtr(false)},
	})

	_, plan, err := a.buildTabPlan(context.Background(), tab)
	if err != nil {
		t.Fatalf("buildTabPlan: %v", err)
	}
	if _, err := core.Execute(context.Background(), plan, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	// Execute merges the explicit rows with url.Values and sorts keys; the
	// inline page value is kept alongside the deliberately added one.
	wantQuery := "empty=&page=2&page=3&q=hello+world"
	if gotRequestURI != "/list?"+wantQuery {
		t.Fatalf("wire target = %q, want %q", gotRequestURI, "/list?"+wantQuery)
	}
	if strings.Contains(gotRequestURI, "off=") {
		t.Fatalf("disabled explicit row was sent: %q", gotRequestURI)
	}
	wire := core.GR62QWireURLPreview(tab.URL, previewQueryKVs(tab), a.resolveTabVars(tab), a.mgrSecrets())
	if want := srv.URL + gotRequestURI; wire != want {
		t.Fatalf("Params preview = %q, want the wire target %q", wire, want)
	}
}

func TestGR62QRenderingKeepsInlineRowsOutOfQueryRowsAndClean(t *testing.T) {
	a, ps := openTestProject(t, "GR62Q Render")
	tabs := openRequestTabs(t, ps, "First", "Second")
	tab := tabs[0]
	tab.URL = "https://api.example.com/list?tag=a&tag=b&page=2"
	tab.Section = 0
	ps.active = 0

	tt := ui.NewTester(a.View, 1240, 820)
	tt.Frame()
	tt.Frame()

	proj := tab.gr62qInline
	if proj == nil || len(proj.rows) != 3 {
		t.Fatalf("projection rows = %v, want 3", proj)
	}
	if tab.Dirty {
		t.Fatal("rendering the inline projection must not dirty the tab")
	}
	if n := kvCount(tab.QueryRows); n != 0 {
		t.Fatalf("inline parameters were copied into QueryRows: %d data rows", n)
	}
	if got := countText(tt, gr62qMessagesEn.InlineSection); got != 1 {
		t.Fatalf("inline source caption count = %d, want 1; texts=%v", got, tt.Texts())
	}
	if got := countText(tt, gr62qMessagesEn.ExtraSection); got != 1 {
		t.Fatalf("extra source caption count = %d, want 1; texts=%v", got, tt.Texts())
	}
	// The cache is reused between frames instead of being rebuilt.
	if tab.gr62qInline != proj {
		t.Fatal("projection was rebuilt on an unchanged URL")
	}
	// Switching tabs and back does not dirt anything.
	ps.active = 1
	tt.Frame()
	ps.active = 0
	tt.Frame()
	if tab.Dirty || tabs[1].Dirty {
		t.Fatalf("tab switch dirtied a request: first=%v second=%v", tab.Dirty, tabs[1].Dirty)
	}
}

func TestGR62QSecretInlineValueStaysTemplateAndPreviewMasks(t *testing.T) {
	a, ps := openTestProject(t, "GR62Q Secret")
	a.mgr.secrets = staticSecrets{"api": "TOP_SECRET_GR62Q_VALUE"}
	tab := openRequestTabs(t, ps, "Secret")[0]
	tab.URL = "https://api.example.com/items?key={{secret.api}}&page=2"
	tab.QueryRows = rowsFromKV([]core.KV{{Name: "extra", Value: "1"}})
	tab.Section = 0

	tt := ui.NewTester(a.View, 1240, 820)
	tt.Frame()

	for _, s := range tt.Texts() {
		if strings.Contains(s, "TOP_SECRET_GR62Q_VALUE") {
			t.Fatalf("secret leaked into the UI: %q", s)
		}
	}
	if !strings.Contains(tab.URL, "{{secret.api}}") {
		t.Fatalf("resolved secret was written back into the URL: %q", tab.URL)
	}
	if !tt.HasText("key=%28secret%29") {
		t.Fatalf("wire preview did not mask the secret; texts=%v", tt.Texts())
	}
}

func TestGR62QURLChangeRefreshesProjectionAndCount(t *testing.T) {
	a, ps := openTestProject(t, "GR62Q Refresh")
	tab := openRequestTabs(t, ps, "Refresh")[0]
	tab.URL = "https://api.example.com/list?a=1"
	tab.Section = 0

	tt := ui.NewTester(a.View, 1240, 820)
	tt.Frame()
	if p := tab.gr62qInline; p == nil || len(p.rows) != 1 {
		t.Fatalf("initial projection = %v, want one row", p)
	}
	if n := gr62qCount(tab); n != 1 {
		t.Fatalf("initial count = %d, want 1", n)
	}

	// Any writer of tab.URL (paste, reopen, capture draft) goes through the
	// same path: the next frame reparses it, keeping the fragment untouched.
	tab.URL = "https://api.example.com/list?a=1&b=2#section"
	tt.Frame()
	if p := tab.gr62qInline; p == nil || len(p.rows) != 2 || p.parts.Fragment != "#section" {
		t.Fatalf("refreshed projection = %+v, want two rows and the fragment", p)
	}
	if n := gr62qCount(tab); n != 2 {
		t.Fatalf("refreshed count = %d, want 2", n)
	}
	if tab.Dirty {
		t.Fatal("external URL refresh must not dirty the tab")
	}

	tab.URL = "https://api.example.com/list"
	tt.Frame()
	if p := tab.gr62qInline; p == nil || len(p.rows) != 0 {
		t.Fatalf("projection after removing the query = %+v, want no rows", p)
	}
	if n := gr62qCount(tab); n != 0 {
		t.Fatalf("count after removing the query = %d, want 0", n)
	}
}

func TestGR62QTextModeScopeHintDoesNotDirtyOrDropInline(t *testing.T) {
	a, ps := openTestProject(t, "GR62Q Scope")
	tab := openRequestTabs(t, ps, "Scope")[0]
	tab.URL = "https://api.example.com/items?page=2"
	tab.QueryRows = rowsFromKV([]core.KV{{Name: "extra", Value: "1"}})
	tab.Section = 0
	tab.queryText = true

	tt := ui.NewTester(a.View, 1240, 820)
	tt.Frame()

	if !tt.HasText("Text/Raw edits only the extra parameters") {
		t.Fatalf("text-mode scope hint missing; texts=%v", tt.Texts())
	}
	if tab.Dirty {
		t.Fatal("text mode rendering must not dirty the tab")
	}
	if tab.URL != "https://api.example.com/items?page=2" {
		t.Fatalf("inline URL changed in text mode: %q", tab.URL)
	}
}

func TestGR62QMessagesCoverEveryField(t *testing.T) {
	check := func(m gr62qMessages) {
		t.Helper()
		v := reflect.ValueOf(m)
		for i := 0; i < v.NumField(); i++ {
			if strings.TrimSpace(v.Field(i).String()) == "" {
				t.Errorf("gr62qMessages.%s is empty", v.Type().Field(i).Name)
			}
		}
	}
	check(gr62qMessagesZh)
	check(gr62qMessagesEn)
	if gr62qMessagesZh.InlineSection == gr62qMessagesEn.InlineSection {
		t.Error("zh and en inline captions must differ")
	}
	if gr62qMessagesZh.InlineParseIssue == gr62qMessagesEn.InlineParseIssue {
		t.Error("zh and en parse-issue hints must differ")
	}
}
