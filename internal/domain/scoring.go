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
	ExistingScore   *int // optional existing file base score (excluding batch bonus) for score-aware upgrades
}

// ScoreComponent records one individual factor contributing to a Decision Engine score.
type ScoreComponent struct {
	Label  string
	Points int
}

// ScoreResult is the deterministic evaluation output for a ReleaseCandidate.
type ScoreResult struct {
	Accepted   bool
	Score      int
	BaseScore  int // Score excluding Batch coverage bonus (used for existing-vs-candidate upgrade checks)
	Breakdown  []ScoreComponent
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

// EvaluateCandidate scores a candidate release and attaches transparent breakdown and rejection reasons.
func EvaluateCandidate(c ReleaseCandidate, qp QualityProfileSpec, rp *ReleaseProfileSpec) ScoreResult {
	var (
		rejections []string
		breakdown  []ScoreComponent
	)
	score := 0

	if c.Blocklisted {
		rejections = append(rejections, "release is blocklisted")
	}

	tierRank, tierEnabled := qp.TierRank(c.QualityTier)
	if !tierEnabled {
		rejections = append(rejections, "quality tier disabled in profile: "+c.QualityTier.Label())
	}
	if tierPts := tierRank * 1000; tierPts > 0 {
		score += tierPts
		breakdown = append(breakdown, ScoreComponent{
			Label:  c.QualityTier.Label(),
			Points: tierPts,
		})
	}

	if c.Protocol == ProtocolTorrent && c.MinSeeders > 0 && c.Seeders < c.MinSeeders {
		rejections = append(rejections, "insufficient seeders")
	}

	langRej, langPts, langPart := scoreExplicitLanguage(c.LanguageCode, preferredLanguages(rp))
	if langRej != "" {
		rejections = append(rejections, langRej)
	}
	if langPart != nil {
		score += langPts
		breakdown = append(breakdown, *langPart)
	}

	if rp != nil {
		rpRejections, rpScore, rpParts := evaluateReleaseProfile(c, *rp)
		rejections = append(rejections, rpRejections...)
		score += rpScore
		breakdown = append(breakdown, rpParts...)
	}

	// BaseScore excludes Batch coverage bonus so multi-chapter batches do not trigger upgrades
	// over already-owned single chapters of the same tier & group solely from batch points.
	baseScore := score
	if c.ExistingTier != nil {
		rejections = append(rejections, EvaluateUpgrade(c.QualityTier, baseScore, *c.ExistingTier, c.ExistingScore, qp)...)
	}

	// Batch coverage bonus favors clean volume/season packs over individual grabs.
	if c.BatchCoverage > 1 {
		pts := min(c.BatchCoverage, 100) * 5
		score += pts
		breakdown = append(breakdown, ScoreComponent{
			Label:  fmt.Sprintf("Batch (%d ch)", c.BatchCoverage),
			Points: pts,
		})
	}

	return ScoreResult{
		Accepted:   len(rejections) == 0,
		Score:      score,
		BaseScore:  baseScore,
		Breakdown:  breakdown,
		Rejections: rejections,
	}
}

// EvaluateUpgrade determines whether a candidate qualifies as an upgrade over an existing file on disk.
// Upgrades require UpgradeAllowed, stop once the existing file meets CutoffTier (unless
// UpgradeVolumeOverChapters promotes single chapters to a higher-tier volume), never downgrade
// QualityTier rank, and require a strictly higher base score (excluding batch bonus) when
// existingBaseScore is provided (allowing same-tier Preferred Group/Language upgrades below cutoff
// while rejecting equal or worse scores).
func EvaluateUpgrade(candTier QualityTier, candBaseScore int, existingTier QualityTier, existingBaseScore *int, qp QualityProfileSpec) []string {
	if !qp.UpgradeAllowed {
		return []string{"upgrades disabled in quality profile"}
	}

	existingRank, _ := qp.TierRank(existingTier)
	cutoffRank, _ := qp.TierRank(qp.CutoffTier)
	candidateRank, _ := qp.TierRank(candTier)

	volumeUpgrade := qp.UpgradeVolumeOverChapters && candTier.IsVolumeTier() && !existingTier.IsVolumeTier() && candidateRank > existingRank

	if existingRank >= cutoffRank && !volumeUpgrade {
		return []string{"existing file already meets quality cutoff"}
	}

	if candidateRank < existingRank {
		return []string{"candidate does not outrank existing quality tier"}
	}

	if existingBaseScore != nil {
		if candBaseScore <= *existingBaseScore {
			return []string{fmt.Sprintf("candidate score (+%d) does not beat existing file (+%d)", candBaseScore, *existingBaseScore)}
		}
		return nil
	}

	if candidateRank <= existingRank {
		return []string{"candidate does not outrank existing quality tier"}
	}

	return nil
}

func evaluateReleaseProfile(c ReleaseCandidate, rp ReleaseProfileSpec) (rejections []string, score int, breakdown []ScoreComponent) {
	grpRej, grpScore := scoreScanlatorGroup(c.ScanlatorGroup, rp.PreferredGroups, rp.IgnoredGroups)
	if grpRej != "" {
		rejections = append(rejections, grpRej)
	}
	if grpScore > 0 {
		score += grpScore
		breakdown = append(breakdown, ScoreComponent{
			Label:  "Group: " + strings.TrimSpace(c.ScanlatorGroup),
			Points: grpScore,
		})
	}

	rejections = append(rejections, checkKeywords(c.Title, rp.MustContain, rp.MustNotContain)...)
	rejections = append(rejections, checkSizeLimits(c.SizeBytes, rp.MinSizeMB, rp.MaxSizeMB)...)

	return rejections, score, breakdown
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

func preferredLanguages(rp *ReleaseProfileSpec) []string {
	if rp == nil {
		return nil
	}
	return rp.PreferredLanguages
}

// scoreExplicitLanguage awards consistent language points only when a language is explicitly defined
// (empty/unset languages never fabricate "en" and score 0).
func scoreExplicitLanguage(rawLang string, preferred []string) (rejection string, score int, part *ScoreComponent) {
	if strings.TrimSpace(rawLang) == "" {
		return "", 0, nil
	}

	lang := NormalizeLanguage(rawLang)
	if len(preferred) == 0 {
		return "", 150, &ScoreComponent{
			Label:  "Lang: " + strings.ToUpper(lang),
			Points: 150,
		}
	}

	for i, allowed := range preferred {
		if strings.EqualFold(NormalizeLanguage(allowed), lang) {
			pts := (len(preferred) - i) * 150
			return "", pts, &ScoreComponent{
				Label:  "Lang: " + strings.ToUpper(lang),
				Points: pts,
			}
		}
	}

	return "language not allowed by release profile: " + lang, 0, nil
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
