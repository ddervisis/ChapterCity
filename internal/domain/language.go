package domain

import "strings"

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
