//go:build integration

package integration

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"coffeemode-api/dto"
)

func TestS1_AuthBetaOriginAndRateLimit(t *testing.T) {
	t.Run("session_cookie_signature_stripping_and_expired_deletion", func(t *testing.T) {
		h, err := NewHarness()
		if err != nil {
			t.Fatalf("NewHarness: %v", err)
		}
		t.Cleanup(h.Close)

		ctx := t.Context()
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		user, err := h.SeedUserSession(ctx, "alice@example.com", "Alice", true)
		if err != nil {
			t.Fatalf("SeedUserSession: %v", err)
		}

		// Valid cookie with Better Auth `.signature` suffix should resolve cleanly.
		signedCookie := "cm_auth.session_token=" + user.SessionToken + ".fakesig12345"
		resp, body := h.DoWithCookie(t, http.MethodGet, "/api/profile", signedCookie, nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		var prof dto.GetProfileResponse
		DecodeJSON(t, body, &prof)
		if prof.Profile == nil || prof.Profile.ID != user.UserID {
			t.Fatalf("GET /api/profile: want user %s, got %+v", user.UserID, prof.Profile)
		}

		// Expired session must return 401 AND be deleted from auth_session on read.
		expired, err := h.SeedExpiredSession(ctx, "expired@example.com", "Expired User")
		if err != nil {
			t.Fatalf("SeedExpiredSession: %v", err)
		}
		expResp, expBody := h.DoWithCookie(t, http.MethodGet, "/api/profile", expired.CookieHeader, nil, nil)
		RequireErrorEnvelope(t, expResp, expBody, http.StatusUnauthorized, "unauthorized")

		// Spec 0011 canonical error envelopes across 400 / 404 / 422.
		badUUIDResp, badUUIDBody := h.DoJSON(t, http.MethodGet, "/api/cafes/not-a-uuid", nil, nil)
		RequireErrorEnvelope(t, badUUIDResp, badUUIDBody, http.StatusBadRequest, "invalid_request")

		missingResp, missingBody := h.DoJSON(t, http.MethodGet, "/api/cafes/11111111-1111-4111-8111-111111111111", nil, nil)
		RequireErrorEnvelope(t, missingResp, missingBody, http.StatusNotFound, "not_found")

		badNameResp, badNameBody := h.DoWithCookie(
			t,
			http.MethodPatch,
			"/api/profile",
			user.CookieHeader,
			map[string]any{"displayName": 12345},
			nil,
		)
		RequireErrorEnvelope(t, badNameResp, badNameBody, http.StatusUnprocessableEntity, "invalid_display_name")

		var remaining int
		if err := h.DB.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM auth_session WHERE token = $1`,
			expired.SessionToken,
		).Scan(&remaining); err != nil {
			t.Fatalf("query auth_session: %v", err)
		}
		if remaining != 0 {
			t.Fatalf("expected expired auth_session row to be deleted on read, found %d", remaining)
		}
	})

	t.Run("csrf_origin_mismatch_returns_403_forbidden_origin", func(t *testing.T) {
		h, err := NewHarness()
		if err != nil {
			t.Fatalf("NewHarness: %v", err)
		}
		t.Cleanup(h.Close)

		ctx := t.Context()
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		user, err := h.SeedUserSession(ctx, "csrf@example.com", "CSRF User", true)
		if err != nil {
			t.Fatalf("SeedUserSession: %v", err)
		}

		resp, body := h.DoWithCookie(
			t,
			http.MethodPatch,
			"/api/profile",
			user.CookieHeader,
			map[string]any{"display_name": "Evil"},
			map[string]string{"Origin": "https://evil.example.com"},
		)
		RequireErrorEnvelope(t, resp, body, http.StatusForbidden, "forbidden_origin")
	})

	t.Run("beta_gate_enforces_401_anon_and_403_with_expired_cookies", func(t *testing.T) {
		h, err := NewHarness(HarnessOptions{BetaMode: "true"})
		if err != nil {
			t.Fatalf("NewHarness(beta=true): %v", err)
		}
		t.Cleanup(h.Close)

		ctx := t.Context()
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		// Anonymous request to beta-gated optional-auth route -> 401 unauthorized.
		anonResp, anonBody := h.DoJSON(t, http.MethodGet, "/api/cafes?lat=35.68&lng=139.76", nil, nil)
		RequireStatus(t, anonResp, anonBody, http.StatusUnauthorized)

		// Authenticated user NOT in beta_allowlist -> 403 beta_not_allowed + expired cookies.
		deniedUser, err := h.SeedUserSession(ctx, "denied@example.com", "Denied", false)
		if err != nil {
			t.Fatalf("SeedUserSession(denied): %v", err)
		}
		deniedResp, deniedBody := h.DoWithCookie(
			t,
			http.MethodGet,
			"/api/cafes?lat=35.68&lng=139.76",
			deniedUser.CookieHeader+"; cm_viewer=v1",
			nil,
			nil,
		)
		RequireStatus(t, deniedResp, deniedBody, http.StatusForbidden)
		errMap := DecodeMap(t, deniedBody)
		if errMap["error"] != "beta_not_allowed" {
			t.Fatalf("expected error=beta_not_allowed, got %v", errMap)
		}
		setCookies := strings.Join(deniedResp.Header.Values("Set-Cookie"), "\n")
		if !strings.Contains(setCookies, "cm_auth.session_token=") || !strings.Contains(setCookies, "Max-Age=0") {
			t.Fatalf("expected expired session cookies on beta_not_allowed, got Set-Cookie=%q", setCookies)
		}

		// Allowlisted user -> 200 OK.
		allowedUser, err := h.SeedUserSession(ctx, "allowed@example.com", "Allowed", true)
		if err != nil {
			t.Fatalf("SeedUserSession(allowed): %v", err)
		}
		okResp, okBody := h.DoWithCookie(
			t,
			http.MethodGet,
			"/api/cafes?lat=35.68&lng=139.76",
			allowedUser.CookieHeader,
			nil,
			nil,
		)
		RequireStatus(t, okResp, okBody, http.StatusOK)

		// GET /api/session reports beta status directly (no BetaGateMiddleware):
		// 1) Anonymous -> 200, user=null, beta_enabled=true, beta_allowed=false, beta_reason=unauthenticated.
		sessAnonResp, sessAnonBody := h.DoJSON(t, http.MethodGet, "/api/session", nil, nil)
		RequireStatus(t, sessAnonResp, sessAnonBody, http.StatusOK)
		sessAnon := DecodeMap(t, sessAnonBody)
		if sessAnon["user"] != nil || sessAnon["beta_enabled"] != true || sessAnon["beta_allowed"] != false || sessAnon["beta_reason"] != "unauthenticated" {
			t.Fatalf("unexpected anonymous /api/session response: %v", sessAnon)
		}

		// 2) Denied user -> 200, beta_allowed=false, beta_reason=not_allowlisted + expired cookie.
		sessDeniedResp, sessDeniedBody := h.DoWithCookie(t, http.MethodGet, "/api/session", deniedUser.CookieHeader, nil, nil)
		RequireStatus(t, sessDeniedResp, sessDeniedBody, http.StatusOK)
		sessDenied := DecodeMap(t, sessDeniedBody)
		if sessDenied["beta_allowed"] != false || sessDenied["beta_reason"] != "not_allowlisted" {
			t.Fatalf("unexpected denied /api/session response: %v", sessDenied)
		}
		if !strings.Contains(strings.Join(sessDeniedResp.Header.Values("Set-Cookie"), "\n"), "Max-Age=0") {
			t.Fatalf("expected expired Set-Cookie on /api/session not_allowlisted")
		}

		// 3) Allowlisted user -> 200, beta_allowed=true, beta_reason=allowlisted.
		sessOKResp, sessOKBody := h.DoWithCookie(t, http.MethodGet, "/api/session", allowedUser.CookieHeader, nil, nil)
		RequireStatus(t, sessOKResp, sessOKBody, http.StatusOK)
		sessOK := DecodeMap(t, sessOKBody)
		if sessOK["beta_allowed"] != true || sessOK["beta_reason"] != "allowlisted" {
			t.Fatalf("unexpected allowlisted /api/session response: %v", sessOK)
		}

		// GET /api/config includes mapkit_configured boolean.
		cfgResp, cfgBody := h.DoJSON(t, http.MethodGet, "/api/config", nil, nil)
		RequireStatus(t, cfgResp, cfgBody, http.StatusOK)
		cfgMap := DecodeMap(t, cfgBody)
		if _, ok := cfgMap["mapkit_configured"].(bool); !ok {
			t.Fatalf("expected boolean mapkit_configured on /api/config, got %v", cfgMap)
		}
	})

	t.Run("rate_limit_429_and_retry_after", func(t *testing.T) {
		tmpDir := t.TempDir()
		rlPath := filepath.Join(tmpDir, "rate-limits.yaml")
		rlYAML := `
cafes-read:
  windowMs: 60000
  maxRequests: 30
cafes-write:
  windowMs: 60000
  maxRequests: 10
images:
  windowMs: 60000
  maxRequests: 10
places:
  windowMs: 60000
  maxRequests: 30
places-autocomplete:
  windowMs: 60000
  maxRequests: 120
search:
  - windowMs: 60000
    maxRequests: 30
profile-read:
  windowMs: 60000
  maxRequests: 30
profile-write:
  windowMs: 60000
  maxRequests: 10
profile-export:
  windowMs: 60000
  maxRequests: 5
identity-write:
  windowMs: 60000
  maxRequests: 10
onboarding:
  windowMs: 60000
  maxRequests: 10
heartbeat:
  windowMs: 60000
  maxRequests: 2
runtime-config:
  windowMs: 60000
  maxRequests: 30
health:
  windowMs: 60000
  maxRequests: 120
`
		if err := os.WriteFile(rlPath, []byte(rlYAML), 0o600); err != nil {
			t.Fatalf("write temp rate-limits.yaml: %v", err)
		}

		h, err := NewHarness(HarnessOptions{RateLimitsConfigPath: rlPath})
		if err != nil {
			t.Fatalf("NewHarness(tight rate limit): %v", err)
		}
		t.Cleanup(h.Close)

		ipHdr := map[string]string{"cf-connecting-ip": "203.0.113.42"}
		for i := 0; i < 2; i++ {
			resp, body := h.DoJSON(t, http.MethodGet, "/api/heartbeat", nil, ipHdr)
			RequireStatus(t, resp, body, http.StatusOK)
		}

		resp, body := h.DoJSON(t, http.MethodGet, "/api/heartbeat", nil, ipHdr)
		RequireErrorEnvelope(t, resp, body, http.StatusTooManyRequests, "rate_limited")
		if ra := resp.Header.Get("Retry-After"); ra == "" {
			t.Fatalf("expected Retry-After header on 429 response")
		}
	})

	t.Run("sliding_24h_session_refresh_emits_set_cookie_on_get_session", func(t *testing.T) {
		h, err := NewHarness()
		if err != nil {
			t.Fatalf("NewHarness: %v", err)
		}
		t.Cleanup(h.Close)

		ctx := t.Context()
		if err := h.MustTruncateAll(ctx); err != nil {
			t.Fatalf("MustTruncateAll: %v", err)
		}

		user, err := h.SeedUserSession(ctx, "refresh@example.com", "Refresh User", true)
		if err != nil {
			t.Fatalf("SeedUserSession: %v", err)
		}

		// Backdate updated_at by 25h so sliding 24h refresh triggers on next read.
		if _, err := h.DB.ExecContext(
			ctx,
			`UPDATE auth_session SET updated_at = $1 WHERE token = $2`,
			time.Now().UTC().Add(-25*time.Hour),
			user.SessionToken,
		); err != nil {
			t.Fatalf("backdate auth_session.updated_at: %v", err)
		}

		resp, body := h.DoWithCookie(t, http.MethodGet, "/api/session", user.CookieHeader, nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)

		setCookies := strings.Join(resp.Header.Values("Set-Cookie"), "\n")
		if !strings.Contains(setCookies, "cm_auth.session_token="+user.SessionToken) ||
			!strings.Contains(setCookies, "Max-Age=604800") ||
			!strings.Contains(setCookies, "HttpOnly") {
			t.Fatalf("expected refreshed Set-Cookie on GET /api/session, got %q", setCookies)
		}
	})
}
