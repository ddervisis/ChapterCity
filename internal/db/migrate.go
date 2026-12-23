package db

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/ddervisis/ChapterCity/migrations"
)

func (s *Store) runMigrations(ctx context.Context) error {
	return s.runMigrationsFS(ctx, migrations.FS)
}

// runMigrationsFS applies versioned Goose SQLite migrations from fsys.
// When an existing migrated database has pending upgrades, it snapshots chaptercity.db
// into <dbDir>/backups/pre-migrate/ via VACUUM INTO before applying schema changes.
func (s *Store) runMigrationsFS(ctx context.Context, fsys fs.FS) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, s.writeDB, fsys)
	if err != nil {
		return fmt.Errorf("init goose migration provider: %w", err)
	}

	hasPending, err := provider.HasPending(ctx)
	if err != nil {
		return fmt.Errorf("check pending sqlite migrations: %w", err)
	}
	if !hasPending {
		return nil
	}

	currentVersion, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("get current sqlite migration version: %w", err)
	}

	// Only snapshot when upgrading an already-initialized database.
	if currentVersion > 0 {
		backupName := fmt.Sprintf("chaptercity_pre_migrate_%s.db", time.Now().UTC().Format("20060102_150405"))
		backupPath := filepath.Join(filepath.Dir(s.path), "backups", "pre-migrate", backupName)
		if backupErr := s.BackupTo(ctx, backupPath); backupErr != nil {
			return fmt.Errorf("create pre-migration safety backup: %w", backupErr)
		}
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply sqlite migrations: %w", err)
	}

	return nil
}
