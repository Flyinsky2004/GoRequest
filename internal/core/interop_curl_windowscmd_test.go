package core

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// GR60-C fixture: the redacted Chrome "Copy as cURL (cmd)" sample from the task
// brief. Every continued line ends with a space plus a bare caret, so the LF,
// CRLF and newline-folded variants are all derived from this single constant.
const gr60WindowsCmdFixture = `curl --url ^"https://example.invalid/api/collect?a=1^&b=2^" ^
  -H ^"accept: */*^" ^
  -H ^"accept-language: en-US,en;q=0.9,zh-CN;q=0.8^" ^
  -H ^"content-type: application/json^" ^
  -b ^"example_session=demo-only^" ^
  -H ^"sec-ch-ua: ^\^"Chromium^\^";v=^\^"158^\^", ^\^"Not.A/Brand^\^";v=^\^"24^\^"^" ^
  -H ^"sec-ch-ua-platform: ^\^"Windows^\^"^" ^
  -H ^"user-agent: Mozilla/5.0 ^(Windows NT 10.0; Win64; x64^) Chrome/158.0^" ^
  -H ^"x-csrf-token: demo-only^" ^
  --data-raw ^"^{^\^"type^\^":^\^"page_engagement^\^",^\^"visitor_id^\^":^\^"demo^\^",^\^"visible_ms^\^":1328,^\^"scroll_depth^\^":100^}^"`

// gr60WindowsCmdFixtureTokens is the exact token stream both decoders must
// produce before flag parsing.
var gr60WindowsCmdFixtureTokens = []string{
	"curl",
	"--url",
	"https://example.invalid/api/collect?a=1&b=2",
	"-H",
	"accept: */*",
	"-H",
	"accept-language: en-US,en;q=0.9,zh-CN;q=0.8",
	"-H",
	"content-type: application/json",
	"-b",
	"example_session=demo-only",
	"-H",
	`sec-ch-ua: "Chromium";v="158", "Not.A/Brand";v="24"`,
	"-H",
	`sec-ch-ua-platform: "Windows"`,
	"-H",
	"user-agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/158.0",
	"-H",
	"x-csrf-token: demo-only",
	"--data-raw",
	`{"type":"page_engagement","visitor_id":"demo","visible_ms":1328,"scroll_depth":100}`,
}

func gr60HeaderValue(req *Request, name string) (string, bool) {
	if req == nil || req.HTTP == nil {
		return "", false
	}
	for _, h := range req.HTTP.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value, true
		}
	}
	return "", false
}

// TestGR60WindowsCmdChromeFixtureTokens covers the exact token sequence for
// the Chrome cmd sample as LF, CRLF, and a single-line paste where the paste
// control folded every continuation line into spaces.
func TestGR60WindowsCmdChromeFixtureTokens(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"LF multiline", gr60WindowsCmdFixture},
		{"CRLF multiline", strings.ReplaceAll(gr60WindowsCmdFixture, "\n", "\r\n")},
		{"folded single line", strings.ReplaceAll(gr60WindowsCmdFixture, "^\n", "^ ")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens, losses, blocked, err := tokenizeCURL(tc.raw)
			if err != nil {
				t.Fatalf("tokenizeCURL: %v", err)
			}
			if blocked {
				t.Fatalf("fixture must not be blocked, losses=%+v", losses)
			}
			if len(losses) != 0 {
				t.Fatalf("fixture must not produce lexer losses, got %+v", losses)
			}
			if !slices.Equal(tokens, gr60WindowsCmdFixtureTokens) {
				t.Fatalf("token mismatch:\n got %q\nwant %q", tokens, gr60WindowsCmdFixtureTokens)
			}
		})
	}
}

// TestGR60WindowsCmdLexerTable covers cmd escapes that are not exercised by
// the full fixture plus POSIX inputs that must keep the old decoding.
func TestGR60WindowsCmdLexerTable(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantTokens  []string
		wantBlocked bool
		wantLoss    string
		wantErr     string
		noLeak      string
	}{
		{
			name:       "literal caret via double caret",
			raw:        `curl ^"https://example.invalid/a^^b^"`,
			wantTokens: []string{"curl", "https://example.invalid/a^b"},
		},
		{
			name:       "header with internal quotes and braces",
			raw:        `curl ^"https://example.invalid/q^" -H ^"x-json: ^{^\^"k^\^":^\^"v^\^"^}^"`,
			wantTokens: []string{"curl", "https://example.invalid/q", "-H", `x-json: {"k":"v"}`},
		},
		{
			name:       "parentheses and spaces stay data",
			raw:        `curl ^"https://example.invalid/u^" -H ^"ua: a ^(b c^) d^"`,
			wantTokens: []string{"curl", "https://example.invalid/u", "-H", "ua: a (b c) d"},
		},
		{
			name:       "empty argument",
			raw:        `curl ^"https://example.invalid/e^" -H ^"x: y^" -d ^"^"`,
			wantTokens: []string{"curl", "https://example.invalid/e", "-H", "x: y", "-d", ""},
		},
		{
			name:       "long option with equals and quoted value",
			raw:        `curl --url=^"https://example.invalid/eq^"`,
			wantTokens: []string{"curl", "--url=https://example.invalid/eq"},
		},
		{
			name:       "curl.exe command",
			raw:        `curl.exe ^"https://example.invalid/win^"`,
			wantTokens: []string{"curl.exe", "https://example.invalid/win"},
		},
		{
			name:       "percent stays literal",
			raw:        `curl ^"https://example.invalid/%41^"`,
			wantTokens: []string{"curl", "https://example.invalid/%41"},
		},
		{
			name:       "single quote and semicolon are data in cmd",
			raw:        `curl ^"https://example.invalid/s^" -H ^"x: it's; ok^"`,
			wantTokens: []string{"curl", "https://example.invalid/s", "-H", "x: it's; ok"},
		},
		{
			name:       "single ampersand inside quotes stays data",
			raw:        `curl ^"https://example.invalid/a?x=1&y=2^"`,
			wantTokens: []string{"curl", "https://example.invalid/a?x=1&y=2"},
		},
		{
			name:        "double ampersand inside quotes blocked",
			raw:         `curl ^"https://example.invalid/a?x=1&&y=2^"`,
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
		},
		{
			name:        "unquoted semicolon blocked",
			raw:         `curl ^"https://example.invalid/a^" ; calc`,
			wantTokens:  []string{"curl", "https://example.invalid/a"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "calc",
		},
		{
			name:       "native double quote semicolon stays data",
			raw:        `curl ^"https://example.invalid/n^" -H "x: a; b"`,
			wantTokens: []string{"curl", "https://example.invalid/n", "-H", "x: a; b"},
		},
		{
			name:        "native double quote backtick substitution blocked",
			raw:         "curl ^\"https://example.invalid/m^\" -H \"x: `id`\"",
			wantTokens:  []string{"curl", "https://example.invalid/m", "-H", "x: `id`"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "id",
		},
		{
			name:        "native double quote dollar substitution blocked",
			raw:         `curl ^"https://example.invalid/m^" -d "$(id)"`,
			wantTokens:  []string{"curl", "https://example.invalid/m", "-d", "$(id)"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "id",
		},
		{
			name:        "uncontinued line break starts another command",
			raw:         "curl ^\"https://example.invalid/a^\"\ncalc",
			wantTokens:  []string{"curl", "https://example.invalid/a"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "calc",
		},
		{
			name:        "CRLF uncontinued line break starts another command",
			raw:         "curl ^\"https://example.invalid/a^\"\r\ncalc",
			wantTokens:  []string{"curl", "https://example.invalid/a"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "calc",
		},
		{
			name:       "trailing line break is allowed",
			raw:        "curl ^\"https://example.invalid/a^\"\n  ",
			wantTokens: []string{"curl", "https://example.invalid/a"},
		},
		{
			name:       "folded continuation marker between arguments",
			raw:        `curl ^"https://example.invalid/f^" ^   -H ^"x: y^"`,
			wantTokens: []string{"curl", "https://example.invalid/f", "-H", "x: y"},
		},
		{
			name:       "line continuation alone marks cmd",
			raw:        "curl https://example.invalid/c ^\n  --compressed",
			wantTokens: []string{"curl", "https://example.invalid/c", "--compressed"},
		},
		{
			name:       "CRLF continuation alone marks cmd",
			raw:        "curl https://example.invalid/c ^\r\n  --compressed",
			wantTokens: []string{"curl", "https://example.invalid/c", "--compressed"},
		},
		{
			name:       "POSIX single quotes keep caret quotes as data",
			raw:        `curl 'https://example.invalid/a?x=1&y=2' -H 'x-regex: ^"foo^"'`,
			wantTokens: []string{"curl", "https://example.invalid/a?x=1&y=2", "-H", `x-regex: ^"foo^"`},
		},
		{
			name:       "POSIX double quote ending in caret",
			raw:        `curl "https://example.invalid/a^"`,
			wantTokens: []string{"curl", "https://example.invalid/a^"},
		},
		{
			name:       "POSIX backslash continuation",
			raw:        "curl https://example.invalid/b \\\n  -H \"x: y\"",
			wantTokens: []string{"curl", "https://example.invalid/b", "-H", "x: y"},
		},
		{
			name:       "POSIX ANSI-C quoting",
			raw:        "curl $'https://example.invalid/a\\tb'",
			wantTokens: []string{"curl", "https://example.invalid/a\tb"},
		},
		{
			name:       "POSIX URL literal caret",
			raw:        `curl https://example.invalid/a^b`,
			wantTokens: []string{"curl", "https://example.invalid/a^b"},
		},
		{
			name:       "POSIX plain command unchanged",
			raw:        `curl -X POST "https://example.invalid/n" -H "accept: */*"`,
			wantTokens: []string{"curl", "-X", "POST", "https://example.invalid/n", "-H", "accept: */*"},
		},
		{
			name:        "unescaped ampersand blocked",
			raw:         `curl ^"https://example.invalid/a^" & calc`,
			wantTokens:  []string{"curl", "https://example.invalid/a"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "calc",
		},
		{
			name:        "unescaped pipe blocked",
			raw:         `curl ^"https://example.invalid/p^" | more`,
			wantTokens:  []string{"curl", "https://example.invalid/p"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "more",
		},
		{
			name:        "unescaped redirection blocked",
			raw:         `curl ^"https://example.invalid/r^" > out.txt`,
			wantTokens:  []string{"curl", "https://example.invalid/r"},
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "out.txt",
		},
		{
			name:        "backtick substitution blocked",
			raw:         "curl ^\"https://example.invalid/b^\" -H ^\"x: `id`^\"",
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "id",
		},
		{
			name:        "dollar substitution blocked",
			raw:         `curl ^"https://example.invalid/d^" -d ^"$(id)^"`,
			wantBlocked: true,
			wantLoss:    "curl-shell-construct-blocked",
			noLeak:      "id",
		},
		{
			name:    "unterminated cmd quote",
			raw:     `curl ^"https://example.invalid/open`,
			wantErr: "unterminated quote",
		},
		{
			name:    "dangling cmd escape",
			raw:     `curl ^"https://example.invalid/a^" ^`,
			wantErr: "dangling cmd escape",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens, losses, blocked, err := tokenizeCURL(tc.raw)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v (tokens=%q blocked=%v)", tc.wantErr, err, tokens, blocked)
				}
				if !blocked {
					t.Fatalf("error paths must report blocked=true")
				}
				if err != nil && tc.noLeak != "" && strings.Contains(err.Error(), tc.noLeak) {
					t.Fatalf("error leaked input content %q: %v", tc.noLeak, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if blocked != tc.wantBlocked {
				t.Fatalf("blocked=%v, want %v (losses=%+v)", blocked, tc.wantBlocked, losses)
			}
			if tc.wantTokens != nil && !slices.Equal(tokens, tc.wantTokens) {
				t.Fatalf("tokens mismatch:\n got %q\nwant %q", tokens, tc.wantTokens)
			}
			if tc.wantLoss != "" {
				found := false
				for _, l := range losses {
					if l.Code == tc.wantLoss {
						found = true
					}
					if tc.noLeak != "" && strings.Contains(l.Message, tc.noLeak) {
						t.Fatalf("loss message leaked input content %q: %+v", tc.noLeak, l)
					}
				}
				if !found {
					t.Fatalf("expected loss code %q, got %+v", tc.wantLoss, losses)
				}
			}
		})
	}
}

// TestGR60WindowsCmdDetection pins the cmd markers so ordinary POSIX data
// cannot switch decoders.
func TestGR60WindowsCmdDetection(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"fixture LF", gr60WindowsCmdFixture, true},
		{"fixture CRLF", strings.ReplaceAll(gr60WindowsCmdFixture, "\n", "\r\n"), true},
		{"fixture folded", strings.ReplaceAll(gr60WindowsCmdFixture, "^\n", "^ "), true},
		{"quoted arg", `curl ^"https://example.invalid/x^"`, true},
		{"equals option value", `curl --url=^"https://example.invalid/x^"`, true},
		{"line continuation", "curl https://example.invalid/c ^\n  --compressed", true},
		{"CRLF line continuation", "curl https://example.invalid/c ^\r\n  --compressed", true},
		{"POSIX single quoted caret quote", `curl 'https://example.invalid/a?x=1&y=2' -H 'x-regex: ^"foo^"'`, false},
		{"POSIX double quote ending in caret", `curl "https://example.invalid/a^"`, false},
		{"POSIX URL literal caret", `curl https://example.invalid/a^b`, false},
		{"POSIX backslash continuation", "curl https://example.invalid/b \\\n  -H \"x: y\"", false},
		{"plain command", `curl -X POST https://example.invalid/n -H 'accept: */*'`, false},
		{"caret quote inside comment", "# curl ^\"ignored\"\ncurl https://example.invalid/plain", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := looksLikeWindowsCmdCURL(tc.raw); got != tc.want {
				t.Fatalf("looksLikeWindowsCmdCURL=%v, want %v for %q", got, tc.want, tc.raw)
			}
		})
	}
}

// TestGR60WindowsCmdChromeParse checks the structured request recovered from
// the Chrome cmd sample: URL and its two query items, headers with internal
// quotes and parentheses, cookie into the existing secret slot, and a JSON
// body that keeps string vs number types.
func TestGR60WindowsCmdChromeParse(t *testing.T) {
	parsed, err := ParseCURLCommand(gr60WindowsCmdFixture, ImportOptions{})
	if err != nil {
		t.Fatalf("ParseCURLCommand: %v", err)
	}
	if parsed.Blocked {
		t.Fatalf("fixture must not be blocked, losses=%+v", parsed.Losses)
	}
	req := parsed.Request
	if req == nil || req.HTTP == nil {
		t.Fatalf("missing HTTP request")
	}
	if req.HTTP.Method != "POST" {
		t.Fatalf("method=%q, want POST", req.HTTP.Method)
	}
	if req.HTTP.URL != "https://example.invalid/api/collect" {
		t.Fatalf("url=%q", req.HTTP.URL)
	}
	if len(req.HTTP.Query) != 2 ||
		req.HTTP.Query[0].Name != "a" || req.HTTP.Query[0].Value != "1" ||
		req.HTTP.Query[1].Name != "b" || req.HTTP.Query[1].Value != "2" {
		t.Fatalf("query=%+v, want a=1 and b=2", req.HTTP.Query)
	}

	wantHeaders := map[string]string{
		"accept":             "*/*",
		"accept-language":    "en-US,en;q=0.9,zh-CN;q=0.8",
		"content-type":       "application/json",
		"Cookie":             "{{secret.cookie_header}}",
		"sec-ch-ua":          `"Chromium";v="158", "Not.A/Brand";v="24"`,
		"sec-ch-ua-platform": `"Windows"`,
		"user-agent":         "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/158.0",
		"x-csrf-token":       "{{secret.x_csrf_token}}",
	}
	if len(req.HTTP.Headers) != len(wantHeaders) {
		t.Fatalf("header count=%d, want %d: %+v", len(req.HTTP.Headers), len(wantHeaders), req.HTTP.Headers)
	}
	for name, want := range wantHeaders {
		got, ok := gr60HeaderValue(req, name)
		if !ok || got != want {
			t.Fatalf("header %q = %q (present=%v), want %q", name, got, ok, want)
		}
	}

	if !slices.Contains(parsed.SecretBindings, "cookie_header") || !slices.Contains(parsed.SecretBindings, "x_csrf_token") {
		t.Fatalf("secret bindings=%v, want cookie_header and x_csrf_token", parsed.SecretBindings)
	}
	foundCookieLoss := false
	for _, l := range parsed.Losses {
		if l.Code == "curl-cookie-scrubbed" {
			foundCookieLoss = true
		}
		for _, needle := range []string{"demo-only", "example_session"} {
			if strings.Contains(l.Message, needle) {
				t.Fatalf("loss message leaked secret %q: %+v", needle, l)
			}
		}
	}
	if !foundCookieLoss {
		t.Fatalf("expected curl-cookie-scrubbed loss, got %+v", parsed.Losses)
	}

	tb, err := InspectBody(req.HTTP.Body)
	if err != nil {
		t.Fatalf("InspectBody: %v", err)
	}
	if tb.Kind != BodyJSON {
		t.Fatalf("body kind=%q, want %q", tb.Kind, BodyJSON)
	}
	var payload map[string]any
	if err := tb.JSONNode.Decode(&payload); err != nil {
		t.Fatalf("decode JSON body: %v", err)
	}
	if got, ok := payload["type"].(string); !ok || got != "page_engagement" {
		t.Fatalf("type=%v, want string page_engagement", payload["type"])
	}
	if got, ok := payload["visitor_id"].(string); !ok || got != "demo" {
		t.Fatalf("visitor_id=%v, want string demo", payload["visitor_id"])
	}
	if got, ok := payload["visible_ms"].(int); !ok || got != 1328 {
		t.Fatalf("visible_ms=%v (%T), want int 1328", payload["visible_ms"], payload["visible_ms"])
	}
	if got, ok := payload["scroll_depth"].(int); !ok || got != 100 {
		t.Fatalf("scroll_depth=%v (%T), want int 100", payload["scroll_depth"], payload["scroll_depth"])
	}
}

// TestGR60WindowsCmdStageImport exercises the desktop staging entry: the
// preview applies, the on-disk request keeps secret references instead of the
// pasted values, and the environment declares the secret slots.
func TestGR60WindowsCmdStageImport(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR60 CMD")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	plan, err := StageCURLImport(p, gr60WindowsCmdFixture, ImportOptions{
		TargetFolderRel:    "collected",
		DefaultRequestName: "GR60 CMD Collect",
	})
	if err != nil {
		t.Fatalf("StageCURLImport: %v", err)
	}
	prev := plan.Preview()
	if !prev.CanApply {
		t.Fatalf("preview not applicable: conflicts=%v losses=%+v", prev.Conflicts, prev.Losses)
	}
	if len(prev.Changes) == 0 {
		t.Fatalf("expected staged changes")
	}
	if _, err := plan.Apply(); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	ids := plan.ImportedRequestIDs()
	if len(ids) != 1 {
		t.Fatalf("imported ids=%v", ids)
	}
	entry := p.Requests[ids[0]]
	if entry == nil || entry.Request == nil || entry.Request.HTTP == nil {
		t.Fatalf("request %q missing after Apply", ids[0])
	}
	if entry.Request.HTTP.Method != "POST" || entry.Request.HTTP.URL != "https://example.invalid/api/collect" {
		t.Fatalf("stored method/url=%s %s", entry.Request.HTTP.Method, entry.Request.HTTP.URL)
	}

	rawDisk, _, err := p.Store.Read(entry.RelPath)
	if err != nil {
		t.Fatalf("read applied request: %v", err)
	}
	disk := string(rawDisk)
	for _, needle := range []string{"demo-only", "example_session"} {
		if strings.Contains(disk, needle) {
			t.Fatalf("plaintext secret %q written to request YAML:\n%s", needle, disk)
		}
	}
	for _, want := range []string{"{{secret.cookie_header}}", "{{secret.x_csrf_token}}", "page_engagement"} {
		if !strings.Contains(disk, want) {
			t.Fatalf("request YAML missing %q:\n%s", want, disk)
		}
	}

	env := p.Environments["dev"]
	if env == nil {
		t.Fatalf("expected dev environment with staged secret slots")
	}
	for _, slot := range []string{"cookie_header", "x_csrf_token"} {
		if !slices.Contains(env.Secrets, slot) {
			t.Fatalf("environment %+v missing secret slot %q", env.Secrets, slot)
		}
	}
}

// TestGR60WindowsCmdStageImportBlocked keeps the single-command limit on the
// cmd path: chained commands preview as non-applicable and cannot apply.
func TestGR60WindowsCmdStageImportBlocked(t *testing.T) {
	p, err := NewProject(t.TempDir(), "GR60 CMD Blocked")
	if err != nil {
		t.Fatalf("NewProject: %v", err)
	}
	plan, err := StageCURLImport(p, `curl ^"https://example.invalid/a^" & calc`, ImportOptions{})
	if err != nil {
		t.Fatalf("StageCURLImport: %v", err)
	}
	prev := plan.Preview()
	if prev.CanApply {
		t.Fatalf("chained cmd must not be applicable: %+v", prev)
	}
	foundBlocked := false
	for _, l := range prev.Losses {
		if l.Code == "curl-shell-construct-blocked" {
			foundBlocked = true
		}
		if strings.Contains(l.Message, "calc") {
			t.Fatalf("loss message leaked command content: %+v", l)
		}
	}
	if !foundBlocked {
		t.Fatalf("expected blocked loss, got %+v", prev.Losses)
	}
	if _, err := plan.Apply(); !errors.Is(err, ErrImportBlocked) {
		t.Fatalf("Apply error=%v, want ErrImportBlocked", err)
	}
	if len(p.Requests) != 0 {
		t.Fatalf("blocked import created requests: %v", p.Order)
	}
}

// TestGR60WindowsCmdAutoDetectFormat checks the auto-import entry recognizes
// the cmd sample and curl.exe without parsing it as another format.
func TestGR60WindowsCmdAutoDetectFormat(t *testing.T) {
	cases := []string{
		gr60WindowsCmdFixture,
		strings.ReplaceAll(gr60WindowsCmdFixture, "^\n", "^ "),
		`curl.exe ^"https://example.invalid/win^"`,
	}
	for _, raw := range cases {
		format, version, err := DetectInteropFormat([]byte(raw), "clipboard.txt")
		if err != nil {
			t.Fatalf("DetectInteropFormat(%q): %v", raw, err)
		}
		if format != FormatCURL || version != "cli" {
			t.Fatalf("DetectInteropFormat=%q/%q, want %q/cli for %q", format, version, FormatCURL, raw)
		}
	}
}
