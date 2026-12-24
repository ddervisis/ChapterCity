// Package library implements Chapter City's core Libraries, Profiles, and Series catalog services
// backed by Ent ORM and SQLite FTS5 search.
package library

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/ent/qualityprofile"
	"github.com/ddervisis/ChapterCity/internal/ent/releaseprofile"
	"github.com/ddervisis/ChapterCity/internal/metadata"
)

const defaultSingletonKey = "default"

// CoverCacher abstracts WebP cover caching so internal/library does not depend on concrete storage.
type CoverCacher interface {
	CacheCover(ctx context.Context, seriesID uuid.UUID, sourceURL string) (string, error)
	Open(key string) (io.ReadCloser, error)
	Delete(key string) error
}

// Service coordinates Libraries, Quality/Release Profiles, operational settings, and Series management.
type Service struct {
	store  *db.Store
	meta   metadata.Service
	covers CoverCacher
	logger *slog.Logger
}

// NewService constructs a library Service and seeds default Quality/Release Profiles if none exist.
func NewService(ctx context.Context, store *db.Store, meta metadata.Service, covers CoverCacher, logger *slog.Logger) (*Service, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	svc := &Service{
		store:  store,
		meta:   meta,
		covers: covers,
		logger: logger,
	}

	if err := svc.EnsureDefaults(ctx); err != nil {
		return nil, fmt.Errorf("seed default library profiles: %w", err)
	}

	return svc, nil
}

// EnsureDefaults seeds one default QualityProfile and one default ReleaseProfile on a fresh database.
func (s *Service) EnsureDefaults(ctx context.Context) error {
	qpCount, err := s.store.ReadClient().QualityProfile.Query().Count(ctx)
	if err != nil {
		return fmt.Errorf("count quality profiles: %w", err)
	}
	if qpCount == 0 {
		if _, err := s.store.WriteClient().QualityProfile.Create().
			SetName("Standard (Digital Volume Priority)").
			SetUpgradeAllowed(true).
			SetUpgradeVolumeOverChapters(true).
			SetCutoffTier(qualityprofile.CutoffTier(domain.QualityTierOfficialDigitalVolume)).
			SetTierOrderJSON(domain.DefaultQualityTierOrder()).
			Save(ctx); err != nil {
			return fmt.Errorf("seed default quality profile: %w", err)
		}
	}

	rpCount, err := s.store.ReadClient().ReleaseProfile.Query().Count(ctx)
	if err != nil {
		return fmt.Errorf("count release profiles: %w", err)
	}
	if rpCount == 0 {
		if _, err := s.store.WriteClient().ReleaseProfile.Create().
			SetName("English Preferred").
			SetPreferredLanguagesJSON([]string{"en"}).
			SetPreferredGroupsJSON([]string{}).
			SetIgnoredGroupsJSON([]string{}).
			SetMustContainJSON([]string{}).
			SetMustNotContainJSON([]string{}).
			SetPreferProtocol(releaseprofile.PreferProtocolAny).
			Save(ctx); err != nil {
			return fmt.Errorf("seed default release profile: %w", err)
		}
	}

	return nil
}

// GetNSFWEnabled reports whether the opt-in NSFW/18+ toggle is enabled in AppSetting.
func (s *Service) GetNSFWEnabled(ctx context.Context) (bool, error) {
	row, err := s.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("query nsfw setting: %w", err)
	}

	return row.NsfwEnabled, nil
}

// SetNSFWEnabled persists the opt-in NSFW/18+ toggle in AppSetting.
func (s *Service) SetNSFWEnabled(ctx context.Context, enabled bool) error {
	row, err := s.store.WriteClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return fmt.Errorf("query app setting: %w", err)
		}

		if _, cErr := s.store.WriteClient().AppSetting.Create().
			SetSingletonKey(defaultSingletonKey).
			SetNsfwEnabled(enabled).
			Save(ctx); cErr != nil {
			return fmt.Errorf("create app setting nsfw toggle: %w", cErr)
		}

		return nil
	}

	if _, uErr := s.store.WriteClient().AppSetting.UpdateOneID(row.ID).
		SetNsfwEnabled(enabled).
		Save(ctx); uErr != nil {
		return fmt.Errorf("update app setting nsfw toggle: %w", uErr)
	}

	return nil
}
