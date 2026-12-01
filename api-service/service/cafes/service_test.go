package cafes

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	serviceplaces "coffeemode-api/service/places"
	servicestats "coffeemode-api/service/stats"
)

const (
	testUserID  = "11111111-1111-4111-8111-111111111111"
	testOtherID = "22222222-2222-4222-8222-222222222222"
	testCafeID  = "33333333-3333-4333-8333-333333333333"
	testPhotoID = "44444444-4444-4444-8444-444444444444"
	testCkID    = "55555555-5555-4555-8555-555555555555"
)

func strPtr(s string) *string { return &s }

func validCreateBody() map[string]any {
	return map[string]any{
		"name":            "Nylon Coffee",
		"lat":             1.2764,
		"lng":             103.8400,
		"address":         "4 Everton Park",
		"city":            "singapore",
		"price_range":     float64(2),
		"google_place_id": "ChIJ-nylon",
		"opening_hours": map[string]any{
			"mon": map[string]any{"open": "08:30", "close": "17:00"},
		},
		"checkin": map[string]any{
			"scores":    map[string]any{"wifi": float64(85), "overall": float64(90)},
			"max_stay":  "2h",
			"note":      "Great espresso and steady wifi",
			"photo_ids": []any{testPhotoID},
		},
	}
}

func TestParseCreateCafeBody(t *testing.T) {
	t.Parallel()

	t.Run("valid full payload", func(t *testing.T) {
		t.Parallel()
		in, err := ParseCreateCafeBody(validCreateBody())
		require.NoError(t, err)
		assert.Equal(t, "Nylon Coffee", in.Name)
		assert.InDelta(t, 1.2764, in.Lat, 1e-9)
		assert.Equal(t, "2h", in.Checkin.MaxStay)
		assert.Equal(t, []string{testPhotoID}, in.Checkin.PhotoIDs)
		require.NotNil(t, in.PriceRange)
		assert.Equal(t, 2, *in.PriceRange)
	})

	invalidCases := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{"blank name", func(m map[string]any) { m["name"] = "   " }},
		{"lat out of range", func(m map[string]any) { m["lat"] = float64(95) }},
		{"lng out of range", func(m map[string]any) { m["lng"] = float64(-181) }},
		{"invalid price range", func(m map[string]any) { m["price_range"] = float64(5) }},
		{"non-integer price range", func(m map[string]any) { m["price_range"] = float64(2.5) }},
		{"invalid opening hours", func(m map[string]any) { m["opening_hours"] = map[string]any{"funday": nil} }},
		{"missing checkin", func(m map[string]any) { delete(m, "checkin") }},
		{"missing overall score", func(m map[string]any) { m["checkin"].(map[string]any)["scores"] = map[string]any{"wifi": float64(80)} }},
		{"unknown score dim", func(m map[string]any) {
			m["checkin"].(map[string]any)["scores"] = map[string]any{"overall": float64(80), "noise": float64(50)}
		}},
		{"score > 100", func(m map[string]any) {
			m["checkin"].(map[string]any)["scores"] = map[string]any{"overall": float64(101)}
		}},
		{"invalid max_stay", func(m map[string]any) { m["checkin"].(map[string]any)["max_stay"] = "forever" }},
		{"blank note", func(m map[string]any) { m["checkin"].(map[string]any)["note"] = "  " }},
		{"empty photo_ids", func(m map[string]any) { m["checkin"].(map[string]any)["photo_ids"] = []any{} }},
		{"duplicate photo_ids", func(m map[string]any) { m["checkin"].(map[string]any)["photo_ids"] = []any{testPhotoID, testPhotoID} }},
		{"future visited_at", func(m map[string]any) {
			m["checkin"].(map[string]any)["visited_at"] = time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
		}},
		{"zone-less visited_at", func(m map[string]any) { m["checkin"].(map[string]any)["visited_at"] = "2026-01-01T10:00:00" }},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := validCreateBody()
			tc.mutate(body)
			_, err := ParseCreateCafeBody(body)
			apiErr := errs.APIErrorOf(err)
			require.NotNil(t, apiErr)
			assert.Equal(t, string(errs.CodeInvalidRequest), apiErr.Code)
		})
	}
}

func TestValidateListNearbyParams(t *testing.T) {
	t.Parallel()

	lat, lng, r, lim, err := ValidateListNearbyParams(ListNearbyRequest{
		LatProvided: true, LngProvided: true, Lat: 1.35, Lng: 103.8,
		RadiusProvided: true, RadiusKm: 25,
		LimitProvided: true, LimitRaw: "100",
	})
	require.NoError(t, err)
	assert.InDelta(t, 1.35, lat, 1e-9)
	assert.InDelta(t, 103.8, lng, 1e-9)
	assert.InDelta(t, 10.0, r, 1e-9)
	assert.Equal(t, 50, lim)

	_, _, _, _, err = ValidateListNearbyParams(ListNearbyRequest{LatProvided: false, LngProvided: true, Lng: 103.8})
	require.Error(t, err)
	assert.Equal(t, string(errs.CodeInvalidRequest), errs.APIErrorOf(err).Code)

	_, _, _, _, err = ValidateListNearbyParams(ListNearbyRequest{
		LatProvided: true, LngProvided: true, Lat: 1.35, Lng: 103.8,
		LimitProvided: true, LimitRaw: "0",
	})
	require.Error(t, err)
}

// --- Mocks ---

type noopTx struct{ pgx.Tx }

func (n *noopTx) Commit(_ context.Context) error   { return nil }
func (n *noopTx) Rollback(_ context.Context) error { return nil }

type mockCafesRepo struct {
	nearbyRows       []dalcafes.NearbyCafeRow
	detailRow        *dalcafes.CafeDetailRow
	exists           bool
	location         *dalcafes.CafeLocation
	sitemapRows      []dalcafes.SitemapRow
	externalExisting string
	insertCafeErr    error
	lockDeleteRow    *dalcafes.CafeDeleteLockRow
	otherCheckins    int
	callerCheckins   []dalcafes.CallerCheckinRow
	visibilityRow    *dalcafes.CafeVisibilityRow
	transferredTo    string
	updatedVis       string
}

func (m *mockCafesRepo) BeginTx(_ context.Context) (pgx.Tx, error) { return &noopTx{}, nil }
func (m *mockCafesRepo) WithTx(_ pgx.Tx) dalcafes.Repository       { return m }

func (m *mockCafesRepo) ListCafesNearby(_ context.Context, _ dalcafes.NearbyCafesParams) ([]dalcafes.NearbyCafeRow, error) {
	return m.nearbyRows, nil
}
func (m *mockCafesRepo) GetCafe(_ context.Context, _ string) (*dalcafes.CafeDetailRow, bool, error) {
	return m.detailRow, m.detailRow != nil, nil
}
func (m *mockCafesRepo) CafeExists(_ context.Context, _, _ string) (bool, error) {
	return m.exists, nil
}
func (m *mockCafesRepo) GetCafeLocation(_ context.Context, _, _ string) (*dalcafes.CafeLocation, bool, error) {
	return m.location, m.location != nil, nil
}
func (m *mockCafesRepo) ListCafeSitemapEntries(_ context.Context) ([]dalcafes.SitemapRow, error) {
	return m.sitemapRows, nil
}
func (m *mockCafesRepo) FindByExternalID(_ context.Context, _, _ *string) (string, bool, error) {
	return m.externalExisting, m.externalExisting != "", nil
}
func (m *mockCafesRepo) AcquireAccountWriteLock(_ context.Context, _ string) error { return nil }
func (m *mockCafesRepo) InsertCafe(_ context.Context, _ dalcafes.InsertCafeParams) (string, error) {
	if m.insertCafeErr != nil {
		return "", m.insertCafeErr
	}
	return testCafeID, nil
}
func (m *mockCafesRepo) InsertFirstCheckin(_ context.Context, _ dalcafes.InsertFirstCheckinParams) (string, error) {
	return testCkID, nil
}
func (m *mockCafesRepo) SetCheckinPhotos(_ context.Context, _ string, _ []byte) error { return nil }
func (m *mockCafesRepo) MergeCafeGallery(_ context.Context, _ string, _ []byte) error { return nil }
func (m *mockCafesRepo) AutoResolveNavigations(_ context.Context, _, _ string) error  { return nil }
func (m *mockCafesRepo) LockCafeForDelete(_ context.Context, _ string) (*dalcafes.CafeDeleteLockRow, bool, error) {
	return m.lockDeleteRow, m.lockDeleteRow != nil, nil
}
func (m *mockCafesRepo) CountOtherUsersLiveCheckins(_ context.Context, _, _ string) (int, error) {
	return m.otherCheckins, nil
}
func (m *mockCafesRepo) LockCallerLiveCheckins(_ context.Context, _, _ string) ([]dalcafes.CallerCheckinRow, error) {
	return m.callerCheckins, nil
}
func (m *mockCafesRepo) SoftDeleteCallerCheckins(_ context.Context, _, _ string) error { return nil }
func (m *mockCafesRepo) PurgeCafeGalleryBySourceIDs(_ context.Context, _ string, _ []string) error {
	return nil
}
func (m *mockCafesRepo) TransferCafeOwnership(_ context.Context, _, newOwnerID, _ string) error {
	m.transferredTo = newOwnerID
	return nil
}
func (m *mockCafesRepo) GetCafeVisibilityRow(_ context.Context, _ string) (*dalcafes.CafeVisibilityRow, bool, error) {
	return m.visibilityRow, m.visibilityRow != nil, nil
}
func (m *mockCafesRepo) UpdateCafeVisibility(_ context.Context, _, vis string) error {
	m.updatedVis = vis
	return nil
}

type mockPlacesSvc struct {
	serviceplaces.Service
	verifiedPOI *dto.POI
	verifyErr   error
}

func (m *mockPlacesSvc) VerifyPlaceReference(_ context.Context, _, _ string) (*dto.POI, error) {
	return m.verifiedPOI, m.verifyErr
}

type mockImagesSvc struct {
	serviceimages.Service
	provisionCalled  bool
	attachCalled     bool
	compensateCalled bool
	deletedPhotoIDs  []string
}

func (m *mockImagesSvc) ProvisionPhotos(_ context.Context, userID string, photoIDs []string) (*serviceimages.ProvisionResult, error) {
	m.provisionCalled = true
	photos := make([]serviceimages.ProvisionedPhoto, 0, len(photoIDs))
	for _, id := range photoIDs {
		photos = append(photos, serviceimages.ProvisionedPhoto{
			ID: id, Original: "o/" + id, Card: "c/" + id, Thumbnail: "t/" + id, W: 800, H: 600, By: userID, At: "2026-01-01T00:00:00Z",
		})
	}
	return &serviceimages.ProvisionResult{
		Photos:    photos,
		ConsumeTx: func(context.Context, pgx.Tx) error { return nil },
		Compensate: func(context.Context) {
			m.compensateCalled = true
		},
	}, nil
}

func (m *mockImagesSvc) AttachProvisionedPhotos(_ context.Context, _ string, _ []string, _, _ string) []serviceimages.AttachPhotoResult {
	m.attachCalled = true
	return nil
}

func (m *mockImagesSvc) DeleteUnreferencedPhotos(_ context.Context, photoIDs []string) {
	m.deletedPhotoIDs = append([]string(nil), photoIDs...)
}

type mockStatsSvc struct {
	servicestats.Service
	incrementalCalled bool
	recomputeCalled   bool
}

func (m *mockStatsSvc) IncrementalUpdateWorkStatsTx(_ context.Context, _ pgx.Tx, _, _, _ string, _ float64) error {
	m.incrementalCalled = true
	return nil
}

func (m *mockStatsSvc) RecomputeWorkStatsTx(_ context.Context, _ pgx.Tx, _ string, _ float64) error {
	m.recomputeCalled = true
	return nil
}

func TestCafesService_Create(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("happy path with verified POI and proximity <= 5km", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{}
		places := &mockPlacesSvc{verifiedPOI: &dto.POI{PlaceID: "ChIJ-nylon", Source: "google", Lat: 1.2765, Lng: 103.8401}}
		imgs := &mockImagesSvc{}
		st := &mockStatsSvc{}

		svc := NewService(repo, st, places, imgs)
		input, err := ParseCreateCafeBody(validCreateBody())
		require.NoError(t, err)

		res, err := svc.Create(ctx, testUserID, input)
		require.NoError(t, err)
		assert.Equal(t, testCafeID, res.CafeID)
		assert.Equal(t, testCkID, res.CheckinID)
		assert.Equal(t, "Asia/Singapore", res.TZ)
		assert.True(t, imgs.provisionCalled)
		assert.True(t, imgs.attachCalled)
		assert.False(t, imgs.compensateCalled)
		assert.True(t, st.incrementalCalled)
	})

	t.Run("rejects unverified POI with 400", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{}
		places := &mockPlacesSvc{verifiedPOI: nil}
		imgs := &mockImagesSvc{}
		svc := NewService(repo, &mockStatsSvc{}, places, imgs)

		input, _ := ParseCreateCafeBody(validCreateBody())
		_, err := svc.Create(ctx, testUserID, input)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidRequest), apiErr.Code)
		assert.False(t, imgs.provisionCalled)
	})

	t.Run("rejects POI further than 5km with 400", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{}
		places := &mockPlacesSvc{verifiedPOI: &dto.POI{PlaceID: "ChIJ-nylon", Source: "google", Lat: 35.6762, Lng: 139.6503}}
		imgs := &mockImagesSvc{}
		svc := NewService(repo, &mockStatsSvc{}, places, imgs)

		input, _ := ParseCreateCafeBody(validCreateBody())
		_, err := svc.Create(ctx, testUserID, input)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidRequest), apiErr.Code)
		assert.False(t, imgs.provisionCalled)
	})

	t.Run("returns 409 cafe_exists on dedupe without provisioning", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{externalExisting: testCafeID}
		places := &mockPlacesSvc{verifiedPOI: &dto.POI{PlaceID: "ChIJ-nylon", Source: "google", Lat: 1.2764, Lng: 103.84}}
		imgs := &mockImagesSvc{}
		svc := NewService(repo, &mockStatsSvc{}, places, imgs)

		input, _ := ParseCreateCafeBody(validCreateBody())
		_, err := svc.Create(ctx, testUserID, input)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeCafeExists), apiErr.Code)
		assert.Equal(t, testCafeID, apiErr.Details["cafe_id"])
		assert.False(t, imgs.provisionCalled)
	})

	t.Run("compensates provisioned photos on unique violation race", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{insertCafeErr: dalcafes.ErrUniqueViolation}
		places := &mockPlacesSvc{verifiedPOI: &dto.POI{PlaceID: "ChIJ-nylon", Source: "google", Lat: 1.2764, Lng: 103.84}}
		imgs := &mockImagesSvc{}
		svc := NewService(repo, &mockStatsSvc{}, places, imgs)

		input, _ := ParseCreateCafeBody(validCreateBody())
		_, err := svc.Create(ctx, testUserID, input)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeCafeExists), apiErr.Code)
		assert.True(t, imgs.compensateCalled)
		assert.False(t, imgs.attachCalled)
	})
}

func TestCafesService_DetailVisibilityDeleteRecovery(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("private cafe detail visible only to creator", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{
			detailRow: &dalcafes.CafeDetailRow{
				ID:         testCafeID,
				Name:       "Hidden Gem",
				CreatedBy:  strPtr(testUserID),
				Visibility: "private",
				Source:     "user_confirmed",
				Gallery:    []byte(`[{"id":"p1","original":"o","card":"c","thumbnail":"t","w":100,"h":100,"by":"secret","at":"2026-01-01T00:00:00Z"}]`),
				CreatedAt:  time.Now().UTC(),
				UpdatedAt:  time.Now().UTC(),
			},
		}
		svc := NewService(repo, &mockStatsSvc{}, &mockPlacesSvc{}, &mockImagesSvc{})

		// Non-owner gets 404
		_, err := svc.GetDetail(ctx, testCafeID, testOtherID)
		assert.Equal(t, string(errs.CodeNotFound), errs.APIErrorOf(err).Code)

		// Owner gets 200 with owned_by_viewer=true
		detail, err := svc.GetDetail(ctx, testCafeID, testUserID)
		require.NoError(t, err)
		assert.True(t, detail.OwnedByViewer)
		assert.Len(t, detail.Gallery, 1)
	})

	t.Run("delete requires confirm when other checkins exist then transfers to service account", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{
			exists:        true,
			lockDeleteRow: &dalcafes.CafeDeleteLockRow{ID: testCafeID, CreatedBy: strPtr(testUserID)},
			otherCheckins: 2,
			callerCheckins: []dalcafes.CallerCheckinRow{
				{ID: testCkID, Photos: []byte(`[{"id":"` + testPhotoID + `"}]`)},
			},
		}
		imgs := &mockImagesSvc{}
		st := &mockStatsSvc{}
		svc := NewService(repo, st, &mockPlacesSvc{}, imgs)

		// Without confirm -> 409 cafe_has_other_checkins
		_, err := svc.Delete(ctx, testCafeID, testUserID, false)
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeCafeHasOtherCheckins), apiErr.Code)
		assert.Equal(t, 2, apiErr.Details["n"])

		// With confirm -> transfers to service account + recomputes + cleans photos
		res, err := svc.Delete(ctx, testCafeID, testUserID, true)
		require.NoError(t, err)
		assert.True(t, res.OK)
		assert.Equal(t, 1, res.RemovedCheckins)
		assert.True(t, res.OwnerTransferred)
		assert.False(t, res.Shell)
		assert.Equal(t, DefaultServiceAccountID, repo.transferredTo)
		assert.True(t, st.recomputeCalled)
		assert.Equal(t, []string{testPhotoID}, imgs.deletedPhotoIDs)
	})

	t.Run("set visibility toggles for owner and rejects non-owner", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{
			exists:        true,
			visibilityRow: &dalcafes.CafeVisibilityRow{ID: testCafeID, CreatedBy: strPtr(testUserID), Visibility: "public"},
		}
		svc := NewService(repo, &mockStatsSvc{}, &mockPlacesSvc{}, &mockImagesSvc{})

		res, err := svc.SetVisibility(ctx, testCafeID, testUserID, "private")
		require.NoError(t, err)
		assert.Equal(t, "private", res.Visibility)
		assert.Equal(t, "private", repo.updatedVis)

		_, err = svc.SetVisibility(ctx, testCafeID, testOtherID, "private")
		assert.Equal(t, string(errs.CodeForbidden), errs.APIErrorOf(err).Code)
	})

	t.Run("recovery excludes self and returns nearby cafes", func(t *testing.T) {
		t.Parallel()
		repo := &mockCafesRepo{
			location: &dalcafes.CafeLocation{Lat: 1.35, Lng: 103.8},
			nearbyRows: []dalcafes.NearbyCafeRow{
				{ID: testCafeID, Name: "Self"},
				{ID: "66666666-6666-4666-8666-666666666666", Name: "Neighbor 1"},
			},
		}
		svc := NewService(repo, &mockStatsSvc{}, &mockPlacesSvc{}, &mockImagesSvc{})
		res, err := svc.GetRecovery(ctx, testCafeID, "")
		require.NoError(t, err)
		require.Len(t, res.Cafes, 1)
		assert.Equal(t, "Neighbor 1", res.Cafes[0].Name)
	})
}
