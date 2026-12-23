package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// QualityProfile controls quality tier ordering, enabled tiers, and upgrade cutoffs.
type QualityProfile struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (QualityProfile) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the QualityProfile entity.
func (QualityProfile) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.Bool("upgrade_allowed").
			Default(true),
		field.Bool("upgrade_volume_over_chapters").
			Default(true),
		field.Enum("cutoff_tier").
			Values(
				string(domain.QualityTierOfficialDigitalVolume),
				string(domain.QualityTierScanlatorVolume),
				string(domain.QualityTierOfficialDigitalChapter),
				string(domain.QualityTierDirectWebChapter),
				string(domain.QualityTierRawVolume),
				string(domain.QualityTierRawChapter),
			).
			Default(string(domain.QualityTierOfficialDigitalVolume)),
		field.JSON("tier_order_json", []domain.QualityTierItem{}),
	}
}

// Edges of the QualityProfile entity.
func (QualityProfile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("default_libraries", Library.Type),
		edge.To("series", Series.Type),
	}
}
