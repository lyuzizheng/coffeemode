//go:build integration

package integration

import (
	"net/http"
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

	// 3. POST /api/onboarding/locate (Tokyo coordinates -> resolves Tokyo city)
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

	// 4. GET /api/profile/cafes & GET /api/profile/checkins
	cafesResp, cafesRaw := h.DoWithCookie(t, http.MethodGet, "/api/profile/cafes?limit=10", userA.CookieHeader, nil, nil)
	RequireStatus(t, cafesResp, cafesRaw, http.StatusOK)
	var cafesPage dto.UserCafesPage
	DecodeJSON(t, cafesRaw, &cafesPage)
	if len(cafesPage.Items) != 1 || cafesPage.Items[0].ID != createdCafe.CafeID {
		t.Fatalf("GET /api/profile/cafes: unexpected items %+v", cafesPage.Items)
	}

	cisResp, cisRaw := h.DoWithCookie(t, http.MethodGet, "/api/profile/checkins?limit=10", userA.CookieHeader, nil, nil)
	RequireStatus(t, cisResp, cisRaw, http.StatusOK)
	var cisPage dto.UserCheckInsPage
	DecodeJSON(t, cisRaw, &cisPage)
	if len(cisPage.Items) != 1 || cisPage.Items[0].CafeID != createdCafe.CafeID {
		t.Fatalf("GET /api/profile/checkins: unexpected items %+v", cisPage.Items)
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
	if bundle.Profile == nil || bundle.Profile.ID != userA.UserID || len(bundle.CafesCreated) != 1 {
		t.Fatalf("GET /api/profile/export: unexpected bundle %+v", bundle)
	}

	// 6. PATCH /api/profile/identity -> set handle, cooldown rejection on immediate change, uniqueness conflict for userB.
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

	// Immediate second handle change by userA hits cooldown (422 or 409).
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
	if coolResp.StatusCode != http.StatusUnprocessableEntity && coolResp.StatusCode != http.StatusConflict && coolResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("handle cooldown: expected 422/409/429, got %d body=%s", coolResp.StatusCode, string(coolRaw))
	}

	// userB trying to claim userA's handle -> 409 conflict.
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
	RequireStatus(t, dupHandleResp, dupHandleRaw, http.StatusConflict)

	// 7. DELETE /api/profile -> atomic teardown, cafe transferred to service account, auth_user deleted, cookies expired.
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
	if !delOut.OK || delOut.CafesTransferred != 1 {
		t.Fatalf("DELETE /api/profile: expected ok=true cafes_transferred=1, got %+v", delOut)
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
