package media

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

const maxComicInfoBytes = 1 << 20 // 1 MiB cap for ComicInfo.xml parsing.

// ComicInfo represents standard Anansi/Komga/Kavita ComicInfo.xml metadata embedded inside CBZ/CBR archives.
type ComicInfo struct {
	XMLName         xml.Name `xml:"ComicInfo"`
	Series          string   `xml:"Series,omitempty"`
	Number          string   `xml:"Number,omitempty"`
	Volume          string   `xml:"Volume,omitempty"`
	Title           string   `xml:"Title,omitempty"`
	Summary         string   `xml:"Summary,omitempty"`
	Writer          string   `xml:"Writer,omitempty"`
	Penciller       string   `xml:"Penciller,omitempty"`
	Genre           string   `xml:"Genre,omitempty"`
	Tags            string   `xml:"Tags,omitempty"`
	LanguageISO     string   `xml:"LanguageISO,omitempty"`
	Year            int      `xml:"Year,omitempty"`
	PageCount       int      `xml:"PageCount,omitempty"`
	Web             string   `xml:"Web,omitempty"`
	ScanInformation string   `xml:"ScanInformation,omitempty"`
	Manga           string   `xml:"Manga,omitempty"` // "YesAndRightToLeft", "Yes", or "No"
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

// UnmarshalComicInfo parses ComicInfo.xml from r with a strict 1 MiB byte cap.
func UnmarshalComicInfo(r io.Reader) (*ComicInfo, error) {
	ci, _, err := UnmarshalComicInfoLimited(r, maxComicInfoBytes)
	return ci, err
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
	ci.Title = strings.TrimSpace(ci.Title)
	ci.LanguageISO = strings.TrimSpace(ci.LanguageISO)
	ci.ScanInformation = strings.TrimSpace(ci.ScanInformation)

	return &ci, int64(len(raw)), nil
}
