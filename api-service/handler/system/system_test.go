package system_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/dal/model"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	handlersystem "coffeemode-api/handler/system"
	serviceauth "coffeemode-api/service/auth"
	servicesystem "coffeemode-api/service/system"
	"coffeemode-api/util"
)

type fakeRepo struct {
	pingErr error
	rows    []model.RuntimeConfig
	listErr error
}

func (f *fakeRepo) Ping(_ context.Context) error { return f.pingErr }

func (f *fakeRepo) ListActiveRuntimeConfig(_ context.Context, _ []string) ([]model.RuntimeConfig, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.rows, nil
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func TestSystemHandlers(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	t.Run("Ping returns pong", func(t *testing.T) {
		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Ping)(context.Background(), c)

		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "pong", body["message"])
	})

	t.Run("Health GET and HEAD match web contract", func(t *testing.T) {
		svc := servicesystem.NewService(&fakeRepo{}, fixedClock{now: now}, "1.2.3", "staging")
		handlersystem.SetService(svc)
		t.Cleanup(func() { handlersystem.SetService(nil) })

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Health)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, true, body["ok"])
		assert.Equal(t, "1.2.3", body["version"])
		assert.Equal(t, "2026-06-15T12:00:00Z", body["boot_time"])

		cHead := app.NewContext(0)
		handlersystem.HealthHead(context.Background(), cHead)
		assert.Equal(t, http.StatusOK, cHead.Response.StatusCode())
		assert.Empty(t, cHead.Response.Body())
	})

	t.Run("Heartbeat 200 when DB is up", func(t *testing.T) {
		svc := servicesystem.NewService(&fakeRepo{}, fixedClock{now: now}, "1.2.3", "production")
		handlersystem.SetService(svc)
		t.Cleanup(func() { handlersystem.SetService(nil) })

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Heartbeat)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, true, body["ok"])
		assert.Equal(t, "production", body["env"])
		assert.Equal(t, "1.2.3", body["version"])
		assert.Equal(t, "up", body["db"])
		assert.Equal(t, "2026-06-15T12:00:00Z", body["ts"])
	})

	t.Run("Heartbeat 503 db_unavailable when DB fails", func(t *testing.T) {
		svc := servicesystem.NewService(&fakeRepo{pingErr: errors.New("conn refused")}, fixedClock{now: now}, "1.2.3", "production")
		handlersystem.SetService(svc)
		t.Cleanup(func() { handlersystem.SetService(nil) })

		ctx := meta.WithRequestID(context.Background(), "req-hb-503")
		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Heartbeat)(ctx, c)
		assert.Equal(t, http.StatusServiceUnavailable, c.Response.StatusCode())

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "db_unavailable", body["error"])
		assert.Equal(t, "database unavailable", body["message"])
		assert.Equal(t, "req-hb-503", body["request_id"])
	})

	t.Run("Config filters expired and invalid banners and sets Cache-Control", func(t *testing.T) {
		rawBanners := []byte(`[
			{"id":"live-1","kind":"maintenance","text":{"en":"Maintenance tonight"},"expiresAt":"2026-06-16T00:00:00Z"},
			{"id":"expired-1","kind":"outage","text":{"en":"Old"},"expiresAt":"2026-06-14T00:00:00Z"},
			{"id":"bad-kind","kind":"promo","text":{"en":"No promos"}},
			{"id":"bad-text","kind":"feature","text":{"en":""}}
		]`)
		svc := servicesystem.NewService(&fakeRepo{
			rows: []model.RuntimeConfig{{Key: "banners", Value: rawBanners}},
		}, fixedClock{now: now}, "1.2.3", "production")
		handlersystem.SetService(svc)
		t.Cleanup(func() { handlersystem.SetService(nil) })

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Config)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Equal(t, "public, s-maxage=60, stale-while-revalidate=300", string(c.Response.Header.Peek("Cache-Control")))

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		banners, ok := body["banners"].([]any)
		require.True(t, ok)
		require.Len(t, banners, 1)
		first, ok := banners[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "live-1", first["id"])
		assert.Equal(t, false, body["mapkit_configured"])
	})

	t.Run("Config reports mapkit_configured true when MapKit client is configured", func(t *testing.T) {
		svc := servicesystem.NewService(&fakeRepo{}, fixedClock{now: now}, "1.2.3", "production", fakeMapKit{configured: true})
		handlersystem.SetService(svc)
		t.Cleanup(func() { handlersystem.SetService(nil) })

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Config)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, true, body["mapkit_configured"])
	})
}

type fakeMapKit struct{ configured bool }

func (f fakeMapKit) GetToken(_ context.Context) (string, error) { return "", nil }
func (f fakeMapKit) IsConfigured() bool                         { return f.configured }

type fakeSessionAuthSvc struct {
	serviceauth.Service
	resp *dto.SessionResponse
	err  error
}

func (f *fakeSessionAuthSvc) InspectSession(_ context.Context, _ *util.AuthContext, _ bool) (*dto.SessionResponse, error) {
	return f.resp, f.err
}

func TestSessionHandler(t *testing.T) {
	t.Run("open anonymous returns user null and beta_reason open", func(t *testing.T) {
		handlersystem.SetAuthService(&fakeSessionAuthSvc{
			resp: &dto.SessionResponse{
				User:        nil,
				BetaEnabled: false,
				BetaAllowed: true,
				BetaReason:  dto.BetaReasonOpen,
			},
		})
		handlersystem.SetBetaEnabledFunc(func() bool { return false })
		t.Cleanup(func() {
			handlersystem.SetAuthService(nil)
			handlersystem.SetBetaEnabledFunc(nil)
		})

		c := app.NewContext(0)
		handlercore.WrapCustomHandler(handlersystem.Session)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Equal(t, "no-store, private", string(c.Response.Header.Peek("Cache-Control")))
		assert.Equal(t, "Cookie", string(c.Response.Header.Peek("Vary")))

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Nil(t, body["user"])
		assert.Equal(t, false, body["beta_enabled"])
		assert.Equal(t, true, body["beta_allowed"])
		assert.Equal(t, "open", body["beta_reason"])
	})

	t.Run("not_allowlisted expires session cookies and returns 200", func(t *testing.T) {
		email := "denied@example.com"
		handlersystem.SetAuthService(&fakeSessionAuthSvc{
			resp: &dto.SessionResponse{
				User:        &dto.SessionUser{ID: "u-1", Email: &email},
				BetaEnabled: true,
				BetaAllowed: false,
				BetaReason:  dto.BetaReasonNotAllowlisted,
			},
		})
		handlersystem.SetBetaEnabledFunc(func() bool { return true })
		t.Cleanup(func() {
			handlersystem.SetAuthService(nil)
			handlersystem.SetBetaEnabledFunc(nil)
		})

		c := app.NewContext(0)
		c.Request.Header.Set("Cookie", "cm_auth.session_token=tok123")
		handlercore.WrapCustomHandler(handlersystem.Session)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Header.Peek("Set-Cookie")), "Max-Age=0")

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, true, body["beta_enabled"])
		assert.Equal(t, false, body["beta_allowed"])
		assert.Equal(t, "not_allowlisted", body["beta_reason"])
	})
}
