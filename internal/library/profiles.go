package library

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/library"
	"github.com/ddervisis/ChapterCity/internal/ent/predicate"
	"github.com/ddervisis/ChapterCity/internal/ent/qualityprofile"
	"github.com/ddervisis/ChapterCity/internal/ent/releaseprofile"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
)

// QualityProfileInput carries fields for creating or updating a QualityProfile.
type QualityProfileInput struct {
	Name                      string
	UpgradeAllowed            bool
	UpgradeVolumeOverChapters bool
	CutoffTier                domain.QualityTier
	Tiers                     []domain.QualityTierItem
}

// ReleaseProfileInput carries fields for creating or updating a ReleaseProfile.
type ReleaseProfileInput struct {
	Name               string
	PreferredLanguages []string
	PreferredGroups    []string
	IgnoredGroups      []string
	MustContain        []string
	MustNotContain     []string
	PreferProtocol     domain.Protocol
	MinSizeMB          int
	MaxSizeMB          int
}

// QualityProfileToSpec converts an Ent QualityProfile entity into a pure domain scoring spec.
func QualityProfileToSpec(qp *ent.QualityProfile) domain.QualityProfileSpec {
	if qp == nil {
		return domain.QualityProfileSpec{
			UpgradeAllowed:            true,
			UpgradeVolumeOverChapters: true,
			CutoffTier:                domain.QualityTierOfficialDigitalVolume,
			Tiers:                     domain.DefaultQualityTierOrder(),
		}
	}

	return domain.QualityProfileSpec{
		UpgradeAllowed:            qp.UpgradeAllowed,
		UpgradeVolumeOverChapters: qp.UpgradeVolumeOverChapters,
		CutoffTier:                domain.QualityTier(qp.CutoffTier),
		Tiers:                     qp.TierOrderJSON,
	}
}

// ReleaseProfileToSpec converts an optional Ent ReleaseProfile entity into a pure domain scoring spec.
func ReleaseProfileToSpec(rp *ent.ReleaseProfile) *domain.ReleaseProfileSpec {
	if rp == nil {
		return nil
	}

	return &domain.ReleaseProfileSpec{
		PreferredLanguages: rp.PreferredLanguagesJSON,
		PreferredGroups:    rp.PreferredGroupsJSON,
		IgnoredGroups:      rp.IgnoredGroupsJSON,
		MustContain:        rp.MustContainJSON,
		MustNotContain:     rp.MustNotContainJSON,
		PreferProtocol:     domain.Protocol(rp.PreferProtocol),
		MinSizeMB:          rp.MinSizeMB,
		MaxSizeMB:          rp.MaxSizeMB,
	}
}

// ListQualityProfiles returns all configured QualityProfiles ordered by name.
func (s *Service) ListQualityProfiles(ctx context.Context) ([]*ent.QualityProfile, error) {
	rows, err := s.store.ReadClient().QualityProfile.Query().
		Order(ent.Asc(qualityprofile.FieldName)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quality profiles: %w", err)
	}

	return rows, nil
}

// CreateQualityProfile validates and creates a QualityProfile.
func (s *Service) CreateQualityProfile(ctx context.Context, in QualityProfileInput) (*ent.QualityProfile, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: quality profile name is required", domain.ErrInvalidInput)
	}

	cutoff, err := domain.ParseQualityTier(string(in.CutoffTier))
	if err != nil {
		return nil, err
	}

	tiers := normalizeTierOrder(in.Tiers)
	row, err := s.store.WriteClient().QualityProfile.Create().
		SetName(name).
		SetUpgradeAllowed(in.UpgradeAllowed).
		SetUpgradeVolumeOverChapters(in.UpgradeVolumeOverChapters).
		SetCutoffTier(qualityprofile.CutoffTier(cutoff)).
		SetTierOrderJSON(tiers).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: quality profile %q already exists", domain.ErrConflict, name)
		}

		return nil, fmt.Errorf("create quality profile: %w", err)
	}

	return row, nil
}

// UpdateQualityProfile updates an existing QualityProfile's settings and tier order.
func (s *Service) UpdateQualityProfile(ctx context.Context, id uuid.UUID, in QualityProfileInput) (*ent.QualityProfile, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: quality profile name is required", domain.ErrInvalidInput)
	}

	cutoff, err := domain.ParseQualityTier(string(in.CutoffTier))
	if err != nil {
		return nil, err
	}

	tiers := normalizeTierOrder(in.Tiers)
	row, err := s.store.WriteClient().QualityProfile.UpdateOneID(id).
		SetName(name).
		SetUpgradeAllowed(in.UpgradeAllowed).
		SetUpgradeVolumeOverChapters(in.UpgradeVolumeOverChapters).
		SetCutoffTier(qualityprofile.CutoffTier(cutoff)).
		SetTierOrderJSON(tiers).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: quality profile not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: quality profile %q already exists", domain.ErrConflict, name)
		}

		return nil, fmt.Errorf("update quality profile: %w", err)
	}

	return row, nil
}

// MoveQualityTier shifts tier up (delta = -1) or down (delta = +1) in a QualityProfile's priority list.
func (s *Service) MoveQualityTier(ctx context.Context, id uuid.UUID, tier domain.QualityTier, delta int) (*ent.QualityProfile, error) {
	if delta != -1 && delta != 1 {
		return nil, fmt.Errorf("%w: delta must be -1 or 1", domain.ErrInvalidInput)
	}

	row, err := s.store.WriteClient().QualityProfile.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: quality profile not found", domain.ErrNotFound)
		}

		return nil, fmt.Errorf("get quality profile: %w", err)
	}

	tiers := normalizeTierOrder(row.TierOrderJSON)
	idx := -1
	for i, item := range tiers {
		if item.Tier == tier {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("%w: unknown tier %q", domain.ErrInvalidInput, tier)
	}

	target := idx + delta
	if target >= 0 && target < len(tiers) {
		tiers[idx], tiers[target] = tiers[target], tiers[idx]
	}

	updated, err := s.store.WriteClient().QualityProfile.UpdateOneID(id).
		SetTierOrderJSON(tiers).
		Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("reorder quality profile tier: %w", err)
	}

	return updated, nil
}

// DeleteQualityProfile removes a QualityProfile when not referenced by any Library or Series.
func (s *Service) DeleteQualityProfile(ctx context.Context, id uuid.UUID) error {
	return s.deleteProfileByPredicates(
		ctx,
		"quality profile",
		library.DefaultQualityProfileIDEQ(id),
		series.QualityProfileIDEQ(id),
		s.store.WriteClient().QualityProfile.DeleteOneID(id).Exec,
	)
}

// ListReleaseProfiles returns all configured ReleaseProfiles ordered by name.
func (s *Service) ListReleaseProfiles(ctx context.Context) ([]*ent.ReleaseProfile, error) {
	rows, err := s.store.ReadClient().ReleaseProfile.Query().
		Order(ent.Asc(releaseprofile.FieldName)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list release profiles: %w", err)
	}

	return rows, nil
}

// CreateReleaseProfile validates and creates a ReleaseProfile.
func (s *Service) CreateReleaseProfile(ctx context.Context, in ReleaseProfileInput) (*ent.ReleaseProfile, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: release profile name is required", domain.ErrInvalidInput)
	}

	proto, err := domain.ParseProtocol(string(in.PreferProtocol))
	if err != nil {
		return nil, err
	}
	if err := validateReleaseSizeLimits(in.MinSizeMB, in.MaxSizeMB); err != nil {
		return nil, err
	}

	row, err := s.store.WriteClient().ReleaseProfile.Create().
		SetName(name).
		SetPreferredLanguagesJSON(normalizeLanguageList(in.PreferredLanguages)).
		SetPreferredGroupsJSON(normalizeStringList(in.PreferredGroups)).
		SetIgnoredGroupsJSON(normalizeStringList(in.IgnoredGroups)).
		SetMustContainJSON(normalizeStringList(in.MustContain)).
		SetMustNotContainJSON(normalizeStringList(in.MustNotContain)).
		SetPreferProtocol(releaseprofile.PreferProtocol(proto)).
		SetMinSizeMB(in.MinSizeMB).
		SetMaxSizeMB(in.MaxSizeMB).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: release profile %q already exists", domain.ErrConflict, name)
		}

		return nil, fmt.Errorf("create release profile: %w", err)
	}

	return row, nil
}

// UpdateReleaseProfile updates an existing ReleaseProfile.
func (s *Service) UpdateReleaseProfile(ctx context.Context, id uuid.UUID, in ReleaseProfileInput) (*ent.ReleaseProfile, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: release profile name is required", domain.ErrInvalidInput)
	}

	proto, err := domain.ParseProtocol(string(in.PreferProtocol))
	if err != nil {
		return nil, err
	}
	if err := validateReleaseSizeLimits(in.MinSizeMB, in.MaxSizeMB); err != nil {
		return nil, err
	}

	row, err := s.store.WriteClient().ReleaseProfile.UpdateOneID(id).
		SetName(name).
		SetPreferredLanguagesJSON(normalizeLanguageList(in.PreferredLanguages)).
		SetPreferredGroupsJSON(normalizeStringList(in.PreferredGroups)).
		SetIgnoredGroupsJSON(normalizeStringList(in.IgnoredGroups)).
		SetMustContainJSON(normalizeStringList(in.MustContain)).
		SetMustNotContainJSON(normalizeStringList(in.MustNotContain)).
		SetPreferProtocol(releaseprofile.PreferProtocol(proto)).
		SetMinSizeMB(in.MinSizeMB).
		SetMaxSizeMB(in.MaxSizeMB).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: release profile not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: release profile %q already exists", domain.ErrConflict, name)
		}

		return nil, fmt.Errorf("update release profile: %w", err)
	}

	return row, nil
}

// DeleteReleaseProfile removes a ReleaseProfile when not referenced by any Library or Series.
func (s *Service) DeleteReleaseProfile(ctx context.Context, id uuid.UUID) error {
	return s.deleteProfileByPredicates(
		ctx,
		"release profile",
		library.DefaultReleaseProfileIDEQ(id),
		series.ReleaseProfileIDEQ(id),
		s.store.WriteClient().ReleaseProfile.DeleteOneID(id).Exec,
	)
}

func validateReleaseSizeLimits(minMB, maxMB int) error {
	if minMB < 0 || maxMB < 0 {
		return fmt.Errorf("%w: size limits must be non-negative", domain.ErrInvalidInput)
	}
	if maxMB > 0 && minMB > maxMB {
		return fmt.Errorf("%w: minimum size (%d MiB) cannot exceed maximum size (%d MiB)", domain.ErrInvalidInput, minMB, maxMB)
	}

	return nil
}

func (s *Service) deleteProfileByPredicates(
	ctx context.Context,
	label string,
	libPred predicate.Library,
	seriesPred predicate.Series,
	execDelete func(context.Context) error,
) error {
	libCount, err := s.store.ReadClient().Library.Query().Where(libPred).Count(ctx)
	if err != nil {
		return fmt.Errorf("check libraries using %s: %w", label, err)
	}
	if libCount > 0 {
		return fmt.Errorf("%w: %s is assigned as default on %d library(ies)", domain.ErrConflict, label, libCount)
	}

	seriesCount, err := s.store.ReadClient().Series.Query().Where(seriesPred).Count(ctx)
	if err != nil {
		return fmt.Errorf("check series using %s: %w", label, err)
	}
	if seriesCount > 0 {
		return fmt.Errorf("%w: %s is in use by %d series", domain.ErrConflict, label, seriesCount)
	}

	if err := execDelete(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: %s not found", domain.ErrNotFound, label)
		}

		return fmt.Errorf("delete %s: %w", label, err)
	}

	return nil
}

func normalizeTierOrder(in []domain.QualityTierItem) []domain.QualityTierItem {
	defaults := domain.DefaultQualityTierOrder()
	if len(in) == 0 {
		return defaults
	}

	seen := make(map[domain.QualityTier]struct{}, len(defaults))
	out := make([]domain.QualityTierItem, 0, len(defaults))

	for _, item := range in {
		tier, err := domain.ParseQualityTier(string(item.Tier))
		if err != nil {
			continue
		}
		if _, dup := seen[tier]; dup {
			continue
		}
		seen[tier] = struct{}{}
		out = append(out, domain.QualityTierItem{Tier: tier, Enabled: item.Enabled})
	}

	for _, def := range defaults {
		if _, ok := seen[def.Tier]; !ok {
			out = append(out, def)
		}
	}

	return out
}

func normalizeLanguageList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		code := domain.NormalizeLanguage(trimmed)
		if !slices.Contains(out, code) {
			out = append(out, code)
		}
	}

	return out
}

func normalizeStringList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}

	return out
}
