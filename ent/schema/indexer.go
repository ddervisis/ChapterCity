package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// Indexer configures a Torznab/Newznab feed or direct scanlator source.
type Indexer struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Indexer) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Indexer entity.
func (Indexer) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.Enum("kind").
			Values(
				"torznab",
				"newznab",
				"direct_yaml",
				"direct_asurascans",
				"direct_flamecomics",
				"direct_genztoons",
				"direct_mangadex",
			),
		field.String("definition_id").
			Default(""),
		field.Bool("enabled").
			Default(true),
		field.Bool("enable_rss").
			Default(true),
		field.Bool("enable_interactive_search").
			Default(true),
		field.Bool("enable_auto_search").
			Default(true),
		field.String("base_url").
			Default(""),
		field.String("api_key_enc").
			Default("").
			Sensitive(),
		field.JSON("categories_json", []int{}),
		field.Int("rate_limit_rpm").
			Default(30).
			Positive(),
		field.Int("priority").
			Default(25).
			Min(1).
			Max(50),
		field.Bool("use_flaresolverr").
			Default(false),
		field.String("last_error").
			Default(""),
		field.Time("last_checked_at").
			Optional().
			Nillable(),
	}
}

// Edges of the Indexer entity.
func (Indexer) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("source_links", SeriesSourceLink.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tracked_downloads", TrackedDownload.Type).
			Annotations(entsql.OnDelete(entsql.SetNull)),
	}
}
