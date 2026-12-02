//go:build integration

package integration

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"math/big"
	"net/http"
	"strings"
	"testing"

	"coffeemode-api/dto"
)

func TestS0_Boot(t *testing.T) {
	h, err := NewHarness()
	if err != nil {
		t.Fatalf("NewHarness: %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	t.Run("ping", func(t *testing.T) {
		resp, body := h.DoJSON(t, http.MethodGet, "/ping", nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		var out dto.PingResponse
		DecodeJSON(t, body, &out)
		if out.Message != "pong" {
			t.Fatalf("GET /ping: want message=pong, got %q", out.Message)
		}
	})

	t.Run("metrics", func(t *testing.T) {
		resp, body := h.DoJSON(t, http.MethodGet, "/metrics", nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		text := string(body)
		if !strings.Contains(text, "coffeemode") {
			t.Fatalf("GET /metrics: expected coffeemode metrics prefix, got %q", text[:min(len(text), 400)])
		}
	})

	t.Run("health_get_and_head", func(t *testing.T) {
		resp, body := h.DoJSON(t, http.MethodGet, "/api/health", nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		var out dto.HealthResponse
		DecodeJSON(t, body, &out)
		if !out.OK || out.BootTime == "" {
			t.Fatalf("GET /api/health: unexpected payload %+v", out)
		}

		headResp, headBody := h.DoJSON(t, http.MethodHead, "/api/health", nil, nil)
		RequireStatus(t, headResp, headBody, http.StatusOK)
		if len(headBody) != 0 {
			t.Fatalf("HEAD /api/health: expected empty body, got %d bytes", len(headBody))
		}
	})

	t.Run("heartbeat_real_db", func(t *testing.T) {
		resp, body := h.DoJSON(t, http.MethodGet, "/api/heartbeat", nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		var out dto.HeartbeatResponse
		DecodeJSON(t, body, &out)
		if !out.OK || out.DB != "up" || out.TS == "" {
			t.Fatalf("GET /api/heartbeat: unexpected payload %+v", out)
		}
	})

	t.Run("runtime_config_banner_and_cache_control", func(t *testing.T) {
		bannerJSON := `[{"id":"maint-1","kind":"maintenance","text":{"en":"Scheduled maintenance","zh":"计划维护"}}]`
		if _, err := h.DB.ExecContext(
			ctx,
			`INSERT INTO runtime_config (key, value) VALUES ('banners', $1::jsonb)
			 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
			bannerJSON,
		); err != nil {
			t.Fatalf("insert runtime_config: %v", err)
		}

		resp, body := h.DoJSON(t, http.MethodGet, "/api/config", nil, nil)
		RequireStatus(t, resp, body, http.StatusOK)
		if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "s-maxage=") {
			t.Fatalf("GET /api/config: expected Cache-Control with s-maxage, got %q", cc)
		}
		var out dto.RuntimeConfigResponse
		DecodeJSON(t, body, &out)
		if len(out.Banners) != 1 || out.Banners[0].ID != "maint-1" || out.Banners[0].Kind != "maintenance" {
			t.Fatalf("GET /api/config: unexpected banners %+v", out.Banners)
		}
		if out.MapKitConfigured {
			t.Fatalf("GET /api/config: expected mapkit_configured=false when unconfigured")
		}
	})

	t.Run("mapkit_token_unauth_and_unconfigured", func(t *testing.T) {
		unauthResp, unauthBody := h.DoJSON(t, http.MethodGet, "/api/mapkit-token", nil, nil)
		RequireErrorEnvelope(t, unauthResp, unauthBody, http.StatusUnauthorized, "unauthorized")

		user, err := h.SeedUserSession(ctx, "mapkit-unconf@example.com", "MapKit User", true)
		if err != nil {
			t.Fatalf("SeedUserSession: %v", err)
		}
		resp, body := h.DoWithCookie(t, http.MethodGet, "/api/mapkit-token", user.CookieHeader, nil, nil)
		RequireErrorEnvelope(t, resp, body, http.StatusServiceUnavailable, "mapkit_not_configured")
	})
}

func TestS0_MapKitConfigured(t *testing.T) {
	privPEM, pubKey := GenerateTestMapKitKey(t)
	h, err := NewHarness(HarnessOptions{
		MapKitTeamID:     "TESTTEAM12",
		MapKitKeyID:      "TESTKEY123",
		MapKitPrivateKey: privPEM,
		MapKitOrigin:     "https://cafemood.co",
	})
	if err != nil {
		t.Fatalf("NewHarness(mapkit): %v", err)
	}
	t.Cleanup(h.Close)

	ctx := t.Context()
	if err := h.MustTruncateAll(ctx); err != nil {
		t.Fatalf("MustTruncateAll: %v", err)
	}

	// /api/config reports mapkit_configured: true.
	cfgResp, cfgBody := h.DoJSON(t, http.MethodGet, "/api/config", nil, nil)
	RequireStatus(t, cfgResp, cfgBody, http.StatusOK)
	var cfgOut dto.RuntimeConfigResponse
	DecodeJSON(t, cfgBody, &cfgOut)
	if !cfgOut.MapKitConfigured {
		t.Fatalf("GET /api/config: expected mapkit_configured=true when configured")
	}

	// Unauthenticated GET /api/mapkit-token -> 401.
	unauthResp, unauthBody := h.DoJSON(t, http.MethodGet, "/api/mapkit-token", nil, nil)
	RequireErrorEnvelope(t, unauthResp, unauthBody, http.StatusUnauthorized, "unauthorized")

	// Authenticated GET /api/mapkit-token -> 200 with valid ES256 JWT.
	user, err := h.SeedUserSession(ctx, "mapkit-ok@example.com", "MapKit Signed", true)
	if err != nil {
		t.Fatalf("SeedUserSession: %v", err)
	}
	tokResp, tokBody := h.DoWithCookie(t, http.MethodGet, "/api/mapkit-token", user.CookieHeader, nil, nil)
	RequireStatus(t, tokResp, tokBody, http.StatusOK)
	var tokOut dto.MapKitTokenResponse
	DecodeJSON(t, tokBody, &tokOut)
	verifyES256MapKitJWT(t, tokOut.Token, pubKey, "TESTTEAM12", "TESTKEY123", "https://cafemood.co")
}

func verifyES256MapKitJWT(
	t *testing.T,
	token string,
	pubKey *ecdsa.PublicKey,
	wantTeamID, wantKeyID, wantOrigin string,
) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid JWT format: got %d segments", len(parts))
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode JWT header: %v", err)
	}
	hdr := DecodeMap(t, hdrRaw)
	if hdr["alg"] != "ES256" || hdr["kid"] != wantKeyID || hdr["typ"] != "JWT" {
		t.Fatalf("unexpected JWT header: %v", hdr)
	}

	payRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode JWT payload: %v", err)
	}
	pay := DecodeMap(t, payRaw)
	if pay["iss"] != wantTeamID || pay["scope"] != "mapkit_js" || pay["origin"] != wantOrigin {
		t.Fatalf("unexpected JWT payload: %v", pay)
	}

	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigRaw) != 64 {
		t.Fatalf("decode JWT signature: err=%v len=%d", err, len(sigRaw))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sigRaw[:32])
	s := new(big.Int).SetBytes(sigRaw[32:])
	if !ecdsa.Verify(pubKey, digest[:], r, s) {
		t.Fatal("ES256 JWT signature verification failed")
	}
}
