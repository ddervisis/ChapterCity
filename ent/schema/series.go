package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/ent/schema/mixin"
	"github.com/ddervisis/ChapterCity/internal/domain"
)

// Series represents a tracked Manga, Manhwa, Manhua, or Webtoon inside a Library.
type Series struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (Series) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the Series entity.
func (Series) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("library_id", uuid.UUID{}),
		field.UUID("quality_profile_id", uuid.UUID{}),
		field.UUID("release_profile_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.String("slug").
			NotEmpty().
			Unique(),
		field.String("folder_name").
			NotEmpty(),
		field.String("title_canonical").
			NotEmpty(),
		field.Bool("title_canonical_locked").
			Default(false),
		field.String("title_romaji").
			Default(""),
		field.String("title_native").
			Default(""),
		field.Int("anilist_id").
			Optional().
			Nillable().
			Unique(),
		field.String("mangadex_id").
			Optional().
			Nillable().
			Unique(),
		field.Int64("mangaupdates_id").
			Optional().
			Nillable().
			Unique(),
		field.Int("mal_id").
			Optional().
			Nillable().
			Unique(),
		field.Enum("media_type").
			Values(
				string(domain.MediaTypeManga),
				string(domain.MediaTypeManhwa),
				string(domain.MediaTypeManhua),
				string(domain.MediaTypeWebtoon),
			).
			Default(string(domain.MediaTypeManga)),
		field.Enum("reading_mode").
			Values(
				string(domain.ReadingModeRTL),
				string(domain.ReadingModeLTR),
				string(domain.ReadingModeLongStrip),
			).
			Default(string(domain.ReadingModeRTL)),
		field.Enum("publication_status").
			Values(
				string(domain.PublicationStatusReleasing),
				string(domain.PublicationStatusFinished),
				string(domain.PublicationStatusHiatus),
				string(domain.PublicationStatusCancelled),
				string(domain.PublicationStatusNotYetReleased),
			).
			Default(string(domain.PublicationStatusReleasing)),
		field.Bool("is_adult").
			Default(false),
		field.Bool("monitored").
			Default(true),
		field.Bool("monitor_new_chapters").
			Default(true),
		field.Text("synopsis_html").
			Default(""),
		field.String("cover_key").
			Default(""),
		field.String("cover_source_url").
			Default(""),
		field.Int("start_year").
			Optional().
			Nillable(),
		field.String("start_date").
			Default(""),
		field.JSON("genres_json", []string{}),
		field.JSON("extra_meta_json", domain.SeriesExtraMeta{}),
		field.Time("last_metadata_sync_at").
			Optional().
			Nillable(),
		field.Time("last_disk_scan_at").
			Optional().
			Nillable(),
	}
}

// Edges of the Series entity.
func (Series) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("library", Library.Type).
			Ref("series").
			Field("library_id").
			Unique().
			Required(),
		edge.From("quality_profile", QualityProfile.Type).
			Ref("series").
			Field("quality_profile_id").
			Unique().
			Required(),
		edge.From("release_profile", ReleaseProfile.Type).
			Ref("series").
			Field("release_profile_id").
			Unique(),
		edge.To("aliases", SeriesAlias.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("source_links", SeriesSourceLink.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("volumes", Volume.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("chapters", Chapter.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("media_files", MediaFile.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("tracked_downloads", TrackedDownload.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("history_events", HistoryEvent.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("blocklist_items", BlocklistItem.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

// Indexes of the Series entity.
func (Series) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("library_id"),
		index.Fields("library_id", "folder_name").Unique(),
		index.Fields("monitored"),
		index.Fields("publication_status"),
	}
}
