// Package view defines plain view-model structs passed from internal/web handlers to templ templates.
package view

import "github.com/ddervisis/ChapterCity/internal/domain"

// NavBadges carries live sidebar badge counts rendered in the Servarr console rail.
type NavBadges struct {
	WantedCount  int
	QueueCount   int
	HealthIssues int
}

// PageMeta holds shared document head, theme cookie, auth, and sidebar state.
type PageMeta struct {
	Title                 string
	Description           string
	ActiveNav             string // "series", "add", "wanted", "activity", "calendar", "settings", "system"
	ActiveSubNav          string // optional sub-section highlight
	ThemeChoice           domain.ThemeChoice
	CurrentPath           string
	Username              string
	AuthMethod            domain.AuthMethod
	Badges                NavBadges
	PublicExposureWarning bool
	FlashNotice           string
	FlashError            string
}

// WorkspaceSection describes a console section placeholder for upcoming milestones.
type WorkspaceSection struct {
	Eyebrow     string
	Heading     string
	Summary     string
	Milestone   string
	StatusLabel string
	Checks      []StatusCheck
}

// StatusCheck represents a single system or bootstrap diagnostic tile.
type StatusCheck struct {
	Label  string
	Value  string
	Status string // "ok", "warn", "info"
}

// AuthFormView holds state for the Login and initial Setup forms.
type AuthFormView struct {
	Username string
	Error    string
	ReturnTo string
}

// GeneralSettingsView backs Settings -> General.
type GeneralSettingsView struct {
	Checks      []StatusCheck
	NSFWEnabled bool
}

// SelectOption is a reusable ID/Label option for HTML <select> controls.
type SelectOption struct {
	ID    string
	Label string
}

// LibraryView represents one named Library card in Settings -> Libraries.
type LibraryView struct {
	ID                   string
	Name                 string
	RootPath             string
	QualityProfileID     string
	QualityProfileName   string
	ReleaseProfileID     string
	ReleaseProfileName   string
	NamingTemplate       string
	VolumeNamingTemplate string
	TranscodeWebP        bool
	WebPQuality          int
	WriteSidecarMetadata bool
	SeriesCount          int
	RootPathAccessible   bool
}

// LibrariesPageView backs Settings -> Libraries.
type LibrariesPageView struct {
	Libraries       []LibraryView
	QualityProfiles []SelectOption
	ReleaseProfiles []SelectOption
	DefaultNaming   string
	DefaultVolName  string
}

// QualityTierView displays one tier row inside a QualityProfile card.
type QualityTierView struct {
	Tier    string
	Label   string
	Enabled bool
	IsFirst bool
	IsLast  bool
}

// QualityProfileView represents one QualityProfile in Settings -> Profiles.
type QualityProfileView struct {
	ID                        string
	Name                      string
	UpgradeAllowed            bool
	UpgradeVolumeOverChapters bool
	CutoffTier                string
	CutoffLabel               string
	Tiers                     []QualityTierView
}

// ReleaseProfileView represents one ReleaseProfile in Settings -> Profiles.
type ReleaseProfileView struct {
	ID                 string
	Name               string
	PreferredLanguages []string
	PreferredGroups    []string
	IgnoredGroups      []string
	MustContain        []string
	MustNotContain     []string
	PreferProtocol     string
}

// ProfilesPageView backs Settings -> Profiles.
type ProfilesPageView struct {
	QualityProfiles []QualityProfileView
	ReleaseProfiles []ReleaseProfileView
	AllTiers        []SelectOption
}

// SearchResultView displays one merged metadata search candidate on Add New.
type SearchResultView struct {
	AniListID       string
	MangaDexID      string
	MangaUpdatesID  string
	TitleCanonical  string
	TitleRomaji     string
	TitleNative     string
	MediaType       string
	Status          string
	StartDate       string
	StartYear       string
	IsAdult         bool
	CoverURL        string
	Description     string
	Genres          []string
	Authors         []string
	Artists         []string
	AniListScore    string
	LatestChapter   string
	Sources         []string
	ExistingID      string
	TitleCandidates []string
}

// AddSeriesPageView backs Add New -> Search & Add Series.
type AddSeriesPageView struct {
	Query           string
	NSFWAllowed     bool
	IncludeNSFW     bool
	HasSearched     bool
	SearchError     string
	Results         []SearchResultView
	Libraries       []SelectOption
	QualityProfiles []SelectOption
	ReleaseProfiles []SelectOption
}

// SeriesCardView represents one tracked Series on the Series Index.
type SeriesCardView struct {
	ID                string
	TitleCanonical    string
	TitleRomaji       string
	LibraryName       string
	MediaType         string
	PublicationStatus string
	Monitored         bool
	IsAdult           bool
	CoverURL          string
	StartYear         string
	OwnedChapters     int
	TotalChapters     int
	MissingMonitored  int
	ProgressPct       int
}

// SeriesIndexView backs the Series Index page (/).
type SeriesIndexView struct {
	Query      string
	LibraryID  string
	Status     string
	Sort       string
	ViewMode   string // "grid" | "table"
	Libraries  []SelectOption
	Series     []SeriesCardView
	TotalCount int
}

// AliasView represents one alternative title on the Series Detail sidebar.
type AliasView struct {
	Alias  string
	Source string
}

// ChapterRowView represents one chapter row in the Series Detail chapter tree.
type ChapterRowView struct {
	ID            string
	Kind          string
	NumberDisplay string
	Title         string
	Monitored     bool
	Owned         bool
	StatusLabel   string
	Source        string
	ReleasedAt    string
	FileLabel     string
}

// VolumeGroupView groups chapters under one collapsible Volume (or Unassigned).
type VolumeGroupView struct {
	VolumeID      string
	VolumeDisplay string
	Heading       string
	Monitored     bool
	OwnedCount    int
	TotalCount    int
	Chapters      []ChapterRowView
}

// SeriesDetailView backs the MangaDex-style Series Detail page (/series/{id}).
type SeriesDetailView struct {
	ID                 string
	TitleCanonical     string
	TitleRomaji        string
	TitleNative        string
	LibraryName        string
	DiskPath           string
	QualityProfileName string
	ReleaseProfileName string
	MediaType          string
	ReadingMode        string
	PublicationStatus  string
	StartDate          string
	Monitored          bool
	IsAdult            bool
	CoverURL           string
	Synopsis           string
	Genres             []string
	Authors            []string
	Artists            []string
	Themes             []string
	FormatTags         []string
	ExternalLinks      []domain.ExternalLink
	AniListURL         string
	MangaDexURL        string
	MangaUpdatesURL    string
	AniListScore       string
	Aliases            []AliasView
	VolumeGroups       []VolumeGroupView
	OwnedChapters      int
	TotalChapters      int
	MissingMonitored   int
}
