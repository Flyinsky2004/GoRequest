package docedit

// GR52-B: property for a82f686 (the slash menu judges the caret's line).
//
// The fix made SlashQueryAt inspect the logical line holding the caret instead
// of the block's first line, and keep the menu closed while the caret is
// before the slash. The property below builds texts with exactly one known
// slash line plus slash-free prefix/suffix lines, then walks every byte caret
// position and asserts that only carets inside the slash line, at or after the
// slash, report the query.
//
// The task's build-level pass only compiles this test; the report lists the
// commands that run the seed corpus and a fuzz campaign.

import (
	"strings"
	"testing"
	"unicode"
)

// gr52bCheckSlashLine asserts slash-line locality for every caret position.
// slashLine is deliberately the only line that may contain a slash; prefix and
// suffix fixtures are built slash-free. An always-present line ending after
// slashLine keeps the line range unambiguous for carets on the newline bytes.
func gr52bCheckSlashLine(t *testing.T, prefix, slashLine, suffix, eol, wantQuery string, wantOK bool) {
	t.Helper()
	var b strings.Builder
	slashStart := 0
	if prefix != "" {
		b.WriteString(prefix)
		b.WriteString(eol)
		slashStart = b.Len()
	}
	b.WriteString(slashLine)
	slashIdx := strings.IndexByte(slashLine, '/')
	b.WriteString(eol)
	slashEnd := b.Len()
	b.WriteString(suffix)
	text := b.String()

	for caret := 0; caret <= len(text); caret++ {
		inLine := caret >= slashStart && caret < slashEnd
		wantQ, wantO := "", false
		if inLine && wantOK && slashIdx >= 0 && caret >= slashStart+slashIdx+1 {
			wantQ, wantO = wantQuery, true
		}
		gotQ, gotO := SlashQueryAt(text, caret)
		if gotQ != wantQ || gotO != wantO {
			t.Fatalf("SlashQueryAt(prefix=%q line=%q suffix=%q eol=%q, caret=%d) = %q,%v want %q,%v",
				prefix, slashLine, suffix, eol, caret, gotQ, gotO, wantQ, wantO)
		}
	}
}

func TestBugPropertySlashQueryAtUsesOnlyCaretsLine(t *testing.T) {
	eols := []string{"\n", "\r\n"}
	markers := []string{"", "- ", "* ", "1. ", "2) ", "  "}
	queries := []string{"h1", "标题 2", "request", "h-1_x", ""}
	prefixes := []string{"", "intro", "intro  second"}
	suffixes := []string{"", "after", "after  more"}

	for _, eol := range eols {
		for _, marker := range markers {
			for _, query := range queries {
				for _, prefix := range prefixes {
					for _, suffix := range suffixes {
						line := marker + "/" + query
						gr52bCheckSlashLine(t, prefix, line, suffix, eol, strings.TrimSpace(query), true)
					}
				}
			}
		}
	}

	// Paths, URLs, a second slash and non-slash lines must never trigger,
	// whichever line of the generated text holds the caret.
	invalidLines := []string{
		"plain line",
		"https://example.com/a",
		"/usr/local",
		"a/b",
		"//",
		"- //",
		"1. /x/y",
		"# /x",
		"```/x",
	}
	for _, eol := range eols {
		for _, prefix := range prefixes {
			for _, suffix := range suffixes {
				for _, line := range invalidLines {
					gr52bCheckSlashLine(t, prefix, line, suffix, eol, "", false)
				}
			}
		}
	}
}

// gr52bSlashLineFragment keeps prefix/suffix fixtures on one slash-free line.
func gr52bSlashLineFragment(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\r', '\n', '/':
			b.WriteByte('x')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// gr52bSlashQueryFragment keeps only runes SlashQueryLine accepts, so the
// generated line is a known-valid query unless the caller adds a slash.
func gr52bSlashQueryFragment(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == ' ', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	return b.String()
}

func FuzzSlashQueryAtLineLocality(f *testing.F) {
	f.Add("intro", "h2", "tail", uint8(0), uint8(0), uint8(1))
	f.Add("", "标题 2", "", uint8(1), uint8(1), uint8(1))
	f.Add("first", "", "", uint8(2), uint8(0), uint8(1))
	f.Add("first", "x", "after", uint8(3), uint8(0), uint8(0))
	f.Fuzz(func(t *testing.T, prefix, query, suffix string, markerIdx, eolIdx, validFlag uint8) {
		prefix = gr52bSlashLineFragment(prefix)
		suffix = gr52bSlashLineFragment(suffix)
		query = gr52bSlashQueryFragment(query)
		if len(prefix)+len(query)+len(suffix) > 1<<12 {
			t.Skip("inputs beyond the property budget")
		}
		markers := []string{"", "- ", "1. ", "  "}
		eols := []string{"\n", "\r\n"}
		line := markers[int(markerIdx)%len(markers)] + "/" + query
		wantOK := validFlag%2 == 1
		if !wantOK {
			line += "/"
		}
		gr52bCheckSlashLine(t, prefix, line, suffix, eols[int(eolIdx)%len(eols)], strings.TrimSpace(query), wantOK)
	})
}
