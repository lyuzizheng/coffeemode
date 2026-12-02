//go:build integration

package integration

import (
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
	})
}
