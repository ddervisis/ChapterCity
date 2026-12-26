package decision_test

import (
	"testing"

	"github.com/ddervisis/ChapterCity/internal/decision"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
)

func TestEvaluateReleasesRankingAndRejections(t *testing.T) {
	t.Parallel()

	qp := domain.QualityProfileSpec{
		UpgradeAllowed:            true,
		UpgradeVolumeOverChapters: true,
		CutoffTier:                domain.QualityTierOfficialDigitalVolume,
		Tiers:                     domain.DefaultQualityTierOrder(),
	}
	rp := &domain.ReleaseProfileSpec{
		PreferredLanguages: []string{"en"},
		PreferredGroups:    []string{"SampleGroup"},
		IgnoredGroups:      []string{"BadGroup"},
		MinSizeMB:          1,
		MaxSizeMB:          500,
	}

	const (
		trackerID   = "idx-2"
		trackerName = "Prowlarr"
	)

	ch5 := 5.0
	vol1 := 1.0
	releases := []indexer.Release{
		{
			GUID:        "r-bad-group",
			Title:       "Starlight Almanac Ch. 005 [BadGroup]",
			IndexerID:   "idx-1",
			IndexerName: "Sample Direct",
			Protocol:    domain.ProtocolDirect,
			DownloadURL: "https://scans.example/5",
		},
		{
			GUID:        "r-wrong-ch",
			Title:       "Starlight Almanac Ch. 009 [SampleGroup]",
			IndexerID:   "idx-1",
			IndexerName: "Sample Direct",
			Protocol:    domain.ProtocolDirect,
			DownloadURL: "https://scans.example/9",
		},
		{
			GUID:        "r-wrong-vol",
			Title:       "Starlight Almanac Vol. 99 (Digital) [SampleGroup]",
			IndexerID:   trackerID,
			IndexerName: trackerName,
			Protocol:    domain.ProtocolTorrent,
			DownloadURL: "https://tracker.example/v99.torrent",
			SizeBytes:   120 << 20,
			Seeders:     20,
		},
		{
			GUID:        "r-oversized",
			Title:       "Starlight Almanac Vol. 01 (Digital) [SampleGroup] Giant",
			IndexerID:   trackerID,
			IndexerName: trackerName,
			Protocol:    domain.ProtocolTorrent,
			DownloadURL: "https://tracker.example/giant.torrent",
			SizeBytes:   800 << 20,
			Seeders:     20,
		},
		{
			GUID:        "r-direct-good",
			Title:       "Starlight Almanac Ch. 005 [SampleGroup]",
			IndexerID:   "idx-1",
			IndexerName: "Sample Direct",
			Protocol:    domain.ProtocolDirect,
			DownloadURL: "https://scans.example/5-good",
		},
		{
			GUID:        "r-vol-digital",
			Title:       "Starlight Almanac Vol. 01 (Digital) [SampleGroup]",
			IndexerID:   trackerID,
			IndexerName: trackerName,
			Protocol:    domain.ProtocolTorrent,
			DownloadURL: "https://tracker.example/v1.torrent",
			SizeBytes:   100 << 20,
			Seeders:     25,
		},
		{
			GUID:        "r-blocked",
			Title:       "Starlight Almanac Vol. 01-03 (Digital) [SampleGroup]",
			IndexerID:   trackerID,
			IndexerName: trackerName,
			Protocol:    domain.ProtocolTorrent,
			DownloadURL: "https://tracker.example/v1-3.torrent",
			SizeBytes:   200 << 20,
			Seeders:     40,
		},
	}

	evaluated := decision.EvaluateReleases(releases, decision.EvaluationContext{
		QualityProfile:      qp,
		ReleaseProfile:      rp,
		TargetChapter:       &ch5,
		TargetChapterVolume: &vol1,
		BlocklistedTitles:   []string{"Starlight Almanac Vol. 01-03 (Digital) [SampleGroup]"},
		MinTorrentSeeders:   1,
	})

	if len(evaluated) != 7 {
		t.Fatalf("len(evaluated) = %d, want 7", len(evaluated))
	}
	// Official Digital Volume 1 pack ranks #1 accepted, direct chapter Ch. 5 ranks #2 accepted.
	if !evaluated[0].Score.Accepted || evaluated[0].Release.GUID != "r-vol-digital" {
		t.Fatalf("rank 0 = %s (accepted=%t, rej=%v), want r-vol-digital accepted", evaluated[0].Release.GUID, evaluated[0].Score.Accepted, evaluated[0].Score.Rejections)
	}
	if !evaluated[1].Score.Accepted || evaluated[1].Release.GUID != "r-direct-good" {
		t.Fatalf("rank 1 = %s (accepted=%t, rej=%v), want r-direct-good accepted", evaluated[1].Release.GUID, evaluated[1].Score.Accepted, evaluated[1].Score.Rejections)
	}
	// Remaining 5 must be rejected (blocklist, ignored group, wrong chapter, Vol. 99 mismatch, oversized).
	for i := 2; i < len(evaluated); i++ {
		if evaluated[i].Score.Accepted || len(evaluated[i].Score.Rejections) == 0 {
			t.Fatalf("rank %d (%s) expected rejected with reasons, got %+v", i, evaluated[i].Release.GUID, evaluated[i].Score)
		}
	}
}

func TestEvaluateReleasesPrioritizesOfficialDirectOverFanScanlator(t *testing.T) {
	t.Parallel()

	qp := domain.QualityProfileSpec{
		UpgradeAllowed: true,
		CutoffTier:     domain.QualityTierOfficialDigitalVolume,
		Tiers:          domain.DefaultQualityTierOrder(),
	}
	ch1 := 1.0
	releases := []indexer.Release{
		{
			GUID:           "agg:fan-1",
			Title:          "Starlight Almanac Ch.1 [AlphaGroup]",
			IndexerID:      "idx-agg",
			IndexerName:    "SampleAggregator",
			Protocol:       domain.ProtocolDirect,
			DownloadURL:    "https://agg.example/c/1-fan",
			LanguageCode:   "en",
			ScanlatorGroup: "AlphaGroup",
			IsOfficial:     false,
			ChapterNumber:  &ch1,
		},
		{
			GUID:           "agg:off-1",
			Title:          "Starlight Almanac Ch.1 [OfficialPub]",
			IndexerID:      "idx-agg",
			IndexerName:    "SampleAggregator",
			Protocol:       domain.ProtocolDirect,
			DownloadURL:    "https://agg.example/c/1-off",
			LanguageCode:   "en",
			ScanlatorGroup: "OfficialPub",
			IsOfficial:     true,
			ChapterNumber:  &ch1,
		},
	}

	got := decision.EvaluateReleases(releases, decision.EvaluationContext{
		QualityProfile: qp,
		TargetChapter:  &ch1,
	})
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].Release.GUID != "agg:off-1" || got[0].Parsed.QualityTier != domain.QualityTierOfficialDigitalChapter {
		t.Fatalf("rank 0 = %+v, want agg:off-1 as OfficialDigitalChapter", got[0])
	}
	if got[1].Release.GUID != "agg:fan-1" || got[1].Parsed.QualityTier != domain.QualityTierDirectWebChapter {
		t.Fatalf("rank 1 = %+v, want agg:fan-1 as DirectWebChapter", got[1])
	}
	if got[0].Score.Score <= got[1].Score.Score {
		t.Fatalf("official score %d should outrank fan score %d", got[0].Score.Score, got[1].Score.Score)
	}
}
