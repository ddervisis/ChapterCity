// Package mixin defines shared Ent schema mixins used across all Chapter City entities.
package mixin

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/mixin"
	"github.com/google/uuid"
)

// UUIDMixin adds an immutable UUIDv7 primary key field to an entity.
type UUIDMixin struct {
	mixin.Schema
}

// Fields returns the shared UUIDv7 primary key field.
func (UUIDMixin) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("id", uuid.UUID{}).
			Default(newUUIDv7).
			Immutable(),
	}
}

// TimeMixin adds immutable created_at and auto-updated updated_at timestamps.
type TimeMixin struct {
	mixin.Schema
}

// Fields returns the shared timestamp fields.
func (TimeMixin) Fields() []ent.Field {
	return []ent.Field{
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now),
	}
}

func newUUIDv7() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}

	return id
}
