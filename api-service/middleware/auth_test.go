package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/dto"
	"coffeemode-api/middleware"
	"coffeemode-api/util"
)

type fakeAuthService struct {
	authCtx    *util.AuthContext
	resolveErr error
	lastToken  string
	allowed    bool
	betaErr    error
	lastEmail  string
}

func (f *fakeAuthService) ResolveSession(_ context.Context, rawCookieToken string) (*util.AuthContext, error) {
	f.lastToken = rawCookieToken
	if f.resolveErr != nil {
		return nil, f.resolveErr
	}
	return f.authCtx, nil
}

func (f *fakeAuthService) IsBetaAllowed(_ context.Context, email string) (bool, error) {
	f.lastEmail = email
	if f.betaErr != nil {
		return false, f.betaErr
	}
	return f.allowed, nil
}

func (f *fakeAuthService) DeleteSession(_ context.Context, _ string) error {
	return nil
}

func (f *fakeAuthService) InspectSession(_ context.Context, _ *util.AuthContext, _ bool) (*dto.SessionResponse, error) {
	return &dto.SessionResponse{BetaAllowed: true, BetaReason: dto.BetaReasonOpen}, nil
}

func TestAuthMiddleware(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		cookieHeader   string
		svc            *fakeAuthService
		wantStatus     int
		wantErrorCode  string
		wantNextCalled bool
		wantUserID     string
		wantTokenSeen  string
	}{
		{
			name:           "missing cookie returns 401 unauthorized",
			cookieHeader:   "",
			svc:            &fakeAuthService{},
			wantStatus:     http.StatusUnauthorized,
			wantErrorCode:  "unauthorized",
			wantNextCalled: false,
		},
		{
			name:         "standard session cookie authenticates",
			cookieHeader: "cm_auth.session_token=tok1.sig",
			svc: &fakeAuthService{
				authCtx: &util.AuthContext{UserID: "u-1", Email: "a@example.com"},
			},
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
			wantUserID:     "u-1",
			wantTokenSeen:  "tok1.sig",
		},
		{
			name:         "__Secure- session cookie takes precedence",
			cookieHeader: "cm_auth.session_token=http.sig; __Secure-cm_auth.session_token=https.sig",
			svc: &fakeAuthService{
				authCtx: &util.AuthContext{UserID: "u-2", Email: "b@example.com"},
			},
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
			wantUserID:     "u-2",
			wantTokenSeen:  "https.sig",
		},
		{
			name:           "expired/unknown session returns 401",
			cookieHeader:   "cm_auth.session_token=stale.sig",
			svc:            &fakeAuthService{authCtx: nil},
			wantStatus:     http.StatusUnauthorized,
			wantErrorCode:  "unauthorized",
			wantNextCalled: false,
			wantTokenSeen:  "stale.sig",
		},
		{
			name:           "DB error returns 401",
			cookieHeader:   "cm_auth.session_token=tok.sig",
			svc:            &fakeAuthService{resolveErr: errors.New("db down")},
			wantStatus:     http.StatusUnauthorized,
			wantErrorCode:  "unauthorized",
			wantNextCalled: false,
			wantTokenSeen:  "tok.sig",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := app.NewContext(0)
			if tc.cookieHeader != "" {
				c.Request.Header.Set("Cookie", tc.cookieHeader)
			}

			var nextCalled bool
			var gotCtxAuth *util.AuthContext
			c.SetHandlers(app.HandlersChain{
				middleware.NewAuthMiddleware(tc.svc),
				func(ctx context.Context, c *app.RequestContext) {
					nextCalled = true
					gotCtxAuth = util.GetAuthContext(ctx)
					c.Status(http.StatusOK)
				},
			})

			ctx := meta.WithRequestID(context.Background(), "req-auth-1")
			c.Next(ctx)

			assert.Equal(t, tc.wantNextCalled, nextCalled)
			assert.Equal(t, tc.wantStatus, c.Response.StatusCode())
			assert.Equal(t, tc.wantTokenSeen, tc.svc.lastToken)

			if tc.wantErrorCode != "" {
				body, err := util.UnmarshalToMap(c.Response.Body())
				require.NoError(t, err)
				assert.Equal(t, tc.wantErrorCode, body["error"])
				assert.Equal(t, "req-auth-1", body["request_id"])
			}
			if tc.wantUserID != "" {
				require.NotNil(t, gotCtxAuth)
				assert.Equal(t, tc.wantUserID, gotCtxAuth.UserID)
				require.NotNil(t, util.CtxGetAuthContext(c))
				assert.Equal(t, tc.wantUserID, util.CtxGetAuthContext(c).UserID)
			}
		})
	}
}

func TestOptionalAuthMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("missing cookie passes through with nil AuthContext", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.NewOptionalAuthMiddleware(&fakeAuthService{}),
			func(ctx context.Context, c *app.RequestContext) {
				nextCalled = true
				assert.Nil(t, util.GetAuthContext(ctx))
				assert.Nil(t, util.CtxGetAuthContext(c))
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.True(t, nextCalled)
	})

	t.Run("DB error degrades gracefully to nil AuthContext", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		c.Request.Header.Set("Cookie", "cm_auth.session_token=tok.sig")
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.NewOptionalAuthMiddleware(&fakeAuthService{resolveErr: errors.New("db blip")}),
			func(ctx context.Context, c *app.RequestContext) {
				nextCalled = true
				assert.Nil(t, util.GetAuthContext(ctx))
				assert.Nil(t, util.CtxGetAuthContext(c))
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.True(t, nextCalled)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
	})

	t.Run("valid cookie populates AuthContext", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		c.Request.Header.Set("Cookie", "__Secure-cm_auth.session_token=live.sig")
		svc := &fakeAuthService{authCtx: &util.AuthContext{UserID: "u-99", Email: "u99@example.com"}}
		var gotUserID string
		c.SetHandlers(app.HandlersChain{
			middleware.NewOptionalAuthMiddleware(svc),
			func(ctx context.Context, c *app.RequestContext) {
				if ac := util.GetAuthContext(ctx); ac != nil {
					gotUserID = ac.UserID
				}
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.Equal(t, "u-99", gotUserID)
		assert.Equal(t, "u-99", util.CtxGetAuthContext(c).UserID)
	})
}
