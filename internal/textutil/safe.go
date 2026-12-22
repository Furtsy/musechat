// Package textutil keeps untrusted server and model text safe for a terminal.
package textutil

import (
	"strings"
	"unicode/utf8"
)

const (
	c1Start     = 0x7f // DEL and the C1 controls end at c1End
	c1End       = 0x9f
	bidiEmbed   = 0x202a // LRE..RLO
	bidiEmbedTo = 0x202e
	bidiIso     = 0x2066 // LRI..PDI
	bidiIsoTo   = 0x2069
)

// keep reports whether r may reach the terminal. Only newline and tab are
// allowed; a carriage return could overwrite already printed text, and bidi
// overrides are dropped too.
func keep(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return true
	case r < 0x20, r >= c1Start && r <= c1End:
		return false
	case r >= bidiEmbed && r <= bidiEmbedTo, r >= bidiIso && r <= bidiIsoTo:
		return false
	}
	return true
}

// Safe removes terminal control characters while preserving normal layout
// characters, so replies cannot change the title, clipboard or cursor through
// ANSI/OSC sequences. Invalid UTF-8 becomes U+FFFD. Clean input is returned
// as is, without allocating.
func Safe(value string) string {
	for i, r := range value {
		if keep(r) && r != utf8.RuneError {
			continue
		}
		var out strings.Builder
		out.Grow(len(value))
		out.WriteString(value[:i])
		for _, r := range value[i:] {
			if keep(r) {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	return value
}

// SingleLine is Safe with every run of whitespace, newlines included,
// collapsed to one space and the ends trimmed.
func SingleLine(value string) string {
	return strings.Join(strings.Fields(Safe(value)), " ")
}

// TruncateRunes cuts text to at most limit runes without splitting one.
func TruncateRunes(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}
