package middleware_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/middleware"
	"coffeemode-api/util"
)

func TestOriginMiddleware(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		method         string
		host           string
		headers        map[string]string
		siteURL        string
		allowedHosts   []string
		wantStatus     int
		wantNextCalled bool
	}{
		{
			name:           "GET bypasses origin check even with cross-site header",
			method:         http.MethodGet,
			host:           "cafemood.app",
			headers:        map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.test"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "POST with Sec-Fetch-Site cross-site rejected 403",
			method:         http.MethodPost,
			host:           "cafemood.app",
			headers:        map[string]string{"Sec-Fetch-Site": "cross-site"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusForbidden,
			wantNextCalled: false,
		},
		{
			name:           "POST with matching Host Origin allowed",
			method:         http.MethodPost,
			host:           "cafemood.app",
			headers:        map[string]string{"Origin": "https://cafemood.app"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "POST with allowlisted Origin allowed",
			method:         http.MethodPost,
			host:           "api.cafemood.app",
			headers:        map[string]string{"Origin": "https://staging.cafemood.app"},
			siteURL:        "https://cafemood.app",
			allowedHosts:   []string{"staging.cafemood.app"},
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "POST with evil Origin rejected even if X-Forwarded-Host forged",
			method:         http.MethodPost,
			host:           "cafemood.app",
			headers:        map[string]string{"Origin": "https://evil.test", "X-Forwarded-Host": "evil.test"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusForbidden,
			wantNextCalled: false,
		},
		{
			name:           "PATCH with matching Referer fallback allowed",
			method:         http.MethodPatch,
			host:           "cafemood.app",
			headers:        map[string]string{"Referer": "https://cafemood.app/profile"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "DELETE with evil Referer rejected 403",
			method:         http.MethodDelete,
			host:           "cafemood.app",
			headers:        map[string]string{"Referer": "https://evil.test/csrf"},
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusForbidden,
			wantNextCalled: false,
		},
		{
			name:           "POST without Origin or Referer allowed (non-browser API client)",
			method:         http.MethodPost,
			host:           "cafemood.app",
			siteURL:        "https://cafemood.app",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "POST with localhost Origin allowed when no siteURL configured",
			method:         http.MethodPost,
			host:           "api.internal:8080",
			headers:        map[string]string{"Origin": "http://localhost:3000"},
			siteURL:        "",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := app.NewContext(0)
			c.Request.Header.SetMethod(tc.method)
			c.Request.SetHost(tc.host)
			for k, v := range tc.headers {
				c.Request.Header.Set(k, v)
			}

			var nextCalled bool
			c.SetHandlers(app.HandlersChain{
				middleware.NewOriginMiddleware(tc.siteURL, tc.allowedHosts),
				func(_ context.Context, c *app.RequestContext) {
					nextCalled = true
					c.Status(http.StatusOK)
				},
			})

			ctx := meta.WithRequestID(context.Background(), "req-origin-1")
			c.Next(ctx)

			assert.Equal(t, tc.wantNextCalled, nextCalled)
			assert.Equal(t, tc.wantStatus, c.Response.StatusCode())
			if tc.wantStatus == http.StatusForbidden {
				body, err := util.UnmarshalToMap(c.Response.Body())
				require.NoError(t, err)
				assert.Equal(t, "forbidden_origin", body["error"])
				assert.Equal(t, "req-origin-1", body["request_id"])
			}
		})
	}
}
