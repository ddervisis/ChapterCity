package acquisition

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/download"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/ent/blocklistitem"
	"github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	"github.com/ddervisis/ChapterCity/internal/ent/historyevent"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/importer"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const (
	activePollInterval = 15 * time.Second
	idlePollInterval   = 60 * time.Second
)

// DownloadClientInput carries validated form/API fields for creating or updating a DownloadClient.
type DownloadClientInput struct {
	Name                   string
	Kind                   downloadclient.Kind
	Enabled                bool
	Priority               int
	Host                   string
	Port                   int
	UseSSL                 bool
	URLBase                string
	Username               string
	Password               string // blank on update preserves existing encrypted password
	APIKey                 string // blank on update preserves existing encrypted API key
	Category               string
	PostImportCategory     string
	InitialState           downloadclient.InitialState
	SequentialOrder        bool
	FirstAndLastFirst      bool
	ContentLayout          downloadclient.ContentLayout
	RemotePathFrom         string
	RemotePathTo           string
	MaxConcurrentDownloads int
	PageDelayMS            int
}

// DownloadClientSummary exposes safe non-secret DownloadClient configuration to UI/API layers.
type DownloadClientSummary struct {
	Entity      *ent.DownloadClient
	HasPassword bool
	HasAPIKey   bool
}

// QueueItem bundles a TrackedDownload with its resolved Series, Client, and Indexer names.
type QueueItem struct {
	Entity      *ent.TrackedDownload
	SeriesName  string
	ClientName  string
	IndexerName string
}

// HistoryItem bundles a HistoryEvent with its resolved Series, Volume, and Chapter labels for Activity -> History.
type HistoryItem struct {
	Entity         *ent.HistoryEvent
	SeriesName     string
	VolumeDisplay  string
	ChapterDisplay string
}

// BlocklistRow bundles a BlocklistItem with its Series title for Activity -> Blocklist.
type BlocklistRow struct {
	Entity     *ent.BlocklistItem
	SeriesName string
}

// StartDownloadManager ensures the default Built-in CBZ client exists, recovers interrupted CBZ jobs,
// and launches the bounded CBZ worker dispatcher and external qBittorrent/SABnzbd poller.
func (s *Service) StartDownloadManager(parentCtx context.Context) error {
	if err := s.EnsureDefaultCBZClient(parentCtx); err != nil {
		return err
	}
	if err := os.MkdirAll(s.stagingDir, 0o750); err != nil {
		return fmt.Errorf("create download staging dir: %w", err)
	}
	// Re-queue interrupted direct CBZ downloads from a prior shutdown so page resume finishes cleanly.
	_, _ = s.store.WriteClient().TrackedDownload.Update().
		Where(
			trackeddownload.ProtocolEQ(trackeddownload.ProtocolDirect),
			trackeddownload.StateIn(trackeddownload.StateDownloading, trackeddownload.StateImporting),
		).
		SetState(trackeddownload.StateQueued).
		SetStatusMessage("Resuming after restart").
		Save(parentCtx)

	s.dlMu.Lock()
	if s.dlStarted {
		s.dlMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.dlCancel = cancel
	s.dlStarted = true
	s.dlMu.Unlock()

	s.dlWG.Go(func() {
		s.runCBZDispatcher(ctx)
	})
	s.dlWG.Go(func() {
		s.runExternalPoller(ctx)
	})

	return nil
}

// Shutdown implements do.ShutdownerWithContextAndError for graceful download manager draining.
func (s *Service) Shutdown(ctx context.Context) error {
	s.dlMu.Lock()
	cancel := s.dlCancel
	started := s.dlStarted
	for _, cfn := range s.activeCancels {
		cfn()
	}
	s.dlMu.Unlock()

	if !started || cancel == nil {
		return nil
	}

	cancel()
	done := make(chan struct{})
	go func() {
		s.dlWG.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// EnsureDefaultCBZClient seeds the built-in HTTP Image-to-CBZ downloader if none is configured yet.
func (s *Service) EnsureDefaultCBZClient(ctx context.Context) error {
	exists, err := s.store.ReadClient().DownloadClient.Query().
		Where(downloadclient.KindEQ(downloadclient.KindBuiltinCbz)).
		Exist(ctx)
	if err != nil {
		return fmt.Errorf("check builtin_cbz client: %w", err)
	}
	if exists {
		return nil
	}

	_, err = s.store.WriteClient().DownloadClient.Create().
		SetName("Built-in CBZ Downloader").
		SetKind(downloadclient.KindBuiltinCbz).
		SetEnabled(true).
		SetPriority(1).
		SetMaxConcurrentDownloads(2).
		SetPageDelayMs(400).
		Save(ctx)
	if err != nil && !ent.IsConstraintError(err) {
		return fmt.Errorf("seed default builtin_cbz client: %w", err)
	}

	return nil
}

// ListDownloadClients returns all configured download clients ordered by priority then name.
func (s *Service) ListDownloadClients(ctx context.Context) ([]DownloadClientSummary, error) {
	rows, err := s.store.ReadClient().DownloadClient.Query().
		Order(ent.Asc(downloadclient.FieldPriority), ent.Asc(downloadclient.FieldName)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list download clients: %w", err)
	}

	out := make([]DownloadClientSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, DownloadClientSummary{
			Entity:      r,
			HasPassword: r.PasswordEnc != "",
			HasAPIKey:   r.APIKeyEnc != "",
		})
	}

	return out, nil
}

// CreateDownloadClient validates and persists a new Built-in CBZ, qBittorrent, or SABnzbd client.
func (s *Service) CreateDownloadClient(ctx context.Context, in DownloadClientInput) (*ent.DownloadClient, error) {
	clean, err := validateDownloadClientInput(in)
	if err != nil {
		return nil, err
	}

	encPass, err := s.encryptOptionalSecret(clean.Password)
	if err != nil {
		return nil, err
	}
	encKey, err := s.encryptOptionalSecret(clean.APIKey)
	if err != nil {
		return nil, err
	}

	created, err := s.store.WriteClient().DownloadClient.Create().
		SetName(clean.Name).
		SetKind(clean.Kind).
		SetEnabled(clean.Enabled).
		SetPriority(clean.Priority).
		SetHost(clean.Host).
		SetPort(clean.Port).
		SetUseSsl(clean.UseSSL).
		SetURLBase(clean.URLBase).
		SetUsername(clean.Username).
		SetPasswordEnc(encPass).
		SetAPIKeyEnc(encKey).
		SetCategory(clean.Category).
		SetPostImportCategory(clean.PostImportCategory).
		SetInitialState(clean.InitialState).
		SetSequentialOrder(clean.SequentialOrder).
		SetFirstAndLastFirst(clean.FirstAndLastFirst).
		SetContentLayout(clean.ContentLayout).
		SetRemotePathMappingFrom(clean.RemotePathFrom).
		SetRemotePathMappingTo(clean.RemotePathTo).
		SetMaxConcurrentDownloads(clean.MaxConcurrentDownloads).
		SetPageDelayMs(clean.PageDelayMS).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: download client name %q already exists", domain.ErrConflict, clean.Name)
		}
		return nil, fmt.Errorf("create download client: %w", err)
	}

	return created, nil
}

// UpdateDownloadClient updates an existing DownloadClient (preserving blank encrypted credentials).
func (s *Service) UpdateDownloadClient(ctx context.Context, id uuid.UUID, in DownloadClientInput) (*ent.DownloadClient, error) {
	clean, err := validateDownloadClientInput(in)
	if err != nil {
		return nil, err
	}

	u := s.store.WriteClient().DownloadClient.UpdateOneID(id).
		SetName(clean.Name).
		SetKind(clean.Kind).
		SetEnabled(clean.Enabled).
		SetPriority(clean.Priority).
		SetHost(clean.Host).
		SetPort(clean.Port).
		SetUseSsl(clean.UseSSL).
		SetURLBase(clean.URLBase).
		SetUsername(clean.Username).
		SetCategory(clean.Category).
		SetPostImportCategory(clean.PostImportCategory).
		SetInitialState(clean.InitialState).
		SetSequentialOrder(clean.SequentialOrder).
		SetFirstAndLastFirst(clean.FirstAndLastFirst).
		SetContentLayout(clean.ContentLayout).
		SetRemotePathMappingFrom(clean.RemotePathFrom).
		SetRemotePathMappingTo(clean.RemotePathTo).
		SetMaxConcurrentDownloads(clean.MaxConcurrentDownloads).
		SetPageDelayMs(clean.PageDelayMS)

	if err := s.applyDownloadClientSecretUpdates(u, clean); err != nil {
		return nil, err
	}

	updated, err := u.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: download client not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: download client name %q already exists", domain.ErrConflict, clean.Name)
		}
		return nil, fmt.Errorf("update download client: %w", err)
	}

	return updated, nil
}

// DeleteDownloadClient deletes a configured DownloadClient by ID.
func (s *Service) DeleteDownloadClient(ctx context.Context, id uuid.UUID) error {
	if err := s.store.WriteClient().DownloadClient.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: download client not found", domain.ErrNotFound)
		}
		return fmt.Errorf("delete download client: %w", err)
	}

	return nil
}

// TestDownloadClient verifies connectivity (or staging writability for built-in CBZ).
func (s *Service) TestDownloadClient(ctx context.Context, id uuid.UUID) error {
	row, err := s.store.ReadClient().DownloadClient.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: download client not found", domain.ErrNotFound)
		}
		return err
	}

	if row.Kind == downloadclient.KindBuiltinCbz {
		return os.MkdirAll(s.stagingDir, 0o750)
	}

	extClient, err := s.buildExternalDownloadClient(row)
	if err != nil {
		return err
	}

	return extClient.Test(ctx)
}

// TestDownloadClientInput tests unsaved modal form values (falling back to existing encrypted
// credentials when existingID is non-nil and the secret field is left blank).
func (s *Service) TestDownloadClientInput(ctx context.Context, existingID *uuid.UUID, in DownloadClientInput) error {
	clean, err := validateDownloadClientInput(in)
	if err != nil {
		return err
	}
	if clean.Kind == downloadclient.KindBuiltinCbz {
		return os.MkdirAll(s.stagingDir, 0o750)
	}

	row := &ent.DownloadClient{
		Kind:                  clean.Kind,
		Host:                  clean.Host,
		Port:                  clean.Port,
		UseSsl:                clean.UseSSL,
		URLBase:               clean.URLBase,
		Username:              clean.Username,
		Category:              clean.Category,
		PostImportCategory:    clean.PostImportCategory,
		InitialState:          clean.InitialState,
		SequentialOrder:       clean.SequentialOrder,
		FirstAndLastFirst:     clean.FirstAndLastFirst,
		ContentLayout:         clean.ContentLayout,
		RemotePathMappingFrom: clean.RemotePathFrom,
		RemotePathMappingTo:   clean.RemotePathTo,
	}
	if err := s.populateTestSecrets(ctx, row, existingID, clean); err != nil {
		return err
	}

	extClient, err := s.buildExternalDownloadClient(row)
	if err != nil {
		return err
	}
	return extClient.Test(ctx)
}

func (s *Service) applyDownloadClientSecretUpdates(u *ent.DownloadClientUpdateOne, clean DownloadClientInput) error {
	if clean.Password != "" {
		encPass, err := s.encryptOptionalSecret(clean.Password)
		if err != nil {
			return err
		}
		u.SetPasswordEnc(encPass)
		if clean.Kind == downloadclient.KindQbittorrent {
			u.SetAPIKeyEnc("")
		}
	}
	if clean.APIKey != "" {
		encKey, err := s.encryptOptionalSecret(clean.APIKey)
		if err != nil {
			return err
		}
		u.SetAPIKeyEnc(encKey)
		if clean.Kind == downloadclient.KindQbittorrent {
			u.SetPasswordEnc("")
		}
	} else if clean.Kind == downloadclient.KindQbittorrent && clean.Username != "" {
		// Switching back to username/password clears any previously saved API key.
		u.SetAPIKeyEnc("")
	}
	return nil
}

func (s *Service) populateTestSecrets(ctx context.Context, dst *ent.DownloadClient, existingID *uuid.UUID, clean DownloadClientInput) error {
	var saved *ent.DownloadClient
	if existingID != nil {
		if row, err := s.store.ReadClient().DownloadClient.Get(ctx, *existingID); err == nil {
			saved = row
		}
	}
	isQBit := clean.Kind == downloadclient.KindQbittorrent
	savedPass, savedKey := "", ""
	if saved != nil {
		savedPass = saved.PasswordEnc
		savedKey = saved.APIKeyEnc
	}
	var err error
	if dst.PasswordEnc, err = s.resolveTestSecret(clean.Password, savedPass, isQBit && clean.APIKey != ""); err != nil {
		return err
	}
	dst.APIKeyEnc, err = s.resolveTestSecret(clean.APIKey, savedKey, isQBit && (clean.Username != "" || clean.Password != ""))
	return err
}

func (s *Service) resolveTestSecret(raw, savedEnc string, clearSaved bool) (string, error) {
	if raw != "" {
		return s.encryptOptionalSecret(raw)
	}
	if clearSaved {
		return "", nil
	}
	return savedEnc, nil
}

// ListQueue returns active, import_pending, and recently failed TrackedDownloads for Activity -> Queue.
func (s *Service) ListQueue(ctx context.Context) ([]QueueItem, error) {
	rows, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.StateNotIn(trackeddownload.StateImported, trackeddownload.StateCanceled)).
		WithSeries().
		WithDownloadClient().
		WithIndexer().
		Order(ent.Desc(trackeddownload.FieldGrabbedAt)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list queue: %w", err)
	}

	out := make([]QueueItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapQueueItem(r))
	}

	return out, nil
}

// GetQueueItem loads a single TrackedDownload with its resolved Series, Client, and Indexer names.
func (s *Service) GetQueueItem(ctx context.Context, id uuid.UUID) (*QueueItem, error) {
	r, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.IDEQ(id)).
		WithSeries().
		WithDownloadClient().
		WithIndexer().
		Only(ctx)
	if err != nil {
		return nil, wrapGetNotFound(err, "queue item")
	}
	item := mapQueueItem(r)
	return &item, nil
}

func wrapGetNotFound(err error, label string) error {
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: %s not found", domain.ErrNotFound, label)
	}
	return fmt.Errorf("get %s: %w", label, err)
}

func mapQueueItem(r *ent.TrackedDownload) QueueItem {
	sName := ""
	if r.Edges.Series != nil {
		sName = r.Edges.Series.TitleCanonical
	}
	cName := ""
	if r.Edges.DownloadClient != nil {
		cName = r.Edges.DownloadClient.Name
	}
	iName := ""
	if r.Edges.Indexer != nil {
		iName = r.Edges.Indexer.Name
	}
	return QueueItem{Entity: r, SeriesName: sName, ClientName: cName, IndexerName: iName}
}

// CountActiveQueue returns the count of active or import_pending downloads for the sidebar badge.
func (s *Service) CountActiveQueue(ctx context.Context) (int, error) {
	return s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.StateIn(
			trackeddownload.StateQueued,
			trackeddownload.StateDownloading,
			trackeddownload.StateCompleted,
			trackeddownload.StateImporting,
			trackeddownload.StateImportPending,
		)).
		Count(ctx)
}

// CancelDownload cancels an active download (in-flight CBZ or external client) and marks it canceled.
func (s *Service) CancelDownload(ctx context.Context, id uuid.UUID) error {
	td, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.IDEQ(id)).
		WithDownloadClient().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: download not found", domain.ErrNotFound)
		}
		return err
	}

	s.cancelActiveCBZ(td.ID)
	s.cleanupCBZStagingDir(td.ID)

	if td.Edges.DownloadClient != nil && td.Edges.DownloadClient.Kind != downloadclient.KindBuiltinCbz {
		if ext, cErr := s.buildExternalDownloadClient(td.Edges.DownloadClient); cErr == nil {
			_ = ext.Remove(ctx, td.ExternalID, false)
		}
	}

	_, err = s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(trackeddownload.StateCanceled).
		SetStatusMessage("Canceled by user").
		Save(ctx)
	return err
}

// RemoveAndBlocklist cancels/removes a download and adds its release title to BlocklistItem.
func (s *Service) RemoveAndBlocklist(ctx context.Context, id uuid.UUID, reason string) error {
	td, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.IDEQ(id)).
		WithDownloadClient().
		WithIndexer().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: download not found", domain.ErrNotFound)
		}
		return err
	}

	if err := s.CancelDownload(ctx, td.ID); err != nil {
		return err
	}

	idxName := ""
	if td.Edges.Indexer != nil {
		idxName = td.Edges.Indexer.Name
	}
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "Removed and blocklisted from queue"
	}

	_, err = s.store.WriteClient().BlocklistItem.Create().
		SetSeriesID(td.SeriesID).
		SetReleaseTitle(td.ReleaseTitle).
		SetIndexerName(idxName).
		SetProtocol(blocklistitem.Protocol(td.Protocol)).
		SetSourceURL(td.SourceURL).
		SetReason(cleanReason).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("create blocklist item: %w", err)
	}

	return nil
}

// ManualImport forces import of an import_pending or failed TrackedDownload onto a specific chapter or volume.
func (s *Service) ManualImport(ctx context.Context, trackedID uuid.UUID, targetChapterID, targetVolumeID *uuid.UUID) (*importer.ImportResult, error) {
	s.dlMu.Lock()
	imp := s.importer
	s.dlMu.Unlock()
	if imp == nil {
		return nil, errors.New("completed download importer not configured")
	}

	var target *importer.ManualTarget
	if targetChapterID != nil || targetVolumeID != nil {
		target = &importer.ManualTarget{ChapterID: targetChapterID, VolumeID: targetVolumeID}
	}

	return imp.ImportTrackedDownload(ctx, trackedID, target)
}

// ListHistory returns recent HistoryEvent records filtered by optional eventType.
func (s *Service) ListHistory(ctx context.Context, eventType string, limit int) ([]HistoryItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	items, _, err := s.ListHistoryPage(ctx, eventType, 1, limit, "date", "desc")
	return items, err
}

// ListSeriesHistory returns HistoryEvent records for one series filtered by optional scope ("chapters" | "volumes")
// or specific volumeID, ordered newest first.
func (s *Service) ListSeriesHistory(ctx context.Context, seriesID uuid.UUID, scope string, volumeID *uuid.UUID, limit int) ([]HistoryItem, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	q := s.store.ReadClient().HistoryEvent.Query().
		Where(historyevent.SeriesIDEQ(seriesID))
	switch {
	case volumeID != nil && *volumeID != uuid.Nil:
		q = q.Where(historyevent.VolumeIDEQ(*volumeID))
	case strings.EqualFold(strings.TrimSpace(scope), "chapters"):
		q = q.Where(historyevent.ChapterIDNotNil())
	case strings.EqualFold(strings.TrimSpace(scope), "volumes"):
		q = q.Where(historyevent.VolumeIDNotNil())
	}

	rows, err := q.
		WithSeries().
		WithChapter().
		WithVolume().
		Order(historyevent.ByOccurredAt(sql.OrderDesc()), historyevent.ByID(sql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list series history: %w", err)
	}

	out := make([]HistoryItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapHistoryItem(r))
	}
	return out, nil
}

// ListHistoryPage returns one paginated, SQL-sorted page of HistoryEvent records plus the total matching count.
func (s *Service) ListHistoryPage(ctx context.Context, eventType string, page, pageSize int, sortCol, sortDir string) ([]HistoryItem, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 20
	}

	base := s.store.ReadClient().HistoryEvent.Query()
	if trimmed := strings.TrimSpace(eventType); trimmed != "" {
		et := historyevent.EventType(trimmed)
		if err := historyevent.EventTypeValidator(et); err == nil {
			base = base.Where(historyevent.EventTypeEQ(et))
		}
	}

	total, err := base.Clone().Count(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("count history: %w", err)
	}
	if total == 0 {
		return nil, 0, nil
	}

	totalPages := max(1, (total+pageSize-1)/pageSize)
	if page > totalPages {
		page = totalPages
	}

	rows, err := base.
		WithSeries().
		WithChapter().
		WithVolume().
		Order(historyOrderOptions(sortCol, sortDir)...).
		Offset((page - 1) * pageSize).
		Limit(pageSize).
		All(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("list history page: %w", err)
	}

	out := make([]HistoryItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapHistoryItem(r))
	}
	return out, total, nil
}

// GetHistoryEvent loads a single HistoryEvent with resolved Series, Volume, and Chapter labels.
func (s *Service) GetHistoryEvent(ctx context.Context, id uuid.UUID) (*HistoryItem, error) {
	r, err := s.store.ReadClient().HistoryEvent.Query().
		Where(historyevent.IDEQ(id)).
		WithSeries().
		WithChapter().
		WithVolume().
		Only(ctx)
	if err != nil {
		return nil, wrapGetNotFound(err, "history event")
	}
	item := mapHistoryItem(r)
	return &item, nil
}

// MarkHistoryFailed blocklists a grabbed HistoryEvent's release and records a failed HistoryEvent.
func (s *Service) MarkHistoryFailed(ctx context.Context, id uuid.UUID) error {
	ev, err := s.store.ReadClient().HistoryEvent.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: history event not found", domain.ErrNotFound)
		}
		return fmt.Errorf("load history event: %w", err)
	}

	proto := blocklistitem.ProtocolDirect
	if rawProto, ok := ev.DetailsJSON["protocol"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(rawProto)) {
		case string(domain.ProtocolTorrent):
			proto = blocklistitem.ProtocolTorrent
		case string(domain.ProtocolUsenet):
			proto = blocklistitem.ProtocolUsenet
		}
	}
	dlURL, _ := ev.DetailsJSON["download_url"].(string)
	group, _ := ev.DetailsJSON["scanlator_group"].(string)
	releaseTitle := strings.TrimSpace(ev.ReleaseTitle)
	if releaseTitle == "" {
		releaseTitle = "Unknown release"
	}

	const reason = "Marked as failed from Activity History"
	if _, err := s.store.WriteClient().BlocklistItem.Create().
		SetSeriesID(ev.SeriesID).
		SetReleaseTitle(releaseTitle).
		SetIndexerName(ev.SourceName).
		SetProtocol(proto).
		SetSourceURL(strings.TrimSpace(dlURL)).
		SetReason(reason).
		Save(ctx); err != nil {
		return fmt.Errorf("create blocklist item: %w", err)
	}

	b := s.store.WriteClient().HistoryEvent.Create().
		SetSeriesID(ev.SeriesID).
		SetEventType(historyevent.EventTypeFailed).
		SetReleaseTitle(releaseTitle).
		SetSourceName(ev.SourceName).
		SetQualityTier(ev.QualityTier).
		SetLanguageCode(ev.LanguageCode).
		SetDetailsJSON(map[string]any{
			"protocol":        string(proto),
			"scanlator_group": strings.TrimSpace(group),
			"message":         reason,
		})
	if ev.ChapterID != nil {
		b.SetChapterID(*ev.ChapterID)
	}
	if ev.VolumeID != nil {
		b.SetVolumeID(*ev.VolumeID)
	}
	if _, err := b.Save(ctx); err != nil {
		return fmt.Errorf("record failed history event: %w", err)
	}

	return nil
}

func historyOrderOptions(sortCol, sortDir string) []historyevent.OrderOption {
	var dirOpt sql.OrderTermOption
	if strings.EqualFold(sortDir, "asc") {
		dirOpt = sql.OrderAsc()
	} else {
		dirOpt = sql.OrderDesc()
	}

	switch strings.ToLower(strings.TrimSpace(sortCol)) {
	case "event":
		return []historyevent.OrderOption{historyevent.ByEventType(dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	case "series":
		return []historyevent.OrderOption{historyevent.BySeriesField(series.FieldTitleCanonical, dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	case "release", "chapter":
		return []historyevent.OrderOption{historyevent.ByReleaseTitle(dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	case "quality":
		return []historyevent.OrderOption{historyevent.ByQualityTier(dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	case "language":
		return []historyevent.OrderOption{historyevent.ByLanguageCode(dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	case "indexer":
		return []historyevent.OrderOption{historyevent.BySourceName(dirOpt), historyevent.ByOccurredAt(sql.OrderDesc())}
	default:
		return []historyevent.OrderOption{historyevent.ByOccurredAt(dirOpt), historyevent.ByID(dirOpt)}
	}
}

func mapHistoryItem(r *ent.HistoryEvent) HistoryItem {
	item := HistoryItem{Entity: r}
	if r.Edges.Series != nil {
		item.SeriesName = r.Edges.Series.TitleCanonical
	}
	if r.Edges.Volume != nil {
		item.VolumeDisplay = r.Edges.Volume.VolumeDisplay
	}
	if r.Edges.Chapter != nil {
		item.ChapterDisplay = r.Edges.Chapter.NumberDisplay
	}
	return item
}

// ListBlocklist returns all blocked releases ordered newest first.
func (s *Service) ListBlocklist(ctx context.Context) ([]BlocklistRow, error) {
	rows, err := s.store.ReadClient().BlocklistItem.Query().
		WithSeries().
		Order(ent.Desc(blocklistitem.FieldBlockedAt)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list blocklist: %w", err)
	}

	out := make([]BlocklistRow, 0, len(rows))
	for _, r := range rows {
		sName := ""
		if r.Edges.Series != nil {
			sName = r.Edges.Series.TitleCanonical
		}
		out = append(out, BlocklistRow{Entity: r, SeriesName: sName})
	}

	return out, nil
}

// GetBlocklistItem loads one BlocklistItem with its Series name for the Activity -> Blocklist details modal.
func (s *Service) GetBlocklistItem(ctx context.Context, id uuid.UUID) (*BlocklistRow, error) {
	r, err := s.store.ReadClient().BlocklistItem.Query().
		Where(blocklistitem.IDEQ(id)).
		WithSeries().
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: blocklist item not found", domain.ErrNotFound)
		}
		return nil, fmt.Errorf("get blocklist item: %w", err)
	}
	sName := ""
	if r.Edges.Series != nil {
		sName = r.Edges.Series.TitleCanonical
	}
	return &BlocklistRow{Entity: r, SeriesName: sName}, nil
}

// RemoveBlocklistItem deletes one BlocklistItem so future searches may grab it again.
func (s *Service) RemoveBlocklistItem(ctx context.Context, id uuid.UUID) error {
	if err := s.store.WriteClient().BlocklistItem.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: blocklist item not found", domain.ErrNotFound)
		}
		return fmt.Errorf("delete blocklist item: %w", err)
	}

	return nil
}

// RemoveBlocklistItems deletes multiple BlocklistItem rows in a single statement.
func (s *Service) RemoveBlocklistItems(ctx context.Context, ids []uuid.UUID) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	n, err := s.store.WriteClient().BlocklistItem.Delete().
		Where(blocklistitem.IDIn(ids...)).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("delete blocklist items: %w", err)
	}
	return n, nil
}

// ClearBlocklist removes every BlocklistItem row.
func (s *Service) ClearBlocklist(ctx context.Context) (int, error) {
	n, err := s.store.WriteClient().BlocklistItem.Delete().Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("clear blocklist: %w", err)
	}
	return n, nil
}

func (s *Service) enqueueGrabToClient(ctx context.Context, in GrabInput) (*ent.TrackedDownload, error) {
	clientRow, err := s.selectDownloadClient(ctx, in.Protocol)
	if err != nil {
		return nil, err
	}
	if clientRow == nil {
		return nil, fmt.Errorf("%w: no enabled %s download client configured (add one in Settings -> Download Clients)", domain.ErrInvalidInput, in.Protocol)
	}

	tdID := uuid.Must(uuid.NewV7())
	externalID, err := s.dispatchToExternalClient(ctx, clientRow, in, tdID.String())
	if err != nil {
		return nil, err
	}

	tier := domain.QualityTierDirectWebChapter
	if parsed, pErr := domain.ParseQualityTier(in.QualityTier); pErr == nil {
		tier = parsed
	}

	b := s.store.WriteClient().TrackedDownload.Create().
		SetID(tdID).
		SetDownloadClientID(clientRow.ID).
		SetExternalID(externalID).
		SetSeriesID(in.SeriesID).
		SetReleaseTitle(strings.TrimSpace(in.ReleaseTitle)).
		SetProtocol(trackeddownload.Protocol(in.Protocol)).
		SetQualityTier(trackeddownload.QualityTier(tier)).
		SetLanguageCode(domain.NormalizeLanguage(in.LanguageCode)).
		SetScanlatorGroup(strings.TrimSpace(in.ScanlatorGroup)).
		SetSourceURL(strings.TrimSpace(in.DownloadURL)).
		SetState(trackeddownload.StateQueued).
		SetStatusMessage("Queued")

	applyOptionalGrabEdges(b, in)

	td, err := b.Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("create tracked download: %w", err)
	}

	if clientRow.Kind == downloadclient.KindBuiltinCbz {
		s.signalCBZDispatcher()
	}

	return td, nil
}

func (s *Service) dispatchToExternalClient(ctx context.Context, clientRow *ent.DownloadClient, in GrabInput, defaultID string) (string, error) {
	if clientRow.Kind == downloadclient.KindBuiltinCbz {
		return defaultID, nil
	}
	extClient, err := s.buildExternalDownloadClient(clientRow)
	if err != nil {
		return "", err
	}
	addedID, err := extClient.Add(ctx, download.AddRequest{
		URL:      in.DownloadURL,
		Title:    in.ReleaseTitle,
		Category: clientRow.Category,
	})
	if err != nil {
		return "", err
	}
	if addedID != "" {
		return addedID, nil
	}

	return defaultID, nil
}

func applyOptionalGrabEdges(b *ent.TrackedDownloadCreate, in GrabInput) {
	if in.ChapterID != nil && *in.ChapterID != uuid.Nil {
		b.SetChapterID(*in.ChapterID)
	}
	if in.VolumeID != nil && *in.VolumeID != uuid.Nil {
		b.SetVolumeID(*in.VolumeID)
	}
	if in.IndexerID != nil && *in.IndexerID != uuid.Nil {
		b.SetIndexerID(*in.IndexerID)
	}
}

func (s *Service) selectDownloadClient(ctx context.Context, proto domain.Protocol) (*ent.DownloadClient, error) {
	var kind downloadclient.Kind
	switch proto {
	case domain.ProtocolDirect:
		kind = downloadclient.KindBuiltinCbz
	case domain.ProtocolTorrent:
		kind = downloadclient.KindQbittorrent
	case domain.ProtocolUsenet:
		kind = downloadclient.KindSabnzbd
	case domain.ProtocolAny, "":
		return nil, nil
	default:
		return nil, nil
	}

	row, err := s.store.ReadClient().DownloadClient.Query().
		Where(downloadclient.KindEQ(kind), downloadclient.EnabledEQ(true)).
		Order(ent.Asc(downloadclient.FieldPriority)).
		First(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("select download client for %s: %w", proto, err)
	}

	return row, nil
}

func (s *Service) buildExternalDownloadClient(row *ent.DownloadClient) (download.ExternalClient, error) {
	switch row.Kind {
	case downloadclient.KindQbittorrent:
		pass, err := s.decryptOptionalSecret(row.PasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt qbittorrent password: %w", err)
		}
		apiKey, err := s.decryptOptionalSecret(row.APIKeyEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt qbittorrent api key: %w", err)
		}
		return download.NewQBittorrentClient(download.QBittorrentConfig{
			Host:              row.Host,
			Port:              row.Port,
			UseSSL:            row.UseSsl,
			URLBase:           row.URLBase,
			APIKey:            apiKey,
			Username:          row.Username,
			Password:          pass,
			Category:          row.Category,
			InitialState:      string(row.InitialState),
			SequentialOrder:   row.SequentialOrder,
			FirstAndLastFirst: row.FirstAndLastFirst,
			ContentLayout:     string(row.ContentLayout),
			RemotePathFrom:    row.RemotePathMappingFrom,
			RemotePathTo:      row.RemotePathMappingTo,
		}, s.localHTTP)

	case downloadclient.KindSabnzbd:
		key, err := s.decryptOptionalSecret(row.APIKeyEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt sabnzbd api key: %w", err)
		}
		pass, err := s.decryptOptionalSecret(row.PasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt sabnzbd password: %w", err)
		}
		return download.NewSABnzbdClient(download.SABnzbdConfig{
			Host:           row.Host,
			Port:           row.Port,
			UseSSL:         row.UseSsl,
			URLBase:        row.URLBase,
			APIKey:         key,
			Username:       row.Username,
			Password:       pass,
			Category:       row.Category,
			RemotePathFrom: row.RemotePathMappingFrom,
			RemotePathTo:   row.RemotePathMappingTo,
		}, s.localHTTP)

	case downloadclient.KindBuiltinCbz:
		return nil, fmt.Errorf("%w: builtin_cbz is not an external client", domain.ErrInvalidInput)

	default:
		return nil, fmt.Errorf("%w: unsupported download client kind %q", domain.ErrInvalidInput, row.Kind)
	}
}

func (s *Service) signalCBZDispatcher() {
	select {
	case s.cbzNotify <- struct{}{}:
	default:
	}
}

func (s *Service) runCBZDispatcher(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		s.dispatchQueuedCBZ(ctx)

		select {
		case <-ctx.Done():
			return
		case <-s.cbzNotify:
		case <-ticker.C:
		}
	}
}

func (s *Service) maxCBZConcurrency(ctx context.Context) int {
	row, err := s.store.ReadClient().DownloadClient.Query().
		Where(
			downloadclient.KindEQ(downloadclient.KindBuiltinCbz),
			downloadclient.EnabledEQ(true),
		).
		Order(ent.Asc(downloadclient.FieldPriority)).
		First(ctx)
	if err != nil {
		return 2
	}
	return max(1, min(2, row.MaxConcurrentDownloads))
}

func (s *Service) dispatchQueuedCBZ(ctx context.Context) {
	limit := s.maxCBZConcurrency(ctx)
	for {
		if ctx.Err() != nil {
			return
		}
		if s.activeCBZCount() >= limit {
			return
		}

		td, err := s.claimNextCBZ(ctx)
		if err != nil {
			return
		}

		// Register synchronously before spawning so activeCBZCount() reflects this job immediately.
		jobCtx, cancel := context.WithCancel(ctx)
		s.registerActiveCBZ(td.ID, cancel)

		s.dlWG.Go(func() {
			defer s.unregisterActiveCBZ(td.ID, cancel)
			s.processCBZDownload(jobCtx, td.ID)
			s.signalCBZDispatcher()
		})
	}
}

func (s *Service) claimNextCBZ(ctx context.Context) (*ent.TrackedDownload, error) {
	tx, err := s.store.WriteClient().Tx(ctx)
	if err != nil {
		return nil, err
	}

	next, err := tx.TrackedDownload.Query().
		Where(
			trackeddownload.ProtocolEQ(trackeddownload.ProtocolDirect),
			trackeddownload.StateEQ(trackeddownload.StateQueued),
		).
		Order(ent.Asc(trackeddownload.FieldGrabbedAt)).
		First(ctx)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	claimed, err := tx.TrackedDownload.UpdateOneID(next.ID).
		SetState(trackeddownload.StateDownloading).
		SetStatusMessage("Resolving chapter pages…").
		Save(ctx)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return claimed, nil
}

func (s *Service) processCBZDownload(jobCtx context.Context, trackedID uuid.UUID) {
	td, err := s.store.ReadClient().TrackedDownload.Query().
		Where(trackeddownload.IDEQ(trackedID)).
		WithDownloadClient().
		WithIndexer().
		WithSeries(func(sq *ent.SeriesQuery) { sq.WithLibrary() }).
		WithChapter(func(cq *ent.ChapterQuery) { cq.WithVolume() }).
		Only(jobCtx)
	if err != nil {
		return
	}

	pages, err := s.fetchDirectChapterPages(jobCtx, td)
	if err != nil {
		s.failCBZ(trackedID, jobCtx, "fetch pages: "+err.Error())
		return
	}

	initialMsg := fmt.Sprintf("Downloading 0/%d pages…", len(pages))
	if td.PagesDone > 0 {
		initialMsg = fmt.Sprintf("Resuming download (%d/%d pages cached)…", min(td.PagesDone, len(pages)), len(pages))
	}
	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(trackedID).
		SetPagesTotal(len(pages)).
		SetStatusMessage(initialMsg).
		Save(jobCtx)

	stageRoot, err := os.OpenRoot(s.stagingDir)
	if err != nil {
		s.failCBZ(trackedID, jobCtx, "open staging dir: "+err.Error())
		return
	}
	defer func() { _ = stageRoot.Close() }()

	delayMS := 400
	if td.Edges.DownloadClient != nil {
		delayMS = td.Edges.DownloadClient.PageDelayMs
	}
	imgFormat, imgQuality := s.resolveCBZImageSettings(jobCtx)

	relOut := path.Join(trackedID.String(), "chapter.cbz")
	dlRes, err := download.ChapterCBZ(jobCtx, download.CBZDownloadRequest{
		StagingRoot:   stageRoot,
		OutputRelPath: relOut,
		Pages:         pages,
		PageDelayMS:   delayMS,
		ImageFormat:   imgFormat,
		ImageQuality:  imgQuality,
		ComicInfo:     buildDownloadComicInfo(td, len(pages)),
		PublicHTTP:    s.publicHTTP,
		OnProgress: func(done, total int) {
			pct := 0.0
			if total > 0 {
				pct = (float64(done) * 100) / float64(total)
			}
			_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(trackedID).
				SetPagesDone(done).
				SetPagesTotal(total).
				SetProgressPct(pct).
				SetStatusMessage(fmt.Sprintf("Downloading %d/%d pages", done, total)).
				Save(jobCtx)
		},
		OnStage: func(stage string) {
			_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(trackedID).
				SetStatusMessage(stage).
				Save(jobCtx)
		},
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		s.failCBZ(trackedID, jobCtx, err.Error())
		return
	}

	fullOut := filepath.Join(s.stagingDir, filepath.FromSlash(dlRes.OutputRelPath))
	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(trackedID).
		SetState(trackeddownload.StateCompleted).
		SetProgressPct(100).
		SetSizeBytes(dlRes.SizeBytes).
		SetOutputPath(fullOut).
		SetStatusMessage("Download complete; importing…").
		Save(jobCtx)

	s.dlMu.Lock()
	imp := s.importer
	s.dlMu.Unlock()
	if imp != nil {
		if _, impErr := imp.ImportTrackedDownload(jobCtx, trackedID, nil); impErr != nil {
			s.logger.Warn("completed cbz import failed", slog.String("id", trackedID.String()), slog.String("error", impErr.Error()))
		}
	}
}

func (s *Service) resolveCBZImageSettings(ctx context.Context) (domain.CBZImageFormat, int) {
	format := domain.CBZImageFormatOriginal
	quality := 85
	if row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx); err == nil {
		format = domain.ParseCBZImageFormat(row.CbzImageFormat)
		if row.CbzImageQuality >= 50 && row.CbzImageQuality <= 100 {
			quality = row.CbzImageQuality
		}
	}
	return format, quality
}

func (s *Service) fetchDirectChapterPages(ctx context.Context, td *ent.TrackedDownload) ([]indexer.ChapterPage, error) {
	idxRow := td.Edges.Indexer
	if idxRow == nil {
		// Fall back to first enabled direct indexer if grab came without an indexer ID.
		row, err := s.store.ReadClient().Indexer.Query().
			Where(entindexer.KindIn(entindexer.KindDirectYaml, entindexer.KindDirectMangadex), entindexer.EnabledEQ(true)).
			First(ctx)
		if err != nil {
			return nil, fmt.Errorf("resolve direct indexer for %q: %w", td.ReleaseTitle, err)
		}
		idxRow = row
	}

	client, err := s.buildIndexerClient(ctx, idxRow)
	if err != nil {
		return nil, err
	}
	fetcher, ok := client.(indexer.PageFetcher)
	if !ok {
		return nil, fmt.Errorf("indexer %q does not support direct page fetching", idxRow.Name)
	}

	return fetcher.FetchChapterPages(ctx, td.SourceURL)
}

func (s *Service) runExternalPoller(ctx context.Context) {
	timer := time.NewTimer(activePollInterval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			hasActive := s.pollExternalDownloads(ctx)
			if hasActive {
				timer.Reset(activePollInterval)
			} else {
				timer.Reset(idlePollInterval)
			}
		}
	}
}

func (s *Service) pollExternalDownloads(ctx context.Context) bool {
	tracked, err := s.store.ReadClient().TrackedDownload.Query().
		Where(
			trackeddownload.ProtocolIn(trackeddownload.ProtocolTorrent, trackeddownload.ProtocolUsenet),
			trackeddownload.StateIn(trackeddownload.StateQueued, trackeddownload.StateDownloading, trackeddownload.StateCompleted),
		).
		WithDownloadClient().
		All(ctx)
	if err != nil || len(tracked) == 0 {
		return false
	}

	byClient := make(map[uuid.UUID][]*ent.TrackedDownload)
	clients := make(map[uuid.UUID]*ent.DownloadClient)
	for _, td := range tracked {
		if td.Edges.DownloadClient == nil {
			continue
		}
		byClient[td.DownloadClientID] = append(byClient[td.DownloadClientID], td)
		clients[td.DownloadClientID] = td.Edges.DownloadClient
	}

	for cid, list := range byClient {
		s.pollOneExternalClient(ctx, clients[cid], list)
	}

	return true
}

func (s *Service) pollOneExternalClient(ctx context.Context, clientRow *ent.DownloadClient, tracked []*ent.TrackedDownload) {
	extClient, err := s.buildExternalDownloadClient(clientRow)
	if err != nil {
		return
	}
	items, err := extClient.List(ctx, clientRow.Category)
	if err != nil {
		s.logger.Warn("poll download client failed", slog.String("client", clientRow.Name), slog.String("error", err.Error()))
		return
	}

	byID := make(map[string]download.Item, len(items))
	byName := make(map[string]download.Item, len(items))
	for _, it := range items {
		byID[strings.ToLower(it.ExternalID)] = it
		byName[domain.NormalizeTitle(it.Name)] = it
	}

	for _, td := range tracked {
		item, ok := byID[strings.ToLower(td.ExternalID)]
		if !ok {
			item, ok = byName[domain.NormalizeTitle(td.ReleaseTitle)]
		}
		if !ok {
			continue
		}

		s.reconcileExternalItem(ctx, td, item)
	}
}

func (s *Service) reconcileExternalItem(ctx context.Context, td *ent.TrackedDownload, item download.Item) {
	nextState := trackeddownload.StateDownloading
	switch item.State {
	case download.StateQueued:
		nextState = trackeddownload.StateQueued
	case download.StateDownloading:
		nextState = trackeddownload.StateDownloading
	case download.StateCompleted:
		nextState = trackeddownload.StateCompleted
	case download.StateFailed:
		nextState = trackeddownload.StateFailed
	}

	u := s.store.WriteClient().TrackedDownload.UpdateOneID(td.ID).
		SetState(nextState).
		SetProgressPct(item.ProgressPct).
		SetSizeBytes(item.SizeBytes).
		SetStatusMessage(item.StatusMessage)
	if item.OutputPath != "" {
		u.SetOutputPath(item.OutputPath)
	}
	_, _ = u.Save(ctx)

	if nextState == trackeddownload.StateCompleted && item.OutputPath != "" {
		s.dlMu.Lock()
		imp := s.importer
		s.dlMu.Unlock()
		if imp != nil {
			if _, err := imp.ImportTrackedDownload(ctx, td.ID, nil); err != nil {
				s.logger.Warn("external completed download import error", slog.String("id", td.ID.String()), slog.String("error", err.Error()))
			} else {
				s.applyPostImportCategory(ctx, td)
			}
		}
	}
}

func (s *Service) applyPostImportCategory(ctx context.Context, td *ent.TrackedDownload) {
	dc := td.Edges.DownloadClient
	if dc == nil || dc.Kind != downloadclient.KindQbittorrent || strings.TrimSpace(dc.PostImportCategory) == "" {
		return
	}
	extClient, err := s.buildExternalDownloadClient(dc)
	if err != nil {
		return
	}
	qbit, ok := extClient.(*download.QBittorrentClient)
	if !ok {
		return
	}
	if err := qbit.SetCategory(ctx, td.ExternalID, dc.PostImportCategory); err != nil {
		s.logger.Warn("set qbittorrent post-import category failed", slog.String("id", td.ID.String()), slog.String("error", err.Error()))
	}
}

func (s *Service) registerActiveCBZ(id uuid.UUID, cancel context.CancelFunc) {
	s.dlMu.Lock()
	if s.activeCancels == nil {
		s.activeCancels = make(map[uuid.UUID]context.CancelFunc)
	}
	s.activeCancels[id] = cancel
	s.dlMu.Unlock()
}

func (s *Service) unregisterActiveCBZ(id uuid.UUID, cancel context.CancelFunc) {
	cancel()
	s.dlMu.Lock()
	delete(s.activeCancels, id)
	s.dlMu.Unlock()
}

func (s *Service) cancelActiveCBZ(id uuid.UUID) {
	s.dlMu.Lock()
	if fn, ok := s.activeCancels[id]; ok {
		fn()
	}
	s.dlMu.Unlock()
}

func (s *Service) activeCBZCount() int {
	s.dlMu.Lock()
	n := len(s.activeCancels)
	s.dlMu.Unlock()
	return n
}

func (s *Service) cleanupCBZStagingDir(id uuid.UUID) {
	if s.stagingDir == "" || id == uuid.Nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(s.stagingDir, id.String()))
}

func (s *Service) failCBZ(id uuid.UUID, ctx context.Context, msg string) {
	s.cleanupCBZStagingDir(id)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = s.store.WriteClient().TrackedDownload.UpdateOneID(id).
		SetState(trackeddownload.StateFailed).
		SetStatusMessage(msg).
		Save(writeCtx)
}

func buildDownloadComicInfo(td *ent.TrackedDownload, pageCount int) *media.ComicInfo {
	ci := &media.ComicInfo{
		LanguageISO:     domain.NormalizeLanguage(td.LanguageCode),
		PageCount:       pageCount,
		ScanInformation: td.ScanlatorGroup,
	}
	ci.SetQualityTier(domain.QualityTier(td.QualityTier))
	if td.Edges.Series != nil {
		ser := td.Edges.Series
		ci.Series = ser.TitleCanonical
		ci.Summary = ser.SynopsisHTML
		ci.Writer = strings.Join(ser.ExtraMetaJSON.Authors, ", ")
		ci.Penciller = strings.Join(ser.ExtraMetaJSON.Artists, ", ")
		ci.Genre = strings.Join(ser.GenresJSON, ", ")
		if ser.AnilistID != nil {
			ci.Web = fmt.Sprintf("https://anilist.co/manga/%d", *ser.AnilistID)
		}
		if ser.ReadingMode == "rtl" {
			ci.Manga = "YesAndRightToLeft"
		} else {
			ci.Manga = "Yes"
		}
	}
	if td.Edges.Chapter != nil {
		ci.Number = td.Edges.Chapter.NumberDisplay
		ci.Title = td.Edges.Chapter.Title
		if td.Edges.Chapter.Edges.Volume != nil {
			ci.Volume = td.Edges.Chapter.Edges.Volume.VolumeDisplay
		}
	}

	return ci
}

func validateDownloadClientInput(in DownloadClientInput) (DownloadClientInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	out.Host = strings.TrimSpace(in.Host)
	out.URLBase = strings.TrimSpace(in.URLBase)
	out.Username = strings.TrimSpace(in.Username)
	out.Password = strings.TrimSpace(in.Password)
	out.APIKey = strings.TrimSpace(in.APIKey)
	out.Category = strings.TrimSpace(in.Category)
	out.PostImportCategory = strings.TrimSpace(in.PostImportCategory)
	out.RemotePathFrom = strings.TrimSpace(in.RemotePathFrom)
	out.RemotePathTo = strings.TrimSpace(in.RemotePathTo)

	if out.Name == "" {
		return DownloadClientInput{}, fmt.Errorf("%w: download client name is required", domain.ErrInvalidInput)
	}
	if err := downloadclient.KindValidator(out.Kind); err != nil {
		return DownloadClientInput{}, fmt.Errorf("%w: invalid download client kind %q", domain.ErrInvalidInput, out.Kind)
	}
	if err := validateQBittorrentFields(&out); err != nil {
		return DownloadClientInput{}, err
	}
	if out.Priority < 1 || out.Priority > 50 {
		out.Priority = 1
	}
	if out.Category == "" {
		out.Category = "chaptercity"
	}
	if out.MaxConcurrentDownloads < 1 || out.MaxConcurrentDownloads > 10 {
		out.MaxConcurrentDownloads = 2
	}
	if out.PageDelayMS < 0 || out.PageDelayMS > 30000 {
		out.PageDelayMS = 400
	}
	if out.Kind != downloadclient.KindBuiltinCbz && out.Host == "" {
		return DownloadClientInput{}, fmt.Errorf("%w: host is required for %s", domain.ErrInvalidInput, out.Kind)
	}

	return out, nil
}

func validateQBittorrentFields(out *DownloadClientInput) error {
	if out.InitialState == "" {
		out.InitialState = downloadclient.InitialStateStarted
	}
	if err := downloadclient.InitialStateValidator(out.InitialState); err != nil {
		return fmt.Errorf("%w: invalid initial state %q", domain.ErrInvalidInput, out.InitialState)
	}
	if out.ContentLayout == "" {
		out.ContentLayout = downloadclient.ContentLayoutDefault
	}
	if err := downloadclient.ContentLayoutValidator(out.ContentLayout); err != nil {
		return fmt.Errorf("%w: invalid content layout %q", domain.ErrInvalidInput, out.ContentLayout)
	}
	if out.Kind == downloadclient.KindQbittorrent && out.APIKey != "" && (out.Username != "" || out.Password != "") {
		return fmt.Errorf("%w: qBittorrent cannot use both API Key and Username/Password; choose one", domain.ErrInvalidInput)
	}
	return nil
}
