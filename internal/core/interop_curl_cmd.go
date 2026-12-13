package core

import (
	"errors"
	"fmt"
	"strings"
)

// Windows "Copy as cURL (cmd)" lexing.
//
// Chrome/Edge on Windows emit one cmd.exe command line such as:
//
//	curl --url ^"https://example.invalid/a?x=1^&y=2^" ^
//	  -H ^"accept: */*^" ^
//	  -H ^"sec-ch-ua: ^\^"Chromium^\^";v=^\^"158^\^"^" ^
//	  --data-raw ^"^{^\^"k^\^":1^}^"
//
// Two escaping layers compose here. cmd.exe removes one caret layer: "^X"
// makes X literal, "^^" is a literal caret, and a caret right before a line
// break continues the command; single quotes and backslashes are ordinary
// bytes. The target program then parses its argv with CommandLineToArgvW rules:
// runs of backslashes before a double quote follow the 2n/2n+1 rule, and a
// double quote toggles quoted mode where whitespace no longer separates
// arguments. The POSIX lexer interprets carets and backslashes with shell
// semantics, so this decoder runs only when the input carries an unambiguous
// cmd.exe marker. Everything else keeps the byte-for-byte POSIX path.

// looksLikeWindowsCmdCURL reports whether src contains a reliable cmd.exe
// signal outside any quoted region:
//
//   - "^" immediately followed by a real line break (cmd line continuation), or
//   - "^\"" starting a token, or right after "=" of a long option value,
//     which is how Chrome escapes every argument quote.
//
// Carets inside POSIX single quotes, double quotes, ANSI-C quotes, or inside a
// comment are ordinary data and never trigger cmd decoding, so shell regexes
// and single-quoted payloads cannot be mistaken for cmd syntax.
func looksLikeWindowsCmdCURL(src string) bool {
	inToken := false
	inSingle := false
	inDouble := false
	inAnsi := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
			}
			continue
		case inAnsi:
			if ch == '\\' && i+1 < len(src) {
				i++
				continue
			}
			if ch == '\'' {
				inAnsi = false
			}
			continue
		case inDouble:
			if ch == '\\' && i+1 < len(src) {
				switch src[i+1] {
				case '\n', '"', '\\', '$', '`':
					i++
					continue
				}
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}

		switch ch {
		case '^':
			if i+1 >= len(src) {
				continue
			}
			next := src[i+1]
			if next == '\n' || next == '\r' {
				return true
			}
			if next == '"' && (!inToken || (i > 0 && src[i-1] == '=')) {
				return true
			}
			inToken = true
		case '\'':
			inToken = true
			inSingle = true
		case '"':
			inToken = true
			inDouble = true
		case '$':
			if i+1 < len(src) && src[i+1] == '\'' {
				inToken = true
				inAnsi = true
				i++
				continue
			}
			inToken = true
		case '\\':
			if i+1 < len(src) {
				if src[i+1] == '\n' {
					i++
					continue
				}
				i++
			}
			inToken = true
		case '#':
			if !inToken {
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			inToken = true
		case ' ', '\t', '\n', '\r':
			inToken = false
		default:
			inToken = true
		}
	}
	return false
}

// cmdCURLLexer feeds cmd-unescaped bytes into a CommandLineToArgvW-style
// accumulator, so a single left-to-right scan performs both decoding layers
// without materializing an intermediate string or unescaping twice.
type cmdCURLLexer struct {
	tokens      []string
	cur         strings.Builder
	inToken     bool // current argument has begun (quotes count, so "" survives)
	inQuotes    bool // CommandLineToArgvW quote mode
	cmdQuoted   bool // raw cmd.exe double-quote region: carets are literal there
	backslashes int  // argv-layer backslashes awaiting a possible quote
}

func (l *cmdCURLLexer) writeBackslashes(n int) {
	for i := 0; i < n; i++ {
		l.cur.WriteByte('\\')
	}
}

// emit applies the argv layer to one cmd-unescaped byte.
func (l *cmdCURLLexer) emit(ch byte) {
	switch ch {
	case '\\':
		l.backslashes++
		l.inToken = true
	case '"':
		n := l.backslashes
		l.backslashes = 0
		l.writeBackslashes(n / 2)
		if n%2 == 1 {
			l.cur.WriteByte('"')
		} else {
			l.inQuotes = !l.inQuotes
		}
		l.inToken = true
	default:
		l.writeBackslashes(l.backslashes)
		l.backslashes = 0
		l.cur.WriteByte(ch)
		l.inToken = true
	}
}

func (l *cmdCURLLexer) endToken() {
	l.writeBackslashes(l.backslashes)
	l.backslashes = 0
	if !l.inToken {
		return
	}
	l.tokens = append(l.tokens, l.cur.String())
	l.cur.Reset()
	l.inToken = false
}

func isCmdCURLSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

// tokenizeCURLCmd decodes a cmd.exe command line in one pass. It returns the
// same tuple as tokenizeCURL so ParseCURLCommand keeps its existing contract.
func tokenizeCURLCmd(src string) (tokens []string, losses []LossItem, blocked bool, err error) {
	l := &cmdCURLLexer{}
	// Operators abort the scan immediately, so a later quote-balance error
	// would only mask the block that actually stopped parsing.
	blockedByOperator := false

	blockWith := func(message string) {
		blocked = true
		losses = append(losses, LossItem{
			Code:     "curl-shell-construct-blocked",
			Severity: LossBlocked,
			Message:  message,
		})
	}

scan:
	for i := 0; i < len(src); {
		ch := src[i]

		if l.cmdQuoted {
			// cmd.exe does not process carets inside real double quotes; the
			// target program still applies CommandLineToArgvW rules.
			if ch == '"' {
				l.cmdQuoted = false
				l.emit('"')
				i++
				continue
			}
			if isCmdCURLSpace(ch) && !l.inQuotes {
				l.endToken()
			} else {
				l.emit(ch)
			}
			i++
			continue
		}

		if isCmdCURLSpace(ch) {
			if l.inQuotes {
				l.emit(ch)
			} else {
				l.endToken()
			}
			i++
			continue
		}

		switch ch {
		case '^':
			if i+1 >= len(src) {
				return nil, losses, true, errors.New("dangling cmd escape '^' at end of curl command")
			}
			next := src[i+1]
			if next == '\n' || next == '\r' {
				// Syntactic line continuation: the caret and the real line
				// break disappear; surrounding whitespace still separates.
				i += 2
				if next == '\r' && i < len(src) && src[i] == '\n' {
					i++
				}
				continue
			}
			if (next == ' ' || next == '\t') && !l.inQuotes {
				// Chrome writes " ^" before every continuation line. A paste
				// control that folds newlines into spaces leaves an isolated
				// caret between arguments; drop the marker, keep the gap.
				i++
				continue
			}
			i += 2
			l.emit(next)
			continue
		case '"':
			l.cmdQuoted = true
			l.emit('"')
			i++
			continue
		case '&', '|', '<', '>':
			blockWith(fmt.Sprintf("unescaped cmd operator %q is blocked; import only accepts a single caret-escaped cURL invocation without chaining, pipes, or redirections", string(ch)))
			blockedByOperator = true
			break scan
		case '`':
			// Keep scanning, like the POSIX lexer, so the quote balance stays
			// meaningful; the value itself is preserved only as inert data.
			blockWith("shell command substitution (`...`) is blocked; GoRequest never invokes a shell")
			l.emit(ch)
			i++
			continue
		case '$':
			if i+1 < len(src) && src[i+1] == '(' {
				blockWith("shell command substitution ($(...)) is blocked; GoRequest never invokes a shell")
				l.emit(ch)
				i++
				continue
			}
			l.emit(ch)
			i++
			continue
		default:
			l.emit(ch)
			i++
		}
	}

	if !blockedByOperator && (l.cmdQuoted || l.inQuotes) {
		return nil, losses, true, errors.New("unterminated quote in curl command")
	}
	l.endToken()
	return l.tokens, losses, blocked, nil
}
