package main

import (
	"context"
	"embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/downloadclient"
	"github.com/ddervisis/ChapterCity/internal/ent/historyevent"
	"github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/ent/mediafile"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
)

//go:embed covers/*.webp
var embeddedCovers embed.FS

type demoSeries struct {
	slug       string
	title      string
	romaji     string
	native     string
	coverFile  string
	mediaType  series.MediaType
	readMode   series.ReadingMode
	status     series.PublicationStatus
	year       int
	startDate  string
	genres     []string
	authors    []string
	artists    []string
	themes     []string
	score      int
	synopsis   string
	volumes    int
	chPerVol   int
	ownedChs   int
	volPackEnd int
}

const genreFantasy = "Fantasy"

func demoCatalog() []demoSeries {
	return []demoSeries{
		{
			slug: "starlight-almanac", title: "Starlight Almanac", romaji: "Hoshikuzu Koyomi", native: "星屑暦",
			coverFile: "starlight_almanac.webp", mediaType: series.MediaTypeManga, readMode: series.ReadingModeRtl,
			status: series.PublicationStatusReleasing, year: 2022, startDate: "2022-04-12",
			genres: []string{"Adventure", genreFantasy, "Slice of Life"}, authors: []string{"Aoi Takahashi"}, artists: []string{"Ren Sato"},
			themes: []string{"Astronomy", "Travel", "Found Family"}, score: 86,
			synopsis: "Apprentice celestial cartographer Mira charts forgotten constellations across mountain observatories, uncovering star maps that guide travelers between drifting cloud islands.",
			volumes:  3, chPerVol: 5, ownedChs: 12, volPackEnd: 2,
		},
		{
			slug: "iron-lantern", title: "Iron Lantern", romaji: "Cheol-deung", native: "철등",
			coverFile: "iron_lantern.webp", mediaType: series.MediaTypeManhwa, readMode: series.ReadingModeLongStrip,
			status: series.PublicationStatusReleasing, year: 2023, startDate: "2023-09-04",
			genres: []string{"Action", genreFantasy, "Mystery"}, authors: []string{"Joon Park"}, artists: []string{"Minseo Kang"},
			themes: []string{"Martial Arts", "Ruins", "Supernatural"}, score: 88,
			synopsis: "Armed with a forged lantern that reveals hidden ley lines, a wandering blade-smith descends into misty mountain sanctuaries to reclaim his guild's lost relics.",
			volumes:  2, chPerVol: 6, ownedChs: 9, volPackEnd: 1,
		},
		{
			slug: "clockwork-orchard", title: "Clockwork Orchard", romaji: "Haguruma Kajuen", native: "歯車果樹園",
			coverFile: "clockwork_orchard.webp", mediaType: series.MediaTypeManga, readMode: series.ReadingModeRtl,
			status: series.PublicationStatusReleasing, year: 2021, startDate: "2021-10-18",
			genres: []string{genreFantasy, "Slice of Life", "Sci-Fi"}, authors: []string{"Haruka Morita"}, artists: []string{"Haruka Morita"},
			themes: []string{"Steampunk", "Botany", "Crafting"}, score: 84,
			synopsis: "Inside a sunlit brass conservatory perched above an industrial valley, young tinkerer Theo tends crystalline saplings powered by antique clockwork.",
			volumes:  3, chPerVol: 4, ownedChs: 12, volPackEnd: 3,
		},
		{
			slug: "glass-harbor", title: "Glass Harbor", romaji: "Garasu Minato", native: "硝子港",
			coverFile: "glass_harbor.webp", mediaType: series.MediaTypeManga, readMode: series.ReadingModeRtl,
			status: series.PublicationStatusFinished, year: 2019, startDate: "2019-06-02",
			genres: []string{"Drama", "Mystery", "Slice of Life"}, authors: []string{"Kenji Fujimoto"}, artists: []string{"Nana Arai"},
			themes: []string{"Coastal Town", "Railways", "Detective"}, score: 89,
			synopsis: "A retired archivist steps off the coastal cliffside train at sunset to investigate a decades-old maritime ledger left behind at the Glass Harbor lighthouse.",
			volumes:  2, chPerVol: 5, ownedChs: 10, volPackEnd: 2,
		},
		{
			slug: "cinder-and-compass", title: "Cinder & Compass", romaji: "Hinoko to Rashinban", native: "火の粉と羅針盤",
			coverFile: "cinder_compass.webp", mediaType: series.MediaTypeManga, readMode: series.ReadingModeRtl,
			status: series.PublicationStatusReleasing, year: 2024, startDate: "2024-01-22",
			genres: []string{"Action", "Adventure", "Comedy"}, authors: []string{"Sora Watanabe"}, artists: []string{"Kaito Ono"},
			themes: []string{"Sky Couriers", "Guilds"}, score: 82,
			synopsis: "Rooftop courier Kai races across canyon bridges with an ember-forged compass that always points toward the most urgent delivery in the kingdom.",
			volumes:  2, chPerVol: 5, ownedChs: 6, volPackEnd: 0,
		},
		{
			slug: "paper-moon-chronicles", title: "Paper Moon Chronicles", romaji: "Origami Tsuki", native: "折り紙月",
			coverFile: "paper_moon.webp", mediaType: series.MediaTypeWebtoon, readMode: series.ReadingModeLongStrip,
			status: series.PublicationStatusReleasing, year: 2025, startDate: "2025-02-10",
			genres: []string{genreFantasy, "Adventure"}, authors: []string{"Yuna Han"}, artists: []string{"Seojin Lee"},
			themes: []string{"Magic Library", "Origami"}, score: 85,
			synopsis: "Every night a tower of parchment rises above the cloud sea, summoning origami cranes carrying unwritten stories from across the realm.",
			volumes:  2, chPerVol: 5, ownedChs: 7, volPackEnd: 1,
		},
	}
}

type seedIDs struct {
	starlightID     uuid.UUID
	ironID          uuid.UUID
	cinderID        uuid.UUID
	starlightCh13ID uuid.UUID
	ironCh10ID      uuid.UUID
}

func seedDemoDatabase(ctx context.Context, cfgDir, mangaDir, mockBaseURL string) (string, error) {
	store, err := db.Open(ctx, filepath.Join(cfgDir, "chaptercity.db"))
	if err != nil {
		return "", err
	}
	defer func() { _ = store.Close() }()

	wc := store.WriteClient()
	qp, err := wc.QualityProfile.Query().First(ctx)
	if err != nil {
		return "", fmt.Errorf("query default quality profile: %w", err)
	}
	rp, _ := wc.ReleaseProfile.Query().First(ctx)

	libCreate := wc.Library.Create().
		SetName("Manga").
		SetRootPath(mangaDir).
		SetDefaultQualityProfileID(qp.ID)
	if rp != nil {
		libCreate = libCreate.SetDefaultReleaseProfileID(rp.ID)
	}
	lib, err := libCreate.Save(ctx)
	if err != nil {
		return "", fmt.Errorf("create demo root folder: %w", err)
	}

	cbzClient, err := wc.DownloadClient.Query().Where(downloadclient.KindEQ(downloadclient.KindBuiltinCbz)).First(ctx)
	if err != nil {
		return "", fmt.Errorf("query builtin cbz client: %w", err)
	}
	qbitClient, err := wc.DownloadClient.Create().
		SetName("qBittorrent").
		SetKind(downloadclient.KindQbittorrent).
		SetEnabled(false).
		SetHost("qbittorrent").
		SetPort(8080).
		SetCategory("chaptercity").
		Save(ctx)
	if err != nil {
		return "", fmt.Errorf("create demo qbit client: %w", err)
	}

	torzIdxID, err := seedMockIndexers(ctx, wc, mockBaseURL)
	if err != nil {
		return "", err
	}

	ids, err := seedDemoCatalog(ctx, wc, cfgDir, lib.ID, qp.ID)
	if err != nil {
		return "", err
	}

	if err := seedDemoActivity(ctx, wc, cbzClient.ID, qbitClient.ID, torzIdxID, ids); err != nil {
		return "", err
	}

	return ids.starlightID.String(), nil
}

func seedMockIndexers(ctx context.Context, wc *ent.Client, mockBaseURL string) (uuid.UUID, error) {
	torz, err := wc.Indexer.Create().
		SetName("NorthStar Tracker").
		SetKind(indexer.KindTorznab).
		SetEnabled(true).
		SetEnableRss(true).
		SetEnableInteractiveSearch(true).
		SetEnableAutoSearch(true).
		SetBaseURL(mockBaseURL + "/torznab").
		SetCategoriesJSON([]int{7030}).
		SetPriority(10).
		Save(ctx)
	if err != nil {
		return uuid.Nil, fmt.Errorf("create mock torznab indexer: %w", err)
	}
	if _, err := wc.Indexer.Create().
		SetName("Lantern Usenet").
		SetKind(indexer.KindNewznab).
		SetEnabled(true).
		SetEnableRss(true).
		SetEnableInteractiveSearch(true).
		SetEnableAutoSearch(true).
		SetBaseURL(mockBaseURL + "/newznab").
		SetCategoriesJSON([]int{7030}).
		SetPriority(15).
		Save(ctx); err != nil {
		return uuid.Nil, fmt.Errorf("create mock newznab indexer: %w", err)
	}
	return torz.ID, nil
}

func seedDemoCatalog(ctx context.Context, wc *ent.Client, cfgDir string, libID, qpID uuid.UUID) (seedIDs, error) {
	now := time.Now().UTC()
	coverDir := filepath.Join(cfgDir, "media", "covers")
	if err := os.MkdirAll(coverDir, 0o750); err != nil {
		return seedIDs{}, err
	}

	var ids seedIDs
	for idx, ds := range demoCatalog() {
		ser, err := wc.Series.Create().
			SetLibraryID(libID).
			SetQualityProfileID(qpID).
			SetSlug(ds.slug).
			SetFolderName(ds.title).
			SetTitleCanonical(ds.title).
			SetTitleRomaji(ds.romaji).
			SetTitleNative(ds.native).
			SetMediaType(ds.mediaType).
			SetReadingMode(ds.readMode).
			SetPublicationStatus(ds.status).
			SetMonitored(true).
			SetMonitorNewChapters(true).
			SetSynopsisHTML(ds.synopsis).
			SetStartYear(ds.year).
			SetStartDate(ds.startDate).
			SetGenresJSON(ds.genres).
			SetExtraMetaJSON(domain.SeriesExtraMeta{
				Authors:      ds.authors,
				Artists:      ds.artists,
				Themes:       ds.themes,
				AniListScore: new(ds.score),
			}).
			Save(ctx)
		if err != nil {
			return seedIDs{}, err
		}

		coverBytes, err := embeddedCovers.ReadFile("covers/" + ds.coverFile)
		if err != nil {
			return seedIDs{}, fmt.Errorf("read embedded cover %s: %w", ds.coverFile, err)
		}
		coverKey := ser.ID.String() + "_demo.webp"
		if err := os.WriteFile(filepath.Join(coverDir, coverKey), coverBytes, 0o600); err != nil {
			return seedIDs{}, err
		}
		if _, err := wc.Series.UpdateOneID(ser.ID).SetCoverKey(coverKey).Save(ctx); err != nil {
			return seedIDs{}, err
		}

		switch ds.slug {
		case "starlight-almanac":
			ids.starlightID = ser.ID
		case "iron-lantern":
			ids.ironID = ser.ID
		case "cinder-and-compass":
			ids.cinderID = ser.ID
		}

		if err := seedSeriesVolumes(ctx, wc, ser.ID, ds, idx, now, &ids); err != nil {
			return seedIDs{}, err
		}
	}

	return ids, nil
}

func seedSeriesVolumes(ctx context.Context, wc *ent.Client, seriesID uuid.UUID, ds demoSeries, idx int, now time.Time, ids *seedIDs) error {
	chCounter := 0
	for vNum := 1; vNum <= ds.volumes; vNum++ {
		volRel := now.AddDate(0, -(ds.volumes-vNum+1)*3, -idx*5)
		vol, err := wc.Volume.Create().
			SetSeriesID(seriesID).
			SetVolumeNumber(float64(vNum)).
			SetVolumeDisplay(strconv.Itoa(vNum)).
			SetTitle(fmt.Sprintf("Volume %d", vNum)).
			SetMonitored(true).
			SetReleaseDate(volRel).
			Save(ctx)
		if err != nil {
			return err
		}

		volPackMFID, err := maybeSeedVolumePack(ctx, wc, seriesID, ds, vNum)
		if err != nil {
			return err
		}

		if err := seedVolumeChapters(ctx, wc, seriesID, vol.ID, ds, volPackMFID, &chCounter, now, ids); err != nil {
			return err
		}
	}
	return nil
}

func maybeSeedVolumePack(ctx context.Context, wc *ent.Client, seriesID uuid.UUID, ds demoSeries, vNum int) (*uuid.UUID, error) {
	if vNum > ds.volPackEnd {
		return nil, nil
	}
	mf, err := wc.MediaFile.Create().
		SetSeriesID(seriesID).
		SetRelativePath(fmt.Sprintf("%s/Vol.%02d [Lantern Press].cbz", ds.title, vNum)).
		SetFileFormat(mediafile.FileFormatCbz).
		SetSizeBytes(int64(118_000_000 + vNum*14_500_000)).
		SetPageCount(184 + vNum*8).
		SetQualityTier(mediafile.QualityTierOfficialDigitalVolume).
		SetLanguageCode("en").
		SetScanlatorGroup("Lantern Press").
		SetIsVolumePack(true).
		SetVolumeNumber(float64(vNum)).
		SetChapterStart(float64((vNum-1)*ds.chPerVol + 1)).
		SetChapterEnd(float64(vNum * ds.chPerVol)).
		SetReleaseTitle(fmt.Sprintf("%s Vol.%02d (Digital) [Lantern Press]", ds.title, vNum)).
		SetMatchConfidence(100).
		SetMatchSource(mediafile.MatchSourceComicinfo).
		Save(ctx)
	if err != nil {
		return nil, err
	}
	id := mf.ID
	return &id, nil
}

func seedVolumeChapters(ctx context.Context, wc *ent.Client, seriesID, volID uuid.UUID, ds demoSeries, volPackMFID *uuid.UUID, chCounter *int, now time.Time, ids *seedIDs) error {
	adjectives := []string{"First", "Brass", "Silver", "Amber", "Lantern", "Quiet"}
	for range ds.chPerVol {
		*chCounter++
		n := *chCounter
		chRel := now.AddDate(0, 0, -(ds.volumes*ds.chPerVol-n)*10-2)
		chCreate := wc.Chapter.Create().
			SetSeriesID(seriesID).
			SetVolumeID(volID).
			SetChapterKind(chapter.ChapterKindMain).
			SetNumberNumeric(float64(n)).
			SetNumberDisplay(strconv.Itoa(n)).
			SetTitle(fmt.Sprintf("The %s Meridian", adjectives[n%len(adjectives)])).
			SetMonitored(true).
			SetReleasedAt(chRel).
			SetMetadataSource(chapter.MetadataSourceMangadex)

		if volPackMFID != nil {
			chCreate = chCreate.SetMediaFileID(*volPackMFID)
		} else if n <= ds.ownedChs {
			mf, err := wc.MediaFile.Create().
				SetSeriesID(seriesID).
				SetRelativePath(fmt.Sprintf("%s/Ch.%03d [SampleGroup].cbz", ds.title, n)).
				SetFileFormat(mediafile.FileFormatCbz).
				SetSizeBytes(int64(18_400_000 + n*650_000)).
				SetPageCount(28 + (n % 12)).
				SetQualityTier(mediafile.QualityTierDirectWebChapter).
				SetLanguageCode("en").
				SetScanlatorGroup("SampleGroup").
				SetIsVolumePack(false).
				SetChapterStart(float64(n)).
				SetChapterEnd(float64(n)).
				SetReleaseTitle(fmt.Sprintf("%s Ch.%03d [SampleGroup]", ds.title, n)).
				SetMatchConfidence(95).
				SetMatchSource(mediafile.MatchSourceFilename).
				Save(ctx)
			if err != nil {
				return err
			}
			chCreate = chCreate.SetMediaFileID(mf.ID)
		}

		chRow, err := chCreate.Save(ctx)
		if err != nil {
			return err
		}
		if ds.slug == "starlight-almanac" && n == 13 {
			ids.starlightCh13ID = chRow.ID
		}
		if ds.slug == "iron-lantern" && n == 10 {
			ids.ironCh10ID = chRow.ID
		}
	}
	return nil
}

func seedDemoActivity(ctx context.Context, wc *ent.Client, cbzID, qbitID, torzIdxID uuid.UUID, ids seedIDs) error {
	now := time.Now().UTC()
	if _, err := wc.TrackedDownload.Create().
		SetDownloadClientID(cbzID).
		SetExternalID("cbz-demo-1").
		SetSeriesID(ids.starlightID).
		SetNillableChapterID(&ids.starlightCh13ID).
		SetReleaseTitle("Starlight Almanac Ch. 13 [SampleGroup]").
		SetProtocol(trackeddownload.ProtocolDirect).
		SetQualityTier(trackeddownload.QualityTierDirectWebChapter).
		SetLanguageCode("en").
		SetScanlatorGroup("SampleGroup").
		SetState(trackeddownload.StateDownloading).
		SetProgressPct(53).
		SetPagesDone(18).
		SetPagesTotal(34).
		SetSizeBytes(24_800_000).
		SetStatusMessage("Downloading page 18 / 34").
		SetGrabbedAt(now.Add(-2 * time.Minute)).
		Save(ctx); err != nil {
		return err
	}

	if _, err := wc.TrackedDownload.Create().
		SetDownloadClientID(qbitID).
		SetExternalID("qbit-demo-hash-2").
		SetSeriesID(ids.ironID).
		SetNillableChapterID(&ids.ironCh10ID).
		SetIndexerID(torzIdxID).
		SetReleaseTitle("Iron Lantern Vol. 02 (Digital) [Lantern Press]").
		SetProtocol(trackeddownload.ProtocolTorrent).
		SetQualityTier(trackeddownload.QualityTierOfficialDigitalVolume).
		SetLanguageCode("en").
		SetScanlatorGroup("Lantern Press").
		SetState(trackeddownload.StateDownloading).
		SetProgressPct(68).
		SetSizeBytes(148_200_000).
		SetStatusMessage("Downloading via qBittorrent").
		SetGrabbedAt(now.Add(-7 * time.Minute)).
		Save(ctx); err != nil {
		return err
	}

	if _, err := wc.TrackedDownload.Create().
		SetDownloadClientID(qbitID).
		SetExternalID("qbit-demo-hash-3").
		SetSeriesID(ids.cinderID).
		SetIndexerID(torzIdxID).
		SetReleaseTitle("Cinder & Compass Vol. 01-02 Omnibus Pack [NorthStar]").
		SetProtocol(trackeddownload.ProtocolTorrent).
		SetQualityTier(trackeddownload.QualityTierScanlatorVolume).
		SetLanguageCode("en").
		SetScanlatorGroup("NorthStar").
		SetState(trackeddownload.StateImportPending).
		SetProgressPct(100).
		SetSizeBytes(214_500_000).
		SetStatusMessage("Multi-volume archive requires chapter mapping in Manual Import").
		SetGrabbedAt(now.Add(-19 * time.Minute)).
		Save(ctx); err != nil {
		return err
	}

	if _, err := wc.HistoryEvent.Create().
		SetSeriesID(ids.starlightID).
		SetEventType(historyevent.EventTypeImported).
		SetReleaseTitle("Starlight Almanac Vol. 02 (Digital) [Lantern Press]").
		SetSourceName("NorthStar Tracker").
		SetQualityTier("official_digital_volume").
		SetLanguageCode("en").
		SetDetailsJSON(map[string]any{"verified": true, "page_count": 192}).
		SetOccurredAt(now.Add(-3 * time.Hour)).
		Save(ctx); err != nil {
		return err
	}

	return nil
}

func startMockIndexers(ctx context.Context) (*http.Server, string, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}

	now := time.Now().UTC()
	mux := http.NewServeMux()
	mux.HandleFunc("/torznab", mockTorznabHandler(now))
	mux.HandleFunc("/newznab", mockNewznabHandler(now))

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()

	return srv, "http://" + ln.Addr().String(), nil
}

func mockTorznabHandler(now time.Time) http.HandlerFunc {
	fmtDate := func(d time.Duration) string { return now.Add(d).Format(time.RFC1123Z) }
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">
  <channel>
    <title>NorthStar Tracker</title>
    <item>
      <title>Starlight Almanac Vol. 03 (Digital) [Lantern Press]</title>
      <guid>ns-vol-03-off</guid>
      <link>https://releases.example/ns-vol-03-off.torrent</link>
      <comments>https://releases.example/details/ns-vol-03-off</comments>
      <pubDate>%s</pubDate>
      <size>142800000</size>
      <torznab:attr name="seeders" value="48"/>
      <torznab:attr name="peers" value="52"/>
    </item>
    <item>
      <title>Starlight Almanac Vol. 01-03 Batch (Digital) [Lantern Press]</title>
      <guid>ns-vol-01-03-off</guid>
      <link>https://releases.example/ns-vol-01-03.torrent</link>
      <comments>https://releases.example/details/ns-vol-01-03</comments>
      <pubDate>%s</pubDate>
      <size>418500000</size>
      <torznab:attr name="seeders" value="31"/>
      <torznab:attr name="peers" value="35"/>
    </item>
    <item>
      <title>Starlight Almanac Vol. 03 [SampleGroup]</title>
      <guid>ns-vol-03-scan</guid>
      <link>https://releases.example/ns-vol-03-scan.torrent</link>
      <comments>https://releases.example/details/ns-vol-03-scan</comments>
      <pubDate>%s</pubDate>
      <size>126400000</size>
      <torznab:attr name="seeders" value="19"/>
      <torznab:attr name="peers" value="22"/>
    </item>
    <item>
      <title>Starlight Almanac Ch. 014 [SampleGroup]</title>
      <guid>ns-ch-14-sg</guid>
      <link>https://releases.example/ns-ch-14-sg.torrent</link>
      <comments>https://releases.example/details/ns-ch-14-sg</comments>
      <pubDate>%s</pubDate>
      <size>24600000</size>
      <torznab:attr name="seeders" value="27"/>
      <torznab:attr name="peers" value="29"/>
    </item>
    <item>
      <title>Starlight Almanac Ch. 015 [CelestialScans]</title>
      <guid>ns-ch-15-cs</guid>
      <link>https://releases.example/ns-ch-15-cs.torrent</link>
      <comments>https://releases.example/details/ns-ch-15-cs</comments>
      <pubDate>%s</pubDate>
      <size>22100000</size>
      <torznab:attr name="seeders" value="14"/>
      <torznab:attr name="peers" value="16"/>
    </item>
  </channel>
</rss>`,
			fmtDate(-18*time.Hour),
			fmtDate(-6*24*time.Hour),
			fmtDate(-3*24*time.Hour),
			fmtDate(-2*24*time.Hour),
			fmtDate(-5*time.Hour),
		)
	}
}

func mockNewznabHandler(now time.Time) http.HandlerFunc {
	fmtDate := func(d time.Duration) string { return now.Add(d).Format(time.RFC1123Z) }
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <title>Lantern Usenet</title>
    <item>
      <title>Starlight Almanac Vol. 03 (Digital) [Lantern Press]</title>
      <guid>lu-vol-03-off</guid>
      <link>https://usenet.example/lu-vol-03.nzb</link>
      <comments>https://usenet.example/details/lu-vol-03</comments>
      <pubDate>%s</pubDate>
      <size>143100000</size>
    </item>
    <item>
      <title>Starlight Almanac Ch. 015 (Official) [Lantern Press]</title>
      <guid>lu-ch-15-off</guid>
      <link>https://usenet.example/lu-ch-15.nzb</link>
      <comments>https://usenet.example/details/lu-ch-15</comments>
      <pubDate>%s</pubDate>
      <size>26900000</size>
    </item>
    <item>
      <title>Starlight Almanac Ch. 013 [FR] [EtoileScans]</title>
      <guid>lu-ch-13-fr</guid>
      <link>https://usenet.example/lu-ch-13-fr.nzb</link>
      <comments>https://usenet.example/details/lu-ch-13-fr</comments>
      <pubDate>%s</pubDate>
      <size>19800000</size>
    </item>
  </channel>
</rss>`,
			fmtDate(-16*time.Hour),
			fmtDate(-4*time.Hour),
			fmtDate(-9*24*time.Hour),
		)
	}
}
