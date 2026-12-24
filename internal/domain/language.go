package domain

import "strings"

const langCodeUnknown = "und"

var languageAliases = map[string]string{
	"en":         "en",
	"eng":        "en",
	"english":    "en",
	"en-us":      "en",
	"en-gb":      "en",
	"es":         "es",
	"spa":        "es",
	"spanish":    "es",
	"es-la":      "es-419",
	"es-419":     "es-419",
	"fr":         "fr",
	"fra":        "fr",
	"french":     "fr",
	"de":         "de",
	"deu":        "de",
	"german":     "de",
	"id":         "id",
	"ind":        "id",
	"indonesian": "id",
	"pt":         "pt",
	"pt-br":      "pt-BR",
	"pt_br":      "pt-BR",
	"portuguese": "pt",
	"ru":         "ru",
	"rus":        "ru",
	"russian":    "ru",
	"it":         "it",
	"italian":    "it",
	"pl":         "pl",
	"polish":     "pl",
	"tr":         "tr",
	"turkish":    "tr",
	"vi":         "vi",
	"vietnamese": "vi",
	"th":         "th",
	"thai":       "th",
	"ar":         "ar",
	"arabic":     "ar",
	"nl":         "nl",
	"nld":        "nl",
	"dut":        "nl",
	"dutch":      "nl",
	"und":        langCodeUnknown,
	"unknown":    langCodeUnknown,
	"ja":         "ja",
	"jp":         "ja",
	"jpn":        "ja",
	"japanese":   "ja",
	"ko":         "ko",
	"kr":         "ko",
	"kor":        "ko",
	"korean":     "ko",
	"zh":         "zh",
	"zh-cn":      "zh-Hans",
	"zh-hans":    "zh-Hans",
	"zh-tw":      "zh-Hant",
	"zh-hant":    "zh-Hant",
}

// NormalizeLanguage normalizes common scanlator language names and codes into canonical BCP-47 tags.
// Empty inputs fall back to "en".
func NormalizeLanguage(raw string) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		return "en"
	}

	key = strings.ReplaceAll(key, "_", "-")
	if mapped, ok := languageAliases[key]; ok {
		return mapped
	}

	parts := strings.Split(key, "-")
	if len(parts) == 2 && len(parts[0]) == 2 && len(parts[1]) == 2 {
		return parts[0] + "-" + strings.ToUpper(parts[1])
	}

	return key
}

// LookupLanguageAlias checks whether token is a known language code or name.
func LookupLanguageAlias(token string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(token))
	key = strings.ReplaceAll(key, "_", "-")
	mapped, ok := languageAliases[key]

	return mapped, ok
}

// LanguageOption pairs a canonical BCP-47 language code with its human-readable label.
type LanguageOption struct {
	Code  string
	Label string
}

// SupportedLanguages returns the curated 18-language catalog for the Select Language dialog
// (Unknown first, followed alphabetically by 17 common comic/manga languages).
func SupportedLanguages() []LanguageOption {
	return []LanguageOption{
		{Code: langCodeUnknown, Label: "Unknown"},
		{Code: "ar", Label: "Arabic"},
		{Code: "zh", Label: "Chinese"},
		{Code: "nl", Label: "Dutch"},
		{Code: "en", Label: "English"},
		{Code: "fr", Label: "French"},
		{Code: "de", Label: "German"},
		{Code: "id", Label: "Indonesian"},
		{Code: "it", Label: "Italian"},
		{Code: "ja", Label: "Japanese"},
		{Code: "ko", Label: "Korean"},
		{Code: "pl", Label: "Polish"},
		{Code: "pt", Label: "Portuguese"},
		{Code: "ru", Label: "Russian"},
		{Code: "es", Label: "Spanish"},
		{Code: "th", Label: "Thai"},
		{Code: "tr", Label: "Turkish"},
		{Code: "vi", Label: "Vietnamese"},
	}
}

// LanguageLabel converts a stored BCP-47 tag (e.g. "en", "zh-Hans", "und") into a display label.
func LanguageLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "Unknown"
	}

	norm := strings.ToLower(NormalizeLanguage(trimmed))
	base, _, _ := strings.Cut(norm, "-")
	for _, opt := range SupportedLanguages() {
		if opt.Code == norm || opt.Code == base {
			return opt.Label
		}
	}

	return strings.ToUpper(trimmed)
}
