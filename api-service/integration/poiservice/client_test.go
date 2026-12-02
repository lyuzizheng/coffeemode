package poiservice_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/integration/poiservice"
)

func TestClient_SearchAutocompleteDetailsExternalResolve(t *testing.T) {
	t.Parallel()

	var gotReqID, gotToken, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReqID = r.Header.Get("x-request-id")
		gotToken = r.Header.Get("x-poi-service-token")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/poi/search":
			_ = json.NewEncoder(w).Encode(poiservice.POISearchResponse{
				Results: []poiservice.POISearchHit{
					{POI: poiservice.POI{PlaceID: "g-1", Source: "google", Name: "Kopi", Lat: 1.3, Lng: 103.8}},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/poi/autocomplete":
			_ = json.NewEncoder(w).Encode(poiservice.AutocompleteResponse{
				Predictions: []poiservice.PlacePrediction{
					{PlaceID: "g-1", Source: "google", Name: "Kopi"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/poi/apple:123":
			_ = json.NewEncoder(w).Encode(poiservice.POI{
				PlaceID: "apple:123", Source: "apple", Name: "Apple Cafe", Lat: 1.3, Lng: 103.8,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/poi/external":
			_ = json.NewEncoder(w).Encode(poiservice.StoreExternalResponse{Stored: 1})
		case r.Method == http.MethodPost && r.URL.Path == "/poi/resolve":
			_ = json.NewEncoder(w).Encode(poiservice.POI{
				PlaceID: "g-resolved", Source: "google", Name: "Resolved Cafe", Lat: 1.3, Lng: 103.8,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := poiservice.NewClient(srv.URL, "secret-token", srv.Client())
	ctx := meta.WithRequestID(context.Background(), "req-123")

	lat, lng, r := 1.35, 103.8, 5.0
	searchRes, err := client.SearchPOIs(ctx, poiservice.SearchParams{Q: "kopi", Lat: &lat, Lng: &lng, R: &r})
	require.NoError(t, err)
	assert.Len(t, searchRes.Results, 1)
	assert.Equal(t, "req-123", gotReqID)
	assert.Equal(t, "secret-token", gotToken)
	assert.Equal(t, "/poi/search", gotPath)
	assert.Contains(t, gotQuery, "q=kopi")

	autoRes, err := client.AutocompletePOIs(ctx, poiservice.AutocompleteParams{
		Q: "kopi", Session: "11111111-1111-1111-1111-111111111111", Lat: &lat, Lng: &lng, R: &r,
	})
	require.NoError(t, err)
	assert.Len(t, autoRes.Predictions, 1)
	assert.Contains(t, gotQuery, "session=11111111-1111-1111-1111-111111111111")

	poi, err := client.GetPOI(ctx, "apple:123", "11111111-1111-1111-1111-111111111111")
	require.NoError(t, err)
	assert.Equal(t, "apple:123", poi.PlaceID)

	extRes, err := client.StoreExternalPOIs(ctx, []poiservice.POI{{PlaceID: "apple:123", Source: "apple", Name: "Apple Cafe"}})
	require.NoError(t, err)
	assert.Equal(t, 1, extRes.Stored)

	resolved, err := client.ResolveMapsURL(ctx, "https://maps.app.goo.gl/abc")
	require.NoError(t, err)
	assert.Equal(t, "g-resolved", resolved.PlaceID)
}

func TestClient_VerifyPlaceReference(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/poi/g-ok":
			_ = json.NewEncoder(w).Encode(poiservice.POI{PlaceID: "g-ok", Source: "google", Name: "OK"})
		case "/poi/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/poi/err500":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := poiservice.NewClient(srv.URL, "tok", srv.Client())
	ctx := context.Background()

	poi, err := client.VerifyPlaceReference(ctx, "google", "g-ok")
	require.NoError(t, err)
	require.NotNil(t, poi)
	assert.Equal(t, "g-ok", poi.PlaceID)

	// Source mismatch returns (nil, nil)
	poi, err = client.VerifyPlaceReference(ctx, "apple", "g-ok")
	require.NoError(t, err)
	assert.Nil(t, poi)

	// 404 returns (nil, nil)
	poi, err = client.VerifyPlaceReference(ctx, "google", "missing")
	require.NoError(t, err)
	assert.Nil(t, poi)

	// 500 returns *poiservice.Error (502)
	_, err = client.VerifyPlaceReference(ctx, "google", "err500")
	var poiErr *poiservice.Error
	require.True(t, errors.As(err, &poiErr))
	assert.Equal(t, http.StatusBadGateway, poiErr.Status)
}

func TestClient_StatusClampingAndUnconfigured(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		upstreamStatus int
		wantStatus     int
		wantMsg        string
	}{
		{"404 passthrough", http.StatusNotFound, http.StatusNotFound, "POI not found"},
		{"413 passthrough", http.StatusRequestEntityTooLarge, http.StatusRequestEntityTooLarge, "POI request payload too large"},
		{"422 passthrough", http.StatusUnprocessableEntity, http.StatusUnprocessableEntity, "POI could not be resolved"},
		{"429 clamped to 502", http.StatusTooManyRequests, http.StatusBadGateway, "POI service unavailable"},
		{"401 clamped to 502", http.StatusUnauthorized, http.StatusBadGateway, "POI service unavailable"},
		{"500 clamped to 502", http.StatusInternalServerError, http.StatusBadGateway, "POI service unavailable"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.upstreamStatus)
			}))
			defer srv.Close()

			c := poiservice.NewClient(srv.URL, "tok", srv.Client())
			_, err := c.GetPOI(context.Background(), "p1", "")
			var poiErr *poiservice.Error
			require.True(t, errors.As(err, &poiErr))
			assert.Equal(t, tc.wantStatus, poiErr.Status)
			assert.Equal(t, tc.upstreamStatus, poiErr.UpstreamStatus)
			assert.Equal(t, tc.wantMsg, poiErr.Message)
		})
	}

	t.Run("unconfigured returns 503", func(t *testing.T) {
		t.Parallel()
		c := poiservice.NewClient("", "", nil)
		_, err := c.GetPOI(context.Background(), "p1", "")
		var poiErr *poiservice.Error
		require.True(t, errors.As(err, &poiErr))
		assert.Equal(t, http.StatusServiceUnavailable, poiErr.Status)
	})
}
