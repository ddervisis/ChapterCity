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
	ShowAdvanced          bool
	CurrentPath           string
	Username              string
	AuthMethod            domain.AuthMethod
	Badges                NavBadges
	PublicExposureWarning bool
	FlashNotice           string
	FlashError            string
}

// AuthFormView holds state for the Login and initial Setup forms.
type AuthFormView struct {
	Username string
	Error    string
	ReturnTo string
}

// GeneralSettingsView backs Settings -> General.
type GeneralSettingsView struct {
	ListenAddr           string
	BaseURL              string
	AuthMethod           string
	AdminUsername        string
	HasAdminUser         bool
	LogLevel             string
	BackupIntervalDays   int
	BackupRetentionCount int
	NSFWEnabled          bool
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
	WriteSidecarMetadata bool
	SeriesCount          int
	RootPathAccessible   bool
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
	MinSizeMB          int
	MaxSizeMB          int
}

// ProfilesPageView backs Settings -> Profiles.
type ProfilesPageView struct {
	QualityProfiles []QualityProfileView
	ReleaseProfiles []ReleaseProfileView
	AllTiers        []SelectOption
}

// SearchResultView displays one merged metadata search candidate on Add New.
type SearchResultView struct {
	CardID          string
	HitToken        string
	AniListID       string
	MangaDexID      string
	MangaUpdatesID  string
	ExternalURL     string
	ExternalLabel   string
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

// AddSeriesDefaultsView carries cookie-persisted defaults for the Add New Series modal.
type AddSeriesDefaultsView struct {
	LibraryID           string
	QualityProfileID    string
	ReleaseProfileID    string
	MonitoringMode      string
	HideDecimalChapters string // "", "show", "hide"
	StartSearch         bool
}

// AddSeriesModalView backs the Add New Series modal body loaded via GET /add/modal.
type AddSeriesModalView struct {
	Hit                       SearchResultView
	Libraries                 []SelectOption
	QualityProfiles           []SelectOption
	ReleaseProfiles           []SelectOption
	Defaults                  AddSeriesDefaultsView
	GlobalHideDecimalChapters bool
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
	Defaults        AddSeriesDefaultsView
}

// SeriesCardView represents one tracked Series on the Series Index.
type SeriesCardView struct {
	ID                 string
	TitleCanonical     string
	TitleRomaji        string
	Synopsis           string
	LibraryName        string
	QualityProfileName string
	MediaType          string
	PublicationStatus  string
	Monitored          bool
	IsAdult            bool
	CoverURL           string
	StartYear          string
	OwnedVolumes       int
	TotalVolumes       int
	OwnedChapters      int
	TotalChapters      int
	MissingMonitored   int
	ProgressPct        int
	ProgressLabel      string
	ProgressHint       string
}

// PosterPrefsView holds cookie-persisted Series Index poster display options.
type PosterPrefsView struct {
	Size                string // "small" | "medium" | "large"
	DetailedProgressBar bool
	ShowTitle           bool
	ShowMonitored       bool
	ShowRootFolder      bool
	ShowFormat          bool
	ShowQualityProfile  bool
	ShowSearch          bool
	ReturnTo            string
}

// SeriesIndexView backs the Series Index page (/).
type SeriesIndexView struct {
	Query       string
	LibraryID   string
	Status      string
	Sort        string
	SortDir     string
	ViewMode    string // "grid" | "overview" | "table"
	Libraries   []SelectOption
	Series      []SeriesCardView
	TotalCount  int
	PosterPrefs PosterPrefsView
}

// AliasView represents one alternative title on the Series Detail sidebar.
type AliasView struct {
	Alias  string
	Source string
}

// TableColumnView describes one configurable column in a Servarr Table Options dialog.
type TableColumnView struct {
	Key            string
	Label          string
	Visible        bool
	IsFirstMovable bool
	IsLastMovable  bool
}

// TablePrefsView holds ordered column visibility state for a configurable table.
type TablePrefsView struct {
	TableKey         string
	DialogID         string
	ReturnTo         string
	SortCol          string
	SortDir          string
	PinnedFirstLabel string
	PageSize         int
	PageSizeOptions  []int
	Columns          []TableColumnView
}

// ScoreFactorView represents one positive score factor pill in a Score hover breakdown.
type ScoreFactorView struct {
	Label  string
	Points int
}

// ChapterRowView represents one chapter row in the Series Detail chapter table.
type ChapterRowView struct {
	ID              string
	Kind            string
	NumberNumeric   float64
	NumberDisplay   string
	Title           string
	Monitored       bool
	SeriesMonitored bool
	Owned           bool
	IsOfficial      bool
	StatusLabel     string
	ViaVolumeLabel  string
	DownloadState   string // "", "searching", "queued", "downloading", "verifying", "completed", "importing", "import_pending", "failed"
	DownloadLabel   string // e.g. "Queued", "Downloading 8/14", "Verifying…", "Importing…", "Check Failed"
	DownloadError   string // failure tooltip when DownloadState == "failed"
	DownloadPct     int
	Source          string
	ReleasedAt      string
	PageCount       int
	SizeBytes       int64
	SizeLabel       string
	Language        string
	Group           string
	HasScore        bool
	Score           int
	ScoreBreakdown  []ScoreFactorView
	ScoreRejections []string
	FileLabel       string
}

// MediaManagementView backs Settings -> Media Management.
type MediaManagementView struct {
	UseHardlinks          bool
	HideDecimalChapters   bool
	RecycleBinPath        string
	RecycleBinCleanupDays int
	ChapterTemplate       string
	VolumeTemplate        string
	CBZImageFormat        string
	CBZImageQuality       int
	Preview               NamingPreviewView
	Libraries             []LibraryView
	QualityProfiles       []SelectOption
	ReleaseProfiles       []SelectOption
}

// NamingPreviewView holds rendered chapter and volume sample paths for live HTMX preview.
type NamingPreviewView struct {
	ChapterExample string
	VolumeExample  string
}

// ImportRootFolderRowView displays one Root Folder on the Library Import landing table.
type ImportRootFolderRowView struct {
	ID            string
	Name          string
	RootPath      string
	FreeSpace     string
	UnmappedCount int
	Accessible    bool
}

// UnmappedFolderView displays one unmapped disk folder row in the Servarr batch Library Import table.
type UnmappedFolderView struct {
	Index            int
	FolderName       string
	SearchQuery      string
	ComicInfoSeries  string
	ArchiveCount     int
	SampleFiles      []string
	Selected         bool
	MonitoringMode   string
	QualityProfileID string
	ReleaseProfileID string
	SelectedMatch    *SearchResultView
	SuggestedMatches []SearchResultView
}

// ImportFolderCandidatesView holds candidate matches for one unmapped folder's inline Series Match picker.
type ImportFolderCandidatesView struct {
	Index           int
	LibraryID       string
	FolderName      string
	SearchQuery     string
	SelectedMatch   *SearchResultView
	Matches         []SearchResultView
	QualityProfiles []SelectOption
	ReleaseProfiles []SelectOption
}

// ImportRowCheckOOB updates a single row checkbox via HTMX OOB during Select All/None or match selection.
type ImportRowCheckOOB struct {
	Index      int
	FolderName string
	Checked    bool
	Disabled   bool
}

// ImportExistingPageView backs Series -> Library Import (/add/import).
type ImportExistingPageView struct {
	SelectedLibraryID   string
	SelectedLibraryName string
	SelectedLibraryPath string
	DefaultQualityID    string
	DefaultReleaseID    string
	DefaultMonitor      string
	SelectedCount       int
	Scanning            bool
	RootFolders         []ImportRootFolderRowView
	Libraries           []SelectOption
	QualityProfiles     []SelectOption
	ReleaseProfiles     []SelectOption
	UnmappedFolders     []UnmappedFolderView
	ScanError           string
}

// SectionStatsOOB describes an out-of-band update for one section header's counter pill, hover info card, and disk size.
type SectionStatsOOB struct {
	ID        string
	InfoTitle string
	Total     int
	Monitored int
	WithFiles int
	SizeLabel string
}

// SectionSearchOOB describes an out-of-band update for one section header's Automatic Search control.
type SectionSearchOOB struct {
	ID       string
	Heading  string
	Scope    string
	VolumeID string
	Disabled bool
	Title    string
}

// ChapterSwapOOB bundles out-of-band counter and toast updates for HTMX chapter/volume swaps.
type ChapterSwapOOB struct {
	WantedCount         int
	OwnedVolumes        int
	TotalVolumes        int
	Owned               int
	Total               int
	UpdateOwned         bool
	UpdateSearchState   bool
	HasMonitoredTargets bool
	SectionSearch       *SectionSearchOOB
	SectionStats        *SectionStatsOOB
	ToastMsg            string
}

// SeriesPollUpdate bundles active/watched chapter and volume rows plus next poll watch IDs for live 2s polling.
type SeriesPollUpdate struct {
	WatchChapters     []ChapterRowView
	NextWatchChapters []string
	WatchVolumes      []VolumeGroupView
	NextWatchVolumes  []string
}

// ManageFilesBulkSwapView bundles OOB cell & nested-dialog updates after per-row or bulk Manage Files edits.
type ManageFilesBulkSwapView struct {
	SeriesID           string
	InDialog           bool
	SingleFileID       string // non-empty when triggered from a single row's Language pill dialog
	Field              string // "language" | "quality" | "group"
	FileIDs            []string
	Value              string
	Label              string
	LanguageOptions    []SelectOption
	QualityTierOptions []SelectOption
	UpdatedChapters    []ChapterRowView
	ChapterCols        []TableColumnView
	UpdatedVolumes     []VolumeGroupView
	VolumeCols         []TableColumnView
	ToastMsg           string
}

// VolumePackFileView summarizes an owned volume-pack archive attached to a Volume card.
type VolumePackFileView struct {
	Filename       string
	Format         string
	QualityLabel   string
	IsOfficial     bool
	LanguageLabel  string
	ScanlatorGroup string
	PageCount      int
	SizeBytes      int64
	SizeLabel      string
}

// VolumeGroupView groups chapters under one collapsible Volume (or Unassigned).
type VolumeGroupView struct {
	VolumeID          string
	VolumeDisplay     string
	Heading           string
	Monitored         bool
	SeriesMonitored   bool
	DefaultOpen       bool
	LazyChapters      bool
	ChapterPage       int
	ChapterTotalPages int
	ChapterPageStart  int
	ChapterPageEnd    int
	FilteredCount     int
	ChapterQuery      string
	OwnedCount        int
	MonitoredCount    int
	TotalCount        int
	SizeBytes         int64
	SizeLabel         string
	DownloadState     string // "", "searching", "queued", "downloading", "importing", "failed"
	DownloadProgress  int
	DownloadLabel     string
	DownloadError     string
	Chapters          []ChapterRowView
	VolumeFiles       []VolumePackFileView
}

// MediaFileRowView represents one physical archive file on disk in the Manage Files dialog & tab.
type MediaFileRowView struct {
	ID                       string
	Filename                 string
	RelativePath             string
	IsVolumePack             bool
	SizeBytes                int64
	SizeLabel                string
	PageCount                int
	Format                   string
	QualityTier              string
	QualityLabel             string
	ScanlatorGroup           string
	LanguageCode             string
	LanguageLabel            string
	CurrentTarget            string // "", "ch:<id>", "vol:<id>"
	CurrentLabel             string
	CurrentTargetOptionLabel string // exact label matching shared datalist option on large series
	Matched                  bool
	Confidence               int
	MatchSource              string
	ConfidenceHint           string
}

// SeriesDetailView backs the full-width Servarr-style Series Detail page (/series/{id}).
type SeriesDetailView struct {
	ID                               string
	ActiveTab                        string // "chapters" | "files" | "details"
	TitleCanonical                   string
	TitleRomaji                      string
	TitleNative                      string
	LibraryID                        string
	LibraryName                      string
	DiskPath                         string
	DiskSizeLabel                    string
	QualityProfileID                 string
	QualityProfileName               string
	ReleaseProfileID                 string
	ReleaseProfileName               string
	LibraryDefaultReleaseProfileName string
	LibraryOptions                   []SelectOption
	QualityProfileOptions            []SelectOption
	ReleaseProfileOptions            []SelectOption
	MediaType                        string
	ReadingMode                      string
	PublicationStatus                string
	StartDate                        string
	Monitored                        bool
	IsAdult                          bool
	CoverURL                         string
	Synopsis                         string
	Genres                           []string
	Authors                          []string
	Artists                          []string
	Themes                           []string
	FormatTags                       []string
	ExternalLinks                    []domain.ExternalLink
	AniListURL                       string
	MangaDexURL                      string
	MangaUpdatesURL                  string
	AniListScore                     string
	Aliases                          []AliasView
	VolumeGroups                     []VolumeGroupView
	ChapterTablePrefs                TablePrefsView
	VolumeTablePrefs                 TablePrefsView
	VolumesCardOpen                  bool
	AllSectionsExpanded              bool
	HasMonitoredTargets              bool
	MediaFiles                       []MediaFileRowView
	TotalMediaFiles                  int
	FilesPage                        int
	FilesTotalPages                  int
	FilesPageStart                   int
	FilesPageEnd                     int
	FilesScope                       string // "", "chapters", "volumes"
	FilesVolumeID                    string
	FilesScopeHeading                string
	UseTargetDatalist                bool
	UnmatchedFiles                   int
	VolumeOptions                    []SelectOption
	ChapterOptions                   []SelectOption
	QualityTierOptions               []SelectOption
	LanguageOptions                  []SelectOption
	OwnedVolumes                     int
	TotalVolumes                     int
	OwnedChapters                    int
	TotalChapters                    int
	MissingMonitored                 int
	HideDecimalChapters              string // "", "show", "hide"
	GlobalHideDecimalChapters        bool
	HasActiveDownloads               bool
	ChapterSort                      string
	ChapterSortDir                   string
	FilesSort                        string
	FilesSortDir                     string
}

// TimestampView carries a relative display string, an exact local-TZ hover tooltip, and a sortable Unix epoch.
type TimestampView struct {
	Relative string
	Exact    string
	ISO      string
	Unix     int64
}

// ScheduledTaskView represents one periodic task row on System -> Tasks.
type ScheduledTaskView struct {
	Name            string
	IntervalLabel   string
	LastExecutionAt TimestampView
	LastDuration    string
	NextExecutionAt TimestampView
}

// CommandRowView represents one durable SQLite Command Queue entry on System -> Tasks.
type CommandRowView struct {
	ID        string
	Name      string
	Lane      string
	Status    string
	Message   string
	CreatedAt TimestampView
	EndedAt   TimestampView
}

// TasksPageView backs System -> Tasks (/system/tasks).
type TasksPageView struct {
	HasActive      bool
	SortCol        string
	SortDir        string
	ScheduledTasks []ScheduledTaskView
	RecentCommands []CommandRowView
}

// IndexerRowView represents one configured Indexer on Settings -> Indexers.
type IndexerRowView struct {
	ID                      string
	Name                    string
	Kind                    string
	KindLabel               string
	DefinitionID            string
	BaseURL                 string
	HasAPIKey               bool
	CategoriesCSV           string
	Enabled                 bool
	EnableRSS               bool
	EnableInteractiveSearch bool
	EnableAutoSearch        bool
	RateLimitRPM            int
	Priority                int
	UseFlareSolverr         bool
	LastError               string
	LastCheckedAt           string
}

// YAMLDefinitionView represents one loaded scanlator YAML definition (custom > synced).
type YAMLDefinitionView struct {
	ID              string
	Name            string
	BaseURL         string
	Mirrors         []string
	Preset          string
	Language        string
	Tier            string // "custom" | "synced"
	RateLimitMS     int
	UseFlareSolverr bool
	HasIndexer      bool
	Indexer         *IndexerRowView
	RawYAML         string
}

// ScraperTestView holds the live Test Scraper output for a YAML definition.
type ScraperTestView struct {
	DefinitionID   string
	DefinitionName string
	RunID          string
	Running        bool
	StatusText     string
	Query          string
	SeriesHits     []string
	SampleChapters []string
	SamplePages    int
	Error          string
}

// ManifestSourceRowView represents one selectable scanlator source inside the Remote Manifest picker modal.
type ManifestSourceRowView struct {
	ID          string
	Name        string
	Version     string
	Language    string
	NSFW        bool
	BaseURL     string
	Preset      string
	Description string
	Selected    bool
	Synced      bool
	HasCustom   bool
	HasIndexer  bool
}

// ManifestSourcesView backs the HTMX Remote Manifest source picker fragment.
type ManifestSourcesView struct {
	ManifestURL   string
	FilterEnabled bool
	Items         []ManifestSourceRowView
	Error         string
}

// IndexersPageView backs Settings -> Indexers (/settings/indexers).
type IndexersPageView struct {
	FlareSolverrURL       string
	BrowserCDPURL         string
	SourceManifestURL     string
	ManifestFilterEnabled bool
	ManifestSelectedCount int
	Indexers              []IndexerRowView
	Definitions           []YAMLDefinitionView
	NewYAMLTemplate       string
}

// SearchCandidateView displays one Decision-Engine-scored release inside the Interactive Search dialog.
type SearchCandidateView struct {
	GUID            string
	Title           string
	IndexerID       string
	IndexerName     string
	IndexerPriority int
	Protocol        string
	DownloadURL     string
	InfoURL         string
	Coverage        string
	IsVolumePack    bool
	IsComplete      bool
	VolumeStart     float64
	HasVolumeStart  bool
	VolumeEnd       float64
	ChapterStart    float64
	HasChapterStart bool
	ChapterEnd      float64
	QualityTier     string
	QualityLabel    string
	QualityRank     int
	LanguageLabel   string
	LanguageCode    string
	ScanlatorGroup  string
	IsOfficial      bool
	AgeLabel        string
	PublishedAtUnix int64
	SizeLabel       string
	SizeBytes       int64
	Seeders         int
	PageCount       int
	Score           int
	ScoreBreakdown  []ScoreFactorView
	Accepted        bool
	Rejections      []string
}

// CompareSampleView represents one proxied sample page preview inside the Inspect/Compare modal.
type CompareSampleView struct {
	Label      string
	ImageURL   string
	Format     string
	Resolution string
	SizeLabel  string
}

// CompareCandidateView represents one inspected release column inside the Inspect/Compare modal.
type CompareCandidateView struct {
	Candidate       SearchCandidateView
	PageCount       int
	FormatLabel     string
	ResolutionLabel string
	EstSizeLabel    string
	Samples         []CompareSampleView
	SampleError     string
	Error           string
}

// CompareCandidatesView backs the HTMX Inspect / Side-by-Side Compare modal (#compare-candidates-dialog).
type CompareCandidatesView struct {
	SeriesID  string
	ChapterID string
	VolumeID  string
	Error     string
	Items     []CompareCandidateView
}

// ProviderFilterView represents one clickable group/provider filter pill inside Interactive Search.
type ProviderFilterView struct {
	Key        string
	Label      string
	Count      int
	IsOfficial bool
}

// IndexerProgressView displays one indexer's live status during Interactive Search.
type IndexerProgressView struct {
	IndexerName  string
	State        string // "running" | "done" | "error"
	Phase        string
	HitCount     int
	ElapsedLabel string
	Error        string
}

// InteractiveSearchView backs the Interactive Search modal table for Series, Volume, or Chapter.
type InteractiveSearchView struct {
	SearchID        string
	PollURL         string
	Running         bool
	Expired         bool
	CompletedCount  int
	SeriesID        string
	ChapterID       string
	VolumeID        string
	SeriesTitle     string
	TargetLabel     string
	EnabledIndexers int
	ActiveProvider  string
	SortCol         string
	SortDir         string
	TotalCandidates int
	OfficialCount   int
	Indexers        []IndexerProgressView
	ProviderFilters []ProviderFilterView
	Candidates      []SearchCandidateView
	Warnings        []string
}

// DownloadClientRowView represents one configured DownloadClient on Settings -> Download Clients.
type DownloadClientRowView struct {
	ID                     string
	Name                   string
	Kind                   string
	KindLabel              string
	Enabled                bool
	Priority               int
	Host                   string
	Port                   int
	UseSSL                 bool
	URLBase                string
	Username               string
	HasPassword            bool
	HasAPIKey              bool
	Category               string
	PostImportCategory     string
	InitialState           string
	SequentialOrder        bool
	FirstAndLastFirst      bool
	ContentLayout          string
	RemotePathFrom         string
	RemotePathTo           string
	MaxConcurrentDownloads int
	PageDelayMS            int
}

// DownloadClientsPageView backs Settings -> Download Clients (/settings/downloaders).
type DownloadClientsPageView struct {
	Clients []DownloadClientRowView
}

// QueueRowView represents one TrackedDownload row on Activity -> Queue.
type QueueRowView struct {
	ID             string
	SeriesID       string
	SeriesTitle    string
	ClientName     string
	IndexerName    string
	ReleaseTitle   string
	Protocol       string
	QualityLabel   string
	State          string
	ProgressPct    int
	ProgressLabel  string
	SizeBytes      int64
	SizeLabel      string
	StatusMessage  string
	GrabbedAt      string
	GrabbedAtUnix  int64
	VolumeOptions  []SelectOption
	ChapterOptions []SelectOption
}

// QueuePageView backs Activity -> Queue (/activity/queue).
type QueuePageView struct {
	HasActive  bool
	SortCol    string
	SortDir    string
	Page       int
	TotalPages int
	TotalCount int
	PageSize   int
	TablePrefs TablePrefsView
	Items      []QueueRowView
}

// HistoryRowView represents one audit entry on Activity -> History.
type HistoryRowView struct {
	ID             string
	SeriesID       string
	SeriesTitle    string
	EventType      string
	TargetLabel    string
	ReleaseTitle   string
	SourceName     string
	QualityLabel   string
	Language       string
	Protocol       string
	ReleaseGroup   string
	RelativePath   string
	Message        string
	VerifiedLabel  string
	OccurredAt     TimestampView
	ReturnSeriesID string
	ReturnScope    string
	ReturnVolumeID string
}

// HistoryPageView backs Activity -> History (/activity/history).
type HistoryPageView struct {
	ActiveFilter       string
	SortCol            string
	SortDir            string
	Page               int
	TotalPages         int
	TotalCount         int
	PageSize           int
	HasActiveDownloads bool
	TablePrefs         TablePrefsView
	Items              []HistoryRowView
}

// SeriesHistoryDialogView backs the History modal opened from the Series Detail top toolbar or section headers.
type SeriesHistoryDialogView struct {
	SeriesID     string
	Scope        string
	VolumeID     string
	Heading      string
	EmptyMessage string
	Items        []HistoryRowView
}

// BlocklistItemView represents one blocked release on Activity -> Blocklist.
type BlocklistItemView struct {
	ID           string
	SeriesID     string
	SeriesTitle  string
	ReleaseTitle string
	IndexerName  string
	Protocol     string
	SourceURL    string
	Reason       string
	BlockedAt    TimestampView
}

// BlocklistPageView backs Activity -> Blocklist (/activity/blocklist).
type BlocklistPageView struct {
	SortCol    string
	SortDir    string
	Page       int
	TotalPages int
	TotalCount int
	PageSize   int
	TablePrefs TablePrefsView
	Items      []BlocklistItemView
}

// WantedRowView represents one missing or cutoff-unmet chapter row on Wanted.
type WantedRowView struct {
	ChapterID       string
	SeriesID        string
	SeriesTitle     string
	SeriesMonitored bool
	LibraryName     string
	VolumeDisplay   string
	NumberNumeric   float64
	NumberDisplay   string
	ChapterTitle    string
	ReleasedAt      string
	CurrentQuality  string
	CutoffQuality   string
	DownloadState   string
	DownloadLabel   string
}

// WantedPageView backs Wanted -> Missing (/wanted/missing) and Wanted -> Cutoff Unmet (/wanted/cutoff).
type WantedPageView struct {
	Tab                string // "missing" | "cutoff"
	Filter             string // "monitored" | "all"
	LibraryID          string
	Libraries          []SelectOption
	SortCol            string
	SortDir            string
	Page               int
	TotalPages         int
	TotalCount         int
	PageSize           int
	HasActiveDownloads bool
	TablePrefs         TablePrefsView
	Items              []WantedRowView
}

// CalendarItemView represents one release (or collapsed same-day release group) inside a Calendar day cell.
type CalendarItemView struct {
	SeriesID      string
	SeriesTitle   string
	NumberDisplay string
	ChapterTitle  string
	Status        string // "owned" | "upcoming" | "missing" | "unmonitored"
	Estimated     bool
	Count         int // >1 when multiple releases for a series on the same day are collapsed
}

// CalendarDayView represents one calendar day tile in Month, Week, Forecast, or Day view.
type CalendarDayView struct {
	DateISO      string
	ColumnHeader string // e.g. "Mon 28/12", "Yesterday", "Monday"
	DayLabel     string // e.g. "Mon"
	DayNumber    string // e.g. "25"
	MonthShort   string // e.g. "Dec"
	IsToday      bool
	InFocusMonth bool
	Items        []CalendarItemView
}

// CalendarAgendaRowView represents one chronological release entry in Agenda view.
type CalendarAgendaRowView struct {
	DateISO       string
	DateLabel     string
	SeriesID      string
	SeriesTitle   string
	NumberDisplay string
	ChapterTitle  string
	Status        string
	Estimated     bool
}

// CalendarPrefsView holds cookie-persisted Calendar Options modal preferences.
type CalendarPrefsView struct {
	CollapseMultiple bool
	FirstDayOfWeek   string // "monday" | "sunday"
	ReturnTo         string
}

// CalendarPageView backs Calendar (/calendar) across Month, Week, Forecast, Day, and Agenda views.
type CalendarPageView struct {
	ViewMode       string // "month" | "week" | "forecast" | "day" | "agenda"
	Filter         string // "monitored" | "all"
	Heading        string
	FocusDateISO   string
	WindowFromISO  string
	WindowToISO    string
	PrevURL        string
	TodayURL       string
	NextURL        string
	MonthURL       string
	WeekURL        string
	ForecastURL    string
	DayURL         string
	AgendaURL      string
	ICalURL        string
	WeekdayHeaders []string
	MissingCount   int
	Prefs          CalendarPrefsView
	Days           []CalendarDayView
	AgendaRows     []CalendarAgendaRowView
}

// ConnectionRowView represents one configured Connection on Settings -> Connections.
type ConnectionRowView struct {
	ID            string
	Name          string
	Kind          string
	KindLabel     string
	Enabled       bool
	OnGrab        bool
	OnImport      bool
	OnUpgrade     bool
	OnHealthIssue bool
	URL           string
	LibraryID     string
	Topic         string
	Username      string
	HasSecret     bool
}

// ConnectionsPageView backs Settings -> Connections (/settings/connections).
type ConnectionsPageView struct {
	Connections []ConnectionRowView
}

// HealthIssueView represents one diagnostic health check card on System -> Status.
type HealthIssueView struct {
	Severity string // "error" | "warn"
	Source   string
	Message  string
}

// DiskSpaceRowView represents filesystem capacity for one directory on System -> Status.
type DiskSpaceRowView struct {
	Label      string
	Path       string
	FreeLabel  string
	TotalLabel string
	UsedPct    int
	Missing    bool
}

// SystemStatusPageView backs System -> Status (/system/status).
type SystemStatusPageView struct {
	AppVersion      string
	GoVersion       string
	OSArch          string
	Uptime          string
	ConfigDir       string
	DBPath          string
	DBSizeLabel     string
	AuthMethod      string
	HardlinksActive bool
	PendingRestore  bool
	DiskSpaces      []DiskSpaceRowView
	HealthIssues    []HealthIssueView
}

// BackupRowView represents one SQLite VACUUM INTO backup ZIP on System -> Backup.
type BackupRowView struct {
	Name        string
	SizeLabel   string
	Trigger     string
	SHA256Short string
	CreatedAt   TimestampView
}

// SystemBackupPageView backs System -> Backup (/system/backup).
type SystemBackupPageView struct {
	PendingRestore bool
	Backups        []BackupRowView
}

// LogRowView represents one structured log line on System -> Logs.
type LogRowView struct {
	Time    TimestampView
	Level   string
	Message string
	Attrs   string
}

// SystemLogsPageView backs System -> Logs (/system/logs).
type SystemLogsPageView struct {
	ActiveLevel string
	Entries     []LogRowView
}

// APIParamView describes one path or query parameter auto-extracted from OpenAPI.
type APIParamView struct {
	Name        string
	In          string // "path" | "query"
	Type        string
	Required    bool
	Default     string
	Description string
}

// APIBodyFieldView describes one JSON request body property auto-extracted from OpenAPI.
type APIBodyFieldView struct {
	Name        string
	Type        string
	Required    bool
	Description string
}

// APIResponseView describes one HTTP status code and description auto-extracted from OpenAPI.
type APIResponseView struct {
	Code        string
	Description string
}

// APIEndpointView describes one /api/v1 endpoint on /api/v1/docs.
type APIEndpointView struct {
	Method     string
	Path       string
	Summary    string
	StatusCode string
	Params     []APIParamView
	BodyFields []APIBodyFieldView
	Responses  []APIResponseView
}

// APIEndpointGroupView groups /api/v1 endpoints by tag on /api/v1/docs.
type APIEndpointGroupView struct {
	Tag       string
	Endpoints []APIEndpointView
}

// APIDocsPageView backs /api/v1/docs.
type APIDocsPageView struct {
	Version string
	SpecURL string
	Groups  []APIEndpointGroupView
}

// FileBrowserEntryView represents one folder or file row inside the Servarr-style File Browser modal.
type FileBrowserEntryView struct {
	Name     string
	Path     string
	IsDir    bool
	Selected bool
}

// FileBrowserView backs the zero-JS HTMX File/Folder Browser modal (#fs-browser-dialog).
type FileBrowserView struct {
	TargetID     string
	Mode         string // "dir" | "manifest"
	CurrentDir   string
	ParentDir    string
	SelectedPath string
	Error        string
	Entries      []FileBrowserEntryView
}

// FileBrowserInputOOBView renders an out-of-band <input> replacement when Ok is clicked in File Browser.
type FileBrowserInputOOBView struct {
	ID          string
	Name        string
	Form        string
	Value       string
	Placeholder string
	Class       string
	Required    bool
}
