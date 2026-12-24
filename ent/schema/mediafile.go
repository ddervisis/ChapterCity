package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// MediaFile represents a physical archive file on disk inside a Library root.
type MediaFile struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (MediaFile) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the MediaFile entity.
func (MediaFile) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.String("relative_path").
			NotEmpty(),
		field.Enum("file_format").
			Values(
				string(domain.FileFormatCBZ),
				string(domain.FileFormatCBR),
				string(domain.FileFormatEPUB),
				string(domain.FileFormatPDF),
			).
			Default(string(domain.FileFormatCBZ)),
		field.Int64("size_bytes").
			Default(0).
			NonNegative(),
		field.Int("page_count").
			Default(0).
			NonNegative(),
		field.Enum("quality_tier").
			Values(
				string(domain.QualityTierOfficialDigitalVolume),
				string(domain.QualityTierScanlatorVolume),
				string(domain.QualityTierOfficialDigitalChapter),
				string(domain.QualityTierDirectWebChapter),
				string(domain.QualityTierRawVolume),
				string(domain.QualityTierRawChapter),
			).
			Default(string(domain.QualityTierDirectWebChapter)),
		field.String("language_code").
			Default("en"),
		field.String("scanlator_group").
			Default(""),
		field.Bool("is_volume_pack").
			Default(false),
		field.Float("volume_number").
			Optional().
			Nillable(),
		field.Float("chapter_start").
			Optional().
			Nillable(),
		field.Float("chapter_end").
			Optional().
			Nillable(),
		field.String("release_title").
			Default(""),
		field.Int("match_confidence").
			Default(0).
			Min(0).
			Max(100),
		field.Enum("match_source").
			Values("unmatched", "filename", "comicinfo", "manual").
			Default("unmatched"),
		field.Time("imported_at").
			Default(time.Now),
	}
}

// Edges of the MediaFile entity.
func (MediaFile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("media_files").
			Field("series_id").
			Unique().
			Required(),
		edge.To("chapters", Chapter.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}

// Indexes of the MediaFile entity.
func (MediaFile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "relative_path").Unique(),
	}
}
