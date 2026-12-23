package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// Library maps a named collection (e.g. Manga, Manhwa, Webtoons) to a root directory on disk.
type Library struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Library) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Library entity.
func (Library) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.String("root_path").
			NotEmpty().
			Unique(),
		field.UUID("default_quality_profile_id", uuid.UUID{}),
		field.UUID("default_release_profile_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.String("naming_template").
			Default("{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz"),
		field.String("volume_naming_template").
			Default("{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz"),
		field.Bool("transcode_webp").
			Default(false),
		field.Int("webp_quality").
			Default(85).
			Min(50).
			Max(100),
		field.Bool("write_sidecar_metadata").
			Default(false),
	}
}

// Edges of the Library entity.
func (Library) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("default_quality_profile", QualityProfile.Type).
			Ref("default_libraries").
			Field("default_quality_profile_id").
			Unique().
			Required(),
		edge.From("default_release_profile", ReleaseProfile.Type).
			Ref("default_libraries").
			Field("default_release_profile_id").
			Unique(),
		edge.To("series", Series.Type),
	}
}
