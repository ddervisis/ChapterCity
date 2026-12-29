// Package decision implements Chapter City's pure deterministic Decision Engine:
// release parsing, chapter/volume coverage matching, Quality/Release Profile scoring,
// blocklist rejection, and transparent rejection reasons (zero DB or network I/O).
package decision

import (
	"slices"
	"strings"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/indexer"
)

// EvaluationContext holds the pure inputs needed to score indexer releases for a series/target.
type EvaluationContext struct {
	QualityProfile      domain.QualityProfileSpec
	ReleaseProfile      *domain.ReleaseProfileSpec
	TargetChapter       *float64 // non-nil when searching a specific chapter
	TargetChapterVolume *float64 // optional volume number owning TargetChapter (prevents unrelated volume packs matching)
	TargetVolume        *float64 // non-nil when searching a specific volume
	ExistingTier        *domain.QualityTier
	ExistingScore       *int // optional existing file base score (excluding batch bonus)
	BlocklistedTitles   []string
	IndexerPriorities   map[string]int // indexerID -> priority (1..50)
	MinTorrentSeeders   int
	VolumeChapterCount  int // estimated chapter coverage for volume packs when calculating batch bonus
}

// EvaluatedRelease pairs an indexer.Release with its parsed attributes and Decision Engine score.
type EvaluatedRelease struct {
	Release     indexer.Release
	Parsed      domain.ParsedRelease
	Score       domain.ScoreResult
	QualityRank int    // series QualityProfile tier rank (higher = better)
	Coverage    string // human summary e.g. "Ch. 12", "Vol. 1-3", "Vol. 1"
	QualityStr  string
}

// EvaluateReleases parses, scores, and deterministically ranks all releases (accepted first, then highest score).
func EvaluateReleases(releases []indexer.Release, ctx EvaluationContext) []EvaluatedRelease {
	blockSet := make(map[string]struct{}, len(ctx.BlocklistedTitles))
	for _, t := range ctx.BlocklistedTitles {
		blockSet[strings.ToLower(strings.TrimSpace(t))] = struct{}{}
	}

	out := make([]EvaluatedRelease, 0, len(releases))
	for _, rel := range releases {
		out = append(out, evaluateOne(rel, ctx, blockSet))
	}

	slices.SortStableFunc(out, func(a, b EvaluatedRelease) int {
		if a.Score.Accepted != b.Score.Accepted {
			if a.Score.Accepted {
				return -1
			}
			return 1
		}
		if a.Score.Score != b.Score.Score {
			return b.Score.Score - a.Score.Score
		}
		// Tie-break equal scores by preferred protocol, then Indexer priority (1 = highest, 50 = lowest)
		// without inflating the numeric score (keeps Chapter and Interactive Search scores 1:1).
		if prefProto := preferredProtocolOf(ctx.ReleaseProfile); prefProto != "" {
			aPref := a.Release.Protocol == prefProto
			bPref := b.Release.Protocol == prefProto
			if aPref != bPref {
				if aPref {
					return -1
				}
				return 1
			}
		}
		pa := indexerPriorityOrDefault(ctx.IndexerPriorities, a.Release.IndexerID)
		pb := indexerPriorityOrDefault(ctx.IndexerPriorities, b.Release.IndexerID)
		if pa != pb {
			return pa - pb
		}
		return strings.Compare(strings.ToLower(a.Release.Title), strings.ToLower(b.Release.Title))
	})

	return out
}

func preferredProtocolOf(rp *domain.ReleaseProfileSpec) domain.Protocol {
	if rp == nil || rp.PreferProtocol == "" || rp.PreferProtocol == domain.ProtocolAny {
		return ""
	}
	return rp.PreferProtocol
}

func indexerPriorityOrDefault(priorities map[string]int, indexerID string) int {
	if p, ok := priorities[indexerID]; ok && p > 0 {
		return p
	}
	return 25
}

func applyDirectReleaseMetadata(parsed *domain.ParsedRelease, rel indexer.Release) {
	if rel.ChapterNumber != nil && parsed.ChapterStart == nil {
		v := *rel.ChapterNumber
		parsed.ChapterStart = &v
		parsed.ChapterEnd = &v
	}
	if rel.VolumeNumber != nil && parsed.VolumeStart == nil {
		v := *rel.VolumeNumber
		parsed.VolumeStart = &v
		parsed.VolumeEnd = &v
	}
	if rel.LanguageCode != "" {
		parsed.LanguageCode = domain.NormalizeLanguage(rel.LanguageCode)
	}
	if rel.ScanlatorGroup != "" && parsed.ScanlatorGroup == "" {
		parsed.ScanlatorGroup = rel.ScanlatorGroup
	}
	if rel.Protocol == domain.ProtocolDirect && !parsed.IsVolumePack {
		if rel.IsOfficial {
			parsed.QualityTier = domain.QualityTierOfficialDigitalChapter
		} else {
			parsed.QualityTier = domain.QualityTierDirectWebChapter
		}
	}
}

func evaluateOne(rel indexer.Release, ctx EvaluationContext, blockSet map[string]struct{}) EvaluatedRelease {
	parsed := domain.ParseReleaseTitle(rel.Title)
	applyDirectReleaseMetadata(&parsed, rel)

	_, blocked := blockSet[strings.ToLower(strings.TrimSpace(rel.Title))]
	priority := 25
	if p, ok := ctx.IndexerPriorities[rel.IndexerID]; ok && p > 0 {
		priority = p
	}

	batchCov := computeBatchCoverage(parsed, ctx.VolumeChapterCount)
	cand := domain.ReleaseCandidate{
		Title:           rel.Title,
		QualityTier:     parsed.QualityTier,
		LanguageCode:    parsed.LanguageCode,
		ScanlatorGroup:  parsed.ScanlatorGroup,
		Protocol:        rel.Protocol,
		IndexerPriority: priority,
		SizeBytes:       rel.SizeBytes,
		Seeders:         rel.Seeders,
		MinSeeders:      ctx.MinTorrentSeeders,
		BatchCoverage:   batchCov,
		Blocklisted:     blocked,
		ExistingTier:    ctx.ExistingTier,
		ExistingScore:   ctx.ExistingScore,
	}

	res := domain.EvaluateCandidate(cand, ctx.QualityProfile, ctx.ReleaseProfile)

	// Target mismatch rejections (shown transparently in Interactive Search so user can still override!).
	if targetRej := checkTargetMatch(parsed, ctx.TargetVolume, ctx.TargetChapter, ctx.TargetChapterVolume); targetRej != "" {
		res.Rejections = append(res.Rejections, targetRej)
		res.Accepted = false
	}

	qualityRank, _ := ctx.QualityProfile.TierRank(parsed.QualityTier)

	return EvaluatedRelease{
		Release:     rel,
		Parsed:      parsed,
		Score:       res,
		QualityRank: qualityRank,
		Coverage:    formatCoverage(parsed),
		QualityStr:  parsed.QualityTier.Label(),
	}
}

func computeBatchCoverage(p domain.ParsedRelease, defaultVolChapters int) int {
	if p.ChapterStart != nil && p.ChapterEnd != nil && *p.ChapterEnd > *p.ChapterStart {
		return int(*p.ChapterEnd-*p.ChapterStart) + 1
	}
	if p.IsVolumePack {
		volCount := 1
		if p.VolumeStart != nil && p.VolumeEnd != nil && *p.VolumeEnd > *p.VolumeStart {
			volCount = int(*p.VolumeEnd-*p.VolumeStart) + 1
		}
		perVol := defaultVolChapters
		if perVol <= 0 {
			perVol = 8
		}
		return volCount * perVol
	}

	return 1
}

func checkTargetMatch(p domain.ParsedRelease, targetVol, targetCh, targetChVol *float64) string {
	if msg := checkChapterTarget(p, targetCh, targetChVol); msg != "" {
		return msg
	}

	return checkVolumeTarget(p, targetVol)
}

func checkChapterTarget(p domain.ParsedRelease, targetCh, targetChVol *float64) string {
	if targetCh == nil {
		return ""
	}
	if p.ChapterStart == nil {
		if p.IsVolumePack {
			if targetChVol == nil {
				return "volume pack cannot be verified against unassigned chapter"
			}
			return checkVolumeTarget(p, targetChVol)
		}
		return "unable to determine chapter number"
	}

	end := *p.ChapterStart
	if p.ChapterEnd != nil && *p.ChapterEnd >= *p.ChapterStart {
		end = *p.ChapterEnd
	}
	if *targetCh < *p.ChapterStart || *targetCh > end {
		return "does not cover requested chapter " + domain.FormatChapterNumber(*targetCh)
	}

	return ""
}

func checkVolumeTarget(p domain.ParsedRelease, targetVol *float64) string {
	if targetVol == nil {
		return ""
	}
	if p.VolumeStart == nil {
		return "release is not a volume pack covering volume " + domain.FormatChapterNumber(*targetVol)
	}

	end := *p.VolumeStart
	if p.VolumeEnd != nil && *p.VolumeEnd >= *p.VolumeStart {
		end = *p.VolumeEnd
	}
	if *targetVol < *p.VolumeStart || *targetVol > end {
		return "does not cover requested volume " + domain.FormatChapterNumber(*targetVol)
	}

	return ""
}

func formatCoverage(p domain.ParsedRelease) string {
	if p.VolumeStart != nil {
		if p.VolumeEnd != nil && *p.VolumeEnd > *p.VolumeStart {
			return "Vol. " + domain.FormatChapterNumber(*p.VolumeStart) + "-" + domain.FormatChapterNumber(*p.VolumeEnd)
		}
		if p.IsVolumePack || p.ChapterStart == nil {
			return "Vol. " + domain.FormatChapterNumber(*p.VolumeStart)
		}
	}
	if p.ChapterStart != nil {
		if p.ChapterEnd != nil && *p.ChapterEnd > *p.ChapterStart {
			return "Ch. " + domain.FormatChapterNumber(*p.ChapterStart) + "-" + domain.FormatChapterNumber(*p.ChapterEnd)
		}
		return "Ch. " + domain.FormatChapterNumber(*p.ChapterStart)
	}
	if p.IsComplete {
		return "Complete"
	}

	return "Unknown"
}
