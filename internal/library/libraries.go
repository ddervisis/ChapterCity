package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/library"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
)

// CreateInput carries fields for creating or updating a named Library.
type CreateInput struct {
	Name                  string
	RootPath              string
	DefaultQualityProfile uuid.UUID
	DefaultReleaseProfile *uuid.UUID
	NamingTemplate        string
	VolumeNamingTemplate  string
	TranscodeWebP         bool
	WebPQuality           int
	WriteSidecarMetadata  bool
}

// Summary bundles a Library entity with its default profile names and tracked series count.
type Summary struct {
	Entity             *ent.Library
	QualityProfileName string
	ReleaseProfileName string
	SeriesCount        int
	RootPathAccessible bool
}

// ListLibraries returns all Libraries ordered by name with profile names and accessibility status.
func (s *Service) ListLibraries(ctx context.Context) ([]Summary, error) {
	rows, err := s.store.ReadClient().Library.Query().
		WithDefaultQualityProfile().
		WithDefaultReleaseProfile().
		Order(ent.Asc(library.FieldName)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list libraries: %w", err)
	}

	out := make([]Summary, 0, len(rows))
	for _, row := range rows {
		count, cErr := s.store.ReadClient().Series.Query().
			Where(series.LibraryIDEQ(row.ID)).
			Count(ctx)
		if cErr != nil {
			return nil, fmt.Errorf("count series in library %q: %w", row.Name, cErr)
		}

		qpName := ""
		if row.Edges.DefaultQualityProfile != nil {
			qpName = row.Edges.DefaultQualityProfile.Name
		}
		rpName := ""
		if row.Edges.DefaultReleaseProfile != nil {
			rpName = row.Edges.DefaultReleaseProfile.Name
		}

		out = append(out, Summary{
			Entity:             row,
			QualityProfileName: qpName,
			ReleaseProfileName: rpName,
			SeriesCount:        count,
			RootPathAccessible: isDirAccessible(row.RootPath),
		})
	}

	return out, nil
}

// CreateLibrary validates and creates a named Library pointing to an absolute root path.
func (s *Service) CreateLibrary(ctx context.Context, in CreateInput) (*ent.Library, error) {
	s.fillDefaultNamingTemplates(ctx, &in)

	clean, err := validateLibraryInput(in)
	if err != nil {
		return nil, err
	}

	builder := s.store.WriteClient().Library.Create().
		SetName(clean.Name).
		SetRootPath(clean.RootPath).
		SetDefaultQualityProfileID(clean.DefaultQualityProfile).
		SetNamingTemplate(clean.NamingTemplate).
		SetVolumeNamingTemplate(clean.VolumeNamingTemplate).
		SetTranscodeWebp(clean.TranscodeWebP).
		SetWebpQuality(clean.WebPQuality).
		SetWriteSidecarMetadata(clean.WriteSidecarMetadata)

	if clean.DefaultReleaseProfile != nil {
		builder.SetDefaultReleaseProfileID(*clean.DefaultReleaseProfile)
	}

	row, err := builder.Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: library name or root path already exists", domain.ErrConflict)
		}

		return nil, fmt.Errorf("create library: %w", err)
	}

	return row, nil
}

// UpdateLibrary validates and updates an existing named Library.
func (s *Service) UpdateLibrary(ctx context.Context, id uuid.UUID, in CreateInput) (*ent.Library, error) {
	clean, err := validateLibraryInput(in)
	if err != nil {
		return nil, err
	}

	builder := s.store.WriteClient().Library.UpdateOneID(id).
		SetName(clean.Name).
		SetRootPath(clean.RootPath).
		SetDefaultQualityProfileID(clean.DefaultQualityProfile).
		SetNamingTemplate(clean.NamingTemplate).
		SetVolumeNamingTemplate(clean.VolumeNamingTemplate).
		SetTranscodeWebp(clean.TranscodeWebP).
		SetWebpQuality(clean.WebPQuality).
		SetWriteSidecarMetadata(clean.WriteSidecarMetadata)

	if clean.DefaultReleaseProfile != nil {
		builder.SetDefaultReleaseProfileID(*clean.DefaultReleaseProfile)
	} else {
		builder.ClearDefaultReleaseProfile()
	}

	row, err := builder.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: library not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: library name or root path already exists", domain.ErrConflict)
		}

		return nil, fmt.Errorf("update library: %w", err)
	}

	return row, nil
}

// DeleteLibrary deletes an empty Library (rejecting deletion when series still belong to it).
func (s *Service) DeleteLibrary(ctx context.Context, id uuid.UUID) error {
	count, err := s.store.ReadClient().Series.Query().
		Where(series.LibraryIDEQ(id)).
		Count(ctx)
	if err != nil {
		return fmt.Errorf("count series in library: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("%w: library still contains %d series", domain.ErrConflict, count)
	}

	if err := s.store.WriteClient().Library.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: library not found", domain.ErrNotFound)
		}

		return fmt.Errorf("delete library: %w", err)
	}

	return nil
}

func validateLibraryInput(in CreateInput) (CreateInput, error) {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return CreateInput{}, fmt.Errorf("%w: library name is required", domain.ErrInvalidInput)
	}

	rawPath := strings.TrimSpace(in.RootPath)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return CreateInput{}, fmt.Errorf("%w: library root path must be an absolute path", domain.ErrInvalidInput)
	}
	out.RootPath = filepath.Clean(rawPath)
	if err := validateWritableDir(out.RootPath); err != nil {
		return CreateInput{}, err
	}

	if out.DefaultQualityProfile == uuid.Nil {
		return CreateInput{}, fmt.Errorf("%w: default quality profile is required", domain.ErrInvalidInput)
	}

	out.NamingTemplate = strings.TrimSpace(in.NamingTemplate)
	if out.NamingTemplate == "" {
		out.NamingTemplate = domain.DefaultChapterNamingTemplate
	}

	out.VolumeNamingTemplate = strings.TrimSpace(in.VolumeNamingTemplate)
	if out.VolumeNamingTemplate == "" {
		out.VolumeNamingTemplate = domain.DefaultVolumeNamingTemplate
	}

	if out.WebPQuality == 0 {
		out.WebPQuality = 85
	}
	if out.WebPQuality < 50 || out.WebPQuality > 100 {
		return CreateInput{}, fmt.Errorf("%w: webp quality must be between 50 and 100", domain.ErrInvalidInput)
	}

	return out, nil
}

func (s *Service) fillDefaultNamingTemplates(ctx context.Context, in *CreateInput) {
	if strings.TrimSpace(in.NamingTemplate) != "" && strings.TrimSpace(in.VolumeNamingTemplate) != "" {
		return
	}

	mediaCfg, err := s.GetMediaManagementSettings(ctx)
	if err != nil {
		return
	}
	if strings.TrimSpace(in.NamingTemplate) == "" {
		in.NamingTemplate = mediaCfg.DefaultChapterTemplate
	}
	if strings.TrimSpace(in.VolumeNamingTemplate) == "" {
		in.VolumeNamingTemplate = mediaCfg.DefaultVolumeTemplate
	}
}

func isDirAccessible(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func validateWritableDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%w: library root path %q is not accessible", domain.ErrInvalidInput, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: library root path %q is not a directory", domain.ErrInvalidInput, dir)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("%w: cannot open library root path %q", domain.ErrInvalidInput, dir)
	}
	defer func() { _ = root.Close() }()

	probe := ".chaptercity-write-probe-" + uuid.NewString()[:8]
	f, err := root.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%w: library root path %q is not writable", domain.ErrInvalidInput, dir)
	}
	_ = f.Close()
	_ = root.Remove(probe)

	return nil
}
