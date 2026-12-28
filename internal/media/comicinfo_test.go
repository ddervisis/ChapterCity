package media_test

import (
	"bytes"
	"testing"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const (
	testComicSeries = "Starlight Almanac"
	testVol3File    = "Starlight Almanac - Vol. 03.cbz"
)

func TestComicInfoFormatRoundTripAndVolumeDetection(t *testing.T) {
	t.Parallel()

	raw, err := media.MarshalComicInfo(media.ComicInfo{
		Series:    testComicSeries,
		Number:    "3",
		Volume:    "1",
		Format:    "Trade Paperback",
		Publisher: "Ize Press",
		Imprint:   "Yen Press",
	})
	if err != nil {
		t.Fatalf("MarshalComicInfo: %v", err)
	}

	parsed, _, err := media.UnmarshalComicInfoLimited(bytes.NewReader(raw), int64(len(raw)+64))
	if err != nil {
		t.Fatalf("UnmarshalComicInfoLimited: %v", err)
	}
	if parsed.Format != "Trade Paperback" || !parsed.IsVolumeFormat() {
		t.Fatalf("Format=%q IsVolumeFormat=%v, want Trade Paperback / true", parsed.Format, parsed.IsVolumeFormat())
	}
	if parsed.Publisher != "Ize Press" || parsed.Imprint != "Yen Press" || !parsed.HasOfficialPublisher() {
		t.Fatalf("Publisher=%q Imprint=%q HasOfficialPublisher=%v", parsed.Publisher, parsed.Imprint, parsed.HasOfficialPublisher())
	}

	chapterCI := &media.ComicInfo{Series: testComicSeries, Number: "3", Format: "Web", ScanInformation: "SampleGroup"}
	if chapterCI.IsVolumeFormat() || chapterCI.HasOfficialPublisher() {
		t.Fatal("expected Web/SampleGroup ComicInfo not to match volume format or official publisher")
	}
}

func TestComicInfoQualityTierHintRoundTrip(t *testing.T) {
	t.Parallel()

	offCI := media.ComicInfo{Series: testComicSeries, Number: "12"}
	offCI.SetQualityTier(domain.QualityTierOfficialDigitalChapter)
	offRaw, err := media.MarshalComicInfo(offCI)
	if err != nil {
		t.Fatalf("MarshalComicInfo official chapter: %v", err)
	}
	offParsed, _, err := media.UnmarshalComicInfoLimited(bytes.NewReader(offRaw), int64(len(offRaw)+64))
	if err != nil {
		t.Fatalf("UnmarshalComicInfoLimited official chapter: %v", err)
	}
	gotTier, ok := offParsed.QualityTierHint()
	if !ok || gotTier != domain.QualityTierOfficialDigitalChapter || !offParsed.HasOfficialPublisher() {
		t.Fatalf("QualityTierHint = (%q, %v) HasOfficial=%v, want official_digital_chapter / true", gotTier, ok, offParsed.HasOfficialPublisher())
	}
}

func TestResolveArchiveNumbers(t *testing.T) {
	t.Parallel()

	f64 := func(v float64) *float64 { return &v }
	tests := []struct {
		name         string
		filename     string
		ci           *media.ComicInfo
		wantIsVol    bool
		wantVolStart *float64
		wantVolEnd   *float64
		wantChStart  *float64
		wantFromCI   bool
	}{
		{
			name:         "volume filename with ComicInfo Number matching volume stays volume pack",
			filename:     testVol3File,
			ci:           &media.ComicInfo{Series: testComicSeries, Number: "3"},
			wantIsVol:    true,
			wantVolStart: f64(3),
			wantVolEnd:   f64(3),
			wantFromCI:   true,
		},
		{
			name:         "volume filename with ComicInfo Volume and Number stays volume pack",
			filename:     testVol3File,
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "3", Number: "3"},
			wantIsVol:    true,
			wantVolStart: f64(3),
			wantVolEnd:   f64(3),
			wantFromCI:   true,
		},
		{
			name:         "volume filename with series-run Volume=1 and book Number=3 preserves Vol 3",
			filename:     testVol3File,
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "1", Number: "3"},
			wantIsVol:    true,
			wantVolStart: f64(3),
			wantVolEnd:   f64(3),
			wantFromCI:   true,
		},
		{
			name:         "volume filename with publication year in Volume=2021 and Number=3 preserves Vol 3",
			filename:     testVol3File,
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "2021", Number: "3"},
			wantIsVol:    true,
			wantVolStart: f64(3),
			wantVolEnd:   f64(3),
			wantFromCI:   true,
		},
		{
			name:         "multi-volume omnibus filename preserves range despite single ComicInfo Number",
			filename:     "Starlight Almanac Vol. 01-03.cbz",
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "1", Number: "1"},
			wantIsVol:    true,
			wantVolStart: f64(1),
			wantVolEnd:   f64(3),
			wantFromCI:   true,
		},
		{
			name:         "generic filename with Trade Paperback Format and Number=4 resolves as Volume 4",
			filename:     "Starlight Almanac 04.cbz",
			ci:           &media.ComicInfo{Series: testComicSeries, Format: "Trade Paperback", Number: "4"},
			wantIsVol:    true,
			wantVolStart: f64(4),
			wantVolEnd:   f64(4),
			wantFromCI:   true,
		},
		{
			name:         "generic filename with Volume tag only resolves as volume pack",
			filename:     "02.cbz",
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "2"},
			wantIsVol:    true,
			wantVolStart: f64(2),
			wantVolEnd:   f64(2),
			wantFromCI:   true,
		},
		{
			name:         "single chapter Vol 1 Ch 1 with Volume=1 Number=1 stays chapter",
			filename:     "Starlight Almanac Vol. 01 Ch. 001.cbz",
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "1", Number: "1"},
			wantIsVol:    false,
			wantVolStart: f64(1),
			wantVolEnd:   f64(1),
			wantChStart:  f64(1),
			wantFromCI:   true,
		},
		{
			name:         "single chapter Ch.001 with Volume=1 Number=1 stays chapter",
			filename:     "Ch.001.cbz",
			ci:           &media.ComicInfo{Series: testComicSeries, Volume: "1", Number: "1"},
			wantIsVol:    false,
			wantVolStart: f64(1),
			wantVolEnd:   f64(1),
			wantChStart:  f64(1),
			wantFromCI:   true,
		},
		{
			name:         "volume filename with nil ComicInfo stays filename volume pack",
			filename:     "Starlight Almanac - Vol. 05.cbz",
			ci:           nil,
			wantIsVol:    true,
			wantVolStart: f64(5),
			wantVolEnd:   f64(5),
			wantFromCI:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := media.ResolveArchiveNumbers(domain.ParseReleaseTitle(tt.filename), tt.ci)
			assertResolvedNumbers(t, got, tt.wantIsVol, tt.wantVolStart, tt.wantVolEnd, tt.wantChStart, tt.wantFromCI)
		})
	}
}

func assertResolvedNumbers(t *testing.T, got media.ResolvedArchiveNumbers, wantVol bool, wantVStart, wantVEnd, wantChStart *float64, wantFromCI bool) {
	t.Helper()
	if got.IsVolumePack != wantVol || got.FromComicInfo != wantFromCI {
		t.Fatalf("IsVolumePack=%v FromComicInfo=%v; want %v / %v (got=%+v)", got.IsVolumePack, got.FromComicInfo, wantVol, wantFromCI, got)
	}
	assertOptFloat(t, "VolumeStart", got.VolumeStart, wantVStart)
	assertOptFloat(t, "VolumeEnd", got.VolumeEnd, wantVEnd)
	assertOptFloat(t, "ChapterStart", got.ChapterStart, wantChStart)
}

func assertOptFloat(t *testing.T, label string, got, want *float64) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	if got != nil && *got != *want {
		t.Fatalf("%s = %v, want %v", label, *got, *want)
	}
}
