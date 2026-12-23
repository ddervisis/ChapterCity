package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// Volume groups canonical chapters belonging to a tankobon or collected volume.
type Volume struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Volume) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Volume entity.
func (Volume) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.Float("volume_number"),
		field.String("volume_display").
			NotEmpty(),
		field.String("title").
			Default(""),
		field.Bool("monitored").
			Default(true),
		field.Time("release_date").
			Optional().
			Nillable(),
	}
}

// Edges of the Volume entity.
func (Volume) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("volumes").
			Field("series_id").
			Unique().
			Required(),
		edge.To("chapters", Chapter.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
		edge.To("tracked_downloads", TrackedDownload.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
		edge.To("history_events", HistoryEvent.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

// Indexes of the Volume entity.
func (Volume) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "volume_number").Unique(),
	}
}
