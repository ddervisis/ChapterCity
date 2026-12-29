package domain

import (
	"fmt"
	"net/url"
	"strings"
)

// BotUserAgent identifies Chapter City on polite outbound HTTP requests.
const BotUserAgent = "ChapterCity/1.0 (+https://github.com/ddervisis/ChapterCity)"

// DefaultFlareSolverrURL is the default Docker Compose FlareSolverr endpoint.
const DefaultFlareSolverrURL = "http://flaresolverr:8191/v1"

// DefaultBrowserCDPURL is the default Docker Compose Headless Browser (CDP) endpoint.
const DefaultBrowserCDPURL = "http://browser:9222"

// ThemeChoice represents the user's selected UI color scheme.
type ThemeChoice string

const (
	// ThemeAuto follows the user's OS color scheme preference.
	ThemeAuto ThemeChoice = "auto"
	// ThemeLight forces the warm-paper light palette.
	ThemeLight ThemeChoice = "light"
	// ThemeDark forces the deep-slate dark palette with light sticker surfaces.
	ThemeDark ThemeChoice = "dark"
)

// ParseThemeChoice normalizes a raw theme string, defaulting to ThemeAuto.
func ParseThemeChoice(raw string) ThemeChoice {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ThemeLight):
		return ThemeLight
	case string(ThemeDark):
		return ThemeDark
	default:
		return ThemeAuto
	}
}

// AuthMethod represents Chapter City's Servarr-style Web UI authentication mode.
type AuthMethod string

const (
	// AuthNone disables Web UI login for trusted LAN deployments.
	AuthNone AuthMethod = "none"
	// AuthForms enables single-admin Argon2id login backed by SQLite sessions.
	AuthForms AuthMethod = "forms"
	// AuthExternal delegates browser authentication to an upstream reverse proxy.
	AuthExternal AuthMethod = "external"
)

// ParseAuthMethod parses an authentication mode string and rejects unknown values.
func ParseAuthMethod(raw string) (AuthMethod, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(AuthNone):
		return AuthNone, nil
	case string(AuthForms):
		return AuthForms, nil
	case string(AuthExternal):
		return AuthExternal, nil
	default:
		return "", fmt.Errorf("%w: unsupported auth method %q", ErrInvalidInput, raw)
	}
}

// MediaType classifies a comic format.
type MediaType string

const (
	// MediaTypeManga represents Japanese manga.
	MediaTypeManga MediaType = "manga"
	// MediaTypeManhwa represents Korean manhwa.
	MediaTypeManhwa MediaType = "manhwa"
	// MediaTypeManhua represents Chinese manhua.
	MediaTypeManhua MediaType = "manhua"
	// MediaTypeWebtoon represents vertical-scroll webtoons.
	MediaTypeWebtoon MediaType = "webtoon"
)

// MediaTypeFromCountry maps an ISO country code (JP, KR, CN, TW) to a MediaType.
func MediaTypeFromCountry(country string) MediaType {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "KR":
		return MediaTypeManhwa
	case "CN", "TW", "HK":
		return MediaTypeManhua
	default:
		return MediaTypeManga
	}
}

// DefaultReadingMode returns the default reading direction for a MediaType.
func (m MediaType) DefaultReadingMode() ReadingMode {
	switch m {
	case MediaTypeManhwa, MediaTypeManhua, MediaTypeWebtoon:
		return ReadingModeLongStrip
	case MediaTypeManga:
		return ReadingModeRTL
	default:
		return ReadingModeRTL
	}
}

// ReadingMode describes how a reader presents pages.
type ReadingMode string

const (
	// ReadingModeRTL is right-to-left manga pagination.
	ReadingModeRTL ReadingMode = "rtl"
	// ReadingModeLTR is left-to-right western pagination.
	ReadingModeLTR ReadingMode = "ltr"
	// ReadingModeLongStrip is vertical continuous webtoon scrolling.
	ReadingModeLongStrip ReadingMode = "long_strip"
)

// PublicationStatus describes a series's release lifecycle.
type PublicationStatus string

const (
	// PublicationStatusReleasing indicates an ongoing publication.
	PublicationStatusReleasing PublicationStatus = "releasing"
	// PublicationStatusFinished indicates a completed publication.
	PublicationStatusFinished PublicationStatus = "finished"
	// PublicationStatusHiatus indicates a temporarily paused publication.
	PublicationStatusHiatus PublicationStatus = "hiatus"
	// PublicationStatusCancelled indicates a canceled publication.
	PublicationStatusCancelled PublicationStatus = "cancelled"
	// PublicationStatusNotYetReleased indicates an upcoming publication.
	PublicationStatusNotYetReleased PublicationStatus = "not_yet_released"
)

// ChapterKind classifies canonical chapter rows.
type ChapterKind string

const (
	// ChapterKindMain is a numbered main story chapter.
	ChapterKindMain ChapterKind = "main"
	// ChapterKindExtra is a bonus, side story, or omake chapter.
	ChapterKindExtra ChapterKind = "extra"
	// ChapterKindPrologue is a prologue chapter.
	ChapterKindPrologue ChapterKind = "prologue"
	// ChapterKindOneshot is a standalone one-shot chapter.
	ChapterKindOneshot ChapterKind = "oneshot"
)

// QualityTier ranks archive/release fidelity in Quality Profiles.
type QualityTier string

const (
	// QualityTierOfficialDigitalVolume is an official digital volume (e.g. Yen Press, VIZ, Kobo).
	QualityTierOfficialDigitalVolume QualityTier = "official_digital_volume"
	// QualityTierScanlatorVolume is a scanlated volume archive.
	QualityTierScanlatorVolume QualityTier = "scanlator_volume"
	// QualityTierOfficialDigitalChapter is an official simulpub single chapter.
	QualityTierOfficialDigitalChapter QualityTier = "official_digital_chapter"
	// QualityTierDirectWebChapter is a direct scanlator or single chapter archive.
	QualityTierDirectWebChapter QualityTier = "direct_web_chapter"
	// QualityTierRawVolume is an untranslated raw volume archive.
	QualityTierRawVolume QualityTier = "raw_volume"
	// QualityTierRawChapter is an untranslated raw single chapter.
	QualityTierRawChapter QualityTier = "raw_chapter"
)

// IsVolumeTier reports whether a QualityTier represents a collected volume pack.
func (q QualityTier) IsVolumeTier() bool {
	return q == QualityTierOfficialDigitalVolume ||
		q == QualityTierScanlatorVolume ||
		q == QualityTierRawVolume
}

// ToVolumeTier promotes a single-chapter QualityTier to its corresponding collected-volume tier.
func (q QualityTier) ToVolumeTier() QualityTier {
	switch q {
	case QualityTierOfficialDigitalChapter, QualityTierOfficialDigitalVolume:
		return QualityTierOfficialDigitalVolume
	case QualityTierDirectWebChapter, QualityTierScanlatorVolume:
		return QualityTierScanlatorVolume
	case QualityTierRawChapter, QualityTierRawVolume:
		return QualityTierRawVolume
	default:
		return q
	}
}

// IsOfficial reports whether q represents an official digital chapter or volume release.
func (q QualityTier) IsOfficial() bool {
	return q == QualityTierOfficialDigitalVolume || q == QualityTierOfficialDigitalChapter
}

// ToOfficialTier promotes a non-raw chapter/volume tier to its official digital counterpart.
func (q QualityTier) ToOfficialTier() QualityTier {
	switch q {
	case QualityTierScanlatorVolume, QualityTierOfficialDigitalVolume:
		return QualityTierOfficialDigitalVolume
	case QualityTierDirectWebChapter, QualityTierOfficialDigitalChapter:
		return QualityTierOfficialDigitalChapter
	case QualityTierRawVolume:
		return QualityTierRawVolume
	case QualityTierRawChapter:
		return QualityTierRawChapter
	default:
		return q
	}
}

// Label returns a human-readable display name for a QualityTier.
func (q QualityTier) Label() string {
	switch q {
	case QualityTierOfficialDigitalVolume:
		return "Official Digital Volume"
	case QualityTierScanlatorVolume:
		return "Scanlator Volume"
	case QualityTierOfficialDigitalChapter:
		return "Official Digital Chapter"
	case QualityTierDirectWebChapter:
		return "Direct Web Chapter"
	case QualityTierRawVolume:
		return "Raw Volume"
	case QualityTierRawChapter:
		return "Raw Chapter"
	default:
		return string(q)
	}
}

// ParseQualityTier validates a raw quality tier string.
func ParseQualityTier(raw string) (QualityTier, error) {
	switch QualityTier(strings.TrimSpace(raw)) {
	case QualityTierOfficialDigitalVolume,
		QualityTierScanlatorVolume,
		QualityTierOfficialDigitalChapter,
		QualityTierDirectWebChapter,
		QualityTierRawVolume,
		QualityTierRawChapter:
		return QualityTier(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("%w: unsupported quality tier %q", ErrInvalidInput, raw)
	}
}

// QualityTierItem represents one ordered, toggleable tier inside QualityProfile.tier_order_json.
type QualityTierItem struct {
	Tier    QualityTier `json:"tier"`
	Enabled bool        `json:"enabled"`
}

// DefaultQualityTierOrder returns the default highest-to-lowest quality tier order.
func DefaultQualityTierOrder() []QualityTierItem {
	return []QualityTierItem{
		{Tier: QualityTierOfficialDigitalVolume, Enabled: true},
		{Tier: QualityTierScanlatorVolume, Enabled: true},
		{Tier: QualityTierOfficialDigitalChapter, Enabled: true},
		{Tier: QualityTierDirectWebChapter, Enabled: true},
		{Tier: QualityTierRawVolume, Enabled: false},
		{Tier: QualityTierRawChapter, Enabled: false},
	}
}

// Protocol identifies an acquisition transport protocol.
type Protocol string

const (
	// ProtocolAny expresses no protocol preference in Release Profiles.
	ProtocolAny Protocol = "any"
	// ProtocolTorrent represents Torznab / BitTorrent releases.
	ProtocolTorrent Protocol = "torrent"
	// ProtocolUsenet represents Newznab / NZB releases.
	ProtocolUsenet Protocol = "usenet"
	// ProtocolDirect represents direct HTTP scanlator chapter downloads.
	ProtocolDirect Protocol = "direct"
)

// ParseProtocol validates a protocol preference string.
func ParseProtocol(raw string) (Protocol, error) {
	switch Protocol(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ProtocolAny:
		return ProtocolAny, nil
	case ProtocolTorrent:
		return ProtocolTorrent, nil
	case ProtocolUsenet:
		return ProtocolUsenet, nil
	case ProtocolDirect:
		return ProtocolDirect, nil
	default:
		return "", fmt.Errorf("%w: unsupported protocol %q", ErrInvalidInput, raw)
	}
}

// MonitoringMode controls initial chapter monitoring when adding a Series.
type MonitoringMode string

const (
	// MonitoringAll monitors all existing and future chapters.
	MonitoringAll MonitoringMode = "all"
	// MonitoringFuture monitors only future chapters (existing unmonitored).
	MonitoringFuture MonitoringMode = "future"
	// MonitoringMissing monitors all missing chapters (same as all on fresh add).
	MonitoringMissing MonitoringMode = "missing"
	// MonitoringNone leaves all chapters unmonitored.
	MonitoringNone MonitoringMode = "none"
)

// ParseMonitoringMode normalizes a monitoring preset string.
func ParseMonitoringMode(raw string) MonitoringMode {
	switch MonitoringMode(strings.ToLower(strings.TrimSpace(raw))) {
	case MonitoringAll:
		return MonitoringAll
	case MonitoringFuture:
		return MonitoringFuture
	case MonitoringMissing:
		return MonitoringMissing
	case MonitoringNone:
		return MonitoringNone
	default:
		return MonitoringAll
	}
}

// BulkMonitorPreset represents a one-off Servarr bulk monitoring adjustment on a Series.
type BulkMonitorPreset string

const (
	// BulkMonitorNoChange leaves existing volume and chapter monitoring unchanged.
	BulkMonitorNoChange BulkMonitorPreset = "no_change"
	// BulkMonitorAll monitors all existing volumes and chapters.
	BulkMonitorAll BulkMonitorPreset = "all"
	// BulkMonitorFuture unmonitors all existing volumes and chapters (leaving future drops unaffected).
	BulkMonitorFuture BulkMonitorPreset = "future"
	// BulkMonitorMissing monitors only chapters without a MediaFile on disk.
	BulkMonitorMissing BulkMonitorPreset = "missing"
	// BulkMonitorExisting monitors only chapters that already have a MediaFile on disk.
	BulkMonitorExisting BulkMonitorPreset = "existing"
	// BulkMonitorFirst monitors only the first volume (or first chapter when unassigned).
	BulkMonitorFirst BulkMonitorPreset = "first"
	// BulkMonitorLatest monitors only the latest volume (or latest chapter when unassigned).
	BulkMonitorLatest BulkMonitorPreset = "latest"
	// BulkMonitorNone unmonitors all volumes and chapters.
	BulkMonitorNone BulkMonitorPreset = "none"
)

// ParseBulkMonitorPreset validates a raw bulk monitoring preset string.
func ParseBulkMonitorPreset(raw string) (BulkMonitorPreset, error) {
	switch BulkMonitorPreset(strings.ToLower(strings.TrimSpace(raw))) {
	case "", BulkMonitorNoChange:
		return BulkMonitorNoChange, nil
	case BulkMonitorAll:
		return BulkMonitorAll, nil
	case BulkMonitorFuture:
		return BulkMonitorFuture, nil
	case BulkMonitorMissing:
		return BulkMonitorMissing, nil
	case BulkMonitorExisting:
		return BulkMonitorExisting, nil
	case BulkMonitorFirst:
		return BulkMonitorFirst, nil
	case BulkMonitorLatest:
		return BulkMonitorLatest, nil
	case BulkMonitorNone:
		return BulkMonitorNone, nil
	default:
		return "", fmt.Errorf("%w: unsupported monitoring preset %q", ErrInvalidInput, raw)
	}
}

// MetadataSource identifies where a canonical chapter row originated.
type MetadataSource string

const (
	// MetadataSourceMangaDex indicates a chapter fetched from MangaDex.
	MetadataSourceMangaDex MetadataSource = "mangadex"
	// MetadataSourceMangaUpdates indicates a chapter inferred from MangaUpdates counts/releases.
	MetadataSourceMangaUpdates MetadataSource = "mangaupdates"
	// MetadataSourceProvider indicates a chapter discovered via a linked direct scanlator.
	MetadataSourceProvider MetadataSource = "provider"
	// MetadataSourceDisk indicates a chapter discovered on disk by the Library scanner.
	MetadataSourceDisk MetadataSource = "disk"
)

// FileFormat identifies supported archive formats on disk.
type FileFormat string

const (
	// FileFormatCBZ is a ZIP-based comic archive.
	FileFormatCBZ FileFormat = "cbz"
	// FileFormatCBR is a RAR-based comic archive.
	FileFormatCBR FileFormat = "cbr"
	// FileFormatEPUB is an EPUB e-book archive.
	FileFormatEPUB FileFormat = "epub"
	// FileFormatPDF is a PDF document.
	FileFormatPDF FileFormat = "pdf"
)

// ExternalLink stores a validated external tracking or official link on a Series.
type ExternalLink struct {
	Site string `json:"site"`
	URL  string `json:"url"`
	Type string `json:"type,omitempty"`
}

// SeriesExtraMeta holds structured supplementary metadata persisted in Series.extra_meta_json.
type SeriesExtraMeta struct {
	Authors       []string       `json:"authors,omitempty"`
	Artists       []string       `json:"artists,omitempty"`
	Themes        []string       `json:"themes,omitempty"`
	FormatTags    []string       `json:"format_tags,omitempty"`
	ExternalLinks []ExternalLink `json:"external_links,omitempty"`
	AniListScore  *int           `json:"anilist_score,omitempty"`
	LatestChapter string         `json:"latest_chapter,omitempty"`
	TotalVolumes  int            `json:"total_volumes,omitempty"`
	SeasonOffsets map[int]int    `json:"season_offsets,omitempty"`
}

// ApplySeasonOffset converts a season-local chapter/episode number (e.g., S2 Ep 1 with S2 offset 206)
// into a continuous absolute chapter number (207). Already-absolute numbers (>= offset+1) are returned
// unchanged, and S2+ Episode 0 previews map to offset+0.5 so they never collide with the previous season's finale.
func ApplySeasonOffset(season *int, num float64, offsets map[int]int) float64 {
	if season == nil || *season <= 1 || len(offsets) == 0 {
		return num
	}
	offset := offsets[*season]
	if offset <= 0 {
		return num
	}
	if num >= float64(offset)+1 {
		return num
	}
	if num == 0 {
		return float64(offset) + 0.5
	}
	return float64(offset) + num
}

// ValidateHTTPURL ensures raw is an absolute http or https URL with a non-empty host.
func ValidateHTTPURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%w: empty url", ErrInvalidInput)
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: parse url: %w", ErrInvalidInput, err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: unsupported url scheme %q", ErrInvalidInput, parsed.Scheme)
	}

	if parsed.Host == "" || parsed.Hostname() == "" {
		return fmt.Errorf("%w: url missing host", ErrInvalidInput)
	}

	return nil
}

// CBZImageFormat controls image transcoding when Chapter City packages direct chapter downloads into .cbz archives.
type CBZImageFormat string

// Supported CBZ image packaging formats.
const (
	CBZImageFormatOriginal  CBZImageFormat = "original"
	CBZImageFormatJPEGFirst CBZImageFormat = "jpeg_first"
	CBZImageFormatJPEG      CBZImageFormat = "jpeg"
	CBZImageFormatWebP      CBZImageFormat = "webp"
)

// ParseCBZImageFormat normalizes a CBZ image format string, defaulting to CBZImageFormatOriginal.
func ParseCBZImageFormat(raw string) CBZImageFormat {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(CBZImageFormatJPEGFirst):
		return CBZImageFormatJPEGFirst
	case string(CBZImageFormatJPEG):
		return CBZImageFormatJPEG
	case string(CBZImageFormatWebP):
		return CBZImageFormatWebP
	default:
		return CBZImageFormatOriginal
	}
}
