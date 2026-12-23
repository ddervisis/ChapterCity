package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// Chapter represents a canonical chapter entry belonging to a Series (and optionally a Volume).
type Chapter struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Chapter) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Chapter entity.
func (Chapter) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.UUID("volume_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.Enum("chapter_kind").
			Values(
				string(domain.ChapterKindMain),
				string(domain.ChapterKindExtra),
				string(domain.ChapterKindPrologue),
				string(domain.ChapterKindOneshot),
			).
			Default(string(domain.ChapterKindMain)),
		field.Float("number_numeric"),
		field.String("number_display").
			NotEmpty(),
		field.String("title").
			Default(""),
		field.Bool("monitored").
			Default(true),
		field.Time("released_at").
			Optional().
			Nillable(),
		field.Enum("metadata_source").
			Values(
				string(domain.MetadataSourceMangaDex),
				string(domain.MetadataSourceMangaUpdates),
				string(domain.MetadataSourceProvider),
				string(domain.MetadataSourceDisk),
			).
			Default(string(domain.MetadataSourceMangaDex)),
		field.UUID("media_file_id", uuid.UUID{}).
			Optional().
			Nillable(),
	}
}

// Edges of the Chapter entity.
func (Chapter) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("chapters").
			Field("series_id").
			Unique().
			Required(),
		edge.From("volume", Volume.Type).
			Ref("chapters").
			Field("volume_id").
			Unique(),
		edge.From("media_file", MediaFile.Type).
			Ref("chapters").
			Field("media_file_id").
			Unique(),
		edge.To("tracked_downloads", TrackedDownload.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
		edge.To("history_events", HistoryEvent.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

// Indexes of the Chapter entity.
func (Chapter) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "chapter_kind", "number_numeric").Unique(),
		index.Fields("series_id", "monitored"),
		index.Fields("volume_id"),
		index.Fields("media_file_id"),
	}
}
