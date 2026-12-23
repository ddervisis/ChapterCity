package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// ScheduledTask tracks periodic task intervals and execution history for System -> Tasks.
type ScheduledTask struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (ScheduledTask) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the ScheduledTask entity.
func (ScheduledTask) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.Int("interval_minutes").
			Positive(),
		field.Time("last_execution_at").
			Optional().
			Nillable(),
		field.Int64("last_duration_ms").
			Default(0).
			NonNegative(),
		field.Time("next_execution_at").
			Optional().
			Nillable(),
	}
}
