package textutil

import (
	"strings"
	"unicode"
)

const maxSlugRunes = 40

// windowsReserved are device names Windows refuses as file names, with or
// without an extension.
var windowsReserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// Slug turns free text into a file-name-safe fragment: lower-case letters and
// digits of any script joined by single hyphens, at most 40 runes. Separators,
// dots and control characters never survive, so the result cannot traverse
// directories. It returns fallback when nothing usable remains.
func Slug(text, fallback string) string {
	var b strings.Builder
	runes := 0
	pendingHyphen := false
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			pendingHyphen = b.Len() > 0
			continue
		}
		if runes == maxSlugRunes {
			break
		}
		if pendingHyphen {
			b.WriteByte('-')
			runes++
			pendingHyphen = false
			if runes == maxSlugRunes {
				break
			}
		}
		b.WriteRune(unicode.ToLower(r))
		runes++
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" {
		return fallback
	}
	if windowsReserved[slug] {
		return "_" + slug
	}
	return slug
}
