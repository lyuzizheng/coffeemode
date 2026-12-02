package search

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/dto"
	servicesearch "coffeemode-api/service/search"
	"coffeemode-api/util"
)

type stubSearchSvc struct {
	servicesearch.Service
	lastFilters servicesearch.Filters
	result      *dto.SearchExecutionResult
}

func (s *stubSearchSvc) ExecuteCached(_ context.Context, filters servicesearch.Filters) (*dto.SearchExecutionResult, error) {
	s.lastFilters = filters
	return s.result, nil
}

func TestSearchHandlerForcesAnonStoredOnlyAndSetsHeaders(t *testing.T) {
	orig := servicesearch.GetService()
	t.Cleanup(func() { servicesearch.SetService(orig) })

	stub := &stubSearchSvc{
		result: &dto.SearchExecutionResult{
			Response: &dto.SearchResponse{
				Results:       []dto.SearchResultItem{},
				TotalCount:    0,
				IsWeakResults: true,
			},
			SearchMode: servicesearch.SearchModeStoredOnly,
			CacheState: servicesearch.CacheStateHit,
		},
	}
	servicesearch.SetService(stub)

	t.Run("anonymous caller forced to include_live=false", func(t *testing.T) {
		c := app.NewContext(0)
		c.Request.SetRequestURI("/api/search?q=nylon&city=singapore&include_live=true")
		Search(context.Background(), c)

		require.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.False(t, stub.lastFilters.IncludeLive)
		assert.Equal(t, "singapore", stub.lastFilters.City)
		assert.Contains(t, string(c.Response.Header.Peek("Cache-Control")), "private, max-age=")
		assert.Equal(t, "stored_only", string(c.Response.Header.Peek("X-Search-Mode")))
		assert.Equal(t, "hit", string(c.Response.Header.Peek("X-Search-Cache")))
	})

	t.Run("signed-in caller preserves include_live=true", func(t *testing.T) {
		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
		c.Request.SetRequestURI("/api/search?q=nylon&city=tokyo&include_live=true")
		Search(context.Background(), c)

		require.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.True(t, stub.lastFilters.IncludeLive)
		assert.Equal(t, "tokyo", stub.lastFilters.City)
		assert.Equal(t, "11111111-1111-4111-8111-111111111111", stub.lastFilters.ViewerID)
	})
}
