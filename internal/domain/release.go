package domain

import (
	"regexp"
	"strconv"
	"strings"
)

// ParsedRelease captures structured metadata extracted from a torrent/usenet release title or archive filename.
type ParsedRelease struct {
	RawTitle         string
	SeriesTitle      string
	IsVolumePack     bool
	IsComplete       bool
	UsedDashFallback bool
	SeasonNumber     *int
	VolumeStart      *float64
	VolumeEnd        *float64
	ChapterKind      ChapterKind
	ChapterStart     *float64
	ChapterEnd       *float64
	QualityTier      QualityTier
	LanguageCode     string
	ScanlatorGroup   string
	FileExtension    string
}

var (
	releaseExtRE        = regexp.MustCompile(`(?i)\.(cbz|cbr|epub|pdf|zip|rar)$`)
	bracketTokenRE      = regexp.MustCompile(`\[([^\]]{1,64})\]|\(([^\)]{1,64})\)`)
	volumeRangeRE       = regexp.MustCompile(`(?i)\b(?:vol(?:umes?|s)?\.?|v|tomes?\.?)\s*(\d+(?:\.\d+)?)\s*[-–—~]\s*(?:vol(?:ume)?\.?|v|tome\.?)?\s*(\d+(?:\.\d+)?)\b`)
	singleVolumeRE      = regexp.MustCompile(`(?i)\b(?:vol(?:ume)?\.?|v|tome\.?)\s*(\d+(?:\.\d+)?)\b`)
	chapterRangeRE      = regexp.MustCompile(`(?i)(?:\b(?:ch(?:apters?|s)?\.?|c\.?|ep(?:isodes?)?\.?)|#)\s*(\d+(?:\.\d+)?)\s*[-–—~]\s*(?:ch(?:apter)?\.?|c\.?|#)?\s*(\d+(?:\.\d+)?)\b`)
	singleChapterRE     = regexp.MustCompile(`(?i)(?:\b(?:ch(?:apter)?\.?|c\.?|ep(?:isode)?\.?)|#)\s*(\d+(?:\.\d+)?)\b`)
	dashChapterRangeRE  = regexp.MustCompile(`(?:^|\s)[-–—]\s*(\d+(?:\.\d+)?)\s*[-–—~]\s*(\d+(?:\.\d+)?)(?:\s|$)`)
	dashSingleChapterRE = regexp.MustCompile(`(?:^|\s)[-–—]\s*(\d+(?:\.\d+)?)(?:\s|$)`)
	seasonNumberRE      = regexp.MustCompile(`(?i)\b(?:season|s)\s*(\d+)\b`)
	completeKeywordRE   = regexp.MustCompile(`(?i)\b(?:complete|batch|omnibus|box\s*set)\b`)
	officialMarkerRE    = regexp.MustCompile(`(?i)\b(?:digital|yen\s*press|ize\s*press|seven\s*seas|viz(?:\s*media)?|kodansha|kobo|comixology|kindle|bookwalker|azuki|j-?novel(?:\s*club)?|square\s*enix|dark\s*horse|tokyopop|vertical|one\s*peace(?:\s*books)?|denpa|udon|sublime|cross\s*infinite|ablaze|kaiten|ghost\s*ship|steamship|inklore|webtoon\s*unscrolled|panini|altraverse|carlsen|gl[eé]nat|ki-?oon|kurokawa|delcourt|pika|kana|norma|ivrea|d&c\s*(?:webtoon|media)|tapas|tappytoon|manta|lezhin|comikey|official)\b`)
	rawMarkerRE         = regexp.MustCompile(`(?i)\b(?:raws?|jp\s*raw|kr\s*raw|cn\s*raw)\b`)
	formatNoiseRE       = regexp.MustCompile(`(?i)^(?:cbz|cbr|pdf|epub|zip|rar|digital|hq|web|webtoon|web-dl|manga|manhwa|manhua|ongoing|complete|completed|batch|fixed|v\d+|raw|raws|\d{4}|\d{4}-\d{4})$`)
	trailingSepRE       = regexp.MustCompile(`[\s\-–—_|.]+$`)
	unbracketedLangRE   = regexp.MustCompile(`(?i)\b(spanish|french|german|portuguese|italian|russian|polish|turkish|indonesian|vietnamese|thai|arabic|japanese|korean|chinese|english)\b`)
)

// ParseReleaseTitle deterministically extracts series title, volume/chapter ranges, quality tier,
// language code, and scanlator group from a release name or archive filename.
func ParseReleaseTitle(raw string) ParsedRelease {
	res := ParsedRelease{
		RawTitle:     strings.TrimSpace(raw),
		ChapterKind:  ChapterKindMain,
		LanguageCode: "en",
	}

	work := res.RawTitle
	if m := releaseExtRE.FindStringSubmatch(work); m != nil {
		res.FileExtension = strings.ToLower(m[1])
		work = strings.TrimSpace(work[:len(work)-len(m[0])])
	}

	lang, group := extractBracketMetadata(work)
	if lang != "" {
		res.LanguageCode = lang
	}
	res.ScanlatorGroup = group

	cleaned := strings.TrimSpace(bracketTokenRE.ReplaceAllString(work, " "))
	firstCut := len(cleaned)
	firstCut = minCut(firstCut, parseVolumeRange(cleaned, &res))
	firstCut = minCut(firstCut, parseChapterRange(cleaned, &res))
	firstCut = minCut(firstCut, parseSeasonAndComplete(cleaned, &res))
	if res.VolumeStart == nil && res.ChapterStart == nil {
		if dashCut := parseDashChapterFallback(cleaned, &res); dashCut >= 0 {
			res.UsedDashFallback = true
			firstCut = minCut(firstCut, dashCut)
		}
	}
	if lang == "" {
		firstCut = minCut(firstCut, parseUnbracketedLanguage(cleaned, &res))
	}

	res.ChapterKind = detectReleaseChapterKind(cleaned, res.ChapterStart != nil)
	if res.VolumeStart != nil && res.ChapterStart == nil {
		res.IsVolumePack = true
	}

	seriesPart := trailingSepRE.ReplaceAllString(strings.TrimSpace(cleaned[:firstCut]), "")
	res.SeriesTitle = strings.TrimSpace(multiSpaceRE.ReplaceAllString(seriesPart, " "))
	res.QualityTier = classifyQualityTier(res.RawTitle, res.IsVolumePack || res.IsComplete)

	return res
}

func minCut(current, candidate int) int {
	if candidate >= 0 && candidate < current {
		return candidate
	}

	return current
}

func parseVolumeRange(cleaned string, res *ParsedRelease) int {
	if loc := volumeRangeRE.FindStringSubmatchIndex(cleaned); loc != nil {
		vStart, err1 := strconv.ParseFloat(cleaned[loc[2]:loc[3]], 64)
		vEnd, err2 := strconv.ParseFloat(cleaned[loc[4]:loc[5]], 64)
		if err1 == nil && err2 == nil {
			res.VolumeStart = &vStart
			res.VolumeEnd = &vEnd
			res.IsVolumePack = true
			return loc[0]
		}
	}

	if loc := singleVolumeRE.FindStringSubmatchIndex(cleaned); loc != nil {
		if vNum, err := strconv.ParseFloat(cleaned[loc[2]:loc[3]], 64); err == nil {
			res.VolumeStart = &vNum
			res.VolumeEnd = &vNum
			return loc[0]
		}
	}

	return -1
}

func parseChapterRange(cleaned string, res *ParsedRelease) int {
	return parseChapterPatterns(cleaned, res, chapterRangeRE, singleChapterRE)
}

func parseDashChapterFallback(cleaned string, res *ParsedRelease) int {
	return parseChapterPatterns(cleaned, res, dashChapterRangeRE, dashSingleChapterRE)
}

func parseChapterPatterns(cleaned string, res *ParsedRelease, rangeRE, singleRE *regexp.Regexp) int {
	if loc := rangeRE.FindStringSubmatchIndex(cleaned); loc != nil {
		cStart, err1 := strconv.ParseFloat(cleaned[loc[2]:loc[3]], 64)
		cEnd, err2 := strconv.ParseFloat(cleaned[loc[4]:loc[5]], 64)
		if err1 == nil && err2 == nil {
			res.ChapterStart = &cStart
			res.ChapterEnd = &cEnd
			return loc[0]
		}
	}

	if loc := singleRE.FindStringSubmatchIndex(cleaned); loc != nil {
		if cNum, err := strconv.ParseFloat(cleaned[loc[2]:loc[3]], 64); err == nil {
			res.ChapterStart = &cNum
			res.ChapterEnd = &cNum
			return loc[0]
		}
	}

	return -1
}

func parseSeasonAndComplete(cleaned string, res *ParsedRelease) int {
	cut := -1
	if loc := seasonNumberRE.FindStringSubmatchIndex(cleaned); loc != nil {
		if sNum, err := strconv.Atoi(cleaned[loc[2]:loc[3]]); err == nil {
			res.SeasonNumber = &sNum
			cut = loc[0]
		}
	}
	if loc := completeKeywordRE.FindStringIndex(cleaned); loc != nil {
		res.IsComplete = true
		if cut < 0 || loc[0] < cut {
			cut = loc[0]
		}
	}

	return cut
}

func parseUnbracketedLanguage(cleaned string, res *ParsedRelease) int {
	loc := unbracketedLangRE.FindStringSubmatchIndex(cleaned)
	if loc == nil {
		return -1
	}

	if mapped, ok := LookupLanguageAlias(cleaned[loc[2]:loc[3]]); ok {
		res.LanguageCode = mapped
		return loc[0]
	}

	return -1
}

func detectReleaseChapterKind(cleaned string, hasChapterNum bool) ChapterKind {
	lower := strings.ToLower(cleaned)
	switch {
	case strings.Contains(lower, "oneshot") || strings.Contains(lower, "one-shot"):
		return ChapterKindOneshot
	case strings.Contains(lower, "prologue") && !hasChapterNum:
		return ChapterKindPrologue
	case extraKeywordRE.MatchString(lower):
		return ChapterKindExtra
	default:
		return ChapterKindMain
	}
}

func extractBracketMetadata(raw string) (language, group string) {
	matches := bracketTokenRE.FindAllStringSubmatch(raw, -1)
	for _, m := range matches {
		token := strings.TrimSpace(m[1])
		isSquare := token != ""
		if !isSquare {
			token = strings.TrimSpace(m[2])
		}
		if token == "" {
			continue
		}

		if mapped, ok := LookupLanguageAlias(token); ok {
			if language == "" {
				language = mapped
			}
			continue
		}

		if formatNoiseRE.MatchString(token) {
			continue
		}

		if isSquare && group == "" {
			group = token
		} else if group == "" && !strings.Contains(token, " ") {
			group = token
		}
	}

	return language, group
}

// HasOfficialReleaseMarker reports whether text contains a known official digital/print
// publisher or storefront marker (used on both release filenames and ComicInfo.xml Publisher/Imprint/Web tags).
func HasOfficialReleaseMarker(raw string) bool {
	return officialMarkerRE.MatchString(raw)
}

func classifyQualityTier(raw string, isVolume bool) QualityTier {
	if rawMarkerRE.MatchString(raw) {
		if isVolume {
			return QualityTierRawVolume
		}

		return QualityTierRawChapter
	}

	isOfficial := officialMarkerRE.MatchString(raw)
	if isVolume {
		if isOfficial {
			return QualityTierOfficialDigitalVolume
		}

		return QualityTierScanlatorVolume
	}

	if isOfficial {
		return QualityTierOfficialDigitalChapter
	}

	return QualityTierDirectWebChapter
}
