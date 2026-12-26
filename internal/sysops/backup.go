package sysops

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // Pure-Go SQLite driver for PRAGMA integrity_check during restore verification.

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent/appsetting"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/version"
)

const (
	backupZipPrefix       = "chaptercity_backup_"
	backupManifestName    = "manifest.json"
	backupDBEntryName     = "chaptercity.db"
	stagedRestoreFilename = "restore_pending.db"
	maxRestoreDBBytes     = 2 << 30 // 2 GiB cap on extracted backup DB
	maxBackupZipEntries   = 16      // Zip-Bomb entry-count cap for backup archives
	defaultSingletonKey   = "default"
)

// BackupManifest is stored inside every backup ZIP alongside chaptercity.db (omitting master.key by design).
type BackupManifest struct {
	AppVersion string    `json:"app_version"`
	CreatedAt  time.Time `json:"created_at"`
	Trigger    string    `json:"trigger"`
	DBSHA256   string    `json:"db_sha256"`
	DBBytes    int64     `json:"db_bytes"`
}

// BackupInfo summarizes one backup ZIP under ${CONFIG_DIR}/backups/.
type BackupInfo struct {
	Name      string    `json:"name"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
	Trigger   string    `json:"trigger"`
	SHA256    string    `json:"sha256,omitempty"`
}

// BackupManager manages SQLite VACUUM INTO ZIP backups, retention pruning, and integrity-checked restores.
type BackupManager struct {
	store     *db.Store
	configDir string
	backupDir string
}

// NewBackupManager constructs a BackupManager rooted strictly at ${configDir}/backups.
func NewBackupManager(store *db.Store, configDir string) *BackupManager {
	return &BackupManager{
		store:     store,
		configDir: configDir,
		backupDir: filepath.Join(configDir, "backups"),
	}
}

// CreateBackup runs SQLite VACUUM INTO into a compacted snapshot, bundles it with a SHA-256 manifest
// into ${CONFIG_DIR}/backups/chaptercity_backup_YYYYMMDD_HHMMSS.zip, and prunes old backups per retention count.
func (m *BackupManager) CreateBackup(ctx context.Context, trigger string) (*BackupInfo, error) {
	if err := os.MkdirAll(m.backupDir, 0o700); err != nil {
		return nil, fmt.Errorf("create backup dir: %w", err)
	}
	cleanTrigger := strings.TrimSpace(trigger)
	if cleanTrigger == "" {
		cleanTrigger = "manual"
	}

	now := time.Now().UTC()
	tmpDir, err := os.MkdirTemp(m.backupDir, ".staging-*")
	if err != nil {
		return nil, fmt.Errorf("create backup staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	snapPath := filepath.Join(tmpDir, backupDBEntryName)
	if err := m.store.BackupTo(ctx, snapPath); err != nil {
		return nil, err
	}

	dbSum, dbSize, err := hashFileSHA256(snapPath)
	if err != nil {
		return nil, fmt.Errorf("hash backup snapshot: %w", err)
	}

	manifest := BackupManifest{
		AppVersion: version.Version,
		CreatedAt:  now,
		Trigger:    cleanTrigger,
		DBSHA256:   dbSum,
		DBBytes:    dbSize,
	}

	backupRoot, err := os.OpenRoot(m.backupDir)
	if err != nil {
		return nil, fmt.Errorf("open backup root: %w", err)
	}
	defer func() { _ = backupRoot.Close() }()

	zipName := uniqueBackupZipName(backupRoot, now, cleanTrigger)
	if err := writeBackupZip(backupRoot, zipName, snapPath, manifest); err != nil {
		return nil, err
	}

	stat, err := backupRoot.Stat(zipName)
	if err != nil {
		return nil, fmt.Errorf("stat backup zip: %w", err)
	}

	m.pruneOldBackups(ctx, backupRoot)

	return &BackupInfo{
		Name:      zipName,
		SizeBytes: stat.Size(),
		CreatedAt: now,
		Trigger:   cleanTrigger,
		SHA256:    dbSum,
	}, nil
}

// ListBackups returns all backup ZIPs in ${CONFIG_DIR}/backups/ ordered newest first.
func (m *BackupManager) ListBackups() ([]BackupInfo, error) {
	if _, err := os.Stat(m.backupDir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	root, err := os.OpenRoot(m.backupDir)
	if err != nil {
		return nil, fmt.Errorf("open backup root: %w", err)
	}
	defer func() { _ = root.Close() }()

	entries, err := os.ReadDir(m.backupDir)
	if err != nil {
		return nil, fmt.Errorf("read backup dir: %w", err)
	}

	var out []BackupInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		bi := BackupInfo{
			Name:      e.Name(),
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().UTC(),
			Trigger:   "manual",
		}
		if mf, mErr := readBackupManifest(root, e.Name()); mErr == nil {
			if !mf.CreatedAt.IsZero() {
				bi.CreatedAt = mf.CreatedAt.UTC()
			}
			if mf.Trigger != "" {
				bi.Trigger = mf.Trigger
			}
			bi.SHA256 = mf.DBSHA256
		}
		out = append(out, bi)
	}

	slices.SortFunc(out, func(a, b BackupInfo) int {
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return 1
		}
		return strings.Compare(b.Name, a.Name)
	})

	return out, nil
}

// OpenBackup opens a validated backup ZIP strictly inside ${CONFIG_DIR}/backups/ for download.
func (m *BackupManager) OpenBackup(name string) (*os.File, os.FileInfo, error) {
	clean, err := validateBackupFilename(name)
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(m.backupDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	defer func() { _ = root.Close() }()

	lstat, err := root.Lstat(clean)
	if err != nil || lstat.IsDir() || lstat.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	f, err := root.Open(clean)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	return f, stat, nil
}

// DeleteBackup removes a backup ZIP strictly inside ${CONFIG_DIR}/backups/.
func (m *BackupManager) DeleteBackup(name string) error {
	clean, err := validateBackupFilename(name)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(m.backupDir)
	if err != nil {
		return fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	defer func() { _ = root.Close() }()

	if err := root.Remove(clean); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: backup not found", domain.ErrNotFound)
		}
		return fmt.Errorf("delete backup: %w", err)
	}
	return nil
}

// StageRestoreFromBackup verifies a backup ZIP (SHA-256 + PRAGMA integrity_check) under os.Root containment,
// takes a pre-restore safety backup, and writes restore_pending.db into ${CONFIG_DIR} for atomic replacement on startup.
func (m *BackupManager) StageRestoreFromBackup(ctx context.Context, name string) error {
	clean, err := validateBackupFilename(name)
	if err != nil {
		return err
	}
	extractedPath, cleanup, err := extractAndVerifyBackupZipRoot(ctx, m.backupDir, clean)
	if err != nil {
		return err
	}
	defer cleanup()

	// Safety snapshot of current DB before staging restore (unique filename prevents same-second overwrite).
	_, _ = m.CreateBackup(ctx, "pre-restore")

	stagedPath := filepath.Join(m.configDir, stagedRestoreFilename)
	if err := copyFileAtomic(extractedPath, stagedPath); err != nil {
		return fmt.Errorf("stage restore db: %w", err)
	}
	return nil
}

// ApplyStagedRestore atomically replaces dbPath with ${configDir}/restore_pending.db if present
// (invoked during startup BEFORE opening SQLite pools).
func ApplyStagedRestore(ctx context.Context, configDir, dbPath string) (bool, error) {
	stagedPath := filepath.Join(configDir, stagedRestoreFilename)
	if _, err := os.Stat(stagedPath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err := verifySQLiteIntegrity(ctx, stagedPath); err != nil {
		_ = os.Remove(stagedPath)
		return false, fmt.Errorf("staged restore failed integrity_check: %w", err)
	}
	if err := replaceSQLiteFile(stagedPath, dbPath); err != nil {
		return false, err
	}
	return true, nil
}

// RestoreFromZipCLI verifies a backup ZIP (SHA-256 + PRAGMA integrity_check) and atomically replaces dbPath
// offline before server startup (used by `chaptercity --restore=<zip>`).
func RestoreFromZipCLI(ctx context.Context, zipPath, dbPath string) error {
	extractedPath, cleanup, err := extractAndVerifyBackupZip(ctx, zipPath)
	if err != nil {
		return err
	}
	defer cleanup()

	return replaceSQLiteFile(extractedPath, dbPath)
}

func replaceSQLiteFile(srcVerifiedDB, dstDBPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstDBPath), 0o700); err != nil {
		return fmt.Errorf("create db dir: %w", err)
	}
	if err := copyFileAtomic(srcVerifiedDB, dstDBPath); err != nil {
		return fmt.Errorf("replace sqlite db: %w", err)
	}
	// Remove stale WAL/SHM sidecars so SQLite opens the restored snapshot cleanly.
	_ = os.Remove(dstDBPath + "-wal")
	_ = os.Remove(dstDBPath + "-shm")
	_ = os.Remove(srcVerifiedDB)
	return nil
}

func uniqueBackupZipName(backupRoot *os.Root, now time.Time, trigger string) string {
	base := backupZipPrefix + now.Format("20060102_150405")
	if trigger == "pre-restore" {
		base = backupZipPrefix + "prerestore_" + now.Format("20060102_150405")
	}
	candidate := base + ".zip"
	if _, err := backupRoot.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	for i := 1; i < 1000; i++ {
		candidate = fmt.Sprintf("%s_%d.zip", base, i)
		if _, err := backupRoot.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return fmt.Sprintf("%s_%d.zip", base, now.UnixNano())
}

func extractAndVerifyBackupZipRoot(ctx context.Context, backupDir, cleanName string) (extractedPath string, cleanup func(), err error) {
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return "", nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}
	defer func() { _ = root.Close() }()

	linfo, err := root.Lstat(cleanName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
		}
		return "", nil, fmt.Errorf("%w: inspect backup zip: %w", domain.ErrInvalidInput, err)
	}
	if !linfo.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%w: backup must be a regular file", domain.ErrInvalidInput)
	}

	f, err := root.Open(cleanName)
	if err != nil {
		return "", nil, fmt.Errorf("%w: open backup zip: %w", domain.ErrInvalidInput, err)
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%w: backup not found", domain.ErrNotFound)
	}

	return extractAndVerifyBackupZipReader(ctx, f, stat.Size())
}

func extractAndVerifyBackupZip(ctx context.Context, zipPath string) (extractedPath string, cleanup func(), err error) {
	f, err := os.Open(zipPath) //nolint:gosec // CLI --restore explicit user-supplied archive path.
	if err != nil {
		return "", nil, fmt.Errorf("%w: open backup zip: %w", domain.ErrInvalidInput, err)
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%w: backup zip must be a regular file", domain.ErrInvalidInput)
	}

	return extractAndVerifyBackupZipReader(ctx, f, stat.Size())
}

func extractAndVerifyBackupZipReader(ctx context.Context, r io.ReaderAt, size int64) (extractedPath string, cleanup func(), err error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return "", nil, fmt.Errorf("%w: open backup zip: %w", domain.ErrInvalidInput, err)
	}

	dbEntry, manifestEntry, err := findBackupZipEntries(zr.File)
	if err != nil {
		return "", nil, err
	}

	tmpDir, err := os.MkdirTemp("", "chaptercity-restore-*")
	if err != nil {
		return "", nil, fmt.Errorf("create restore temp dir: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(tmpDir) }

	extractedPath = filepath.Join(tmpDir, backupDBEntryName)
	gotHash, err := extractLimitedZipFile(dbEntry, extractedPath, maxRestoreDBBytes)
	if err != nil {
		cleanup()
		return "", nil, err
	}

	if manifestEntry != nil {
		if mf, mErr := decodeZipManifest(manifestEntry); mErr == nil && mf.DBSHA256 != "" && !strings.EqualFold(mf.DBSHA256, gotHash) {
			cleanup()
			return "", nil, fmt.Errorf("%w: backup SHA-256 mismatch (archive corrupted)", domain.ErrInvalidInput)
		}
	}

	if err := verifySQLiteIntegrity(ctx, extractedPath); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("%w: backup failed SQLite PRAGMA integrity_check: %w", domain.ErrInvalidInput, err)
	}

	return extractedPath, cleanup, nil
}

func findBackupZipEntries(files []*zip.File) (dbEntry, manifestEntry *zip.File, err error) {
	if len(files) > maxBackupZipEntries {
		return nil, nil, fmt.Errorf("%w: backup zip exceeds %d entry limit", media.ErrZipBomb, maxBackupZipEntries)
	}
	for _, f := range files {
		cleanName, vErr := media.ValidateArchiveEntryPath(f.Name)
		if vErr != nil {
			return nil, nil, fmt.Errorf("%w: %w", domain.ErrInvalidInput, vErr)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, nil, fmt.Errorf("%w: symlink rejected in backup zip", domain.ErrInvalidInput)
		}
		switch cleanName {
		case backupDBEntryName:
			dbEntry = f
		case backupManifestName:
			manifestEntry = f
		}
	}
	if dbEntry == nil {
		return nil, nil, fmt.Errorf("%w: backup zip missing %s", domain.ErrInvalidInput, backupDBEntryName)
	}
	return dbEntry, manifestEntry, nil
}

// verifySQLiteIntegrity opens candidateDB read-only and executes SQLite PRAGMA integrity_check.
// Raw SQL is used because Ent cannot express SQLite's PRAGMA integrity_check diagnostic statement.
func verifySQLiteIntegrity(ctx context.Context, candidateDB string) error {
	dsn := "file:" + filepath.ToSlash(candidateDB) + "?_pragma=query_only(ON)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	var res string
	if err := conn.QueryRowContext(ctx, "PRAGMA integrity_check;").Scan(&res); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(res), "ok") {
		return fmt.Errorf("integrity_check returned %q", res)
	}
	return nil
}

func (m *BackupManager) pruneOldBackups(ctx context.Context, backupRoot *os.Root) {
	retention := 10
	if row, err := m.store.ReadClient().AppSetting.Query().
		Where(appsetting.SingletonKeyEQ(defaultSingletonKey)).
		Only(ctx); err == nil && row.BackupRetentionCount > 0 {
		retention = row.BackupRetentionCount
	}

	list, err := m.ListBackups()
	if err != nil || len(list) <= retention {
		return
	}
	for _, old := range list[retention:] {
		_ = backupRoot.Remove(old.Name)
	}
}

func writeBackupZip(backupRoot *os.Root, zipName, snapPath string, manifest BackupManifest) error {
	return media.WriteAtomicRoot(backupRoot, zipName, func(w io.Writer) error {
		zw := zip.NewWriter(w)

		mfBytes, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			_ = zw.Close()
			return err
		}
		mw, err := zw.Create(backupManifestName)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if _, err := mw.Write(mfBytes); err != nil {
			_ = zw.Close()
			return err
		}

		src, err := os.Open(snapPath) //nolint:gosec // snapPath is inside internal temp staging dir.
		if err != nil {
			_ = zw.Close()
			return err
		}
		defer func() { _ = src.Close() }()

		dw, err := zw.Create(backupDBEntryName)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if _, err := io.Copy(dw, src); err != nil {
			_ = zw.Close()
			return err
		}

		return zw.Close()
	})
}

func readBackupManifest(root *os.Root, zipName string) (*BackupManifest, error) {
	f, err := root.Open(zipName)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return nil, err
	}
	for _, entry := range zr.File {
		if entry.Name == backupManifestName {
			return decodeZipManifest(entry)
		}
	}
	return nil, errors.New("manifest not found")
}

func decodeZipManifest(entry *zip.File) (*BackupManifest, error) {
	rc, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	var mf BackupManifest
	if err := json.NewDecoder(io.LimitReader(rc, 64<<10)).Decode(&mf); err != nil {
		return nil, err
	}
	return &mf, nil
}

func extractLimitedZipFile(entry *zip.File, dstPath string, limit int64) (string, error) {
	rc, err := entry.Open()
	if err != nil {
		return "", fmt.Errorf("open backup entry: %w", err)
	}
	defer func() { _ = rc.Close() }()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // dstPath is inside temp dir.
	if err != nil {
		return "", err
	}

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(rc, limit+1))
	closeErr := dst.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > limit {
		return "", fmt.Errorf("%w: backup db exceeds %d byte cap", media.ErrZipBomb, limit)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFileSHA256(p string) (string, int64, error) {
	f, err := os.Open(p) //nolint:gosec // caller-created staging file.
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFileAtomic(srcPath, dstPath string) error {
	src, err := os.Open(srcPath) //nolint:gosec // internal restore file copy.
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	tmp := dstPath + ".tmp"
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // atomic sibling temp.
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dstPath)
}

func validateBackupFilename(name string) (string, error) {
	clean := path.Base(strings.TrimSpace(name))
	if clean == "" || clean == "." || clean == ".." || clean != strings.TrimSpace(name) || !strings.HasSuffix(strings.ToLower(clean), ".zip") {
		return "", fmt.Errorf("%w: invalid backup filename", domain.ErrInvalidInput)
	}
	return clean, nil
}
