package web

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	oaKeyDescription   = "description"
	oaKeyType          = "type"
	oaKeyProperties    = "properties"
	oaKeySchema        = "schema"
	oaKeyContent       = "content"
	oaMediaJSON        = "application/json"
	oaTypeString       = "string"
	oaInPath           = "path"
	oaInQuery          = "query"
	oaTagSystem        = "System"
	oaTagLibrarySeries = "Libraries & Series"
	oaTagAcquisition   = "Search, Queue, History & Wanted"
	oaDescSeriesUUID   = "Series UUID"
)

type apiParamSpec struct {
	Name        string
	In          string // "path" | "query"
	Required    bool
	Description string
}

type apiEndpointSpec struct {
	Tag        string
	Method     string
	Path       string
	Summary    string
	StatusCode string
	Params     []apiParamSpec
	BodyFields []string // top-level JSON string property names when POST accepts JSON
}

// apiEndpointSpecs is the single source of truth for both /api/v1/docs and /api/v1/openapi.json.
var apiEndpointSpecs = []apiEndpointSpec{
	{Tag: oaTagSystem, Method: http.MethodGet, Path: "/api/v1/system/status", Summary: "Runtime info, database size, disk spaces, and active health issues", StatusCode: "200"},
	{Tag: oaTagSystem, Method: http.MethodGet, Path: "/api/v1/system/health", Summary: "Active health checks and exposure warnings", StatusCode: "200"},
	{Tag: oaTagSystem, Method: http.MethodGet, Path: "/api/v1/system/backups", Summary: "List saved backup ZIPs", StatusCode: "200"},
	{Tag: oaTagSystem, Method: http.MethodPost, Path: "/api/v1/system/backups", Summary: "Create a new backup ZIP immediately", StatusCode: "201"},
	{Tag: oaTagSystem, Method: http.MethodGet, Path: "/api/v1/openapi.json", Summary: "Download the OpenAPI 3.0.3 JSON specification", StatusCode: "200"},

	{Tag: oaTagLibrarySeries, Method: http.MethodGet, Path: "/api/v1/libraries", Summary: "List configured Libraries / Root Folders", StatusCode: "200"},
	{Tag: oaTagLibrarySeries, Method: http.MethodPost, Path: "/api/v1/libraries", Summary: "Create a Library / Root Folder", StatusCode: "201", BodyFields: []string{"name", "root_path", "default_quality_profile_id"}},
	{Tag: oaTagLibrarySeries, Method: http.MethodGet, Path: "/api/v1/series", Summary: "List tracked Series (?q=, ?library_id=, ?status=, ?sort=)", StatusCode: "200", Params: []apiParamSpec{
		{Name: "q", In: oaInQuery, Description: "Full-text search query"},
		{Name: "library_id", In: oaInQuery, Description: "Filter by Library UUID"},
		{Name: "status", In: oaInQuery, Description: "Filter by publication status"},
		{Name: "sort", In: oaInQuery, Description: "Sort column"},
	}},
	{Tag: oaTagLibrarySeries, Method: http.MethodGet, Path: "/api/v1/series/{id}", Summary: "Get Series metadata and chapter counts", StatusCode: "200", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
	}},
	{Tag: oaTagLibrarySeries, Method: http.MethodPost, Path: "/api/v1/series/{id}/refresh", Summary: "Refresh Series metadata from AniList/MangaDex/MangaUpdates", StatusCode: "200", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
	}},
	{Tag: oaTagLibrarySeries, Method: http.MethodDelete, Path: "/api/v1/series/{id}", Summary: "Remove Series (?delete_files=true to also remove files on disk)", StatusCode: "204", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
		{Name: "delete_files", In: oaInQuery, Description: "Set true to also delete library files on disk"},
	}},
	{Tag: oaTagLibrarySeries, Method: http.MethodGet, Path: "/api/v1/series/{id}/chapters", Summary: "List canonical Chapters for a Series", StatusCode: "200", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
	}},
	{Tag: oaTagLibrarySeries, Method: http.MethodPost, Path: "/api/v1/chapters/{id}/monitor", Summary: "Toggle monitored flag on a Chapter", StatusCode: "200", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: "Chapter UUID"},
	}},

	{Tag: oaTagAcquisition, Method: http.MethodGet, Path: "/api/v1/series/{id}/search", Summary: "Run Interactive Search (?chapter_id= or ?volume_id= optional)", StatusCode: "200", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
		{Name: "chapter_id", In: oaInQuery, Description: "Optional Chapter UUID"},
		{Name: "volume_id", In: oaInQuery, Description: "Optional Volume UUID"},
	}},
	{Tag: oaTagAcquisition, Method: http.MethodPost, Path: "/api/v1/series/{id}/grab", Summary: "Grab a candidate release and dispatch to a Download Client", StatusCode: "202", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: oaDescSeriesUUID},
	}, BodyFields: []string{"release_title", "protocol", "download_url", "chapter_id", "volume_id", "indexer_id"}},
	{Tag: oaTagAcquisition, Method: http.MethodGet, Path: "/api/v1/queue", Summary: "List active and pending downloads", StatusCode: "200"},
	{Tag: oaTagAcquisition, Method: http.MethodDelete, Path: "/api/v1/queue/{id}", Summary: "Cancel download (?blocklist=true&reason=... to blocklist)", StatusCode: "204", Params: []apiParamSpec{
		{Name: "id", In: oaInPath, Required: true, Description: "TrackedDownload UUID"},
		{Name: "blocklist", In: oaInQuery, Description: "Set true to add release to blocklist"},
		{Name: "reason", In: oaInQuery, Description: "Optional blocklist reason"},
	}},
	{Tag: oaTagAcquisition, Method: http.MethodGet, Path: "/api/v1/history", Summary: "List recent History events (?event=grabbed|imported|upgraded&limit=50)", StatusCode: "200", Params: []apiParamSpec{
		{Name: "event", In: oaInQuery, Description: "Filter by event type"},
		{Name: "limit", In: oaInQuery, Description: "Max rows (1..200)"},
	}},
	{Tag: oaTagAcquisition, Method: http.MethodGet, Path: "/api/v1/wanted/missing", Summary: "List monitored missing chapters (?page=1&filter=monitored|all&sort=&dir=)", StatusCode: "200", Params: []apiParamSpec{
		{Name: "page", In: oaInQuery, Description: "Page number (1-based)"},
		{Name: "filter", In: oaInQuery, Description: "monitored (default) or all"},
	}},
	{Tag: oaTagAcquisition, Method: http.MethodGet, Path: "/api/v1/wanted/cutoff", Summary: "List cutoff-unmet upgradeable chapters", StatusCode: "200", Params: []apiParamSpec{
		{Name: "page", In: oaInQuery, Description: "Page number (1-based)"},
		{Name: "filter", In: oaInQuery, Description: "monitored (default) or all"},
	}},

	{Tag: "Tasks", Method: http.MethodGet, Path: "/api/v1/tasks", Summary: "List scheduled tasks and recent command executions", StatusCode: "200"},
	{Tag: "Tasks", Method: http.MethodPost, Path: "/api/v1/tasks/run", Summary: "Trigger a named scheduled task immediately (body: {\"task\":\"RssSync\"})", StatusCode: "202", BodyFields: []string{"task"}},
}

func handleOpenAPISpec() echo.HandlerFunc {
	return func(c echo.Context) error {
		return c.JSON(http.StatusOK, buildOpenAPISpec())
	}
}

func handleAPIDocsPage(authSvc AuthService, libSvc LibraryService) echo.HandlerFunc {
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		meta := buildPageMeta(c, authSvc, libSvc, "API v1 — OpenAPI Reference", "system", "status")
		return Render(c, http.StatusOK, pages.APIDocsPage(meta, buildAPIDocsView()))
	}
}

func buildAPIDocsView() view.APIDocsPageView {
	var groups []view.APIEndpointGroupView
	groupIdx := make(map[string]int)
	for _, ep := range apiEndpointSpecs {
		idx, ok := groupIdx[ep.Tag]
		if !ok {
			idx = len(groups)
			groupIdx[ep.Tag] = idx
			groups = append(groups, view.APIEndpointGroupView{Tag: ep.Tag})
		}
		groups[idx].Endpoints = append(groups[idx].Endpoints, view.APIEndpointView{
			Method:  ep.Method,
			Path:    ep.Path,
			Summary: ep.Summary,
		})
	}
	return view.APIDocsPageView{
		Version: "1.0.0",
		SpecURL: "/api/v1/openapi.json",
		Groups:  groups,
	}
}

func buildOpenAPISpec() map[string]any {
	errRespRef := map[string]any{
		oaKeyDescription: "Error",
		oaKeyContent: map[string]any{
			oaMediaJSON: map[string]any{
				oaKeySchema: map[string]string{"$ref": "#/components/schemas/ErrorResponse"},
			},
		},
	}

	paths := make(map[string]map[string]any, len(apiEndpointSpecs))
	for _, ep := range apiEndpointSpecs {
		if paths[ep.Path] == nil {
			paths[ep.Path] = make(map[string]any)
		}
		op := map[string]any{
			"tags":     []string{ep.Tag},
			"summary":  ep.Summary,
			"security": []map[string][]string{{"ApiKeyAuth": {}}},
			"responses": map[string]any{
				ep.StatusCode: map[string]any{oaKeyDescription: "Success"},
				"400":         errRespRef,
				"401":         errRespRef,
				"404":         errRespRef,
			},
		}
		if len(ep.Params) > 0 {
			params := make([]map[string]any, 0, len(ep.Params))
			for _, p := range ep.Params {
				params = append(params, map[string]any{
					jsonKeyName:      p.Name,
					"in":             p.In,
					"required":       p.Required,
					oaKeyDescription: p.Description,
					oaKeySchema:      map[string]string{oaKeyType: oaTypeString},
				})
			}
			op["parameters"] = params
		}
		if len(ep.BodyFields) > 0 {
			props := make(map[string]any, len(ep.BodyFields))
			for _, f := range ep.BodyFields {
				props[f] = map[string]string{oaKeyType: oaTypeString}
			}
			op["requestBody"] = map[string]any{
				"required": true,
				oaKeyContent: map[string]any{
					oaMediaJSON: map[string]any{
						oaKeySchema: map[string]any{
							oaKeyType:       "object",
							oaKeyProperties: props,
						},
					},
				},
			}
		}
		paths[ep.Path][strings.ToLower(ep.Method)] = op
	}

	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":          "Chapter City API",
			"version":        "1.0.0",
			oaKeyDescription: "Self-hosted *arr-style Manga, Manhwa, and Manhua automation API. Authenticate requests using the header-only X-Api-Key header.",
		},
		"servers": []map[string]string{
			{"url": "/", oaKeyDescription: "Current Chapter City instance"},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"ApiKeyAuth": map[string]any{
					oaKeyType:        "apiKey",
					"in":             "header",
					jsonKeyName:      "X-Api-Key",
					oaKeyDescription: "Header-only API key from Settings -> General (query strings are rejected).",
				},
			},
			"schemas": map[string]any{
				"ErrorResponse": map[string]any{
					oaKeyType: "object",
					oaKeyProperties: map[string]any{
						"code":       map[string]string{oaKeyType: oaTypeString},
						"message":    map[string]string{oaKeyType: oaTypeString},
						"request_id": map[string]string{oaKeyType: oaTypeString},
					},
				},
			},
		},
		"paths": paths,
	}
}
