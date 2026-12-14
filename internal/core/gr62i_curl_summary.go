package core

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// GR62-I: a bounded, redacted first-screen summary of a staged cURL import.
//
// The summary is derived from the same parsed request that StageCURLImport
// stages, so the preview and the import cannot disagree. It deliberately keeps
// only safe facts (method, host+path, redacted query/header slots, and a body
// shape) and never stores the raw command, credential values, or body bytes.
// The UI reads it through ImportPlan.CURLSummary, which returns copies.

const (
	gr62iSummaryMaxQuery   = 8
	gr62iSummaryMaxHeaders = 8
	gr62iSummaryMaxFields  = 12
	gr62iSummaryMaxRunes   = 80
)

// CURLSummaryItem is one query parameter or request header in a cURL summary.
// Value is already redacted: a sensitive slot renders as "***" or keeps its
// {{secret.name}} reference, so no raw credential is ever carried here.
type CURLSummaryItem struct {
	Name   string
	Value  string
	Masked bool
}

// CURLSummaryBody describes the request body's shape without exposing its
// payload: the body kind, a bounded byte length, safe field names, and a local
// file slot for binary bodies.
type CURLSummaryBody struct {
	Kind          string
	ByteLen       int
	Fields        []string
	OmittedFields int
	LocalSlot     string
}

// CURLPreviewSummary is the safe preview value for a single cURL import. It is
// not part of ImportPreview, so it never enters change records, reports, or any
// serializable import artifact.
type CURLPreviewSummary struct {
	Method         string
	URL            string
	Query          []CURLSummaryItem
	OmittedQuery   int
	Headers        []CURLSummaryItem
	OmittedHeaders int
	Body           CURLSummaryBody
}

// CURLSummary returns a copied, redacted summary of the staged cURL request.
// Non-cURL plans report false.
func (p *ImportPlan) CURLSummary() (CURLPreviewSummary, bool) {
	if p == nil || p.curlSummary == nil {
		return CURLPreviewSummary{}, false
	}
	out := *p.curlSummary
	out.Query = slices.Clone(p.curlSummary.Query)
	out.Headers = slices.Clone(p.curlSummary.Headers)
	out.Body.Fields = slices.Clone(p.curlSummary.Body.Fields)
	return out, true
}

// buildCURLPreviewSummary derives the safe summary from the parsed request.
// Values are redacted through the same Redactor that scrubbed the staged
// request, so registered secrets cannot leak through the preview.
func buildCURLPreviewSummary(req *Request, red *Redactor) *CURLPreviewSummary {
	if req == nil || req.HTTP == nil {
		return nil
	}
	s := &CURLPreviewSummary{
		Method: strings.ToUpper(strings.TrimSpace(req.HTTP.Method)),
		URL:    gr62iSummarySafeURL(req.HTTP.URL, red),
	}
	if s.Method == "" {
		s.Method = "GET"
	}
	for _, q := range req.HTTP.Query {
		if !q.IsEnabled() || strings.TrimSpace(q.Name) == "" {
			continue
		}
		if len(s.Query) >= gr62iSummaryMaxQuery {
			s.OmittedQuery++
			continue
		}
		s.Query = append(s.Query, gr62iSummaryQueryItem(q.Name, q.Value, red))
	}
	for _, h := range req.HTTP.Headers {
		if !h.IsEnabled() || strings.TrimSpace(h.Name) == "" {
			continue
		}
		if len(s.Headers) >= gr62iSummaryMaxHeaders {
			s.OmittedHeaders++
			continue
		}
		s.Headers = append(s.Headers, gr62iSummaryHeaderItem(h.Name, h.Value, red))
	}
	s.Body = gr62iSummaryBodyShape(req.HTTP.Body, red)
	return s
}

// gr62iSummarySafeURL keeps only scheme://host/path: userinfo, query, and
// fragment are dropped because the query is summarized separately and userinfo
// is never safe to echo. Unparseable URLs are conservatively stripped.
func gr62iSummarySafeURL(raw string, red *Redactor) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" && u.Scheme != "" {
		display := u.Scheme + "://" + u.Host + u.EscapedPath()
		return gr62iSummaryClamp(red.RedactString(display))
	}
	cut := trimmed
	if i := strings.IndexAny(cut, "?#"); i >= 0 {
		cut = cut[:i]
	}
	if i := strings.Index(cut, "://"); i >= 0 {
		authority := cut[i+3:]
		if at := strings.IndexByte(authority, '@'); at >= 0 {
			authority = authority[at+1:]
		}
		cut = cut[:i+3] + authority
	}
	return gr62iSummaryClamp(red.RedactString(cut))
}

// gr62iSummaryQueryItem redacts one query value. Sensitive keys and values that
// were scrubbed to secret references keep only the mask or the reference.
func gr62iSummaryQueryItem(name, value string, red *Redactor) CURLSummaryItem {
	item := CURLSummaryItem{Name: gr62iSummaryClamp(red.RedactString(strings.TrimSpace(name)))}
	if value == "" {
		return item
	}
	sensitive := isSensitiveKeyName(name)
	if red != nil {
		if _, ok := red.sensitiveQuery[name]; ok {
			sensitive = true
		}
	}
	if sensitive {
		item.Value = gr62iSummaryMaskedValue(value, red)
		item.Masked = true
		return item
	}
	redacted := red.RedactString(value)
	item.Masked = redacted != value
	item.Value = gr62iSummaryClamp(redacted)
	return item
}

// gr62iSummarySafeHeaderValues is the small allowlist whose values may be
// shown (after redaction). Every other unrecognized header keeps its name but
// masks its value, so an unknown or custom credential header cannot leak.
var gr62iSummarySafeHeaderValues = map[string]bool{
	"content-type":    true,
	"accept":          true,
	"accept-encoding": true,
	"accept-language": true,
	"user-agent":      true,
	"cache-control":   true,
	"content-length":  true,
}

// gr62iSummarySecretRefRE matches a value that is entirely one complete secret
// reference. Partial matches (text around a reference) are never treated as
// safe: a mixed value is masked as a whole.
var gr62iSummarySecretRefRE = regexp.MustCompile(`^\{\{secret\.[A-Za-z0-9_.-]+\}\}$`)

// gr62iSummaryHeaderItem redacts one header value. Names stay visible so the
// user can confirm which headers exist. Built-in credential headers use the
// Redactor's masking rules, a small allowlist may show a redacted value, and
// every unknown header is masked rather than echoed.
func gr62iSummaryHeaderItem(name, value string, red *Redactor) CURLSummaryItem {
	if red == nil {
		red = NewRedactor()
	}
	item := CURLSummaryItem{Name: gr62iSummaryClamp(red.RedactString(strings.TrimSpace(name)))}
	if value == "" {
		return item
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case lower == "authorization", lower == "proxy-authorization", lower == "cookie", lower == "set-cookie":
		redacted := red.sanitizeHeaderValue(name, value)
		item.Masked = redacted != value || strings.Contains(redacted, redactedMask)
		item.Value = gr62iSummaryClamp(redacted)
	case gr62iSummarySafeHeaderValues[lower]:
		redacted := red.sanitizeHeaderValue(name, value)
		item.Masked = redacted != value
		item.Value = gr62iSummaryClamp(redacted)
	default:
		item.Value = redactedMask
		item.Masked = true
	}
	return item
}

// gr62iSummaryMaskedValue keeps an already-scrubbed secret reference (itself
// safe and useful) and otherwise collapses the value to the standard mask. Only
// a value that is entirely one complete reference is returned; mixed content
// around a reference is masked as a whole.
func gr62iSummaryMaskedValue(value string, red *Redactor) string {
	redacted := value
	if red != nil {
		redacted = red.RedactString(value)
	}
	redacted = strings.TrimSpace(redacted)
	if gr62iSummarySecretRefRE.MatchString(redacted) {
		return gr62iSummaryClamp(redacted)
	}
	return redactedMask
}

// gr62iSummaryBodyShape summarizes the body kind and safe structure.
func gr62iSummaryBodyShape(body *Body, red *Redactor) CURLSummaryBody {
	if body == nil {
		return CURLSummaryBody{Kind: BodyNone}
	}
	tb, _ := InspectBody(body)
	if tb == nil {
		return CURLSummaryBody{Kind: BodyUnsupported}
	}
	out := CURLSummaryBody{Kind: tb.Kind}
	if out.Kind == "" {
		out.Kind = BodyUnsupported
	}
	switch tb.Kind {
	case BodyJSON:
		if tb.JSONNode != nil {
			var decoded any
			if derr := tb.JSONNode.Decode(&decoded); derr == nil {
				if encoded, merr := json.Marshal(decoded); merr == nil {
					out.ByteLen = len(encoded)
				}
				if obj, ok := decoded.(map[string]any); ok {
					names := make([]string, 0, len(obj))
					for k := range obj {
						names = append(names, gr62iSummaryClamp(red.RedactString(k)))
					}
					sort.Strings(names)
					if len(names) > gr62iSummaryMaxFields {
						out.OmittedFields = len(names) - gr62iSummaryMaxFields
						names = names[:gr62iSummaryMaxFields]
					}
					out.Fields = names
				}
			}
		}
	case BodyText, BodyXML:
		out.ByteLen = len(tb.Text)
	case BodyURLEncoded:
		for _, f := range tb.FormFields {
			if !f.IsEnabled() || strings.TrimSpace(f.Name) == "" {
				continue
			}
			if len(out.Fields) >= gr62iSummaryMaxFields {
				out.OmittedFields++
				continue
			}
			out.Fields = append(out.Fields, gr62iSummaryClamp(red.RedactString(f.Name)))
		}
	case BodyFormData:
		for _, part := range tb.MultipartParts {
			if !part.IsEnabled() || strings.TrimSpace(part.Name) == "" {
				continue
			}
			if len(out.Fields) >= gr62iSummaryMaxFields {
				out.OmittedFields++
				continue
			}
			out.Fields = append(out.Fields, gr62iSummaryClamp(red.RedactString(part.Name)))
		}
	case BodyBinary:
		out.LocalSlot = gr62iSummaryClamp(tb.LocalFile)
	}
	return out
}

// gr62iSummaryClamp bounds one preview value by runes, never splitting a
// multi-byte character.
func gr62iSummaryClamp(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= gr62iSummaryMaxRunes {
		return s
	}
	return string(r[:gr62iSummaryMaxRunes]) + "…"
}
