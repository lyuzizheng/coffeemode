//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"testing"

	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
)

func TestS2_CafesLifecycle(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	owner, err := h.SeedUserSession(ctx, "owner@example.com", "Cafe Owner", true)
	if err != nil {
		t.Fatalf("SeedUserSession(owner): %v", err)
	}
	other, err := h.SeedUserSession(ctx, "other@example.com", "Other Visitor", true)
	if err != nil {
		t.Fatalf("SeedUserSession(other): %v", err)
	}

	// Register a verified Google Place in POIStub so google_place_id verification succeeds.
	addrTokyo := "1-1-1 Shibuya, Tokyo"
	h.POIStub.SetPOI(poiservice.POI{
		PlaceID: "ChIJ_shibuya_cafe_1",
		Source:  "google",
		Name:    "Shibuya Roast Lab",
		Lat:     35.6595,
		Lng:     139.7004,
		Address: &addrTokyo,
		Types:   []string{"cafe"},
	})

	// 1. POST /api/cafes: fused cafe + first check-in + work_stats.
	photo1 := h.UploadTestPhoto(t, owner.CookieHeader)
	createBody := map[string]any{
		"name":            "Shibuya Roast Lab",
		"lat":             35.6595,
		"lng":             139.7004,
		"address":         addrTokyo,
		"city":            "Tokyo",
		"google_place_id": "ChIJ_shibuya_cafe_1",
		"price_range":     2,
		"checkin": map[string]any{
			"scores": map[string]any{
				"wifi":    90,
				"outlets": 80,
				"seats":   85,
				"coffee":  90,
				"overall": 88,
			},
			"max_stay":  "3h",
			"note":      "Fast fiber and plenty of outlets",
			"photo_ids": []string{photo1},
		},
	}
	resp, body := h.DoWithCookie(t, http.MethodPost, "/api/cafes", owner.CookieHeader, createBody, nil)
	RequireStatus(t, resp, body, http.StatusCreated)
	var created dto.CreateCafeResponse
	DecodeJSON(t, body, &created)
	if created.CafeID == "" || created.CheckinID == "" {
		t.Fatalf("POST /api/cafes: missing ids %+v", created)
	}

	// Duplicate google_place_id -> 409 cafe_exists (Spec 0011 envelope).
	dupResp, dupBody := h.DoWithCookie(t, http.MethodPost, "/api/cafes", owner.CookieHeader, createBody, nil)
	RequireErrorEnvelope(t, dupResp, dupBody, http.StatusConflict, "cafe_exists")

	// Edge cases: invalid UUID, out-of-range lat/lng/radius, unverified place_id, proximity >5km, missing scores.
	t.Run("validation_and_ownership_edges", func(t *testing.T) {
		edger, err := h.SeedUserSession(ctx, "edger@example.com", "Edge Tester", true)
		if err != nil {
			t.Fatalf("SeedUserSession(edger): %v", err)
		}

		badIDResp, badIDBody := h.DoJSON(t, http.MethodGet, "/api/cafes/not-a-uuid", nil, nil)
		RequireErrorEnvelope(t, badIDResp, badIDBody, http.StatusBadRequest, "invalid_request")

		badLatResp, badLatBody := h.DoJSON(t, http.MethodGet, "/api/cafes?lat=95&lng=139.7", nil, nil)
		RequireErrorEnvelope(t, badLatResp, badLatBody, http.StatusBadRequest, "invalid_request")

		badRadResp, badRadBody := h.DoJSON(t, http.MethodGet, "/api/cafes?lat=35.65&lng=139.7&radius_km=-5", nil, nil)
		RequireErrorEnvelope(t, badRadResp, badRadBody, http.StatusBadRequest, "invalid_request")

		unverifiedResp, unverifiedBody := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			edger.CookieHeader,
			map[string]any{
				"name":            "Ghost Place",
				"lat":             35.6595,
				"lng":             139.7004,
				"google_place_id": "ChIJ_does_not_exist",
				"checkin":         map[string]any{"scores": map[string]any{"wifi": 80, "overall": 80}, "max_stay": "2h", "note": "test"},
			},
			nil,
		)
		RequireErrorEnvelope(t, unverifiedResp, unverifiedBody, http.StatusBadRequest, "invalid_request")

		// Proximity > 5km from verified ChIJ_shibuya_cafe_1 (35.6595, 139.7004).
		farPlaceResp, farPlaceBody := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			edger.CookieHeader,
			map[string]any{
				"name":            "Too Far Cafe",
				"lat":             35.8000,
				"lng":             139.7004,
				"google_place_id": "ChIJ_shibuya_cafe_1",
				"checkin":         map[string]any{"scores": map[string]any{"wifi": 80, "overall": 80}, "max_stay": "2h", "note": "test"},
			},
			nil,
		)
		RequireErrorEnvelope(t, farPlaceResp, farPlaceBody, http.StatusBadRequest, "invalid_request")

		// Missing checkin scores on POST /api/cafes -> 400.
		noScoresResp, noScoresBody := h.DoWithCookie(
			t,
			http.MethodPost,
			"/api/cafes",
			edger.CookieHeader,
			map[string]any{
				"name":    "No Scores Cafe",
				"lat":     35.6595,
				"lng":     139.7004,
				"checkin": map[string]any{"note": "forgot scores"},
			},
			nil,
		)
		RequireErrorEnvelope(t, noScoresResp, noScoresBody, http.StatusBadRequest, "invalid_request")

		// Invalid visibility enum -> 400.
		badVisResp, badVisBody := h.DoWithCookie(
			t,
			http.MethodPatch,
			fmt.Sprintf("/api/cafes/%s/visibility", created.CafeID),
			edger.CookieHeader,
			map[string]any{"visibility": "secret"},
			nil,
		)
		RequireErrorEnvelope(t, badVisResp, badVisBody, http.StatusBadRequest, "invalid_request")

		// Non-owner PATCH /:id/visibility -> 403 forbidden.
		nonOwnerVisResp, nonOwnerVisBody := h.DoWithCookie(
			t,
			http.MethodPatch,
			fmt.Sprintf("/api/cafes/%s/visibility", created.CafeID),
			other.CookieHeader,
			map[string]any{"visibility": "private"},
			nil,
		)
		RequireErrorEnvelope(t, nonOwnerVisResp, nonOwnerVisBody, http.StatusForbidden, "forbidden")

		// Non-owner DELETE /:id -> 403 or 404.
		nonOwnerDelResp, nonOwnerDelBody := h.DoWithCookie(
			t,
			http.MethodDelete,
			"/api/cafes/"+created.CafeID,
			other.CookieHeader,
			nil,
			nil,
		)
		if nonOwnerDelResp.StatusCode != http.StatusForbidden && nonOwnerDelResp.StatusCode != http.StatusNotFound {
			t.Fatalf("non-owner DELETE cafe: want 403 or 404, got %d body=%s", nonOwnerDelResp.StatusCode, string(nonOwnerDelBody))
		}
	})

	// Create a second cafe slightly farther away to verify PostGIS distance ordering.
	photo2 := h.UploadTestPhoto(t, owner.CookieHeader)
	farBody := map[string]any{
		"name": "Shinjuku Quiet Brew",
		"lat":  35.6895,
		"lng":  139.6917,
		"city": "Tokyo",
		"checkin": map[string]any{
			"scores":    map[string]any{"wifi": 75, "coffee": 85, "overall": 80},
			"max_stay":  "2h",
			"note":      "Quiet corner seating",
			"photo_ids": []string{photo2},
		},
	}
	farResp, farRaw := h.DoWithCookie(t, http.MethodPost, "/api/cafes", owner.CookieHeader, farBody, nil)
	RequireStatus(t, farResp, farRaw, http.StatusCreated)
	var farCreated dto.CreateCafeResponse
	DecodeJSON(t, farRaw, &farCreated)

	// 2. GET /api/cafes nearby distance ordering (near Shibuya -> Shibuya Roast Lab first).
	nearResp, nearBody := h.DoJSON(t, http.MethodGet, "/api/cafes?lat=35.6596&lng=139.7005&radius_km=10&limit=10", nil, nil)
	RequireStatus(t, nearResp, nearBody, http.StatusOK)
	var nearby dto.ListCafesResponse
	DecodeJSON(t, nearBody, &nearby)
	if len(nearby.Cafes) != 2 {
		t.Fatalf("GET /api/cafes: want 2 cafes, got %d", len(nearby.Cafes))
	}
	if nearby.Cafes[0].ID != created.CafeID || nearby.Cafes[1].ID != farCreated.CafeID {
		t.Fatalf("GET /api/cafes distance order wrong: got [%s, %s]", nearby.Cafes[0].ID, nearby.Cafes[1].ID)
	}
	if nearby.Cafes[0].WorkStats.NCheckins != 1 {
		t.Fatalf("expected work_stats.n_checkins=1, got %+v", nearby.Cafes[0].WorkStats)
	}

	// 3. GET /api/cafes/:id detail + owned_by_viewer.
	detResp, detBody := h.DoWithCookie(t, http.MethodGet, "/api/cafes/"+created.CafeID, owner.CookieHeader, nil, nil)
	RequireStatus(t, detResp, detBody, http.StatusOK)
	var detail dto.PublicCafeDetail
	DecodeJSON(t, detBody, &detail)
	if !detail.OwnedByViewer || detail.Name != "Shibuya Roast Lab" {
		t.Fatalf("GET /api/cafes/:id unexpected detail %+v", detail)
	}

	// 4. PATCH /api/cafes/:id/visibility -> private hides cafe from non-owner (404), owner still sees it (200).
	visResp, visBody := h.DoWithCookie(
		t,
		http.MethodPatch,
		fmt.Sprintf("/api/cafes/%s/visibility", created.CafeID),
		owner.CookieHeader,
		map[string]any{"visibility": "private"},
		nil,
	)
	RequireStatus(t, visResp, visBody, http.StatusOK)

	nonOwnerResp, nonOwnerBody := h.DoWithCookie(t, http.MethodGet, "/api/cafes/"+created.CafeID, other.CookieHeader, nil, nil)
	RequireStatus(t, nonOwnerResp, nonOwnerBody, http.StatusNotFound)

	ownerStillResp, ownerStillBody := h.DoWithCookie(t, http.MethodGet, "/api/cafes/"+created.CafeID, owner.CookieHeader, nil, nil)
	RequireStatus(t, ownerStillResp, ownerStillBody, http.StatusOK)

	// Restore public visibility so other user can check in and sitemap includes it.
	visPubResp, visPubBody := h.DoWithCookie(
		t,
		http.MethodPatch,
		fmt.Sprintf("/api/cafes/%s/visibility", created.CafeID),
		owner.CookieHeader,
		map[string]any{"visibility": "public"},
		nil,
	)
	RequireStatus(t, visPubResp, visPubBody, http.StatusOK)

	// 5. GET /api/cafes/sitemap returns both public live cafes.
	smResp, smBody := h.DoJSON(t, http.MethodGet, "/api/cafes/sitemap", nil, nil)
	RequireStatus(t, smResp, smBody, http.StatusOK)
	var sitemap dto.CafeSitemapResponse
	DecodeJSON(t, smBody, &sitemap)
	if len(sitemap.Entries) != 2 {
		t.Fatalf("GET /api/cafes/sitemap: want 2 entries, got %d", len(sitemap.Entries))
	}

	// 6. DELETE /api/cafes/:id with another user's check-in:
	//    - without confirm -> 409 cafe_has_other_checkins
	//    - with confirm: true -> transfers ownership to CafeMood service account.
	otherCheckinResp, otherCheckinBody := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/checkins",
		other.CookieHeader,
		map[string]any{
			"cafe_id": created.CafeID,
			"scores":  map[string]any{"wifi": 5},
			"note":    "Great espresso",
		},
		nil,
	)
	RequireStatus(t, otherCheckinResp, otherCheckinBody, http.StatusCreated)

	delNoConfirmResp, delNoConfirmBody := h.DoWithCookie(
		t,
		http.MethodDelete,
		"/api/cafes/"+created.CafeID,
		owner.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, delNoConfirmResp, delNoConfirmBody, http.StatusConflict)
	delErr := DecodeMap(t, delNoConfirmBody)
	if delErr["error"] != "cafe_has_other_checkins" {
		t.Fatalf("DELETE without confirm: want error=cafe_has_other_checkins, got %v", delErr)
	}

	delConfirmResp, delConfirmBody := h.DoWithCookie(
		t,
		http.MethodDelete,
		"/api/cafes/"+created.CafeID,
		owner.CookieHeader,
		map[string]any{"confirm": true},
		nil,
	)
	RequireStatus(t, delConfirmResp, delConfirmBody, http.StatusOK)
	var delTransfer dto.DeleteCafeResponse
	DecodeJSON(t, delConfirmBody, &delTransfer)
	if !delTransfer.OK || !delTransfer.OwnerTransferred {
		t.Fatalf("DELETE with confirm: expected owner_transferred=true, got %+v", delTransfer)
	}

	var createdBy string
	if err := h.DB.QueryRowContext(ctx, `SELECT created_by::text FROM cafes WHERE id = $1`, created.CafeID).Scan(&createdBy); err != nil {
		t.Fatalf("query cafes.created_by: %v", err)
	}
	if createdBy != ServiceAccountID {
		t.Fatalf("expected cafe created_by=%s after transfer, got %s", ServiceAccountID, createdBy)
	}

	// 7. DELETE solo cafe (farCreated) -> soft-delete (tombstoned), then GET /:id/recovery returns nearby live cafe!
	soloDelResp, soloDelBody := h.DoWithCookie(
		t,
		http.MethodDelete,
		"/api/cafes/"+farCreated.CafeID,
		owner.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, soloDelResp, soloDelBody, http.StatusOK)
	var delSolo dto.DeleteCafeResponse
	DecodeJSON(t, soloDelBody, &delSolo)
	if !delSolo.OK || delSolo.OwnerTransferred {
		t.Fatalf("DELETE solo cafe: unexpected response %+v", delSolo)
	}

	recResp, recBody := h.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/cafes/%s/recovery", farCreated.CafeID), nil, nil)
	RequireStatus(t, recResp, recBody, http.StatusOK)
	var rec dto.ListCafesResponse
	DecodeJSON(t, recBody, &rec)
	if len(rec.Cafes) != 1 || rec.Cafes[0].ID != created.CafeID {
		t.Fatalf("GET /api/cafes/:id/recovery: expected nearby live cafe %s, got %+v", created.CafeID, rec.Cafes)
	}
}
