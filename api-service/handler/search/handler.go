// Package search provides the Hertz HTTP handler for GET /api/search.
package search

import (
	"context"
	"fmt"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
	"coffeemode-api/config"
	handlercore "coffeemode-api/handler"
	servicesearch "coffeemode-api/service/search"
	"coffeemode-api/util"
	"coffeemode-api/util/cities"
)

// Search handles GET /api/search, setting Cache-Control, X-Search-Mode, and X-Search-Cache headers.
func Search(ctx context.Context, c *app.RequestContext) {
	parsed := servicesearch.ParseQuery(func(name string) string {
		return string(c.QueryArgs().Peek(name))
	})
	filters, err := servicesearch.ValidateQuery(parsed)
	if err != nil {
		writeSearchError(ctx, c, err)
		return
	}

	cfCity := string(c.GetHeader("cf-ipcity"))
	cfCountry := string(c.GetHeader("cf-ipcountry"))
	filters.City = cities.ResolveEffectiveCity(cfCity, cfCountry, filters.City)

	// BRAWUKA-621: anonymous callers are always forced to stored-only results.
	authCtx := util.CtxGetAuthContext(c)
	if authCtx != nil && authCtx.UserID != "" {
		filters.ViewerID = authCtx.UserID
	} else {
		filters.IncludeLive = false
	}

	res, err := servicesearch.GetService().ExecuteCached(ctx, filters)
	if err != nil {
		writeSearchError(ctx, c, err)
		return
	}

	rc := config.ProductConfig.Search.ResponseCache
	cacheControl := fmt.Sprintf("private, max-age=%d, stale-while-revalidate=%d", rc.MaxAgeSeconds, rc.StaleWhileRevalidateSeconds)
	c.Response.Header.Set("Cache-Control", cacheControl)
	c.Response.Header.Set("X-Search-Mode", res.SearchMode)
	c.Response.Header.Set("X-Search-Cache", res.CacheState)
	response.WriteJSON(c, http.StatusOK, res.Response)
}

func writeSearchError(ctx context.Context, c *app.RequestContext, err error) {
	mapped := handlercore.MapServiceError(err)
	apiErr := errs.APIErrorOf(mapped)
	if apiErr == nil {
		apiErr = errs.ErrInternal
	}
	if apiErr.HTTPStatus >= http.StatusInternalServerError {
		logger.CtxErrorf(ctx, "[handler.search] server error: code=%s err=%v", apiErr.Code, err)
	} else {
		logger.CtxWarnf(ctx, "[handler.search] client error: code=%s msg=%s", apiErr.Code, apiErr.Message)
	}
	response.WriteError(ctx, c, apiErr)
}
