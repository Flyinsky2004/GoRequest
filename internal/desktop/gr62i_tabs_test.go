package desktop

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// gr62iTabsTestTab appends a request tab to ps without touching disk, mirroring
// the shape the cURL importer and capture-draft flows produce.
func gr62iTabsTestTab(ps *projectState, id, name, method, rawURL, title string) *Tab {
	entry := &core.RequestEntry{Request: &core.Request{
		SchemaVersion: core.SupportedSchemaVersion,
		ID:            id,
		Name:          name,
		Protocol:      core.ProtocolHTTP,
		HTTP:          &core.HTTPDef{Method: method, URL: rawURL},
	}}
	tab := &Tab{Kind: "request", Title: title, Owner: ps, Entry: entry, Method: method, URL: rawURL}
	ps.tabs = append(ps.tabs, tab)
	return tab
}

// GR62-I UX14: automatically named tabs drop the duplicated method and prefer
// the endpoint, while the stored request name stays untouched.
func TestGR62ITabLabelsDeriveAutoNames(t *testing.T) {
	_, ps := openTestProject(t, "GR62I Labels")

	curlTab := gr62iTabsTestTab(ps, "req-post-orders", "POST orders", "POST", "https://api.example.com/orders", "POST orders")
	if got := gr62iTabLabel(curlTab); got != "/orders" {
		t.Fatalf("cURL auto title = %q, want /orders", got)
	}
	if got := tabDisplayLabel(curlTab); got != "POST /orders" {
		t.Fatalf("cURL tab label = %q, want %q (method must appear once)", got, "POST /orders")
	}
	if curlTab.Entry.Request.Name != "POST orders" {
		t.Fatalf("display derivation must not rewrite the stored name: %q", curlTab.Entry.Request.Name)
	}

	captureTab := gr62iTabsTestTab(ps, "capture-draft-12ab34cd",
		"GET http://127.0.0.1:4040/error", "GET", "http://127.0.0.1:4040/error",
		"GET http://127.0.0.1:4040/error")
	if got := tabDisplayLabel(captureTab); got != "GET /error" {
		t.Fatalf("capture tab label = %q, want %q", got, "GET /error")
	}
	if hint := gr62iTabHint(captureTab); !strings.Contains(hint, "http://127.0.0.1:4040/error") {
		t.Fatalf("hint must keep the full address, got %q", hint)
	}

	rootTab := gr62iTabsTestTab(ps, "req-get-root-example-com", "GET root.example.com", "GET", "https://root.example.com", "GET root.example.com")
	if got := tabDisplayLabel(rootTab); got != "GET root.example.com" {
		t.Fatalf("root-path auto title = %q, want the host", got)
	}

	// Repeated cURL imports keep the generated name and add the conflict
	// suffix to the ID; they must still derive the endpoint.
	for _, id := range []string{"req-post-orders-copy", "req-post-orders-copy-2"} {
		copied := gr62iTabsTestTab(ps, id, "POST orders", "POST", "https://api.example.com/orders", "POST orders")
		if got := tabDisplayLabel(copied); got != "POST /orders" {
			t.Fatalf("conflict copy %q label = %q, want POST /orders", id, got)
		}
	}

	// Capture titles are capped at 80 bytes; the truncated stock name must
	// still derive the endpoint instead of repeating the method.
	longURL := "http://127.0.0.1:4040/very/long/path/that/keeps/going/and/going?token=abc"
	truncatedTitle := truncateUTF8("GET "+longURL, 80)
	truncated := gr62iTabsTestTab(ps, "capture-draft-9f9f9f9f", truncatedTitle, "GET", longURL, truncatedTitle)
	if got := gr62iTabLabel(truncated); !strings.HasPrefix(got, "/very/long/path") {
		t.Fatalf("truncated capture title = %q, want the endpoint prefix", got)
	}
}

// GR62-I: handwritten or merely method-like names are never stripped.
func TestGR62ITabLabelsKeepHandwrittenNames(t *testing.T) {
	_, ps := openTestProject(t, "GR62I Handwritten")

	handwritten := gr62iTabsTestTab(ps, "req-custom", "My POST call", "POST", "https://api.example.com/orders", "My POST call")
	if got := tabDisplayLabel(handwritten); got != "POST My POST call" {
		t.Fatalf("handwritten label = %q, want verbatim title", got)
	}

	methodLike := gr62iTabsTestTab(ps, "req-method-like", "GET custom path", "GET", "https://api.example.com/orders", "GET custom path")
	if got := tabDisplayLabel(methodLike); got != "GET GET custom path" {
		t.Fatalf("non-matching method prefix must stay verbatim, got %q", got)
	}

	renamedCapture := gr62iTabsTestTab(ps, "capture-draft-56cd78ef", "Orders check", "GET", "https://api.example.com/orders", "GET https://api.example.com/orders")
	renamedCapture.Title = "Orders check"
	if got := tabDisplayLabel(renamedCapture); got != "GET Orders check" {
		t.Fatalf("renamed capture draft = %q, want the handwritten title", got)
	}
}

// GR62-I: auto detection must follow the importer's ID allocation, not the
// visible text alone. A hand-written request named exactly "POST orders" keeps
// its title because NewRequest IDs never carry the import "req-" prefix.
func TestGR62IAutoNamesRequireImportID(t *testing.T) {
	_, ps := openTestProject(t, "GR62I ID Source")

	handwritten := gr62iTabsTestTab(ps, "post-orders", "POST orders", "POST", "https://api.example.com/orders", "POST orders")
	if got := tabDisplayLabel(handwritten); got != "POST POST orders" {
		t.Fatalf("hand-written auto-looking name = %q, want verbatim", got)
	}

	// Renaming an import to another auto-looking name leaves the old import ID
	// in place; the slug no longer matches, so the title is kept.
	renamedImport := gr62iTabsTestTab(ps, "req-post-items", "POST orders", "POST", "https://api.example.com/orders", "POST orders")
	if got := tabDisplayLabel(renamedImport); got != "POST POST orders" {
		t.Fatalf("renamed import = %q, want verbatim", got)
	}

	// A hand-written request whose ID happens to carry a copy suffix is still
	// not an import ID.
	handwrittenCopy := gr62iTabsTestTab(ps, "post-orders-copy", "POST orders", "POST", "https://api.example.com/orders", "POST orders")
	if got := tabDisplayLabel(handwrittenCopy); got != "POST POST orders" {
		t.Fatalf("hand-written copy-suffixed name = %q, want verbatim", got)
	}
}

// GR62-I: equal paths on different hosts stay distinguishable via the strip
// badge and the Open Tabs menu; same-host duplicates keep the numeric suffix.
func TestGR62ITabLabelCollisionsAddHost(t *testing.T) {
	_, ps := openTestProject(t, "GR62I Collisions")
	first := gr62iTabsTestTab(ps, "capture-draft-aaaaaaaa", "GET http://127.0.0.1:4040/error", "GET",
		"http://127.0.0.1:4040/error", "GET http://127.0.0.1:4040/error")
	second := gr62iTabsTestTab(ps, "capture-draft-bbbbbbbb", "GET http://api.example.com/error", "GET",
		"http://api.example.com/error", "GET http://api.example.com/error")
	third := gr62iTabsTestTab(ps, "capture-draft-cccccccc", "GET http://127.0.0.1:4040/error", "GET",
		"http://127.0.0.1:4040/error", "GET http://127.0.0.1:4040/error")

	if got := gr62iTabHostBadge(ps, first); got != "127.0.0.1:4040" {
		t.Fatalf("first badge = %q", got)
	}
	if got := gr62iTabStripTitle(ps, first); got != "/error · 127.0.0.1:4040" {
		t.Fatalf("first strip title = %q", got)
	}
	if got := gr62iTabHostBadge(ps, second); got != "api.example.com" {
		t.Fatalf("second badge = %q", got)
	}
	labels := uniqueTabLabels(ps)
	joined := strings.Join(labels, "|")
	if !strings.Contains(joined, "GET /error · 127.0.0.1:4040") || !strings.Contains(joined, "GET /error · api.example.com") {
		t.Fatalf("menu labels must carry the host, got %v", labels)
	}
	if len(labels) != 3 || labels[0] == labels[2] || labels[0] == labels[1] || labels[1] == labels[2] {
		t.Fatalf("menu labels must stay unique, got %v", labels)
	}
	if got := gr62iTabHostBadge(ps, third); got != "127.0.0.1:4040" {
		t.Fatalf("third badge = %q", got)
	}
}

// GR62-I UX14: the rendered strip shows the derived endpoint once per tab.
func TestGR62ITabStripRendersDerivedLabels(t *testing.T) {
	a, ps := openTestProject(t, "GR62I Strip")
	gr62iTabsTestTab(ps, "req-post-orders", "POST orders", "POST", "https://api.example.com/orders", "POST orders")
	gr62iTabsTestTab(ps, "capture-draft-12ab34cd", "GET http://127.0.0.1:4040/error", "GET",
		"http://127.0.0.1:4040/error", "GET http://127.0.0.1:4040/error")
	for _, tab := range ps.tabs {
		tab.Owner = ps
		fillTabFromRequest(tab, tab.Entry, ps.project)
	}

	tt := ui.NewTester(a.View, 1100, 820)
	tt.Frame()
	for _, want := range []string{"/orders", "/error", "POST /orders", "GET /error"} {
		if !tt.HasText(want) {
			t.Fatalf("derived label %q missing; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("POST POST orders") || tt.HasText("GET GET http://") {
		t.Fatalf("duplicated method still rendered; texts=%v", tt.Texts())
	}
}
