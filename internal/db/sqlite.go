// Package db manages Chapter City's pure-Go SQLite split Write/Read pools, Ent clients,
// embedded Goose migrations, and SQLite online backups (VACUUM INTO).
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite" // Pure-Go SQLite driver (CGO_ENABLED=0).

	"github.com/ddervisis/ChapterCity/internal/ent"
)

const (
	minReadConns = 4
	dbDirMode    = 0o700
	backupMode   = 0o600
)

// Store owns the split Write (single-writer, _txlock=immediate) and Read (WAL concurrent query_only)
// SQLite pools and their paired Ent ORM clients.
type Store struct {
	path        string
	writeDB     *sql.DB
	readDB      *sql.DB
	writeClient *ent.Client
	readClient  *ent.Client
}

// Open initializes the SQLite database at dbPath with WAL mode, split Write/Read pools,
// Ent ORM clients, and applies embedded versioned SQLite migrations (with pre-migration safety backup).
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("sqlite db path cannot be empty")
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), dbDirMode); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	writeDB, err := sql.Open("sqlite", buildDSN(dbPath, true))
	if err != nil {
		return nil, fmt.Errorf("open sqlite write pool: %w", err)
	}
	// Single writer + _txlock=immediate prevents SQLITE_BUSY lock-upgrade failures.
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	writeDB.SetConnMaxLifetime(0)

	if err := writeDB.PingContext(ctx); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("ping sqlite write pool: %w", err)
	}

	// SQLite-only pragma not expressible in Ent: persist WAL mode before opening read-only pool.
	if _, err := writeDB.ExecContext(ctx, "PRAGMA journal_mode = WAL;"); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("enable sqlite WAL mode: %w", err)
	}

	readDB, err := sql.Open("sqlite", buildDSN(dbPath, false))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open sqlite read pool: %w", err)
	}

	readConns := max(minReadConns, runtime.NumCPU())
	readDB.SetMaxOpenConns(readConns)
	readDB.SetMaxIdleConns(readConns)
	readDB.SetConnMaxLifetime(5 * time.Minute)
	readDB.SetConnMaxIdleTime(time.Minute)

	if err := readDB.PingContext(ctx); err != nil {
		_ = readDB.Close()
		_ = writeDB.Close()
		return nil, fmt.Errorf("ping sqlite read pool: %w", err)
	}

	store := &Store{
		path:        dbPath,
		writeDB:     writeDB,
		readDB:      readDB,
		writeClient: ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, writeDB))),
		readClient:  ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, readDB))),
	}

	if err := store.runMigrations(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}

	return store, nil
}

// WriteClient returns the Ent ORM client backed by the single-writer _txlock=immediate pool.
func (s *Store) WriteClient() *ent.Client {
	return s.writeClient
}

// ReadClient returns the Ent ORM client backed by the concurrent read-only WAL pool.
func (s *Store) ReadClient() *ent.Client {
	return s.readClient
}

// Write returns the raw write *sql.DB, reserved strictly for SQLite-only features Ent cannot express
// (VACUUM INTO backups, FTS5, and connection pragmas).
func (s *Store) Write() *sql.DB {
	return s.writeDB
}

// Read returns the raw read *sql.DB, reserved strictly for SQLite-only features Ent cannot express
// (FTS5 full-text search and diagnostic pragmas).
func (s *Store) Read() *sql.DB {
	return s.readDB
}

// Path returns the filesystem path of the SQLite database file.
func (s *Store) Path() string {
	return s.path
}

// BackupTo creates a consistent, compacted online SQLite snapshot at destPath using VACUUM INTO.
// Raw parameterized SQL is used because Ent cannot express SQLite's VACUUM INTO statement.
func (s *Store) BackupTo(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), dbDirMode); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}

	if _, err := s.writeDB.ExecContext(ctx, "VACUUM INTO ?", destPath); err != nil {
		return fmt.Errorf("sqlite VACUUM INTO %q: %w", destPath, err)
	}

	if err := os.Chmod(destPath, backupMode); err != nil {
		return fmt.Errorf("chmod backup %q: %w", destPath, err)
	}

	return nil
}

// HealthCheck implements do.HealthcheckerWithContext for /readyz probes.
func (s *Store) HealthCheck(ctx context.Context) error {
	if err := s.writeDB.PingContext(ctx); err != nil {
		return fmt.Errorf("sqlite write pool unhealthy: %w", err)
	}

	if err := s.readDB.PingContext(ctx); err != nil {
		return fmt.Errorf("sqlite read pool unhealthy: %w", err)
	}

	return nil
}

// Shutdown implements do.ShutdownerWithContextAndError, checkpointing WAL before closing pools.
func (s *Store) Shutdown(ctx context.Context) error {
	var errs []error

	if s.readClient != nil {
		if err := s.readClient.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close sqlite read client: %w", err))
		}
	}

	if s.writeDB != nil {
		// SQLite-only pragma not expressible in Ent: truncate WAL cleanly on orderly shutdown.
		if _, err := s.writeDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
			errs = append(errs, fmt.Errorf("checkpoint sqlite WAL: %w", err))
		}
	}

	if s.writeClient != nil {
		if err := s.writeClient.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close sqlite write client: %w", err))
		}
	}

	return errors.Join(errs...)
}

// Close closes both pools using a bounded background context.
func (s *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return s.Shutdown(ctx)
}

func buildDSN(dbPath string, writable bool) string {
	base := "file:" + filepath.ToSlash(dbPath)
	pragmas := []string{
		"_pragma=journal_mode(WAL)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=busy_timeout(5000)",
		"_pragma=foreign_keys(ON)",
		"_pragma=temp_store(MEMORY)",
		"_pragma=cache_size(-16000)",
	}

	if writable {
		pragmas = append(pragmas, "_txlock=immediate")
	} else {
		pragmas = append(pragmas, "_pragma=query_only(ON)")
	}

	return base + "?" + strings.Join(pragmas, "&")
}
