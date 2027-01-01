package domain_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

const testSampleGroup = "SampleGroup"

func TestNormalizeTitleAndSlugify(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		raw      string
		wantNorm string
		wantSlug string
	}{
		{
			name:     "strips bracketed tags and scans suffix",
			raw:      "[NorthWind] Iron Lantern - NorthWind Scans",
			wantNorm: "iron lantern",
			wantSlug: "northwind-iron-lantern-northwind-scans",
		},
		{
			name:     "folds accents and ligatures",
			raw:      "Café: Ægir & Weiß",
			wantNorm: "cafe aegir weiss",
			wantSlug: "cafe-aegir-weiss",
		},
		{
			name:     "preserves CJK characters in normalized title",
			raw:      "星影の記録",
			wantNorm: "星影の記録",
			wantSlug: "series",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := domain.NormalizeTitle(tc.raw); got != tc.wantNorm {
				t.Fatalf("NormalizeTitle(%q) = %q, want %q", tc.raw, got, tc.wantNorm)
			}
			if got := domain.Slugify(tc.raw); got != tc.wantSlug {
				t.Fatalf("Slugify(%q) = %q, want %q", tc.raw, got, tc.wantSlug)
			}
		})
	}
}

func TestNormalizeLanguage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty defaults to en", raw: "", want: "en"},
		{name: "english full name", raw: "English", want: "en"},
		{name: "pt_br normalized", raw: "pt_br", want: "pt-BR"},
		{name: "latin american spanish", raw: "es-la", want: "es-419"},
		{name: "simplified chinese", raw: "zh-cn", want: "zh-Hans"},
		{name: "japanese alias", raw: "JP", want: "ja"},
		{name: "generic region tag", raw: "fr_ca", want: "fr-CA"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := domain.NormalizeLanguage(tc.raw); got != tc.want {
				t.Fatalf("NormalizeLanguage(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseChapterLabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		raw          string
		seasonOffset int
		wantKind     domain.ChapterKind
		wantNum      float64
		wantDisplay  string
		wantVol      string
	}{
		{
			name:        "decimal chapter with volume",
			raw:         "Vol. 04 Ch. 124.5 - Side Story",
			wantKind:    domain.ChapterKindMain,
			wantNum:     124.5,
			wantDisplay: "124.5",
			wantVol:     "4",
		},
		{
			name:         "season offset applied",
			raw:          "Season 2 Ep. 1",
			seasonOffset: 50,
			wantKind:     domain.ChapterKindMain,
			wantNum:      51,
			wantDisplay:  "51",
		},
		{
			name:        "prologue",
			raw:         "Prologue - Awakening",
			wantKind:    domain.ChapterKindPrologue,
			wantNum:     0,
			wantDisplay: "Prologue",
		},
		{
			name:        "oneshot",
			raw:         "One-Shot",
			wantKind:    domain.ChapterKindOneshot,
			wantNum:     0,
			wantDisplay: "Oneshot",
		},
		{
			name:        "extra chapter",
			raw:         "Extra 2 - Epilogue",
			wantKind:    domain.ChapterKindExtra,
			wantNum:     2,
			wantDisplay: "2",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := domain.ParseChapterLabel(tc.raw, tc.seasonOffset)
			if err != nil {
				t.Fatalf("ParseChapterLabel(%q) error = %v", tc.raw, err)
			}
			if got.Kind != tc.wantKind || got.NumberNumeric != tc.wantNum || got.NumberDisplay != tc.wantDisplay || got.Volume != tc.wantVol {
				t.Fatalf("ParseChapterLabel(%q) = %+v, want kind=%q num=%v display=%q vol=%q",
					tc.raw, got, tc.wantKind, tc.wantNum, tc.wantDisplay, tc.wantVol)
			}
		})
	}
}

func TestParseReleaseTitle(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		raw            string
		wantSeries     string
		wantVolPack    bool
		wantVolStart   float64
		wantVolEnd     float64
		wantChStart    float64
		wantChEnd      float64
		wantTier       domain.QualityTier
		wantLang       string
		wantGroup      string
		wantComplete   bool
		wantSeasonOnly int
	}{
		{
			name:         "official digital volume batch",
			raw:          "Starlight Almanac: Paper Moon v01-v12 (2021-2025) (Digital) (SampleGroup).cbz",
			wantSeries:   "Starlight Almanac: Paper Moon",
			wantVolPack:  true,
			wantVolStart: 1,
			wantVolEnd:   12,
			wantTier:     domain.QualityTierOfficialDigitalVolume,
			wantLang:     "en",
			wantGroup:    testSampleGroup,
		},
		{
			name:         "scanlator volume range with language",
			raw:          "[NorthWind] Clockwork Courier Vol. 01-05 [ES] [CBZ]",
			wantSeries:   "Clockwork Courier",
			wantVolPack:  true,
			wantVolStart: 1,
			wantVolEnd:   5,
			wantTier:     domain.QualityTierScanlatorVolume,
			wantLang:     "es",
			wantGroup:    "NorthWind",
		},
		{
			name:        "single decimal chapter",
			raw:         "[Ember] Skybridge Chronicles Ch. 124.5 [PT-BR].cbz",
			wantSeries:  "Skybridge Chronicles",
			wantChStart: 124.5,
			wantChEnd:   124.5,
			wantTier:    domain.QualityTierDirectWebChapter,
			wantLang:    "pt-BR",
			wantGroup:   "Ember",
		},
		{
			name:        "chapter range batch",
			raw:         "Silver Compass Ch. 001-050 [OfficialGroup] (Digital)",
			wantSeries:  "Silver Compass",
			wantChStart: 1,
			wantChEnd:   50,
			wantTier:    domain.QualityTierOfficialDigitalChapter,
			wantLang:    "en",
			wantGroup:   "OfficialGroup",
		},
		{
			name:           "season complete raw",
			raw:            "Iron Lantern Season 1 Complete (JP Raw) [JP]",
			wantSeries:     "Iron Lantern",
			wantTier:       domain.QualityTierRawVolume,
			wantLang:       "ja",
			wantComplete:   true,
			wantSeasonOnly: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := domain.ParseReleaseTitle(tc.raw)
			assertReleaseCore(t, got, tc.wantSeries, tc.wantVolPack, tc.wantTier, tc.wantLang, tc.wantGroup, tc.wantComplete)
			assertReleaseRanges(t, got, tc.wantVolStart, tc.wantVolEnd, tc.wantChStart, tc.wantChEnd, tc.wantSeasonOnly)
		})
	}
}

func assertReleaseCore(t *testing.T, got domain.ParsedRelease, series string, volPack bool, tier domain.QualityTier, lang, group string, complete bool) {
	t.Helper()
	if got.SeriesTitle != series || got.IsVolumePack != volPack || got.QualityTier != tier || got.LanguageCode != lang || got.ScanlatorGroup != group || got.IsComplete != complete {
		t.Fatalf("ParseReleaseTitle core = %+v, want series=%q volPack=%v tier=%q lang=%q group=%q complete=%v",
			got, series, volPack, tier, lang, group, complete)
	}
}

func assertReleaseRanges(t *testing.T, got domain.ParsedRelease, volStart, volEnd, chStart, chEnd float64, season int) {
	t.Helper()
	assertFloatRange(t, "Volumes", got.VolumeStart, got.VolumeEnd, volStart, volEnd)
	assertFloatRange(t, "Chapters", got.ChapterStart, got.ChapterEnd, chStart, chEnd)
	if season > 0 && (got.SeasonNumber == nil || *got.SeasonNumber != season) {
		t.Fatalf("SeasonNumber = %v, want %d", got.SeasonNumber, season)
	}
}

func assertFloatRange(t *testing.T, label string, gotStart, gotEnd *float64, wantStart, wantEnd float64) {
	t.Helper()
	if wantStart <= 0 {
		return
	}
	if gotStart == nil || *gotStart != wantStart || gotEnd == nil || *gotEnd != wantEnd {
		t.Fatalf("%s = %v..%v, want %v..%v", label, gotStart, gotEnd, wantStart, wantEnd)
	}
}

func TestRenderNamingTemplate(t *testing.T) {
	t.Parallel()

	vol := 4.0
	ch := 12.5

	got := domain.RenderNamingTemplate(domain.DefaultChapterNamingTemplate, domain.NamingContext{
		SeriesTitle:   "Starlight Almanac: Paper Moon",
		VolumeNumber:  &vol,
		ChapterNumber: &ch,
		ChapterTitle:  "The Harbor Bell",
		Group:         testSampleGroup,
		Extension:     "cbz",
	})
	want := "Starlight Almanac Paper Moon/Vol.04 Ch.012.5 - The Harbor Bell [SampleGroup].cbz"
	if got != want {
		t.Fatalf("RenderNamingTemplate(full) = %q, want %q", got, want)
	}

	// Missing volume, title, and group clean up cleanly with zero dangling brackets/dashes.
	ch2 := 7.0
	gotMinimal := domain.RenderNamingTemplate(domain.DefaultChapterNamingTemplate, domain.NamingContext{
		SeriesTitle:   "Iron Lantern",
		ChapterNumber: &ch2,
	})
	wantMinimal := "Iron Lantern/Ch.007.cbz"
	if gotMinimal != wantMinimal {
		t.Fatalf("RenderNamingTemplate(minimal) = %q, want %q", gotMinimal, wantMinimal)
	}
}

func TestEvaluateCandidateScoringAndRejections(t *testing.T) {
	t.Parallel()

	qp := domain.QualityProfileSpec{
		UpgradeAllowed:            true,
		UpgradeVolumeOverChapters: true,
		CutoffTier:                domain.QualityTierOfficialDigitalVolume,
		Tiers:                     domain.DefaultQualityTierOrder(),
	}
	rp := &domain.ReleaseProfileSpec{
		PreferredLanguages: []string{"en", "ja"},
		PreferredGroups:    []string{testSampleGroup},
		IgnoredGroups:      []string{"BadScans"},
		MustNotContain:     []string{"watermarked"},
		PreferProtocol:     domain.ProtocolTorrent,
	}

	existing := domain.QualityTierDirectWebChapter
	volUpgrade := domain.EvaluateCandidate(domain.ReleaseCandidate{
		Title:           "Starlight Almanac v01-v05 (Digital) (SampleGroup)",
		QualityTier:     domain.QualityTierOfficialDigitalVolume,
		LanguageCode:    "en",
		ScanlatorGroup:  testSampleGroup,
		Protocol:        domain.ProtocolTorrent,
		IndexerPriority: 5,
		Seeders:         12,
		MinSeeders:      1,
		BatchCoverage:   40,
		ExistingTier:    &existing,
	}, qp, rp)
	if !volUpgrade.Accepted {
		t.Fatalf("volume upgrade rejected unexpectedly: %v", volUpgrade.Rejections)
	}

	singleDirect := domain.EvaluateCandidate(domain.ReleaseCandidate{
		Title:           "Starlight Almanac Ch. 1",
		QualityTier:     domain.QualityTierDirectWebChapter,
		LanguageCode:    "en",
		Protocol:        domain.ProtocolDirect,
		IndexerPriority: 25,
		BatchCoverage:   1,
	}, qp, rp)
	if !singleDirect.Accepted {
		t.Fatalf("single direct rejected unexpectedly: %v", singleDirect.Rejections)
	}
	if volUpgrade.Score <= singleDirect.Score {
		t.Fatalf("expected volume upgrade score (%d) > single direct score (%d)", volUpgrade.Score, singleDirect.Score)
	}

	rejected := domain.EvaluateCandidate(domain.ReleaseCandidate{
		Title:          "Starlight Almanac Ch. 1 Watermarked",
		QualityTier:    domain.QualityTierRawChapter,
		LanguageCode:   "fr",
		ScanlatorGroup: "BadScans",
		Protocol:       domain.ProtocolTorrent,
		Seeders:        0,
		MinSeeders:     1,
		Blocklisted:    true,
	}, qp, rp)
	if rejected.Accepted {
		t.Fatal("expected bad candidate to be rejected")
	}
	if len(rejected.Rejections) < 5 {
		t.Fatalf("expected multiple transparent rejection reasons, got %v", rejected.Rejections)
	}

	// Lower-ranked raw_volume must NOT upgrade higher-ranked official_digital_chapter.
	qpAll := domain.QualityProfileSpec{
		UpgradeAllowed:            true,
		UpgradeVolumeOverChapters: true,
		CutoffTier:                domain.QualityTierOfficialDigitalVolume,
		Tiers: []domain.QualityTierItem{
			{Tier: domain.QualityTierOfficialDigitalVolume, Enabled: true},
			{Tier: domain.QualityTierOfficialDigitalChapter, Enabled: true},
			{Tier: domain.QualityTierRawVolume, Enabled: true},
		},
	}
	existingCh := domain.QualityTierOfficialDigitalChapter
	downgrade := domain.EvaluateCandidate(domain.ReleaseCandidate{
		Title:        "Starlight Almanac Vol. 1 (JP Raw)",
		QualityTier:  domain.QualityTierRawVolume,
		Protocol:     domain.ProtocolTorrent,
		ExistingTier: &existingCh,
	}, qpAll, nil)
	if downgrade.Accepted {
		t.Fatal("lower-ranked raw_volume must not upgrade higher-ranked official_digital_chapter")
	}
}

func TestEvaluateCandidateScoreAwareUpgrades(t *testing.T) {
	t.Parallel()

	const (
		ch90Title    = "Iron Lantern Ch. 90"
		rejNotHigher = "does not beat existing file"
	)

	qpBelowCutoff := domain.QualityProfileSpec{
		UpgradeAllowed:            true,
		UpgradeVolumeOverChapters: true,
		CutoffTier:                domain.QualityTierOfficialDigitalVolume,
		Tiers:                     domain.DefaultQualityTierOrder(),
	}
	qpAtCutoff := domain.QualityProfileSpec{
		UpgradeAllowed: true,
		CutoffTier:     domain.QualityTierDirectWebChapter,
		Tiers:          domain.DefaultQualityTierOrder(),
	}
	rp := &domain.ReleaseProfileSpec{
		PreferredLanguages: []string{"en", "ja"},
		PreferredGroups:    []string{testSampleGroup},
	}

	existingTier := domain.QualityTierDirectWebChapter
	existingScore := 3300 // Direct Web Chapter (3000) + EN (1st of 2 = 300)
	highExisting := 4500

	tests := []struct {
		name         string
		qp           domain.QualityProfileSpec
		cand         domain.ReleaseCandidate
		wantAccepted bool
		wantRejSub   string
	}{
		{
			name:       "same tier equal score rejected",
			qp:         qpBelowCutoff,
			cand:       domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierDirectWebChapter, LanguageCode: "en", BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantRejSub: rejNotHigher,
		},
		{
			name:       "same tier worse score rejected",
			qp:         qpBelowCutoff,
			cand:       domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierDirectWebChapter, LanguageCode: "ja", BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantRejSub: rejNotHigher,
		},
		{
			name:         "same tier preferred group higher score accepted below cutoff",
			qp:           qpBelowCutoff,
			cand:         domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierDirectWebChapter, LanguageCode: "en", ScanlatorGroup: testSampleGroup, BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantAccepted: true,
		},
		{
			name:       "same tier higher score stopped at cutoff",
			qp:         qpAtCutoff,
			cand:       domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierDirectWebChapter, LanguageCode: "en", ScanlatorGroup: testSampleGroup, BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantRejSub: "already meets quality cutoff",
		},
		{
			name:       "same tier batch bonus excluded from upgrade comparison",
			qp:         qpBelowCutoff,
			cand:       domain.ReleaseCandidate{Title: "Iron Lantern Ch. 90-95", QualityTier: domain.QualityTierDirectWebChapter, LanguageCode: "en", BatchCoverage: 6, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantRejSub: rejNotHigher,
		},
		{
			name:       "higher tier lower base score rejected",
			qp:         qpBelowCutoff,
			cand:       domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierOfficialDigitalChapter, BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &highExisting},
			wantRejSub: rejNotHigher,
		},
		{
			name:         "higher tier higher base score accepted",
			qp:           qpBelowCutoff,
			cand:         domain.ReleaseCandidate{Title: ch90Title, QualityTier: domain.QualityTierOfficialDigitalChapter, LanguageCode: "en", BatchCoverage: 1, ExistingTier: &existingTier, ExistingScore: &existingScore},
			wantAccepted: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := domain.EvaluateCandidate(tc.cand, tc.qp, rp)
			if got.Accepted != tc.wantAccepted {
				t.Fatalf("Accepted = %t (score=%d base=%d rej=%v), want %t", got.Accepted, got.Score, got.BaseScore, got.Rejections, tc.wantAccepted)
			}
			if tc.wantRejSub != "" && !strings.Contains(strings.Join(got.Rejections, "; "), tc.wantRejSub) {
				t.Fatalf("Rejections = %v, want substring %q", got.Rejections, tc.wantRejSub)
			}
		})
	}
}

func TestDecimalChapterHelpers(t *testing.T) {
	t.Parallel()

	for _, whole := range []float64{0, 1, 169, 175, 176} {
		if domain.IsDecimalChapterNumber(whole) {
			t.Fatalf("IsDecimalChapterNumber(%v) = true, want false", whole)
		}
	}
	for _, dec := range []float64{0.5, 169.5, 175.1, 175.91, 175.99} {
		if !domain.IsDecimalChapterNumber(dec) {
			t.Fatalf("IsDecimalChapterNumber(%v) = false, want true", dec)
		}
	}

	tr, fl := true, false
	if domain.EffectiveHideDecimalChapters(nil, false) {
		t.Fatal("nil override with global=false should be false")
	}
	if !domain.EffectiveHideDecimalChapters(nil, true) {
		t.Fatal("nil override with global=true should be true")
	}
	if domain.EffectiveHideDecimalChapters(&fl, true) {
		t.Fatal("false override must beat global=true")
	}
	if !domain.EffectiveHideDecimalChapters(&tr, false) {
		t.Fatal("true override must beat global=false")
	}
	if !domain.IsChapterHiddenDecimal(175.5, false, true) {
		t.Fatal("unowned decimal chapter should be hidden when hideDecimals=true")
	}
	if domain.IsChapterHiddenDecimal(175.5, true, true) {
		t.Fatal("owned decimal chapter must stay visible even when hideDecimals=true")
	}
	if domain.IsChapterHiddenDecimal(175, false, true) {
		t.Fatal("whole chapter must never be hidden by decimal filter")
	}
}

func TestSanitizePathSegmentRuneSafeAndUnbracketedLanguage(t *testing.T) {
	t.Parallel()

	longCJK := strings.Repeat("星影の記録日記", 40)
	sanitized := domain.SanitizePathSegment(longCJK)
	if !utf8.ValidString(sanitized) {
		t.Fatal("SanitizePathSegment produced invalid UTF-8 on long CJK input")
	}
	if len([]rune(sanitized)) > 180 {
		t.Fatalf("SanitizePathSegment rune length = %d, want <= 180", len([]rune(sanitized)))
	}

	parsed := domain.ParseReleaseTitle("Starlight Almanac Vol. 01-03 French")
	if parsed.LanguageCode != "fr" {
		t.Fatalf("unbracketed French LanguageCode = %q, want fr", parsed.LanguageCode)
	}
	if parsed.SeriesTitle != "Starlight Almanac" {
		t.Fatalf("SeriesTitle = %q, want Starlight Almanac", parsed.SeriesTitle)
	}
}

func TestParseReleaseTitleDashSeparatedNumbers(t *testing.T) {
	t.Parallel()

	chronicle := domain.ParseReleaseTitle("Chronicle of the Paper Moon - 001 (2021) (Digital) (SampleGroup).cbz")
	if chronicle.SeriesTitle != "Chronicle of the Paper Moon" || chronicle.ChapterStart == nil || *chronicle.ChapterStart != 1 || chronicle.ScanlatorGroup != testSampleGroup || chronicle.QualityTier != domain.QualityTierOfficialDigitalChapter {
		t.Fatalf("ParseReleaseTitle(Paper Moon) = %+v", chronicle)
	}

	numberedTitle := domain.ParseReleaseTitle("Station 100 - 001-010 (Digital).cbz")
	if numberedTitle.SeriesTitle != "Station 100" || numberedTitle.ChapterStart == nil || *numberedTitle.ChapterStart != 1 || numberedTitle.ChapterEnd == nil || *numberedTitle.ChapterEnd != 10 {
		t.Fatalf("ParseReleaseTitle(Station 100) = %+v", numberedTitle)
	}
}
