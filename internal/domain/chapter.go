package domain

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// ParsedChapter holds normalized canonical chapter metadata extracted from a raw label.
type ParsedChapter struct {
	Kind          ChapterKind
	NumberNumeric float64
	NumberDisplay string
	Volume        string
	Title         string
}

var (
	volumePrefixRE  = regexp.MustCompile(`(?i)\b(?:vol(?:ume)?\.?|v|tome\.?)\s*(\d+(?:\.\d+)?)\b`)
	seasonPrefixRE  = regexp.MustCompile(`(?i)\b(?:season|s)\s*(\d+)\b`)
	chapterNumberRE = regexp.MustCompile(`(?i)(?:\b(?:ch(?:apter)?\.?|ep(?:isode)?\.?|c\.?)|#)\s*(\d+(?:[._-]\d+)?)\b`)
	bareNumberRE    = regexp.MustCompile(`\b(\d+(?:[._-]\d+)?)\b`)
	extraKeywordRE  = regexp.MustCompile(`(?i)\b(?:extra|omake|special|side\s+story|afterword|bonus)\b`)
	titleSepRE      = regexp.MustCompile(`^\s*[:\-–—|]+\s*`)
)

// ParseChapterLabel normalizes messy scanlator chapter labels ("Ch. 012.5 - Side Story",
// "Vol. 3 Chapter 12", "Prologue", "Oneshot", "Season 2 Ep. 1") into canonical fields.
// seasonOffset is added to main numeric chapters when a provider resets numbering per season.
func ParseChapterLabel(raw string, seasonOffset int) (ParsedChapter, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ParsedChapter{}, fmt.Errorf("%w: empty chapter label", ErrInvalidInput)
	}

	vol, rest := stripVolumePrefix(s)

	if special, ok := parseSpecialChapter(rest, vol); ok {
		return special, nil
	}

	return parseNumericChapter(raw, rest, vol, seasonOffset)
}

// FormatChapterNumber formats a canonical float64 chapter or volume number without trailing zeros.
func FormatChapterNumber(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")

	if s == "" || s == "-0" {
		return "0"
	}

	return s
}

// IsDecimalChapterNumber reports whether num has a non-zero fractional part (e.g. 169.5, 175.1, 175.99).
// Whole integers including 0 (Prologue / Ch. 0) return false.
func IsDecimalChapterNumber(num float64) bool {
	if math.IsNaN(num) || math.IsInf(num, 0) {
		return false
	}
	frac := math.Abs(num - math.Round(num))
	return frac > 1e-6
}

// EffectiveHideDecimalChapters resolves a series' 3-state override against the global default.
func EffectiveHideDecimalChapters(seriesOverride *bool, globalDefault bool) bool {
	if seriesOverride != nil {
		return *seriesOverride
	}
	return globalDefault
}

// IsChapterHiddenDecimal reports whether a chapter should be hidden/excluded from UI, monitoring,
// Wanted, Calendar, RSS, and automatic searches. Owned decimal chapters remain visible so files
// on disk are never silently orphaned.
func IsChapterHiddenDecimal(num float64, owned, hideDecimals bool) bool {
	return hideDecimals && !owned && IsDecimalChapterNumber(num)
}

func stripVolumePrefix(s string) (volume, rest string) {
	loc := volumePrefixRE.FindStringSubmatchIndex(s)
	if loc == nil {
		return "", s
	}

	vol := strings.TrimLeft(s[loc[2]:loc[3]], "0")
	if vol == "" {
		vol = "0"
	}

	return vol, strings.TrimSpace(s[:loc[0]] + " " + s[loc[1]:])
}

func parseSpecialChapter(s, vol string) (ParsedChapter, bool) {
	lower := strings.ToLower(s)

	if strings.Contains(lower, "oneshot") || strings.Contains(lower, "one-shot") || strings.Contains(lower, "one shot") {
		return ParsedChapter{
			Kind:          ChapterKindOneshot,
			NumberNumeric: 0,
			NumberDisplay: "Oneshot",
			Volume:        vol,
			Title:         cleanResidualTitle(s, "oneshot", "one-shot", "one shot"),
		}, true
	}

	if strings.Contains(lower, "prologue") && !chapterNumberRE.MatchString(s) {
		return ParsedChapter{
			Kind:          ChapterKindPrologue,
			NumberNumeric: 0,
			NumberDisplay: "Prologue",
			Volume:        vol,
			Title:         cleanResidualTitle(s, "prologue"),
		}, true
	}

	return ParsedChapter{}, false
}

func parseNumericChapter(raw, s, vol string, seasonOffset int) (ParsedChapter, error) {
	isExtra := extraKeywordRE.MatchString(strings.ToLower(s))

	// Remove season prefix before falling back to bare numbers so "Season 2" is not parsed as chapter 2.
	withoutSeason := seasonPrefixRE.ReplaceAllString(s, " ")

	numStr, tail := extractChapterNumber(withoutSeason)
	if numStr == "" {
		if isExtra {
			return ParsedChapter{
				Kind:          ChapterKindExtra,
				NumberNumeric: 0,
				NumberDisplay: "Extra",
				Volume:        vol,
				Title:         strings.TrimSpace(s),
			}, nil
		}

		return ParsedChapter{}, fmt.Errorf("%w: could not parse chapter number from %q", ErrInvalidInput, raw)
	}

	val, err := parseChapterFloat(numStr)
	if err != nil {
		return ParsedChapter{}, err
	}

	kind := ChapterKindMain
	if isExtra && val == math.Trunc(val) {
		kind = ChapterKindExtra
	} else if seasonOffset > 0 {
		val += float64(seasonOffset)
	}

	return ParsedChapter{
		Kind:          kind,
		NumberNumeric: val,
		NumberDisplay: FormatChapterNumber(val),
		Volume:        vol,
		Title:         strings.TrimSpace(titleSepRE.ReplaceAllString(tail, "")),
	}, nil
}

func parseChapterFloat(numStr string) (float64, error) {
	normalized := strings.NewReplacer("_", ".", "-", ".").Replace(numStr)

	val, err := strconv.ParseFloat(normalized, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, fmt.Errorf("%w: invalid chapter number %q", ErrInvalidInput, numStr)
	}

	return math.Round(val*1000) / 1000, nil
}

func extractChapterNumber(s string) (numStr, tail string) {
	if loc := chapterNumberRE.FindStringSubmatchIndex(s); loc != nil {
		return s[loc[2]:loc[3]], strings.TrimSpace(s[loc[1]:])
	}

	if loc := bareNumberRE.FindStringSubmatchIndex(s); loc != nil {
		return s[loc[2]:loc[3]], strings.TrimSpace(s[loc[1]:])
	}

	return "", ""
}

func cleanResidualTitle(raw string, tokens ...string) string {
	out := raw
	for _, tok := range tokens {
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(tok) + `\b`)
		out = re.ReplaceAllString(out, "")
	}

	return strings.TrimSpace(titleSepRE.ReplaceAllString(out, ""))
}
