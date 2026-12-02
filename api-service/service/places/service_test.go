package places_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
	"coffeemode-api/service/places"
)

type stubPOIClient struct {
	searchFn       func(ctx context.Context, p poiservice.SearchParams) (*poiservice.POISearchResponse, error)
	autocompleteFn func(ctx context.Context, p poiservice.AutocompleteParams) (*poiservice.AutocompleteResponse, error)
	getPOIFn       func(ctx context.Context, placeID, session string) (*poiservice.POI, error)
	storeExtFn     func(ctx context.Context, pois []poiservice.POI) (*poiservice.StoreExternalResponse, error)
	resolveFn      func(ctx context.Context, url string) (*poiservice.POI, error)
	verifyFn       func(ctx context.Context, source, placeID string) (*poiservice.POI, error)
}

func (s *stubPOIClient) SearchPOIs(ctx context.Context, p poiservice.SearchParams) (*poiservice.POISearchResponse, error) {
	return s.searchFn(ctx, p)
}
func (s *stubPOIClient) AutocompletePOIs(ctx context.Context, p poiservice.AutocompleteParams) (*poiservice.AutocompleteResponse, error) {
	return s.autocompleteFn(ctx, p)
}
func (s *stubPOIClient) GetPOI(ctx context.Context, placeID, session string) (*poiservice.POI, error) {
	return s.getPOIFn(ctx, placeID, session)
}
func (s *stubPOIClient) StoreExternalPOIs(ctx context.Context, pois []poiservice.POI) (*poiservice.StoreExternalResponse, error) {
	return s.storeExtFn(ctx, pois)
}
func (s *stubPOIClient) ResolveMapsURL(ctx context.Context, url string) (*poiservice.POI, error) {
	return s.resolveFn(ctx, url)
}
func (s *stubPOIClient) VerifyPlaceReference(ctx context.Context, source, placeID string) (*poiservice.POI, error) {
	return s.verifyFn(ctx, source, placeID)
}

type stubTurnstile struct {
	res turnstile.Result
}

func (s *stubTurnstile) Verify(_ context.Context, _, _, _ string) turnstile.Result {
	return s.res
}

type stubMapKit struct {
	token string
	err   error
}

func (s *stubMapKit) GetToken(_ context.Context) (string, error) {
	return s.token, s.err
}

func (s *stubMapKit) IsConfigured() bool {
	return s.token != "" && s.err == nil
}

func TestService_SearchValidationAndClamping(t *testing.T) {
	t.Parallel()

	var capturedR float64
	poi := &stubPOIClient{
		searchFn: func(_ context.Context, p poiservice.SearchParams) (*poiservice.POISearchResponse, error) {
			if p.R != nil {
				capturedR = *p.R
			}
			return &poiservice.POISearchResponse{Results: []poiservice.POISearchHit{}}, nil
		},
	}
	svc := places.NewService(poi, nil, nil)

	t.Run("rejects control chars", func(t *testing.T) {
		_, err := svc.Search(context.Background(), places.SearchRequest{Q: "coffee\x00shop"})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.HTTPStatus)
	})

	t.Run("rejects missing q and coords", func(t *testing.T) {
		_, err := svc.Search(context.Background(), places.SearchRequest{})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.HTTPStatus)
	})

	t.Run("rejects out-of-range coords", func(t *testing.T) {
		_, err := svc.Search(context.Background(), places.SearchRequest{
			LatProvided: true, LngProvided: true, Lat: 95, Lng: 103,
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.HTTPStatus)
	})

	t.Run("clamps radius to MaxRadiusKm", func(t *testing.T) {
		_, err := svc.Search(context.Background(), places.SearchRequest{
			Q: "kopi", RProvided: true, R: 99,
		})
		require.NoError(t, err)
		assert.Equal(t, 10.0, capturedR)
	})
}

func TestService_AutocompleteAndDetails(t *testing.T) {
	t.Parallel()

	var capturedSession string
	poi := &stubPOIClient{
		autocompleteFn: func(_ context.Context, _ poiservice.AutocompleteParams) (*poiservice.AutocompleteResponse, error) {
			return &poiservice.AutocompleteResponse{Predictions: []poiservice.PlacePrediction{}}, nil
		},
		getPOIFn: func(_ context.Context, placeID, session string) (*poiservice.POI, error) {
			capturedSession = session
			return &poiservice.POI{PlaceID: placeID, Source: "google", Name: "Test"}, nil
		},
	}
	svc := places.NewService(poi, nil, nil)

	_, err := svc.Autocomplete(context.Background(), places.AutocompleteRequest{
		Q: "kopi", Session: "not-a-uuid",
	})
	require.NotNil(t, errs.APIErrorOf(err))
	assert.Equal(t, http.StatusBadRequest, errs.APIErrorOf(err).HTTPStatus)

	_, err = svc.Autocomplete(context.Background(), places.AutocompleteRequest{
		Q: "kopi", Session: "11111111-1111-1111-1111-111111111111",
	})
	require.NoError(t, err)

	// Details drops malformed session without failing
	res, err := svc.Details(context.Background(), "ChIJ123", "bad-session")
	require.NoError(t, err)
	assert.Equal(t, "ChIJ123", res.PlaceID)
	assert.Empty(t, capturedSession)
}

func TestService_StoreExternalAndResolveAndMapKit(t *testing.T) {
	t.Parallel()

	poi := &stubPOIClient{
		storeExtFn: func(_ context.Context, pois []poiservice.POI) (*poiservice.StoreExternalResponse, error) {
			return &poiservice.StoreExternalResponse{Stored: len(pois)}, nil
		},
		resolveFn: func(_ context.Context, _ string) (*poiservice.POI, error) {
			return &poiservice.POI{PlaceID: "g-1", Source: "google", Name: "Cafe", Lat: 1.35, Lng: 103.8}, nil
		},
	}

	t.Run("store external rejects non-apple or empty", func(t *testing.T) {
		svc := places.NewService(poi, nil, nil)
		_, err := svc.StoreExternal(context.Background(), nil)
		assert.Equal(t, http.StatusBadRequest, errs.APIErrorOf(err).HTTPStatus)

		_, err = svc.StoreExternal(context.Background(), []dto.POI{{PlaceID: "g-1", Source: "google"}})
		assert.Equal(t, http.StatusBadRequest, errs.APIErrorOf(err).HTTPStatus)

		res, err := svc.StoreExternal(context.Background(), []dto.POI{{PlaceID: "a-1", Source: "apple"}})
		require.NoError(t, err)
		assert.Equal(t, 1, res.Stored)
	})

	t.Run("resolve checks turnstile before URL validation", func(t *testing.T) {
		svc := places.NewService(poi, &stubTurnstile{res: turnstile.Result{
			OK: false, Code: turnstile.CodeRejected, Message: "bot verification failed, please retry",
		}}, nil)
		_, err := svc.Resolve(context.Background(), places.ResolveRequest{MapsShareURL: "http://evil.com"})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.HTTPStatus)
		assert.Equal(t, string(errs.CodeBotVerificationFailed), apiErr.Code)
	})

	t.Run("resolve rejects non-maps URL and accepts maps URL", func(t *testing.T) {
		svc := places.NewService(poi, &stubTurnstile{res: turnstile.Result{OK: true}}, nil)
		_, err := svc.Resolve(context.Background(), places.ResolveRequest{MapsShareURL: "https://evil.com/maps"})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidMapsURL), apiErr.Code)

		got, err := svc.Resolve(context.Background(), places.ResolveRequest{MapsShareURL: "https://maps.app.goo.gl/abc"})
		require.NoError(t, err)
		assert.Equal(t, "g-1", got.PlaceID)
	})

	t.Run("mapkit token maps errors", func(t *testing.T) {
		svcUnconf := places.NewService(poi, nil, &stubMapKit{err: mapkit.ErrNotConfigured})
		_, err := svcUnconf.GetMapKitToken(context.Background())
		assert.Equal(t, string(errs.CodeMapKitNotConfigured), errs.APIErrorOf(err).Code)

		svcOK := places.NewService(poi, nil, &stubMapKit{token: "jwt.tok.sig"})
		resp, err := svcOK.GetMapKitToken(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "jwt.tok.sig", resp.Token)
	})

	t.Run("check place proximity", func(t *testing.T) {
		ok, dist := places.CheckPlaceProximity(1.35, 103.8, &dto.POI{Lat: 1.351, Lng: 103.8}, 5.0)
		assert.True(t, ok)
		assert.Less(t, dist, 1.0)

		okFar, _ := places.CheckPlaceProximity(1.35, 103.8, &dto.POI{Lat: 2.35, Lng: 103.8}, 5.0)
		assert.False(t, okFar)
	})
}
