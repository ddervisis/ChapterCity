// Package schema holds Ent entity definitions for Chapter City's SQLite database.
package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// AppSetting stores singleton operational settings persisted in SQLite.
type AppSetting struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (AppSetting) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the AppSetting entity.
func (AppSetting) Fields() []ent.Field {
	return []ent.Field{
		field.String("singleton_key").
			NotEmpty().
			Unique().
			Immutable(),
		field.String("auth_username").
			Default(""),
		field.String("auth_password_hash").
			Default("").
			Sensitive(),
		field.Bool("nsfw_enabled").
			Default(false),
		field.String("flaresolverr_url").
			Default(domain.DefaultFlareSolverrURL),
		field.String("browser_cdp_url").
			Default(domain.DefaultBrowserCDPURL),
		field.String("source_manifest_url").
			Default(""),
		field.String("recycle_bin_path").
			Default(""),
		field.Int("recycle_bin_cleanup_days").
			Default(7).
			NonNegative(),
		field.Bool("use_hardlinks").
			Default(true),
		field.String("default_chapter_template").
			Default(domain.DefaultChapterNamingTemplate),
		field.String("default_volume_template").
			Default(domain.DefaultVolumeNamingTemplate),
		field.String("cbz_image_format").
			Default(string(domain.CBZImageFormatOriginal)),
		field.Int("cbz_image_quality").
			Default(85).
			Min(50).
			Max(100),
		field.Int("backup_interval_days").
			Default(7).
			Positive(),
		field.Int("backup_retention_count").
			Default(10).
			Positive(),
	}
}
