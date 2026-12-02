package turnstile_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"coffeemode-api/integration/turnstile"
)

func TestClient_Verify(t *testing.T) {
	t.Parallel()

	t.Run("unconfigured outside prod allows", func(t *testing.T) {
		t.Parallel()
		c := turnstile.NewClient(turnstile.Config{IsProduction: false}, nil)
		res := c.Verify(context.Background(), "", "", turnstile.ActionPlacesResolve)
		assert.True(t, res.OK)
	})

	t.Run("unconfigured in prod fails closed", func(t *testing.T) {
		t.Parallel()
		c := turnstile.NewClient(turnstile.Config{IsProduction: true}, nil)
		res := c.Verify(context.Background(), "tok", "", turnstile.ActionPlacesResolve)
		assert.False(t, res.OK)
		assert.Equal(t, turnstile.CodeNotConfigured, res.Code)
	})

	t.Run("missing or oversized token fails", func(t *testing.T) {
		t.Parallel()
		c := turnstile.NewClient(turnstile.Config{SecretKey: "sec"}, nil)
		resEmpty := c.Verify(context.Background(), "", "", turnstile.ActionPlacesResolve)
		assert.False(t, resEmpty.OK)
		assert.Equal(t, turnstile.CodeRequired, resEmpty.Code)

		resLong := c.Verify(context.Background(), strings.Repeat("a", 2049), "", turnstile.ActionPlacesResolve)
		assert.False(t, resLong.OK)
		assert.Equal(t, turnstile.CodeRequired, resLong.Code)
	})

	cases := []struct {
		name       string
		statusCode int
		body       string
		wantOK     bool
		wantCode   string
	}{
		{
			name:       "valid token and matching hostname",
			statusCode: http.StatusOK,
			body:       `{"success":true,"action":"places-resolve","hostname":"coffeemode.app"}`,
			wantOK:     true,
		},
		{
			name:       "action mismatch rejects",
			statusCode: http.StatusOK,
			body:       `{"success":true,"action":"other-action","hostname":"coffeemode.app"}`,
			wantOK:     false,
			wantCode:   turnstile.CodeRejected,
		},
		{
			name:       "foreign hostname rejects",
			statusCode: http.StatusOK,
			body:       `{"success":true,"action":"places-resolve","hostname":"evil.example"}`,
			wantOK:     false,
			wantCode:   turnstile.CodeRejected,
		},
		{
			name:       "success false rejects",
			statusCode: http.StatusOK,
			body:       `{"success":false,"action":"places-resolve","hostname":"coffeemode.app"}`,
			wantOK:     false,
			wantCode:   turnstile.CodeRejected,
		},
		{
			name:       "upstream 500 fails closed unavailable",
			statusCode: http.StatusInternalServerError,
			body:       `internal error`,
			wantOK:     false,
			wantCode:   turnstile.CodeUnavailable,
		},
		{
			name:       "invalid json fails closed unavailable",
			statusCode: http.StatusOK,
			body:       `not-json`,
			wantOK:     false,
			wantCode:   turnstile.CodeUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gotRemoteIP string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				gotRemoteIP = r.FormValue("remoteip")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := turnstile.NewClient(turnstile.Config{
				SecretKey:     "secret-key",
				IsProduction:  true,
				SiteURL:       "https://coffeemode.app",
				SiteverifyURL: srv.URL,
			}, srv.Client())

			res := c.Verify(context.Background(), "valid-token", "203.0.113.5", turnstile.ActionPlacesResolve)
			assert.Equal(t, tc.wantOK, res.OK)
			assert.Equal(t, tc.wantCode, res.Code)
			assert.Equal(t, "203.0.113.5", gotRemoteIP)
		})
	}
}
