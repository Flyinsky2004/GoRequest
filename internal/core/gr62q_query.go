package core

import (
	"net/url"
	"strings"
)

// GR62QEncodeQueryToken percent-encodes one literal query key or value exactly
// once, leaving {{template}} placeholders readable. It reuses the same encoder
// the explicit query rows go through, so a row edited in the URL keeps the
// encoding rules of the rest of the request pipeline.
func GR62QEncodeQueryToken(s string) string { return queryEscapePreservingTemplates(s) }

// GR62QUnescapeQueryToken decodes one raw query key or value once (including
// '+' as a space) while preserving {{template}} expressions verbatim. A bad
// percent escape is returned as an error with the raw token left untouched, so
// a caller can keep the item visible and let the user repair it.
func GR62QUnescapeQueryToken(s string) (string, error) {
	return queryUnescapePreservingTemplates(s)
}

// GR62QWireURLPreview mirrors the URL ExecuteWithOptions will target: the
// variable-resolved URL, and, only when explicit query rows exist, the same
// url.Values merge and Encode step Execute performs (existing query
// parameters are re-encoded and keys are sorted). With no explicit query rows
// the resolved URL is returned as-is, matching the untouched RawQuery path.
// Secret values are always masked, so the result is safe to display.
func GR62QWireURLPreview(rawURL string, query []KV, vars map[string]string, secrets SecretProvider) string {
	resolved := gr62qSafeResolve(strings.TrimSpace(rawURL), vars, secrets)
	if resolved == "" || len(query) == 0 {
		return resolved
	}
	u, err := url.Parse(resolved)
	if err != nil {
		return resolved
	}
	q := u.Query()
	added := false
	for _, kv := range query {
		if !kv.IsEnabled() {
			continue
		}
		if strings.TrimSpace(kv.Name) == "" && strings.TrimSpace(kv.Value) == "" {
			continue
		}
		q.Add(gr62qSafeResolve(kv.Name, vars, secrets), gr62qSafeResolve(kv.Value, vars, secrets))
		added = true
	}
	if !added {
		return resolved
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// gr62qSafeResolve substitutes {{name}} references with secret values masked
// as "(secret)" and leaves unresolved references verbatim. It is the single
// resolver shared by PreviewRequestURL and GR62QWireURLPreview so both
// previews resolve and mask identically.
func gr62qSafeResolve(s string, vars map[string]string, secrets SecretProvider) string {
	masked := maskingSecretProvider{inner: secrets}
	return templatePattern.ReplaceAllStringFunc(s, func(m string) string {
		name := strings.TrimSpace(templatePattern.FindStringSubmatch(m)[1])
		r := NewResolver(vars, masked)
		val, err := r.Resolve("{{" + name + "}}")
		if err != nil {
			return m
		}
		return val
	})
}
