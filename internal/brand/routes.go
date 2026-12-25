package brand

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// fileCache: the web asks with `?v=<brand id>`, so a new brand is a new URL.
const fileCache = "public, max-age=3600"

// FileInput is GET /api/brand/{file}.
type FileInput struct {
	File string `path:"file" doc:"A file name listed in brand.json of the active brand, for example logo-on-dark.svg."`
}

// file is brandFileController: the raw picture, 404 for any other name.
func file(ctx context.Context, in *FileInput) (*huma.StreamResponse, error) {
	body, contentType, ok, err := File(ctx, in.File)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "File logo"))
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		hc.SetHeader("Content-Type", contentType)
		hc.SetHeader("Cache-Control", fileCache)
		hc.SetStatus(http.StatusOK)
		_, _ = hc.BodyWriter().Write(body)
	}}, nil
}

// RegisterRoutes adds the logo route. It needs no session: the login page and the tablet show the logo before a login
// (the old proxy left /api/brand public).
func RegisterRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "brand-file", Method: http.MethodGet, Path: "/api/brand/{file}", Tags: []string{"site"},
		Summary: "Logo, favicon or app icon of the active brand, open without a session",
	}, file)
}
