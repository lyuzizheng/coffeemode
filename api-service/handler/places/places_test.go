package places_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	handlerplaces "coffeemode-api/handler/places"
	serviceplaces "coffeemode-api/service/places"
	"coffeemode-api/util"
)

type fakePlacesService struct {
	searchFn       func(ctx context.Context, req serviceplaces.SearchRequest) (*dto.POISearchResponse, error)
	autocompleteFn func(ctx context.Context, req serviceplaces.AutocompleteRequest) (*dto.AutocompleteResponse, error)
	detailsFn      func(ctx context.Context, placeID, session string) (*dto.POI, error)
	storeExtFn     func(ctx context.Context, pois []dto.POI) (*dto.StoreExternalResponse, error)
	resolveFn      func(ctx context.Context, req serviceplaces.ResolveRequest) (*dto.POI, error)
	mapkitFn       func(ctx context.Context) (*dto.MapKitTokenResponse, error)
}

func (f *fakePlacesService) Search(ctx context.Context, req serviceplaces.SearchRequest) (*dto.POISearchResponse, error) {
	return f.searchFn(ctx, req)
}
func (f *fakePlacesService) Autocomplete(ctx context.Context, req serviceplaces.AutocompleteRequest) (*dto.AutocompleteResponse, error) {
	return f.autocompleteFn(ctx, req)
}
func (f *fakePlacesService) Details(ctx context.Context, placeID, session string) (*dto.POI, error) {
	return f.detailsFn(ctx, placeID, session)
}
func (f *fakePlacesService) StoreExternal(ctx context.Context, pois []dto.POI) (*dto.StoreExternalResponse, error) {
	return f.storeExtFn(ctx, pois)
}
func (f *fakePlacesService) Resolve(ctx context.Context, req serviceplaces.ResolveRequest) (*dto.POI, error) {
	return f.resolveFn(ctx, req)
}
func (f *fakePlacesService) GetMapKitToken(ctx context.Context) (*dto.MapKitTokenResponse, error) {
	return f.mapkitFn(ctx)
}
func (f *fakePlacesService) VerifyPlaceReference(_ context.Context, _, _ string) (*dto.POI, error) {
	return nil, nil
}

func TestPlacesHandlers(t *testing.T) {
	t.Run("GET /api/places/search parses query and returns results", func(t *testing.T) {
		var gotReq serviceplaces.SearchRequest
		handlerplaces.SetService(&fakePlacesService{
			searchFn: func(_ context.Context, req serviceplaces.SearchRequest) (*dto.POISearchResponse, error) {
				gotReq = req
				return &dto.POISearchResponse{
					Results: []dto.POISearchHit{{POI: dto.POI{PlaceID: "g-1", Source: "google", Name: "Kopi"}}},
				}, nil
			},
		})
		t.Cleanup(func() { handlerplaces.SetService(nil) })

		c := app.NewContext(0)
		c.Request.SetRequestURI("/api/places/search?q=kopi&lat=1.35&lng=103.8&r=5")
		handlercore.WrapCustomHandler(handlerplaces.Search)(context.Background(), c)

		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Equal(t, "kopi", gotReq.Q)
		assert.True(t, gotReq.LatProvided && gotReq.LngProvided && gotReq.RProvided)
		assert.Equal(t, 5.0, gotReq.R)
	})

	t.Run("GET /api/places/autocomplete and details", func(t *testing.T) {
		handlerplaces.SetService(&fakePlacesService{
			autocompleteFn: func(_ context.Context, req serviceplaces.AutocompleteRequest) (*dto.AutocompleteResponse, error) {
				assert.Equal(t, "11111111-1111-1111-1111-111111111111", req.Session)
				return &dto.AutocompleteResponse{Predictions: []dto.PlacePrediction{{PlaceID: "p-1", Name: "Kopi"}}}, nil
			},
			detailsFn: func(_ context.Context, placeID, _ string) (*dto.POI, error) {
				return &dto.POI{PlaceID: placeID, Source: "google", Name: "Kopi"}, nil
			},
		})
		t.Cleanup(func() { handlerplaces.SetService(nil) })

		cAuto := app.NewContext(0)
		cAuto.Request.SetRequestURI("/api/places/autocomplete?q=kopi&session=11111111-1111-1111-1111-111111111111")
		handlercore.WrapCustomHandler(handlerplaces.Autocomplete)(context.Background(), cAuto)
		assert.Equal(t, http.StatusOK, cAuto.Response.StatusCode())

		cDet := app.NewContext(0)
		cDet.Request.SetRequestURI("/api/places/details?place_id=ChIJ123")
		handlercore.WrapCustomHandler(handlerplaces.Details)(context.Background(), cDet)
		assert.Equal(t, http.StatusOK, cDet.Response.StatusCode())
	})

	t.Run("POST /api/places/external handles invalid JSON and valid payload", func(t *testing.T) {
		handlerplaces.SetService(&fakePlacesService{
			storeExtFn: func(_ context.Context, pois []dto.POI) (*dto.StoreExternalResponse, error) {
				return &dto.StoreExternalResponse{Stored: len(pois)}, nil
			},
		})
		t.Cleanup(func() { handlerplaces.SetService(nil) })

		cBad := app.NewContext(0)
		cBad.Request.SetBodyString("{bad-json")
		handlercore.WrapCustomHandler(handlerplaces.StoreExternal)(context.Background(), cBad)
		assert.Equal(t, http.StatusBadRequest, cBad.Response.StatusCode())
		errBody, err := util.UnmarshalToMap(cBad.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, string(errs.CodeInvalidBody), errBody["error"])

		cOK := app.NewContext(0)
		cOK.Request.SetBodyString(`{"pois":[{"place_id":"a-1","source":"apple","name":"Apple Cafe","lat":1.3,"lng":103.8}]}`)
		handlercore.WrapCustomHandler(handlerplaces.StoreExternal)(context.Background(), cOK)
		assert.Equal(t, http.StatusOK, cOK.Response.StatusCode())
	})

	t.Run("POST /api/places/resolve extracts turnstile token and remote IP", func(t *testing.T) {
		var gotReq serviceplaces.ResolveRequest
		handlerplaces.SetService(&fakePlacesService{
			resolveFn: func(_ context.Context, req serviceplaces.ResolveRequest) (*dto.POI, error) {
				gotReq = req
				return &dto.POI{PlaceID: "g-resolved", Source: "google", Name: "Cafe"}, nil
			},
		})
		t.Cleanup(func() { handlerplaces.SetService(nil) })

		c := app.NewContext(0)
		c.Request.Header.Set("x-forwarded-for", "203.0.113.10, 10.0.0.1")
		c.Request.SetBodyString(`{"maps_share_url":"https://maps.app.goo.gl/abc","cf-turnstile-response":"ts-token"}`)
		handlercore.WrapCustomHandler(handlerplaces.Resolve)(context.Background(), c)

		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Equal(t, "ts-token", gotReq.TurnstileToken)
		assert.Equal(t, "https://maps.app.goo.gl/abc", gotReq.MapsShareURL)
		assert.Equal(t, "203.0.113.10", gotReq.RemoteIP)
	})

	t.Run("GET /api/mapkit-token returns token or 503", func(t *testing.T) {
		handlerplaces.SetService(&fakePlacesService{
			mapkitFn: func(_ context.Context) (*dto.MapKitTokenResponse, error) {
				return &dto.MapKitTokenResponse{Token: "es256.jwt.sig"}, nil
			},
		})
		t.Cleanup(func() { handlerplaces.SetService(nil) })

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlerplaces.MapKitToken)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "es256.jwt.sig", body["token"])
	})
}
