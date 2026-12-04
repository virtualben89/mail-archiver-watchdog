// Package textutil sanitises untrusted strings (everything that comes from the
// Mail-Archiver API or a remote error message) before they are logged or put
// into a Gotify message that the client renders as markdown.
package textutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits used across the program.
const (
	MaxName  = 120   // account names, e-mail addresses, ids, check names, statuses
	MaxTitle = 250   // a whole message title
	MaxBody  = 16384 // a whole message body, in bytes
)

const ellipsis = "…"

// Clean makes s safe for single-line plain text: invalid UTF-8 and all control
// characters (CR, LF, tab, ESC, ...) and Unicode line/paragraph separators
// become a space, surrounding space is trimmed, and the result is cut to at
// most max runes (the last one being "…" when something was cut). max <= 0
// means no length limit.
func Clean(s string, max int) string {
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	cut := false
	for _, r := range strings.ToValidUTF8(s, "\uFFFD") {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\u200e' || r == '\u200f' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			r = ' '
		}
		if max > 0 && n >= max {
			cut = true
			break
		}
		b.WriteRune(r)
		n++
	}
	out := strings.TrimSpace(b.String())
	if cut {
		out = trimToRunes(out, max-1) + ellipsis
	}
	return out
}

func trimToRunes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// Escape backslash-escapes the markdown metacharacters of an already cleaned
// single-line string, so that it renders as literal text inside a line.
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range s {
		switch r {
		case '\\', '`', '*', '_', '[', ']', '(', ')', '!', '<', '>', '#', '|', '~', '&', '{', '}':
			b.WriteByte('\\')
		case '-', '+':
			if i == 0 {
				b.WriteByte('\\')
			}
		case '.':
			// "1. " at the start would become a list item.
			if i > 0 && allDigits(s[:i]) && (i+1 == len(s) || s[i+1] == ' ') {
				b.WriteByte('\\')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// Text is Clean followed by Escape: a markdown-safe inline value.
func Text(s string, max int) string { return Escape(Clean(s, max)) }

// TruncateBytes cuts s to at most max bytes on a rune boundary and appends "…"
// when something was removed (the result may then be up to len("…") bytes over
// max only if max is tiny; for max >= 4 it never exceeds max).
func TruncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	keep := max - len(ellipsis)
	if keep < 0 {
		keep = 0
	}
	for keep > 0 && !utf8.RuneStart(s[keep]) {
		keep--
	}
	return s[:keep] + ellipsis
}
