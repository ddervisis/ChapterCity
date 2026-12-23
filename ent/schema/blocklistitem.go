package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// BlocklistItem prevents rejected or failed releases from being re-grabbed automatically.
type BlocklistItem struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (BlocklistItem) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the BlocklistItem entity.
func (BlocklistItem) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("series_id", uuid.UUID{}),
		field.String("release_title").
			NotEmpty(),
		field.String("indexer_name").
			Default(""),
		field.Enum("protocol").
			Values(
				string(domain.ProtocolTorrent),
				string(domain.ProtocolUsenet),
				string(domain.ProtocolDirect),
			),
		field.String("source_url").
			Default(""),
		field.String("reason").
			Default(""),
		field.Time("blocked_at").
			Default(time.Now),
	}
}

// Edges of the BlocklistItem entity.
func (BlocklistItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("series", Series.Type).
			Ref("blocklist_items").
			Field("series_id").
			Unique().
			Required(),
	}
}

// Indexes of the BlocklistItem entity.
func (BlocklistItem) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("series_id", "release_title"),
	}
}
