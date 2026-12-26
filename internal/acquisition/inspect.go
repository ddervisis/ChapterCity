package acquisition

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const maxInspectSampleBytes = 10 << 20 // 10 MiB per sampled preview image

// SampleImagePreview holds one probed chapter page image and its decoded metadata.
type SampleImagePreview struct {
	PageNumber  int
	Label       string // e.g. "Page 1", "Middle (Page 10)"
	Format      string
	ContentType string
	Width       int
	Height      int
	SizeBytes   int64
	Data        []byte
}

// CandidateInspectResult summarizes on-demand page count, image quality, estimated size, and sample previews.
type CandidateInspectResult struct {
	PageCount       int
	FormatLabel     string
	ResolutionLabel string
	EstSizeBytes    int64
	Samples         []SampleImagePreview
	SampleError     string
}

// InspectDirectCandidate fetches a direct chapter's page list and probes Page 1 + Middle Page
// through the SSRF-guarded public HTTP client so users can compare quality before grabbing.
func (s *Service) InspectDirectCandidate(ctx context.Context, indexerID uuid.UUID, downloadURL string) (*CandidateInspectResult, error) {
	row, err := s.store.ReadClient().Indexer.Get(ctx, indexerID)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: indexer not found", domain.ErrNotFound)
		}
		return nil, err
	}

	client, err := s.buildIndexerClient(ctx, row)
	if err != nil {
		return nil, err
	}
	fetcher, ok := client.(indexer.PageFetcher)
	if !ok {
		return nil, fmt.Errorf("%w: indexer %q does not support direct page inspection", domain.ErrInvalidInput, row.Name)
	}

	pages, err := fetcher.FetchChapterPages(ctx, strings.TrimSpace(downloadURL))
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return &CandidateInspectResult{
			PageCount:       0,
			FormatLabel:     "—",
			ResolutionLabel: "—",
		}, nil
	}

	validSamples, firstSampleErr := s.probeSamplePages(ctx, pages)
	res := buildInspectSummary(len(pages), validSamples)
	if len(validSamples) == 0 && firstSampleErr != nil {
		res.SampleError = indexer.RedactURLError(firstSampleErr).Error()
	}
	return res, nil
}

func (s *Service) probeSamplePages(ctx context.Context, pages []indexer.ChapterPage) ([]SampleImagePreview, error) {
	indices := pickInspectSampleIndices(len(pages))
	samples := make([]SampleImagePreview, len(indices))
	var (
		mu             sync.Mutex
		firstSampleErr error
		eg             errgroup.Group
	)
	for pos, pageIdx := range indices {
		slot := pos
		idx := pageIdx
		page := pages[idx]
		eg.Go(func() error {
			sample, sErr := s.fetchInspectSample(ctx, idx+1, len(pages), page)
			mu.Lock()
			if sErr == nil {
				samples[slot] = sample
			} else if firstSampleErr == nil {
				firstSampleErr = sErr
			}
			mu.Unlock()
			return nil
		})
	}
	_ = eg.Wait()

	validSamples := make([]SampleImagePreview, 0, len(samples))
	for _, sm := range samples {
		if len(sm.Data) > 0 {
			validSamples = append(validSamples, sm)
		}
	}
	return validSamples, firstSampleErr
}

func pickInspectSampleIndices(total int) []int {
	if total <= 0 {
		return nil
	}
	if total == 1 {
		return []int{0}
	}
	mid := total / 2
	if mid == 0 {
		mid = 1
	}
	return []int{0, mid}
}

func (s *Service) fetchInspectSample(ctx context.Context, pageNum, total int, page indexer.ChapterPage) (SampleImagePreview, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(page.URL), nil)
	if err != nil {
		return SampleImagePreview{}, err
	}
	req.Header.Set("User-Agent", domain.BotUserAgent)
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/*,*/*;q=0.8")
	for k, v := range page.Headers {
		req.Header.Set(k, v)
	}

	resp, err := s.publicHTTP.Do(req)
	if err != nil {
		return SampleImagePreview{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SampleImagePreview{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxInspectSampleBytes+1))
	if err != nil || int64(len(data)) > maxInspectSampleBytes {
		return SampleImagePreview{}, errors.New("sample image read failed")
	}

	info, err := media.InspectImageBytes(data)
	if err != nil {
		return SampleImagePreview{}, err
	}

	label := fmt.Sprintf("Page %d", pageNum)
	if pageNum > 1 {
		label = fmt.Sprintf("Middle (Page %d/%d)", pageNum, total)
	}
	return SampleImagePreview{
		PageNumber:  pageNum,
		Label:       label,
		Format:      info.Format,
		ContentType: info.ContentType,
		Width:       info.Width,
		Height:      info.Height,
		SizeBytes:   int64(len(data)),
		Data:        data,
	}, nil
}

func buildInspectSummary(pageCount int, samples []SampleImagePreview) *CandidateInspectResult {
	res := &CandidateInspectResult{
		PageCount:       pageCount,
		FormatLabel:     "—",
		ResolutionLabel: "—",
		Samples:         samples,
	}
	if len(samples) == 0 {
		return res
	}

	res.FormatLabel = summarizeSampleFormats(samples)
	res.ResolutionLabel = summarizeSampleResolution(samples)
	var totalBytes int64
	for _, sm := range samples {
		totalBytes += sm.SizeBytes
	}
	res.EstSizeBytes = (totalBytes / int64(len(samples))) * int64(pageCount)
	return res
}

func summarizeSampleFormats(samples []SampleImagePreview) string {
	formats := make([]string, 0, len(samples))
	seen := make(map[string]struct{}, len(samples))
	for _, sm := range samples {
		if sm.Format == "" {
			continue
		}
		if _, ok := seen[sm.Format]; !ok {
			seen[sm.Format] = struct{}{}
			formats = append(formats, sm.Format)
		}
	}
	if len(formats) == 0 {
		return "—"
	}
	return strings.Join(formats, " / ")
}

func summarizeSampleResolution(samples []SampleImagePreview) string {
	minW, maxW, minH, maxH := 0, 0, 0, 0
	for _, sm := range samples {
		if sm.Width <= 0 || sm.Height <= 0 {
			continue
		}
		if minW == 0 {
			minW, maxW, minH, maxH = sm.Width, sm.Width, sm.Height, sm.Height
			continue
		}
		minW, maxW = min(minW, sm.Width), max(maxW, sm.Width)
		minH, maxH = min(minH, sm.Height), max(maxH, sm.Height)
	}
	if minW == 0 {
		return "—"
	}
	if minW == maxW && minH == maxH {
		return fmt.Sprintf("%d×%d", minW, minH)
	}
	return fmt.Sprintf("%d×%d – %d×%d", minW, minH, maxW, maxH)
}
