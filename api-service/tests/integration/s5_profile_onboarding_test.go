//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"coffeemode-api/dto"
)

func TestS5_ProfileIdentityOnboardingAndDeletion(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	userA, err := h.SeedUserSession(ctx, "nomad-a@example.com", "Nomad A", true)
	if err != nil {
		t.Fatalf("SeedUserSession(userA): %v", err)
	}
	userB, err := h.SeedUserSession(ctx, "nomad-b@example.com", "Nomad B", true)
	if err != nil {
		t.Fatalf("SeedUserSession(userB): %v", err)
	}

	// 1. GET /api/profile
	getResp, getRaw := h.DoWithCookie(t, http.MethodGet, "/api/profile", userA.CookieHeader, nil, nil)
	RequireStatus(t, getResp, getRaw, http.StatusOK)
	var profResp dto.GetProfileResponse
	DecodeJSON(t, getRaw, &profResp)
	if profResp.Profile == nil || profResp.Profile.ID != userA.UserID {
		t.Fatalf("GET /api/profile: unexpected profile %+v", profResp.Profile)
	}

	// 2. PATCH /api/profile
	patchResp, patchRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile",
		userA.CookieHeader,
		map[string]any{
			"displayName": "Nomad Alice",
			"onboarded":   true,
		},
		nil,
	)
	RequireStatus(t, patchResp, patchRaw, http.StatusOK)
	var updResp dto.UpdateProfileResponse
	DecodeJSON(t, patchRaw, &updResp)
	if updResp.Profile == nil || updResp.Profile.DisplayName != "Nomad Alice" || !updResp.Profile.Onboarded {
		t.Fatalf("PATCH /api/profile: unexpected profile %+v", updResp.Profile)
	}

	// PATCH /api/profile: non-launch city re-derivation from lastLocation (Tokyo coords -> tokyo) & invalid displayName.
	rederiveResp, rederiveRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile",
		userA.CookieHeader,
		map[string]any{
			"currentCity":  "some-non-launch-city",
			"lastLocation": map[string]any{"lat": 35.6762, "lng": 139.6503},
		},
		nil,
	)
	RequireStatus(t, rederiveResp, rederiveRaw, http.StatusOK)
	var rederiveOut dto.UpdateProfileResponse
	DecodeJSON(t, rederiveRaw, &rederiveOut)
	if rederiveOut.Profile == nil || rederiveOut.Profile.CurrentCity != "tokyo" {
		t.Fatalf("PATCH /api/profile non-launch city re-derivation: want currentCity=tokyo, got %+v", rederiveOut.Profile)
	}

	badNameTypeResp, badNameTypeRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile",
		userA.CookieHeader,
		map[string]any{"displayName": 999},
		nil,
	)
	RequireErrorEnvelope(t, badNameTypeResp, badNameTypeRaw, http.StatusUnprocessableEntity, "invalid_display_name")

	emptyNameResp, emptyNameRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile",
		userA.CookieHeader,
		map[string]any{"displayName": "   "},
		nil,
	)
	RequireErrorEnvelope(t, emptyNameResp, emptyNameRaw, http.StatusUnprocessableEntity, "display_name_length")

	// 3. POST /api/onboarding/locate:
	//    - Guest (no cookie) -> 200 resolves city, no DB write.
	guestLocResp, guestLocRaw := h.DoJSON(
		t,
		http.MethodPost,
		"/api/onboarding/locate",
		map[string]any{"lat": 35.6762, "lng": 139.6503},
		h.OriginHeader(),
	)
	RequireStatus(t, guestLocResp, guestLocRaw, http.StatusOK)
	var guestLocOut dto.OnboardingLocateResponse
	DecodeJSON(t, guestLocRaw, &guestLocOut)
	if !guestLocOut.InCoverage || guestLocOut.City == nil || guestLocOut.City.ID != "tokyo" {
		t.Fatalf("guest POST /api/onboarding/locate: expected tokyo in_coverage=true, got %+v", guestLocOut)
	}

	//    - Out-of-coverage (Pacific Ocean) -> 200 in_coverage=false.
	oocResp, oocRaw := h.DoJSON(
		t,
		http.MethodPost,
		"/api/onboarding/locate",
		map[string]any{"lat": 0.0, "lng": -160.0},
		h.OriginHeader(),
	)
	RequireStatus(t, oocResp, oocRaw, http.StatusOK)
	var oocOut dto.OnboardingLocateResponse
	DecodeJSON(t, oocRaw, &oocOut)
	if oocOut.InCoverage {
		t.Fatalf("out-of-coverage POST /api/onboarding/locate: expected in_coverage=false, got %+v", oocOut)
	}

	//    - Invalid lat/lng -> 400 invalid_location.
	badLocResp, badLocRaw := h.DoJSON(
		t,
		http.MethodPost,
		"/api/onboarding/locate",
		map[string]any{"lat": 120.0, "lng": 0.0},
		h.OriginHeader(),
	)
	RequireErrorEnvelope(t, badLocResp, badLocRaw, http.StatusBadRequest, "invalid_location")

	//    - Authenticated Tokyo coordinates -> resolves Tokyo city and persists.
	locResp, locRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/onboarding/locate",
		userA.CookieHeader,
		map[string]any{"lat": 35.6762, "lng": 139.6503},
		nil,
	)
	RequireStatus(t, locResp, locRaw, http.StatusOK)
	var locOut dto.OnboardingLocateResponse
	DecodeJSON(t, locRaw, &locOut)
	if locOut.City == nil || locOut.City.ID == "" {
		t.Fatalf("POST /api/onboarding/locate: expected resolved city, got %+v", locOut)
	}

	// Create a cafe as userA, plus a check-in by userB so userA's cafe transfers on account delete!
	photo1 := h.UploadTestPhoto(t, userA.CookieHeader)
	cafeResp, cafeRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/cafes",
		userA.CookieHeader,
		map[string]any{
			"name": "Roppongi Bean",
			"lat":  35.6628,
			"lng":  139.7314,
			"city": "Tokyo",
			"checkin": map[string]any{
				"scores":    map[string]any{"wifi": 90, "overall": 88},
				"max_stay":  "3h",
				"note":      "Solid WiFi",
				"photo_ids": []string{photo1},
			},
		},
		nil,
	)
	RequireStatus(t, cafeResp, cafeRaw, http.StatusCreated)
	var createdCafe dto.CreateCafeResponse
	DecodeJSON(t, cafeRaw, &createdCafe)

	otherCIResp, otherCIRaw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/checkins",
		userB.CookieHeader,
		map[string]any{
			"cafe_id": createdCafe.CafeID,
			"scores":  map[string]any{"wifi": 4},
		},
		nil,
	)
	RequireStatus(t, otherCIResp, otherCIRaw, http.StatusCreated)

	// Create a second cafe as userA so cursor pagination (limit=1 -> page 1 -> next_cursor -> page 2) is exercised.
	photo2 := h.UploadTestPhoto(t, userA.CookieHeader)
	cafe2Resp, cafe2Raw := h.DoWithCookie(
		t,
		http.MethodPost,
		"/api/cafes",
		userA.CookieHeader,
		map[string]any{
			"name": "Ebisu Pour Over",
			"lat":  35.6467,
			"lng":  139.7101,
			"city": "Tokyo",
			"checkin": map[string]any{
				"scores":    map[string]any{"wifi": 85, "overall": 85},
				"max_stay":  "2h",
				"note":      "Great pour over",
				"photo_ids": []string{photo2},
			},
		},
		nil,
	)
	RequireStatus(t, cafe2Resp, cafe2Raw, http.StatusCreated)
	var createdCafe2 dto.CreateCafeResponse
	DecodeJSON(t, cafe2Raw, &createdCafe2)

	// 4. GET /api/profile/cafes & GET /api/profile/checkins (with cursor pagination page 1 -> page 2)
	cafesP1Resp, cafesP1Raw := h.DoWithCookie(t, http.MethodGet, "/api/profile/cafes?limit=1", userA.CookieHeader, nil, nil)
	RequireStatus(t, cafesP1Resp, cafesP1Raw, http.StatusOK)
	var cafesP1 dto.UserCafesPage
	DecodeJSON(t, cafesP1Raw, &cafesP1)
	if len(cafesP1.Items) != 1 || cafesP1.NextCursor == nil || *cafesP1.NextCursor == "" {
		t.Fatalf("GET /api/profile/cafes page 1: want 1 item + next_cursor, got %+v", cafesP1)
	}
	cafesP2Resp, cafesP2Raw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/profile/cafes?limit=1&cursor="+url.QueryEscape(*cafesP1.NextCursor),
		userA.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, cafesP2Resp, cafesP2Raw, http.StatusOK)
	var cafesP2 dto.UserCafesPage
	DecodeJSON(t, cafesP2Raw, &cafesP2)
	if len(cafesP2.Items) != 1 || cafesP2.Items[0].ID == cafesP1.Items[0].ID {
		t.Fatalf("GET /api/profile/cafes page 2: expected distinct 2nd cafe, got p1=%+v p2=%+v", cafesP1.Items, cafesP2.Items)
	}

	cisP1Resp, cisP1Raw := h.DoWithCookie(t, http.MethodGet, "/api/profile/checkins?limit=1", userA.CookieHeader, nil, nil)
	RequireStatus(t, cisP1Resp, cisP1Raw, http.StatusOK)
	var cisP1 dto.UserCheckInsPage
	DecodeJSON(t, cisP1Raw, &cisP1)
	if len(cisP1.Items) != 1 || cisP1.NextCursor == nil || *cisP1.NextCursor == "" {
		t.Fatalf("GET /api/profile/checkins page 1: want 1 item + next_cursor, got %+v", cisP1)
	}
	cisP2Resp, cisP2Raw := h.DoWithCookie(
		t,
		http.MethodGet,
		"/api/profile/checkins?limit=1&cursor="+url.QueryEscape(*cisP1.NextCursor),
		userA.CookieHeader,
		nil,
		nil,
	)
	RequireStatus(t, cisP2Resp, cisP2Raw, http.StatusOK)
	var cisP2 dto.UserCheckInsPage
	DecodeJSON(t, cisP2Raw, &cisP2)
	if len(cisP2.Items) != 1 || cisP2.Items[0].ID == cisP1.Items[0].ID {
		t.Fatalf("GET /api/profile/checkins page 2: expected distinct 2nd checkin, got p1=%+v p2=%+v", cisP1.Items, cisP2.Items)
	}

	// 5. GET /api/profile/export -> Content-Disposition: attachment + Cache-Control: no-store
	expResp, expRaw := h.DoWithCookie(t, http.MethodGet, "/api/profile/export", userA.CookieHeader, nil, nil)
	RequireStatus(t, expResp, expRaw, http.StatusOK)
	if cd := expResp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("GET /api/profile/export: want Content-Disposition attachment, got %q", cd)
	}
	if cc := expResp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("GET /api/profile/export: want Cache-Control no-store, got %q", cc)
	}
	var bundle dto.ProfileExportBundle
	DecodeJSON(t, expRaw, &bundle)
	if bundle.Profile == nil || bundle.Profile.ID != userA.UserID || len(bundle.CafesCreated) != 2 {
		t.Fatalf("GET /api/profile/export: unexpected bundle %+v", bundle)
	}

	// 6. PATCH /api/profile/identity -> invalid handle (400), set handle, cooldown rejection (422), uniqueness conflict (409).
	badHandleResp, badHandleRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile/identity",
		userA.CookieHeader,
		map[string]any{
			"showPublicIdentity": true,
			"publicHandle":       "_invalid handle!",
		},
		nil,
	)
	RequireErrorEnvelope(t, badHandleResp, badHandleRaw, http.StatusBadRequest, "invalid_handle")

	idResp, idRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile/identity",
		userA.CookieHeader,
		map[string]any{
			"showPublicIdentity": true,
			"publicHandle":       "nomad_alice",
		},
		nil,
	)
	RequireStatus(t, idResp, idRaw, http.StatusOK)
	var idOut dto.ProfileIdentityResponse
	DecodeJSON(t, idRaw, &idOut)
	if !idOut.OK || idOut.PublicHandle == nil || *idOut.PublicHandle != "nomad_alice" {
		t.Fatalf("PATCH /api/profile/identity: unexpected response %+v", idOut)
	}

	// Immediate second handle change by userA hits cooldown (422 handle_change_too_soon).
	coolResp, coolRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile/identity",
		userA.CookieHeader,
		map[string]any{
			"showPublicIdentity": true,
			"publicHandle":       "nomad_alice_2",
		},
		nil,
	)
	RequireErrorEnvelope(t, coolResp, coolRaw, http.StatusUnprocessableEntity, "handle_change_too_soon")

	// userB trying to claim userA's handle -> 409 handle_taken.
	dupHandleResp, dupHandleRaw := h.DoWithCookie(
		t,
		http.MethodPatch,
		"/api/profile/identity",
		userB.CookieHeader,
		map[string]any{
			"showPublicIdentity": true,
			"publicHandle":       "nomad_alice",
		},
		nil,
	)
	RequireErrorEnvelope(t, dupHandleResp, dupHandleRaw, http.StatusConflict, "handle_taken")

	// 7. DELETE /api/profile -> atomic teardown, cafe with userB's checkin transferred to service account, solo cafe2 deleted, auth_user deleted, cookies expired.
	_ = createdCafe2
	delResp, delRaw := h.DoWithCookie(
		t,
		http.MethodDelete,
		"/api/profile",
		userA.CookieHeader+"; cm_viewer=v1",
		nil,
		nil,
	)
	RequireStatus(t, delResp, delRaw, http.StatusOK)
	var delOut dto.DeleteAccountResponse
	DecodeJSON(t, delRaw, &delOut)
	if !delOut.OK || delOut.CafesTransferred != 2 {
		t.Fatalf("DELETE /api/profile: expected ok=true cafes_transferred=2, got %+v", delOut)
	}
	setCookies := strings.Join(delResp.Header.Values("Set-Cookie"), "\n")
	if !strings.Contains(setCookies, "cm_auth.session_token=") || !strings.Contains(setCookies, "Max-Age=0") {
		t.Fatalf("DELETE /api/profile: expected expired session cookies, got %q", setCookies)
	}

	// Verify cafe transferred to service account and auth_user deleted in Postgres.
	var createdBy string
	if err := h.DB.QueryRowContext(ctx, `SELECT created_by::text FROM cafes WHERE id = $1`, createdCafe.CafeID).Scan(&createdBy); err != nil {
		t.Fatalf("query cafes.created_by after account delete: %v", err)
	}
	if createdBy != ServiceAccountID {
		t.Fatalf("expected cafe transferred to %s, got %s", ServiceAccountID, createdBy)
	}
	var authUserCount int
	if err := h.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM auth_user WHERE id = $1`, userA.UserID).Scan(&authUserCount); err != nil {
		t.Fatalf("query auth_user count: %v", err)
	}
	if authUserCount != 0 {
		t.Fatalf("expected auth_user deleted after DELETE /api/profile, found %d", authUserCount)
	}
}
