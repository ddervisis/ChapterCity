// Package scanlator implements Chapter City's generic declarative YAML scanlator engine
// (ADR 0009): schema_version 1 YAML definitions, 5 reusable CMS presets, CSS/JSON/__NEXT_DATA__/RE2
// extractors, filter pipelines, 3-tier /config/sources/ layering, and SHA-256 manifest sync.
package scanlator

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

const (
	// SupportedSchemaVersion is the current YAML definition schema version.
	SupportedSchemaVersion = 1
	// MaxDefinitionBytes caps individual YAML definition files (local or remote synced).
	MaxDefinitionBytes = 256 << 10 // 256 KiB
)

var validDefinitionIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,62}$`)

// Preset identifies one of the 5 built-in scanlator layout presets.
type Preset string

// Built-in scanlator layout presets.
const (
	PresetMangaStream Preset = "mangastream"
	PresetMadara      Preset = "madara"
	PresetNextJSJSON  Preset = "nextjs_json"
	PresetGenericHTML Preset = "generic_html"
	PresetGenericJSON Preset = "generic_json"
)

// DefinitionTier identifies where a loaded YAML definition came from (custom > synced > embedded).
type DefinitionTier string

// YAML definition precedence tiers (custom overrides synced, which overrides embedded).
const (
	TierCustom   DefinitionTier = "custom"
	TierSynced   DefinitionTier = "synced"
	TierEmbedded DefinitionTier = "embedded"
)

// ExtractMode identifies how a scanlator operation parses HTTP responses.
type ExtractMode string

// Supported extraction modes for YAML scanlator operations.
const (
	ModeHTML     ExtractMode = "html"
	ModeJSON     ExtractMode = "json"
	ModeNextData ExtractMode = "next_data"
	ModeRegex    ExtractMode = "regex"
)

// FilterName identifies a composable string filter in a FieldSpec pipeline.
type FilterName string

// Supported filter names for YAML scanlator FieldSpec pipelines.
const (
	FilterTrim               FilterName = "trim"
	FilterLower              FilterName = "lower"
	FilterUpper              FilterName = "upper"
	FilterURLResolve         FilterName = "url_resolve"
	FilterRegexExtract       FilterName = "regex_extract"
	FilterRegexReplace       FilterName = "regex_replace"
	FilterParseChapterNumber FilterName = "parse_chapter_number"
	FilterParseDate          FilterName = "parse_date"
)

const (
	methodGET      = "GET"
	attrSrc        = "src"
	attrHref       = "href"
	attrTitle      = "title"
	fieldURL       = "url"
	varBaseURL     = "base_url"
	tmplSeriesURL  = "{{series_url}}"
	tmplChapterURL = "{{chapter_url}}"
)

// Definition is a declarative schema_version: 1 scanlator configuration loaded from YAML.
type Definition struct {
	SchemaVersion  int               `yaml:"schema_version"`
	ID             string            `yaml:"id"`
	Name           string            `yaml:"name"`
	BaseURL        string            `yaml:"base_url"`
	Preset         Preset            `yaml:"preset,omitempty"`
	Language       string            `yaml:"language,omitempty"`
	NSFW           bool              `yaml:"nsfw,omitempty"`
	RateLimitMS    int               `yaml:"rate_limit_ms,omitempty"`
	UseFlareSolver bool              `yaml:"use_flaresolverr,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty"`
	Search         SearchSpec        `yaml:"search,omitempty"`
	Chapters       ChaptersSpec      `yaml:"chapters,omitempty"`
	Pages          PagesSpec         `yaml:"pages,omitempty"`
}

// RequestSpec describes an HTTP request templated with {{base_url}}, {{query}}, {{series_url}}, {{chapter_url}}.
type RequestSpec struct {
	Method   string            `yaml:"method,omitempty"` // GET (default) | POST
	Path     string            `yaml:"path,omitempty"`   // relative to base_url or full URL template
	Headers  map[string]string `yaml:"headers,omitempty"`
	FormBody map[string]string `yaml:"form_body,omitempty"`
	JSONBody string            `yaml:"json_body,omitempty"`
}

// FieldSpec extracts one scalar string from an HTML element or JSON object and applies filters.
type FieldSpec struct {
	Selector string       `yaml:"selector,omitempty"`  // CSS selector (HTML mode)
	Attr     string       `yaml:"attr,omitempty"`      // HTML attribute name (empty = element text)
	JSONPath string       `yaml:"json_path,omitempty"` // dot path e.g. "attributes.title"
	Regex    string       `yaml:"regex,omitempty"`     // RE2 regex (first capture group or full match)
	Filters  []FilterSpec `yaml:"filters,omitempty"`
}

// FilterSpec transforms an extracted string value in order.
type FilterSpec struct {
	Name    FilterName `yaml:"name"`
	Pattern string     `yaml:"pattern,omitempty"`
	Replace string     `yaml:"replace,omitempty"`
	Layout  string     `yaml:"layout,omitempty"`
}

// SearchSpec defines how to search series titles on a scanlator site.
type SearchSpec struct {
	Request      RequestSpec `yaml:"request,omitempty"`
	Mode         ExtractMode `yaml:"mode,omitempty"`
	ListSelector string      `yaml:"list_selector,omitempty"` // HTML item selector
	ListJSONPath string      `yaml:"list_json_path,omitempty"`
	Title        FieldSpec   `yaml:"title,omitempty"`
	URL          FieldSpec   `yaml:"url,omitempty"`
	Slug         FieldSpec   `yaml:"slug,omitempty"`
	Cover        FieldSpec   `yaml:"cover,omitempty"`
}

// ChaptersSpec defines how to list chapters for a matched series URL.
type ChaptersSpec struct {
	Request      RequestSpec `yaml:"request,omitempty"`
	Mode         ExtractMode `yaml:"mode,omitempty"`
	ListSelector string      `yaml:"list_selector,omitempty"`
	ListJSONPath string      `yaml:"list_json_path,omitempty"`
	Number       FieldSpec   `yaml:"number,omitempty"`
	Volume       FieldSpec   `yaml:"volume,omitempty"`
	Title        FieldSpec   `yaml:"title,omitempty"`
	URL          FieldSpec   `yaml:"url,omitempty"`
	ReleasedAt   FieldSpec   `yaml:"released_at,omitempty"`
	Group        FieldSpec   `yaml:"group,omitempty"`
	Language     FieldSpec   `yaml:"language,omitempty"`
	Reverse      bool        `yaml:"reverse,omitempty"`
	Dedupe       *bool       `yaml:"dedupe,omitempty"`
}

// PagesSpec defines how to extract ordered chapter page image URLs from a chapter page.
type PagesSpec struct {
	Request       RequestSpec       `yaml:"request,omitempty"`
	Mode          ExtractMode       `yaml:"mode,omitempty"`
	ImageSelector string            `yaml:"image_selector,omitempty"`
	ImageAttr     string            `yaml:"image_attr,omitempty"`
	ImageFallback string            `yaml:"image_fallback_attr,omitempty"`
	ListJSONPath  string            `yaml:"list_json_path,omitempty"`
	URLJSONPath   string            `yaml:"url_json_path,omitempty"`
	Regex         string            `yaml:"regex,omitempty"`
	URLPrefix     string            `yaml:"url_prefix,omitempty"`
	ImageHeaders  map[string]string `yaml:"image_headers,omitempty"`
	Dedupe        *bool             `yaml:"dedupe,omitempty"`
}

// DedupeEnabled returns whether chapter deduplication is enabled (defaults to true when unset).
func (c ChaptersSpec) DedupeEnabled() bool {
	return c.Dedupe == nil || *c.Dedupe
}

// DedupeEnabled returns whether page URL deduplication is enabled (defaults to true when unset).
func (p PagesSpec) DedupeEnabled() bool {
	return p.Dedupe == nil || *p.Dedupe
}

// LoadedDefinition wraps a parsed, preset-merged Definition with its source tier and raw YAML bytes.
type LoadedDefinition struct {
	Def     Definition
	Tier    DefinitionTier
	RawYAML string
}

// ParseDefinition parses YAML bytes, merges any declared CMS preset defaults, and validates the result.
func ParseDefinition(raw []byte) (Definition, error) {
	if len(raw) > MaxDefinitionBytes {
		return Definition{}, fmt.Errorf("%w: YAML definition exceeds %d bytes", domain.ErrInvalidInput, MaxDefinitionBytes)
	}

	var def Definition
	if err := yaml.Unmarshal(raw, &def); err != nil {
		return Definition{}, fmt.Errorf("%w: parse scanlator YAML: %w", domain.ErrInvalidInput, err)
	}

	def = ApplyPreset(def)
	if err := def.Validate(); err != nil {
		return Definition{}, err
	}

	return def, nil
}

// Validate enforces schema version, safe definition ID, valid HTTP/HTTPS base URL, and compile-valid RE2 regexes.
func (d Definition) Validate() error {
	if d.SchemaVersion != SupportedSchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %d (want %d)", domain.ErrInvalidInput, d.SchemaVersion, SupportedSchemaVersion)
	}

	id := strings.TrimSpace(d.ID)
	if !validDefinitionIDRE.MatchString(id) {
		return fmt.Errorf("%w: invalid definition id %q (must match ^[a-z0-9][a-z0-9_-]{1,62}$)", domain.ErrInvalidInput, d.ID)
	}
	if strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("%w: definition name is required", domain.ErrInvalidInput)
	}

	if err := domain.ValidateHTTPURL(d.BaseURL); err != nil {
		return err
	}

	if err := validateRegexes(d); err != nil {
		return err
	}

	return nil
}

func validateRegexes(d Definition) error {
	fields := []FieldSpec{
		d.Search.Title, d.Search.URL, d.Search.Slug, d.Search.Cover,
		d.Chapters.Number, d.Chapters.Volume, d.Chapters.Title, d.Chapters.URL,
		d.Chapters.ReleasedAt, d.Chapters.Group, d.Chapters.Language,
	}
	for _, f := range fields {
		if f.Regex != "" {
			if _, err := regexp.Compile(f.Regex); err != nil {
				return fmt.Errorf("%w: invalid regex %q: %w", domain.ErrInvalidInput, f.Regex, err)
			}
		}
		for _, flt := range f.Filters {
			if flt.Pattern != "" {
				if _, err := regexp.Compile(flt.Pattern); err != nil {
					return fmt.Errorf("%w: invalid filter regex %q: %w", domain.ErrInvalidInput, flt.Pattern, err)
				}
			}
		}
	}
	if d.Pages.Regex != "" {
		if _, err := regexp.Compile(d.Pages.Regex); err != nil {
			return fmt.Errorf("%w: invalid pages regex %q: %w", domain.ErrInvalidInput, d.Pages.Regex, err)
		}
	}

	return nil
}

// ApplyPreset fills unset search/chapter/page fields from the declared built-in CMS preset.
func ApplyPreset(in Definition) Definition {
	out := in
	out.ID = strings.TrimSpace(out.ID)
	out.Name = strings.TrimSpace(out.Name)
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	if out.Language == "" {
		out.Language = "en"
	}
	if out.RateLimitMS <= 0 {
		out.RateLimitMS = 800
	}

	var base Definition
	switch out.Preset {
	case PresetMangaStream:
		base = presetMangaStream()
	case PresetMadara:
		base = presetMadara()
	case PresetNextJSJSON:
		base = presetNextJS()
	case PresetGenericJSON:
		base = presetGenericJSON()
	case PresetGenericHTML, "":
		base = presetGenericHTML()
	default:
		base = presetGenericHTML()
	}

	mergeSearchSpec(&out.Search, base.Search)
	mergeChaptersSpec(&out.Chapters, base.Chapters)
	mergePagesSpec(&out.Pages, base.Pages)

	return out
}

func presetMangaStream() Definition {
	return Definition{
		Search: SearchSpec{
			Request:      RequestSpec{Method: methodGET, Path: "/?s={{query}}"},
			Mode:         ModeHTML,
			ListSelector: ".listupd .bs .bsx a",
			Title:        FieldSpec{Attr: attrTitle},
			URL:          FieldSpec{Attr: attrHref, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			Cover:        FieldSpec{Selector: "img", Attr: attrSrc, Filters: []FilterSpec{{Name: FilterURLResolve}}},
		},
		Chapters: ChaptersSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplSeriesURL},
			Mode:         ModeHTML,
			ListSelector: "#chapterlist li",
			Number:       FieldSpec{Attr: "data-num", Filters: []FilterSpec{{Name: FilterParseChapterNumber}}},
			Title:        FieldSpec{Selector: ".chapternum", Filters: []FilterSpec{{Name: FilterTrim}}},
			URL:          FieldSpec{Selector: "a", Attr: attrHref, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			ReleasedAt:   FieldSpec{Selector: ".chapterdate", Filters: []FilterSpec{{Name: FilterTrim}}},
			Dedupe:       new(true),
		},
		Pages: PagesSpec{
			Request:       RequestSpec{Method: methodGET, Path: tmplChapterURL},
			Mode:          ModeHTML,
			ImageSelector: "#readerarea img",
			ImageAttr:     "data-src",
			ImageFallback: attrSrc,
			Dedupe:        new(true),
		},
	}
}

func presetMadara() Definition {
	return Definition{
		Search: SearchSpec{
			Request:      RequestSpec{Method: methodGET, Path: "/?s={{query}}&post_type=wp-manga"},
			Mode:         ModeHTML,
			ListSelector: ".c-tabs-item__content",
			Title:        FieldSpec{Selector: ".post-title a", Filters: []FilterSpec{{Name: FilterTrim}}},
			URL:          FieldSpec{Selector: ".post-title a", Attr: attrHref, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			Cover:        FieldSpec{Selector: "img", Attr: "data-src", Filters: []FilterSpec{{Name: FilterURLResolve}}},
		},
		Chapters: ChaptersSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplSeriesURL},
			Mode:         ModeHTML,
			ListSelector: "li.wp-manga-chapter",
			Number:       FieldSpec{Selector: "a", Filters: []FilterSpec{{Name: FilterParseChapterNumber}}},
			Title:        FieldSpec{Selector: "a", Filters: []FilterSpec{{Name: FilterTrim}}},
			URL:          FieldSpec{Selector: "a", Attr: attrHref, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			ReleasedAt:   FieldSpec{Selector: ".chapter-release-date", Filters: []FilterSpec{{Name: FilterTrim}}},
			Dedupe:       new(true),
		},
		Pages: PagesSpec{
			Request:       RequestSpec{Method: methodGET, Path: tmplChapterURL},
			Mode:          ModeHTML,
			ImageSelector: ".reading-content img.wp-manga-chapter-img",
			ImageAttr:     "data-src",
			ImageFallback: attrSrc,
			Dedupe:        new(true),
		},
	}
}

func presetNextJS() Definition {
	return Definition{
		Search: SearchSpec{
			Request:      RequestSpec{Method: methodGET, Path: "/series?q={{query}}"},
			Mode:         ModeNextData,
			ListJSONPath: "props.pageProps.series",
			Title:        FieldSpec{JSONPath: attrTitle},
			URL:          FieldSpec{JSONPath: fieldURL, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			Slug:         FieldSpec{JSONPath: "slug"},
			Cover:        FieldSpec{JSONPath: "cover", Filters: []FilterSpec{{Name: FilterURLResolve}}},
		},
		Chapters: ChaptersSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplSeriesURL},
			Mode:         ModeNextData,
			ListJSONPath: "props.pageProps.chapters",
			Number:       FieldSpec{JSONPath: "chapter", Filters: []FilterSpec{{Name: FilterParseChapterNumber}}},
			Title:        FieldSpec{JSONPath: attrTitle},
			URL:          FieldSpec{JSONPath: fieldURL, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			ReleasedAt:   FieldSpec{JSONPath: "published_at"},
			Dedupe:       new(true),
		},
		Pages: PagesSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplChapterURL},
			Mode:         ModeNextData,
			ListJSONPath: "props.pageProps.chapter.images",
			URLJSONPath:  fieldURL,
			Dedupe:       new(true),
		},
	}
}

func presetGenericJSON() Definition {
	return Definition{
		Search: SearchSpec{
			Request:      RequestSpec{Method: methodGET, Path: "/api/search?q={{query}}"},
			Mode:         ModeJSON,
			ListJSONPath: "data",
			Title:        FieldSpec{JSONPath: attrTitle},
			URL:          FieldSpec{JSONPath: fieldURL, Filters: []FilterSpec{{Name: FilterURLResolve}}},
		},
		Chapters: ChaptersSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplSeriesURL},
			Mode:         ModeJSON,
			ListJSONPath: "data",
			Number:       FieldSpec{JSONPath: "number", Filters: []FilterSpec{{Name: FilterParseChapterNumber}}},
			Title:        FieldSpec{JSONPath: attrTitle},
			URL:          FieldSpec{JSONPath: fieldURL, Filters: []FilterSpec{{Name: FilterURLResolve}}},
			Dedupe:       new(true),
		},
		Pages: PagesSpec{
			Request:      RequestSpec{Method: methodGET, Path: tmplChapterURL},
			Mode:         ModeJSON,
			ListJSONPath: "pages",
			Dedupe:       new(true),
		},
	}
}

func presetGenericHTML() Definition {
	return Definition{
		Search: SearchSpec{
			Request: RequestSpec{Method: methodGET, Path: "/search?q={{query}}"},
			Mode:    ModeHTML,
		},
		Chapters: ChaptersSpec{
			Request: RequestSpec{Method: methodGET, Path: tmplSeriesURL},
			Mode:    ModeHTML,
			Dedupe:  new(true),
		},
		Pages: PagesSpec{
			Request: RequestSpec{Method: methodGET, Path: tmplChapterURL},
			Mode:    ModeHTML,
			Dedupe:  new(true),
		},
	}
}

func mergeRequestSpec(dst *RequestSpec, def RequestSpec) {
	if dst.Method == "" {
		dst.Method = def.Method
	}
	if dst.Path == "" {
		dst.Path = def.Path
	}
}

func mergeFieldSpec(dst *FieldSpec, def FieldSpec) {
	if dst.Selector == "" && dst.Attr == "" && dst.JSONPath == "" && dst.Regex == "" {
		*dst = def
	}
}

func mergeSearchSpec(dst *SearchSpec, def SearchSpec) {
	mergeRequestSpec(&dst.Request, def.Request)
	if dst.Mode == "" {
		dst.Mode = def.Mode
	}
	if dst.ListSelector == "" {
		dst.ListSelector = def.ListSelector
	}
	if dst.ListJSONPath == "" {
		dst.ListJSONPath = def.ListJSONPath
	}
	mergeFieldSpec(&dst.Title, def.Title)
	mergeFieldSpec(&dst.URL, def.URL)
	mergeFieldSpec(&dst.Slug, def.Slug)
	mergeFieldSpec(&dst.Cover, def.Cover)
}

func mergeChaptersSpec(dst *ChaptersSpec, def ChaptersSpec) {
	mergeRequestSpec(&dst.Request, def.Request)
	if dst.Mode == "" {
		dst.Mode = def.Mode
	}
	if dst.ListSelector == "" {
		dst.ListSelector = def.ListSelector
	}
	if dst.ListJSONPath == "" {
		dst.ListJSONPath = def.ListJSONPath
	}
	mergeFieldSpec(&dst.Number, def.Number)
	mergeFieldSpec(&dst.Volume, def.Volume)
	mergeFieldSpec(&dst.Title, def.Title)
	mergeFieldSpec(&dst.URL, def.URL)
	mergeFieldSpec(&dst.ReleasedAt, def.ReleasedAt)
	mergeFieldSpec(&dst.Group, def.Group)
	mergeFieldSpec(&dst.Language, def.Language)
	if dst.Dedupe == nil && def.Dedupe != nil {
		v := *def.Dedupe
		dst.Dedupe = &v
	}
}

func mergePagesSpec(dst *PagesSpec, def PagesSpec) {
	mergeRequestSpec(&dst.Request, def.Request)
	if dst.Mode == "" {
		dst.Mode = def.Mode
	}
	if dst.ImageSelector == "" {
		dst.ImageSelector = def.ImageSelector
	}
	if dst.ImageAttr == "" {
		dst.ImageAttr = def.ImageAttr
	}
	if dst.ImageFallback == "" {
		dst.ImageFallback = def.ImageFallback
	}
	if dst.ListJSONPath == "" {
		dst.ListJSONPath = def.ListJSONPath
	}
	if dst.URLJSONPath == "" {
		dst.URLJSONPath = def.URLJSONPath
	}
	if dst.Dedupe == nil && def.Dedupe != nil {
		v := *def.Dedupe
		dst.Dedupe = &v
	}
}
