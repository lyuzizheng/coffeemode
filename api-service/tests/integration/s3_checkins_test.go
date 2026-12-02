//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"coffeemode-api/dto"
)

func TestS3_CheckInsLikesAndFeed(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	author, err := h.SeedUserSession(ctx, "author@example.com", "Author One", true)
	if err != nil {
		t.Fatalf("SeedUserSession(author): %v", err)
	}
	liker, err := h.SeedUserSession(ctx, "liker@example.com", "Liker Two", true)
	if err != nil {
		t.Fatalf("SeedUserSession(liker): %v", err)
	}

	// Create a cafe first (this also creates 1 initial check-in by author).
	photo1 := h.UploadTestPhoto(t, author.CookieHeader)
	cafeResp, cafeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/cafes",
		author.CookieHeader,
		map[string]any{
			"name": "Ginza Work Cafe",
			"lat":  35.6717,
			"lng":  139.7649,
			"city": "Tokyo",
			"checkin": map[string]any{
				"scores":    map[string]any{"wifi": 80, "outlets": 75, "overall": 82},
				"max_stay":  "3h",
				"note":      "Initial creation checkin",
				"photo_ids": []string{photo1},
			},
		},
		nil,
	)
	RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
	var createdCafe dto.CreateCafeResponse
	DecodeJSON(t, cafeRaw, &createdCafe)

	// 1. POST /api/checkins -> 201 fresh, then 200 deduped on same idempotency_key.
	idemKey := uuid.NewString()
	ciBody := map[string]any{
		"cafe_id":         createdCafe.CafeID,
		"scores":          map[string]any{"wifi": 95, "outlets": 90, "seats": 85},
		"max_stay":        "unlimited",
		"note":            "Blazing fast WiFi",
		"idempotency_key": idemKey,
		"visited_at":      time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339),
	}
	ciResp, ciRaw := h.DoWithCookie(t, http.MethodPost, "/api/checkins", liker.CookieHeader, ciBody, nil)
	RequireStatus(t, ciResp, ciRaw, http.StatusCreated)
	var ciCreated dto.CreateCheckInResponse
	DecodeJSON(t, ciRaw, &ciCreated)
	if ciCreated.CheckinID == "" {
		t.Fatal("POST /api/checkins: empty checkin_id")
	}

	replayResp, replayRaw := h.DoWithCookie(t, http.MethodPost, "/api/checkins", liker.CookieHeader, ciBody, nil)
	RequireStatus(t, replayResp, replayRaw, http.StatusOK)
	var ciReplay dto.CreateCheckInResponse
	DecodeJSON(t, replayRaw, &ciReplay)
	if ciReplay.CheckinID != ciCreated.CheckinID {
		t.Fatalf("idempotency replay: want %s, got %s", ciCreated.CheckinID, ciReplay.CheckinID)
	}

	// Revisit window rejection: same user checks in again within revisitWindowHours with a DIFFERENT idempotency_key -> 409 duplicate_checkin.
	revisitBody := map[string]any{
		"cafe_id":         createdCafe.CafeID,
		"scores":          map[string]any{"wifi": 90},
		"idempotency_key": uuid.NewString(),
	}
	revResp, revRaw := h.DoWithCookie(t, http.MethodPost, "/api/checkins", liker.CookieHeader, revisitBody, nil)
	revErr := RequireErrorEnvelope(t, revResp, revRaw, http.StatusConflict, "duplicate_checkin")
	if details, ok := revErr["details"].(map[string]any); !ok || details["existing_checkin_id"] != ciCreated.CheckinID {
		t.Fatalf("revisit 409: expected details.existing_checkin_id=%s, got %v", ciCreated.CheckinID, revErr)
	}

	// Verify incremental work_stats updated (now 2 check-ins).
	detResp, detRaw := h.DoJSON(t, http.MethodGet, "/api/cafes/"+createdCafe.CafeID, nil, nil)
	RequireStatus(t, detResp, detRaw, http.StatusOK)
	var detail dto.PublicCafeDetail
	DecodeJSON(t, detRaw, &detail)
	if detail.WorkStats.NCheckins != 2 {
		t.Fatalf("expected work_stats.n_checkins=2 after second checkin, got %d", detail.WorkStats.NCheckins)
	}

	// 2. GET /api/checkins/last?cafe_id=<uuid>
	lastResp, lastRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/checkins/last?cafe_id="+createdCafe.CafeID,
		liker.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, lastResp, lastRaw, http.StatusOK)
	var lastOut dto.LastCheckInResponse
	DecodeJSON(t, lastRaw, &lastOut)
	if lastOut.Checkin == nil || lastOut.Checkin.ID != ciCreated.CheckinID {
		t.Fatalf("GET /api/checkins/last: want %s, got %+v", ciCreated.CheckinID, lastOut.Checkin)
	}

	// GET /api/checkins/last edge cases: missing cafe_id (400), invalid cafe_id (400), no prior checkin ({checkin: null}).
	missLastResp, missLastRaw := h.DoWithCookie(t, http.MethodGet, "/api/checkins/last", liker.CookieHeader, nil, nil)
	RequireErrorEnvelope(t, missLastResp, missLastRaw, http.StatusBadRequest, "invalid_request")

	badLastResp, badLastRaw := h.DoWithCookie(t, http.MethodGet, "/api/checkins/last?cafe_id=not-uuid", liker.CookieHeader, nil, nil)
	RequireErrorEnvelope(t, badLastResp, badLastRaw, http.StatusBadRequest, "invalid_request")

	newcomer, err := h.SeedUserSession(ctx, "newcomer@example.com", "Newcomer", true)
	if err != nil {
		t.Fatalf("SeedUserSession(newcomer): %v", err)
	}
	noneLastResp, noneLastRaw := h.DoWithCookie(t, http.MethodGet, "/api/checkins/last?cafe_id="+createdCafe.CafeID, newcomer.CookieHeader, nil, nil)
	RequireStatus(t, noneLastResp, noneLastRaw, http.StatusOK)
	var noneLastOut dto.LastCheckInResponse
	DecodeJSON(t, noneLastRaw, &noneLastOut)
	if noneLastOut.Checkin != nil {
		t.Fatalf("GET /api/checkins/last (no prior): want nil checkin, got %+v", noneLastOut.Checkin)
	}

	// PATCH /api/checkins/:id validation edges: empty body, invalid score, invalid max_stay, note too long.
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{name: "empty_body", body: map[string]any{}},
		{name: "invalid_score", body: map[string]any{"scores": map[string]any{"wifi": 101}}},
		{name: "invalid_max_stay", body: map[string]any{"max_stay": "99h"}},
		{name: "note_too_long", body: map[string]any{"note": strings.Repeat("x", 501)}},
	} {
		badPatchResp, badPatchRaw := h.DoWithCookie(
			t,
			http.MethodPatch,
			"/api/checkins/"+ciCreated.CheckinID,
			liker.CookieHeader,
			tc.body,
			nil,
		)
		RequireErrorEnvelope(t, badPatchResp, badPatchRaw, http.StatusBadRequest, "invalid_request")
	}

	// 3. PATCH /api/checkins/:id -> non-author forbidden/404, author succeeds + stats recompute.
	nonAuthorPatchResp, nonAuthorPatchRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/checkins/"+ciCreated.CheckinID,
		author.CookieHeader,
		map[string]any{"note": "Tampered"},
		nil,
	)
	if nonAuthorPatchResp.StatusCode != http.StatusForbidden && nonAuthorPatchResp.StatusCode != http.StatusNotFound {
		t.Fatalf("non-author PATCH checkin: expected 403 or 404, got %d body=%s", nonAuthorPatchResp.StatusCode, string(nonAuthorPatchRaw))
	}

	patchResp, patchRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/checkins/"+ciCreated.CheckinID,
		liker.CookieHeader,
		map[string]any{
			"note":   "Updated note with power details",
			"scores": map[string]any{"wifi": 60, "outlets": 95},
		},
		nil,
	)
	RequireStatus(t, patchResp, patchRaw, http.StatusOK)
	var patchOut dto.CheckInMutationResponse
	DecodeJSON(t, patchRaw, &patchOut)
	if patchOut.CafeID != createdCafe.CafeID {
		t.Fatalf("PATCH /api/checkins/:id: want cafe_id=%s, got %s", createdCafe.CafeID, patchOut.CafeID)
	}

	// 4. POST /api/checkins/:id/like -> DB trigger self_like_forbidden (403) + toggle like/unlike + likes_count sync.
	selfLikeResp, selfLikeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/checkins/%s/like", ciCreated.CheckinID),
		liker.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, selfLikeResp, selfLikeRaw, http.StatusForbidden)
	selfLikeErr := DecodeMap(t, selfLikeRaw)
	if selfLikeErr["error"] != "self_like_forbidden" {
		t.Fatalf("self-like: want error=self_like_forbidden, got %v", selfLikeErr)
	}

	likeResp, likeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/checkins/%s/like", ciCreated.CheckinID),
		author.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, likeResp, likeRaw, http.StatusOK)
	var likeOut dto.ToggleCheckInLikeResponse
	DecodeJSON(t, likeRaw, &likeOut)
	if !likeOut.Liked || likeOut.LikesCount != 1 {
		t.Fatalf("like toggle on: want liked=true likes_count=1, got %+v", likeOut)
	}

	// Verify DB trigger synced checkins.likes_count = 1.
	var dbLikesCount int
	if err := h.DB.QueryRowContext(ctx, `SELECT likes_count FROM checkins WHERE id = $1`, ciCreated.CheckinID).Scan(&dbLikesCount); err != nil {
		t.Fatalf("query checkins.likes_count: %v", err)
	}
	if dbLikesCount != 1 {
		t.Fatalf("expected DB trigger checkins.likes_count=1, got %d", dbLikesCount)
	}

	// 5. GET /api/cafes/:id/checkins -> newest + helpful modes + cursor pagination.
	newestResp, newestRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		fmt.Sprintf("/api/cafes/%s/checkins?mode=newest", createdCafe.CafeID),
		author.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, newestResp, newestRaw, http.StatusOK)
	var newestPage dto.CheckInFeedPage
	DecodeJSON(t, newestRaw, &newestPage)
	if len(newestPage.Checkins) != 2 {
		t.Fatalf("newest feed: want 2 checkins, got %d", len(newestPage.Checkins))
	}

	helpfulResp, helpfulRaw := h.DoWithCookie(
		t,
		http.MethodGet,
		fmt.Sprintf("/api/cafes/%s/checkins?mode=helpful", createdCafe.CafeID),
		author.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, helpfulResp, helpfulRaw, http.StatusOK)
	var helpfulPage dto.CheckInFeedPage
	DecodeJSON(t, helpfulRaw, &helpfulPage)
	if len(helpfulPage.Checkins) != 2 || helpfulPage.Checkins[0].ID != ciCreated.CheckinID {
		t.Fatalf("helpful feed: expected liked checkin %s first, got %+v", ciCreated.CheckinID, helpfulPage.Checkins)
	}
	if !helpfulPage.Checkins[0].LikedByViewer {
		t.Fatalf("helpful feed: expected liked_by_viewer=true for author")
	}

	// Toggle like off -> likes_count back to 0.
	unlikeResp, unlikeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		fmt.Sprintf("/api/checkins/%s/like", ciCreated.CheckinID),
		author.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, unlikeResp, unlikeRaw, http.StatusOK)
	var unlikeOut dto.ToggleCheckInLikeResponse
	DecodeJSON(t, unlikeRaw, &unlikeOut)
	if unlikeOut.Liked || unlikeOut.LikesCount != 0 {
		t.Fatalf("like toggle off: want liked=false likes_count=0, got %+v", unlikeOut)
	}

	// Verify cursor parameter validation works cleanly when passing a cursor (invalid -> 400).
	badCurResp, badCurRaw := h.DoJSON(
		t,
		http.MethodGet,
		fmt.Sprintf("/api/cafes/%s/checkins?mode=newest&cursor=%s", createdCafe.CafeID, url.QueryEscape("not-a-cursor")),
		nil,
		nil,
	)
	RequireStatus(t, badCurResp, badCurRaw, http.StatusBadRequest)

	// 6. DELETE /api/checkins/:id -> soft-delete + stats recompute back to 1.
	delResp, delRaw := h.DoWithCookie(
		t,
		http.MethodDelete,
		"/api/checkins/"+ciCreated.CheckinID,
		liker.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, delResp, delRaw, http.StatusOK)

	detAfterResp, detAfterRaw := h.DoJSON(t, http.MethodGet, "/api/cafes/"+createdCafe.CafeID, nil, nil)
	RequireStatus(t, detAfterResp, detAfterRaw, http.StatusOK)
	var detailAfter dto.PublicCafeDetail
	DecodeJSON(t, detAfterRaw, &detailAfter)
	if detailAfter.WorkStats.NCheckins != 1 {
		t.Fatalf("expected work_stats.n_checkins=1 after soft-delete, got %d", detailAfter.WorkStats.NCheckins)
	}
}
