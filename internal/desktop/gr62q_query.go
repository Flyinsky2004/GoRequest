package desktop

import (
	"fmt"
	"strings"

	"gorequest/internal/core"
)

// GR62-Q: the address bar URL and the extra-parameter table are two sources
// of truth. URL-inline parameters are projected as editable rows at the top
// of the Params area, but editing one replaces only that raw fragment in the
// URL — it never decodes the URL into QueryRows and never re-encodes the
// untouched items. QueryRows stays the only home of the extra parameters, so
// nothing is sent or saved twice.

// gr62qItem is one '&'-separated segment of the URL's inline query. Raw keeps
// the exact bytes from the URL for byte-preserving edits; Key/Value are the
// once-decoded editable text. Err records a percent-decoding failure without
// dropping the item: the raw text is shown so the user can repair it.
type gr62qItem struct {
	Raw    string
	RawKey string
	RawVal string
	HasEq  bool
	Key    string
	Value  string
	Err    error
}

// gr62qURLParts is the query-aware split of one raw URL: everything before the
// first '?' (Base), the raw query between '?' and the first '#', the ordered
// segments, and the fragment from '#' onward. The fragment is kept verbatim,
// including any '?' or '&' inside it.
type gr62qURLParts struct {
	Raw      string
	Base     string
	HasQuery bool
	Query    string
	Items    []gr62qItem
	Fragment string
}

// gr62qParseItem decodes one raw query segment. A segment without '=' keeps
// its no-equals form and an empty value. Invalid percent escapes are preserved
// as raw text and reported through Err instead of failing the whole parse.
func gr62qParseItem(raw string) gr62qItem {
	it := gr62qItem{Raw: raw}
	if raw == "" {
		return it
	}
	if eq := strings.IndexByte(raw, '='); eq >= 0 {
		it.HasEq = true
		it.RawKey, it.RawVal = raw[:eq], raw[eq+1:]
	} else {
		it.RawKey = raw
	}
	key, keyErr := core.GR62QUnescapeQueryToken(it.RawKey)
	if keyErr != nil {
		it.Key = it.RawKey
		it.Err = keyErr
	} else {
		it.Key = key
	}
	val, valErr := core.GR62QUnescapeQueryToken(it.RawVal)
	if valErr != nil {
		it.Value = it.RawVal
		if it.Err == nil {
			it.Err = valErr
		}
	} else {
		it.Value = val
	}
	return it
}

// gr62qParts splits raw into the ordered inline query parts, preserving every
// item's raw slice and order. Empty segments are kept so an edit rebuilds the
// exact separator layout of the untouched items.
func gr62qParts(raw string) gr62qURLParts {
	parts := gr62qURLParts{Raw: raw}
	head := raw
	if i := strings.IndexByte(head, '#'); i >= 0 {
		parts.Fragment = head[i:]
		head = head[:i]
	}
	qi := strings.IndexByte(head, '?')
	if qi < 0 {
		parts.Base = head
		return parts
	}
	parts.HasQuery = true
	parts.Base = head[:qi]
	parts.Query = head[qi+1:]
	if parts.Query == "" {
		return parts
	}
	for _, seg := range strings.Split(parts.Query, "&") {
		parts.Items = append(parts.Items, gr62qParseItem(seg))
	}
	return parts
}

// gr62qJoinURL rebuilds the URL from Base, the supplied ordered raw segments
// and the untouched fragment. With no segments the '?' is dropped.
func gr62qJoinURL(parts gr62qURLParts, raws []string) string {
	out := parts.Base
	if len(raws) > 0 {
		out += "?" + strings.Join(raws, "&")
	}
	return out + parts.Fragment
}

// gr62qEditItem replaces one inline parameter's key and/or value. Items whose
// decoded text did not change keep their original raw bytes; only the edited
// side is re-encoded, so untouched percent-encoding, '+', case and templates
// survive. A bad index returns the URL unchanged with an error.
func gr62qEditItem(raw string, index int, key, value string) (string, error) {
	parts := gr62qParts(raw)
	if !parts.HasQuery || index < 0 || index >= len(parts.Items) {
		return raw, fmt.Errorf("gr62q: url query item %d out of range", index)
	}
	it := parts.Items[index]
	if it.Raw == "" {
		return raw, fmt.Errorf("gr62q: url query item %d is empty", index)
	}
	keyRaw := it.RawKey
	if key != it.Key {
		keyRaw = core.GR62QEncodeQueryToken(key)
	}
	rawItem := keyRaw
	switch {
	case it.HasEq && value == it.Value:
		rawItem = keyRaw + "=" + it.RawVal
	case it.HasEq:
		rawItem = keyRaw + "=" + core.GR62QEncodeQueryToken(value)
	case value != "":
		rawItem = keyRaw + "=" + core.GR62QEncodeQueryToken(value)
	}
	raws := make([]string, len(parts.Items))
	for i := range parts.Items {
		raws[i] = parts.Items[i].Raw
	}
	raws[index] = rawItem
	return gr62qJoinURL(parts, raws), nil
}

// gr62qDeleteItem removes one inline parameter and drops zero-length segments,
// which are separators with no parameter. Every surviving item keeps its raw
// bytes and order. A bad index returns the URL unchanged with an error.
func gr62qDeleteItem(raw string, index int) (string, error) {
	parts := gr62qParts(raw)
	if !parts.HasQuery || index < 0 || index >= len(parts.Items) {
		return raw, fmt.Errorf("gr62q: url query item %d out of range", index)
	}
	if parts.Items[index].Raw == "" {
		return raw, fmt.Errorf("gr62q: url query item %d is empty", index)
	}
	raws := make([]string, 0, len(parts.Items))
	for i, it := range parts.Items {
		if i == index || it.Raw == "" {
			continue
		}
		raws = append(raws, it.Raw)
	}
	return gr62qJoinURL(parts, raws), nil
}

// gr62qCount is the Params badge count: non-blank extra rows plus the URL's
// non-empty inline parameters. It counts the tab's projection cache when it is
// current, so a steady frame never reparses the URL.
func gr62qCount(tab *Tab) int {
	if tab == nil {
		return 0
	}
	return kvCount(tab.QueryRows) + len(gr62qProjectionFor(tab).rows)
}

// gr62qRow is one editable projection of an inline URL parameter. ID is the
// stable UI key; Index addresses the parsed item so an edit replaces exactly
// that fragment.
type gr62qRow struct {
	ID    string
	Index int
	Raw   string
	Name  string
	Value string
}

// gr62qProjection is the per-tab parse cache. It is rebuilt only when tab.URL
// changes from outside the inline editor, so typing in a row never recreates
// the rows (and never drops their caret or focus).
type gr62qProjection struct {
	url   string
	parts gr62qURLParts
	rows  []*gr62qRow
}

// gr62qProjectionFor returns the tab's current projection, rebuilding it when
// the URL changed. It never marks the tab dirty.
func gr62qProjectionFor(tab *Tab) *gr62qProjection {
	if tab == nil {
		return nil
	}
	if p := tab.gr62qInline; p != nil && p.url == tab.URL {
		return p
	}
	return gr62qRebuildProjection(tab)
}

// gr62qRebuildProjection reparses tab.URL and carries row IDs over in linear
// time. First a row whose position and bytes are unchanged keeps its ID when
// its old row is the earliest unused row with those bytes; then each remaining
// row takes the earliest unused old row with the same bytes, or a fresh ID.
// The head check matters for duplicates: after a new first row is inserted,
// the shifted duplicate must not steal the ID of the old row that still sits
// at the same position. Per-raw queues keep the whole pass O(rows) instead of
// scanning all old rows for every new row.
func gr62qRebuildProjection(tab *Tab) *gr62qProjection {
	old := tab.gr62qInline
	p := &gr62qProjection{url: tab.URL, parts: gr62qParts(tab.URL)}
	var oldRows []*gr62qRow
	queues := make(map[string][]*gr62qRow)
	if old != nil {
		oldRows = old.rows
		for _, r := range oldRows {
			queues[r.Raw] = append(queues[r.Raw], r)
		}
	}
	heads := make(map[string]int, len(queues))
	takeHead := func(raw string) *gr62qRow {
		q, h := queues[raw], heads[raw]
		if h >= len(q) {
			return nil
		}
		heads[raw] = h + 1
		return q[h]
	}
	p.rows = make([]*gr62qRow, 0, len(p.parts.Items))
	for i, it := range p.parts.Items {
		if it.Raw == "" {
			continue
		}
		row := &gr62qRow{Index: i, Raw: it.Raw, Name: it.Key, Value: it.Value}
		if i < len(oldRows) && oldRows[i].Raw == it.Raw {
			if q, h := queues[it.Raw], heads[it.Raw]; h < len(q) && q[h] == oldRows[i] {
				row.ID = oldRows[i].ID
				heads[it.Raw] = h + 1
			}
		}
		p.rows = append(p.rows, row)
	}
	for _, row := range p.rows {
		if row.ID != "" {
			continue
		}
		if prev := takeHead(row.Raw); prev != nil {
			row.ID = prev.ID
			continue
		}
		row.ID = gr62qNextID()
	}
	tab.gr62qInline = p
	return p
}

// gr62qNextID mints a projection row ID distinct from the explicit KV rows.
func gr62qNextID() string { return "gr62q-" + nextRowID() }

// gr62qApplyInlineEdit writes one edited row back into tab.URL. Only that
// item's fragment is replaced, the address bar follows because it binds
// tab.URL, and the projection stays live so the row keeps its caret. Clearing
// both cells removes the parameter, mirroring how a fully blank extra row is
// dropped instead of being written as an empty segment.
func gr62qApplyInlineEdit(tab *Tab, p *gr62qProjection, row *gr62qRow) {
	if tab == nil || p == nil || row == nil {
		return
	}
	if strings.TrimSpace(row.Name) == "" && strings.TrimSpace(row.Value) == "" {
		gr62qDeleteInlineRow(tab, p, row)
		return
	}
	next, err := gr62qEditItem(p.url, row.Index, row.Name, row.Value)
	if err != nil || next == p.url {
		return
	}
	tab.URL = next
	tab.Dirty = true
	p.url = next
	p.parts = gr62qParts(next)
	if row.Index < len(p.parts.Items) {
		row.Raw = p.parts.Items[row.Index].Raw
	}
}

// gr62qDeleteInlineRow removes one URL-inline parameter from tab.URL. The
// surviving rows keep their IDs by shifting in place in URL order; a generic
// content re-match would let the deleted row's ID be handed to a duplicate
// survivor.
func gr62qDeleteInlineRow(tab *Tab, p *gr62qProjection, row *gr62qRow) {
	if tab == nil || p == nil || row == nil {
		return
	}
	next, err := gr62qDeleteItem(p.url, row.Index)
	if err != nil {
		return
	}
	tab.URL = next
	tab.Dirty = true
	parts := gr62qParts(next)
	kept := make([]*gr62qRow, 0, len(p.rows))
	for _, r := range p.rows {
		if r != row {
			kept = append(kept, r)
		}
	}
	ri := 0
	aligned := true
	for i, it := range parts.Items {
		if it.Raw == "" {
			continue
		}
		if ri >= len(kept) || kept[ri].Raw != it.Raw {
			aligned = false
			break
		}
		kept[ri].Index = i
		ri++
	}
	if !aligned || ri != len(kept) {
		// Defensive: rebuild from the new URL with the deleted row already
		// absent, so its ID cannot be handed to a survivor.
		p.rows = kept
		p.parts = parts
		p.url = next
		gr62qRebuildProjection(tab)
		return
	}
	p.url = next
	p.parts = parts
	p.rows = kept
}
