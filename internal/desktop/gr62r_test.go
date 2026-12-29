package desktop

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorequest/internal/core"
)

// --- bilingual catalog and icons -----------------------------------------

// TestGR62RMessagesCoverBothLanguages keeps the private GR62-R catalog
// complete: every field is a real, distinct translation in both languages.
func TestGR62RMessagesCoverBothLanguages(t *testing.T) {
	typ := reflect.TypeOf(gr62rMessages{})
	zh := reflect.ValueOf(gr62rMessagesZh)
	en := reflect.ValueOf(gr62rMessagesEn)
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type.Kind() != reflect.String {
			continue
		}
		zhVal := strings.TrimSpace(zh.Field(i).String())
		enVal := strings.TrimSpace(en.Field(i).String())
		if zhVal == "" {
			t.Errorf("gr62rMessagesZh.%s is empty", f.Name)
		}
		if enVal == "" {
			t.Errorf("gr62rMessagesEn.%s is empty", f.Name)
		}
		if zhVal == enVal {
			t.Errorf("gr62rMessages.%s has identical zh/en strings %q", f.Name, zhVal)
		}
	}
}

func TestGR62RIconsParse(t *testing.T) {
	if gr62rIconExpand == nil || gr62rIconRestore == nil {
		t.Fatal("GR62-R expand/restore icons must parse")
	}
}

// --- edit-state digest ----------------------------------------------------

// TestGR62RSignatureTracksSendFields pins the SPEC §4.1 comparison surface:
// method, URL, timeout, query, headers, auth, body and the current environment
// all change the digest, while unrelated view state never does.
func TestGR62RSignatureTracksSendFields(t *testing.T) {
	a, ps := openTestProject(t, "GR62RSig")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method, tab.URL, tab.Timeout = "POST", "http://api.test/orders", "10s"
	tab.QueryRows = []*KVRow{{ID: "q1", Enabled: true, Name: "q", Value: "1"}}
	tab.HeaderRows = []*KVRow{{ID: "h1", Enabled: true, Name: "X-Test", Value: "a"}}
	tab.AuthMode, tab.AuthToken = "bearer", "draft-token"
	bs := ensureBodyState(tab, a)
	bs.modeIdx = uiBodyModeIndex(core.BodyText)
	bs.inlineText = "first body"
	bs.markMutated(tab)

	st := gr62rOf(tab)
	base := st.signature(tab)
	if base != st.signature(tab) {
		t.Fatal("signature must be stable across calls")
	}

	check := func(label string, mutate, restore func()) {
		t.Helper()
		mutate()
		if st.signature(tab) == base {
			t.Errorf("%s did not change the signature", label)
		}
		restore()
		if st.signature(tab) != base {
			t.Errorf("%s did not restore the original signature", label)
		}
	}
	check("method", func() { tab.Method = "GET" }, func() { tab.Method = "POST" })
	check("url", func() { tab.URL = "http://api.test/other" }, func() { tab.URL = "http://api.test/orders" })
	check("timeout", func() { tab.Timeout = "2s" }, func() { tab.Timeout = "10s" })
	check("query", func() { tab.QueryRows[0].Value = "2" }, func() { tab.QueryRows[0].Value = "1" })
	check("header", func() { tab.HeaderRows[0].Name = "X-Other" }, func() { tab.HeaderRows[0].Name = "X-Test" })
	check("auth", func() { tab.AuthToken = "token-a" }, func() { tab.AuthToken = "draft-token" })
	check("body", func() { bs.inlineText = "second body"; bs.markMutated(tab) },
		func() { bs.inlineText = "first body"; bs.markMutated(tab) })
	// The seeded project starts on its first environment ("dev"), not "",
	// so restore the captured selection instead of assuming an empty one.
	origEnv := ps.envSel
	otherEnv := "prod"
	if origEnv == otherEnv {
		otherEnv = "staging"
	}
	check("environment", func() { ps.envSel = otherEnv }, func() { ps.envSel = origEnv })

	// View-only state must not masquerade as a request edit.
	tab.Section = 3
	tab.RespSection = 2
	tab.RespRawIdx = 1
	tab.Dirty = true
	tab.Title = "renamed"
	if got := st.signature(tab); got != base {
		t.Fatalf("view-only state changed the signature: %x != %x", got, base)
	}
}

// TestGR62RProvenanceNeverStoresQueryOrCredentials keeps the SPEC §4.1 privacy
// rule: the retained snapshot is a redacted path, never userinfo or query.
func TestGR62RProvenanceNeverStoresQueryOrCredentials(t *testing.T) {
	tab := &Tab{Method: "GET"}
	tab.URL = "https://user:pw-value@api.example.com:8443/orders?token=query-secret"
	gr62rMarkAttempt(tab, nil, nil, nil)
	gr62rMarkShown(tab)
	st := gr62rOf(tab)
	if !st.hasShown {
		t.Fatal("mark attempt + shown should record provenance")
	}
	if st.shown.path != "/orders" {
		t.Fatalf("display path = %q, want /orders", st.shown.path)
	}
	for _, leaked := range []string{"user", "pw-value", "query-secret", "token=", "?", "#", "api.example.com"} {
		if strings.Contains(st.shown.path, leaked) {
			t.Fatalf("display path leaked %q: %q", leaked, st.shown.path)
		}
	}

	// A redacted technical detail never carries a registered secret.
	red := core.NewRedactor()
	red.RegisterSecret("super-secret-value")
	gr62rMarkPreSendFailure(tab, red, errors.New("parse: password super-secret-value rejected"))
	issue := gr62rActiveIssue(tab)
	if issue == nil {
		t.Fatal("pre-send failure should be active for the same edit state")
	}
	if strings.Contains(issue.detail, "super-secret-value") {
		t.Fatalf("issue detail leaked the secret: %q", issue.detail)
	}
	if !strings.Contains(issue.detail, "***") {
		t.Fatalf("issue detail should show the redaction marker: %q", issue.detail)
	}
}

// --- pre-send issue (UX03) ------------------------------------------------

// TestGR62RInvalidPortIssueReplacesStaleCancel reproduces the UX03 scene: a
// slow request was canceled, then a send with an invalid port fails during
// plan validation. The response area must say "not sent this time", localize
// the invalid port, keep a safe technical detail behind a disclosure, and never
// present the canceled response's Retry as this result. The failing address
// carries unregistered userinfo and a query token, which core embeds verbatim
// in its error text; none of it may reach the issue detail or the panel.
func TestGR62RInvalidPortIssueReplacesStaleCancel(t *testing.T) {
	a, ps := openTestProject(t, "GR62RPort")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method = "GET"
	tab.URL = "http://user:pw-value@127.0.0.1:abc/list?token=query-secret"
	tab.RespErr = "request canceled: context canceled"
	tab.respVersion++

	// Use the same plan builder the send path uses: core reports the parse
	// failure as a plain "invalid url …" error, so this covers the production
	// classification (not just a raw *url.Error).
	_, _, red, perr := a.buildTrackedTabPlan(context.Background(), tab)
	if perr == nil {
		t.Fatal("test URL must fail plan validation")
	}
	gr62rMarkPreSendFailure(tab, red, perr)
	issue := gr62rActiveIssue(tab)
	if issue == nil || !issue.urlErr || issue.port != "abc" {
		t.Fatalf("issue = %+v, want a URL problem naming port abc", issue)
	}
	if !tab.focusURL {
		t.Fatal("a URL problem should put the caret back in the address bar")
	}
	tab.focusURL = false
	// The detail is a fixed classification, not core's raw text. Unregistered
	// userinfo and query values must not be reachable from tab memory.
	if issue.detail != "url: invalid port" {
		t.Fatalf("URL issue detail = %q, want the safe parse classification", issue.detail)
	}
	for _, leak := range []string{"pw-value", "query-secret", "token=", "://", "127.0.0.1", "user:"} {
		if strings.Contains(issue.detail, leak) {
			t.Fatalf("URL issue detail leaked %q: %q", leak, issue.detail)
		}
	}

	gm := a.gr62rMsg()
	m := a.msg()
	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 900, 600)
	if _, ok := tt.Find(gm.NotSent); !ok {
		t.Fatalf("response area missing %q; texts=%v", gm.NotSent, tt.Texts())
	}
	portHint := fmt.Sprintf(gm.InvalidPortFmt, "abc")
	if !tt.HasText(portHint) {
		t.Fatalf("missing localized port hint %q; texts=%v", portHint, tt.Texts())
	}
	if tt.HasText(issue.detail) {
		t.Fatal("technical detail must stay collapsed until requested")
	}
	if _, ok := tt.Find(m.CanceledLabel); ok {
		t.Fatal("the previous canceled result must not read as this result")
	}
	if _, ok := tt.Find(m.Retry); ok {
		t.Fatal("the old Retry entry must not stand in for the request that never started")
	}

	if err := tt.Click(gm.TechnicalDetails); err != nil {
		t.Fatalf("open technical details: %v", err)
	}
	tt.Frame()
	if !tt.HasText(issue.detail) {
		t.Fatalf("technical detail not shown after disclosure; texts=%v", tt.Texts())
	}
	for _, leak := range []string{"pw-value", "query-secret", "token=", "127.0.0.1"} {
		if tt.HasText(leak) {
			t.Fatalf("disclosed panel leaked %q; texts=%v", leak, tt.Texts())
		}
	}

	// Fixing the address drops the issue and restores normal feedback: the
	// retained canceled result is visible again, honestly as itself.
	tab.URL = "http://127.0.0.1:1/list"
	tt.Frame()
	if _, ok := tt.Find(gm.NotSent); ok {
		t.Fatal("fixed URL must clear the not-sent panel")
	}
	if _, ok := tt.Find(m.CanceledLabel); !ok {
		t.Fatalf("fixed URL should restore normal response feedback; texts=%v", tt.Texts())
	}
}

// TestGR62RNonParseURLErrorIsNotBlamedOnAddress keeps the SPEC §4.2 rule that
// non-URL failures are never misreported as address problems. A transport
// error from an OAuth token request is also a *url.Error, but its Op is not
// "parse" and it must not focus or blame the request URL.
func TestGR62RNonParseURLErrorIsNotBlamedOnAddress(t *testing.T) {
	tab := &Tab{Method: "GET", URL: "https://api.example.com/ok"}
	transportErr := &url.Error{Op: "Get", URL: "https://idp.example.com/token", Err: errors.New("dial tcp: connection refused")}
	gr62rMarkPreSendFailure(tab, core.NewRedactor(), transportErr)
	issue := gr62rActiveIssue(tab)
	if issue == nil {
		t.Fatal("a failed plan build must still record a not-sent issue")
	}
	if issue.urlErr || issue.port != "" {
		t.Fatalf("transport failure misclassified as a URL problem: %+v", issue)
	}
	if tab.focusURL {
		t.Fatal("a non-URL failure must not focus the address bar")
	}
	if !strings.Contains(issue.detail, "connection refused") {
		t.Fatalf("the sanitized detail should keep the technical cause: %q", issue.detail)
	}
	if strings.Contains(issue.detail, "/token") {
		t.Fatalf("the sanitized detail kept the token endpoint path: %q", issue.detail)
	}
	if !strings.Contains(issue.detail, "https://idp.example.com") {
		t.Fatalf("the sanitized detail should keep the origin only: %q", issue.detail)
	}
}

// TestGR62RNonURLDetailScrubsEmbeddedAddress keeps unregistered URL userinfo
// and query values out of the retained technical detail of a non-URL failure:
// the redactor only replaces registered values, so the detail itself must
// reduce embedded addresses to their origin.
func TestGR62RNonURLDetailScrubsEmbeddedAddress(t *testing.T) {
	tab := &Tab{Method: "GET", URL: "http://127.0.0.1:1/ok"}
	raw := "https://user:pw-value@idp.example.com:8443/reset/usertoken?token=query-secret"
	gr62rMarkPreSendFailure(tab, core.NewRedactor(),
		fmt.Errorf("token request failed: %s", raw))
	issue := gr62rActiveIssue(tab)
	if issue == nil {
		t.Fatal("a failed plan build must record an issue")
	}
	for _, leak := range []string{"pw-value", "usertoken", "query-secret", "token=", "user:", ":8443", "/reset"} {
		if strings.Contains(issue.detail, leak) {
			t.Fatalf("detail leaked %q: %q", leak, issue.detail)
		}
	}
	if !strings.Contains(issue.detail, "token request failed") {
		t.Fatalf("detail lost the failure cause: %q", issue.detail)
	}
	if !strings.Contains(issue.detail, "https://idp.example.com") {
		t.Fatalf("detail should keep only the origin: %q", issue.detail)
	}
	if len(issue.detail) > gr62rMaxIssueDetail {
		t.Fatalf("detail is not bounded: %d bytes", len(issue.detail))
	}
}

func TestGR62RDetailScrubsWholeURLToken(t *testing.T) {
	for _, raw := range []string{
		"https://user:one,two@example.test/path?key=private",
		"https://[::1]:8443/callback?token=one;two",
		"https://example.test/reset?key=(private)",
	} {
		detail := gr62rSafeDetail(fmt.Errorf("request failed: %s", raw), core.NewRedactor())
		for _, part := range []string{"user:", "one", "two", "private", "/callback", "token="} {
			if strings.Contains(detail, part) {
				t.Fatalf("URL fragment %q survived sanitization", part)
			}
		}
	}
}

// TestGR62RPortTokenIsBounded feeds a message with a hostile, oversized port
// token and checks the retained token and the rendered hint stay bounded.
func TestGR62RPortTokenIsBounded(t *testing.T) {
	a, _ := openTestProject(t, "GR62RPortBound")
	tab := &Tab{Method: "GET", URL: "http://127.0.0.1:1/ok", Owner: a.ps}
	long := strings.Repeat("9", 400)
	raw := fmt.Sprintf(`invalid url "http://h:%s/x": parse "http://h:%s/x": invalid port ":%s" after host`, long, long, long)
	gr62rMarkPreSendFailure(tab, core.NewRedactor(), errors.New(raw))
	issue := gr62rActiveIssue(tab)
	if issue == nil || !issue.urlErr {
		t.Fatalf("issue = %+v, want a URL problem", issue)
	}
	if len(issue.port) == 0 || len(issue.port) > gr62rMaxPortToken {
		t.Fatalf("port token not bounded: len=%d %q", len(issue.port), issue.port)
	}
	if issue.detail != "url: invalid port" {
		t.Fatalf("URL issue detail = %q, want the safe parse classification", issue.detail)
	}

	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 900, 600)
	if _, ok := tt.Find(a.gr62rMsg().NotSent); !ok {
		t.Fatalf("bounded issue did not render; texts=%v", tt.Texts())
	}
	if tt.HasText(strings.Repeat("9", gr62rMaxPortToken+1)) {
		t.Fatalf("panel rendered an unbounded port token; texts=%v", tt.Texts())
	}
}

// TestGR62RURLHintSitsUnderAddressBar renders the full workspace and checks
// the localized hint is placed below the URL input, not only in the footer.
func TestGR62RURLHintSitsUnderAddressBar(t *testing.T) {
	a, ps := openTestProject(t, "GR62RHint")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method = "GET"
	tab.URL = "http://user:pw-value@127.0.0.1:abc/list?token=query-secret"
	_, _, red, perr := a.buildTrackedTabPlan(context.Background(), tab)
	if perr == nil {
		t.Fatal("test URL must fail plan validation")
	}
	gr62rMarkPreSendFailure(tab, red, perr)

	tt := ui.NewTester(a.View, 1200, 820)
	tt.Frame()
	urlRect, ok := tt.Find("request URL")
	if !ok {
		t.Fatalf("URL input not found; texts=%v", tt.Texts())
	}
	hint := fmt.Sprintf(a.gr62rMsg().InvalidPortFmt, "abc")
	hintRect, ok := tt.Find(hint)
	if !ok {
		t.Fatalf("URL hint %q not found; texts=%v", hint, tt.Texts())
	}
	if hintRect.Y < urlRect.Y+urlRect.H {
		t.Fatalf("hint is not below the address row: hint=%+v url=%+v", hintRect, urlRect)
	}
	// The hint starts at the request column's left edge, at or before the URL
	// field inside the method+URL group (the earlier match is this row, not the
	// response panel's copy of the same reason).
	if hintRect.X > urlRect.X {
		t.Fatalf("hint should start under the request column: hint=%+v url=%+v", hintRect, urlRect)
	}
}

// --- provenance and stale marker (UX02) -----------------------------------

// TestGR62RResponseProvenanceSurvivesEditAndSave reproduces the UX02 scene:
// a 200 from /list stays labelled with its method, redacted path and time;
// editing the address marks it stale; saving does not start a new send and
// therefore must not clear the marker (Dirty is not the comparison).
func TestGR62RResponseProvenanceSurvivesEditAndSave(t *testing.T) {
	a, ps := openTestProject(t, "GR62RProvenance")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method, tab.URL = "GET", "http://127.0.0.1:9000/list"
	gr62rMarkAttempt(tab, nil, nil, nil)
	tab.Resp = &core.ExecResult{
		Status: 200, Proto: "HTTP/1.1", BodySize: 18,
		Body:   []byte(`{"path":"/list"}`),
		Pretty: "{\n  \"path\": \"/list\"\n}",
	}
	tab.respVersion++
	gr62rMarkShown(tab)

	gm := a.gr62rMsg()
	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 900, 600)
	if !tt.HasText("GET /list") {
		t.Fatalf("provenance line missing method/path; texts=%v", tt.Texts())
	}
	if _, ok := tt.Find(gm.ModifiedResponse); ok {
		t.Fatal("an unchanged request must not be marked stale")
	}

	tab.URL = "http://127.0.0.1:9000/error"
	tt.Frame()
	if _, ok := tt.Find(gm.ModifiedResponse); !ok {
		t.Fatalf("edited request must mark the retained response stale; texts=%v", tt.Texts())
	}
	if !tt.HasText("GET /list") {
		t.Fatal("the provenance must keep naming the send that produced the response")
	}

	tab.Dirty = true
	if err := a.saveTabSynced(tab); err != nil {
		t.Fatalf("save edited request: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(gm.ModifiedResponse); !ok {
		t.Fatal("saving must not clear the stale marker: the saved request differs from what was sent")
	}
}

// TestGR62RSendingKeepsPreviousResponseLabeled reproduces the other UX02
// scene: after a 422, a slow resend shows progress while the retained body is
// explicitly the previous response, and an open event stream never claims it.
func TestGR62RSendingKeepsPreviousResponseLabeled(t *testing.T) {
	a, ps := openTestProject(t, "GR62RSending")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method, tab.URL = "POST", "http://127.0.0.1:9000/error"
	gr62rMarkAttempt(tab, nil, nil, nil)
	tab.Resp = &core.ExecResult{
		Status: 422, Proto: "HTTP/1.1", BodySize: 13,
		Body: []byte(`{"error":"x"}`),
	}
	tab.respVersion++
	gr62rMarkShown(tab)

	// A new send starts: the previous 422 body is retained under the progress.
	tab.Sending = true
	tab.RespErr = ""
	gr62rMarkAttempt(tab, nil, nil, nil)
	gm := a.gr62rMsg()
	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 900, 600)
	if _, ok := tt.Find(gm.PreviousResponse); !ok {
		t.Fatalf("retained body must be tagged as the previous response; texts=%v", tt.Texts())
	}
	if !tt.HasText("POST /error") {
		t.Fatalf("the previous response provenance missing; texts=%v", tt.Texts())
	}
	// The retained body stays in the same response editor (same render path and
	// same State identity), so its content is checked on the editor state.
	if tab.respEditor == nil || tab.respEditor.Buffer.String() != `{"error":"x"}` {
		t.Fatal("the previous body should stay visible in the response editor during the send")
	}

	// An opened event stream is live content: the previous-response tag must
	// disappear so the live events are not mislabelled.
	stream := newTabSSEStream(a, tab, a.win, tab.sendSeq+1)
	stream.opened = true
	tab.sse = stream
	tt.Frame()
	if _, ok := tt.Find(gm.PreviousResponse); ok {
		t.Fatal("an open event stream must not be labelled as the previous response")
	}
	stream.opened = false
	tab.sse = nil
}

// TestGR62RTabsKeepIndependentProvenance checks the per-tab isolation rule: an
// edit or a pre-send issue in one tab never marks another tab's response.
func TestGR62RTabsKeepIndependentProvenance(t *testing.T) {
	_, ps := openTestProject(t, "GR62RTabs")
	tabs := openRequestTabs(t, ps, "Alpha", "Beta")
	alpha, beta := tabs[0], tabs[1]
	for i, tab := range tabs {
		tab.Method = "GET"
		tab.URL = fmt.Sprintf("http://127.0.0.1:9000/%d", i)
		gr62rMarkAttempt(tab, nil, nil, nil)
		tab.Resp = &core.ExecResult{Status: 200, Proto: "HTTP/1.1", Body: []byte("ok"), BodySize: 2}
		tab.respVersion++
		gr62rMarkShown(tab)
	}
	alpha.URL = "http://127.0.0.1:9000/changed"
	if !gr62rChanged(alpha) {
		t.Fatal("the edited tab should be stale")
	}
	if gr62rChanged(beta) {
		t.Fatal("an edit in one tab must not mark another tab stale")
	}

	_, perr := url.Parse("http://127.0.0.1:abc/x")
	gr62rMarkPreSendFailure(beta, core.NewRedactor(), perr)
	if gr62rActiveIssue(alpha) != nil {
		t.Fatal("an issue in one tab must not surface in another tab")
	}
	if gr62rActiveIssue(beta) == nil {
		t.Fatal("the failing tab should carry the issue")
	}
}

// --- expanded response layout (UX09) --------------------------------------

// TestGR62RExpandRestoreKeepsStoredSplit pins the transient layout toggle: the
// editor section collapses, the same response pane expands to at least 20
// readable lines at 1320×860, and neither the stored split preference nor the
// config is rewritten while expanded. Restoring returns the manual split.
func TestGR62RExpandRestoreKeepsStoredSplit(t *testing.T) {
	a, ps := openTestProject(t, "GR62RExpand")
	tab := openRequestTabs(t, ps, "Req")[0]
	tab.Method, tab.URL = "GET", "http://127.0.0.1:9000/list"
	var sb strings.Builder
	sb.WriteString("{\n")
	for i := 0; i < 50; i++ {
		if i > 0 {
			sb.WriteString(",\n")
		}
		sb.WriteString(fmt.Sprintf(`  "item%d": %d`, i, i))
	}
	sb.WriteString("\n}")
	pretty := sb.String()
	tab.Resp = &core.ExecResult{
		Status: 200, Proto: "HTTP/1.1", Body: []byte(pretty), Pretty: pretty,
		BodySize: int64(len(pretty)),
	}
	tab.respVersion++
	tab.RespSection, tab.RespRawIdx = 0, 0
	ps.buildPct, ps.layoutPct = 63, 63
	a.mgr.cfg.setBuildPct(63)

	tt := ui.NewTester(a.View, 1320, 860)
	tt.Frame()
	if _, ok := tt.Find(a.msg().ParamsTab); !ok {
		t.Fatalf("normal layout should show the request section tabs; texts=%v", tt.Texts())
	}

	gm := a.gr62rMsg()
	if err := tt.Click(gm.ExpandResponse); err != nil {
		t.Fatalf("click expand response: %v", err)
	}
	tt.Frame()
	if !gr62rResponseExpanded(tab) {
		t.Fatal("expand toggle did not set the transient expanded state")
	}
	if ps.buildPct != 63 || ps.layoutPct != 63 {
		t.Fatalf("expanded layout rewrote the split preference: buildPct=%v layoutPct=%v", ps.buildPct, ps.layoutPct)
	}
	if got := a.mgr.cfg.buildPct(); got != 63 {
		t.Fatalf("expanded layout persisted the split preference: cfg=%v", got)
	}
	if _, ok := tt.Find(a.msg().ParamsTab); ok {
		t.Fatal("expanded layout should collapse the editor section")
	}
	// 20 readable lines at the response editor's default metrics (13 DIP font,
	// 1.5 line height) is the SPEC layout target at 1320×860.
	body, ok := tt.Find("response body")
	if !ok {
		t.Fatalf("expanded response body not found; texts=%v", tt.Texts())
	}
	const responseLineHeight = 13 * 1.5
	if body.H < 20*responseLineHeight {
		t.Fatalf("expanded response shows %.0f DIP, want at least %.0f for 20 lines", body.H, 20*responseLineHeight)
	}

	if err := tt.Click(gm.RestoreLayout); err != nil {
		t.Fatalf("click restore split: %v", err)
	}
	tt.Frame()
	if gr62rResponseExpanded(tab) {
		t.Fatal("restore toggle did not clear the expanded state")
	}
	if _, ok := tt.Find(a.msg().ParamsTab); !ok {
		t.Fatalf("restored layout should show the request section tabs again; texts=%v", tt.Texts())
	}
	if ps.buildPct != 63 || a.mgr.cfg.buildPct() != 63 {
		t.Fatalf("restore rewrote the stored split: buildPct=%v cfg=%v", ps.buildPct, a.mgr.cfg.buildPct())
	}
}

// --- stage timings label (UX16) -------------------------------------------

// TestGR62RStageTimingsHeaderSeparatesMeasurementFromLimits checks the trace
// card names measured durations in both languages, while the configured limits
// keep their timeout wording.
func TestGR62RStageTimingsHeaderSeparatesMeasurementFromLimits(t *testing.T) {
	if networkMessagesZh.StageTimingsHeader == networkMessagesEn.StageTimingsHeader {
		t.Fatal("Stage timings must be localized")
	}
	if networkMessagesZh.StageTimeoutsHeader == networkMessagesEn.StageTimeoutsHeader {
		t.Fatal("Stage timeouts must stay localized")
	}
	if !strings.Contains(networkMessagesEn.StageTimeoutsHeader, "Timeout") {
		t.Fatalf("the configured-limits header should keep the timeout wording: %q",
			networkMessagesEn.StageTimeoutsHeader)
	}
	if strings.Contains(strings.ToLower(networkMessagesEn.StageTimingsHeader), "timeout") ||
		strings.Contains(networkMessagesZh.StageTimingsHeader, "超时") {
		t.Fatalf("measured durations must not read as timeouts: %q / %q",
			networkMessagesZh.StageTimingsHeader, networkMessagesEn.StageTimingsHeader)
	}

	a, _ := openTestProject(t, "GR62RTimings")
	tab := &Tab{Owner: a.ps, Resp: &core.ExecResult{
		Status: 200, Proto: "HTTP/1.1", Body: []byte("ok"), BodySize: 2,
		Trace: &core.NetworkTrace{},
	}}
	tab.RespSection = 3
	tt := ui.NewTester(func(c *ui.Context) { a.responseView(c, c.Theme(), tab) }, 900, 600)
	nm := a.networkMsg()
	if _, ok := tt.Find(nm.StageTimingsHeader); !ok {
		t.Fatalf("network detail missing %q; texts=%v", nm.StageTimingsHeader, tt.Texts())
	}
	if tt.HasText(nm.StageTimeoutsHeader) {
		t.Fatal("the measured stage card must not reuse the configured-timeout header")
	}
}
