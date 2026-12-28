package web

import (
	"encoding/xml"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/library"
	"github.com/ddervisis/ChapterCity/internal/media"
)

const (
	opdsNavigationMIME  = "application/atom+xml;profile=opds-catalog;kind=navigation; charset=utf-8"
	opdsAcquisitionMIME = "application/atom+xml;profile=opds-catalog;kind=acquisition; charset=utf-8"
	opdsNavLinkType     = "application/atom+xml;profile=opds-catalog;kind=navigation"
	opdsAcqLinkType     = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	opdsRootHref        = "/opds"
	opdsRelSelf         = "self"
	opdsRelStart        = "start"
	opdsRelSubsection   = "subsection"
	opdsCoverMIME       = "image/webp"
)

type opdsFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ID      string      `xml:"id"`
	Title   string      `xml:"title"`
	Updated string      `xml:"updated"`
	Links   []opdsLink  `xml:"link"`
	Entries []opdsEntry `xml:"entry"`
}

type opdsLink struct {
	Rel    string `xml:"rel,attr"`
	Href   string `xml:"href,attr"`
	Type   string `xml:"type,attr"`
	Title  string `xml:"title,attr,omitempty"`
	Length int64  `xml:"length,attr,omitempty"`
}

type opdsAuthor struct {
	Name string `xml:"name"`
}

type opdsEntry struct {
	ID      string       `xml:"id"`
	Title   string       `xml:"title"`
	Updated string       `xml:"updated"`
	Summary string       `xml:"summary,omitempty"`
	Authors []opdsAuthor `xml:"author,omitempty"`
	Links   []opdsLink   `xml:"link"`
}

func opdsHref(baseURL, p string) string {
	if baseURL == "" {
		return p
	}
	return baseURL + p
}

func opdsCoverHref(baseURL, coverKey string) string {
	key := path.Base(strings.TrimSpace(coverKey))
	if key == "" || key == "." || key == "/" {
		return ""
	}
	return opdsHref(baseURL, "/opds/covers/"+key)
}

func renderOPDSFeed(c echo.Context, contentType string, feed opdsFeed) error {
	raw, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		return err
	}
	payload := append([]byte(xml.Header), raw...)
	return c.Blob(http.StatusOK, contentType, payload)
}

func handleOPDSRoot(baseURL string) echo.HandlerFunc {
	return func(c echo.Context) error {
		now := time.Now().UTC().Format(time.RFC3339)
		feed := opdsFeed{
			ID:      "urn:chaptercity:opds:root",
			Title:   "Chapter City",
			Updated: now,
			Links: []opdsLink{
				{Rel: opdsRelSelf, Href: opdsHref(baseURL, opdsRootHref), Type: opdsNavLinkType},
				{Rel: opdsRelStart, Href: opdsHref(baseURL, opdsRootHref), Type: opdsNavLinkType},
				{Rel: "search", Href: opdsHref(baseURL, "/opds/search.xml"), Type: "application/opensearchdescription+xml", Title: "Search Chapter City"},
			},
			Entries: []opdsEntry{
				{
					ID:      "urn:chaptercity:opds:all",
					Title:   "All Series",
					Updated: now,
					Summary: "Browse every tracked series in Chapter City",
					Links:   []opdsLink{{Rel: opdsRelSubsection, Href: opdsHref(baseURL, "/opds/series"), Type: opdsNavLinkType}},
				},
				{
					ID:      "urn:chaptercity:opds:recent",
					Title:   "Recently Added",
					Updated: now,
					Summary: "Latest series added to Chapter City",
					Links:   []opdsLink{{Rel: opdsRelSubsection, Href: opdsHref(baseURL, "/opds/recent"), Type: opdsNavLinkType}},
				},
				{
					ID:      "urn:chaptercity:opds:libraries",
					Title:   "Libraries",
					Updated: now,
					Summary: "Browse series grouped by Library",
					Links:   []opdsLink{{Rel: opdsRelSubsection, Href: opdsHref(baseURL, "/opds/libraries"), Type: opdsNavLinkType}},
				},
			},
		}
		return renderOPDSFeed(c, opdsNavigationMIME, feed)
	}
}

func handleOPDSSearchDescription(baseURL string) echo.HandlerFunc {
	return func(c echo.Context) error {
		tmpl := opdsHref(baseURL, "/opds/series?q={searchTerms}")
		doc := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  <ShortName>Chapter City</ShortName>
  <Description>Search series in Chapter City OPDS catalog</Description>
  <InputEncoding>UTF-8</InputEncoding>
  <Url type="application/atom+xml;profile=opds-catalog;kind=navigation" template=%q/>
</OpenSearchDescription>`, tmpl)
		return c.Blob(http.StatusOK, "application/opensearchdescription+xml; charset=utf-8", []byte(doc))
	}
}

func handleOPDSLibraries(libSvc LibraryService, baseURL string) echo.HandlerFunc {
	return func(c echo.Context) error {
		libs, err := libSvc.ListLibraries(c.Request().Context())
		if err != nil {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339)
		entries := make([]opdsEntry, 0, len(libs))
		for _, lib := range libs {
			if lib.Entity == nil {
				continue
			}
			entries = append(entries, opdsEntry{
				ID:      "urn:chaptercity:opds:library:" + lib.Entity.ID.String(),
				Title:   lib.Entity.Name,
				Updated: now,
				Summary: fmt.Sprintf("%d series", lib.SeriesCount),
				Links:   []opdsLink{{Rel: opdsRelSubsection, Href: opdsHref(baseURL, "/opds/libraries/"+lib.Entity.ID.String()), Type: opdsNavLinkType}},
			})
		}
		return renderOPDSFeed(c, opdsNavigationMIME, opdsFeed{
			ID:      "urn:chaptercity:opds:libraries",
			Title:   "Libraries",
			Updated: now,
			Links: []opdsLink{
				{Rel: opdsRelSelf, Href: opdsHref(baseURL, "/opds/libraries"), Type: opdsNavLinkType},
				{Rel: opdsRelStart, Href: opdsHref(baseURL, opdsRootHref), Type: opdsNavLinkType},
			},
			Entries: entries,
		})
	}
}

func handleOPDSSeriesList(libSvc LibraryService, sortMode, baseURL string) echo.HandlerFunc {
	return func(c echo.Context) error {
		filter := library.SeriesListFilter{
			Query: strings.TrimSpace(c.QueryParam("q")),
			Sort:  sortMode,
		}
		feedID := "urn:chaptercity:opds:series"
		title := "All Series"
		selfPath := "/opds/series"
		if sortMode == sortColAdded {
			feedID = "urn:chaptercity:opds:recent"
			title = "Recently Added"
			selfPath = "/opds/recent"
		}
		if rawLib := strings.TrimSpace(c.Param("id")); rawLib != "" {
			libID, err := uuid.Parse(rawLib)
			if err != nil {
				return domain.ErrNotFound
			}
			filter.LibraryID = &libID
			feedID = "urn:chaptercity:opds:library:" + libID.String()
			title = "Library Series"
			selfPath = "/opds/libraries/" + libID.String()
		}

		items, err := libSvc.ListSeries(c.Request().Context(), filter)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339)
		entries := make([]opdsEntry, 0, len(items))
		for _, it := range items {
			links := []opdsLink{
				{Rel: opdsRelSubsection, Href: opdsHref(baseURL, "/opds/series/"+it.ID.String()), Type: opdsAcqLinkType},
			}
			if coverURL := opdsCoverHref(baseURL, it.CoverKey); coverURL != "" {
				links = append(links,
					opdsLink{Rel: "http://opds-spec.org/image", Href: coverURL, Type: opdsCoverMIME},
					opdsLink{Rel: "http://opds-spec.org/image/thumbnail", Href: coverURL, Type: opdsCoverMIME},
				)
			}
			summary := fmt.Sprintf("%s · %d / %d chapters owned", it.LibraryName, it.OwnedChapters, it.TotalChapters)
			if it.OwnedVolumes > 0 && it.TotalVolumes > 0 && it.OwnedChapters == 0 {
				summary = fmt.Sprintf("%s · %d / %d volumes owned", it.LibraryName, it.OwnedVolumes, it.TotalVolumes)
			}
			entries = append(entries, opdsEntry{
				ID:      "urn:chaptercity:opds:series:" + it.ID.String(),
				Title:   it.TitleCanonical,
				Updated: now,
				Summary: summary,
				Links:   links,
			})
		}

		return renderOPDSFeed(c, opdsNavigationMIME, opdsFeed{
			ID:      feedID,
			Title:   title,
			Updated: now,
			Links: []opdsLink{
				{Rel: opdsRelSelf, Href: opdsHref(baseURL, selfPath), Type: opdsNavLinkType},
				{Rel: opdsRelStart, Href: opdsHref(baseURL, opdsRootHref), Type: opdsNavLinkType},
			},
			Entries: entries,
		})
	}
}

func handleOPDSSeriesAcquisitions(libSvc LibraryService, baseURL string) echo.HandlerFunc {
	return func(c echo.Context) error {
		seriesID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		detail, err := libSvc.GetSeriesDetail(c.Request().Context(), seriesID)
		if err != nil {
			return err
		}

		now := detail.Series.UpdatedAt.UTC().Format(time.RFC3339)
		coverURL := opdsCoverHref(baseURL, detail.Series.CoverKey)
		var authors []opdsAuthor
		for _, a := range detail.Series.ExtraMetaJSON.Authors {
			authors = append(authors, opdsAuthor{Name: a})
		}

		entries := make([]opdsEntry, 0, len(detail.MediaFiles))
		for _, mf := range detail.MediaFiles {
			mimeType := opdsArchiveMIME(domain.FileFormat(mf.FileFormat))
			links := []opdsLink{
				{
					Rel:    "http://opds-spec.org/acquisition",
					Href:   opdsHref(baseURL, "/opds/download/"+mf.ID.String()),
					Type:   mimeType,
					Length: mf.SizeBytes,
				},
			}
			if coverURL != "" {
				links = append(links,
					opdsLink{Rel: "http://opds-spec.org/image", Href: coverURL, Type: opdsCoverMIME},
					opdsLink{Rel: "http://opds-spec.org/image/thumbnail", Href: coverURL, Type: opdsCoverMIME},
				)
			}
			entries = append(entries, opdsEntry{
				ID:      "urn:chaptercity:opds:file:" + mf.ID.String(),
				Title:   mf.RelativePath,
				Updated: mf.UpdatedAt.UTC().Format(time.RFC3339),
				Summary: fmt.Sprintf("%s · %d pages · %s", domain.QualityTier(mf.QualityTier).Label(), mf.PageCount, formatByteSize(mf.SizeBytes)),
				Authors: authors,
				Links:   links,
			})
		}

		return renderOPDSFeed(c, opdsAcquisitionMIME, opdsFeed{
			ID:      "urn:chaptercity:opds:series:" + detail.Series.ID.String(),
			Title:   detail.Series.TitleCanonical,
			Updated: now,
			Links: []opdsLink{
				{Rel: opdsRelSelf, Href: opdsHref(baseURL, "/opds/series/"+detail.Series.ID.String()), Type: opdsAcqLinkType},
				{Rel: opdsRelStart, Href: opdsHref(baseURL, opdsRootHref), Type: opdsNavLinkType},
			},
			Entries: entries,
		})
	}
}

func handleOPDSDownload(libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		fileID, err := uuid.Parse(c.Param("id"))
		if err != nil {
			return domain.ErrNotFound
		}
		info, err := libSvc.GetMediaFileForOPDS(c.Request().Context(), fileID)
		if err != nil {
			return err
		}

		cleanRel, err := media.ValidateArchiveEntryPath(info.RelativePath)
		if err != nil {
			return domain.ErrNotFound
		}
		libRoot, err := os.OpenRoot(info.LibraryRoot)
		if err != nil {
			return domain.ErrNotFound
		}
		defer func() { _ = libRoot.Close() }()

		lstat, err := libRoot.Lstat(cleanRel)
		if err != nil || lstat.IsDir() || lstat.Mode()&os.ModeSymlink != 0 {
			return domain.ErrNotFound
		}
		f, err := libRoot.Open(cleanRel)
		if err != nil {
			return domain.ErrNotFound
		}
		defer func() { _ = f.Close() }()

		stat, err := f.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			return domain.ErrNotFound
		}

		c.Response().Header().Set("Content-Type", opdsArchiveMIME(info.Format))
		c.Response().Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Filename}))
		http.ServeContent(c.Response(), c.Request(), info.Filename, stat.ModTime(), f)
		return nil
	}
}

func opdsArchiveMIME(format domain.FileFormat) string {
	switch format {
	case domain.FileFormatCBZ:
		return "application/vnd.comicbook+zip"
	case domain.FileFormatCBR:
		return "application/vnd.comicbook-rar"
	case domain.FileFormatEPUB:
		return "application/epub+zip"
	case domain.FileFormatPDF:
		return "application/pdf"
	default:
		return "application/octet-stream"
	}
}
