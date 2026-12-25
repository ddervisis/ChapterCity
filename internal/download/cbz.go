package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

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
	TranscodeWebP bool
	WebPQuality   int
	ComicInfo     *media.ComicInfo
	PublicHTTP    *http.Client
	OnProgress    func(done, total int)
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
		TranscodeWebP: req.TranscodeWebP,
		WebPQuality:   req.WebPQuality,
		ComicInfo:     req.ComicInfo,
	})
	if err != nil {
		return nil, fmt.Errorf("package downloaded cbz: %w", err)
	}

	// Clean up per-page staging cache after successful CBZ packaging.
	_ = removeDirContentsRoot(req.StagingRoot, pagesDir)

	stat, err := req.StagingRoot.Stat(cleanOut)
	if err != nil {
		return nil, fmt.Errorf("stat assembled cbz: %w", err)
	}

	return &CBZDownloadResult{
		OutputRelPath: cleanOut,
		PageCount:     len(pageInputs),
		SizeBytes:     stat.Size(),
	}, nil
}

func downloadAllPages(ctx context.Context, client *http.Client, req CBZDownloadRequest, pagesDir string) ([]media.PageInput, error) {
	delay := time.Duration(max(req.PageDelayMS, 0)) * time.Millisecond
	total := len(req.Pages)
	pageInputs := make([]media.PageInput, 0, total)

	for i, page := range req.Pages {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i > 0 && delay > 0 {
			if err := sleepCtx(ctx, delay); err != nil {
				return nil, err
			}
		}

		data, ext, dlErr := fetchOrResumePage(ctx, client, req.StagingRoot, pagesDir, i+1, page)
		if dlErr != nil {
			return nil, fmt.Errorf("download page %d/%d: %w", i+1, total, dlErr)
		}

		pageInputs = append(pageInputs, media.PageInput{Extension: ext, Data: data})
		if req.OnProgress != nil {
			req.OnProgress(i+1, total)
		}
	}

	return pageInputs, nil
}

func fetchOrResumePage(ctx context.Context, client *http.Client, root *os.Root, pagesDir string, idx int, page indexer.ChapterPage) ([]byte, string, error) {
	// Check if a previously downloaded page file already exists for resume.
	for _, ext := range []string{extWebP, extJPG, extPNG, extGIF, extAVIF} {
		candidate := path.Join(pagesDir, fmt.Sprintf("%04d%s", idx, ext))
		if data, err := readFileRoot(root, candidate); err == nil && len(data) > 0 {
			return data, ext, nil
		}
	}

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

	ext := detectImageExt(resp.Header.Get("Content-Type"), page.URL)
	return data, ext, nil
}

func detectImageExt(contentType, rawURL string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	switch {
	case strings.Contains(ct, "webp"):
		return extWebP
	case strings.Contains(ct, "png"):
		return extPNG
	case strings.Contains(ct, "gif"):
		return extGIF
	case strings.Contains(ct, "avif"):
		return extAVIF
	case strings.Contains(ct, "jpeg"), strings.Contains(ct, "jpg"):
		return extJPG
	}

	if u, err := url.Parse(rawURL); err == nil {
		switch strings.ToLower(path.Ext(u.Path)) {
		case extWebP:
			return extWebP
		case extPNG:
			return extPNG
		case extGIF:
			return extGIF
		case extAVIF:
			return extAVIF
		case extJPG, ".jpeg":
			return extJPG
		}
	}

	return extJPG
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
