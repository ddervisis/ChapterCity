package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// SeriesAlias stores alternative titles used for search, matcher lookups, and display-title overrides.
type SeriesAlias struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (SeriesAlias) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the SeriesAlias entity.
func (SeriesAlias) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.String("alias").
			NotEmpty(),
		field.String("alias_normalized").
			NotEmpty(),
		field.Enum("source").
			Values("anilist", "mangadex", "mangaupdates", "provider", "user").
			Default("anilist"),
	}
}

// Edges of the SeriesAlias entity.
func (SeriesAlias) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("aliases").
			Field("series_id").
			Unique().
			Required(),
	}
}

// Indexes of the SeriesAlias entity.
func (SeriesAlias) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "alias_normalized").Unique(),
		index.Fields("alias_normalized"),
	}
}
