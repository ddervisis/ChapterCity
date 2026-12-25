package library

import (
	"context"
	"fmt"
	"path"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
)

// OPDSFileInfo bundles a MediaFile with its owning Library root path for os.Root-confined OPDS downloads.
type OPDSFileInfo struct {
	ID           uuid.UUID
	LibraryRoot  string
	RelativePath string
	Filename     string
	Format       domain.FileFormat
	SizeBytes    int64
}

// GetMediaFileForOPDS resolves a MediaFile and its owning Library root path for streaming download.
func (s *Service) GetMediaFileForOPDS(ctx context.Context, fileID uuid.UUID) (*OPDSFileInfo, error) {
	mf, err := s.store.ReadClient().MediaFile.Query().
		Where(mediafile.IDEQ(fileID)).
		WithSeries(func(sq *ent.SeriesQuery) {
			sq.WithLibrary()
		}).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: media file not found", domain.ErrNotFound)
		}
		return nil, fmt.Errorf("get media file for opds: %w", err)
	}
	if mf.Edges.Series == nil || mf.Edges.Series.Edges.Library == nil {
		return nil, fmt.Errorf("%w: media file library missing", domain.ErrNotFound)
	}

	return &OPDSFileInfo{
		ID:           mf.ID,
		LibraryRoot:  mf.Edges.Series.Edges.Library.RootPath,
		RelativePath: mf.RelativePath,
		Filename:     path.Base(mf.RelativePath),
		Format:       domain.FileFormat(mf.FileFormat),
		SizeBytes:    mf.SizeBytes,
	}, nil
}
