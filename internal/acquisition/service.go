// Package acquisition orchestrates Indexer persistence (AES-256-GCM encrypted API keys),
// FlareSolverr & Source Manifest settings, 3-tier YAML scanlator definition management,
// concurrent multi-indexer Interactive/Automatic Search via the Decision Engine, and Grab recording.
package acquisition

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	ccrypto "github.com/ddervisis/ChapterCity/internal/crypto"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/decision"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/ent/blocklistitem"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/historyevent"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/importer"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/indexer/scanlator"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/notify"
)

const (
	defaultSingletonKey = "default"
	maxSearchWorkers    = 4
)

// GlobalSettings holds FlareSolverr URL, optional Headless Browser (CDP) URL, and optional manifest location.
type GlobalSettings struct {
	FlareSolverrURL   string
	BrowserCDPURL     string
	SourceManifestURL string
}

// IndexerInput holds validated form/API inputs for creating or updating an Indexer.
type IndexerInput struct {
	Name                    string
	Kind                    entindexer.Kind
	DefinitionID            string
	BaseURL                 string
	APIKey                  string // blank on update keeps existing encrypted key
	Categories              []int
	Enabled                 bool
	EnableRSS               bool
	EnableInteractiveSearch bool
	EnableAutoSearch        bool
	RateLimitRPM            int
	Priority                int
	UseFlareSolverr         bool
}

// IndexerSummary exposes safe non-secret Indexer configuration to UI/API layers.
type IndexerSummary struct {
	Entity    *ent.Indexer
	HasAPIKey bool
}

// SearchRequest scopes an Interactive or Automatic search on a Series, Volume, or Chapter.
type SearchRequest struct {
	SeriesID  uuid.UUID
	VolumeID  *uuid.UUID
	ChapterID *uuid.UUID
	Scope     string // "", "chapters", "volumes"
	Auto      bool   // true = filter to EnableAutoSearch indexers; false = EnableInteractiveSearch
}

// SearchResponse returns ranked candidates alongside any non-fatal per-indexer warnings.
type SearchResponse struct {
	SeriesTitle       string
	TargetLabel       string
	EnabledIndexers   int
	IndexerPriorities map[string]int
	Candidates        []decision.EvaluatedRelease
	Warnings          []string
}

// GrabInput describes a user or automated Grab of a ranked release.
type GrabInput struct {
	SeriesID       uuid.UUID
	ChapterID      *uuid.UUID
	VolumeID       *uuid.UUID
	IndexerID      *uuid.UUID
	ReleaseTitle   string
	IndexerName    string
	Protocol       domain.Protocol
	DownloadURL    string
	QualityTier    string
	LanguageCode   string
	ScanlatorGroup string
}

// DownloadImporter imports completed TrackedDownloads into a series Library.
type DownloadImporter interface {
	ImportTrackedDownload(ctx context.Context, trackedID uuid.UUID, manual *importer.ManualTarget) (*importer.ImportResult, error)
}

// Service coordinates indexers, YAML definitions, decision scoring, download clients, and tracked downloads.
type Service struct {
	store      *db.Store
	cipher     *ccrypto.Cipher
	publicHTTP *http.Client
	localHTTP  *http.Client
	sources    *scanlator.Store
	engine     *scanlator.Engine
	stagingDir string
	importer   DownloadImporter
	notifier   notify.Dispatcher
	logger     *slog.Logger

	dlMu          sync.Mutex
	cbzNotify     chan struct{}
	activeCancels map[uuid.UUID]context.CancelFunc
	dlCancel      context.CancelFunc
	dlWG          sync.WaitGroup
	dlStarted     bool
}

// NewService constructs the acquisition & download management service.
func NewService(
	store *db.Store,
	cipher *ccrypto.Cipher,
	configDir string,
	publicHTTP *http.Client,
	localHTTP *http.Client,
	imp DownloadImporter,
	notifier notify.Dispatcher,
	logger *slog.Logger,
) (*Service, error) {
	if logger == nil {
		logger = slog.Default()
	}

	sourceStore, err := scanlator.NewStore(configDir, publicHTTP)
	if err != nil {
		return nil, fmt.Errorf("init scanlator store: %w", err)
	}

	return &Service{
		store:         store,
		cipher:        cipher,
		publicHTTP:    publicHTTP,
		localHTTP:     localHTTP,
		sources:       sourceStore,
		engine:        scanlator.NewEngine(publicHTTP),
		stagingDir:    filepath.Join(configDir, "staging"),
		importer:      imp,
		notifier:      notifier,
		logger:        logger,
		cbzNotify:     make(chan struct{}, 1),
		activeCancels: make(map[uuid.UUID]context.CancelFunc),
	}, nil
}

// GetGlobalSettings returns FlareSolverrURL and SourceManifestURL from AppSetting.
func (s *Service) GetGlobalSettings(ctx context.Context) (GlobalSettings, error) {
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return GlobalSettings{
				FlareSolverrURL: domain.DefaultFlareSolverrURL,
				BrowserCDPURL:   domain.DefaultBrowserCDPURL,
			}, nil
		}
		return GlobalSettings{}, fmt.Errorf("load indexer global settings: %w", err)
	}

	return GlobalSettings{
		FlareSolverrURL:   row.FlaresolverrURL,
		BrowserCDPURL:     row.BrowserCdpURL,
		SourceManifestURL: row.SourceManifestURL,
	}, nil
}

// UpdateGlobalSettings validates and persists FlareSolverrURL, BrowserCDPURL, and SourceManifestURL.
func (s *Service) UpdateGlobalSettings(ctx context.Context, in GlobalSettings) error {
	flare := strings.TrimSpace(in.FlareSolverrURL)
	if flare != "" {
		if err := domain.ValidateHTTPURL(flare); err != nil {
			return err
		}
	}
	browserCDP := strings.TrimSpace(in.BrowserCDPURL)
	if browserCDP != "" {
		if err := domain.ValidateHTTPURL(browserCDP); err != nil {
			return err
		}
	}
	manifest := strings.TrimSpace(in.SourceManifestURL)
	if manifest != "" {
		if err := scanlator.ValidateManifestLocation(manifest); err != nil {
			return err
		}
	}

	row, err := s.store.WriteClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query app settings: %w", err)
		}
		_, cErr := s.store.WriteClient().AppSetting.Create().
			SetSingletonKey(defaultSingletonKey).
			SetFlaresolverrURL(flare).
			SetBrowserCdpURL(browserCDP).
			SetSourceManifestURL(manifest).
			Save(ctx)
		return cErr
	}

	_, uErr := s.store.WriteClient().AppSetting.UpdateOneID(row.ID).
		SetFlaresolverrURL(flare).
		SetBrowserCdpURL(browserCDP).
		SetSourceManifestURL(manifest).
		Save(ctx)
	return uErr
}

// TestFlareSolverr verifies rawURL (or the persisted FlareSolverr URL when blank) is reachable.
func (s *Service) TestFlareSolverr(ctx context.Context, rawURL string) error {
	endpoint := strings.TrimSpace(rawURL)
	if endpoint == "" {
		flare := s.buildFlareClient(ctx)
		if flare == nil {
			return fmt.Errorf("%w: FlareSolverr URL is not configured", domain.ErrInvalidInput)
		}
		return flare.Test(ctx)
	}
	if err := domain.ValidateHTTPURL(endpoint); err != nil {
		return err
	}
	flare := &indexer.FlareSolverrClient{Endpoint: endpoint, HTTPClient: s.localHTTP}
	return flare.Test(ctx)
}

// TestBrowserCDP verifies rawURL (or the persisted browser URL when blank) responds on /json/version.
func (s *Service) TestBrowserCDP(ctx context.Context, rawURL string) error {
	endpoint := strings.TrimSpace(rawURL)
	if endpoint == "" {
		cdp := s.buildCDPClient(ctx)
		if cdp == nil {
			return fmt.Errorf("%w: Headless Browser URL is not configured", domain.ErrInvalidInput)
		}
		return cdp.Ping(ctx)
	}
	if err := domain.ValidateHTTPURL(endpoint); err != nil {
		return err
	}
	cdp := &indexer.CDPClient{Endpoint: endpoint, HTTPClient: s.localHTTP}
	return cdp.Ping(ctx)
}

// ReloadDefinitions forces an immediate reload of /config/sources/{custom,synced} from disk.
func (s *Service) ReloadDefinitions() error {
	return s.sources.Reload()
}

// ListDefinitions returns all loaded YAML definitions (custom > synced).
func (s *Service) ListDefinitions() []scanlator.LoadedDefinition {
	return s.sources.List()
}

// SaveCustomDefinition validates and saves rawYAML to /config/sources/custom/<id>.yaml via os.Root.
func (s *Service) SaveCustomDefinition(rawYAML []byte) (scanlator.Definition, error) {
	return s.sources.SaveCustom(rawYAML)
}

// DeleteCustomDefinition removes a user override from /config/sources/custom/<id>.yaml.
func (s *Service) DeleteCustomDefinition(id string) error {
	return s.sources.DeleteCustom(id)
}

// ManifestSourceItem combines one remote manifest entry with its local selection/sync/indexer state.
type ManifestSourceItem struct {
	Entry      scanlator.ManifestEntry
	Selected   bool
	Synced     bool
	HasCustom  bool
	HasIndexer bool
}

// ManifestCatalog holds the live remote manifest entries and local selection state for the UI picker.
type ManifestCatalog struct {
	ManifestURL   string
	FilterEnabled bool
	Items         []ManifestSourceItem
}

// GetManifestSelection returns the persisted remote manifest selection configuration.
func (s *Service) GetManifestSelection() (scanlator.SelectionConfig, error) {
	return s.sources.GetSelection()
}

// BrowseManifest fetches the configured remote manifest and annotates each entry with local state.
func (s *Service) BrowseManifest(ctx context.Context) (ManifestCatalog, error) {
	gs, err := s.GetGlobalSettings(ctx)
	if err != nil {
		return ManifestCatalog{}, err
	}
	if gs.SourceManifestURL == "" {
		return ManifestCatalog{}, fmt.Errorf("%w: remote definition manifest URL is not configured", domain.ErrInvalidInput)
	}

	manifest, err := s.sources.FetchManifest(ctx, gs.SourceManifestURL)
	if err != nil {
		return ManifestCatalog{}, err
	}

	sel, err := s.sources.GetSelection()
	if err != nil {
		return ManifestCatalog{}, err
	}
	idxRows, err := s.ListIndexers(ctx)
	if err != nil {
		return ManifestCatalog{}, err
	}

	return ManifestCatalog{
		ManifestURL:   gs.SourceManifestURL,
		FilterEnabled: sel.FilterEnabled,
		Items:         buildManifestSourceItems(manifest.Definitions, sel, s.sources.List(), idxRows),
	}, nil
}

func buildManifestSourceItems(
	entries []scanlator.ManifestEntry,
	sel scanlator.SelectionConfig,
	loadedDefs []scanlator.LoadedDefinition,
	idxRows []IndexerSummary,
) []ManifestSourceItem {
	selectedSet := make(map[string]struct{}, len(sel.SelectedIDs))
	for _, id := range sel.SelectedIDs {
		selectedSet[id] = struct{}{}
	}
	loadedMap := make(map[string]scanlator.LoadedDefinition, len(loadedDefs))
	for _, d := range loadedDefs {
		loadedMap[d.Def.ID] = d
	}
	indexerSet := make(map[string]struct{}, len(idxRows))
	for _, r := range idxRows {
		if r.Entity.DefinitionID != "" {
			indexerSet[r.Entity.DefinitionID] = struct{}{}
		}
	}

	items := make([]ManifestSourceItem, 0, len(entries))
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		_, inSelection := selectedSet[id]
		loaded, isLoaded := loadedMap[id]
		_, hasIdx := indexerSet[id]
		items = append(items, ManifestSourceItem{
			Entry:      entry,
			Selected:   !sel.FilterEnabled || inSelection,
			Synced:     isLoaded && (loaded.Tier == scanlator.TierSynced || loaded.Tier == scanlator.TierCustom),
			HasCustom:  isLoaded && loaded.Tier == scanlator.TierCustom,
			HasIndexer: hasIdx,
		})
	}

	return items
}

// SaveManifestSelectionAndSync persists selected remote manifest IDs, syncs only checked definitions
// (pruning unchecked ones from /config/sources/synced/), and optionally auto-enables newly synced sources as Indexers.
func (s *Service) SaveManifestSelectionAndSync(ctx context.Context, selectedIDs []string, autoEnable bool) (*scanlator.SyncResult, int, error) {
	if err := s.sources.SaveSelection(selectedIDs); err != nil {
		return nil, 0, err
	}

	res, err := s.SyncDefinitions(ctx)
	if err != nil {
		return nil, 0, err
	}
	if !autoEnable || len(selectedIDs) == 0 {
		return res, 0, nil
	}

	enabledCount, err := s.autoEnableSelectedDefinitions(ctx, selectedIDs)
	return res, enabledCount, err
}

func (s *Service) autoEnableSelectedDefinitions(ctx context.Context, selectedIDs []string) (int, error) {
	existing, err := s.ListIndexers(ctx)
	if err != nil {
		return 0, err
	}
	registered := make(map[string]struct{}, len(existing))
	for _, r := range existing {
		if r.Entity.DefinitionID != "" {
			registered[r.Entity.DefinitionID] = struct{}{}
		}
	}

	enabled := 0
	for _, rawID := range selectedIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, ok := registered[id]; ok {
			continue
		}
		loaded, ok := s.sources.Get(id)
		if !ok {
			continue
		}
		_, cErr := s.CreateIndexer(ctx, IndexerInput{
			Name:                    loaded.Def.Name,
			Kind:                    entindexer.KindDirectYaml,
			DefinitionID:            loaded.Def.ID,
			Enabled:                 true,
			EnableRSS:               true,
			EnableInteractiveSearch: true,
			EnableAutoSearch:        true,
			Priority:                25,
			RateLimitRPM:            30,
			UseFlareSolverr:         loaded.Def.UseFlareSolver,
		})
		if cErr == nil {
			registered[id] = struct{}{}
			enabled++
		}
	}

	return enabled, nil
}

// SyncDefinitions downloads and verifies YAML definitions from the configured SourceManifestURL.
func (s *Service) SyncDefinitions(ctx context.Context) (*scanlator.SyncResult, error) {
	gs, err := s.GetGlobalSettings(ctx)
	if err != nil {
		return nil, err
	}
	if gs.SourceManifestURL == "" {
		return &scanlator.SyncResult{}, nil
	}

	return s.sources.SyncManifest(ctx, gs.SourceManifestURL)
}

// TestDefinition runs a live search -> chapters -> pages smoke test against a YAML definition ID.
func (s *Service) TestDefinition(ctx context.Context, defID, sampleQuery string) (scanlator.TestReport, error) {
	return s.TestDefinitionWithProgress(ctx, defID, sampleQuery, nil)
}

// TestDefinitionWithProgress runs a live smoke test with step-by-step progress callbacks.
func (s *Service) TestDefinitionWithProgress(
	ctx context.Context,
	defID, sampleQuery string,
	onProgress func(step string, partial scanlator.TestReport),
) (scanlator.TestReport, error) {
	loaded, ok := s.sources.Get(defID)
	if !ok {
		return scanlator.TestReport{}, fmt.Errorf("%w: definition %q not found", domain.ErrNotFound, defID)
	}
	proxies := s.buildBrowserProxies(ctx)
	return s.engine.RunTestWithProgress(ctx, loaded.Def, sampleQuery, proxies, onProgress), nil
}

// ListIndexers returns all configured indexers ordered by priority then name.
func (s *Service) ListIndexers(ctx context.Context) ([]IndexerSummary, error) {
	rows, err := s.store.ReadClient().Indexer.Query().
		Order(ent.Asc(entindexer.FieldPriority), ent.Asc(entindexer.FieldName)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list indexers: %w", err)
	}

	out := make([]IndexerSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, IndexerSummary{
			Entity:    r,
			HasAPIKey: r.APIKeyEnc != "",
		})
	}

	return out, nil
}

// CreateIndexer validates and persists a new Torznab, Newznab, MangaDex, or Direct YAML Indexer.
func (s *Service) CreateIndexer(ctx context.Context, in IndexerInput) (*ent.Indexer, error) {
	clean, err := s.validateIndexerInput(in)
	if err != nil {
		return nil, err
	}

	if clean.Kind == entindexer.KindDirectYaml && clean.DefinitionID != "" {
		exists, existErr := s.store.ReadClient().Indexer.Query().
			Where(
				entindexer.KindEQ(entindexer.KindDirectYaml),
				entindexer.DefinitionIDEQ(clean.DefinitionID),
			).
			Exist(ctx)
		if existErr != nil {
			return nil, fmt.Errorf("check existing yaml indexer: %w", existErr)
		}
		if exists {
			return nil, fmt.Errorf("%w: YAML scanlator %q is already registered as an indexer", domain.ErrConflict, clean.DefinitionID)
		}
	}

	encKey, err := s.encryptOptionalSecret(clean.APIKey)
	if err != nil {
		return nil, err
	}

	created, err := s.store.WriteClient().Indexer.Create().
		SetName(clean.Name).
		SetKind(clean.Kind).
		SetDefinitionID(clean.DefinitionID).
		SetBaseURL(clean.BaseURL).
		SetAPIKeyEnc(encKey).
		SetCategoriesJSON(clean.Categories).
		SetEnabled(clean.Enabled).
		SetEnableRss(clean.EnableRSS).
		SetEnableInteractiveSearch(clean.EnableInteractiveSearch).
		SetEnableAutoSearch(clean.EnableAutoSearch).
		SetRateLimitRpm(clean.RateLimitRPM).
		SetPriority(clean.Priority).
		SetUseFlaresolverr(clean.UseFlareSolverr).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: indexer name %q already exists", domain.ErrConflict, clean.Name)
		}
		return nil, fmt.Errorf("create indexer: %w", err)
	}

	return created, nil
}

// UpdateIndexer updates an existing Indexer (preserving existing encrypted API key when APIKey is blank).
func (s *Service) UpdateIndexer(ctx context.Context, id uuid.UUID, in IndexerInput) (*ent.Indexer, error) {
	clean, err := s.validateIndexerInput(in)
	if err != nil {
		return nil, err
	}

	u := s.store.WriteClient().Indexer.UpdateOneID(id).
		SetName(clean.Name).
		SetKind(clean.Kind).
		SetDefinitionID(clean.DefinitionID).
		SetBaseURL(clean.BaseURL).
		SetCategoriesJSON(clean.Categories).
		SetEnabled(clean.Enabled).
		SetEnableRss(clean.EnableRSS).
		SetEnableInteractiveSearch(clean.EnableInteractiveSearch).
		SetEnableAutoSearch(clean.EnableAutoSearch).
		SetRateLimitRpm(clean.RateLimitRPM).
		SetPriority(clean.Priority).
		SetUseFlaresolverr(clean.UseFlareSolverr)

	if clean.APIKey != "" {
		encKey, eErr := s.encryptOptionalSecret(clean.APIKey)
		if eErr != nil {
			return nil, eErr
		}
		u.SetAPIKeyEnc(encKey)
	}

	updated, err := u.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: indexer not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: indexer name %q already exists", domain.ErrConflict, clean.Name)
		}
		return nil, fmt.Errorf("update indexer: %w", err)
	}

	return updated, nil
}

// DeleteIndexer removes an Indexer by ID.
func (s *Service) DeleteIndexer(ctx context.Context, id uuid.UUID) error {
	if err := s.store.WriteClient().Indexer.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: indexer not found", domain.ErrNotFound)
		}
		return fmt.Errorf("delete indexer: %w", err)
	}

	return nil
}

// TestIndexer runs a live connectivity test against a saved Indexer and records last_checked_at / last_error.
func (s *Service) TestIndexer(ctx context.Context, id uuid.UUID) error {
	row, err := s.store.ReadClient().Indexer.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: indexer not found", domain.ErrNotFound)
		}
		return err
	}

	client, err := s.buildIndexerClient(ctx, row)
	if err != nil {
		s.recordIndexerCheck(ctx, row.ID, err)
		return err
	}

	testErr := client.Test(ctx)
	s.recordIndexerCheck(ctx, row.ID, testErr)
	return testErr
}

// IndexerSearchProgress captures live per-indexer status during Interactive Search.
type IndexerSearchProgress struct {
	IndexerID   string
	IndexerName string
	State       string // "running" | "done" | "error"
	Phase       string
	HitCount    int
	ElapsedMS   int64
	Error       string
}

// SearchProgressSnapshot represents a live snapshot emitted while Interactive Search fans out across indexers.
type SearchProgressSnapshot struct {
	SeriesTitle       string
	TargetLabel       string
	EnabledIndexers   int
	CompletedCount    int
	Running           bool
	IndexerPriorities map[string]int
	Indexers          []IndexerSearchProgress
	Candidates        []decision.EvaluatedRelease
	Warnings          []string
}

// InteractiveSearch queries all matching enabled indexers concurrently, evaluates every hit through
// the Decision Engine, and returns ranked candidates with transparent rejection reasons.
func (s *Service) InteractiveSearch(ctx context.Context, req SearchRequest) (*SearchResponse, error) {
	return s.InteractiveSearchWithProgress(ctx, req, nil)
}

// InteractiveSearchWithProgress queries all matching enabled indexers concurrently, invoking onProgress
// whenever an indexer changes phase or completes so callers can stream live status and partial results.
func (s *Service) InteractiveSearchWithProgress(
	ctx context.Context,
	req SearchRequest,
	onProgress func(SearchProgressSnapshot),
) (*SearchResponse, error) {
	ser, err := s.loadSeriesForSearch(ctx, req.SeriesID)
	if err != nil {
		return nil, err
	}

	evalCtx, query, targetLabel, err := s.buildSearchContext(ctx, ser, req)
	if err != nil {
		return nil, err
	}

	idxRows, err := s.loadEnabledIndexers(ctx, req.Auto)
	if err != nil {
		return nil, err
	}

	evalCtx.IndexerPriorities = make(map[string]int, len(idxRows))
	for _, r := range idxRows {
		evalCtx.IndexerPriorities[r.ID.String()] = r.Priority
	}

	releases, warnings, finalStatuses := s.fanOutSearchWithProgress(ctx, idxRows, query, evalCtx, ser.TitleCanonical, targetLabel, onProgress)
	evaluated := filterCandidatesByScope(decision.EvaluateReleases(releases, evalCtx), req.Scope)

	if onProgress != nil {
		onProgress(SearchProgressSnapshot{
			SeriesTitle:       ser.TitleCanonical,
			TargetLabel:       targetLabel,
			EnabledIndexers:   len(idxRows),
			CompletedCount:    len(idxRows),
			Running:           false,
			IndexerPriorities: evalCtx.IndexerPriorities,
			Indexers:          finalStatuses,
			Candidates:        evaluated,
			Warnings:          warnings,
		})
	}

	return &SearchResponse{
		SeriesTitle:       ser.TitleCanonical,
		TargetLabel:       targetLabel,
		EnabledIndexers:   len(idxRows),
		IndexerPriorities: evalCtx.IndexerPriorities,
		Candidates:        evaluated,
		Warnings:          warnings,
	}, nil
}

// GrabRelease dispatches the release to the matching enabled DownloadClient (creating a TrackedDownload)
// and records a grabbed HistoryEvent.
func (s *Service) GrabRelease(ctx context.Context, in GrabInput) error {
	ser, err := s.store.ReadClient().Series.Get(ctx, in.SeriesID)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: series not found", domain.ErrNotFound)
		}
		return err
	}
	if strings.TrimSpace(in.ReleaseTitle) == "" {
		return fmt.Errorf("%w: release title is required", domain.ErrInvalidInput)
	}
	if in.ChapterID == nil && in.VolumeID == nil {
		in.ChapterID = s.resolveChapterIDFromRelease(ctx, in.SeriesID, in.ReleaseTitle)
	}

	if _, err := s.enqueueGrabToClient(ctx, in); err != nil {
		return fmt.Errorf("dispatch to download client: %w", err)
	}

	b := s.store.WriteClient().HistoryEvent.Create().
		SetSeriesID(in.SeriesID).
		SetEventType(historyevent.EventTypeGrabbed).
		SetReleaseTitle(strings.TrimSpace(in.ReleaseTitle)).
		SetSourceName(strings.TrimSpace(in.IndexerName)).
		SetQualityTier(strings.TrimSpace(in.QualityTier)).
		SetLanguageCode(domain.NormalizeLanguage(in.LanguageCode)).
		SetDetailsJSON(map[string]any{
			"protocol":        string(in.Protocol),
			"download_url":    strings.TrimSpace(in.DownloadURL),
			"scanlator_group": strings.TrimSpace(in.ScanlatorGroup),
		})
	if in.ChapterID != nil && *in.ChapterID != uuid.Nil {
		b.SetChapterID(*in.ChapterID)
	}

	if _, err := b.Save(ctx); err != nil {
		return fmt.Errorf("record grab history event: %w", err)
	}

	if s.notifier != nil {
		qLabel := in.QualityTier
		if qt, qErr := domain.ParseQualityTier(in.QualityTier); qErr == nil {
			qLabel = qt.Label()
		}
		s.notifier.Dispatch(ctx, notify.Event{
			Kind:         notify.EventGrab,
			SeriesID:     ser.ID.String(),
			SeriesTitle:  ser.TitleCanonical,
			ReleaseTitle: strings.TrimSpace(in.ReleaseTitle),
			QualityLabel: qLabel,
			Message:      fmt.Sprintf("Grabbed %s for %s", strings.TrimSpace(in.ReleaseTitle), ser.TitleCanonical),
		})
	}

	return nil
}

func (s *Service) resolveChapterIDFromRelease(ctx context.Context, seriesID uuid.UUID, releaseTitle string) *uuid.UUID {
	parsed := domain.ParseReleaseTitle(releaseTitle)
	if parsed.IsVolumePack || parsed.ChapterStart == nil {
		return nil
	}
	if parsed.ChapterEnd != nil && *parsed.ChapterEnd != *parsed.ChapterStart {
		return nil
	}
	ch, err := s.store.ReadClient().Chapter.Query().
		Where(
			chapter.SeriesIDEQ(seriesID),
			chapter.NumberNumericEQ(*parsed.ChapterStart),
		).
		First(ctx)
	if err != nil {
		return nil
	}
	id := ch.ID
	return &id
}

func seriesScopeTargetLabel(title, scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "chapters":
		return title + " — Chapters"
	case "volumes":
		return title + " — Volumes"
	default:
		return title
	}
}

func filterCandidatesByScope(candidates []decision.EvaluatedRelease, scope string) []decision.EvaluatedRelease {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "chapters":
		out := make([]decision.EvaluatedRelease, 0, len(candidates))
		for _, c := range candidates {
			if !c.Parsed.IsVolumePack {
				out = append(out, c)
			}
		}
		return out
	case "volumes":
		out := make([]decision.EvaluatedRelease, 0, len(candidates))
		for _, c := range candidates {
			if c.Parsed.IsVolumePack {
				out = append(out, c)
			}
		}
		return out
	default:
		return candidates
	}
}

func (s *Service) fanOutSearch(ctx context.Context, rows []*ent.Indexer, q indexer.SearchQuery) (all []indexer.Release, warnings []string) {
	all, warnings, _ = s.fanOutSearchWithProgress(ctx, rows, q, decision.EvaluationContext{}, "", "", nil)
	return all, warnings
}

func (s *Service) fanOutSearchWithProgress(
	ctx context.Context,
	rows []*ent.Indexer,
	q indexer.SearchQuery,
	evalCtx decision.EvaluationContext,
	seriesTitle, targetLabel string,
	onProgress func(SearchProgressSnapshot),
) (all []indexer.Release, warnings []string, statuses []IndexerSearchProgress) {
	statuses = make([]IndexerSearchProgress, len(rows))
	for i, r := range rows {
		statuses[i] = IndexerSearchProgress{
			IndexerID:   r.ID.String(),
			IndexerName: r.Name,
			State:       "running",
			Phase:       "Querying…",
		}
	}

	var (
		mu            sync.Mutex
		completed     int
		lastEvaluated []decision.EvaluatedRelease
		eg            errgroup.Group
	)
	emitLocked := func(recompute bool) {
		if onProgress == nil {
			return
		}
		if recompute && len(all) > 0 {
			lastEvaluated = decision.EvaluateReleases(append([]indexer.Release(nil), all...), evalCtx)
		}
		snap := SearchProgressSnapshot{
			SeriesTitle:       seriesTitle,
			TargetLabel:       targetLabel,
			EnabledIndexers:   len(rows),
			CompletedCount:    completed,
			Running:           completed < len(rows),
			IndexerPriorities: evalCtx.IndexerPriorities,
			Indexers:          append([]IndexerSearchProgress(nil), statuses...),
			Candidates:        lastEvaluated,
			Warnings:          append([]string(nil), warnings...),
		}
		onProgress(snap)
	}

	mu.Lock()
	emitLocked(false)
	mu.Unlock()

	eg.SetLimit(maxSearchWorkers)
	for i, row := range rows {
		idx := i
		r := row
		eg.Go(func() error {
			started := time.Now()
			client, err := s.buildIndexerClient(ctx, r)
			if err != nil {
				mu.Lock()
				msg := indexer.RedactURLError(err).Error()
				warnings = append(warnings, fmt.Sprintf("%s: %s", r.Name, msg))
				statuses[idx].State = "error"
				statuses[idx].Error = msg
				statuses[idx].ElapsedMS = time.Since(started).Milliseconds()
				completed++
				emitLocked(true)
				mu.Unlock()
				return nil
			}

			localQ := q
			if onProgress != nil {
				localQ.OnProgress = func(phase string) {
					mu.Lock()
					if statuses[idx].State == "running" {
						statuses[idx].Phase = phase
						emitLocked(false)
					}
					mu.Unlock()
				}
			}

			hits, sErr := client.Search(ctx, localQ)
			mu.Lock()
			statuses[idx].ElapsedMS = time.Since(started).Milliseconds()
			if sErr != nil {
				msg := indexer.RedactURLError(sErr).Error()
				warnings = append(warnings, fmt.Sprintf("%s: %s", r.Name, msg))
				statuses[idx].State = "error"
				statuses[idx].Error = msg
			} else {
				all = append(all, hits...)
				statuses[idx].State = "done"
				statuses[idx].HitCount = len(hits)
				statuses[idx].Phase = ""
			}
			completed++
			emitLocked(true)
			mu.Unlock()
			return nil
		})
	}
	_ = eg.Wait()

	return all, warnings, statuses
}

func (s *Service) loadSeriesForSearch(ctx context.Context, seriesID uuid.UUID) (*ent.Series, error) {
	ser, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithAliases().
		WithLibrary(func(lq *ent.LibraryQuery) {
			lq.WithDefaultReleaseProfile()
		}).
		WithQualityProfile().
		WithReleaseProfile().
		WithVolumes().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: series not found", domain.ErrNotFound)
		}
		return nil, fmt.Errorf("load series for search: %w", err)
	}

	return ser, nil
}

func (s *Service) buildSearchContext(ctx context.Context, ser *ent.Series, req SearchRequest) (decision.EvaluationContext, indexer.SearchQuery, string, error) {
	aliases := make([]string, 0, len(ser.Edges.Aliases))
	for _, a := range ser.Edges.Aliases {
		aliases = append(aliases, a.Alias)
	}

	q := indexer.SearchQuery{
		SeriesTitle:   ser.TitleCanonical,
		Aliases:       aliases,
		SeasonOffsets: ser.ExtraMetaJSON.SeasonOffsets,
		Limit:         50,
	}
	if ser.MangadexID != nil {
		q.MangaDexID = *ser.MangadexID
	}

	effectiveRP := ser.Edges.ReleaseProfile
	if effectiveRP == nil && ser.Edges.Library != nil {
		effectiveRP = ser.Edges.Library.Edges.DefaultReleaseProfile
	}

	evalCtx := decision.EvaluationContext{
		QualityProfile:    library.QualityProfileToSpec(ser.Edges.QualityProfile),
		ReleaseProfile:    library.ReleaseProfileToSpec(effectiveRP),
		MinTorrentSeeders: 1,
	}

	hideDecimals := domain.EffectiveHideDecimalChapters(ser.HideDecimalChapters, s.getHideDecimalChapters(ctx))
	targetLabel := ser.TitleCanonical
	switch {
	case req.ChapterID != nil:
		ch, err := s.store.ReadClient().Chapter.Query().
			Where(chapter.IDEQ(*req.ChapterID), chapter.SeriesIDEQ(ser.ID)).
			WithMediaFile().
			WithVolume().
			Only(ctx)
		if err != nil {
			return decision.EvaluationContext{}, indexer.SearchQuery{}, "", fmt.Errorf("%w: chapter not found", domain.ErrNotFound)
		}
		num := ch.NumberNumeric
		q.ChapterNumber = &num
		evalCtx.TargetChapter = &num
		if ch.Edges.Volume != nil {
			vNum := ch.Edges.Volume.VolumeNumber
			evalCtx.TargetChapterVolume = &vNum
		}
		targetLabel = "Ch. " + ch.NumberDisplay
		if ch.Edges.MediaFile != nil {
			t := domain.QualityTier(ch.Edges.MediaFile.QualityTier)
			sc := scoreMediaFileBase(ch.Edges.MediaFile, evalCtx.QualityProfile, evalCtx.ReleaseProfile)
			evalCtx.ExistingTier = &t
			evalCtx.ExistingScore = &sc
		}
	case req.VolumeID != nil:
		for _, v := range ser.Edges.Volumes {
			if v.ID == *req.VolumeID {
				num := v.VolumeNumber
				q.VolumeNumber = &num
				evalCtx.TargetVolume = &num
				targetLabel = "Volume " + v.VolumeDisplay
				evalCtx.ExistingTier, evalCtx.ExistingScore = s.lowestOwnedBaselineForVolume(ctx, ser.ID, v.ID, v.VolumeNumber, evalCtx.QualityProfile, evalCtx.ReleaseProfile, hideDecimals)
				break
			}
		}
	default:
		targetLabel = seriesScopeTargetLabel(ser.TitleCanonical, req.Scope)
		evalCtx.ExistingTier, evalCtx.ExistingScore = s.lowestOwnedBaselineForMonitoredSeries(ctx, ser.ID, evalCtx.QualityProfile, evalCtx.ReleaseProfile, hideDecimals)
	}

	blocked, err := s.store.ReadClient().BlocklistItem.Query().
		Where(blocklistitem.SeriesIDEQ(ser.ID)).
		Select(blocklistitem.FieldReleaseTitle).
		Strings(ctx)
	if err == nil {
		evalCtx.BlocklistedTitles = blocked
	}

	return evalCtx, q, targetLabel, nil
}

func (s *Service) loadEnabledIndexers(ctx context.Context, autoOnly bool) ([]*ent.Indexer, error) {
	q := s.store.ReadClient().Indexer.Query().Where(entindexer.EnabledEQ(true))
	if autoOnly {
		q = q.Where(entindexer.EnableAutoSearchEQ(true))
	} else {
		q = q.Where(entindexer.EnableInteractiveSearchEQ(true))
	}

	return q.Order(ent.Asc(entindexer.FieldPriority)).All(ctx)
}

func (s *Service) buildIndexerClient(ctx context.Context, row *ent.Indexer) (indexer.Client, error) {
	switch row.Kind {
	case entindexer.KindTorznab, entindexer.KindNewznab:
		apiKey, err := s.decryptOptionalSecret(row.APIKeyEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt api key: %w", err)
		}
		proto := domain.ProtocolTorrent
		if row.Kind == entindexer.KindNewznab {
			proto = domain.ProtocolUsenet
		}
		return &indexer.TorznabClient{
			ID:         row.ID.String(),
			Name:       row.Name,
			BaseURL:    row.BaseURL,
			APIKey:     apiKey,
			Protocol:   proto,
			Categories: row.CategoriesJSON,
			HTTPClient: s.localHTTP,
		}, nil

	case entindexer.KindDirectMangadex:
		return indexer.NewMangaDexClient(row.ID.String(), row.Name, row.BaseURL, s.publicHTTP), nil

	case entindexer.KindDirectYaml:
		loaded, ok := s.sources.Get(row.DefinitionID)
		if !ok {
			return nil, fmt.Errorf("%w: YAML definition %q not found", domain.ErrNotFound, row.DefinitionID)
		}
		def := loaded.Def
		if strings.TrimSpace(row.BaseURL) != "" {
			def = def.WithActiveDomain(row.BaseURL)
		}
		if row.UseFlaresolverr {
			def.UseFlareSolver = true
		}
		return &scanlator.Adapter{
			IndexerID:   row.ID.String(),
			IndexerName: row.Name,
			Def:         def,
			Engine:      s.engine,
			Flare:       s.buildFlareClient(ctx),
			CDP:         s.buildCDPClient(ctx),
		}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported indexer kind %q", domain.ErrInvalidInput, row.Kind)
	}
}

func (s *Service) buildBrowserProxies(ctx context.Context) scanlator.BrowserProxies {
	return scanlator.BrowserProxies{
		Flare: s.buildFlareClient(ctx),
		CDP:   s.buildCDPClient(ctx),
	}
}

func (s *Service) buildFlareClient(ctx context.Context) *indexer.FlareSolverrClient {
	gs, err := s.GetGlobalSettings(ctx)
	if err != nil || gs.FlareSolverrURL == "" {
		return nil
	}

	return &indexer.FlareSolverrClient{
		Endpoint:   gs.FlareSolverrURL,
		HTTPClient: s.localHTTP,
	}
}

func (s *Service) buildCDPClient(ctx context.Context) *indexer.CDPClient {
	gs, err := s.GetGlobalSettings(ctx)
	if err != nil || gs.BrowserCDPURL == "" {
		return nil
	}

	return &indexer.CDPClient{
		Endpoint:   gs.BrowserCDPURL,
		HTTPClient: s.localHTTP,
	}
}

func (s *Service) validateIndexerInput(in IndexerInput) (IndexerInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	out.DefinitionID = strings.TrimSpace(in.DefinitionID)
	out.BaseURL = strings.TrimSpace(in.BaseURL)
	out.APIKey = strings.TrimSpace(in.APIKey)

	if out.Name == "" {
		return IndexerInput{}, fmt.Errorf("%w: indexer name is required", domain.ErrInvalidInput)
	}
	if err := entindexer.KindValidator(out.Kind); err != nil {
		return IndexerInput{}, fmt.Errorf("%w: invalid indexer kind %q", domain.ErrInvalidInput, out.Kind)
	}
	if out.RateLimitRPM <= 0 {
		out.RateLimitRPM = 30
	}
	if out.Priority < 1 || out.Priority > 50 {
		out.Priority = 25
	}
	if out.Categories == nil {
		out.Categories = []int{}
	}

	if err := s.validateIndexerKindFields(out); err != nil {
		return IndexerInput{}, err
	}

	return out, nil
}

func (s *Service) getHideDecimalChapters(ctx context.Context) bool {
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		return false
	}
	return row.HideDecimalChapters
}

func (s *Service) lowestOwnedBaselineForVolume(
	ctx context.Context,
	seriesID, volumeID uuid.UUID,
	volumeNum float64,
	qp domain.QualityProfileSpec,
	rp *domain.ReleaseProfileSpec,
	hideDecimals bool,
) (*domain.QualityTier, *int) {
	chs, err := s.store.ReadClient().Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID), chapter.VolumeIDEQ(volumeID)).
		WithMediaFile().
		All(ctx)
	if err == nil && len(chs) > 0 {
		visible := filterVisibleChapters(chs, hideDecimals)
		if len(visible) > 0 {
			return lowestOwnedBaselineAcrossChapters(visible, qp, rp)
		}
	}

	pack, pErr := s.store.ReadClient().MediaFile.Query().
		Where(
			mediafile.SeriesIDEQ(seriesID),
			mediafile.IsVolumePackEQ(true),
			mediafile.VolumeNumberEQ(volumeNum),
		).
		First(ctx)
	if pErr != nil || pack == nil {
		return nil, nil
	}
	tier := domain.QualityTier(pack.QualityTier)
	sc := scoreMediaFileBase(pack, qp, rp)
	return &tier, &sc
}

func (s *Service) lowestOwnedBaselineForMonitoredSeries(
	ctx context.Context,
	seriesID uuid.UUID,
	qp domain.QualityProfileSpec,
	rp *domain.ReleaseProfileSpec,
	hideDecimals bool,
) (*domain.QualityTier, *int) {
	chs, err := s.store.ReadClient().Chapter.Query().
		Where(chapter.SeriesIDEQ(seriesID), chapter.MonitoredEQ(true)).
		WithMediaFile().
		All(ctx)
	if err != nil || len(chs) == 0 {
		return nil, nil
	}

	return lowestOwnedBaselineAcrossChapters(filterVisibleChapters(chs, hideDecimals), qp, rp)
}

func filterVisibleChapters(chs []*ent.Chapter, hideDecimals bool) []*ent.Chapter {
	if !hideDecimals {
		return chs
	}
	out := make([]*ent.Chapter, 0, len(chs))
	for _, ch := range chs {
		if domain.IsChapterHiddenDecimal(ch.NumberNumeric, ch.MediaFileID != nil, true) {
			continue
		}
		out = append(out, ch)
	}
	return out
}

func lowestOwnedBaselineAcrossChapters(
	chs []*ent.Chapter,
	qp domain.QualityProfileSpec,
	rp *domain.ReleaseProfileSpec,
) (*domain.QualityTier, *int) {
	var (
		lowestTier  domain.QualityTier
		lowestRank  int
		lowestScore int
		hasLowest   bool
	)
	for _, ch := range chs {
		// If any chapter is missing on disk, upgrades/cutoff don't block grabbing missing content.
		if ch.Edges.MediaFile == nil {
			return nil, nil
		}
		tier := domain.QualityTier(ch.Edges.MediaFile.QualityTier)
		rank, _ := qp.TierRank(tier)
		sc := scoreMediaFileBase(ch.Edges.MediaFile, qp, rp)
		if !hasLowest || rank < lowestRank || (rank == lowestRank && sc < lowestScore) {
			lowestTier = tier
			lowestRank = rank
			lowestScore = sc
			hasLowest = true
		}
	}
	if !hasLowest {
		return nil, nil
	}

	return &lowestTier, &lowestScore
}

func (s *Service) validateIndexerKindFields(in IndexerInput) error {
	switch in.Kind {
	case entindexer.KindTorznab, entindexer.KindNewznab:
		return domain.ValidateHTTPURL(in.BaseURL)
	case entindexer.KindDirectYaml:
		if in.DefinitionID == "" {
			return fmt.Errorf("%w: YAML definition ID is required", domain.ErrInvalidInput)
		}
		if _, ok := s.sources.Get(in.DefinitionID); !ok {
			return fmt.Errorf("%w: unknown YAML definition %q", domain.ErrInvalidInput, in.DefinitionID)
		}
		if in.BaseURL != "" {
			return domain.ValidateHTTPURL(in.BaseURL)
		}
		return nil
	case entindexer.KindDirectMangadex:
		if in.BaseURL != "" {
			return domain.ValidateHTTPURL(in.BaseURL)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported indexer kind %q", domain.ErrInvalidInput, in.Kind)
	}
}

func (s *Service) encryptOptionalSecret(plain string) (string, error) {
	if plain == "" || s.cipher == nil {
		return "", nil
	}

	return s.cipher.Encrypt(plain)
}

func (s *Service) decryptOptionalSecret(enc string) (string, error) {
	if enc == "" || s.cipher == nil {
		return "", nil
	}

	return s.cipher.Decrypt(enc)
}

func (s *Service) recordIndexerCheck(ctx context.Context, id uuid.UUID, checkErr error) {
	msg := ""
	if checkErr != nil {
		msg = indexer.RedactURLError(checkErr).Error()
	}
	_, _ = s.store.WriteClient().Indexer.UpdateOneID(id).
		SetLastCheckedAt(time.Now().UTC()).
		SetLastError(msg).
		Save(ctx)
}
