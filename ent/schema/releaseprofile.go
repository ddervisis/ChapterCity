package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// ReleaseProfile configures language priorities, preferred/ignored scanlator groups, and keyword filters.
type ReleaseProfile struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (ReleaseProfile) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the ReleaseProfile entity.
func (ReleaseProfile) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.JSON("preferred_languages_json", []string{}),
		field.JSON("preferred_groups_json", []string{}),
		field.JSON("ignored_groups_json", []string{}),
		field.JSON("must_contain_json", []string{}),
		field.JSON("must_not_contain_json", []string{}),
		field.Enum("prefer_protocol").
			Values(
				string(domain.ProtocolAny),
				string(domain.ProtocolTorrent),
				string(domain.ProtocolUsenet),
				string(domain.ProtocolDirect),
			).
			Default(string(domain.ProtocolAny)),
		field.Int("min_size_mb").
			Default(0).
			NonNegative(),
		field.Int("max_size_mb").
			Default(0).
			NonNegative(),
	}
}

// Edges of the ReleaseProfile entity.
func (ReleaseProfile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("default_libraries", Library.Type),
		edge.To("series", Series.Type),
	}
}
