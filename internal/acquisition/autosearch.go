package acquisition

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/decision"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/chapter"
	"github.com/ddervisis/ChapterCity/internal/ent/series"
	"github.com/ddervisis/ChapterCity/internal/ent/trackeddownload"
	"github.com/ddervisis/ChapterCity/internal/library"
)

// AutoSearchResult summarizes an automatic chapter, volume, or series search run.
type AutoSearchResult struct {
	TargetLabel   string
	Candidates    int
	Grabbed       int
	GrabbedTitles []string
	SkippedReason string
}

// FormatSummary returns a concise human-readable command summary for System -> Tasks.
func (r *AutoSearchResult) FormatSummary() string {
	if r == nil {
		return "Search completed."
	}
	if r.SkippedReason != "" {
		return r.SkippedReason
	}
	if r.Grabbed == 0 {
		return fmt.Sprintf("Searched %s (%d candidate(s), none accepted for missing monitored targets).", r.TargetLabel, r.Candidates)
	}
	if r.Grabbed == 1 && len(r.GrabbedTitles) > 0 {
		return fmt.Sprintf("Grabbed top candidate: %s.", r.GrabbedTitles[0])
	}
	return fmt.Sprintf("Grabbed %d release(s) for %s (top: %s).", r.Grabbed, r.TargetLabel, r.GrabbedTitles[0])
}

// AutoSearchAndGrab executes an automatic search for a single chapter, a single volume,
// or an entire series, grabbing the highest-scoring accepted volume packs first and then
// the highest-scoring accepted candidate for each remaining monitored missing/upgradeable chapter.
func (s *Service) AutoSearchAndGrab(ctx context.Context, req SearchRequest) (*AutoSearchResult, error) {
	req.Auto = true

	if req.ChapterID != nil {
		return s.autoSearchSingleChapter(ctx, req)
	}

	ser, err := s.loadSeriesForAutoSearch(ctx, req.SeriesID)
	if err != nil {
		return nil, err
	}

	state := buildAutoSearchState(ser, req.VolumeID)
	switch strings.ToLower(strings.TrimSpace(req.Scope)) {
	case "chapters":
		state.wantedVolumes = nil
	case "volumes":
		state.wantedChapters = nil
	}
	if len(state.wantedChapters) == 0 && len(state.wantedVolumes) == 0 {
		return &AutoSearchResult{
			TargetLabel:   ser.TitleCanonical,
			SkippedReason: "Skipped search: no monitored missing or upgradeable chapters.",
		}, nil
	}

	resp, err := s.InteractiveSearch(ctx, req)
	if err != nil {
		return nil, err
	}

	res := &AutoSearchResult{
		TargetLabel: resp.TargetLabel,
		Candidates:  len(resp.Candidates),
	}

	volErr := s.grabAcceptedVolumes(ctx, ser.ID, state, resp.Candidates, res)
	chErr := s.grabAcceptedChapters(ctx, ser.ID, state, resp.Candidates, res)
	if res.Grabbed == 0 {
		if volErr != nil {
			return nil, volErr
		}
		if chErr != nil {
			return nil, chErr
		}
	}
	return res, nil
}

func (s *Service) autoSearchSingleChapter(ctx context.Context, req SearchRequest) (*AutoSearchResult, error) {
	resp, err := s.InteractiveSearch(ctx, req)
	if err != nil {
		return nil, err
	}
	res := &AutoSearchResult{
		TargetLabel: resp.TargetLabel,
		Candidates:  len(resp.Candidates),
	}
	for _, cand := range resp.Candidates {
		if !cand.Score.Accepted {
			continue
		}
		if err := s.grabEvaluatedRelease(ctx, req.SeriesID, req.ChapterID, req.VolumeID, cand); err != nil {
			return nil, err
		}
		res.Grabbed = 1
		res.GrabbedTitles = append(res.GrabbedTitles, formatGrabLabel(cand))
		return res, nil
	}
	return res, nil
}

type autoSearchState struct {
	qp              domain.QualityProfileSpec
	wantedChapters  []*ent.Chapter
	wantedVolumes   []*ent.Volume
	wantedChByNum   map[float64]*ent.Chapter
	wantedVolByNum  map[float64]*ent.Volume
	chaptersByVolID map[uuid.UUID][]*ent.Chapter
	coveredChapters map[uuid.UUID]bool
	coveredVolumes  map[uuid.UUID]bool
}

func (s *Service) loadSeriesForAutoSearch(ctx context.Context, seriesID uuid.UUID) (*ent.Series, error) {
	ser, err := s.store.ReadClient().Series.Query().
		Where(series.IDEQ(seriesID)).
		WithQualityProfile().
		WithVolumes().
		WithMediaFiles().
		WithChapters(func(cq *ent.ChapterQuery) {
			cq.Where(chapter.MonitoredEQ(true)).
				WithMediaFile().
				Order(ent.Asc(chapter.FieldNumberNumeric))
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
		Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("load series for auto search: %w", err)
	}
	return ser, nil
}

func buildAutoSearchState(ser *ent.Series, filterVolumeID *uuid.UUID) *autoSearchState {
	qp := library.QualityProfileToSpec(ser.Edges.QualityProfile)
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

	scopedChapters := ser.Edges.Chapters
	if filterVolumeID != nil {
		filtered := make([]*ent.Chapter, 0, len(scopedChapters))
		for _, ch := range scopedChapters {
			if ch.VolumeID != nil && *ch.VolumeID == *filterVolumeID {
				filtered = append(filtered, ch)
			}
		}
		scopedChapters = filtered
	}

	wantedChs := collectWantedChapters(scopedChapters, qp, activeCh, activeVol)
	wantedVols := collectAutoSearchVolumes(ser, wantedChs, activeVol, filterVolumeID)

	st := &autoSearchState{
		qp:              qp,
		wantedChapters:  wantedChs,
		wantedVolumes:   wantedVols,
		wantedChByNum:   make(map[float64]*ent.Chapter, len(wantedChs)),
		wantedVolByNum:  make(map[float64]*ent.Volume, len(wantedVols)),
		chaptersByVolID: make(map[uuid.UUID][]*ent.Chapter, len(wantedVols)),
		coveredChapters: make(map[uuid.UUID]bool, len(wantedChs)),
		coveredVolumes:  make(map[uuid.UUID]bool, len(wantedVols)),
	}
	for _, ch := range wantedChs {
		st.wantedChByNum[ch.NumberNumeric] = ch
		if ch.VolumeID != nil {
			st.chaptersByVolID[*ch.VolumeID] = append(st.chaptersByVolID[*ch.VolumeID], ch)
		}
	}
	for _, v := range wantedVols {
		st.wantedVolByNum[v.VolumeNumber] = v
	}
	return st
}

func collectAutoSearchVolumes(ser *ent.Series, wantedChs []*ent.Chapter, activeVol map[uuid.UUID]struct{}, filterVolumeID *uuid.UUID) []*ent.Volume {
	ownedVolPacks := indexOwnedVolumePacks(ser.Edges.MediaFiles)
	hasChapters := indexVolumesWithChapters(ser.Edges.Chapters)
	neededByChapter := indexVolumesWithChapters(wantedChs)

	var out []*ent.Volume
	for _, v := range ser.Edges.Volumes {
		if !isWantedAutoSearchVolume(v, filterVolumeID, activeVol, ownedVolPacks, hasChapters, neededByChapter) {
			continue
		}
		out = append(out, v)
	}
	return out
}

func indexOwnedVolumePacks(files []*ent.MediaFile) map[float64]struct{} {
	owned := make(map[float64]struct{})
	for _, mf := range files {
		if mf.IsVolumePack && mf.VolumeNumber != nil {
			owned[*mf.VolumeNumber] = struct{}{}
		}
	}
	return owned
}

func indexVolumesWithChapters(chs []*ent.Chapter) map[uuid.UUID]bool {
	out := make(map[uuid.UUID]bool)
	for _, ch := range chs {
		if ch.VolumeID != nil {
			out[*ch.VolumeID] = true
		}
	}
	return out
}

func isWantedAutoSearchVolume(
	v *ent.Volume,
	filterVolumeID *uuid.UUID,
	activeVol map[uuid.UUID]struct{},
	ownedPacks map[float64]struct{},
	hasChapters, neededByChapter map[uuid.UUID]bool,
) bool {
	if (filterVolumeID != nil && v.ID != *filterVolumeID) || !v.Monitored {
		return false
	}
	if _, busy := activeVol[v.ID]; busy {
		return false
	}
	_, hasPack := ownedPacks[v.VolumeNumber]
	return neededByChapter[v.ID] || (!hasChapters[v.ID] && !hasPack)
}

func (s *Service) grabAcceptedVolumes(ctx context.Context, seriesID uuid.UUID, st *autoSearchState, candidates []decision.EvaluatedRelease, res *AutoSearchResult) error {
	var firstErr error
	for _, cand := range candidates {
		if !cand.Score.Accepted || !cand.Parsed.IsVolumePack {
			continue
		}
		volNum := candidateVolumeNumber(cand)
		if volNum == nil {
			continue
		}
		vol, ok := st.wantedVolByNum[*volNum]
		if !ok || st.coveredVolumes[vol.ID] {
			continue
		}
		volID := vol.ID
		if err := s.grabEvaluatedRelease(ctx, seriesID, nil, &volID, cand); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		markVolumeRangeCovered(st, vol, *volNum, cand.Parsed.VolumeEnd)
		res.Grabbed++
		res.GrabbedTitles = append(res.GrabbedTitles, formatGrabLabel(cand))
	}
	return firstErr
}

func markVolumeRangeCovered(st *autoSearchState, vol *ent.Volume, start float64, end *float64) {
	markVolumeCovered(st, vol)
	if end == nil || *end <= start {
		return
	}
	for _, other := range st.wantedVolumes {
		if other.VolumeNumber >= start && other.VolumeNumber <= *end {
			markVolumeCovered(st, other)
		}
	}
}

func markVolumeCovered(st *autoSearchState, vol *ent.Volume) {
	st.coveredVolumes[vol.ID] = true
	for _, ch := range st.chaptersByVolID[vol.ID] {
		st.coveredChapters[ch.ID] = true
	}
}

func candidateVolumeNumber(cand decision.EvaluatedRelease) *float64 {
	if cand.Release.VolumeNumber != nil {
		return cand.Release.VolumeNumber
	}
	return cand.Parsed.VolumeStart
}

func (s *Service) grabAcceptedChapters(ctx context.Context, seriesID uuid.UUID, st *autoSearchState, candidates []decision.EvaluatedRelease, res *AutoSearchResult) error {
	var firstErr error
	for _, cand := range candidates {
		if !cand.Score.Accepted || cand.Parsed.IsVolumePack {
			continue
		}
		chNum := candidateChapterNumber(cand)
		if chNum == nil {
			continue
		}
		ch, ok := st.wantedChByNum[*chNum]
		if !ok || st.coveredChapters[ch.ID] {
			continue
		}
		if !candidateImprovesChapter(ch, cand.Parsed.QualityTier, st.qp) {
			continue
		}
		chID := ch.ID
		if err := s.grabEvaluatedRelease(ctx, seriesID, &chID, ch.VolumeID, cand); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		st.coveredChapters[ch.ID] = true
		markChapterRangeCovered(st, *chNum, cand.Parsed.ChapterEnd)
		res.Grabbed++
		res.GrabbedTitles = append(res.GrabbedTitles, formatGrabLabel(cand))
	}
	return firstErr
}

func markChapterRangeCovered(st *autoSearchState, start float64, end *float64) {
	if end == nil || *end <= start {
		return
	}
	for _, other := range st.wantedChapters {
		if other.NumberNumeric >= start && other.NumberNumeric <= *end {
			st.coveredChapters[other.ID] = true
		}
	}
}

func candidateChapterNumber(cand decision.EvaluatedRelease) *float64 {
	if cand.Release.ChapterNumber != nil {
		return cand.Release.ChapterNumber
	}
	return cand.Parsed.ChapterStart
}

func candidateImprovesChapter(ch *ent.Chapter, candTier domain.QualityTier, qp domain.QualityProfileSpec) bool {
	if ch.MediaFileID == nil || ch.Edges.MediaFile == nil {
		return true
	}
	if !qp.UpgradeAllowed {
		return false
	}
	existingRank, _ := qp.TierRank(domain.QualityTier(ch.Edges.MediaFile.QualityTier))
	candRank, ok := qp.TierRank(candTier)
	return ok && candRank > existingRank
}

func (s *Service) grabEvaluatedRelease(ctx context.Context, seriesID uuid.UUID, chapterID, volumeID *uuid.UUID, cand decision.EvaluatedRelease) error {
	var idxUUID *uuid.UUID
	if parsedIdx, err := uuid.Parse(strings.TrimSpace(cand.Release.IndexerID)); err == nil {
		idxUUID = &parsedIdx
	}
	return s.GrabRelease(ctx, GrabInput{
		SeriesID:       seriesID,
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
	})
}

func formatGrabLabel(cand decision.EvaluatedRelease) string {
	if strings.TrimSpace(cand.Release.IndexerName) == "" {
		return cand.Release.Title
	}
	return fmt.Sprintf("%s (%s)", cand.Release.Title, cand.Release.IndexerName)
}
