package domain

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	bracketedTagRE   = regexp.MustCompile(`[\[\(][^\]\)]{1,40}[\]\)]`)
	scanSuffixRE     = regexp.MustCompile(`(?i)\s*[-–—|]\s*(?:[a-z0-9]+\s+){0,2}(?:scans?|scanlations?|comics?)\s*$`)
	nonSlugRE        = regexp.MustCompile(`[^a-z0-9]+`)
	illegalPathChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)
	multiSpaceRE     = regexp.MustCompile(`\s{2,}`)
	extraLatinRepl   = map[rune]string{'æ': "ae", 'œ': "oe", 'ß': "ss", 'ø': "o", 'đ': "d", 'ł': "l", 'ı': "i"}
)

// NormalizeTitle applies Unicode NFKC normalization, strips scanlator bracket tags and trailing
// "- Scans" suffixes, folds accents/case, and collapses punctuation for alias matching and search.
func NormalizeTitle(raw string) string {
	s := strings.TrimSpace(norm.NFKC.String(raw))
	if s == "" {
		return ""
	}

	s = bracketedTagRE.ReplaceAllString(s, " ")
	s = scanSuffixRE.ReplaceAllString(s, " ")
	s = foldDiacritics(strings.ToLower(s))

	var b strings.Builder
	b.Grow(len(s))

	prevSpace := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}

	return strings.TrimSpace(b.String())
}

// Slugify converts a title into a lowercase URL-safe ASCII slug.
func Slugify(raw string) string {
	folded := foldDiacritics(strings.ToLower(strings.TrimSpace(norm.NFKC.String(raw))))
	slug := nonSlugRE.ReplaceAllString(folded, "-")
	slug = strings.Trim(slug, "-")

	if slug == "" {
		return "series"
	}

	if len(slug) > 96 {
		slug = strings.TrimRight(slug[:96], "-")
	}

	return slug
}

// SanitizePathSegment strips filesystem-illegal characters and path traversal markers from a single folder or filename segment.
func SanitizePathSegment(raw string) string {
	s := strings.TrimSpace(norm.NFKC.String(raw))
	s = illegalPathChars.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "..", "")
	s = multiSpaceRE.ReplaceAllString(s, " ")
	s = strings.Trim(s, " .")

	if s == "" {
		return "Unknown"
	}

	runes := []rune(s)
	if len(runes) > 180 {
		s = strings.TrimRight(string(runes[:180]), " .")
	}

	return s
}

func foldDiacritics(s string) string {
	decomposed := norm.NFD.String(s)

	var b strings.Builder
	b.Grow(len(decomposed))

	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}

		if repl, ok := extraLatinRepl[r]; ok {
			b.WriteString(repl)
			continue
		}

		b.WriteRune(r)
	}

	return norm.NFC.String(b.String())
}
