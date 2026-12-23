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

// TrackedDownload tracks live and recently finished downloads across all clients.
type TrackedDownload struct {
	ent.Schema
}

// Mixin attaches UUIDv7 primary key and timestamp fields.
func (TrackedDownload) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixin.UUIDMixin{},
		mixin.TimeMixin{},
	}
}

// Fields of the TrackedDownload entity.
func (TrackedDownload) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("download_client_id", uuid.UUID{}),
		field.String("external_id").
			NotEmpty(),
		field.UUID("series_id", uuid.UUID{}),
		field.UUID("chapter_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.UUID("volume_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.UUID("indexer_id", uuid.UUID{}).
			Optional().
			Nillable(),
		field.String("release_title").
			NotEmpty(),
		field.Enum("protocol").
			Values(
				string(domain.ProtocolTorrent),
				string(domain.ProtocolUsenet),
				string(domain.ProtocolDirect),
			),
		field.Enum("quality_tier").
			Values(
				string(domain.QualityTierOfficialDigitalVolume),
				string(domain.QualityTierScanlatorVolume),
				string(domain.QualityTierOfficialDigitalChapter),
				string(domain.QualityTierDirectWebChapter),
				string(domain.QualityTierRawVolume),
				string(domain.QualityTierRawChapter),
			).
			Default(string(domain.QualityTierDirectWebChapter)),
		field.String("language_code").
			Default("en"),
		field.String("scanlator_group").
			Default(""),
		field.String("source_url").
			Default(""),
		field.Enum("state").
			Values(
				"queued",
				"downloading",
				"completed",
				"importing",
				"import_pending",
				"imported",
				"failed",
				"canceled",
			).
			Default("queued"),
		field.Float("progress_pct").
			Default(0),
		field.Int("pages_done").
			Default(0).
			NonNegative(),
		field.Int("pages_total").
			Default(0).
			NonNegative(),
		field.Int64("size_bytes").
			Default(0).
			NonNegative(),
		field.String("output_path").
			Default(""),
		field.String("status_message").
			Default(""),
		field.Time("grabbed_at").
			Default(time.Now),
	}
}

// Edges of the TrackedDownload entity.
func (TrackedDownload) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("download_client", DownloadClient.Type).
			Ref("tracked_downloads").
			Field("download_client_id").
			Unique().
			Required(),
		edge.From("series", Series.Type).
			Ref("tracked_downloads").
			Field("series_id").
			Unique().
			Required(),
		edge.From("chapter", Chapter.Type).
			Ref("tracked_downloads").
			Field("chapter_id").
			Unique(),
		edge.From("volume", Volume.Type).
			Ref("tracked_downloads").
			Field("volume_id").
			Unique(),
		edge.From("indexer", Indexer.Type).
			Ref("tracked_downloads").
			Field("indexer_id").
			Unique(),
	}
}

// Indexes of the TrackedDownload entity.
func (TrackedDownload) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("download_client_id", "external_id").Unique(),
		index.Fields("state"),
		index.Fields("series_id"),
	}
}
