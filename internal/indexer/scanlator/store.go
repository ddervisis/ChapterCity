package scanlator

import (
	"context"
	"crypto/sha256"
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

const (
	maxManifestBytes     = 2 << 20 // 2 MiB manifest cap
	maxSyncedDefinitions = 200
	selectionFilename    = "selected.json"
)

// Manifest describes a remote HTTP index of verified YAML scanlator definitions (ADR 0009).
type Manifest struct {
	SchemaVersion int             `json:"schema_version" yaml:"schema_version"`
	Definitions   []ManifestEntry `json:"definitions" yaml:"definitions"`
}

// ManifestEntry describes one remote YAML file with its mandatory SHA-256 checksum
// and optional display metadata used by the Settings -> Indexers source picker.
type ManifestEntry struct {
	ID          string `json:"id" yaml:"id"`
	Name        string `json:"name,omitempty" yaml:"name,omitempty"`
	Version     string `json:"version,omitempty" yaml:"version,omitempty"`
	Language    string `json:"language,omitempty" yaml:"language,omitempty"`
	NSFW        bool   `json:"nsfw,omitempty" yaml:"nsfw,omitempty"`
	BaseURL     string `json:"base_url,omitempty" yaml:"base_url,omitempty"`
	Preset      string `json:"preset,omitempty" yaml:"preset,omitempty"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	URL         string `json:"url" yaml:"url"`
	SHA256      string `json:"sha256" yaml:"sha256"`
}

// DisplayName returns the entry's human-friendly name, falling back to its ID.
func (e ManifestEntry) DisplayName() string {
	if strings.TrimSpace(e.Name) != "" {
		return strings.TrimSpace(e.Name)
	}
	return strings.TrimSpace(e.ID)
}

// SelectionConfig persists which remote manifest definition IDs should be synced.
// When FilterEnabled is false (default before the user saves a selection), all entries sync.
type SelectionConfig struct {
	FilterEnabled bool     `json:"filter_enabled"`
	SelectedIDs   []string `json:"selected_ids"`
}

// SyncResult summarizes one remote or local manifest synchronization run.
type SyncResult struct {
	Synced           int
	Added            []string
	Updated          []string
	Removed          int
	RemovedNames     []string
	ShadowedByCustom []string
	Unchanged        int
	Skipped          int
	Warnings         []string
}

const maxSummaryNames = 4

// FormatSummary builds a concise human-readable summary shared by UI toasts and System -> Tasks logs.
func (r *SyncResult) FormatSummary() string {
	if r == nil {
		return "No definitions synced."
	}

	var parts []string
	if len(r.Added) > 0 {
		parts = append(parts, "added "+formatSummaryNames(r.Added, maxSummaryNames))
	}
	if len(r.Updated) > 0 {
		parts = append(parts, "updated "+formatSummaryNames(r.Updated, maxSummaryNames))
	}
	if len(r.RemovedNames) > 0 {
		parts = append(parts, "removed "+formatSummaryNames(r.RemovedNames, maxSummaryNames))
	} else if r.Removed > 0 {
		parts = append(parts, fmt.Sprintf("removed %d", r.Removed))
	}
	if r.Skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", r.Skipped))
	}

	var msg string
	switch {
	case len(parts) == 0 && r.Unchanged > 0:
		msg = fmt.Sprintf("All %d definition(s) already up to date.", r.Unchanged)
	case len(parts) == 0:
		msg = "No definitions synced."
	default:
		msg = "Definitions synced: " + strings.Join(parts, "; ")
		if r.Unchanged > 0 {
			msg += fmt.Sprintf(" (%d unchanged)", r.Unchanged)
		}
		msg += "."
	}

	if len(r.ShadowedByCustom) > 0 {
		msg += " Note: " + formatSummaryNames(r.ShadowedByCustom, maxSummaryNames) + " overridden by custom YAML."
	}

	return msg
}

func formatSummaryNames(names []string, capN int) string {
	if len(names) <= capN || capN <= 0 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:capN], ", "), len(names)-capN)
}

// Store manages the 2-tier YAML scanlator definition hierarchy strictly confined under
// `<configDir>/sources/{custom,synced}/` via os.Root: custom > synced.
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

// Reload rescans /config/sources/synced/ and /config/sources/custom/
// with strict precedence: custom > synced.
func (s *Store) Reload() error {
	loaded := make(map[string]LoadedDefinition)

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return fmt.Errorf("open sources root %q: %w", s.sourcesDir, err)
	}
	defer func() { _ = root.Close() }()

	// Tier 2: synced remote/local manifest definitions.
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

// GetSelection reads /config/sources/selected.json via os.Root.
// When the file does not exist yet, FilterEnabled is false so all manifest entries sync.
func (s *Store) GetSelection() (SelectionConfig, error) {
	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return SelectionConfig{}, fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	raw, err := root.ReadFile(selectionFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SelectionConfig{}, nil
		}
		return SelectionConfig{}, fmt.Errorf("read manifest selection: %w", err)
	}

	var cfg SelectionConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return SelectionConfig{}, fmt.Errorf("parse manifest selection: %w", err)
	}

	return cfg, nil
}

// SaveSelection atomically persists the user's chosen remote definition IDs under /config/sources/selected.json.
func (s *Store) SaveSelection(ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	clean := make([]string, 0, len(ids))
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if !validDefinitionIDRE.MatchString(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	slices.Sort(clean)

	payload, err := json.MarshalIndent(SelectionConfig{
		FilterEnabled: true,
		SelectedIDs:   clean,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest selection: %w", err)
	}

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := media.WriteAtomicBytesRoot(root, selectionFilename, append(payload, '\n')); err != nil {
		return fmt.Errorf("write manifest selection: %w", err)
	}

	return nil
}

// ValidateManifestLocation checks that raw is either a valid http(s) URL or a local filesystem path / file:// URI.
func ValidateManifestLocation(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("%w: manifest location is required", domain.ErrInvalidInput)
	}
	if _, _, isLocal, err := resolveLocalManifestPath(s); err != nil {
		return err
	} else if isLocal {
		return nil
	}
	return domain.ValidateHTTPURL(s)
}

func parseLocalManifestCandidate(raw string) (pathStr string, isLocal bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, fmt.Errorf("%w: manifest location is required", domain.ErrInvalidInput)
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "file://") {
		u, pErr := url.Parse(s)
		if pErr != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
			return "", true, fmt.Errorf("%w: invalid file:// manifest path", domain.ErrInvalidInput)
		}
		return u.Path, true, nil
	}
	if strings.Contains(s, "://") {
		return "", false, nil
	}
	return s, true, nil
}

func resolveLocalManifestPath(raw string) (dir, file string, isLocal bool, err error) {
	pathStr, isLocal, err := parseLocalManifestCandidate(raw)
	if err != nil || !isLocal {
		return "", "", isLocal, err
	}
	if strings.ContainsRune(pathStr, '\x00') {
		return "", "", true, fmt.Errorf("%w: invalid manifest path", domain.ErrInvalidInput)
	}
	cleaned := filepath.Clean(pathStr)
	if cleaned == "" || cleaned == "." {
		return "", "", true, fmt.Errorf("%w: invalid manifest path", domain.ErrInvalidInput)
	}
	if info, sErr := os.Stat(cleaned); sErr == nil && info.IsDir() {
		cleaned = filepath.Join(cleaned, "manifest.json")
	}

	return filepath.Dir(cleaned), filepath.Base(cleaned), true, nil
}

// FetchManifest downloads or reads (via os.Root for local paths) and parses a JSON/YAML manifest without mutating disk.
func (s *Store) FetchManifest(ctx context.Context, manifestURL string) (Manifest, error) {
	cleanLoc := strings.TrimSpace(manifestURL)
	if err := ValidateManifestLocation(cleanLoc); err != nil {
		return Manifest{}, err
	}

	rawManifest, err := s.readManifestBytes(ctx, cleanLoc)
	if err != nil {
		return Manifest{}, fmt.Errorf("fetch manifest: %w", err)
	}

	manifest, err := parseManifest(rawManifest)
	if err != nil {
		return Manifest{}, err
	}
	if len(manifest.Definitions) > maxSyncedDefinitions {
		return Manifest{}, fmt.Errorf("%w: manifest exceeds max %d definitions", domain.ErrInvalidInput, maxSyncedDefinitions)
	}

	return manifest, nil
}

func (s *Store) readManifestBytes(ctx context.Context, cleanLoc string) ([]byte, error) {
	dir, file, isLocal, err := resolveLocalManifestPath(cleanLoc)
	if err != nil {
		return nil, err
	}
	if !isLocal {
		return s.fetchBytes(ctx, cleanLoc, maxManifestBytes)
	}

	manifestRoot, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open local manifest dir %q: %w", dir, err)
	}
	defer func() { _ = manifestRoot.Close() }()

	return readRootBytesBounded(manifestRoot, file, maxManifestBytes)
}

func readRootBytesBounded(root *os.Root, relPath string, maxBytes int64) ([]byte, error) {
	f, err := root.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d byte cap", maxBytes)
	}
	return data, nil
}

// SyncManifest loads a remote HTTP(S) or local os.Root-confined JSON/YAML manifest, verifies each selected entry's
// SHA-256 digest and YAML schema, and atomically updates /config/sources/synced/ without touching /config/sources/custom/.
// Transient download/checksum failures skip updating that file without pruning a previously valid synced copy.
func (s *Store) SyncManifest(ctx context.Context, manifestURL string) (*SyncResult, error) {
	cleanLoc := strings.TrimSpace(manifestURL)
	manifest, err := s.FetchManifest(ctx, cleanLoc)
	if err != nil {
		return nil, err
	}

	manifestBase, manifestRoot, err := openManifestSource(cleanLoc)
	if err != nil {
		return nil, err
	}
	if manifestRoot != nil {
		defer func() { _ = manifestRoot.Close() }()
	}

	sel, err := s.GetSelection()
	if err != nil {
		return nil, err
	}
	allowed := makeSelectionSet(sel)

	root, err := os.OpenRoot(s.sourcesDir)
	if err != nil {
		return nil, fmt.Errorf("open sources root: %w", err)
	}
	defer func() { _ = root.Close() }()

	res := &SyncResult{}
	keep := make(map[string]struct{}, len(manifest.Definitions))

	for _, entry := range manifest.Definitions {
		cleanID := strings.TrimSpace(entry.ID)
		if sel.FilterEnabled {
			if _, ok := allowed[cleanID]; !ok {
				continue
			}
		}
		if validDefinitionIDRE.MatchString(cleanID) {
			// Retain existing synced file if declared and selected so transient errors never delete healthy cached definitions.
			keep[cleanID+".yaml"] = struct{}{}
		}
		if err := s.syncOneEntry(ctx, root, manifestBase, manifestRoot, entry, res); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", entry.ID, err))
			res.Skipped++
		}
	}

	res.RemovedNames = pruneRemovedSyncedFiles(root, keep)
	res.Removed = len(res.RemovedNames)
	if err := s.Reload(); err != nil {
		return res, err
	}

	return res, nil
}

func openManifestSource(cleanLoc string) (*url.URL, *os.Root, error) {
	dir, _, isLocal, err := resolveLocalManifestPath(cleanLoc)
	if err != nil {
		return nil, nil, err
	}
	if isLocal {
		manifestRoot, oErr := os.OpenRoot(dir)
		if oErr != nil {
			return nil, nil, fmt.Errorf("open local manifest dir %q: %w", dir, oErr)
		}
		return nil, manifestRoot, nil
	}
	u, err := url.Parse(cleanLoc)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid manifest URL", domain.ErrInvalidInput)
	}
	return u, nil, nil
}

func makeSelectionSet(sel SelectionConfig) map[string]struct{} {
	if !sel.FilterEnabled {
		return nil
	}
	allowed := make(map[string]struct{}, len(sel.SelectedIDs))
	for _, id := range sel.SelectedIDs {
		allowed[strings.TrimSpace(id)] = struct{}{}
	}
	return allowed
}

func (s *Store) syncOneEntry(ctx context.Context, root *os.Root, manifestBase *url.URL, manifestRoot *os.Root, entry ManifestEntry, res *SyncResult) error {
	cleanID := strings.TrimSpace(entry.ID)
	if !validDefinitionIDRE.MatchString(cleanID) {
		return fmt.Errorf("invalid id %q", entry.ID)
	}

	wantHash := strings.ToLower(strings.TrimSpace(entry.SHA256))
	if len(wantHash) != 64 {
		return errors.New("missing or invalid sha256 digest")
	}

	filename := cleanID + ".yaml"
	syncedRel := path.Join("synced", filename)
	existed, upToDate := checkExistingSyncedEntry(root, syncedRel, cleanID, wantHash)
	if upToDate {
		res.Unchanged++
		res.Synced++
		return nil
	}

	rawYAML, err := s.readEntryBytes(ctx, manifestBase, manifestRoot, entry.URL)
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
	if def.ID != cleanID {
		return fmt.Errorf("yaml id %q does not match manifest id %q", def.ID, cleanID)
	}

	if err := media.WriteAtomicBytesRoot(root, syncedRel, rawYAML); err != nil {
		return err
	}

	displayName := strings.TrimSpace(def.Name)
	if displayName == "" {
		displayName = entry.DisplayName()
	}
	if existed {
		res.Updated = append(res.Updated, displayName)
	} else {
		res.Added = append(res.Added, displayName)
	}
	if _, statErr := root.Stat(path.Join("custom", filename)); statErr == nil {
		res.ShadowedByCustom = append(res.ShadowedByCustom, displayName)
	}

	res.Synced++
	return nil
}

func checkExistingSyncedEntry(root *os.Root, syncedRel, expectedID, wantHash string) (existed, upToDate bool) {
	existingBytes, err := readRootBytesBounded(root, syncedRel, MaxDefinitionBytes)
	if err != nil {
		return false, false
	}
	sum := sha256.Sum256(existingBytes)
	if hex.EncodeToString(sum[:]) != wantHash {
		return true, false
	}
	def, parseErr := ParseDefinition(existingBytes)
	if parseErr != nil || def.ID != expectedID {
		return true, false
	}
	return true, true
}

func (s *Store) readEntryBytes(ctx context.Context, manifestBase *url.URL, manifestRoot *os.Root, entryRef string) ([]byte, error) {
	ref := strings.TrimSpace(entryRef)
	lower := strings.ToLower(ref)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s.fetchBytes(ctx, ref, MaxDefinitionBytes)
	}
	if manifestRoot != nil {
		rel := strings.TrimPrefix(ref, "./")
		return readRootBytesBounded(manifestRoot, rel, MaxDefinitionBytes)
	}
	if manifestBase == nil {
		return nil, errors.New("missing manifest base URL")
	}
	return s.fetchBytes(ctx, resolveRelativeURL(manifestBase.String(), ref), MaxDefinitionBytes)
}

func pruneRemovedSyncedFiles(root *os.Root, keep map[string]struct{}) []string {
	entries, err := fs.ReadDir(root.FS(), "synced")
	if err != nil {
		return nil
	}

	var removed []string
	for _, e := range entries {
		if e.IsDir() || !isYAMLFile(e.Name()) {
			continue
		}
		if _, ok := keep[e.Name()]; !ok {
			relPath := path.Join("synced", e.Name())
			name := strings.TrimSuffix(strings.TrimSuffix(e.Name(), ".yaml"), ".yml")
			if raw, rErr := readRootBytesBounded(root, relPath, MaxDefinitionBytes); rErr == nil {
				if def, pErr := ParseDefinition(raw); pErr == nil && strings.TrimSpace(def.Name) != "" {
					name = strings.TrimSpace(def.Name)
				}
			}
			if err := root.Remove(relPath); err == nil {
				removed = append(removed, name)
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
	default:
		return 2
	}
}
