package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// Command persists durable Servarr-style background tasks in SQLite.
type Command struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Command) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Command entity.
func (Command) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("name").
			Values(
				"RssSync",
				"RefreshSeries",
				"DiskScan",
				"SeriesSearch",
				"ChapterSearch",
				"VolumeSearch",
				"BackupDatabase",
				"CheckHealth",
				"Housekeeping",
				"SyncDefinitions",
				"LibraryImport",
			),
		field.Enum("lane").
			Values("metadata", "indexer", "library"),
		field.String("dedup_key").
			Default(""),
		field.JSON("body_json", map[string]any{}).
			Optional(),
		field.Enum("status").
			Values("queued", "started", "completed", "failed", "aborted").
			Default("queued"),
		field.String("message").
			Default(""),
		field.Time("started_at").
			Optional().
			Nillable(),
		field.Time("ended_at").
			Optional().
			Nillable(),
	}
}

// Indexes of the Command entity.
func (Command) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("status", "lane"),
		index.Fields("dedup_key"),
	}
}
