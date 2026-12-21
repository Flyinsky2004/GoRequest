package desktop

import (
	"net"
	"slices"
	"strconv"
	"strings"

	"gorequest/internal/capture"
)

// gr63SearchField identifies the metadata field targeted by the capture record
// search box. The zero value keeps the general GR62-C visible-summary search.
// Values are stable enum IDs and never reused across protocols by slice index.
type gr63SearchField int

const (
	gr63FieldAll gr63SearchField = iota
	gr63FieldTarget
	gr63FieldPort
	gr63FieldSNI
	gr63FieldALPN
	gr63FieldVersion
	gr63FieldHost
	gr63FieldMethod
	gr63FieldPath
	gr63FieldStatus
	gr63FieldDNSQuery
	gr63FieldDNSType
)

var (
	gr63FieldsBase = []gr63SearchField{
		gr63FieldAll,
		gr63FieldTarget,
		gr63FieldPort,
	}
	gr63FieldsAllUnion = []gr63SearchField{
		gr63FieldAll,
		gr63FieldTarget,
		gr63FieldPort,
		gr63FieldHost,
		gr63FieldMethod,
		gr63FieldPath,
		gr63FieldStatus,
		gr63FieldSNI,
		gr63FieldALPN,
		gr63FieldVersion,
		gr63FieldDNSQuery,
		gr63FieldDNSType,
	}
	gr63FieldsHTTP = []gr63SearchField{
		gr63FieldAll,
		gr63FieldTarget,
		gr63FieldPort,
		gr63FieldHost,
		gr63FieldMethod,
		gr63FieldPath,
		gr63FieldStatus,
	}
	gr63FieldsTLS = []gr63SearchField{
		gr63FieldAll,
		gr63FieldTarget,
		gr63FieldPort,
		gr63FieldSNI,
		gr63FieldALPN,
		gr63FieldVersion,
	}
	gr63FieldsDNS = []gr63SearchField{
		gr63FieldAll,
		gr63FieldTarget,
		gr63FieldPort,
		gr63FieldDNSQuery,
		gr63FieldDNSType,
	}
)

// gr63SearchFieldsForApp returns the ordered fields available for app.
// A copy is returned so callers cannot mutate the shared field tables.
func gr63SearchFieldsForApp(app capture.AppProto) []gr63SearchField {
	switch app {
	case capture.AppUnknown:
		return slices.Clone(gr63FieldsAllUnion)
	case capture.AppHTTP:
		return slices.Clone(gr63FieldsHTTP)
	case capture.AppHTTPS, capture.AppQUIC:
		return slices.Clone(gr63FieldsTLS)
	case capture.AppDNS:
		return slices.Clone(gr63FieldsDNS)
	case capture.AppTCP, capture.AppUDP:
		return slices.Clone(gr63FieldsBase)
	default:
		return slices.Clone(gr63FieldsBase)
	}
}

func gr63IsValidSearchField(field gr63SearchField) bool {
	return field >= gr63FieldAll && field <= gr63FieldDNSType
}

// gr63NormalizeSearchField keeps field when it is valid and supported by app;
// otherwise it falls back to general search (gr63FieldAll).
func gr63NormalizeSearchField(app capture.AppProto, field gr63SearchField) gr63SearchField {
	if !gr63IsValidSearchField(field) {
		return gr63FieldAll
	}
	if slices.Contains(gr63SearchFieldsForApp(app), field) {
		return field
	}
	return gr63FieldAll
}

type gr63CompiledQuery struct {
	field gr63SearchField
	lower string
	num   int
}

func gr63CompileQuery(field gr63SearchField, query string) (gr63CompiledQuery, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if !gr63IsValidSearchField(field) {
		field = gr63FieldAll
	}
	cq := gr63CompiledQuery{field: field, lower: q}
	if q == "" {
		return cq, true
	}
	switch field {
	case gr63FieldPort:
		p, ok := gr63ParsePort(q)
		if !ok {
			return cq, false
		}
		cq.num = p
	case gr63FieldStatus:
		code, ok := gr63ParseStatus(q)
		if !ok {
			return cq, false
		}
		cq.num = code
	}
	return cq, true
}

func gr63ParsePort(s string) (int, bool) {
	if len(s) == 0 || len(s) > 5 || s[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, false
	}
	return p, true
}

func gr63TargetPort(target string) (int, bool) {
	if target == "" {
		return 0, false
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return 0, false
	}
	return gr63ParsePort(portStr)
}

func gr63ParseStatus(s string) (int, bool) {
	if len(s) != 3 {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	code := int(s[0]-'0')*100 + int(s[1]-'0')*10 + int(s[2]-'0')
	if code < 100 || code > 599 {
		return 0, false
	}
	return code, true
}

func gr63ContainsLower(s, lowerQuery string) bool {
	return s != "" && strings.Contains(strings.ToLower(s), lowerQuery)
}

func (cq gr63CompiledQuery) matches(rec capture.Record) bool {
	if cq.lower == "" {
		return true
	}
	switch cq.field {
	case gr63FieldAll:
		return gr62cMatchesQuery(rec, cq.lower)
	case gr63FieldTarget:
		return gr63ContainsLower(rec.Target, cq.lower)
	case gr63FieldPort:
		p, ok := gr63TargetPort(rec.Target)
		return ok && p == cq.num
	case gr63FieldSNI:
		if rec.Sniff == nil || rec.Sniff.SNI == "" {
			return false
		}
		ap := gr59RecordAppProto(rec)
		return (ap == capture.AppHTTPS || ap == capture.AppQUIC) && gr63ContainsLower(rec.Sniff.SNI, cq.lower)
	case gr63FieldALPN:
		if rec.Sniff == nil || rec.Sniff.ALPN == "" {
			return false
		}
		ap := gr59RecordAppProto(rec)
		return (ap == capture.AppHTTPS || ap == capture.AppQUIC) && gr63ContainsLower(rec.Sniff.ALPN, cq.lower)
	case gr63FieldVersion:
		if rec.Sniff == nil || rec.Sniff.Version == "" {
			return false
		}
		ap := gr59RecordAppProto(rec)
		return (ap == capture.AppHTTPS || ap == capture.AppQUIC) && gr63ContainsLower(rec.Sniff.Version, cq.lower)
	case gr63FieldHost:
		if rec.Sniff == nil || rec.Sniff.Host == "" {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppHTTP && gr63ContainsLower(rec.Sniff.Host, cq.lower)
	case gr63FieldMethod:
		if rec.Sniff == nil || rec.Sniff.Method == "" {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppHTTP && strings.EqualFold(rec.Sniff.Method, cq.lower)
	case gr63FieldPath:
		if rec.Sniff == nil || rec.Sniff.Path == "" {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppHTTP && gr63ContainsLower(rec.Sniff.Path, cq.lower)
	case gr63FieldStatus:
		if rec.StatusCode < 100 || rec.StatusCode > 599 || rec.StatusCode != cq.num {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppHTTP
	case gr63FieldDNSQuery:
		if rec.Sniff == nil || rec.Sniff.DNSQuery == "" {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppDNS && gr63ContainsLower(rec.Sniff.DNSQuery, cq.lower)
	case gr63FieldDNSType:
		if rec.Sniff == nil || rec.Sniff.DNSType == "" {
			return false
		}
		return gr59RecordAppProto(rec) == capture.AppDNS && strings.EqualFold(rec.Sniff.DNSType, cq.lower)
	default:
		return gr62cMatchesQuery(rec, cq.lower)
	}
}

// gr63MatchesField reports whether rec matches query on field using only the
// record's existing visible metadata. Unknown field values fall back to general
// search; malformed typed values match nothing.
func gr63MatchesField(rec capture.Record, field gr63SearchField, query string) bool {
	cq, ok := gr63CompileQuery(field, query)
	if !ok {
		return false
	}
	return cq.matches(rec)
}

// gr63CaptureVisibleRecordsForField filters records by query on field, counts
// all matches before applying limit, orders newest-first, and caps rendered
// rows at limit. It never mutates records or reads raw payloads/headers/cookies.
func gr63CaptureVisibleRecordsForField(records []capture.Record, query string, field gr63SearchField, limit int) (visible []capture.Record, matched int) {
	if limit <= 0 {
		limit = gr53CaptureMaxRenderRows
	}
	cq, ok := gr63CompileQuery(field, query)
	if !ok {
		return nil, 0
	}
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if cq.lower != "" && !cq.matches(rec) {
			continue
		}
		matched++
		if len(visible) < limit {
			visible = append(visible, rec)
		}
	}
	return visible, matched
}
