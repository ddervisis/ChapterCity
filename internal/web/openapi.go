package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/labstack/echo/v4"

	"github.com/ddervisis/ChapterCity/web/templates/pages"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	apiTagSystem            = "System"
	apiTagRootFoldersSeries = "Root Folders & Series"
	apiTagAcquisition       = "Search, Queue, History & Wanted"
	apiTagTasks             = "Tasks"
)

var apiTagOrder = map[string]int{
	apiTagSystem:            1,
	apiTagRootFoldersSeries: 2,
	apiTagAcquisition:       3,
	apiTagTasks:             4,
}

type apiReqMetaContextKey struct{}

type apiRequestMeta struct {
	Host      string
	XFF       string
	RequestID string
}

// apiRequestMetaMiddleware captures Echo's r.Host, X-Forwarded-For, and generated X-Request-ID
// response header into the request context for Huma handlers and error formatting.
func apiRequestMetaMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			meta := apiRequestMeta{
				Host:      req.Host,
				XFF:       req.Header.Get("X-Forwarded-For"),
				RequestID: c.Response().Header().Get(echo.HeaderXRequestID),
			}
			c.SetRequest(req.WithContext(context.WithValue(req.Context(), apiReqMetaContextKey{}, meta)))
			return next(c)
		}
	}
}

func apiReqMetaFromContext(ctx context.Context) apiRequestMeta {
	if ctx == nil {
		return apiRequestMeta{}
	}
	meta, _ := ctx.Value(apiReqMetaContextKey{}).(apiRequestMeta)
	return meta
}

func init() {
	buildErr := func(reqID string, status int, msg string, errs ...error) huma.StatusError {
		message := msg
		if len(errs) > 0 && errs[0] != nil {
			if se, ok := errors.AsType[huma.StatusError](errs[0]); ok {
				message = se.Error()
			} else if msg == "" {
				message = errs[0].Error()
			}
		}
		return &apiResponseError{
			status:    status,
			Code:      statusToCode(status),
			Message:   message,
			RequestID: reqID,
		}
	}
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		return buildErr("", status, msg, errs...)
	}
	huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
		reqID := ""
		if ctx != nil {
			reqID = apiReqMetaFromContext(ctx.Context()).RequestID
		}
		return buildErr(reqID, status, msg, errs...)
	}
}

func newHumaConfig() huma.Config {
	cfg := huma.DefaultConfig("Chapter City API", "1.0.0")
	// Serve OpenAPI JSON & zero-JS docs through our authenticated routes instead of Huma's default public paths.
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.Info.Description = "Self-hosted *arr-style Manga, Manhwa, and Manhua automation API. Authenticate requests using the header-only X-Api-Key header."
	cfg.Servers = []*huma.Server{
		{URL: "/", Description: "Current Chapter City instance"},
	}
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"ApiKeyAuth": {
			Type:        "apiKey",
			In:          "header",
			Name:        "X-Api-Key",
			Description: "Header-only API key from Settings -> General (query strings are rejected).",
		},
	}
	cfg.Security = []map[string][]string{{"ApiKeyAuth": {}}}
	return cfg
}

func toHumaError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	reqID := apiReqMetaFromContext(ctx).RequestID
	if se, ok := errors.AsType[*apiResponseError](err); ok {
		if se.RequestID == "" {
			se.RequestID = reqID
		}
		return se
	}
	if _, ok := errors.AsType[huma.StatusError](err); ok {
		return err
	}
	status, code, msg := classifyError(err)
	return &apiResponseError{
		status:    status,
		Code:      code,
		Message:   msg,
		RequestID: reqID,
	}
}

func newAPIStatusError(ctx context.Context, status int, msg string) error {
	return &apiResponseError{
		status:    status,
		Code:      statusToCode(status),
		Message:   msg,
		RequestID: apiReqMetaFromContext(ctx).RequestID,
	}
}

func handleOpenAPISpec(api huma.API) echo.HandlerFunc {
	// Pre-render the auto-generated OpenAPI 3.0.3 JSON once at startup (immutable after route registration).
	specBytes, err := api.OpenAPI().Downgrade()
	return func(c echo.Context) error {
		if err != nil {
			return echo.NewHTTPError(http.StatusInternalServerError, "failed to render OpenAPI specification")
		}
		return c.Blob(http.StatusOK, "application/json; charset=utf-8", specBytes)
	}
}

func handleAPIDocsPage(authSvc AuthService, libSvc LibraryService, api huma.API) echo.HandlerFunc {
	docsView := buildAPIDocsViewFromOpenAPI(api.OpenAPI())
	return func(c echo.Context) error {
		SetVaryHTMX(c)
		meta := buildPageMeta(c, authSvc, libSvc, "API v1 — OpenAPI Reference", "system", "status")
		return Render(c, http.StatusOK, pages.APIDocsPage(meta, docsView))
	}
}

func buildAPIDocsViewFromOpenAPI(oa *huma.OpenAPI) view.APIDocsPageView {
	type flatOp struct {
		tag string
		ep  view.APIEndpointView
	}

	var ops []flatOp
	for p, pi := range oa.Paths {
		for _, pair := range pathOperations(pi) {
			tag := "General"
			if len(pair.op.Tags) > 0 {
				tag = pair.op.Tags[0]
			}
			ops = append(ops, flatOp{
				tag: tag,
				ep: view.APIEndpointView{
					Method:     pair.method,
					Path:       p,
					Summary:    pair.op.Summary,
					StatusCode: extractSuccessStatus(pair.op),
					Params:     extractParamViews(pair.op),
					BodyFields: extractBodyFieldViews(oa, pair.op),
					Responses:  extractResponseViews(pair.op),
				},
			})
		}
	}

	slices.SortStableFunc(ops, func(a, b flatOp) int {
		ta, tb := apiTagOrder[a.tag], apiTagOrder[b.tag]
		if ta == 0 {
			ta = 99
		}
		if tb == 0 {
			tb = 99
		}
		if ta != tb {
			return ta - tb
		}
		if a.tag != b.tag {
			return strings.Compare(a.tag, b.tag)
		}
		if a.ep.Path != b.ep.Path {
			return strings.Compare(a.ep.Path, b.ep.Path)
		}
		return strings.Compare(a.ep.Method, b.ep.Method)
	})

	var groups []view.APIEndpointGroupView
	groupIdx := make(map[string]int)
	for _, op := range ops {
		idx, ok := groupIdx[op.tag]
		if !ok {
			idx = len(groups)
			groupIdx[op.tag] = idx
			groups = append(groups, view.APIEndpointGroupView{Tag: op.tag})
		}
		groups[idx].Endpoints = append(groups[idx].Endpoints, op.ep)
	}

	version := "1.0.0"
	if oa.Info != nil && oa.Info.Version != "" {
		version = oa.Info.Version
	}
	return view.APIDocsPageView{
		Version: version,
		SpecURL: "/api/v1/openapi.json",
		Groups:  groups,
	}
}

func extractSuccessStatus(op *huma.Operation) string {
	var codes []string
	for code := range op.Responses {
		if strings.HasPrefix(code, "2") {
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return "200"
	}
	slices.Sort(codes)
	return codes[0]
}

func extractResponseViews(op *huma.Operation) []view.APIResponseView {
	if len(op.Responses) == 0 {
		return nil
	}
	codes := make([]string, 0, len(op.Responses))
	for code := range op.Responses {
		codes = append(codes, code)
	}
	slices.Sort(codes)

	out := make([]view.APIResponseView, 0, len(codes))
	for _, code := range codes {
		desc := ""
		if r := op.Responses[code]; r != nil {
			desc = r.Description
		}
		if desc == "" {
			desc = code
		}
		out = append(out, view.APIResponseView{
			Code:        code,
			Description: desc,
		})
	}
	return out
}

func extractParamViews(op *huma.Operation) []view.APIParamView {
	var params []view.APIParamView
	for _, p := range op.Parameters {
		if p == nil || p.In == "header" {
			continue
		}
		typ := "string"
		defVal := ""
		if p.Schema != nil {
			if p.Schema.Type != "" {
				typ = p.Schema.Type
			}
			if p.Schema.Default != nil {
				defVal = fmt.Sprintf("%v", p.Schema.Default)
			}
		}
		params = append(params, view.APIParamView{
			Name:        p.Name,
			In:          p.In,
			Type:        typ,
			Required:    p.Required,
			Default:     defVal,
			Description: p.Description,
		})
	}
	return params
}

func requestBodyJSONSchema(oa *huma.OpenAPI, op *huma.Operation) *huma.Schema {
	if op.RequestBody == nil || op.RequestBody.Content == nil {
		return nil
	}
	mt, ok := op.RequestBody.Content["application/json"]
	if !ok || mt == nil || mt.Schema == nil {
		return nil
	}
	return resolveSchema(oa, mt.Schema)
}

func extractBodyFieldViews(oa *huma.OpenAPI, op *huma.Operation) []view.APIBodyFieldView {
	sc := requestBodyJSONSchema(oa, op)
	if sc == nil || len(sc.Properties) == 0 {
		return nil
	}

	reqSet := make(map[string]struct{}, len(sc.Required))
	for _, r := range sc.Required {
		reqSet[r] = struct{}{}
	}

	fields := make([]view.APIBodyFieldView, 0, len(sc.Properties))
	for name, prop := range sc.Properties {
		if prop == nil {
			continue
		}
		resolved := resolveSchema(oa, prop)
		typ := "string"
		desc := prop.Description
		if resolved != nil {
			if resolved.Type != "" {
				typ = resolved.Type
			}
			if desc == "" {
				desc = resolved.Description
			}
		}
		_, isReq := reqSet[name]
		fields = append(fields, view.APIBodyFieldView{
			Name:        name,
			Type:        typ,
			Required:    isReq,
			Description: desc,
		})
	}
	slices.SortStableFunc(fields, func(a, b view.APIBodyFieldView) int {
		if a.Required != b.Required {
			if a.Required {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return fields
}

func resolveSchema(oa *huma.OpenAPI, sc *huma.Schema) *huma.Schema {
	if sc == nil || sc.Ref == "" || oa == nil || oa.Components == nil || oa.Components.Schemas == nil {
		return sc
	}
	if resolved := oa.Components.Schemas.SchemaFromRef(sc.Ref); resolved != nil {
		return resolved
	}
	return sc
}

type methodOpPair struct {
	method string
	op     *huma.Operation
}

func pathOperations(pi *huma.PathItem) []methodOpPair {
	if pi == nil {
		return nil
	}
	candidates := []methodOpPair{
		{http.MethodGet, pi.Get},
		{http.MethodPost, pi.Post},
		{http.MethodPut, pi.Put},
		{http.MethodPatch, pi.Patch},
		{http.MethodDelete, pi.Delete},
	}
	var out []methodOpPair
	for _, c := range candidates {
		if c.op != nil {
			out = append(out, c)
		}
	}
	return out
}
