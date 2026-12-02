package checkins

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	dalcheckins "coffeemode-api/dal/checkins"
	"coffeemode-api/dto"
	serviceimages "coffeemode-api/service/images"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
)

const (
	testUserID     = "11111111-1111-4111-8111-111111111111"
	testOtherUser  = "22222222-2222-4222-8222-222222222222"
	testCafeID     = "33333333-3333-4333-8333-333333333333"
	testCheckinID  = "44444444-4444-4444-8444-444444444444"
	testIdempKey   = "55555555-5555-4555-8555-555555555555"
	testPhotoID1   = "66666666-6666-4666-8666-666666666666"
	testPhotoID2   = "77777777-7777-4777-8777-777777777777"
	testRunID      = "88888888-8888-4888-8888-888888888888"
	testExistingID = "99999999-9999-4999-8999-999999999999"
)

// --- Fakes ---

type fakeTx struct {
	committed  bool
	rolledBack bool
	commitErr  error
}

func (f *fakeTx) Begin(context.Context) (pgx.Tx, error) { return f, nil }
func (f *fakeTx) Commit(context.Context) error          { f.committed = true; return f.commitErr }
func (f *fakeTx) Rollback(context.Context) error        { f.rolledBack = true; return nil }
func (f *fakeTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, nil
}
func (f *fakeTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (f *fakeTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (f *fakeTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, nil
}
func (f *fakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (f *fakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, nil }
func (f *fakeTx) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (f *fakeTx) Conn() *pgx.Conn                                         { return nil }

type fakeCheckinsRepo struct {
	tx *fakeTx

	cafeExists bool

	idempID      string
	idempFound   bool
	idempTxID    string
	idempTxFound bool
	inTx         bool

	recentID    string
	recentFound bool

	insertID       string
	insertOK       bool
	insertErr      error
	setPhotosCalls int
	mergeCalls     int
	autoResolve    int

	lastRow   *dalcheckins.LastCheckInRow
	lastFound bool

	lockedCafeID  string
	lockedRow     *dalcheckins.LockedCheckInRow
	lockedFound   bool
	updateCalls   int
	removeGalCnt  int
	softDelCalls  int
	purgeGalCalls int

	toggleRow   *dalcheckins.ToggleLikeRow
	toggleErr   error
	likesCount  int
	newestRows  []dalcheckins.FeedRow
	helpfulRes  *dalcheckins.HelpfulFeedResult
	helpfulErr  error
	lastPageLim int
}

func (r *fakeCheckinsRepo) BeginTx(context.Context) (pgx.Tx, error) {
	if r.tx == nil {
		r.tx = &fakeTx{}
	}
	return r.tx, nil
}

func (r *fakeCheckinsRepo) WithTx(pgx.Tx) dalcheckins.Repository {
	r.inTx = true
	return r
}

func (r *fakeCheckinsRepo) AcquireAccountWriteLock(context.Context, string) error { return nil }
func (r *fakeCheckinsRepo) AcquireCreateCheckInLock(context.Context, string, string) error {
	return nil
}
func (r *fakeCheckinsRepo) CafeExists(context.Context, string, string) (bool, error) {
	return r.cafeExists, nil
}
func (r *fakeCheckinsRepo) SelectIdempotentCheckIn(context.Context, string, string) (string, bool, error) {
	if r.inTx && r.idempTxFound {
		return r.idempTxID, true, nil
	}
	return r.idempID, r.idempFound, nil
}
func (r *fakeCheckinsRepo) SelectRecentCheckIn(context.Context, string, string, int) (string, bool, error) {
	return r.recentID, r.recentFound, nil
}
func (r *fakeCheckinsRepo) InsertRegularCheckIn(context.Context, dalcheckins.InsertRegularCheckInParams) (string, bool, error) {
	if r.insertErr != nil {
		return "", false, r.insertErr
	}
	return r.insertID, r.insertOK, nil
}
func (r *fakeCheckinsRepo) SetCheckinPhotos(context.Context, string, []byte) error {
	r.setPhotosCalls++
	return nil
}
func (r *fakeCheckinsRepo) MergeCafeGallery(context.Context, string, []byte) error {
	r.mergeCalls++
	return nil
}
func (r *fakeCheckinsRepo) AutoResolveNavigations(context.Context, string, string) error {
	r.autoResolve++
	return nil
}
func (r *fakeCheckinsRepo) GetLastCheckInForCafe(context.Context, string, string) (*dalcheckins.LastCheckInRow, bool, error) {
	return r.lastRow, r.lastFound, nil
}
func (r *fakeCheckinsRepo) GetCheckInCafeID(context.Context, string) (string, bool, error) {
	if r.lockedCafeID == "" {
		return "", false, nil
	}
	return r.lockedCafeID, true, nil
}
func (r *fakeCheckinsRepo) LockCafeForUpdate(context.Context, string) error { return nil }
func (r *fakeCheckinsRepo) LockCheckInForUpdate(context.Context, string) (*dalcheckins.LockedCheckInRow, bool, error) {
	return r.lockedRow, r.lockedFound, nil
}
func (r *fakeCheckinsRepo) UpdateCheckInFields(context.Context, string, dalcheckins.UpdateCheckInFieldsParams) error {
	r.updateCalls++
	return nil
}
func (r *fakeCheckinsRepo) RemoveGalleryPhotos(context.Context, string, string, []string) error {
	r.removeGalCnt++
	return nil
}
func (r *fakeCheckinsRepo) SoftDeleteCheckIn(context.Context, string) error {
	r.softDelCalls++
	return nil
}
func (r *fakeCheckinsRepo) PurgeCafeGalleryBySourceIDs(context.Context, string, []string) error {
	r.purgeGalCalls++
	return nil
}
func (r *fakeCheckinsRepo) ToggleCheckInLike(context.Context, string, string) (*dalcheckins.ToggleLikeRow, error) {
	if r.toggleErr != nil {
		return nil, r.toggleErr
	}
	return r.toggleRow, nil
}
func (r *fakeCheckinsRepo) GetCheckInLikesCount(context.Context, string) (int, error) {
	return r.likesCount, nil
}
func (r *fakeCheckinsRepo) QueryNewestFeedPage(
	_ context.Context, _, _ string, _ *dalcheckins.FeedCursor, pageSize int,
) ([]dalcheckins.FeedRow, error) {
	r.lastPageLim = pageSize
	return r.newestRows, nil
}
func (r *fakeCheckinsRepo) QueryHelpfulFeedPage(
	_ context.Context, _, _ string, _ *dalcheckins.FeedCursor, pageSize int,
) (*dalcheckins.HelpfulFeedResult, error) {
	r.lastPageLim = pageSize
	if r.helpfulErr != nil {
		return nil, r.helpfulErr
	}
	return r.helpfulRes, nil
}

type fakeStatsSvc struct {
	servicestats.Service
	incrementalCalls int
	recomputeCalls   int
}

func (s *fakeStatsSvc) IncrementalUpdateWorkStatsTx(context.Context, pgx.Tx, string, string, string, float64) error {
	s.incrementalCalls++
	return nil
}
func (s *fakeStatsSvc) RecomputeWorkStatsTx(context.Context, pgx.Tx, string, float64) error {
	s.recomputeCalls++
	return nil
}

type fakeImagesSvc struct {
	serviceimages.Service
	provisionCalls  int
	consumeCalls    int
	compensateCalls int
	attachCalls     int
	deletedPhotos   []string
	provisionErr    error
}

func (s *fakeImagesSvc) ProvisionPhotos(_ context.Context, userID string, photoIDs []string) (*serviceimages.ProvisionResult, error) {
	s.provisionCalls++
	if s.provisionErr != nil {
		return nil, s.provisionErr
	}
	photos := make([]serviceimages.ProvisionedPhoto, 0, len(photoIDs))
	for _, id := range photoIDs {
		photos = append(photos, serviceimages.ProvisionedPhoto{
			ID:        id,
			Original:  "orig/" + id,
			Card:      "card/" + id,
			Thumbnail: "thumb/" + id,
			W:         800,
			H:         600,
			By:        userID,
			At:        time.Now().UTC().Format(time.RFC3339Nano),
		})
	}
	return &serviceimages.ProvisionResult{
		Photos: photos,
		ConsumeTx: func(context.Context, pgx.Tx) error {
			s.consumeCalls++
			return nil
		},
		Compensate: func(context.Context) {
			s.compensateCalls++
		},
	}, nil
}

func (s *fakeImagesSvc) AttachProvisionedPhotos(
	_ context.Context, _ string, photoIDs []string, _, _ string,
) []serviceimages.AttachPhotoResult {
	s.attachCalls += len(photoIDs)
	return nil
}

func (s *fakeImagesSvc) DeleteUnreferencedPhotos(_ context.Context, photoIDs []string) {
	s.deletedPhotos = append(s.deletedPhotos, photoIDs...)
}

// --- Validation tests ---

func TestParseCreateCheckInBody(t *testing.T) {
	validBody := func(override map[string]any) map[string]any {
		base := map[string]any{
			"cafe_id": testCafeID,
			"scores":  map[string]any{"wifi": float64(85), "overall": float64(90)},
		}
		for k, v := range override {
			base[k] = v
		}
		return base
	}

	tests := []struct {
		name    string
		body    any
		wantErr string
	}{
		{name: "valid minimal", body: validBody(nil)},
		{
			name: "valid full",
			body: validBody(map[string]any{
				"max_stay":        "3h",
				"note":            "  fast wifi  ",
				"photo_ids":       []any{strings.ToUpper(testPhotoID1)},
				"visited_at":      "2025-05-01T10:00:00Z",
				"idempotency_key": strings.ToUpper(testIdempKey),
			}),
		},
		{name: "non-object body", body: "bad", wantErr: "object body required"},
		{name: "invalid cafe_id", body: validBody(map[string]any{"cafe_id": "not-uuid"}), wantErr: "cafe_id"},
		{name: "missing scores", body: validBody(map[string]any{"scores": nil}), wantErr: "scores with at least one"},
		{name: "empty scores", body: validBody(map[string]any{"scores": map[string]any{}}), wantErr: "at least one dimension"},
		{name: "unknown dim", body: validBody(map[string]any{"scores": map[string]any{"noise": float64(50)}}), wantErr: "not a known dimension"},
		{name: "score out of range", body: validBody(map[string]any{"scores": map[string]any{"wifi": float64(101)}}), wantErr: "between 0 and 100"},
		{name: "invalid max_stay", body: validBody(map[string]any{"max_stay": "9h"}), wantErr: "max_stay must be one of"},
		{name: "note too long", body: validBody(map[string]any{"note": strings.Repeat("a", 501)}), wantErr: "note is too long"},
		{name: "duplicate photo_ids", body: validBody(map[string]any{"photo_ids": []any{testPhotoID1, testPhotoID1}}), wantErr: "duplicates"},
		{name: "future visited_at", body: validBody(map[string]any{"visited_at": time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)}), wantErr: "future"},
		{name: "invalid idempotency_key", body: validBody(map[string]any{"idempotency_key": "abc"}), wantErr: "idempotency_key"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseCreateCheckInBody(tc.body)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, parsed)
		})
	}
}

func TestParseUpdateCheckInBody(t *testing.T) {
	tests := []struct {
		name    string
		body    any
		wantErr string
	}{
		{name: "empty object", body: map[string]any{}, wantErr: "at least one of"},
		{name: "clear max_stay and note with null", body: map[string]any{"max_stay": nil, "note": nil}},
		{name: "null scores rejected", body: map[string]any{"scores": nil}, wantErr: "scores must be an object"},
		{name: "null visited_at rejected", body: map[string]any{"visited_at": nil}, wantErr: "visited_at cannot be null"},
		{
			name: "overlapping photo deltas rejected",
			body: map[string]any{
				"add_photo_ids":    []any{testPhotoID1},
				"remove_photo_ids": []any{strings.ToUpper(testPhotoID1)},
			},
			wantErr: "must not overlap",
		},
		{
			name: "valid photo delta",
			body: map[string]any{
				"add_photo_ids":    []any{testPhotoID1},
				"remove_photo_ids": []any{testPhotoID2},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseUpdateCheckInBody(tc.body)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, parsed)
		})
	}
}

// --- Cursor tests ---

func TestFeedCursorCodec(t *testing.T) {
	ts := "2026-01-15T12:34:56.123456Z"
	likes := 7
	score := 4.25

	newestTok, err := EncodeFeedCursor(FeedCursorPayload{
		V: 1, Mode: dto.CheckInFeedModeNewest, VisitedAt: ts, ID: testCheckinID,
	})
	require.NoError(t, err)
	decodedNewest, err := DecodeFeedCursor(newestTok, dto.CheckInFeedModeNewest)
	require.NoError(t, err)
	assert.Equal(t, 1, decodedNewest.Version)
	assert.Equal(t, testCheckinID, decodedNewest.ID)

	// Mode mismatch fails.
	_, err = DecodeFeedCursor(newestTok, dto.CheckInFeedModeHelpful)
	require.Error(t, err)

	// Helpful v1 round-trip.
	helpfulV1, err := EncodeFeedCursor(FeedCursorPayload{
		V: 1, Mode: dto.CheckInFeedModeHelpful, Likes: &likes, VisitedAt: ts, ID: testCheckinID,
	})
	require.NoError(t, err)
	decodedV1, err := DecodeFeedCursor(helpfulV1, dto.CheckInFeedModeHelpful)
	require.NoError(t, err)
	require.NotNil(t, decodedV1.Likes)
	assert.Equal(t, 7, *decodedV1.Likes)

	// Helpful v2 round-trip.
	helpfulV2, err := EncodeFeedCursor(FeedCursorPayload{
		V: 2, Mode: dto.CheckInFeedModeHelpful, Run: testRunID, Score: &score, VisitedAt: ts, ID: testCheckinID,
	})
	require.NoError(t, err)
	decodedV2, err := DecodeFeedCursor(helpfulV2, dto.CheckInFeedModeHelpful)
	require.NoError(t, err)
	assert.Equal(t, 2, decodedV2.Version)
	assert.Equal(t, testRunID, decodedV2.Run)
	assert.InDelta(t, 4.25, decodedV2.Score, 1e-9)

	// Bad base64 rejected.
	_, err = DecodeFeedCursor("!!!not-base64!!!", dto.CheckInFeedModeNewest)
	require.Error(t, err)
}

// --- Service tests ---

func TestServiceCreate_FreshAndIdempotent(t *testing.T) {
	ctx := context.Background()
	wifi := 80.0
	idemp := testIdempKey

	t.Run("fresh creation with photo merges gallery, resolves navigations, folds stats", func(t *testing.T) {
		repo := &fakeCheckinsRepo{cafeExists: true, insertID: testCheckinID, insertOK: true}
		stats := &fakeStatsSvc{}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, stats, imgs)

		res, err := svc.Create(ctx, testUserID, &CreateCheckInInput{
			CafeID:         testCafeID,
			Scores:         dto.CheckInScores{Wifi: &wifi},
			PhotoIDs:       []string{testPhotoID1},
			IdempotencyKey: &idemp,
		})
		require.NoError(t, err)
		assert.Equal(t, testCheckinID, res.CheckinID)
		assert.False(t, res.Deduped)
		assert.Equal(t, 1, imgs.provisionCalls)
		assert.Equal(t, 1, imgs.consumeCalls)
		assert.Equal(t, 1, imgs.attachCalls)
		assert.Equal(t, 1, repo.setPhotosCalls)
		assert.Equal(t, 1, repo.mergeCalls)
		assert.Equal(t, 1, repo.autoResolve)
		assert.Equal(t, 1, stats.incrementalCalls)
		assert.True(t, repo.tx.committed)
	})

	t.Run("fast-path idempotent replay skips provisioning", func(t *testing.T) {
		repo := &fakeCheckinsRepo{cafeExists: true, idempID: testCheckinID, idempFound: true}
		stats := &fakeStatsSvc{}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, stats, imgs)

		res, err := svc.Create(ctx, testUserID, &CreateCheckInInput{
			CafeID:         testCafeID,
			Scores:         dto.CheckInScores{Wifi: &wifi},
			PhotoIDs:       []string{testPhotoID1},
			IdempotencyKey: &idemp,
		})
		require.NoError(t, err)
		assert.Equal(t, testCheckinID, res.CheckinID)
		assert.True(t, res.Deduped)
		assert.Zero(t, imgs.provisionCalls)
		assert.Zero(t, stats.incrementalCalls)
	})

	t.Run("revisit window duplicate returns 409 with existing_checkin_id and compensates photos", func(t *testing.T) {
		repo := &fakeCheckinsRepo{cafeExists: true, recentID: testExistingID, recentFound: true}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, &fakeStatsSvc{}, imgs)

		_, err := svc.Create(ctx, testUserID, &CreateCheckInInput{
			CafeID:   testCafeID,
			Scores:   dto.CheckInScores{Wifi: &wifi},
			PhotoIDs: []string{testPhotoID1},
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusConflict, apiErr.HTTPStatus)
		assert.Equal(t, string(errs.CodeDuplicateCheckin), apiErr.Code)
		assert.Equal(t, testExistingID, apiErr.Details["existing_checkin_id"])
		assert.Equal(t, 1, imgs.compensateCalls)
	})

	t.Run("missing cafe returns 404 before provisioning", func(t *testing.T) {
		repo := &fakeCheckinsRepo{cafeExists: false}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, &fakeStatsSvc{}, imgs)

		_, err := svc.Create(ctx, testUserID, &CreateCheckInInput{
			CafeID:   testCafeID,
			Scores:   dto.CheckInScores{Wifi: &wifi},
			PhotoIDs: []string{testPhotoID1},
		})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.HTTPStatus)
		assert.Zero(t, imgs.provisionCalls)
	})
}

func TestServiceUpdateAndSoftDelete(t *testing.T) {
	ctx := context.Background()
	existingPhotosJSON, _ := util.MarshalToBytes([]dto.StoredImage{
		{ID: testPhotoID1, Original: "o1", Card: "c1", Thumbnail: "t1", By: testUserID},
	})

	t.Run("update rejects non-author with 403", func(t *testing.T) {
		repo := &fakeCheckinsRepo{
			lockedCafeID: testCafeID,
			lockedFound:  true,
			lockedRow:    &dalcheckins.LockedCheckInRow{ID: testCheckinID, CafeID: testCafeID, UserID: testOtherUser},
		}
		svc := NewService(repo, &fakeStatsSvc{}, &fakeImagesSvc{})
		note := "edited"
		_, err := svc.Update(ctx, testUserID, testCheckinID, &UpdateCheckInInput{HasNote: true, Note: &note})
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.HTTPStatus)
	})

	t.Run("update swaps photos, recomputes stats, cleans detached R2 photo", func(t *testing.T) {
		repo := &fakeCheckinsRepo{
			lockedCafeID: testCafeID,
			lockedFound:  true,
			lockedRow: &dalcheckins.LockedCheckInRow{
				ID:     testCheckinID,
				CafeID: testCafeID,
				UserID: testUserID,
				Photos: existingPhotosJSON,
			},
		}
		stats := &fakeStatsSvc{}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, stats, imgs)

		resp, err := svc.Update(ctx, testUserID, testCheckinID, &UpdateCheckInInput{
			AddPhotoIDs:    []string{testPhotoID2},
			RemovePhotoIDs: []string{testPhotoID1},
		})
		require.NoError(t, err)
		assert.Equal(t, testCafeID, resp.CafeID)
		assert.Equal(t, 1, repo.updateCalls)
		assert.Equal(t, 1, repo.mergeCalls)
		assert.Equal(t, 1, repo.removeGalCnt)
		assert.Equal(t, 1, stats.recomputeCalls)
		assert.Equal(t, 1, imgs.attachCalls)
		assert.Equal(t, []string{testPhotoID1}, imgs.deletedPhotos)
	})

	t.Run("soft delete purges gallery, recomputes stats, deletes unreferenced photos", func(t *testing.T) {
		repo := &fakeCheckinsRepo{
			lockedCafeID: testCafeID,
			lockedFound:  true,
			lockedRow: &dalcheckins.LockedCheckInRow{
				ID:     testCheckinID,
				CafeID: testCafeID,
				UserID: testUserID,
				Photos: existingPhotosJSON,
			},
		}
		stats := &fakeStatsSvc{}
		imgs := &fakeImagesSvc{}
		svc := NewService(repo, stats, imgs)

		resp, err := svc.SoftDelete(ctx, testUserID, testCheckinID)
		require.NoError(t, err)
		assert.Equal(t, testCafeID, resp.CafeID)
		assert.Equal(t, 1, repo.softDelCalls)
		assert.Equal(t, 1, repo.purgeGalCalls)
		assert.Equal(t, 1, stats.recomputeCalls)
		assert.Equal(t, []string{testPhotoID1}, imgs.deletedPhotos)
	})
}

func TestServiceToggleLike(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name       string
		toggleRow  *dalcheckins.ToggleLikeRow
		toggleErr  error
		likesCount int
		wantLiked  bool
		wantStatus int
		wantCode   errs.ErrorCode
	}{
		{
			name:       "like added",
			toggleRow:  &dalcheckins.ToggleLikeRow{CheckinCount: 1, InsertedCount: 1},
			likesCount: 4,
			wantLiked:  true,
		},
		{
			name:       "like removed",
			toggleRow:  &dalcheckins.ToggleLikeRow{CheckinCount: 1, DeletedCount: 1},
			likesCount: 3,
			wantLiked:  false,
		},
		{
			name:       "missing checkin returns 404",
			toggleRow:  &dalcheckins.ToggleLikeRow{CheckinCount: 0},
			wantStatus: http.StatusNotFound,
			wantCode:   errs.CodeNotFound,
		},
		{
			name:       "self like via CTE returns 403 self_like_forbidden",
			toggleRow:  &dalcheckins.ToggleLikeRow{CheckinCount: 1, IsAuthor: true, DeletedCount: 0},
			wantStatus: http.StatusForbidden,
			wantCode:   errs.CodeSelfLikeForbidden,
		},
		{
			name:       "self like via DB trigger returns 403 self_like_forbidden",
			toggleErr:  dalcheckins.ErrSelfLike,
			wantStatus: http.StatusForbidden,
			wantCode:   errs.CodeSelfLikeForbidden,
		},
		{
			name:       "legacy self-unlike succeeds",
			toggleRow:  &dalcheckins.ToggleLikeRow{CheckinCount: 1, IsAuthor: true, DeletedCount: 1},
			likesCount: 0,
			wantLiked:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeCheckinsRepo{
				toggleRow:  tc.toggleRow,
				toggleErr:  tc.toggleErr,
				likesCount: tc.likesCount,
			}
			svc := NewService(repo, nil, nil)
			resp, err := svc.ToggleLike(ctx, testUserID, testCheckinID)
			if tc.wantStatus != 0 {
				apiErr := errs.APIErrorOf(err)
				require.NotNil(t, apiErr)
				assert.Equal(t, tc.wantStatus, apiErr.HTTPStatus)
				assert.Equal(t, string(tc.wantCode), apiErr.Code)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantLiked, resp.Liked)
			assert.Equal(t, tc.likesCount, resp.LikesCount)
		})
	}
}

func TestServiceListPublicFeed(t *testing.T) {
	ctx := context.Background()
	handle := "nomad"
	displayName := "Alex"
	score := 9.5
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	t.Run("helpful snapshot expired cursor returns 410 cursor_version_expired", func(t *testing.T) {
		repo := &fakeCheckinsRepo{
			cafeExists: true,
			helpfulErr: dalcheckins.ErrCursorVersionExpired,
		}
		svc := NewService(repo, nil, nil)

		tok, err := EncodeFeedCursor(FeedCursorPayload{
			V: 2, Mode: dto.CheckInFeedModeHelpful, Run: testRunID, Score: &score,
			VisitedAt: now.Format(time.RFC3339Nano), ID: testCheckinID,
		})
		require.NoError(t, err)

		_, err = svc.ListPublicFeed(ctx, testCafeID, dto.CheckInFeedModeHelpful, tok, "")
		apiErr := errs.APIErrorOf(err)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusGone, apiErr.HTTPStatus)
		assert.Equal(t, string(errs.CodeCursorVersionExpired), apiErr.Code)
	})

	t.Run("newest feed projects public author, strips photo by, and emits next_cursor when over-fetched", func(t *testing.T) {
		photosJSON, _ := util.MarshalToBytes([]dto.StoredImage{
			{ID: testPhotoID1, Original: "o1", Card: "c1", Thumbnail: "t1", By: testUserID},
		})
		rows := make([]dalcheckins.FeedRow, 21)
		for i := range rows {
			rows[i] = dalcheckins.FeedRow{
				ID:                testCheckinID,
				Scores:            []byte(`{"wifi":90}`),
				Photos:            photosJSON,
				LikesCount:        2,
				VisitedAt:         now,
				LikedByViewer:     true,
				OwnedByViewer:     true,
				CursorVisitedAt:   "2026-05-01T12:00:00.000000Z",
				AuthorHandle:      &handle,
				AuthorDisplayName: &displayName,
			}
		}
		repo := &fakeCheckinsRepo{cafeExists: true, newestRows: rows}
		svc := NewService(repo, nil, nil)

		page, err := svc.ListPublicFeed(ctx, testCafeID, dto.CheckInFeedModeNewest, "", testUserID)
		require.NoError(t, err)
		assert.Len(t, page.Checkins, 20)
		require.NotNil(t, page.NextCursor)
		assert.True(t, page.Checkins[0].LikedByViewer)
		assert.True(t, page.Checkins[0].OwnedByViewer)
		require.NotNil(t, page.Checkins[0].Author)
		assert.Equal(t, "nomad", page.Checkins[0].Author.Handle)
		assert.Len(t, page.Checkins[0].Photos, 1)

		// Returned cursor must decode cleanly for newest mode.
		decoded, err := DecodeFeedCursor(*page.NextCursor, dto.CheckInFeedModeNewest)
		require.NoError(t, err)
		assert.Equal(t, testCheckinID, decoded.ID)
	})

	t.Run("unexpected error propagates", func(t *testing.T) {
		repo := &fakeCheckinsRepo{cafeExists: true, helpfulErr: errors.New("boom")}
		svc := NewService(repo, nil, nil)
		_, err := svc.ListPublicFeed(ctx, testCafeID, dto.CheckInFeedModeHelpful, "", "")
		require.Error(t, err)
	})
}
