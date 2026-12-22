package desktop

import (
	"strings"

	"github.com/egoist/mygo/ui/editor"
)

// This file is the language half of the canvas code block (GR64): the fixed
// catalog behind its picker, the labels that separate a language's name from
// the fence identifier written to the Markdown, and the pure source edit that
// rewrites only the opening fence's language token.

// docCodeLanguageEntry is one choice of the code block's language control.
// Token is the stable, space-free identifier written after the opening fence;
// Name is the label shown to the user. The display names are the lexers' own
// names, which read the same in Chinese and English.
type docCodeLanguageEntry struct {
	Token string
	Name  string
}

// docCodeLanguageCatalog lists the common API-document languages MyGo has a
// lexer for, in menu order. Every token must resolve through
// editor.LanguageNamed, which is what actually colors the block; the catalog
// only decides what the picker offers and what it writes.
var docCodeLanguageCatalog = []docCodeLanguageEntry{
	{"json", "JSON"},
	{"go", "Go"},
	{"javascript", "JavaScript"},
	{"typescript", "TypeScript"},
	{"python", "Python"},
	{"sql", "SQL"},
	{"html", "HTML"},
	{"yaml", "YAML"},
	{"shell", "Shell"},
	{"xml", "XML"},
	{"css", "CSS"},
	{"markdown", "Markdown"},
}

// docCodePlainLabel is the localized name of the plain-text choice. It is an
// entry, never a fence token: clearing a language removes it, or writes the
// explicit "text" marker when attributes follow it.
func docCodePlainLabel(english bool) string {
	if english {
		return "Plain text"
	}
	return "纯文本"
}

// docCodeLanguageControlLabel is the accessible name of one block's picker.
// The block's own language keeps two controls in one document distinguishable.
func docCodeLanguageControlLabel(english bool, display string) string {
	if english {
		return "Code language: " + display
	}
	return "代码语言：" + display
}

// docCodeLanguageDisplay returns the label for the fence token: plain text
// for no token or an explicit text marker, the lexer's own name for a language
// MyGo knows (including aliases such as golang or ts), and the token verbatim
// for an unknown one, so an unrecognized label is never silently rewritten.
func docCodeLanguageDisplay(token string, english bool) string {
	switch strings.ToLower(token) {
	case "", "text", "plain", "plaintext":
		return docCodePlainLabel(english)
	}
	if lang := editor.LanguageNamed(token); lang != nil {
		return lang.Name
	}
	return token
}

// docCodeLanguageMenu returns the picker's options, languages first and the
// plain-text entry last. Every label is unique, so a choice maps back through
// docCodeLanguageToken without ambiguity.
func docCodeLanguageMenu(english bool) []string {
	out := make([]string, 0, len(docCodeLanguageCatalog)+1)
	for _, option := range docCodeLanguageCatalog {
		out = append(out, option.Name)
	}
	return append(out, docCodePlainLabel(english))
}

// docCodeLanguageToken maps a chosen menu label back to the fence token. Only
// this catalog's tokens (or the empty plain-text token) are ever written, so
// raw user text can never become a language label.
func docCodeLanguageToken(label string, english bool) (string, bool) {
	if label == docCodePlainLabel(english) {
		return "", true
	}
	for _, option := range docCodeLanguageCatalog {
		if option.Name == label {
			return option.Token, true
		}
	}
	return "", false
}

// docCodeLanguageCanonical returns the catalog token whose lexer is the one
// token names, so aliases (js, golang, sh, yml, ...) select their canonical
// option.
func docCodeLanguageCanonical(token string) (string, bool) {
	lang := editor.LanguageNamed(token)
	if lang == nil {
		return "", false
	}
	for _, option := range docCodeLanguageCatalog {
		if editor.LanguageNamed(option.Token) == lang {
			return option.Token, true
		}
	}
	return "", false
}

// docCodeFence is the parsed opening fence line of a code block source.
// info is the text after the fence run, exactly as written, so replacing only
// it preserves every other byte of the line.
type docCodeFence struct {
	indent int
	marker byte
	length int
	info   string
}

// docCodeFenceLine parses the opening fence the way docCodeLanguage does, and
// additionally requires a real fence: at most three leading spaces, a run of
// at least three backticks or tildes, and no backtick in a backtick fence's
// info string, as CommonMark requires. Indented code blocks, rules and plain
// text do not qualify, so they stay read-only and are never restructured.
func docCodeFenceLine(source string) (docCodeFence, bool) {
	line := source
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSuffix(line, "\r")
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	if indent > 3 || len(trimmed) < 3 {
		return docCodeFence{}, false
	}
	marker := trimmed[0]
	if marker != '`' && marker != '~' {
		return docCodeFence{}, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == marker {
		n++
	}
	if n < 3 {
		return docCodeFence{}, false
	}
	info := trimmed[n:]
	if marker == '`' && strings.ContainsRune(info, '`') {
		return docCodeFence{}, false
	}
	return docCodeFence{indent: indent, marker: marker, length: n, info: info}, true
}

// docCodeFenceTokenOK reports whether lang can be written into a fence's info
// string: empty for plain text, else a bounded run without whitespace, control
// characters or fence characters. The picker only passes catalog tokens; this
// keeps the pure edit safe for any caller.
func docCodeFenceTokenOK(lang string) bool {
	if lang == "" {
		return true
	}
	if len(lang) > 32 {
		return false
	}
	for i := 0; i < len(lang); i++ {
		c := lang[i]
		if c <= ' ' || c == 0x7f || c == '`' || c == '~' {
			return false
		}
	}
	return true
}

// docCodeWithLanguage returns source with only its opening fence's language
// token replaced by lang: "" clears it (plain text), anything else writes that
// identifier. The fence run, indentation, line endings, added info (such as
// title=…) and the whole body stay byte for byte. It reports false for a
// source that is not a fenced code block, an invalid token, or a request that
// changes nothing, and it never guesses at a malformed fence.
//
// Clearing a language that still has info cannot simply delete the token: the
// first attribute would then read as the new language. The explicit text
// marker keeps it an attribute, and docCodeLanguage reports "text", which has
// no lexer, so the block stays plain and highlighted nothing.
func docCodeWithLanguage(source, lang string) (string, bool) {
	if !docCodeFenceTokenOK(lang) {
		return "", false
	}
	fence, ok := docCodeFenceLine(source)
	if !ok {
		return "", false
	}
	info := fence.info
	trimmed := strings.TrimLeft(info, " \t")
	gap := len(info) - len(trimmed)
	token := trimmed
	if i := strings.IndexAny(token, " \t"); i >= 0 {
		token = trimmed[:i]
	}
	rest := trimmed[len(token):]

	var newInfo string
	switch {
	case lang == "":
		// The explicit text marker is already plain text, with or without
		// attributes; rewriting it would only dirty the document.
		if token == "" || strings.EqualFold(token, "text") {
			return "", false
		}
		if strings.TrimSpace(rest) != "" {
			// Keep the original gap between the fence run and the info so
			// the line changes only where the language was.
			newInfo = info[:gap] + "text" + rest
		} else {
			newInfo = ""
		}
	case token == lang:
		return "", false
	case token == "":
		newInfo = info + lang
	default:
		newInfo = info[:gap] + lang + rest
	}
	if newInfo == info {
		return "", false
	}

	// The opening line content ends after its info string; any CR, the
	// newline and everything below stay untouched.
	contentEnd := fence.indent + fence.length + len(info)
	var b strings.Builder
	b.Grow(len(source) + len(newInfo) - len(info))
	b.WriteString(source[:fence.indent])
	b.WriteString(strings.Repeat(string(fence.marker), fence.length))
	b.WriteString(newInfo)
	b.WriteString(source[contentEnd:])
	return b.String(), true
}
