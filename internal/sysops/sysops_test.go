package sysops_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/config"
	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
	"github.com/ddervisis/ChapterCity/internal/sysops"
	"github.com/ddervisis/ChapterCity/internal/version"
)

func TestBackupRestoreDrillHealthAndLogs(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfgDir := t.TempDir()
	dbPath := filepath.Join(cfgDir, "chaptercity.db")
	store, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}

	libSvc, err := library.NewService(ctx, store, nil, nil, nil)
	if err != nil {
		t.Fatalf("library.NewService: %v", err)
	}
	qps, _ := libSvc.ListQualityProfiles(ctx)
	mangaDir := filepath.Join(t.TempDir(), "manga")
	if err := os.MkdirAll(mangaDir, 0o750); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	lib, err := libSvc.CreateLibrary(ctx, library.CreateInput{
		Name:                  "Manga",
		RootPath:              mangaDir,
		DefaultQualityProfile: qps[0].ID,
	})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	// Remove directory afterward to exercise missing-root health detection.
	_ = os.RemoveAll(mangaDir)

	logStore, err := sysops.NewLogStore(cfgDir)
	if err != nil {
		t.Fatalf("NewLogStore: %v", err)
	}
	t.Cleanup(func() { _ = logStore.Close() })

	assertLogStoreFiltering(t, logStore)

	cfg := &config.Config{ConfigDir: cfgDir}
	cfg.Auth.Method = domain.AuthNone
	svc := sysops.NewService(cfg, store, logStore)

	// Health inspection detects missing library root folder before it is created.
	status := svc.InspectStatus(ctx, nil, "localhost:8080", "")
	if status.AppVersion != version.Version {
		t.Fatalf("InspectStatus().AppVersion = %q, want %q", status.AppVersion, version.Version)
	}
	if len(status.HealthIssues) == 0 || !strings.Contains(status.HealthIssues[0].Message, "missing") {
		t.Fatalf("expected missing library root health issue, got %+v", status.HealthIssues)
	}

	assertBackupRestoreDrill(t, svc, libSvc, store, lib.ID, cfgDir, dbPath)

	rawLog, err := svc.ReadLogFile()
	if err != nil || !bytes.Contains(rawLog, []byte("sample warning")) {
		t.Fatalf("ReadLogFile = %q, err=%v", string(rawLog), err)
	}
}

func assertLogStoreFiltering(t *testing.T, logStore *sysops.LogStore) {
	t.Helper()
	_, _ = logStore.Write([]byte(`{"time":"2026-12-25T10:00:00Z","level":"WARN","msg":"sample warning","component":"test"}` + "\n"))
	_, _ = logStore.Write([]byte(`{"time":"2026-12-25T10:00:01Z","level":"INFO","msg":"Incoming request","request":{"path":"/system/logs","query":"level=WARN"}}` + "\n"))
	entries := logStore.RecentEntries("WARN", 10)
	if len(entries) != 1 || entries[0].Message != "sample warning" {
		t.Fatalf("RecentEntries(WARN) = %+v, want only sample warning", entries)
	}
	infoEntries := logStore.RecentEntries("INFO", 10)
	if len(infoEntries) != 1 || !strings.Contains(infoEntries[0].Attrs, "request.query=level=WARN") {
		t.Fatalf("RecentEntries(INFO) = %+v", infoEntries)
	}
}

func assertBackupRestoreDrill(t *testing.T, svc *sysops.Service, libSvc *library.Service, store *db.Store, libID uuid.UUID, cfgDir, dbPath string) {
	t.Helper()
	ctx := t.Context()

	bInfo, err := svc.CreateBackup(ctx, "manual")
	if err != nil || bInfo.SizeBytes == 0 || bInfo.SHA256 == "" {
		t.Fatalf("CreateBackup = %+v, err=%v", bInfo, err)
	}
	list, err := svc.ListBackups()
	if err != nil || len(list) != 1 || list[0].Name != bInfo.Name {
		t.Fatalf("ListBackups = %+v, err=%v", list, err)
	}

	if err := libSvc.DeleteLibrary(ctx, libID); err != nil {
		t.Fatalf("DeleteLibrary: %v", err)
	}
	if err := svc.StageRestoreFromBackup(ctx, bInfo.Name); err != nil {
		t.Fatalf("StageRestoreFromBackup: %v", err)
	}
	// Pre-restore safety snapshot must never overwrite the original backup ZIP even within the same second.
	afterList, err := svc.ListBackups()
	if err != nil || len(afterList) < 2 {
		t.Fatalf("expected original + pre-restore backup ZIPs, got %+v (err=%v)", afterList, err)
	}
	_ = store.Close()

	assertRestoredLibraryPresent(t, cfgDir, dbPath)
}

func assertRestoredLibraryPresent(t *testing.T, cfgDir, dbPath string) {
	t.Helper()
	ctx := t.Context()

	applied, err := sysops.ApplyStagedRestore(ctx, cfgDir, dbPath)
	if err != nil || !applied {
		t.Fatalf("ApplyStagedRestore = (%t, %v), want (true, nil)", applied, err)
	}

	reopened, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen restored db: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	libsAfter, err := reopened.ReadClient().Library.Query().All(ctx)
	if err != nil || len(libsAfter) != 1 || libsAfter[0].Name != "Manga" {
		t.Fatalf("restored DB missing original Manga library: %+v, err=%v", libsAfter, err)
	}
}

func TestStageRestoreRejectsSymlinkAndEntryBomb(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cfgDir := t.TempDir()
	backupDir := filepath.Join(cfgDir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}

	// 1. Symlink inside backups dir pointing outside must be rejected.
	outside := filepath.Join(t.TempDir(), "escape.zip")
	if err := os.WriteFile(outside, []byte("not-a-zip"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(backupDir, "symlink.zip")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	mgr := sysops.NewBackupManager(nil, cfgDir)
	if err := mgr.StageRestoreFromBackup(ctx, "symlink.zip"); err == nil {
		t.Fatal("expected symlink backup to be rejected")
	}

	// 2. Backup ZIP with > 16 entries must be rejected as Zip-Bomb.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range 20 {
		w, err := zw.Create(fmt.Sprintf("extra_%02d.txt", i))
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		_, _ = w.Write([]byte("x"))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "bomb.zip"), buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write bomb.zip: %v", err)
	}
	if err := mgr.StageRestoreFromBackup(ctx, "bomb.zip"); !errors.Is(err, media.ErrZipBomb) {
		t.Fatalf("StageRestoreFromBackup(bomb.zip) = %v, want media.ErrZipBomb", err)
	}
}
