package core

import (
	"strings"
	"testing"
)

func TestGR62QWireURLPreviewMirrorsSenderEncoding(t *testing.T) {
	raw := "https://api.example.com/list?b=2&a=1&q=hello%20world"
	query := []KV{{Name: "c", Value: "3"}}
	got := GR62QWireURLPreview(raw, query, nil, nil)
	want := "https://api.example.com/list?a=1&b=2&c=3&q=hello+world"
	if got != want {
		t.Fatalf("wire preview = %q, want %q", got, want)
	}
	// No explicit rows: Execute never touches RawQuery, so the URL is kept.
	if got := GR62QWireURLPreview(raw, nil, nil, nil); got != raw {
		t.Fatalf("preview without explicit rows = %q, want the raw URL", got)
	}
	// Only disabled rows: also untouched.
	disabled := []KV{{Name: "c", Value: "3", Enabled: BoolPtr(false)}}
	if got := GR62QWireURLPreview(raw, disabled, nil, nil); got != raw {
		t.Fatalf("preview with disabled rows = %q, want the raw URL", got)
	}
}

func TestGR62QWireURLPreviewResolvesAndMasks(t *testing.T) {
	raw := "{{base}}/items?page=2"
	vars := map[string]string{"base": "https://api.example.com"}
	secrets := MapSecrets{"token": "TOP_SECRET_GR62Q"}
	query := []KV{{Name: "key", Value: "{{secret.token}}"}}
	got := GR62QWireURLPreview(raw, query, vars, secrets)
	if strings.Contains(got, "TOP_SECRET_GR62Q") {
		t.Fatalf("secret leaked into the wire preview: %q", got)
	}
	want := "https://api.example.com/items?key=%28secret%29&page=2"
	if got != want {
		t.Fatalf("masked wire preview = %q, want %q", got, want)
	}
}

func TestGR62QQueryTokenRoundTripPreservesTemplates(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"hello%20world", "hello world"},
		{"a%26b%3Dc", "a&b=c"},
		{"{{user.name}}", "{{user.name}}"},
		{"x+%2By", "x +y"},
	}
	for _, c := range cases {
		got, err := GR62QUnescapeQueryToken(c.raw)
		if err != nil {
			t.Fatalf("unescape %q: %v", c.raw, err)
		}
		if got != c.want {
			t.Fatalf("unescape %q = %q, want %q", c.raw, got, c.want)
		}
	}
	for _, s := range []string{"hello world", "a&b=c", "{{user.name}}", "x +y"} {
		encoded := GR62QEncodeQueryToken(s)
		decoded, err := GR62QUnescapeQueryToken(encoded)
		if err != nil {
			t.Fatalf("round trip %q: %v", s, err)
		}
		if decoded != s {
			t.Fatalf("round trip %q = %q (encoded %q)", s, decoded, encoded)
		}
	}
	if _, err := GR62QUnescapeQueryToken("bad%ZZ"); err == nil {
		t.Fatal("invalid percent escape must be reported")
	}
}
