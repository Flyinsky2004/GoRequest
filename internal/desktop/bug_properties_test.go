package desktop

// GR52-B: properties for historical fixes that are reachable from the task
// baseline. These tests describe contracts, not single fixtures:
//
//   - c867fd7: document saves must keep the buffer's line-ending family and
//     String() must stay the LF-normalized editing representation.
//   - 2a8da40: duration and byte-size display must stay inside unit
//     boundaries while rounding measurements for readability.
//
// The task's build-level pass only compiles these tests. The report lists the
// commands that run the properties and the seeded fuzz targets.

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

// --- Document line endings (c867fd7) -------------------------------------

// gr52bDocumentTab wraps a buffer the way Tab.DocEditor does in production.
func gr52bDocumentTab(buf *editor.Buffer) *Tab {
	return &Tab{DocEditor: &editor.State{Buffer: buf}}
}

// gr52bAssertDocumentBytes checks the persistence contract of the buffer:
// WriteTo restores the buffer's LineEnding while String() stays normalized.
// A document that had any CRLF is persisted with CRLF on every line; a pure
// LF document is persisted unchanged. Saving, reloading and saving again is
// byte-stable. Lone CR bytes are outside this contract and are rejected by
// the generators below.
func gr52bAssertDocumentBytes(t *testing.T, buf *editor.Buffer, label string) {
	t.Helper()
	got := documentBytesForSave(gr52bDocumentTab(buf))
	text := buf.String()
	crlf := buf.LineEnding() == "\r\n"
	want := text
	if crlf {
		want = strings.ReplaceAll(want, "\n", "\r\n")
	}
	if string(got) != want {
		t.Fatalf("%s: saved bytes = %q, want %q (LineEnding=%q, String=%q)", label, got, want, buf.LineEnding(), text)
	}
	if crlf {
		if strings.Count(string(got), "\n") != strings.Count(string(got), "\r\n") {
			t.Fatalf("%s: CRLF document leaked a bare LF: %q", label, got)
		}
	} else if bytes.Contains(got, []byte("\r")) {
		t.Fatalf("%s: LF document gained a CR: %q", label, got)
	}
	// String() is the editing representation; a CRLF source must never leak
	// CRLF into it, or editor offsets and the saved bytes would disagree.
	if strings.Contains(text, "\r\n") {
		t.Fatalf("%s: Buffer.String() exposed CRLF: %q", label, text)
	}

	reloaded := editor.NewBuffer(string(got))
	again := documentBytesForSave(gr52bDocumentTab(reloaded))
	if !bytes.Equal(got, again) {
		t.Fatalf("%s: save/reload/save changed bytes: first=%q second=%q", label, got, again)
	}
}

// gr52bRuneBoundary floors a byte offset to a UTF-8 rune boundary.
func gr52bRuneBoundary(s string, off int) int {
	if off <= 0 {
		return 0
	}
	if off > len(s) {
		return len(s)
	}
	for off > 0 && off < len(s) && !utf8.RuneStart(s[off]) {
		off--
	}
	return off
}

func gr52bHasLoneCR(s string) bool {
	return strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\r")
}

func TestBugPropertyDocumentBytesPreserveLineEndingContract(t *testing.T) {
	docs := []string{
		"",
		"single line without a final newline",
		"# LF Heading\n\n> LF Quote\n",
		"## Win Heading\r\n\r\n> Win Quote\r\n",
		"中文😀\n\n- 一\n- 二\n",
		"| A | B |\r\n| --- | --- |\r\n| 1 | 2 |\r\n",
		"mixed one\r\ntwo\nthree\r\n",
	}
	edits := []struct {
		name  string
		apply func(*editor.Buffer)
	}{
		{"unchanged", func(*editor.Buffer) {}},
		{"replace all", func(b *editor.Buffer) { b.Set("Edited Heading") }},
		{"multi-line set", func(b *editor.Buffer) { b.Set("line A\nline B\n") }},
		{"insert middle", func(b *editor.Buffer) {
			s := b.String()
			at := gr52bRuneBoundary(s, len(s)/2)
			b.Edit(editor.Edit{Start: at, End: at, Text: "中文😀"})
		}},
		{"replace middle", func(b *editor.Buffer) {
			s := b.String()
			start := gr52bRuneBoundary(s, len(s)/3)
			end := gr52bRuneBoundary(s, 2*len(s)/3)
			b.Edit(editor.Edit{Start: start, End: end, Text: "X"})
		}},
	}
	for di, doc := range docs {
		for _, edit := range edits {
			buf := editor.NewBuffer(doc)
			edit.apply(buf)
			gr52bAssertDocumentBytes(t, buf, fmt.Sprintf("doc=%d edit=%s", di, edit.name))
		}
	}

	// The fix must keep the nil/editless paths safe.
	if got := documentBytesForSave(nil); got != nil {
		t.Fatalf("documentBytesForSave(nil) = %q, want nil", got)
	}
	if got := documentBytesForSave(&Tab{}); got != nil {
		t.Fatalf("documentBytesForSave(empty tab) = %q, want nil", got)
	}
}

func FuzzDocumentBytesPreserveLineEndingContract(f *testing.F) {
	f.Add("## Win Heading\r\n\r\n> Win Quote\r\n", "Edited Heading", uint8(0))
	f.Add("plain\nlines\n", "", uint8(1))
	f.Add("mixed\r\none\ntwo\r\n", "中文😀\n尾行", uint8(2))
	f.Add("", "tail", uint8(1))
	f.Fuzz(func(t *testing.T, src, edit string, mode uint8) {
		if len(src) > 1<<14 || len(edit) > 1<<12 {
			t.Skip("inputs beyond the property budget")
		}
		// The buffer's documented contract is LF/CRLF; lone CR is neither.
		if gr52bHasLoneCR(src) || strings.Contains(edit, "\r") {
			t.Skip("lone CR is outside the LF/CRLF contract")
		}
		buf := editor.NewBuffer(src)
		text := buf.String()
		switch mode % 3 {
		case 0:
			if edit != "" {
				buf.Set(edit)
			}
		case 1:
			at := gr52bRuneBoundary(text, len(text)/2)
			buf.Edit(editor.Edit{Start: at, End: at, Text: edit})
		default:
			start := gr52bRuneBoundary(text, len(text)/3)
			end := gr52bRuneBoundary(text, 2*len(text)/3)
			if end < start {
				start, end = end, start
			}
			buf.Edit(editor.Edit{Start: start, End: end, Text: edit})
		}
		gr52bAssertDocumentBytes(t, buf, fmt.Sprintf("src=%q edit=%q mode=%d", src, edit, mode))
	})
}

// --- Display units (2a8da40) ---------------------------------------------

var gr52bDurationUnitMs = map[string]float64{
	"ms": 1,
	"s":  1000,
	"m":  60000,
	"h":  3600000,
}

// gr52bParseDurationDisplay is an independent reader for the formatter's
// output. It does not rebuild the promotion rules; the assertions below use it
// to measure rounding and ordering.
func gr52bParseDurationDisplay(s string) (ms float64, units []string, values []float64, ok bool) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return 0, nil, nil, false
	}
	for _, f := range fields {
		var suffix string
		switch {
		case strings.HasSuffix(f, "ms"):
			suffix = "ms"
		case strings.HasSuffix(f, "s"):
			suffix = "s"
		case strings.HasSuffix(f, "m"):
			suffix = "m"
		case strings.HasSuffix(f, "h"):
			suffix = "h"
		default:
			return 0, nil, nil, false
		}
		num := strings.TrimSuffix(f, suffix)
		v, err := strconv.ParseFloat(num, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, nil, nil, false
		}
		ms += v * gr52bDurationUnitMs[suffix]
		units = append(units, suffix)
		values = append(values, v)
	}
	return ms, units, values, true
}

func gr52bDurationSortKey(s string) (float64, bool) {
	if s == "<0.01ms" {
		return 0, true // between zero and 0.01ms; ordering is all that matters.
	}
	ms, _, _, ok := gr52bParseDurationDisplay(s)
	return ms, ok
}

// gr52bAssertDurationDisplay verifies the unit-boundary contract for a finite
// millisecond value: no component at its promotion threshold, bounded rounding
// error for the chosen unit, and no unit ordering drift.
func gr52bAssertDurationDisplay(t *testing.T, ms float64) string {
	t.Helper()
	s := formatDurationMs(ms)
	if math.IsNaN(ms) || math.IsInf(ms, 0) {
		if s != "—" {
			t.Fatalf("formatDurationMs(%v) = %q, want em dash", ms, s)
		}
		return s
	}
	if ms <= 0 {
		if s != "0ms" {
			t.Fatalf("formatDurationMs(%v) = %q, want 0ms", ms, s)
		}
		return s
	}
	if ms < 0.005 {
		if s != "<0.01ms" {
			t.Fatalf("formatDurationMs(%v) = %q, want <0.01ms", ms, s)
		}
		return s
	}

	parsed, units, values, ok := gr52bParseDurationDisplay(s)
	if !ok || len(units) == 0 || len(units) != len(values) {
		t.Fatalf("formatDurationMs(%v) = %q, not parseable", ms, s)
	}
	order := map[string]int{"h": 0, "m": 1, "s": 2, "ms": 3}
	seen := make(map[string]bool, len(units))
	for i, unit := range units {
		if seen[unit] {
			t.Fatalf("formatDurationMs(%v) = %q repeats unit %q", ms, s, unit)
		}
		seen[unit] = true
		v := values[i]
		if v <= 0 {
			t.Fatalf("formatDurationMs(%v) = %q has non-positive component %v", ms, s, v)
		}
		switch unit {
		case "ms":
			if len(units) != 1 || v >= 1000 {
				t.Fatalf("formatDurationMs(%v) = %q kept an unpromoted millisecond value", ms, s)
			}
		case "s":
			if v >= 60 {
				t.Fatalf("formatDurationMs(%v) = %q kept an unpromoted seconds value", ms, s)
			}
		case "m":
			if v >= 60 || v != math.Trunc(v) {
				t.Fatalf("formatDurationMs(%v) = %q has an invalid minute component", ms, s)
			}
		case "h":
			if v != math.Trunc(v) {
				t.Fatalf("formatDurationMs(%v) = %q has a fractional hour component", ms, s)
			}
		default:
			t.Fatalf("formatDurationMs(%v) = %q used unknown unit %q", ms, s, unit)
		}
		if i > 0 && order[units[i-1]] >= order[unit] {
			t.Fatalf("formatDurationMs(%v) = %q has components out of order", ms, s)
		}
	}

	tolerance := 500.1 // composite parts round seconds to the nearest whole second.
	if len(units) == 1 && units[0] == "ms" {
		tolerance = 0.0051
	} else if len(units) == 1 && units[0] == "s" {
		tolerance = 5.1
	}
	if diff := math.Abs(parsed - ms); diff > tolerance {
		t.Fatalf("formatDurationMs(%v) = %q differs by %.6fms (tolerance %.6f)", ms, s, diff, tolerance)
	}

	next := math.Nextafter(ms, math.Inf(1))
	if next > ms && next <= 1e14 {
		key, _ := gr52bDurationSortKey(s)
		nextKey, nextOK := gr52bDurationSortKey(formatDurationMs(next))
		if !nextOK || key > nextKey {
			t.Fatalf("display is not monotone at %v: %q then %q", ms, s, formatDurationMs(next))
		}
	}

	// formatDuration is the time.Duration entry point into the same display
	// rule. Integer milliseconds keep the conversion exact in this range.
	if ms == math.Trunc(ms) && ms <= 1e9 {
		d := time.Duration(int64(ms)) * time.Millisecond
		if got := formatDuration(d); got != s {
			t.Fatalf("formatDuration(%v) = %q, want %q from formatDurationMs", d, got, s)
		}
	}
	return s
}

func TestBugPropertyDisplayDurationUnitBoundaries(t *testing.T) {
	values := []float64{
		-2, -1, 0, math.SmallestNonzeroFloat64,
		0.004999, 0.005, 0.009, 0.01, 4.2,
		999.989, 999.99, 999.994, 999.995, 999.999, 1000, 1429,
		59949.999, 59950, 59994, 59994.999, 59995, 59999, 59999.999,
		60000, 60499.999, 60500, 60549.999, 60550, 90000,
		3599999.999, 3600000, 3661000, 86400000, 1e9, 9.22e12,
	}
	for _, ms := range values {
		gr52bAssertDurationDisplay(t, ms)
	}

	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	for i := 1; i < len(sorted); i++ {
		prev, prevOK := gr52bDurationSortKey(formatDurationMs(sorted[i-1]))
		next, nextOK := gr52bDurationSortKey(formatDurationMs(sorted[i]))
		if !prevOK || !nextOK {
			t.Fatalf("unparseable display between %v and %v", sorted[i-1], sorted[i])
		}
		if prev > next {
			t.Fatalf("display decreased from %v (%q) to %v (%q)", sorted[i-1], formatDurationMs(sorted[i-1]), sorted[i], formatDurationMs(sorted[i]))
		}
	}

	// Non-finite values stay distinguishable from measurements.
	for _, ms := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := formatDurationMs(ms); got != "—" {
			t.Fatalf("formatDurationMs(%v) = %q, want em dash", ms, got)
		}
	}
}

func FuzzDisplayDurationUnitBoundaries(f *testing.F) {
	for _, ms := range []float64{
		-2, -1, 0, 0.004999, 0.005, 0.01, 4.2, 999.99, 999.995, 1000,
		59999.999, 60000, 60500, 90000, 3600000, 86400000, 9.22e12,
	} {
		f.Add(ms)
	}
	f.Fuzz(func(t *testing.T, ms float64) {
		if math.IsNaN(ms) || math.IsInf(ms, 0) {
			if got := formatDurationMs(ms); got != "—" {
				t.Fatalf("formatDurationMs(%v) = %q, want em dash", ms, got)
			}
			return
		}
		if ms > 1e14 {
			return // beyond time.Duration's display domain.
		}
		s := gr52bAssertDurationDisplay(t, ms)
		next := math.Nextafter(ms, math.Inf(1))
		if next <= ms || next > 1e14 {
			return
		}
		key, keyOK := gr52bDurationSortKey(s)
		nextKey, nextOK := gr52bDurationSortKey(formatDurationMs(next))
		if !keyOK || !nextOK || key > nextKey {
			t.Fatalf("display is not monotone at %v: %q then %q", ms, s, formatDurationMs(next))
		}
	})
}

func gr52bByteUnitFactor(unit string) (float64, bool) {
	switch unit {
	case "B":
		return 1, true
	case "KiB":
		return 1 << 10, true
	case "MiB":
		return 1 << 20, true
	case "GiB":
		return 1 << 30, true
	case "TiB":
		return 1 << 40, true
	case "PiB":
		return 1 << 50, true
	case "EiB":
		return 1 << 60, true
	}
	return 0, false
}

func gr52bParseByteDisplay(s string) (parsedBytes, value float64, unit string, ok bool) {
	i := strings.LastIndexByte(s, ' ')
	if i <= 0 || i == len(s)-1 {
		return 0, 0, "", false
	}
	v, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, 0, "", false
	}
	factor, known := gr52bByteUnitFactor(s[i+1:])
	if !known {
		return 0, 0, "", false
	}
	return v * factor, v, s[i+1:], true
}

// gr52bAssertByteDisplay verifies the unit-boundary contract for a byte count:
// exact bytes below 1 KiB, a displayed value inside its unit, and a bounded
// rounding error above it.
func gr52bAssertByteDisplay(t *testing.T, n int64) float64 {
	t.Helper()
	s := formatByteSize(n)
	if n < 0 {
		if s != "—" {
			t.Fatalf("formatByteSize(%d) = %q, want em dash", n, s)
		}
		return 0
	}
	parsed, value, unit, ok := gr52bParseByteDisplay(s)
	if !ok {
		t.Fatalf("formatByteSize(%d) = %q, not parseable", n, s)
	}
	if n < 1024 {
		if want := fmt.Sprintf("%d B", n); s != want {
			t.Fatalf("formatByteSize(%d) = %q, want %q", n, s, want)
		}
		return parsed
	}
	factor, _ := gr52bByteUnitFactor(unit)
	if unit == "B" {
		t.Fatalf("formatByteSize(%d) = %q did not promote past bytes", n, s)
	}
	if value <= 0 || value >= 1024 {
		t.Fatalf("formatByteSize(%d) = %q displayed %v %s outside [0,1024)", n, s, value, unit)
	}
	if diff := math.Abs(parsed - float64(n)); diff > 0.005*factor+0.5 {
		t.Fatalf("formatByteSize(%d) = %q differs by %.6f bytes (tolerance %.6f)", n, s, diff, 0.005*factor+0.5)
	}
	return parsed
}

func TestBugPropertyDisplayByteSizeUnitBoundaries(t *testing.T) {
	values := []int64{0, 1, 1023, 1024, 1025}
	for _, factor := range []int64{1 << 10, 1 << 20, 1 << 30, 1 << 40, 1 << 50, 1 << 60} {
		for _, delta := range []int64{-2, -1, 0, 1, 2} {
			if v := factor + delta; v >= 0 {
				values = append(values, v)
			}
		}
	}
	values = append(values, math.MaxInt64-1, math.MaxInt64)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	deduped := values[:0]
	for _, v := range values {
		if len(deduped) == 0 || deduped[len(deduped)-1] != v {
			deduped = append(deduped, v)
		}
	}
	prev := math.Inf(-1)
	for _, n := range deduped {
		parsed := gr52bAssertByteDisplay(t, n)
		if parsed < prev {
			t.Fatalf("display decreased at %d: %v < %v", n, parsed, prev)
		}
		prev = parsed
	}
}

func FuzzDisplayByteSizeUnitBoundaries(f *testing.F) {
	for _, n := range []int64{
		-1, 0, 1, 1023, 1024, 1025,
		1<<20 - 1, 1 << 20, 1<<20 + 1,
		1 << 30, 1 << 40, 1 << 50, 1 << 60, math.MaxInt64,
	} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		parsed := gr52bAssertByteDisplay(t, n)
		if n < 0 || n == math.MaxInt64 {
			return
		}
		nextParsed, _, _, ok := gr52bParseByteDisplay(formatByteSize(n + 1))
		if !ok || parsed > nextParsed {
			t.Fatalf("display is not monotone at %d: %q then %q", n, formatByteSize(n), formatByteSize(n+1))
		}
	})
}
