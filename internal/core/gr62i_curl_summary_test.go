package core

import (
	"fmt"
	"strings"
	"testing"
)

// GR62-I: the staged cURL summary must expose query, headers and body shape
// while keeping every raw credential and payload value out of the preview.
func TestGR62ICURLSummaryShowsSafeFacts(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR62I Summary")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	raw := `curl -X POST 'https://alice:pa55w0rd_gr62@api.example.com/v1/orders?source=ios&tag=a&tag=b&token=prefix{{secret.token}}suffix&api_key={{secret.api_key}}' ` +
		`-H 'Authorization: Bearer tok_gr62_secret' ` +
		`-H 'Content-Type: application/json' ` +
		`-H 'Cookie: sid=abc' ` +
		`-H 'X-Trace: trace_gr62_value' ` +
		`-d '{"名称":"中文订单","数量":2,"备注":"敏感内容值"}'`

	plan, err := StageCURLImport(p, raw, ImportOptions{})
	if err != nil {
		t.Fatalf("StageCURLImport: %v", err)
	}
	sum, ok := plan.CURLSummary()
	if !ok {
		t.Fatal("cURL plan must expose a summary")
	}
	if sum.Method != "POST" {
		t.Fatalf("method = %q", sum.Method)
	}
	if want := "https://api.example.com/v1/orders"; sum.URL != want {
		t.Fatalf("summary URL = %q, want %q (userinfo and query must be dropped)", sum.URL, want)
	}
	var query []string
	for _, q := range sum.Query {
		query = append(query, q.Name+"="+q.Value)
	}
	joinedQuery := strings.Join(query, "&")
	if !strings.Contains(joinedQuery, "source=ios") {
		t.Fatalf("safe query must stay readable, got %q", joinedQuery)
	}
	if !strings.Contains(joinedQuery, "token=***") {
		t.Fatalf("mixed secret reference must be masked as a whole, got %q", joinedQuery)
	}
	if !strings.Contains(joinedQuery, "api_key={{secret.api_key}}") {
		t.Fatalf("a complete secret reference should stay readable, got %q", joinedQuery)
	}
	for _, leaked := range []string{"prefix{{secret", "suffix", "token}}"} {
		if strings.Contains(joinedQuery, leaked) {
			t.Fatalf("mixed query value leaked %q: %q", leaked, joinedQuery)
		}
	}
	if len(sum.Headers) == 0 {
		t.Fatal("expected header summary")
	}
	var headers []string
	for _, h := range sum.Headers {
		headers = append(headers, h.Name+": "+h.Value)
	}
	joinedHeaders := strings.Join(headers, "; ")
	if !strings.Contains(joinedHeaders, "Content-Type") {
		t.Fatalf("header names must stay visible, got %q", joinedHeaders)
	}
	// Staging replaces the raw Cookie value with a secret reference, so the
	// summary has no cookie name left to keep: it must mask the whole value.
	var cookieItem *CURLSummaryItem
	for i := range sum.Headers {
		if strings.EqualFold(sum.Headers[i].Name, "Cookie") {
			cookieItem = &sum.Headers[i]
			break
		}
	}
	if cookieItem == nil {
		t.Fatalf("cookie header missing from %q", joinedHeaders)
	}
	if !cookieItem.Masked || cookieItem.Value != "***" {
		t.Fatalf("cookie header must be masked as a whole, got %+v", *cookieItem)
	}
	if strings.Contains(joinedHeaders, "sid") {
		t.Fatalf("cookie name leaked into headers: %q", joinedHeaders)
	}
	if !strings.Contains(joinedHeaders, "X-Trace: ***") {
		t.Fatalf("unknown header value must be masked, got %q", joinedHeaders)
	}
	if sum.Body.Kind != BodyJSON {
		t.Fatalf("body kind = %q, want json", sum.Body.Kind)
	}
	if sum.Body.ByteLen <= 0 {
		t.Fatal("JSON body must report a byte length")
	}
	fieldSet := strings.Join(sum.Body.Fields, ",")
	for _, want := range []string{"名称", "数量", "备注"} {
		if !strings.Contains(fieldSet, want) {
			t.Fatalf("JSON field %q missing from %v", want, sum.Body.Fields)
		}
	}

	all := fmt.Sprintf("%+v", sum)
	for _, secret := range []string{
		"pa55w0rd_gr62", "prefix", "suffix", "tok_gr62_secret", "sid=abc",
		"trace_gr62_value", "中文订单", "敏感内容值",
	} {
		if strings.Contains(all, secret) {
			t.Fatalf("summary leaked %q: %+v", secret, sum)
		}
	}
}

// GR62-I: oversized inputs stay bounded, with counts instead of unbounded rows.
func TestGR62ICURLSummaryBoundsLongInput(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR62I Bounds")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	var query strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&query, "&q%d=%s", i, strings.Repeat("x", 120))
	}
	raw := "curl 'https://api.example.com/long?" + strings.TrimPrefix(query.String(), "&") + "' -H 'User-Agent: " + strings.Repeat("y", 300) + "'"
	plan, err := StageCURLImport(p, raw, ImportOptions{})
	if err != nil {
		t.Fatalf("StageCURLImport: %v", err)
	}
	sum, ok := plan.CURLSummary()
	if !ok {
		t.Fatal("expected summary")
	}
	if len(sum.Query) != gr62iSummaryMaxQuery || sum.OmittedQuery != 20-gr62iSummaryMaxQuery {
		t.Fatalf("query bounds = %d rows, %d omitted", len(sum.Query), sum.OmittedQuery)
	}
	for _, q := range sum.Query {
		if n := len([]rune(q.Value)); n > gr62iSummaryMaxRunes+1 {
			t.Fatalf("query value not clamped: %d runes", n)
		}
	}
	if len(sum.Headers) != 1 {
		t.Fatalf("headers = %v", sum.Headers)
	}
	if n := len([]rune(sum.Headers[0].Value)); n > gr62iSummaryMaxRunes+1 {
		t.Fatalf("header value not clamped: %d runes", n)
	}
}

// GR62-I: binary bodies, nested JSON and the Windows cmd quoting style all
// produce the same bounded, redacted summary without host paths or values.
func TestGR62ICURLSummaryBinaryCmdAndNestedJSON(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR62I Variants")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}

	binPlan, err := StageCURLImport(p, `curl -X POST 'https://api.example.com/upload' --data-binary '@/Users/secret-owner/report.bin'`, ImportOptions{})
	if err != nil {
		t.Fatalf("binary StageCURLImport: %v", err)
	}
	binSum, ok := binPlan.CURLSummary()
	if !ok {
		t.Fatal("binary plan must expose a summary")
	}
	if binSum.Body.Kind != BodyBinary {
		t.Fatalf("binary body kind = %q", binSum.Body.Kind)
	}
	if binSum.Body.LocalSlot != "report" {
		t.Fatalf("binary local slot = %q, want report", binSum.Body.LocalSlot)
	}
	binText := fmt.Sprintf("%+v", binSum)
	if strings.Contains(binText, "/Users/") || strings.Contains(binText, "secret-owner") {
		t.Fatalf("binary summary leaked a host path: %q", binText)
	}

	// Chrome "Copy as cURL (cmd)" output: carets at line ends and escaped quotes.
	cmd := `curl.exe -X POST ^"https://api.example.com/v1/items?source=ios^" ^
  -H ^"Content-Type: application/json^" ^
  -d ^"^{^\^"名称^\^":^\^"苹果^\^",^\^"嵌套^\^":^{^\^"sku^\^":^\^"A1^\^"}^}^"`
	cmdPlan, err := StageCURLImport(p, cmd, ImportOptions{})
	if err != nil {
		t.Fatalf("cmd StageCURLImport: %v", err)
	}
	cmdSum, ok := cmdPlan.CURLSummary()
	if !ok {
		t.Fatal("cmd plan must expose a summary")
	}
	if cmdSum.Method != "POST" {
		t.Fatalf("cmd method = %q", cmdSum.Method)
	}
	var cmdQuery []string
	for _, q := range cmdSum.Query {
		cmdQuery = append(cmdQuery, q.Name+"="+q.Value)
	}
	if !strings.Contains(strings.Join(cmdQuery, "&"), "source=ios") {
		t.Fatalf("cmd query = %v", cmdQuery)
	}
	if cmdSum.Body.Kind != BodyJSON {
		t.Fatalf("cmd body kind = %q", cmdSum.Body.Kind)
	}
	fields := strings.Join(cmdSum.Body.Fields, ",")
	for _, want := range []string{"名称", "嵌套"} {
		if !strings.Contains(fields, want) {
			t.Fatalf("nested JSON field %q missing from %v", want, cmdSum.Body.Fields)
		}
	}
	cmdText := fmt.Sprintf("%+v", cmdSum)
	for _, leaked := range []string{"苹果", "A1"} {
		if strings.Contains(cmdText, leaked) {
			t.Fatalf("cmd summary leaked body value %q: %+v", leaked, cmdSum)
		}
	}
}

// GR62-I: only cURL plans carry the summary, and callers always receive a copy.
func TestGR62ICURLSummaryOnlyForCURLAndCopied(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR62I Copy")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	postman := []byte(`{"info":{"name":"x","schema":"https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},"item":[]}`)
	plan, err := StageAutoImport(p, postman, "x.postman_collection.json", ImportOptions{})
	if err != nil {
		t.Fatalf("StageAutoImport: %v", err)
	}
	if _, ok := plan.CURLSummary(); ok {
		t.Fatal("Postman plans must not expose a cURL summary")
	}
	if _, ok := (*ImportPlan)(nil).CURLSummary(); ok {
		t.Fatal("nil plan must not expose a summary")
	}

	curlPlan, err := StageCURLImport(p, "curl 'https://api.example.com/orders?source=ios'", ImportOptions{})
	if err != nil {
		t.Fatalf("StageCURLImport: %v", err)
	}
	first, ok := curlPlan.CURLSummary()
	if !ok || len(first.Query) != 1 {
		t.Fatalf("unexpected first summary: %+v ok=%v", first, ok)
	}
	first.Query[0].Value = "mutated"
	second, _ := curlPlan.CURLSummary()
	if second.Query[0].Value == "mutated" {
		t.Fatal("CURLSummary must return a copy")
	}
}
