package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// HistoryEvent records grabbed, downloaded, imported, upgraded, failed, and deleted chapter events.
type HistoryEvent struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (HistoryEvent) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the HistoryEvent entity.
func (HistoryEvent) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.UUID("chapter_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.UUID("volume_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.Enum("event_type").
			Values("grabbed", "downloaded", "imported", "upgraded", "failed", "deleted"),
		field.String("release_title").
			Default(""),
		field.String("source_name").
			Default(""),
		field.String("quality_tier").
			Default(""),
		field.String("language_code").
			Default("en"),
		field.JSON("details_json", map[string]any{}).
			Optional(),
		field.Time("occurred_at").
			Default(time.Now),
	}
}

// Edges of the HistoryEvent entity.
func (HistoryEvent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("history_events").
			Field("series_id").
			Unique().
			Required(),
		edge.From("chapter", Chapter.Type).
			Ref("history_events").
			Field("chapter_id").
			Unique(),
		edge.From("volume", Volume.Type).
			Ref("history_events").
			Field("volume_id").
			Unique(),
	}
}

// Indexes of the HistoryEvent entity.
func (HistoryEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "occurred_at"),
		index.Fields("event_type"),
	}
}
