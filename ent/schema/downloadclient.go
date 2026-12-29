package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
)

// DownloadClient configures the built-in CBZ downloader, qBittorrent, or SABnzbd.
type DownloadClient struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (DownloadClient) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the DownloadClient entity.
func (DownloadClient) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			NotEmpty().
			Unique(),
		field.Enum("kind").
			Values("builtin_cbz", "qbittorrent", "sabnzbd"),
		field.Bool("enabled").
			Default(true),
		field.Int("priority").
			Default(1).
			Min(1).
			Max(50),
		field.String("host").
			Default(""),
		field.Int("port").
			Default(0).
			NonNegative(),
		field.Bool("use_ssl").
			Default(false),
		field.String("url_base").
			Default(""),
		field.String("username").
			Default(""),
		field.String("password_enc").
			Default("").
			Sensitive(),
		field.String("api_key_enc").
			Default("").
			Sensitive(),
		field.String("category").
			Default("chaptercity"),
		field.String("post_import_category").
			Default(""),
		field.Enum("initial_state").
			Values("started", "force_started", "stopped").
			Default("started"),
		field.Bool("sequential_order").
			Default(false),
		field.Bool("first_and_last_first").
			Default(false),
		field.Enum("content_layout").
			Values("default", "original", "subfolder").
			Default("default"),
		field.String("remote_path_mapping_from").
			Default(""),
		field.String("remote_path_mapping_to").
			Default(""),
		field.Int("max_concurrent_downloads").
			Default(2).
			Positive(),
		field.Int("page_delay_ms").
			Default(400).
			NonNegative(),
	}
}

// Edges of the DownloadClient entity.
func (DownloadClient) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("tracked_downloads", TrackedDownload.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
