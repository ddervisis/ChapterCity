package domain

import (
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// DefaultChapterNamingTemplate is the default file naming pattern for individual chapters.
const DefaultChapterNamingTemplate = "{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz"

// DefaultVolumeNamingTemplate is the default file naming pattern for collected volumes.
const DefaultVolumeNamingTemplate = "{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz"

// NamingContext holds the values interpolated into a Library naming template.
type NamingContext struct {
	SeriesTitle   string
	VolumeNumber  *float64
	ChapterNumber *float64
	ChapterTitle  string
	Group         string
	Language      string
	Extension     string // e.g. "cbz"; defaults to "cbz"
}

var (
	tokenRE        = regexp.MustCompile(`\{([A-Za-z ]+?)(?::(0+))?\}`)
	emptyVolRE     = regexp.MustCompile(`(?i)\bVol\.?\s*(?:\s|$)`)
	emptyBracketRE = regexp.MustCompile(`\[\s*\]|\(\s*\)`)
	trailingDashRE = regexp.MustCompile(`(?:\s*[-–—]\s*)+$`)
	leadingDashRE  = regexp.MustCompile(`^(?:\s*[-–—]\s*)+`)
)

// RenderNamingTemplate renders a Library naming template into a clean relative slash-separated path.
// Every path segment is sanitized to prevent illegal filename characters or path traversal.
func RenderNamingTemplate(template string, ctx NamingContext) string {
	tmpl := strings.TrimSpace(template)
	if tmpl == "" {
		tmpl = DefaultChapterNamingTemplate
	}

	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ctx.Extension)), ".")
	if ext == "" {
		ext = "cbz"
	}

	rendered := tokenRE.ReplaceAllStringFunc(tmpl, func(match string) string {
		return interpolateNamingToken(match, ctx)
	})

	segments := strings.Split(strings.ReplaceAll(rendered, "\\", "/"), "/")
	cleanSegments := make([]string, 0, len(segments))

	for i, seg := range segments {
		clean := cleanNamingSegment(seg, i == len(segments)-1, ext)
		if clean != "" {
			cleanSegments = append(cleanSegments, clean)
		}
	}

	return path.Clean(strings.Join(cleanSegments, "/"))
}

func interpolateNamingToken(match string, ctx NamingContext) string {
	parts := tokenRE.FindStringSubmatch(match)
	if len(parts) < 2 {
		return ""
	}

	key := strings.ToLower(strings.TrimSpace(parts[1]))
	padWidth := len(parts[2])

	switch key {
	case "series title":
		return SanitizePathSegment(ctx.SeriesTitle)
	case "volume":
		return formatOptionalNumber(ctx.VolumeNumber, padWidth)
	case "chapter":
		return formatOptionalNumber(ctx.ChapterNumber, padWidth)
	case "chapter title":
		return sanitizeOptionalText(ctx.ChapterTitle)
	case "group":
		return sanitizeOptionalText(ctx.Group)
	case "language":
		return SanitizePathSegment(NormalizeLanguage(ctx.Language))
	default:
		return ""
	}
}

func formatOptionalNumber(v *float64, padWidth int) string {
	if v == nil {
		return ""
	}

	return formatPaddedNumber(*v, padWidth)
}

func sanitizeOptionalText(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}

	return SanitizePathSegment(s)
}

func cleanNamingSegment(seg string, isLast bool, ext string) string {
	if isLast {
		seg = stripKnownExtension(seg)
	}

	seg = emptyVolRE.ReplaceAllString(seg, "")
	seg = emptyBracketRE.ReplaceAllString(seg, "")
	seg = multiSpaceRE.ReplaceAllString(seg, " ")
	seg = trailingDashRE.ReplaceAllString(seg, "")
	seg = leadingDashRE.ReplaceAllString(seg, "")
	seg = SanitizePathSegment(seg)

	if isLast {
		return seg + "." + ext
	}

	return seg
}

func stripKnownExtension(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, ext := range []string{".cbz", ".cbr", ".epub", ".pdf", ".zip"} {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(name[:len(name)-len(ext)])
		}
	}

	return name
}

func formatPaddedNumber(v float64, width int) string {
	rounded := math.Round(v*1000) / 1000
	intPart := int64(math.Trunc(rounded))
	frac := rounded - float64(intPart)

	intStr := strconv.FormatInt(intPart, 10)
	if width > len(intStr) {
		intStr = strings.Repeat("0", width-len(intStr)) + intStr
	}

	if math.Abs(frac) < 1e-9 {
		return intStr
	}

	formatted := FormatChapterNumber(rounded)
	if dot := strings.IndexByte(formatted, '.'); dot >= 0 {
		return intStr + formatted[dot:]
	}

	return intStr
}
