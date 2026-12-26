package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	maxPageImageBytes = 50 << 20 // 50 MiB per page cap
	maxPageRetries    = 3
	cbzUserAgent      = "ChapterCity/1.0 (+https://github.com/ddervisis/ChapterCity)"
	extAVIF           = ".avif"
	extGIF            = ".gif"
	extJPG            = ".jpg"
	extPNG            = ".png"
	extWebP           = ".webp"
)

// CBZDownloadRequest describes one direct-chapter image-to-CBZ download job.
type CBZDownloadRequest struct {
	StagingRoot   *os.Root
	OutputRelPath string // e.g. "<trackedID>/chapter.cbz" inside StagingRoot
	Pages         []indexer.ChapterPage
	PageDelayMS   int
	ImageFormat   domain.CBZImageFormat
	ImageQuality  int
	TranscodeWebP bool
	WebPQuality   int
	ComicInfo     *media.ComicInfo
	PublicHTTP    *http.Client
	OnProgress    func(done, total int)
	OnStage       func(stage string)
}

// CBZDownloadResult summarizes the assembled CBZ inside StagingRoot.
type CBZDownloadResult struct {
	OutputRelPath string
	PageCount     int
	SizeBytes     int64
}

// ChapterCBZ sequentially downloads chapter pages via an SSRF-guarded public HTTP client
// with per-page polite delay, retries, resume support inside StagingRoot, and packages a tagged .cbz.
func ChapterCBZ(ctx context.Context, req CBZDownloadRequest) (*CBZDownloadResult, error) {
	if req.StagingRoot == nil {
		return nil, errors.New("staging root is required")
	}
	if len(req.Pages) == 0 {
		return nil, errors.New("no chapter page URLs to download")
	}

	cleanOut, err := media.ValidateArchiveEntryPath(req.OutputRelPath)
	if err != nil {
		return nil, err
	}

	client := req.PublicHTTP
	if client == nil {
		client = netutil.NewPublicHTTPClient(30 * time.Second)
	}

	pagesDir := path.Join(path.Dir(cleanOut), "pages")
	if err := req.StagingRoot.MkdirAll(pagesDir, 0o750); err != nil {
		return nil, fmt.Errorf("create staging pages dir: %w", err)
	}

	pageInputs, err := downloadAllPages(ctx, client, req, pagesDir)
	if err != nil {
		return nil, err
	}

	err = media.PackageCBZ(req.StagingRoot, cleanOut, pageInputs, media.PackageOptions{
		ImageFormat:   req.ImageFormat,
		ImageQuality:  req.ImageQuality,
		TranscodeWebP: req.TranscodeWebP,
		WebPQuality:   req.WebPQuality,
		ComicInfo:     req.ComicInfo,
	})
	if err != nil {
		return nil, fmt.Errorf("package downloaded cbz: %w", err)
	}

	// Post-packaging sanity check: confirm the assembled CBZ opens cleanly and contains every valid image page.
	if req.OnStage != nil {
		req.OnStage("Verifying CBZ integrity…")
	}
	info, err := media.InspectArchive(req.StagingRoot, cleanOut, media.DefaultArchiveLimits())
	if err != nil || info.PageCount == 0 || info.PageCount != len(pageInputs) {
		_ = req.StagingRoot.Remove(cleanOut)
		if err != nil {
			return nil, fmt.Errorf("verify assembled cbz: %w", err)
		}
		return nil, fmt.Errorf("assembled cbz failed sanity check: found %d image page(s), expected %d", info.PageCount, len(pageInputs))
	}

	// Clean up per-page staging cache after successful CBZ packaging.
	_ = removeDirContentsRoot(req.StagingRoot, pagesDir)

	return &CBZDownloadResult{
		OutputRelPath: cleanOut,
		PageCount:     info.PageCount,
		SizeBytes:     info.SizeBytes,
	}, nil
}

func downloadAllPages(ctx context.Context, client *http.Client, req CBZDownloadRequest, pagesDir string) ([]media.PageInput, error) {
	delay := time.Duration(max(req.PageDelayMS, 0)) * time.Millisecond
	total := len(req.Pages)
	pageInputs := make([]media.PageInput, total)

	// Pass 1: pre-load already-cached valid pages from disk so resumed downloads start
	// from the true cached count and never regress progress or waste polite-delay sleeps.
	doneCount := 0
	for i := range req.Pages {
		if data, ext, ok := loadCachedPage(req.StagingRoot, pagesDir, i+1); ok {
			pageInputs[i] = media.PageInput{Extension: ext, Data: data}
			doneCount++
		}
	}
	if doneCount > 0 && req.OnProgress != nil {
		req.OnProgress(doneCount, total)
	}

	// Pass 2: download only missing pages with polite delay strictly between outbound HTTP requests.
	fetchedCount := 0
	for i, page := range req.Pages {
		if len(pageInputs[i].Data) > 0 {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if fetchedCount > 0 && delay > 0 {
			if err := sleepCtx(ctx, delay); err != nil {
				return nil, err
			}
		}

		data, ext, dlErr := fetchPageWithRetries(ctx, client, req.StagingRoot, pagesDir, i+1, page)
		if dlErr != nil {
			return nil, fmt.Errorf("download page %d/%d: %w", i+1, total, dlErr)
		}

		pageInputs[i] = media.PageInput{Extension: ext, Data: data}
		fetchedCount++
		doneCount++
		if req.OnProgress != nil {
			req.OnProgress(doneCount, total)
		}
	}

	return pageInputs, nil
}

func loadCachedPage(root *os.Root, pagesDir string, idx int) ([]byte, string, bool) {
	// Check if a previously downloaded page file already exists for resume, validating integrity before reuse.
	for _, ext := range []string{extWebP, extJPG, extPNG, extGIF, extAVIF} {
		candidate := path.Join(pagesDir, fmt.Sprintf("%04d%s", idx, ext))
		data, err := readFileRoot(root, candidate)
		if err != nil || len(data) == 0 {
			continue
		}
		if validExt, vErr := media.ValidateImageBytes(data); vErr == nil {
			return data, validExt, true
		}
		// Corrupt or non-image cached file from an interrupted attempt: remove so pass 2 re-fetches.
		_ = root.Remove(candidate)
	}
	return nil, "", false
}

func fetchPageWithRetries(ctx context.Context, client *http.Client, root *os.Root, pagesDir string, idx int, page indexer.ChapterPage) ([]byte, string, error) {
	var lastErr error
	for attempt := 1; attempt <= maxPageRetries; attempt++ {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}

		data, ext, err := fetchSinglePage(ctx, client, page)
		if err == nil {
			cachedRel := path.Join(pagesDir, fmt.Sprintf("%04d%s", idx, ext))
			_ = media.WriteAtomicBytesRoot(root, cachedRel, data)
			return data, ext, nil
		}
		lastErr = err
		if attempt < maxPageRetries {
			backoff := time.Duration(attempt*attempt) * 500 * time.Millisecond
			if sErr := sleepCtx(ctx, backoff); sErr != nil {
				return nil, "", sErr
			}
		}
	}

	return nil, "", lastErr
}

func fetchSinglePage(ctx context.Context, client *http.Client, page indexer.ChapterPage) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(page.URL), nil)
	if err != nil {
		return nil, "", fmt.Errorf("build page request: %w", err)
	}
	req.Header.Set("User-Agent", cbzUserAgent)
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/*,*/*;q=0.8")
	for k, v := range page.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("fetch image: %w", indexer.RedactURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("image HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPageImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read image body: %w", err)
	}
	if len(data) == 0 {
		return nil, "", errors.New("empty image response")
	}
	if int64(len(data)) > maxPageImageBytes {
		return nil, "", fmt.Errorf("image exceeds %d byte cap", maxPageImageBytes)
	}

	ext, err := media.ValidateImageBytes(data)
	if err != nil {
		return nil, "", fmt.Errorf("invalid image payload: %w", err)
	}
	return data, ext, nil
}

func readFileRoot(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	return io.ReadAll(io.LimitReader(f, maxPageImageBytes))
}

func removeDirContentsRoot(root *os.Root, dir string) error {
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	names, rErr := f.Readdirnames(-1)
	_ = f.Close()
	if rErr != nil {
		return rErr
	}
	for _, n := range names {
		_ = root.Remove(path.Join(dir, n))
	}

	return root.Remove(dir)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
