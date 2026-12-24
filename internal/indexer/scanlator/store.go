package scanlator

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/netutil"
)

//go:embed examples/*.yaml
var embeddedExamplesFS embed.FS

const (
	maxManifestBytes     = 2 << 20 // 2 MiB manifest cap
	maxSyncedDefinitions = 200
)

// Manifest describes a remote HTTP index of verified YAML scanlator definitions (ADR 0009).
type Manifest struct {
	SchemaVersion int             `json:"schema_version" yaml:"schema_version"`
	Definitions   []ManifestEntry `json:"definitions" yaml:"definitions"`
}

// ManifestEntry describes one remote YAML file with its mandatory SHA-256 checksum.
type ManifestEntry struct {
	ID      string `json:"id" yaml:"id"`
	Version string `json:"version,omitempty" yaml:"version,omitempty"`
	URL     string `json:"url" yaml:"url"`
	SHA256  string `json:"sha256" yaml:"sha256"`
}

// SyncResult summarizes one remote manifest synchronization run.
type SyncResult struct {
	Synced   int
	Skipped  int
	Removed  int
	Warnings []string
}

// Store manages the 3-tier YAML scanlator definition hierarchy strictly confined under
// `<configDir>/sources/{custom,synced}/` via os.Root: custom > synced > embedded examples.
type Store struct {
	mu          sync.RWMutex
	sourcesDir  string
	publicHTTP  *http.Client
	definitions map[string]LoadedDefinition
	lastStamp   string
}

// NewStore initializes `<configDir>/sources/{custom,synced}` and loads all definitions.
func NewStore(configDir string, publicHTTP *http.Client) (*Store, error) {
	sourcesDir := filepath.Join(configDir, "sources")
	for _, sub := range []string{"custom", "synced"} {
		if err := os.MkdirAll(filepath.Join(sourcesDir, sub), 0o750); err != nil {
			return nil, fmt.Errorf("create sources dir %s: %w", sub, err)
		}
	}
	if publicHTTP == nil {
		publicHTTP = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	s := &Store{
		sourcesDir:  sourcesDir,
		publicHTTP:  publicHTTP,
		definitions: make(map[string]LoadedDefinition),
	}
	if err := s.Reload(); err != nil {
		return nil, err
	}

	return s, nil
}

// Reload rescans embedded examples, /config/sources/synced/, and /config/sources/custom/
// with strict precedence: custom > synced > embedded.
func (s *Store) Reload() error {
	loaded := make(map[string]LoadedDefinition)

	// Tier 3 (lowest): embedded example templates.
	if entries, rErr := fs.ReadDir(embeddedExamplesFS, "examples"); rErr == nil {
		for _, d := range entries {
			if d.IsDir() || !isYAMLFile(d.Name()) {
				continue
			}
			raw, fErr := embeddedExamplesFS.ReadFile(path.Join("examples", d.Name()))
			if fErr != nil {
				continue
			}
			if def, pErr := ParseDefinition(raw); pErr == nil {
				loaded[def.ID] = LoadedDefinition{Def: def, Tier: TierEmbedded, RawYAML: string(raw)}
			}
		}
	}

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return fmt.Errorf("open sources root %q: %w", s.sourcesDir, err)
	}
	defer func() { _ = root.Close() }()

	// Tier 2: synced remote definitions.
	loadYAMLDirFromRoot(root, "synced", TierSynced, loaded)
	// Tier 1 (highest): user custom overrides.
	loadYAMLDirFromRoot(root, "custom", TierCustom, loaded)

	stamp := computeSourcesStamp(root)

	s.mu.Lock()
	s.definitions = loaded
	s.lastStamp = stamp
	s.mu.Unlock()

	return nil
}

func (s *Store) reloadIfChanged() {
	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return
	}
	stamp := computeSourcesStamp(root)
	_ = root.Close()

	s.mu.RLock()
	unchanged := stamp == s.lastStamp
	s.mu.RUnlock()
	if !unchanged {
		_ = s.Reload()
	}
}

func computeSourcesStamp(root *os.Root) string {
	var b strings.Builder
	for _, dir := range []string{"synced", "custom"} {
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !isYAMLFile(e.Name()) {
				continue
			}
			if info, iErr := e.Info(); iErr == nil {
				fmt.Fprintf(&b, "%s/%s:%d:%d;", dir, e.Name(), info.ModTime().UnixNano(), info.Size())
			}
		}
	}

	return b.String()
}

// List refreshes if disk mtimes changed and returns sorted definitions.
func (s *Store) List() []LoadedDefinition {
	s.reloadIfChanged()

	s.mu.RLock()
	out := make([]LoadedDefinition, 0, len(s.definitions))
	for _, item := range s.definitions {
		out = append(out, item)
	}
	s.mu.RUnlock()

	slices.SortFunc(out, func(a, b LoadedDefinition) int {
		if a.Tier != b.Tier {
			return tierOrder(a.Tier) - tierOrder(b.Tier)
		}
		return strings.Compare(strings.ToLower(a.Def.Name), strings.ToLower(b.Def.Name))
	})

	return out
}

// Get returns a single definition by ID after checking disk mtimes.
func (s *Store) Get(id string) (LoadedDefinition, bool) {
	s.reloadIfChanged()

	s.mu.RLock()
	item, ok := s.definitions[strings.TrimSpace(id)]
	s.mu.RUnlock()

	return item, ok
}

// SaveCustom validates rawYAML and atomically persists it into /config/sources/custom/<id>.yaml via os.Root.
func (s *Store) SaveCustom(rawYAML []byte) (Definition, error) {
	def, err := ParseDefinition(rawYAML)
	if err != nil {
		return Definition{}, err
	}

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return Definition{}, fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	relPath := path.Join("custom", def.ID+".yaml")
	if err := media.WriteAtomicBytesRoot(root, relPath, rawYAML); err != nil {
		return Definition{}, fmt.Errorf("write custom definition %q: %w", def.ID, err)
	}

	if err := s.Reload(); err != nil {
		return Definition{}, err
	}

	return def, nil
}

// DeleteCustom removes a user override from /config/sources/custom/<id>.yaml (reverts to synced/embedded if present).
func (s *Store) DeleteCustom(id string) error {
	cleanID := strings.TrimSpace(id)
	if !validDefinitionIDRE.MatchString(cleanID) {
		return fmt.Errorf("%w: invalid definition id %q", domain.ErrInvalidInput, id)
	}

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := root.Remove(path.Join("custom", cleanID+".yaml")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove custom definition %q: %w", cleanID, err)
	}

	return s.Reload()
}

// SyncManifest downloads a remote JSON/YAML manifest via publicHTTP, verifies each entry's SHA-256 digest
// and YAML schema, and atomically updates /config/sources/synced/ without touching /config/sources/custom/.
// Transient download/checksum failures skip updating that file without pruning a previously valid synced copy.
func (s *Store) SyncManifest(ctx context.Context, manifestURL string) (*SyncResult, error) {
	cleanURL := strings.TrimSpace(manifestURL)
	if err := domain.ValidateHTTPURL(cleanURL); err != nil {
		return nil, err
	}
	u, err := url.Parse(cleanURL)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid manifest URL", domain.ErrInvalidInput)
	}

	rawManifest, err := s.fetchBytes(ctx, cleanURL, maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}

	manifest, err := parseManifest(rawManifest)
	if err != nil {
		return nil, err
	}
	if len(manifest.Definitions) > maxSyncedDefinitions {
		return nil, fmt.Errorf("%w: manifest exceeds max %d definitions", domain.ErrInvalidInput, maxSyncedDefinitions)
	}

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return nil, fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	res := &SyncResult{}
	keep := make(map[string]struct{}, len(manifest.Definitions))

	for _, entry := range manifest.Definitions {
		cleanID := strings.TrimSpace(entry.ID)
		if validDefinitionIDRE.MatchString(cleanID) {
			// Retain existing synced file if declared in manifest so transient errors never delete healthy cached definitions.
			keep[cleanID+".yaml"] = struct{}{}
		}
		if err := s.syncOneEntry(ctx, root, u, entry, res); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", entry.ID, err))
			res.Skipped++
		}
	}

	res.Removed = pruneRemovedSyncedFiles(root, keep)
	if err := s.Reload(); err != nil {
		return res, err
	}

	return res, nil
}

func (s *Store) syncOneEntry(ctx context.Context, root *os.Root, manifestBase *url.URL, entry ManifestEntry, res *SyncResult) error {
	if !validDefinitionIDRE.MatchString(strings.TrimSpace(entry.ID)) {
		return fmt.Errorf("invalid id %q", entry.ID)
	}

	wantHash := strings.ToLower(strings.TrimSpace(entry.SHA256))
	if len(wantHash) != 64 {
		return errors.New("missing or invalid sha256 digest")
	}

	entryURL := resolveRelativeURL(manifestBase.String(), entry.URL)
	rawYAML, err := s.fetchBytes(ctx, entryURL, MaxDefinitionBytes)
	if err != nil {
		return err
	}

	sum := sha256.Sum256(rawYAML)
	gotHash := hex.EncodeToString(sum[:])
	if gotHash != wantHash {
		return fmt.Errorf("sha256 mismatch (got %s, want %s)", gotHash[:12], wantHash[:12])
	}

	def, err := ParseDefinition(rawYAML)
	if err != nil {
		return err
	}
	if def.ID != entry.ID {
		return fmt.Errorf("yaml id %q does not match manifest id %q", def.ID, entry.ID)
	}

	filename := def.ID + ".yaml"
	if err := media.WriteAtomicBytesRoot(root, path.Join("synced", filename), rawYAML); err != nil {
		return err
	}

	res.Synced++
	return nil
}

func pruneRemovedSyncedFiles(root *os.Root, keep map[string]struct{}) int {
	entries, err := fs.ReadDir(root.FS(), "synced")
	if err != nil {
		return 0
	}

	removed := 0
	for _, e := range entries {
		if e.IsDir() || !isYAMLFile(e.Name()) {
			continue
		}
		if _, ok := keep[e.Name()]; !ok {
			if err := root.Remove(path.Join("synced", e.Name())); err == nil {
				removed++
			}
		}
	}

	return removed
}

func (s *Store) fetchBytes(ctx context.Context, targetURL string, maxBytes int64) ([]byte, error) {
	client := s.publicHTTP
	if client == nil {
		client = netutil.NewPublicHTTPClient(20 * time.Second)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", engineUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds %d byte cap", maxBytes)
	}

	return data, nil
}

func parseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		if yErr := yaml.Unmarshal(raw, &m); yErr != nil {
			return Manifest{}, fmt.Errorf("%w: invalid manifest JSON/YAML: %w", domain.ErrInvalidInput, yErr)
		}
	}
	if m.SchemaVersion != SupportedSchemaVersion {
		return Manifest{}, fmt.Errorf("%w: unsupported manifest schema_version %d", domain.ErrInvalidInput, m.SchemaVersion)
	}

	return m, nil
}

func loadYAMLDirFromRoot(root *os.Root, dir string, tier DefinitionTier, dst map[string]LoadedDefinition) {
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return
	}

	for _, e := range entries {
		if e.IsDir() || !isYAMLFile(e.Name()) || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		rel := path.Join(dir, e.Name())
		lstat, lErr := root.Lstat(rel)
		if lErr != nil || lstat.Mode()&os.ModeSymlink != 0 || lstat.Size() > MaxDefinitionBytes {
			continue
		}
		raw, rErr := fs.ReadFile(root.FS(), rel)
		if rErr != nil {
			continue
		}
		if def, pErr := ParseDefinition(raw); pErr == nil {
			dst[def.ID] = LoadedDefinition{Def: def, Tier: tier, RawYAML: string(raw)}
		}
	}
}

func isYAMLFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

func tierOrder(t DefinitionTier) int {
	switch t {
	case TierCustom:
		return 0
	case TierSynced:
		return 1
	case TierEmbedded:
		return 2
	default:
		return 3
	}
}
