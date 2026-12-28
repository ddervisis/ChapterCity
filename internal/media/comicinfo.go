package media

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ddervisis/ChapterCity/internal/domain"
)

const (
	maxComicInfoBytes  = 1 << 20 // 1 MiB cap for ComicInfo.xml parsing.
	maxPlausibleVolNum = 1900    // ComicVine-style <Volume> tags often store publication year (e.g. 2018).
)

// ComicInfo represents standard Anansi/Komga/Kavita ComicInfo.xml metadata embedded inside CBZ/CBR archives.
type ComicInfo struct {
	XMLName         xml.Name `xml:"ComicInfo"`
	Series          string   `xml:"Series,omitempty"`
	Number          string   `xml:"Number,omitempty"`
	Volume          string   `xml:"Volume,omitempty"`
	Format          string   `xml:"Format,omitempty"`
	Title           string   `xml:"Title,omitempty"`
	Summary         string   `xml:"Summary,omitempty"`
	Publisher       string   `xml:"Publisher,omitempty"`
	Imprint         string   `xml:"Imprint,omitempty"`
	Writer          string   `xml:"Writer,omitempty"`
	Penciller       string   `xml:"Penciller,omitempty"`
	Genre           string   `xml:"Genre,omitempty"`
	Tags            string   `xml:"Tags,omitempty"`
	LanguageISO     string   `xml:"LanguageISO,omitempty"`
	Year            int      `xml:"Year,omitempty"`
	PageCount       int      `xml:"PageCount,omitempty"`
	Web             string   `xml:"Web,omitempty"`
	ScanInformation string   `xml:"ScanInformation,omitempty"`
	Notes           string   `xml:"Notes,omitempty"`
	Manga           string   `xml:"Manga,omitempty"` // "YesAndRightToLeft", "Yes", or "No"
}

const comicInfoQualityPrefix = "ChapterCity-Quality:"

// SetQualityTier embeds a ChapterCity quality marker inside ComicInfo.Notes (and sets Format when empty)
// so official digital chapters/volumes retain their exact quality tier across rescans and library re-imports.
func (ci *ComicInfo) SetQualityTier(tier domain.QualityTier) {
	if ci == nil || tier == "" {
		return
	}
	marker := comicInfoQualityPrefix + " " + string(tier)
	if ci.Notes == "" {
		ci.Notes = marker
	} else if !strings.Contains(ci.Notes, comicInfoQualityPrefix) {
		ci.Notes = strings.TrimSpace(ci.Notes) + "\n" + marker
	}
	if ci.Format == "" {
		switch tier {
		case domain.QualityTierOfficialDigitalVolume:
			ci.Format = "Digital Volume"
		case domain.QualityTierOfficialDigitalChapter:
			ci.Format = "Official Digital"
		case domain.QualityTierScanlatorVolume, domain.QualityTierDirectWebChapter, domain.QualityTierRawVolume, domain.QualityTierRawChapter:
		}
	}
}

// QualityTierHint extracts an embedded ChapterCity quality tier from ComicInfo.Notes if present.
func (ci *ComicInfo) QualityTierHint() (domain.QualityTier, bool) {
	if ci == nil || ci.Notes == "" {
		return "", false
	}
	for line := range strings.SplitSeq(ci.Notes, "\n") {
		trimmed := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(trimmed, comicInfoQualityPrefix); ok {
			if qt, err := domain.ParseQualityTier(strings.TrimSpace(after)); err == nil && qt != "" {
				return qt, true
			}
		}
	}
	return "", false
}

// IsVolumeFormat reports whether ComicInfo.Format denotes a collected volume/tankobon/TPB edition.
func (ci *ComicInfo) IsVolumeFormat() bool {
	if ci == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(ci.Format)) {
	case "volume", "vol", "tpb", "trade paperback", "graphic novel",
		"collected edition", "omnibus", "tankobon", "tankōbon",
		"hardcover", "hc", "softcover", "sc", "box set", "boxset",
		"anthology", "deluxe edition":
		return true
	default:
		return false
	}
}

// HasOfficialPublisher reports whether ComicInfo.xml Publisher, Imprint, Web, or ScanInformation
// identifies a known official digital/print publisher or storefront.
func (ci *ComicInfo) HasOfficialPublisher() bool {
	if ci == nil {
		return false
	}
	for _, field := range []string{ci.Publisher, ci.Imprint, ci.Web, ci.ScanInformation, ci.Format, ci.Notes} {
		if field != "" && domain.HasOfficialReleaseMarker(field) {
			return true
		}
	}
	return false
}

// ResolvedArchiveNumbers captures the canonical volume/chapter classification obtained by
// combining filename release parsing with optional embedded ComicInfo.xml metadata.
type ResolvedArchiveNumbers struct {
	ChapterKind   domain.ChapterKind
	VolumeStart   *float64
	VolumeEnd     *float64
	ChapterStart  *float64
	ChapterEnd    *float64
	IsVolumePack  bool
	FromComicInfo bool
}

// ResolveArchiveNumbers merges filename-parsed release numbers with optional ComicInfo.xml metadata.
// When the filename explicitly identifies a volume pack (e.g. "Vol. 03.cbz" with no chapter marker)
// or ComicInfo.Format identifies a collected volume (e.g. "Trade Paperback", "Volume", "Tankobon"),
// ComicInfo.Number is treated as a volume sort index rather than demoting the archive to a single chapter.
func ResolveArchiveNumbers(parsed domain.ParsedRelease, ci *ComicInfo) ResolvedArchiveNumbers {
	out := ResolvedArchiveNumbers{
		ChapterKind:  parsed.ChapterKind,
		VolumeStart:  parsed.VolumeStart,
		VolumeEnd:    parsed.VolumeEnd,
		ChapterStart: parsed.ChapterStart,
		ChapterEnd:   parsed.ChapterEnd,
		IsVolumePack: parsed.IsVolumePack,
	}
	if ci == nil {
		return out
	}

	ciVol, hasCIVol := parseComicInfoVolume(ci.Volume)
	ciNum, hasCINum := parseComicInfoNumber(ci.Number)

	if parsed.IsVolumePack || ci.IsVolumeFormat() {
		resolveExplicitVolumeArchive(&out, parsed, ciVol, hasCIVol, ciNum, hasCINum)
		return out
	}

	if hasCIVol {
		v := ciVol
		out.VolumeStart = &v
		out.VolumeEnd = &v
		out.FromComicInfo = true
	}
	if hasCINum {
		ch := ciNum
		out.ChapterKind = domain.ChapterKindMain
		out.ChapterStart = &ch
		out.ChapterEnd = &ch
		out.IsVolumePack = false
		out.FromComicInfo = true
	} else if out.VolumeStart != nil && out.ChapterStart == nil {
		out.IsVolumePack = true
	}

	return out
}

func resolveExplicitVolumeArchive(
	out *ResolvedArchiveNumbers,
	parsed domain.ParsedRelease,
	ciVol float64,
	hasCIVol bool,
	ciNum float64,
	hasCINum bool,
) {
	out.IsVolumePack = true
	out.ChapterStart = nil
	out.ChapterEnd = nil

	if parsed.IsVolumePack && parsed.VolumeStart != nil {
		isMultiVol := parsed.VolumeEnd != nil && *parsed.VolumeEnd > *parsed.VolumeStart
		if !isMultiVol && hasCIVol && !hasCINum {
			v := ciVol
			out.VolumeStart = &v
			out.VolumeEnd = &v
			out.FromComicInfo = true
			return
		}
		if (hasCIVol && ciVol == *parsed.VolumeStart) || (hasCINum && ciNum == *parsed.VolumeStart) {
			out.FromComicInfo = true
		}
		return
	}

	// Volume identified via ComicInfo.Format (or filename without a volume number).
	if v, ok := pickComicInfoVolumeNumber(ciVol, hasCIVol, ciNum, hasCINum); ok {
		out.VolumeStart = &v
		out.VolumeEnd = &v
		out.FromComicInfo = true
	}
}

func pickComicInfoVolumeNumber(ciVol float64, hasCIVol bool, ciNum float64, hasCINum bool) (float64, bool) {
	if hasCIVol && (!hasCINum || ciVol == ciNum) {
		return ciVol, true
	}
	if hasCINum {
		return ciNum, true
	}
	if hasCIVol {
		return ciVol, true
	}
	return 0, false
}

func parseComicInfoVolume(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v < 0 || v >= maxPlausibleVolNum {
		return 0, false
	}
	return v, true
}

func parseComicInfoNumber(raw string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// MarshalComicInfo serializes ci as UTF-8 XML with an XML header.
func MarshalComicInfo(ci ComicInfo) ([]byte, error) {
	body, err := xml.MarshalIndent(ci, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal ComicInfo.xml: %w", err)
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.Write(body)
	buf.WriteByte('\n')

	return buf.Bytes(), nil
}

// UnmarshalComicInfoLimited parses ComicInfo.xml from r enforcing maxBytes (clamped to 1 MiB)
// and returning the exact number of bytes read.
func UnmarshalComicInfoLimited(r io.Reader, maxBytes int64) (*ComicInfo, int64, error) {
	capBytes := maxComicInfoBytes
	if maxBytes > 0 && maxBytes < int64(capBytes) {
		capBytes = int(maxBytes)
	}
	if maxBytes <= 0 {
		return nil, 0, fmt.Errorf("%w: ComicInfo.xml exceeds remaining archive byte cap", ErrZipBomb)
	}

	raw, err := io.ReadAll(io.LimitReader(r, int64(capBytes)+1))
	if err != nil {
		return nil, int64(len(raw)), fmt.Errorf("read ComicInfo.xml: %w", err)
	}
	if len(raw) > capBytes {
		return nil, int64(len(raw)), fmt.Errorf("%w: ComicInfo.xml exceeds %d bytes", ErrZipBomb, capBytes)
	}

	var ci ComicInfo
	if err := xml.Unmarshal(raw, &ci); err != nil {
		return nil, int64(len(raw)), fmt.Errorf("parse ComicInfo.xml: %w", err)
	}

	ci.Series = strings.TrimSpace(ci.Series)
	ci.Number = strings.TrimSpace(ci.Number)
	ci.Volume = strings.TrimSpace(ci.Volume)
	ci.Format = strings.TrimSpace(ci.Format)
	ci.Title = strings.TrimSpace(ci.Title)
	ci.Publisher = strings.TrimSpace(ci.Publisher)
	ci.Imprint = strings.TrimSpace(ci.Imprint)
	ci.LanguageISO = strings.TrimSpace(ci.LanguageISO)
	ci.ScanInformation = strings.TrimSpace(ci.ScanInformation)

	return &ci, int64(len(raw)), nil
}
