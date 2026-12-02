package search

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalsearch "coffeemode-api/dal/search"
	"coffeemode-api/integration/poiservice"
)

type mockSearchRepo struct {
	cafes      []dalsearch.CafeSearchRow
	version    string
	versionErr error
	searchHits atomic.Int32
}

func (m *mockSearchRepo) SearchCafesInDB(_ context.Context, _ dalsearch.CafeSearchParams) ([]dalsearch.CafeSearchRow, error) {
	m.searchHits.Add(1)
	return m.cafes, nil
}

func (m *mockSearchRepo) CafesDataVersion(_ context.Context) (string, error) {
	return m.version, m.versionErr
}

type mockPOIClient struct {
	poiservice.Client
	storedResp *poiservice.POISearchResponse
	storedErr  error
	liveResp   *poiservice.AutocompleteResponse
	liveErr    error
}

func (m *mockPOIClient) SearchPOIs(_ context.Context, _ poiservice.SearchParams) (*poiservice.POISearchResponse, error) {
	return m.storedResp, m.storedErr
}

func (m *mockPOIClient) AutocompletePOIs(_ context.Context, _ poiservice.AutocompleteParams) (*poiservice.AutocompleteResponse, error) {
	return m.liveResp, m.liveErr
}

func TestValidateQueryOrder(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		params  map[string]string
		wantMsg string
	}{
		{name: "control char in q", params: map[string]string{"q": "abc\x00"}, wantMsg: "q must not contain control characters"},
		{name: "bad lat", params: map[string]string{"lat": "abc", "lng": "103"}, wantMsg: "lat must be a number within [-90, 90]"},
		{name: "out of range lng", params: map[string]string{"lat": "1.3", "lng": "200"}, wantMsg: "lng must be a number within [-180, 180]"},
		{name: "lone lat", params: map[string]string{"lat": "1.3"}, wantMsg: "lat and lng must be provided together"},
		{name: "non-int limit", params: map[string]string{"limit": "1.5"}, wantMsg: "limit must be a positive integer"},
		{name: "unknown city", params: map[string]string{"city": "atlantis"}, wantMsg: "unknown city"},
		{name: "valid query", params: map[string]string{"q": "nylon", "city": "singapore", "limit": "5"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed := ParseQuery(func(k string) string { return tc.params[k] })
			_, err := ValidateQuery(parsed)
			if tc.wantMsg != "" {
				apiErr := errs.APIErrorOf(err)
				require.NotNil(t, apiErr)
				assert.Equal(t, string(errs.CodeInvalidRequest), apiErr.Code)
				assert.Equal(t, tc.wantMsg, apiErr.Message)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestExecuteDedupeAndDegradation(t *testing.T) {
	t.Parallel()
	gpid := "g-dup"
	repo := &mockSearchRepo{
		version: "1:100",
		cafes: []dalsearch.CafeSearchRow{
			{
				ID:            "cafe-1",
				Name:          "Nylon Coffee",
				Lat:           1.3521,
				Lng:           103.8198,
				GooglePlaceID: &gpid,
				Visibility:    "public",
			},
		},
	}
	poi := &mockPOIClient{
		storedResp: &poiservice.POISearchResponse{
			Results: []poiservice.POISearchHit{
				{POI: poiservice.POI{PlaceID: "g-dup", Source: "google", Name: "Nylon Coffee Duplicate", Lat: 1.28, Lng: 103.84}},
				{POI: poiservice.POI{PlaceID: "g-new", Source: "google", Name: "Nylon Roasters", Lat: 1.29, Lng: 103.85}},
			},
		},
		liveErr: errors.New("upstream 502"),
	}

	svc := NewService(repo, poi)
	res, err := svc.Execute(context.Background(), Filters{
		Q:           "nylon",
		City:        "singapore",
		IncludeLive: true,
	}, time.Now().UTC(), CacheStateMiss)
	require.NoError(t, err)

	assert.Equal(t, SearchModeLive, res.SearchMode)
	assert.Contains(t, res.Response.Warnings, "live_poi_unavailable")
	// Own cafe wins over g-dup; g-new survives.
	require.Len(t, res.Response.Results, 2)
	assert.Equal(t, "cafe-1", res.Response.Results[0].ID)
	assert.Equal(t, "coffeemode", res.Response.Results[0].Source)
	assert.Equal(t, "g-new", res.Response.Results[1].ID)
}

func TestExecuteCachedInvalidationAndOpenNowBucket(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 10, 0, 15, 0, time.UTC)
	repo := &mockSearchRepo{
		version: "1:100",
		cafes: []dalsearch.CafeSearchRow{
			{ID: "cafe-1", Name: "Nylon", Lat: 1.35, Lng: 103.82, Visibility: "public"},
		},
	}
	svc := NewService(repo, nil).(*serviceImpl)
	svc.nowFn = func() time.Time { return now }

	// 1st call: miss
	r1, err := svc.ExecuteCached(context.Background(), Filters{Q: "nylon", City: "singapore"})
	require.NoError(t, err)
	assert.Equal(t, CacheStateMiss, r1.CacheState)
	assert.Equal(t, int32(1), repo.searchHits.Load())

	// 2nd call same version: hit
	r2, err := svc.ExecuteCached(context.Background(), Filters{Q: "nylon", City: "singapore"})
	require.NoError(t, err)
	assert.Equal(t, CacheStateHit, r2.CacheState)
	assert.Equal(t, int32(1), repo.searchHits.Load())

	// Version bump invalidates immediately
	repo.version = "2:200"
	r3, err := svc.ExecuteCached(context.Background(), Filters{Q: "nylon", City: "singapore"})
	require.NoError(t, err)
	assert.Equal(t, CacheStateMiss, r3.CacheState)
	assert.Equal(t, int32(2), repo.searchHits.Load())

	// open_now keys differ across UTC minute boundaries
	k1 := CacheKey(Filters{City: "singapore", OpenNow: true}, now)
	k2 := CacheKey(Filters{City: "singapore", OpenNow: true}, now.Add(time.Minute))
	assert.NotEqual(t, k1, k2)
}

func TestGoodFirstRankingBoost(t *testing.T) {
	t.Parallel()
	repo := &mockSearchRepo{
		version: "2:100",
		cafes: []dalsearch.CafeSearchRow{
			{ID: "cafe-plain", Name: "Nylon Plain", Lat: 1.3521, Lng: 103.8198, Visibility: "public"},
			{
				ID:         "cafe-great",
				Name:       "Nylon Great",
				Lat:        1.36,
				Lng:        103.83,
				Visibility: "public",
				WorkStats:  []byte(`{"experience_score":90,"composite_score":88}`),
			},
		},
	}
	svc := NewService(repo, nil)
	res, err := svc.Execute(context.Background(), Filters{
		Q:       "nylon",
		City:    "singapore",
		Ranking: "good_first",
	}, time.Now().UTC(), CacheStateBypass)
	require.NoError(t, err)
	require.Len(t, res.Response.Results, 2)
	assert.Equal(t, "cafe-great", res.Response.Results[0].ID)
}
