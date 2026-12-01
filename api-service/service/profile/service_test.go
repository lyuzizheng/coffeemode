package profile

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalprofile "coffeemode-api/dal/profile"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	servicestats "coffeemode-api/service/stats"
)

const testProfileUserID = "11111111-1111-4111-8111-111111111111"

type fakeTx struct {
	pgx.Tx
	committed bool
	rolled    bool
}

func (f *fakeTx) Commit(_ context.Context) error {
	f.committed = true
	return nil
}

func (f *fakeTx) Rollback(_ context.Context) error {
	f.rolled = true
	return nil
}

func (f *fakeTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

type mockProfileRepo struct {
	tx             *fakeTx
	profile        *dalprofile.ProfileRow
	profileFound   bool
	stats          dalprofile.StatsRow
	lastUpdate     dalprofile.UpdateFields
	cafes          []dalprofile.UserCafeRow
	checkins       []dalprofile.UserCheckInRow
	identity       *dalprofile.IdentityRow
	identityFound  bool
	takenByOther   bool
	takenAny       bool
	lastIdentUpd   dalprofile.UpdateIdentityParams
	scopeRows      []dalprofile.AccountScopeRow
	tombstoneBlobs [][]byte
	transferred    int64
	deleteCalls    []string
}

func (m *mockProfileRepo) BeginTx(_ context.Context) (pgx.Tx, error) { return m.tx, nil }
func (m *mockProfileRepo) WithTx(_ pgx.Tx) dalprofile.Repository     { return m }

func (m *mockProfileRepo) GetProfile(_ context.Context, _ string) (*dalprofile.ProfileRow, bool, error) {
	return m.profile, m.profileFound, nil
}

func (m *mockProfileRepo) GetUserStats(_ context.Context, _ string) (dalprofile.StatsRow, error) {
	return m.stats, nil
}

func (m *mockProfileRepo) UpdateProfile(_ context.Context, _ string, fields dalprofile.UpdateFields) (*dalprofile.ProfileRow, bool, error) {
	m.lastUpdate = fields
	return m.profile, m.profileFound, nil
}

func (m *mockProfileRepo) ListUserCafes(_ context.Context, _, _ string, _ int, _ *dalprofile.Cursor) ([]dalprofile.UserCafeRow, error) {
	return m.cafes, nil
}

func (m *mockProfileRepo) ListUserCheckIns(_ context.Context, _ string, _ int, _ *dalprofile.Cursor) ([]dalprofile.UserCheckInRow, error) {
	return m.checkins, nil
}

func (m *mockProfileRepo) GetExportData(_ context.Context, _ string) (*dalprofile.ExportData, error) {
	return &dalprofile.ExportData{Profile: m.profile}, nil
}

func (m *mockProfileRepo) GetProfileIdentity(_ context.Context, _ string) (*dalprofile.IdentityRow, bool, error) {
	return m.identity, m.identityFound, nil
}

func (m *mockProfileRepo) IsPublicHandleTakenByOther(_ context.Context, _, _ string) (bool, error) {
	return m.takenByOther, nil
}

func (m *mockProfileRepo) IsPublicHandleTaken(_ context.Context, _ string) (bool, error) {
	return m.takenAny, nil
}

func (m *mockProfileRepo) UpdateProfileIdentity(_ context.Context, params dalprofile.UpdateIdentityParams) (*dalprofile.IdentityRow, error) {
	m.lastIdentUpd = params
	return &dalprofile.IdentityRow{
		ID:                    params.UserID,
		DisplayName:           "Alice",
		ShowPublicIdentity:    params.ShowPublicIdentity,
		PublicHandle:          params.PublicHandle,
		IdentityConsentedAt:   params.IdentityConsentedAt,
		PublicHandleChangedAt: params.PublicHandleChangedAt,
	}, nil
}

func (m *mockProfileRepo) AcquireAccountWriteLock(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "lock_account")
	return nil
}

func (m *mockProfileRepo) LockAccountScope(_ context.Context, _ string) ([]dalprofile.AccountScopeRow, error) {
	m.deleteCalls = append(m.deleteCalls, "lock_scope")
	return m.scopeRows, nil
}

func (m *mockProfileRepo) TombstoneUserCheckIns(_ context.Context, _ string) ([][]byte, error) {
	m.deleteCalls = append(m.deleteCalls, "tombstone")
	return m.tombstoneBlobs, nil
}

func (m *mockProfileRepo) PurgeCafeGalleryBySourceIDs(_ context.Context, _ string, _ []string) error {
	m.deleteCalls = append(m.deleteCalls, "purge_gallery")
	return nil
}

func (m *mockProfileRepo) TransferUserCafesToService(_ context.Context, _, _ string) (int64, error) {
	m.deleteCalls = append(m.deleteCalls, "transfer_cafes")
	return m.transferred, nil
}

func (m *mockProfileRepo) DeleteUserCheckInLikes(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "delete_likes")
	return nil
}

func (m *mockProfileRepo) DeleteUserNavigations(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "delete_navs")
	return nil
}

func (m *mockProfileRepo) DeleteUserImageUploadIntents(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "delete_intents")
	return nil
}

func (m *mockProfileRepo) DeleteUserProfile(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "delete_profile")
	return nil
}

func (m *mockProfileRepo) DeleteAuthUser(_ context.Context, _ string) error {
	m.deleteCalls = append(m.deleteCalls, "delete_auth_user")
	return nil
}

type stubStatsSvc struct {
	servicestats.Service
	recomputed []string
}

func (s *stubStatsSvc) RecomputeWorkStatsTx(_ context.Context, _ pgx.Tx, cafeID string, _ float64) error {
	s.recomputed = append(s.recomputed, cafeID)
	return nil
}

type stubImagesSvc struct {
	serviceimages.Service
	deletedPhotoIDs []string
}

func (s *stubImagesSvc) DeleteUnreferencedPhotos(_ context.Context, ids []string) {
	s.deletedPhotoIDs = append(s.deletedPhotoIDs, ids...)
}

func TestParseProfilePatch(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		raw         map[string]any
		wantErrCode errs.ErrorCode
	}{
		{name: "empty patch", raw: map[string]any{}, wantErrCode: errs.CodeEmptyPatch},
		{name: "bad displayName type", raw: map[string]any{"displayName": 123}, wantErrCode: errs.CodeInvalidDisplayName},
		{name: "blank displayName", raw: map[string]any{"displayName": "   "}, wantErrCode: errs.CodeDisplayNameLength},
		{name: "bad onboarded", raw: map[string]any{"onboarded": "yes"}, wantErrCode: errs.CodeInvalidOnboarded},
		{name: "bad location", raw: map[string]any{"lastLocation": map[string]any{"lat": 95.0, "lng": 0.0}}, wantErrCode: errs.CodeInvalidLastLocation},
		{name: "valid patch", raw: map[string]any{"displayName": "Alice", "onboarded": true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseProfilePatch(tc.raw)
			if tc.wantErrCode != "" {
				apiErr := errs.APIErrorOf(err)
				require.NotNil(t, apiErr)
				assert.Equal(t, string(tc.wantErrCode), apiErr.Code)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestUpdateProfileRederivesNonLaunchCity(t *testing.T) {
	t.Parallel()
	repo := &mockProfileRepo{
		profileFound: true,
		profile: &dalprofile.ProfileRow{
			ID:              testProfileUserID,
			DisplayName:     "Alice",
			CurrentCity:     "singapore",
			HasLastLocation: true,
			LastLat:         38.7223,
			LastLng:         -9.1393,
			CreatedAt:       time.Now().UTC(),
		},
	}
	svc := NewService(repo, nil, nil)
	forged := "fake-city"
	name := "Lisbon"
	_, err := svc.UpdateProfile(context.Background(), testProfileUserID, PatchInput{
		CurrentCity:        &forged,
		CurrentCityNameSet: true,
		CurrentCityName:    &name,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.lastUpdate.CurrentCity)
	assert.Equal(t, "rt-europe-lisbon", *repo.lastUpdate.CurrentCity)
	require.NotNil(t, repo.lastUpdate.CurrentCityName)
	assert.Equal(t, "Lisbon", *repo.lastUpdate.CurrentCityName)
}

func TestUpdateIdentityValidationAndCooldown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-24 * time.Hour)
	existingHandle := "alice-1234"

	t.Run("first opt-in auto-generates handle", func(t *testing.T) {
		t.Parallel()
		repo := &mockProfileRepo{
			identityFound: true,
			identity:      &dalprofile.IdentityRow{ID: testProfileUserID, DisplayName: "Alice Café"},
		}
		svc := NewService(repo, nil, nil).(*serviceImpl)
		svc.nowFn = func() time.Time { return now }

		resp, err := svc.UpdateIdentity(context.Background(), testProfileUserID, IdentityInput{ShowPublicIdentity: true})
		require.NoError(t, err)
		assert.True(t, resp.ShowPublicIdentity)
		require.NotNil(t, resp.PublicHandle)
		assert.True(t, ValidatePublicHandle(*resp.PublicHandle))
		assert.NotNil(t, resp.IdentityConsentedAt)
		assert.Nil(t, resp.PublicHandleChangedAt)
	})

	t.Run("invalid handle rejected with 400", func(t *testing.T) {
		t.Parallel()
		repo := &mockProfileRepo{
			identityFound: true,
			identity:      &dalprofile.IdentityRow{ID: testProfileUserID, DisplayName: "Alice"},
		}
		svc := NewService(repo, nil, nil)
		bad := "-bad"
		_, err := svc.UpdateIdentity(context.Background(), testProfileUserID, IdentityInput{
			ShowPublicIdentity: true,
			PublicHandle:       &bad,
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeInvalidHandle), apiErr.Code)
	})

	t.Run("cooldown rejects handle change with 422", func(t *testing.T) {
		t.Parallel()
		repo := &mockProfileRepo{
			identityFound: true,
			identity: &dalprofile.IdentityRow{
				ID:                    testProfileUserID,
				DisplayName:           "Alice",
				PublicHandle:          &existingHandle,
				PublicHandleChangedAt: &recent,
			},
		}
		svc := NewService(repo, nil, nil).(*serviceImpl)
		svc.nowFn = func() time.Time { return now }

		next := "alice_new"
		_, err := svc.UpdateIdentity(context.Background(), testProfileUserID, IdentityInput{
			ShowPublicIdentity: true,
			PublicHandle:       &next,
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeHandleChangeTooSoon), apiErr.Code)
	})

	t.Run("taken handle rejected with 409", func(t *testing.T) {
		t.Parallel()
		repo := &mockProfileRepo{
			identityFound: true,
			takenByOther:  true,
			identity:      &dalprofile.IdentityRow{ID: testProfileUserID, DisplayName: "Alice"},
		}
		svc := NewService(repo, nil, nil)
		next := "taken_handle"
		_, err := svc.UpdateIdentity(context.Background(), testProfileUserID, IdentityInput{
			ShowPublicIdentity: true,
			PublicHandle:       &next,
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, string(errs.CodeHandleTaken), apiErr.Code)
	})

	t.Run("opt-out keeps handle reserved and clears consent", func(t *testing.T) {
		t.Parallel()
		repo := &mockProfileRepo{
			identityFound: true,
			identity: &dalprofile.IdentityRow{
				ID:                  testProfileUserID,
				DisplayName:         "Alice",
				ShowPublicIdentity:  true,
				PublicHandle:        &existingHandle,
				IdentityConsentedAt: &recent,
			},
		}
		svc := NewService(repo, nil, nil)
		resp, err := svc.UpdateIdentity(context.Background(), testProfileUserID, IdentityInput{ShowPublicIdentity: false})
		require.NoError(t, err)
		assert.False(t, resp.ShowPublicIdentity)
		require.NotNil(t, resp.PublicHandle)
		assert.Equal(t, existingHandle, *resp.PublicHandle)
		assert.Nil(t, resp.IdentityConsentedAt)
	})
}

func TestDeleteAccountOrderAndCleanup(t *testing.T) {
	t.Parallel()
	tx := &fakeTx{}
	ciID := "44444444-4444-4444-8444-444444444444"
	cafeID := "22222222-2222-4222-8222-222222222222"
	repo := &mockProfileRepo{
		tx: tx,
		scopeRows: []dalprofile.AccountScopeRow{
			{CafeID: cafeID, CheckinID: &ciID},
		},
		tombstoneBlobs: [][]byte{
			[]byte(`[{"id":"photo-1","original":"a","card":"b","thumbnail":"c","w":10,"h":10,"at":"2026-01-01T00:00:00Z"}]`),
		},
		transferred: 1,
	}
	statsSvc := &stubStatsSvc{}
	imgSvc := &stubImagesSvc{}
	svc := NewService(repo, statsSvc, imgSvc)

	resp, err := svc.DeleteAccount(context.Background(), testProfileUserID)
	require.NoError(t, err)
	assert.True(t, resp.OK)
	assert.Equal(t, 1, resp.CheckinsRemoved)
	assert.Equal(t, 1, resp.CafesTransferred)
	assert.True(t, tx.committed)
	assert.Equal(t, []string{cafeID}, statsSvc.recomputed)
	assert.Equal(t, []string{"photo-1"}, imgSvc.deletedPhotoIDs)
	assert.Equal(t, []string{
		"lock_account", "lock_scope", "tombstone", "purge_gallery",
		"transfer_cafes", "delete_likes", "delete_navs", "delete_intents",
		"delete_profile", "delete_auth_user",
	}, repo.deleteCalls)
}

func TestListCafesPagination(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	repo := &mockProfileRepo{
		cafes: []dalprofile.UserCafeRow{
			{ID: "22222222-2222-4222-8222-222222222222", Name: "Cafe A", City: "singapore", LastVisitedAt: now, CursorVisitedAt: "2026-05-01T10:00:00.000000Z", Visibility: "public"},
			{ID: "33333333-3333-4333-8333-333333333333", Name: "Cafe B", City: "singapore", LastVisitedAt: now, CursorVisitedAt: "2026-05-01T09:00:00.000000Z", Visibility: "public"},
		},
	}
	svc := NewService(repo, nil, nil)
	page, err := svc.ListCafes(context.Background(), testProfileUserID, 1, "")
	require.NoError(t, err)
	assert.Len(t, page.Items, 1)
	require.NotNil(t, page.NextCursor)
	assert.Equal(t, "2026-05-01T10:00:00.000000Z_22222222-2222-4222-8222-222222222222", *page.NextCursor)

	_, err = svc.ListCafes(context.Background(), testProfileUserID, 1, "bad-cursor")
	apiErr := errs.APIErrorOf(err)
	require.NotNil(t, apiErr)
	assert.Equal(t, string(errs.CodeInvalidCursor), apiErr.Code)
}

var _ dto.UserProfile
