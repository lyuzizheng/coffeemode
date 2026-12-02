package cafes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	handlercafes "coffeemode-api/handler/cafes"
	servicecafes "coffeemode-api/service/cafes"
	"coffeemode-api/util"
)

const (
	hUserID  = "11111111-1111-4111-8111-111111111111"
	hCafeID  = "33333333-3333-4333-8333-333333333333"
	hPhotoID = "44444444-4444-4444-8444-444444444444"
)

type stubCafesService struct {
	listResp   *dto.ListCafesResponse
	createResp *dto.CreateCafeResponse
	detailResp *dto.PublicCafeDetail
	deleteResp *dto.DeleteCafeResponse
	recovResp  *dto.ListCafesResponse
	visResp    *dto.SetCafeVisibilityResponse
	siteResp   *dto.CafeSitemapResponse
	err        error
	lastConf   bool
	lastVis    string
}

func (s *stubCafesService) ListNearby(_ context.Context, _ servicecafes.ListNearbyRequest) (*dto.ListCafesResponse, error) {
	return s.listResp, s.err
}
func (s *stubCafesService) Create(_ context.Context, _ string, _ *servicecafes.CreateCafeInput) (*dto.CreateCafeResponse, error) {
	return s.createResp, s.err
}
func (s *stubCafesService) GetDetail(_ context.Context, _, _ string) (*dto.PublicCafeDetail, error) {
	return s.detailResp, s.err
}
func (s *stubCafesService) Delete(_ context.Context, _, _ string, confirm bool) (*dto.DeleteCafeResponse, error) {
	s.lastConf = confirm
	return s.deleteResp, s.err
}
func (s *stubCafesService) GetRecovery(_ context.Context, _, _ string) (*dto.ListCafesResponse, error) {
	return s.recovResp, s.err
}
func (s *stubCafesService) SetVisibility(_ context.Context, _, _, vis string) (*dto.SetCafeVisibilityResponse, error) {
	s.lastVis = vis
	return s.visResp, s.err
}
func (s *stubCafesService) ListSitemap(_ context.Context) (*dto.CafeSitemapResponse, error) {
	return s.siteResp, s.err
}

func setupTestHertz(injectAuth bool) *server.Hertz {
	h := server.Default()
	authMW := func(ctx context.Context, c *app.RequestContext) {
		if injectAuth {
			util.CtxSetAuthContext(c, &util.AuthContext{UserID: hUserID})
		}
		c.Next(ctx)
	}
	cafes := h.Group("/api/cafes")
	cafes.GET("", authMW, handlercore.WrapCustomHandler(handlercafes.ListNearby))
	cafes.POST("", authMW, handlercore.WrapCreatedHandler(handlercafes.Create))
	cafes.GET("/sitemap", handlercore.WrapCustomHandler(handlercafes.Sitemap))
	cafes.GET("/:id", authMW, handlercore.WrapCustomHandler(handlercafes.GetDetail))
	cafes.DELETE("/:id", authMW, handlercore.WrapCustomHandler(handlercafes.Delete))
	cafes.GET("/:id/recovery", authMW, handlercore.WrapCustomHandler(handlercafes.Recovery))
	cafes.PATCH("/:id/visibility", authMW, handlercore.WrapCustomHandler(handlercafes.SetVisibility))
	return h
}

func TestCafesHandlers_RoutesAndStatuses(t *testing.T) {
	stub := &stubCafesService{
		listResp:   &dto.ListCafesResponse{Cafes: []dto.CafeSummary{{ID: hCafeID, Name: "Nylon"}}},
		createResp: &dto.CreateCafeResponse{CafeID: hCafeID, CheckinID: "ck-1", TZ: "Asia/Singapore"},
		detailResp: &dto.PublicCafeDetail{ID: hCafeID, Name: "Nylon", Gallery: []dto.PublicStoredImage{}},
		deleteResp: &dto.DeleteCafeResponse{OK: true, ID: hCafeID, RemovedCheckins: 1, Shell: true},
		recovResp:  &dto.ListCafesResponse{Cafes: []dto.CafeSummary{}},
		visResp:    &dto.SetCafeVisibilityResponse{OK: true, ID: hCafeID, Visibility: "private"},
		siteResp:   &dto.CafeSitemapResponse{Entries: []dto.CafeSitemapEntry{{ID: hCafeID, UpdatedAt: "2026-01-01T00:00:00Z", Lastmod: "2026-01-01T00:00:00Z"}}},
	}
	handlercafes.SetService(stub)
	t.Cleanup(func() { handlercafes.SetService(nil) })

	h := setupTestHertz(true)

	// GET /api/cafes/sitemap resolves to sitemap (not /:id)
	w := ut.PerformRequest(h.Engine, http.MethodGet, "/api/cafes/sitemap", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	var siteOut dto.CafeSitemapResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &siteOut))
	require.Len(t, siteOut.Entries, 1)
	assert.Equal(t, hCafeID, siteOut.Entries[0].ID)

	// POST /api/cafes -> 201 Created
	createBody := `{"name":"Nylon","lat":1.3,"lng":103.8,"checkin":{"scores":{"overall":90},"max_stay":"2h","note":"Nice","photo_ids":["` + hPhotoID + `"]}}`
	w = ut.PerformRequest(h.Engine, http.MethodPost, "/api/cafes", &ut.Body{Body: bytes.NewBufferString(createBody), Len: len(createBody)})
	assert.Equal(t, http.StatusCreated, w.Code)

	// GET /api/cafes/:id -> 200 OK
	w = ut.PerformRequest(h.Engine, http.MethodGet, "/api/cafes/"+hCafeID, nil)
	assert.Equal(t, http.StatusOK, w.Code)

	// DELETE /api/cafes/:id with confirm=true
	delBody := `{"confirm":true}`
	w = ut.PerformRequest(h.Engine, http.MethodDelete, "/api/cafes/"+hCafeID, &ut.Body{Body: bytes.NewBufferString(delBody), Len: len(delBody)})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, stub.lastConf)

	// PATCH /api/cafes/:id/visibility
	visBody := `{"visibility":"private"}`
	w = ut.PerformRequest(h.Engine, http.MethodPatch, "/api/cafes/"+hCafeID+"/visibility", &ut.Body{Body: bytes.NewBufferString(visBody), Len: len(visBody)})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "private", stub.lastVis)

	// GET /api/cafes/:id/recovery
	w = ut.PerformRequest(h.Engine, http.MethodGet, "/api/cafes/"+hCafeID+"/recovery", nil)
	assert.Equal(t, http.StatusOK, w.Code)

	// 409 conflict envelope propagation
	stub.err = errs.New(errs.CodeCafeExists, "cafe already exists").WithDetails(map[string]any{"cafe_id": hCafeID})
	w = ut.PerformRequest(h.Engine, http.MethodPost, "/api/cafes", &ut.Body{Body: bytes.NewBufferString(createBody), Len: len(createBody)})
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), `"cafe_exists"`)
	assert.Contains(t, w.Body.String(), hCafeID)
}
