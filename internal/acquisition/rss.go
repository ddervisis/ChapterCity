package acquisition

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/decision"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/indexer"
	"github.com/ddervisis/ChapterCity/internal/library"
)

// RSSSyncResult summarizes one automated RSS & Direct Scanlator sync pass.
type RSSSyncResult struct {
	IndexersPolled  int
	SeriesChecked   int
	ReleasesGrabbed int
	Warnings        []string
}

type rssSeriesState struct {
	series           *ent.Series
	qp               domain.QualityProfileSpec
	rp               *domain.ReleaseProfileSpec
	blocklist        []string
	activeChapterIDs map[uuid.UUID]struct{}
	activeVolumeIDs  map[uuid.UUID]struct{}
	wantedVolumes    []*ent.Volume
	wantedChapters   []*ent.Chapter // monitored missing or cutoff-unmet chapters
}

// RunRSSSync polls enabled RSS-capable indexers (Torznab/Newznab feeds + linked direct scanlators),
// runs the Decision Engine against monitored missing/cutoff-unmet chapters, and auto-grabs top accepted releases.
func (s *Service) RunRSSSync(ctx context.Context) (*RSSSyncResult, error) {
	res := &RSSSyncResult{}

	idxRows, err := s.store.ReadClient().Indexer.Query().
		Where(entindexer.EnabledEQ(true), entindexer.EnableRssEQ(true)).
		Order(ent.Asc(entindexer.FieldPriority)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list rss indexers: %w", err)
	}
	if len(idxRows) == 0 {
		return res, nil
	}

	states, err := s.loadMonitoredRSSStates(ctx)
	if err != nil {
		return nil, err
	}
	res.SeriesChecked = len(states)
	if len(states) == 0 {
		return res, nil
	}

	priorities := make(map[string]int, len(idxRows))
	var (
		feedIndexers   []*ent.Indexer
		directIndexers []*ent.Indexer
	)
	for _, r := range idxRows {
		priorities[r.ID.String()] = r.Priority
		if r.Kind == entindexer.KindTorznab || r.Kind == entindexer.KindNewznab {
			feedIndexers = append(feedIndexers, r)
		} else {
			directIndexers = append(directIndexers, r)
		}
	}

	// 1. Poll Torznab/Newznab RSS feeds once per indexer and match against monitored series.
	if len(feedIndexers) > 0 {
		s.pollRSSFeeds(ctx, feedIndexers, states, priorities, res)
	}

	// 2. Poll direct scanlator / MangaDex indexers for monitored series with missing/upgradeable chapters.
	if len(directIndexers) > 0 {
		s.pollDirectRSS(ctx, directIndexers, states, priorities, res)
	}

	return res, nil
}

func (s *Service) loadMonitoredRSSStates(ctx context.Context) ([]*rssSeriesState, error) {
	seriesRows, err := s.store.ReadClient().Series.Query().
		Where(series.MonitoredEQ(true)).
		WithLibrary(func(lq *ent.LibraryQuery) { lq.WithDefaultReleaseProfile() }).
		WithQualityProfile().
		WithReleaseProfile().
		WithAliases().
		WithVolumes().
		WithBlocklistItems().
		WithChapters(func(cq *ent.ChapterQuery) {
			cq.Where(chapter.MonitoredEQ(true)).
				WithMediaFile().
				WithVolume().
				Order(ent.Desc(chapter.FieldNumberNumeric))
		}).
		WithTrackedDownloads(func(tq *ent.TrackedDownloadQuery) {
			tq.Where(trackeddownload.StateIn(
				trackeddownload.StateQueued,
				trackeddownload.StateDownloading,
				trackeddownload.StateCompleted,
				trackeddownload.StateImporting,
				trackeddownload.StateImportPending,
			))
		}).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load monitored series for rss sync: %w", err)
	}

	globalHideDecimals := s.getHideDecimalChapters(ctx)
	var states []*rssSeriesState
	for _, ser := range seriesRows {
		hideDecimals := domain.EffectiveHideDecimalChapters(ser.HideDecimalChapters, globalHideDecimals)
		st := buildRSSSeriesState(ser, hideDecimals)
		if len(st.wantedChapters) > 0 {
			states = append(states, st)
		}
	}
	return states, nil
}

func buildRSSSeriesState(ser *ent.Series, hideDecimals bool) *rssSeriesState {
	qp := library.QualityProfileToSpec(ser.Edges.QualityProfile)
	effectiveRP := ser.Edges.ReleaseProfile
	if effectiveRP == nil && ser.Edges.Library != nil {
		effectiveRP = ser.Edges.Library.Edges.DefaultReleaseProfile
	}
	rp := library.ReleaseProfileToSpec(effectiveRP)

	bl := make([]string, 0, len(ser.Edges.BlocklistItems))
	for _, b := range ser.Edges.BlocklistItems {
		bl = append(bl, b.ReleaseTitle)
	}
	activeCh := make(map[uuid.UUID]struct{})
	activeVol := make(map[uuid.UUID]struct{})
	for _, td := range ser.Edges.TrackedDownloads {
		if td.ChapterID != nil {
			activeCh[*td.ChapterID] = struct{}{}
		}
		if td.VolumeID != nil {
			activeVol[*td.VolumeID] = struct{}{}
		}
	}

	wantedChs := collectWantedChapters(ser.Edges.Chapters, qp, activeCh, activeVol, hideDecimals)
	return &rssSeriesState{
		series:           ser,
		qp:               qp,
		rp:               rp,
		blocklist:        bl,
		activeChapterIDs: activeCh,
		activeVolumeIDs:  activeVol,
		wantedVolumes:    collectWantedVolumes(ser.Edges.Volumes, wantedChs, activeVol),
		wantedChapters:   wantedChs,
	}
}

func collectWantedVolumes(vols []*ent.Volume, wantedChs []*ent.Chapter, activeVol map[uuid.UUID]struct{}) []*ent.Volume {
	needed := make(map[uuid.UUID]struct{})
	for _, ch := range wantedChs {
		if ch.VolumeID != nil {
			needed[*ch.VolumeID] = struct{}{}
		}
	}
	var out []*ent.Volume
	for _, v := range vols {
		if !v.Monitored {
			continue
		}
		if _, busy := activeVol[v.ID]; busy {
			continue
		}
		if _, ok := needed[v.ID]; ok {
			out = append(out, v)
		}
	}
	return out
}

func collectWantedChapters(chs []*ent.Chapter, qp domain.QualityProfileSpec, activeCh, activeVol map[uuid.UUID]struct{}, hideDecimals bool) []*ent.Chapter {
	cutoffRank, _ := qp.TierRank(qp.CutoffTier)
	var wanted []*ent.Chapter
	for _, ch := range chs {
		if domain.IsChapterHiddenDecimal(ch.NumberNumeric, ch.MediaFileID != nil, hideDecimals) {
			continue
		}
		if _, busy := activeCh[ch.ID]; busy {
			continue
		}
		if ch.VolumeID != nil {
			if _, busyVol := activeVol[*ch.VolumeID]; busyVol {
				continue
			}
		}
		if ch.MediaFileID == nil {
			wanted = append(wanted, ch)
			continue
		}
		if qp.UpgradeAllowed && ch.Edges.MediaFile != nil {
			existingRank, _ := qp.TierRank(domain.QualityTier(ch.Edges.MediaFile.QualityTier))
			if existingRank < cutoffRank {
				wanted = append(wanted, ch)
			}
		}
	}
	return wanted
}

func (s *Service) pollRSSFeeds(
	ctx context.Context,
	feedIndexers []*ent.Indexer,
	states []*rssSeriesState,
	priorities map[string]int,
	res *RSSSyncResult,
) {
	titleIndex := indexSeriesByNormalizedTitle(states)

	var allReleases []indexer.Release
	for _, row := range feedIndexers {
		if ctx.Err() != nil {
			return
		}
		client, err := s.buildIndexerClient(ctx, row)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: %v", row.Name, err))
			continue
		}
		res.IndexersPolled++
		rels, err := client.RSS(ctx, row.CategoriesJSON, 100)
		s.recordIndexerCheck(ctx, row.ID, err)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s RSS: %v", row.Name, indexer.RedactURLError(err)))
			continue
		}
		allReleases = append(allReleases, rels...)
	}

	if len(allReleases) == 0 {
		return
	}

	bySeries := make(map[uuid.UUID][]indexer.Release)
	stateByID := make(map[uuid.UUID]*rssSeriesState, len(states))
	for _, st := range states {
		stateByID[st.series.ID] = st
	}
	for _, rel := range allReleases {
		norm := domain.NormalizeTitle(rel.Title)
		for key, matchedStates := range titleIndex {
			if key != "" && strings.Contains(norm, key) {
				for _, st := range matchedStates {
					bySeries[st.series.ID] = append(bySeries[st.series.ID], rel)
				}
			}
		}
	}

	for sid, rels := range bySeries {
		st := stateByID[sid]
		s.grabAcceptedForSeriesState(ctx, st, rels, priorities, res)
	}
}

func indexSeriesByNormalizedTitle(states []*rssSeriesState) map[string][]*rssSeriesState {
	idx := make(map[string][]*rssSeriesState)
	add := func(raw string, st *rssSeriesState) {
		norm := domain.NormalizeTitle(raw)
		if len(norm) < 3 {
			return
		}
		for _, existing := range idx[norm] {
			if existing.series.ID == st.series.ID {
				return
			}
		}
		idx[norm] = append(idx[norm], st)
	}

	for _, st := range states {
		add(st.series.TitleCanonical, st)
		add(st.series.TitleRomaji, st)
		for _, a := range st.series.Edges.Aliases {
			add(a.Alias, st)
		}
	}
	return idx
}

func (s *Service) pollDirectRSS(
	ctx context.Context,
	directIndexers []*ent.Indexer,
	states []*rssSeriesState,
	priorities map[string]int,
	res *RSSSyncResult,
) {
	polledIDs := make(map[uuid.UUID]struct{})
	for _, st := range states {
		if ctx.Err() != nil {
			return
		}
		aliases := make([]string, 0, len(st.series.Edges.Aliases))
		for _, a := range st.series.Edges.Aliases {
			aliases = append(aliases, a.Alias)
		}
		q := indexer.SearchQuery{
			SeriesTitle: st.series.TitleCanonical,
			Aliases:     aliases,
			Limit:       30,
		}
		if st.series.MangadexID != nil {
			q.MangaDexID = *st.series.MangadexID
		}

		rels, warns := s.fanOutSearch(ctx, directIndexers, q)
		for _, r := range directIndexers {
			polledIDs[r.ID] = struct{}{}
		}
		res.Warnings = append(res.Warnings, warns...)
		s.grabAcceptedForSeriesState(ctx, st, rels, priorities, res)

		// Polite pause between series polls to avoid hammering direct scanlator sites.
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	res.IndexersPolled += len(polledIDs)
}

func (s *Service) grabAcceptedForSeriesState(
	ctx context.Context,
	st *rssSeriesState,
	rels []indexer.Release,
	priorities map[string]int,
	res *RSSSyncResult,
) {
	if len(rels) == 0 || len(st.wantedChapters) == 0 {
		return
	}

	// Cap grabs per series per RSS pass to avoid runaway bursts on newly added huge series.
	const maxGrabsPerSeriesPass = 5
	grabbedHere := 0
	grabbedKeys := make(map[string]struct{})

	// 1. Evaluate monitored Volume packs first so a clean multi-chapter volume pack is grabbed once
	// with VolumeID set (never re-grabbed per individual chapter).
	grabbedHere += s.grabRSSVolumes(ctx, st, rels, priorities, grabbedKeys, maxGrabsPerSeriesPass, res)
	if grabbedHere >= maxGrabsPerSeriesPass || ctx.Err() != nil {
		return
	}

	// 2. Evaluate remaining individual missing/cutoff-unmet chapters.
	for _, ch := range st.wantedChapters {
		if grabbedHere >= maxGrabsPerSeriesPass || ctx.Err() != nil {
			return
		}
		if st.isChapterBusy(ch) {
			continue
		}

		evalCtx := buildRSSChapterEvalCtx(st, ch, priorities)
		if _, ok := s.grabTopCandidate(ctx, st, decision.EvaluateReleases(rels, evalCtx), &ch.ID, nil, grabbedKeys); ok {
			st.activeChapterIDs[ch.ID] = struct{}{}
			res.ReleasesGrabbed++
			grabbedHere++
		}
	}
}

func (st *rssSeriesState) isChapterBusy(ch *ent.Chapter) bool {
	if _, busy := st.activeChapterIDs[ch.ID]; busy {
		return true
	}
	if ch.VolumeID != nil {
		if _, busyVol := st.activeVolumeIDs[*ch.VolumeID]; busyVol {
			return true
		}
	}
	return false
}

func buildRSSChapterEvalCtx(st *rssSeriesState, ch *ent.Chapter, priorities map[string]int) decision.EvaluationContext {
	num := ch.NumberNumeric
	evalCtx := decision.EvaluationContext{
		QualityProfile:    st.qp,
		ReleaseProfile:    st.rp,
		TargetChapter:     &num,
		BlocklistedTitles: st.blocklist,
		IndexerPriorities: priorities,
		MinTorrentSeeders: 1,
	}
	if ch.Edges.Volume != nil {
		vn := ch.Edges.Volume.VolumeNumber
		evalCtx.TargetChapterVolume = &vn
	}
	if ch.Edges.MediaFile != nil {
		tier := domain.QualityTier(ch.Edges.MediaFile.QualityTier)
		sc := scoreMediaFileBase(ch.Edges.MediaFile, st.qp, st.rp)
		evalCtx.ExistingTier = &tier
		evalCtx.ExistingScore = &sc
	}
	return evalCtx
}

func (st *rssSeriesState) lowestOwnedBaselineForVolume(volumeID uuid.UUID) (*domain.QualityTier, *int) {
	var monChs []*ent.Chapter
	for _, ch := range st.series.Edges.Chapters {
		if ch.VolumeID != nil && *ch.VolumeID == volumeID && ch.Monitored {
			monChs = append(monChs, ch)
		}
	}
	return lowestOwnedBaselineAcrossChapters(monChs, st.qp, st.rp)
}

func (st *rssSeriesState) markCoveredVolumesActive(grabbed decision.EvaluatedRelease, targetVolID uuid.UUID) {
	st.activeVolumeIDs[targetVolID] = struct{}{}
	if grabbed.Parsed.VolumeStart == nil {
		return
	}
	start := *grabbed.Parsed.VolumeStart
	end := start
	if grabbed.Parsed.VolumeEnd != nil && *grabbed.Parsed.VolumeEnd > end {
		end = *grabbed.Parsed.VolumeEnd
	}
	for _, v := range st.series.Edges.Volumes {
		if v.VolumeNumber >= start && v.VolumeNumber <= end {
			st.activeVolumeIDs[v.ID] = struct{}{}
		}
	}
}

func (s *Service) grabRSSVolumes(
	ctx context.Context,
	st *rssSeriesState,
	rels []indexer.Release,
	priorities map[string]int,
	grabbedKeys map[string]struct{},
	maxGrabs int,
	res *RSSSyncResult,
) int {
	grabbed := 0
	for _, vol := range st.wantedVolumes {
		if grabbed >= maxGrabs || ctx.Err() != nil {
			return grabbed
		}
		if _, busy := st.activeVolumeIDs[vol.ID]; busy {
			continue
		}
		volNum := vol.VolumeNumber
		existingTier, existingScore := st.lowestOwnedBaselineForVolume(vol.ID)
		evalCtx := decision.EvaluationContext{
			QualityProfile:    st.qp,
			ReleaseProfile:    st.rp,
			TargetVolume:      &volNum,
			ExistingTier:      existingTier,
			ExistingScore:     existingScore,
			BlocklistedTitles: st.blocklist,
			IndexerPriorities: priorities,
			MinTorrentSeeders: 1,
		}
		if cand, ok := s.grabTopCandidate(ctx, st, decision.EvaluateReleases(rels, evalCtx), nil, &vol.ID, grabbedKeys); ok {
			st.markCoveredVolumesActive(cand, vol.ID)
			res.ReleasesGrabbed++
			grabbed++
		}
	}
	return grabbed
}

func (s *Service) grabTopCandidate(
	ctx context.Context,
	st *rssSeriesState,
	evaluated []decision.EvaluatedRelease,
	chapterID, volumeID *uuid.UUID,
	grabbedKeys map[string]struct{},
) (decision.EvaluatedRelease, bool) {
	for _, cand := range evaluated {
		if !cand.Score.Accepted {
			continue
		}
		dedupKey := strings.ToLower(strings.TrimSpace(cand.Release.DownloadURL))
		if dedupKey == "" {
			dedupKey = strings.ToLower(strings.TrimSpace(cand.Release.Title))
		}
		if _, seen := grabbedKeys[dedupKey]; seen {
			continue
		}

		var idxUUID *uuid.UUID
		if parsedIdx, pErr := uuid.Parse(cand.Release.IndexerID); pErr == nil {
			idxUUID = &parsedIdx
		}
		if gErr := s.GrabRelease(ctx, GrabInput{
			SeriesID:       st.series.ID,
			ChapterID:      chapterID,
			VolumeID:       volumeID,
			IndexerID:      idxUUID,
			ReleaseTitle:   cand.Release.Title,
			IndexerName:    cand.Release.IndexerName,
			Protocol:       cand.Release.Protocol,
			DownloadURL:    cand.Release.DownloadURL,
			QualityTier:    string(cand.Parsed.QualityTier),
			LanguageCode:   cand.Parsed.LanguageCode,
			ScanlatorGroup: cand.Parsed.ScanlatorGroup,
		}); gErr != nil {
			s.logger.Debug("rss auto-grab skipped",
				slog.String("series", st.series.TitleCanonical),
				slog.String("error", gErr.Error()),
			)
			continue
		}

		grabbedKeys[dedupKey] = struct{}{}
		return cand, true
	}
	return decision.EvaluatedRelease{}, false
}
