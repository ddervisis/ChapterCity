package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// SeriesSourceLink maps a Series to a specific direct scanlator Indexer's remote identifier.
type SeriesSourceLink struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (SeriesSourceLink) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the SeriesSourceLink entity.
func (SeriesSourceLink) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.UUID("indexer_id", uuid.UUID{}),
		field.String("remote_id").
			NotEmpty(),
		field.String("remote_url").
			Default(""),
		field.Int("season_chapter_offset").
			Default(0),
	}
}

// Edges of the SeriesSourceLink entity.
func (SeriesSourceLink) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("source_links").
			Field("series_id").
			Unique().
			Required(),
		edge.From("indexer", Indexer.Type).
			Ref("source_links").
			Field("indexer_id").
			Unique().
			Required(),
	}
}

// Indexes of the SeriesSourceLink entity.
func (SeriesSourceLink) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "indexer_id").Unique(),
	}
}
