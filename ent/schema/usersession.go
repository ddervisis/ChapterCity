package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// UserSession persists server-side forms-auth session tokens hashed with SHA-256.
type UserSession struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (UserSession) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the UserSession entity.
func (UserSession) Fields() []ent.Field {
	return []ent.Field{
		field.String("token_hash").
			NotEmpty().
			Unique(),
		field.String("username").
			NotEmpty(),
		field.String("user_agent").
			Default(""),
		field.Time("expires_at"),
	}
}

// Indexes of the UserSession entity.
func (UserSession) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at"),
	}
}
