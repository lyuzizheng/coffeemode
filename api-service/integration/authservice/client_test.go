package authservice_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/integration/authservice"
)

func TestAuthServiceClientSignOut(t *testing.T) {
	t.Parallel()

	t.Run("returns ErrNotConfigured when baseURL is empty", func(t *testing.T) {
		t.Parallel()
		client := authservice.NewClient("", nil)
		resp, err := client.SignOut(context.Background(), authservice.SignOutRequest{})
		assert.Nil(t, resp)
		assert.ErrorIs(t, err, authservice.ErrNotConfigured)
	})

	t.Run("forwards headers and returns Set-Cookie values on 200", func(t *testing.T) {
		t.Parallel()

		var gotMethod, gotPath, gotCookie, gotOrigin, gotIP, gotUA string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotCookie = r.Header.Get("Cookie")
			gotOrigin = r.Header.Get("Origin")
			gotIP = r.Header.Get("cf-connecting-ip")
			gotUA = r.Header.Get("User-Agent")
			w.Header().Add("Set-Cookie", "cm_auth.session_token=; Path=/; Max-Age=0; HttpOnly")
			w.Header().Add("Set-Cookie", "cm_viewer=; Path=/; Max-Age=0")
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		client := authservice.NewClient(srv.URL+"/", srv.Client())
		resp, err := client.SignOut(context.Background(), authservice.SignOutRequest{
			CookieHeader: "cm_auth.session_token=abc.sig",
			Origin:       "https://cafemood.app",
			ClientIP:     "203.0.113.10",
			UserAgent:    "CoffeeModeTest/1.0",
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.MethodPost, gotMethod)
		assert.Equal(t, "/api/auth/sign-out", gotPath)
		assert.Equal(t, "cm_auth.session_token=abc.sig", gotCookie)
		assert.Equal(t, "https://cafemood.app", gotOrigin)
		assert.Equal(t, "203.0.113.10", gotIP)
		assert.Equal(t, "CoffeeModeTest/1.0", gotUA)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Len(t, resp.SetCookies, 2)
	})

	t.Run("returns ErrUpstreamStatus on 5xx", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer srv.Close()

		client := authservice.NewClient(srv.URL, srv.Client())
		resp, err := client.SignOut(context.Background(), authservice.SignOutRequest{})
		assert.ErrorIs(t, err, authservice.ErrUpstreamStatus)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	})
}
