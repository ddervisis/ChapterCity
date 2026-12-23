package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// Connection configures post-import reader triggers (Komga/Kavita) and alert webhooks.
type Connection struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Connection) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Connection entity.
func (Connection) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.Enum("kind").
			Values("komga", "kavita", "discord", "ntfy", "webhook"),
		field.Bool("enabled").
			Default(true),
		field.Bool("on_grab").
			Default(false),
		field.Bool("on_import").
			Default(true),
		field.Bool("on_upgrade").
			Default(true),
		field.Bool("on_health_issue").
			Default(false),
		field.JSON("config_json", map[string]any{}).
			Optional(),
		field.String("secrets_enc").
			Default("").
			Sensitive(),
	}
}
