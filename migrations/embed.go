// Package migrations embeds versioned Atlas SQLite SQL migrations in Goose format.
package migrations

import "embed"

// FS holds the embedded SQL migration files applied on startup via Goose.
//
//go:embed *.sql
var FS embed.FS
