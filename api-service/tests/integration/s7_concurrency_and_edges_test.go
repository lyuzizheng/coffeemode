//go:build integration

package integration

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"coffeemode-api/dto"
)

func TestS7_ConcurrencySnapshotsAndPhotos(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()

	t.Run("helpful_snapshot_pagination_and_expired_cursor", func(t *testing.T) {
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		owner, err := h.SeedUserSession(ctx, "snap-owner@example.com", "Snap Owner", true)
		if err != nil {
			t.Fatalf("SeedUserSession: %v", err)
		}

		photo := h.UploadTestPhoto(t, owner.CookieHeader)
		cafeResp, cafeRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			owner.CookieHeader,
			map[string]any{
				"name": "Snapshot Pagination Cafe",
				"lat":  35.6700,
				"lng":  139.7600,
				"city": "Tokyo",
				"checkin": map[string]any{
					"scores":    map[string]any{"wifi": 85, "overall": 85},
					"max_stay":  "3h",
					"note":      "Initial checkin",
					"photo_ids": []string{photo},
				},
			},
			nil,
		)
		RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
		var created dto.CreateCafeResponse
		DecodeJSON(t, cafeRaw, &created)

		// Seed 21 additional check-ins (22 total > pageSize 20) with strictly ascending visited_at.
		baseTime := time.Now().UTC().Add(-48 * time.Hour)
		allIDs := make([]string, 0, 22)
		allTimes := make([]time.Time, 0, 22)

		// Set initial checkin visited_at to baseTime so order is deterministic.
		if _, err := h.DB.ExecContext(ctx, `UPDATE checkins SET visited_at = $1 WHERE id = $2`, baseTime, created.CheckinID); err != nil {
			t.Fatalf("update initial checkin visited_at: %v", err)
		}
		allIDs = append(allIDs, created.CheckinID)
		allTimes = append(allTimes, baseTime)

		for i := 1; i < 22; i++ {
			cid := uuid.NewString()
			vt := baseTime.Add(time.Duration(i) * time.Minute)
			if _, err := h.DB.ExecContext(
				ctx,
				`INSERT INTO checkins (id, cafe_id, user_id, scores, note, photos, visited_at)
				 VALUES ($1, $2, $3, '{"wifi":80}'::jsonb, $4, '[]'::jsonb, $5)`,
				cid, created.CafeID, owner.UserID, fmt.Sprintf("Checkin #%d", i), vt,
			); err != nil {
				t.Fatalf("seed checkin %d: %v", i, err)
			}
			allIDs = append(allIDs, cid)
			allTimes = append(allTimes, vt)
		}

		// Seed active helpful_ranking_runs + helpful_ranking_entries where score is reversed
		// (oldest checkin has highest score = 100, newest has lowest score = 79).
		runID := uuid.NewString()
		if _, err := h.DB.ExecContext(
			ctx,
			`INSERT INTO helpful_ranking_runs (id, status, activated_at) VALUES ($1, 'active', now())`,
			runID,
		); err != nil {
			t.Fatalf("insert helpful_ranking_runs: %v", err)
		}
		for i, cid := range allIDs {
			score := float64(100 - i)
			if _, err := h.DB.ExecContext(
				ctx,
				`INSERT INTO helpful_ranking_entries (run_id, cafe_id, checkin_id, score, likes_count, visited_at)
				 VALUES ($1, $2, $3, $4, $5, $6)`,
				runID, created.CafeID, cid, score, 22-i, allTimes[i],
			); err != nil {
				t.Fatalf("insert helpful_ranking_entries %d: %v", i, err)
			}
		}

		// 1. mode=newest pagination: page 1 (20 items + cursor) -> page 2 (2 items + nil cursor).
		nP1Resp, nP1Raw := h.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/cafes/%s/checkins?mode=newest", created.CafeID), nil, nil)
		RequireStatus(t, nP1Resp, nP1Raw, http.StatusOK)
		var nP1 dto.CheckInFeedPage
		DecodeJSON(t, nP1Raw, &nP1)
		if len(nP1.Checkins) != 20 || nP1.NextCursor == nil || *nP1.NextCursor == "" {
			t.Fatalf("newest page 1: want 20 items + next_cursor, got len=%d cursor=%v", len(nP1.Checkins), nP1.NextCursor)
		}
		if nP1.Checkins[0].ID != allIDs[21] {
			t.Fatalf("newest page 1 first item: want newest %s, got %s", allIDs[21], nP1.Checkins[0].ID)
		}

		nP2Resp, nP2Raw := h.DoJSON(
			t,
			http.MethodGet,
			fmt.Sprintf("/api/cafes/%s/checkins?mode=newest&cursor=%s", created.CafeID, url.QueryEscape(*nP1.NextCursor)),
			nil,
			nil,
		)
		RequireStatus(t, nP2Resp, nP2Raw, http.StatusOK)
		var nP2 dto.CheckInFeedPage
		DecodeJSON(t, nP2Raw, &nP2)
		if len(nP2.Checkins) != 2 || nP2.NextCursor != nil {
			t.Fatalf("newest page 2: want 2 items + nil cursor, got len=%d cursor=%v", len(nP2.Checkins), nP2.NextCursor)
		}
		if nP2.Checkins[1].ID != allIDs[0] {
			t.Fatalf("newest page 2 last item: want oldest %s, got %s", allIDs[0], nP2.Checkins[1].ID)
		}

		// 2. mode=helpful snapshot pagination: page 1 (20 items, highest snapshot score first) -> page 2 (2 items).
		hP1Resp, hP1Raw := h.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/cafes/%s/checkins?mode=helpful", created.CafeID), nil, nil)
		RequireStatus(t, hP1Resp, hP1Raw, http.StatusOK)
		var hP1 dto.CheckInFeedPage
		DecodeJSON(t, hP1Raw, &hP1)
		if len(hP1.Checkins) != 20 || hP1.NextCursor == nil || *hP1.NextCursor == "" {
			t.Fatalf("helpful page 1: want 20 items + next_cursor, got len=%d cursor=%v", len(hP1.Checkins), hP1.NextCursor)
		}
		if hP1.Checkins[0].ID != allIDs[0] {
			t.Fatalf("helpful page 1 first item: want highest-scored %s, got %s", allIDs[0], hP1.Checkins[0].ID)
		}

		hP2Resp, hP2Raw := h.DoJSON(
			t,
			http.MethodGet,
			fmt.Sprintf("/api/cafes/%s/checkins?mode=helpful&cursor=%s", created.CafeID, url.QueryEscape(*hP1.NextCursor)),
			nil,
			nil,
		)
		RequireStatus(t, hP2Resp, hP2Raw, http.StatusOK)
		var hP2 dto.CheckInFeedPage
		DecodeJSON(t, hP2Raw, &hP2)
		if len(hP2.Checkins) != 2 || hP2.NextCursor != nil {
			t.Fatalf("helpful page 2: want 2 items + nil cursor, got len=%d cursor=%v", len(hP2.Checkins), hP2.NextCursor)
		}
		if hP2.Checkins[1].ID != allIDs[21] {
			t.Fatalf("helpful page 2 last item: want lowest-scored %s, got %s", allIDs[21], hP2.Checkins[1].ID)
		}

		// 3. Supersede active snapshot run -> old helpful cursor must return 410 cursor_version_expired!
		if _, err := h.DB.ExecContext(ctx, `UPDATE helpful_ranking_runs SET status = 'superseded' WHERE id = $1`, runID); err != nil {
			t.Fatalf("supersede helpful_ranking_runs: %v", err)
		}
		expResp, expRaw := h.DoJSON(
			t,
			http.MethodGet,
			fmt.Sprintf("/api/cafes/%s/checkins?mode=helpful&cursor=%s", created.CafeID, url.QueryEscape(*hP1.NextCursor)),
			nil,
			nil,
		)
		RequireErrorEnvelope(t, expResp, expRaw, http.StatusGone, "cursor_version_expired")
	})

	t.Run("concurrent_work_stats", func(t *testing.T) {
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		owner, err := h.SeedUserSession(ctx, "conc-owner@example.com", "Conc Owner", true)
		if err != nil {
			t.Fatalf("SeedUserSession(owner): %v", err)
		}
		const numWorkers = 6
		workers := make([]*SeededUser, numWorkers)
		for i := range numWorkers {
			u, err := h.SeedUserSession(ctx, fmt.Sprintf("conc-worker-%d@example.com", i), fmt.Sprintf("Worker %d", i), true)
			if err != nil {
				t.Fatalf("SeedUserSession(worker %d): %v", i, err)
			}
			workers[i] = u
		}

		photo := h.UploadTestPhoto(t, owner.CookieHeader)
		cafeResp, cafeRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			owner.CookieHeader,
			map[string]any{
				"name": "Concurrent Stats Cafe",
				"lat":  35.6800,
				"lng":  139.7700,
				"city": "Tokyo",
				"checkin": map[string]any{
					"scores":    map[string]any{"wifi": 70, "overall": 70},
					"max_stay":  "3h",
					"note":      "Seed checkin",
					"photo_ids": []string{photo},
				},
			},
			nil,
		)
		RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
		var created dto.CreateCafeResponse
		DecodeJSON(t, cafeRaw, &created)

		// Launch 6 goroutines concurrently posting check-ins with wifi/overall = 80, 82, 84, 86, 88, 90.
		type workerResult struct {
			status int
			body   string
		}
		results := make([]workerResult, numWorkers)
		startGate := make(chan struct{})
		var wg sync.WaitGroup
		for i := range numWorkers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startGate
				score := 80 + idx*2
				resp, raw := h.DoWithCookie(
					t,
					http.MethodPost,
					"/api/checkins",
					workers[idx].CookieHeader,
					map[string]any{
						"cafe_id": created.CafeID,
						"scores":  map[string]any{"wifi": score, "overall": score},
						"note":    fmt.Sprintf("Concurrent checkin %d", idx),
					},
					nil,
				)
				results[idx] = workerResult{status: resp.StatusCode, body: string(raw)}
			}(i)
		}
		close(startGate)
		wg.Wait()

		for i, res := range results {
			if res.status != http.StatusCreated {
				t.Fatalf("worker %d: want 201 Created, got %d body=%s", i, res.status, res.body)
			}
		}

		// Verify final work_stats: 1 initial + 6 concurrent = 7 check-ins, 7 users;
		// sum of [70, 80, 82, 84, 86, 88, 90] = 580, avg = 580/7 = 82.857...
		detResp, detRaw := h.DoJSON(t, http.MethodGet, "/api/cafes/"+created.CafeID, nil, nil)
		RequireStatus(t, detResp, detRaw, http.StatusOK)
		var detail dto.PublicCafeDetail
		DecodeJSON(t, detRaw, &detail)
		if detail.WorkStats.NCheckins != 7 || detail.WorkStats.NUsers != 7 {
			t.Fatalf("concurrent work_stats: want n_checkins=7 n_users=7, got %+v", detail.WorkStats)
		}
		if detail.WorkStats.Dims.Wifi.N != 7 || math.Abs(detail.WorkStats.Dims.Wifi.Sum-580.0) > 0.01 {
			t.Fatalf("concurrent work_stats wifi: want n=7 sum=580, got %+v", detail.WorkStats.Dims.Wifi)
		}
		if detail.WorkStats.Dims.Overall.N != 7 || math.Abs(detail.WorkStats.Dims.Overall.Sum-580.0) > 0.01 {
			t.Fatalf("concurrent work_stats overall: want n=7 sum=580, got %+v", detail.WorkStats.Dims.Overall)
		}
	})

	t.Run("photo_ownership_compensation_delta_and_cleanup", func(t *testing.T) {
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}
		h.ImageStub.Reset()

		userA, err := h.SeedUserSession(ctx, "photo-a@example.com", "Photo A", true)
		if err != nil {
			t.Fatalf("SeedUserSession(userA): %v", err)
		}
		userB, err := h.SeedUserSession(ctx, "photo-b@example.com", "Photo B", true)
		if err != nil {
			t.Fatalf("SeedUserSession(userB): %v", err)
		}

		// 1. Provisioning failure compensation: force ImageStub failure on 2nd photo ->
		//    expire 1st photo's intent mid-flight so BRAWUKA-502 live-intent gate allows
		//    compensation to delete 1st photo variants via ImageStub, and no cafe persisted.
		goodPhoto := h.UploadTestPhoto(t, userA.CookieHeader)
		badPhoto := h.UploadTestPhoto(t, userA.CookieHeader)
		h.ImageStub.SetFailCompleteUUID(badPhoto)
		h.ImageStub.SetOnComplete(func(imgID string) {
			if imgID == badPhoto {
				_, _ = h.DB.ExecContext(ctx, `DELETE FROM image_upload_intents WHERE image_uuid = $1`, goodPhoto)
			}
		})

		failResp, failRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			userA.CookieHeader,
			map[string]any{
				"name": "Compensated Cafe",
				"lat":  35.6750,
				"lng":  139.7650,
				"city": "Tokyo",
				"checkin": map[string]any{
					"scores":    map[string]any{"wifi": 80, "overall": 80},
					"max_stay":  "3h",
					"note":      "Compensation test note",
					"photo_ids": []string{goodPhoto, badPhoto},
				},
			},
			nil,
		)
		if failResp.StatusCode < 500 && failResp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("provisioning failure: expected 5xx/422, got %d body=%s", failResp.StatusCode, string(failRaw))
		}
		waitForDeletedPhoto(t, h.ImageStub, goodPhoto)

		var cafeCount int
		if err := h.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cafes WHERE name = 'Compensated Cafe'`).Scan(&cafeCount); err != nil {
			t.Fatalf("query cafes count: %v", err)
		}
		if cafeCount != 0 {
			t.Fatalf("expected 0 cafes persisted after provisioning failure, found %d", cafeCount)
		}

		// 2. Ownership check: userB cannot attach userA's image_uuid.
		h.ImageStub.Reset()
		basePhoto := h.UploadTestPhoto(t, userA.CookieHeader)
		cafeResp, cafeRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			userA.CookieHeader,
			map[string]any{
				"name": "Photo Lifecycle Cafe",
				"lat":  35.6760,
				"lng":  139.7660,
				"city": "Tokyo",
				"checkin": map[string]any{
					"scores":    map[string]any{"wifi": 85, "overall": 85},
					"max_stay":  "3h",
					"note":      "Photo lifecycle test note",
					"photo_ids": []string{basePhoto},
				},
			},
			nil,
		)
		RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
		var cafe dto.CreateCafeResponse
		DecodeJSON(t, cafeRaw, &cafe)

		userAPhoto := h.UploadTestPhoto(t, userA.CookieHeader)
		stealResp, stealRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/checkins",
			userB.CookieHeader,
			map[string]any{
				"cafe_id":   cafe.CafeID,
				"scores":    map[string]any{"wifi": 90},
				"photo_ids": []string{userAPhoto},
			},
			nil,
		)
		RequireErrorEnvelope(t, stealResp, stealRaw, http.StatusUnprocessableEntity, "invalid_photos")

		// 3. Photo delta on PATCH /api/checkins/:id + gallery purge & ImageStub delete on DELETE /api/checkins/:id.
		p1 := h.UploadTestPhoto(t, userB.CookieHeader)
		ciResp, ciRaw := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/checkins",
			userB.CookieHeader,
			map[string]any{
				"cafe_id":   cafe.CafeID,
				"scores":    map[string]any{"wifi": 90},
				"photo_ids": []string{p1},
			},
			nil,
		)
		RequireStatus(t, ciResp, ciRaw, http.StatusCreated)
		var ci dto.CreateCheckInResponse
		DecodeJSON(t, ciRaw, &ci)

		p2 := h.UploadTestPhoto(t, userB.CookieHeader)
		patchResp, patchRaw := h.DoWithCookie(
			t,
			http.MethodPatch,
			"/api/checkins/"+ci.CheckinID,
			userB.CookieHeader,
			map[string]any{
				"add_photo_ids":    []string{p2},
				"remove_photo_ids": []string{p1},
			},
			nil,
		)
		RequireStatus(t, patchResp, patchRaw, http.StatusOK)
		waitForDeletedPhoto(t, h.ImageStub, p1)

		// Verify cafes.gallery has p2 and NOT p1.
		detResp, detRaw := h.DoJSON(t, http.MethodGet, "/api/cafes/"+cafe.CafeID, nil, nil)
		RequireStatus(t, detResp, detRaw, http.StatusOK)
		var det dto.PublicCafeDetail
		DecodeJSON(t, detRaw, &det)
		galleryIDs := make([]string, 0, len(det.Gallery))
		for _, g := range det.Gallery {
			galleryIDs = append(galleryIDs, g.ID)
		}
		if slices.Contains(galleryIDs, p1) || !slices.Contains(galleryIDs, p2) {
			t.Fatalf("after PATCH delta: want gallery to contain %s and not %s, got %v", p2, p1, galleryIDs)
		}

		// DELETE /api/checkins/:id -> p2 purged from cafes.gallery and deleted via ImageStub.
		delResp, delRaw := h.DoWithCookie(t, http.MethodDelete, "/api/checkins/"+ci.CheckinID, userB.CookieHeader, nil, nil)
		RequireStatus(t, delResp, delRaw, http.StatusOK)
		waitForDeletedPhoto(t, h.ImageStub, p2)

		detAfterResp, detAfterRaw := h.DoJSON(t, http.MethodGet, "/api/cafes/"+cafe.CafeID, nil, nil)
		RequireStatus(t, detAfterResp, detAfterRaw, http.StatusOK)
		var detAfter dto.PublicCafeDetail
		DecodeJSON(t, detAfterRaw, &detAfter)
		for _, g := range detAfter.Gallery {
			if g.ID == p2 {
				t.Fatalf("after DELETE checkin: expected %s purged from cafes.gallery, still present", p2)
			}
		}
	})
}

func waitForDeletedPhoto(t *testing.T, stub *ImageStub, wantUUID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if slices.Contains(stub.GetDeletedUUIDs(), wantUUID) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ImageStub delete of %s; deleted=%v", wantUUID, stub.GetDeletedUUIDs())
}
