// Package media manages Chapter City's local WebP cover art cache using os.Root path containment.
package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Register JPEG decoder for remote covers.
	_ "image/png"  // Register PNG decoder for remote covers.
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gen2brain/webp"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Register WebP decoder for remote covers.

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

const (
	maxCoverBytes   = 10 << 20 // 10 MiB
	coverWidth      = 400
	coverQuality    = 82
	coverDirMode    = 0o750
	coverFileMode   = 0o640
	defaultCoverDir = "media/covers"
)

// ErrInvalidKey indicates a cover key is malformed or attempts path traversal.
var ErrInvalidKey = errors.New("invalid cover key")

// CoverCache fetches, resizes, encodes to WebP, and serves series covers confined via os.Root.
type CoverCache struct {
	root       *os.Root
	httpClient *http.Client
}

// NewCoverCache creates a CoverCache rooted at <configDir>/media/covers.
func NewCoverCache(configDir string, httpClient *http.Client) (*CoverCache, error) {
	if strings.TrimSpace(configDir) == "" {
		return nil, errors.New("config dir cannot be empty")
	}

	rootDir := filepath.Join(configDir, filepath.FromSlash(defaultCoverDir))
	if err := os.MkdirAll(rootDir, coverDirMode); err != nil {
		return nil, fmt.Errorf("create cover cache dir %q: %w", rootDir, err)
	}

	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open cover cache os.Root %q: %w", rootDir, err)
	}

	if httpClient == nil {
		httpClient = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	return &CoverCache{
		root:       root,
		httpClient: httpClient,
	}, nil
}

// Close releases the underlying os.Root handle.
func (c *CoverCache) Close() error {
	if c.root != nil {
		return c.root.Close()
	}

	return nil
}

// Shutdown implements do.ShutdownerWithContextAndError.
func (c *CoverCache) Shutdown(_ context.Context) error {
	return c.Close()
}

// CacheCover downloads sourceURL, resizes to 400w WebP, writes it inside the os.Root cover cache,
// and returns the logical key (e.g. "<seriesID>_<hash12>.webp").
func (c *CoverCache) CacheCover(ctx context.Context, seriesID uuid.UUID, sourceURL string) (string, error) {
	if err := domain.ValidateHTTPURL(sourceURL); err != nil {
		return "", fmt.Errorf("invalid cover url: %w", err)
	}

	raw, err := c.download(ctx, sourceURL)
	if err != nil {
		return "", err
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("decode cover image: %w", err)
	}

	resized := resizeWidth(img, coverWidth)

	var buf bytes.Buffer
	if err := webp.Encode(&buf, resized, webp.Options{Quality: coverQuality}); err != nil {
		return "", fmt.Errorf("encode cover webp: %w", err)
	}

	sum := sha256.Sum256(raw)
	key := fmt.Sprintf("%s_%s.webp", seriesID.String(), hex.EncodeToString(sum[:6]))

	if err := c.writeKey(key, buf.Bytes()); err != nil {
		return "", err
	}

	return key, nil
}

// Open returns a read-only handle for a cached cover key strictly contained inside os.Root.
func (c *CoverCache) Open(key string) (io.ReadCloser, error) {
	clean, err := sanitizeKey(key)
	if err != nil {
		return nil, err
	}

	f, err := c.root.Open(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: cover %q", domain.ErrNotFound, clean)
		}

		return nil, fmt.Errorf("open cover %q: %w", clean, err)
	}

	return f, nil
}

// Delete removes a cached cover file if present.
func (c *CoverCache) Delete(key string) error {
	clean, err := sanitizeKey(key)
	if err != nil {
		return err
	}

	if err := c.root.Remove(clean); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove cover %q: %w", clean, err)
	}

	return nil
}

// PublicURL returns the served HTTP path for a cached cover key.
func PublicURL(key string) string {
	clean, err := sanitizeKey(key)
	if err != nil {
		return ""
	}

	return "/media/covers/" + clean
}

func (c *CoverCache) writeKey(key string, data []byte) error {
	clean, err := sanitizeKey(key)
	if err != nil {
		return err
	}

	tmpName := ".tmp-" + clean
	f, err := c.root.OpenFile(tmpName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, coverFileMode)
	if err != nil {
		return fmt.Errorf("create temp cover %q: %w", clean, err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = c.root.Remove(tmpName)
		}
	}()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write cover %q: %w", clean, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close cover %q: %w", clean, err)
	}

	// Atomically move temp file into final key strictly inside os.Root.
	if err := c.root.Rename(tmpName, clean); err != nil {
		return fmt.Errorf("commit cover %q: %w", clean, err)
	}
	cleanup = false

	return nil
}

func (c *CoverCache) download(ctx context.Context, sourceURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build cover request: %w", err)
	}
	req.Header.Set("User-Agent", domain.BotUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download cover: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download cover: unexpected status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read cover body: %w", err)
	}
	if len(data) > maxCoverBytes {
		return nil, fmt.Errorf("cover exceeds %d bytes", maxCoverBytes)
	}

	return data, nil
}

func sanitizeKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "/\\") || trimmed == "." || trimmed == ".." {
		return "", fmt.Errorf("%w: %q", ErrInvalidKey, raw)
	}

	clean := path.Clean(trimmed)
	if clean != trimmed || !strings.HasSuffix(clean, ".webp") {
		return "", fmt.Errorf("%w: %q", ErrInvalidKey, raw)
	}

	return clean, nil
}

func resizeWidth(src image.Image, maxWidth int) image.Image {
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 || srcW <= maxWidth {
		return src
	}

	dstH := max(1, (srcH*maxWidth)/srcW)
	dst := image.NewRGBA(image.Rect(0, 0, maxWidth, dstH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)

	return dst
}
