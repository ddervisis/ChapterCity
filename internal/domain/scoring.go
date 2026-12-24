package domain

import (
	"fmt"
	"strings"
)

// QualityProfileSpec is the pure domain representation of a QualityProfile used for scoring.
type QualityProfileSpec struct {
	UpgradeAllowed            bool
	UpgradeVolumeOverChapters bool
	CutoffTier                QualityTier
	Tiers                     []QualityTierItem
}

// ReleaseProfileSpec is the pure domain representation of a ReleaseProfile used for filtering and scoring.
type ReleaseProfileSpec struct {
	PreferredLanguages []string
	PreferredGroups    []string
	IgnoredGroups      []string
	MustContain        []string
	MustNotContain     []string
	PreferProtocol     Protocol
	MinSizeMB          int
	MaxSizeMB          int
}

// ReleaseCandidate describes an acquisition candidate evaluated against Quality & Release Profiles.
type ReleaseCandidate struct {
	Title           string
	QualityTier     QualityTier
	LanguageCode    string
	ScanlatorGroup  string
	Protocol        Protocol
	IndexerPriority int // 1 (highest) .. 50 (lowest)
	SizeBytes       int64
	Seeders         int
	MinSeeders      int
	BatchCoverage   int // number of chapters covered (1 for single chapter, >1 for batch/volume pack)
	Blocklisted     bool
	ExistingTier    *QualityTier
}

// ScoreResult is the deterministic evaluation output for a ReleaseCandidate.
type ScoreResult struct {
	Accepted   bool
	Score      int
	Rejections []string
}

// TierRank returns the priority rank for tier in profile (higher = better) and whether it is enabled.
func (q QualityProfileSpec) TierRank(tier QualityTier) (rank int, enabled bool) {
	tiers := q.Tiers
	if len(tiers) == 0 {
		tiers = DefaultQualityTierOrder()
	}

	total := len(tiers)
	for i, item := range tiers {
		if item.Tier == tier {
			return total - i, item.Enabled
		}
	}

	return 0, false
}

// EvaluateCandidate scores a candidate release and attaches transparent rejection reasons.
func EvaluateCandidate(c ReleaseCandidate, qp QualityProfileSpec, rp *ReleaseProfileSpec) ScoreResult {
	var rejections []string
	score := 0

	if c.Blocklisted {
		rejections = append(rejections, "release is blocklisted")
	}

	tierRank, tierEnabled := qp.TierRank(c.QualityTier)
	if !tierEnabled {
		rejections = append(rejections, "quality tier disabled in profile: "+c.QualityTier.Label())
	}
	score += tierRank * 1000

	if c.Protocol == ProtocolTorrent && c.MinSeeders > 0 && c.Seeders < c.MinSeeders {
		rejections = append(rejections, "insufficient seeders")
	}

	if c.ExistingTier != nil {
		rejections = append(rejections, evaluateUpgrade(c.QualityTier, *c.ExistingTier, qp)...)
	}

	if rp != nil {
		rpRejections, rpScore := evaluateReleaseProfile(c, *rp)
		rejections = append(rejections, rpRejections...)
		score += rpScore
	}

	// Indexer priority bonus (1..50 -> 50..1).
	if c.IndexerPriority >= 1 && c.IndexerPriority <= 50 {
		score += (51 - c.IndexerPriority) * 2
	}

	// Batch coverage bonus favors clean volume/season packs over individual grabs.
	if c.BatchCoverage > 1 {
		score += min(c.BatchCoverage, 100) * 5
	}

	return ScoreResult{
		Accepted:   len(rejections) == 0,
		Score:      score,
		Rejections: rejections,
	}
}

func evaluateUpgrade(candidate, existing QualityTier, qp QualityProfileSpec) []string {
	if !qp.UpgradeAllowed {
		return []string{"upgrades disabled in quality profile"}
	}

	existingRank, _ := qp.TierRank(existing)
	cutoffRank, _ := qp.TierRank(qp.CutoffTier)
	candidateRank, _ := qp.TierRank(candidate)

	volumeUpgrade := qp.UpgradeVolumeOverChapters && candidate.IsVolumeTier() && !existing.IsVolumeTier() && candidateRank > existingRank

	if existingRank >= cutoffRank && !volumeUpgrade {
		return []string{"existing file already meets quality cutoff"}
	}

	if candidateRank <= existingRank {
		return []string{"candidate does not outrank existing quality tier"}
	}

	return nil
}

func evaluateReleaseProfile(c ReleaseCandidate, rp ReleaseProfileSpec) (rejections []string, score int) {
	langRej, langScore := scoreLanguage(c.LanguageCode, rp.PreferredLanguages)
	if langRej != "" {
		rejections = append(rejections, langRej)
	}
	score += langScore

	grpRej, grpScore := scoreScanlatorGroup(c.ScanlatorGroup, rp.PreferredGroups, rp.IgnoredGroups)
	if grpRej != "" {
		rejections = append(rejections, grpRej)
	}
	score += grpScore

	rejections = append(rejections, checkKeywords(c.Title, rp.MustContain, rp.MustNotContain)...)
	rejections = append(rejections, checkSizeLimits(c.SizeBytes, rp.MinSizeMB, rp.MaxSizeMB)...)

	if rp.PreferProtocol != "" && rp.PreferProtocol != ProtocolAny && c.Protocol == rp.PreferProtocol {
		score += 75
	}

	return rejections, score
}

func checkSizeLimits(sizeBytes int64, minMB, maxMB int) []string {
	if sizeBytes <= 0 || (minMB <= 0 && maxMB <= 0) {
		return nil
	}

	const bytesPerMiB = 1 << 20
	var out []string
	if minMB > 0 && sizeBytes < int64(minMB)*bytesPerMiB {
		out = append(out, fmt.Sprintf("release smaller than minimum %d MiB", minMB))
	}
	if maxMB > 0 && sizeBytes > int64(maxMB)*bytesPerMiB {
		out = append(out, fmt.Sprintf("release larger than maximum %d MiB", maxMB))
	}

	return out
}

func scoreLanguage(rawLang string, preferred []string) (rejection string, score int) {
	if len(preferred) == 0 {
		return "", 0
	}

	lang := NormalizeLanguage(rawLang)
	for i, allowed := range preferred {
		if strings.EqualFold(NormalizeLanguage(allowed), lang) {
			return "", (len(preferred) - i) * 150
		}
	}

	return "language not allowed by release profile: " + lang, 0
}

func scoreScanlatorGroup(group string, preferred, ignored []string) (rejection string, score int) {
	lowerGroup := strings.ToLower(strings.TrimSpace(group))
	if lowerGroup == "" {
		return "", 0
	}

	for _, ig := range ignored {
		if strings.EqualFold(strings.TrimSpace(ig), lowerGroup) {
			return "scanlator group ignored: " + group, 0
		}
	}

	for i, pref := range preferred {
		if strings.EqualFold(strings.TrimSpace(pref), lowerGroup) {
			return "", (len(preferred) - i) * 100
		}
	}

	return "", 0
}

func checkKeywords(title string, mustContain, mustNotContain []string) []string {
	var rejections []string
	lowerTitle := strings.ToLower(title)

	for _, kw := range mustContain {
		trimmed := strings.ToLower(strings.TrimSpace(kw))
		if trimmed != "" && !strings.Contains(lowerTitle, trimmed) {
			rejections = append(rejections, "missing required keyword: "+kw)
		}
	}

	for _, kw := range mustNotContain {
		trimmed := strings.ToLower(strings.TrimSpace(kw))
		if trimmed != "" && strings.Contains(lowerTitle, trimmed) {
			rejections = append(rejections, "contains excluded keyword: "+kw)
		}
	}

	return rejections
}
