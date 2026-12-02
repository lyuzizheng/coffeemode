package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dalauth "coffeemode-api/dal/auth"
	"coffeemode-api/dto"
	serviceauth "coffeemode-api/service/auth"
	"coffeemode-api/util"
	"coffeemode-api/util/async"
)

type fakeAuthRepo struct {
	mu                 sync.Mutex
	session            *dalauth.SessionRecord
	findErr            error
	lastFoundToken     string
	deletedIDs         []string
	deleteIDErr        error
	deletedTokens      []string
	deleteTokenErr     error
	refreshedIDs       []string
	refreshedExpiries  []time.Time
	refreshErr         error
	betaAllowed        bool
	betaErr            error
	lastBetaEmailQuery string
}

func (f *fakeAuthRepo) FindSessionByToken(_ context.Context, token string) (dalauth.SessionRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastFoundToken = token
	if f.findErr != nil {
		return dalauth.SessionRecord{}, false, f.findErr
	}
	if f.session == nil {
		return dalauth.SessionRecord{}, false, nil
	}
	return *f.session, true, nil
}

func (f *fakeAuthRepo) DeleteSessionByID(_ context.Context, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedIDs = append(f.deletedIDs, sessionID)
	return f.deleteIDErr
}

func (f *fakeAuthRepo) DeleteSessionByToken(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedTokens = append(f.deletedTokens, token)
	return f.deleteTokenErr
}

func (f *fakeAuthRepo) RefreshSessionExpiry(_ context.Context, sessionID string, expiresAt time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshedIDs = append(f.refreshedIDs, sessionID)
	f.refreshedExpiries = append(f.refreshedExpiries, expiresAt)
	if f.refreshErr != nil {
		return false, f.refreshErr
	}
	return true, nil
}

func (f *fakeAuthRepo) IsBetaEmailAllowed(_ context.Context, email string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBetaEmailQuery = email
	if f.betaErr != nil {
		return false, f.betaErr
	}
	return f.betaAllowed, nil
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func TestStripTokenSignature(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: ""},
		{name: "whitespace", raw: "   ", want: ""},
		{name: "plain token without dot", raw: "opaque-token-123", want: "opaque-token-123"},
		{name: "signed token", raw: "opaque-token-123.base64Sig==", want: "opaque-token-123"},
		{name: "percent encoded signed token with plus", raw: "tok%2B123.sig%2B%2F%3D", want: "tok+123"},
		{name: "leading dot kept", raw: ".onlysig", want: ".onlysig"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, serviceauth.StripTokenSignature(tc.raw))
		})
	}
}

func TestResolveSession(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	t.Run("empty token returns ErrSessionNotFound without querying DB", func(t *testing.T) {
		repo := &fakeAuthRepo{}
		svc := serviceauth.NewService(repo, fixedClock{now: now})

		authCtx, err := svc.ResolveSession(context.Background(), "   ")
		assert.ErrorIs(t, err, serviceauth.ErrSessionNotFound)
		assert.Nil(t, authCtx)
		assert.Empty(t, repo.lastFoundToken)
	})

	t.Run("live session within updateAge returns AuthContext without refresh", func(t *testing.T) {
		repo := &fakeAuthRepo{
			session: &dalauth.SessionRecord{
				ID:        "sess-1",
				UserID:    "user-1",
				Email:     "alice@example.com",
				Name:      "Alice",
				Image:     "https://img.example.com/a.webp",
				ExpiresAt: now.Add(48 * time.Hour),
				UpdatedAt: now.Add(-12 * time.Hour),
			},
		}
		svc := serviceauth.NewService(repo, fixedClock{now: now})

		authCtx, err := svc.ResolveSession(context.Background(), "rawtok.sigValue==")
		require.NoError(t, err)
		require.NotNil(t, authCtx)
		assert.Equal(t, "rawtok", repo.lastFoundToken)
		assert.Equal(t, "user-1", authCtx.UserID)
		assert.Equal(t, "alice@example.com", authCtx.Email)
		assert.Equal(t, "Alice", authCtx.Name)
		assert.Equal(t, "sess-1", authCtx.SessionID)
		assert.Empty(t, repo.refreshedIDs)
	})

	t.Run("live session past 24h updateAge triggers sliding 7-day refresh", func(t *testing.T) {
		repo := &fakeAuthRepo{
			session: &dalauth.SessionRecord{
				ID:        "sess-2",
				UserID:    "user-2",
				Email:     "bob@example.com",
				Name:      "Bob",
				ExpiresAt: now.Add(72 * time.Hour),
				UpdatedAt: now.Add(-25 * time.Hour),
			},
		}
		svc := serviceauth.NewService(repo, fixedClock{now: now})

		authCtx, err := svc.ResolveSession(context.Background(), "tok2.sig")
		require.NoError(t, err)
		require.NotNil(t, authCtx)
		async.WaitForPending()

		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Equal(t, []string{"sess-2"}, repo.refreshedIDs)
		require.Len(t, repo.refreshedExpiries, 1)
		assert.Equal(t, now.Add(serviceauth.SessionExpiresIn), repo.refreshedExpiries[0])
	})

	t.Run("expired session is deleted on read and returns ErrSessionNotFound", func(t *testing.T) {
		repo := &fakeAuthRepo{
			session: &dalauth.SessionRecord{
				ID:        "sess-expired",
				UserID:    "user-3",
				Email:     "old@example.com",
				ExpiresAt: now.Add(-1 * time.Second),
				UpdatedAt: now.Add(-48 * time.Hour),
			},
		}
		svc := serviceauth.NewService(repo, fixedClock{now: now})

		authCtx, err := svc.ResolveSession(context.Background(), "expired.sig")
		assert.ErrorIs(t, err, serviceauth.ErrSessionNotFound)
		assert.Nil(t, authCtx)
		assert.Equal(t, []string{"sess-expired"}, repo.deletedIDs)
	})

	t.Run("DB error propagates", func(t *testing.T) {
		repo := &fakeAuthRepo{findErr: errors.New("db down")}
		svc := serviceauth.NewService(repo, fixedClock{now: now})

		authCtx, err := svc.ResolveSession(context.Background(), "tok.sig")
		assert.Nil(t, authCtx)
		assert.Error(t, err)
	})
}

func TestIsBetaAllowedAndDeleteSession(t *testing.T) {
	t.Parallel()

	t.Run("blank email returns false without DB query", func(t *testing.T) {
		t.Parallel()
		repo := &fakeAuthRepo{betaAllowed: true}
		svc := serviceauth.NewService(repo, nil)

		allowed, err := svc.IsBetaAllowed(context.Background(), "   ")
		require.NoError(t, err)
		assert.False(t, allowed)
		assert.Empty(t, repo.lastBetaEmailQuery)
	})

	t.Run("normalizes email before querying DB", func(t *testing.T) {
		t.Parallel()
		repo := &fakeAuthRepo{betaAllowed: true}
		svc := serviceauth.NewService(repo, nil)

		allowed, err := svc.IsBetaAllowed(context.Background(), "  Alice@Example.COM ")
		require.NoError(t, err)
		assert.True(t, allowed)
		assert.Equal(t, "alice@example.com", repo.lastBetaEmailQuery)
	})

	t.Run("DeleteSession strips signature and deletes by token", func(t *testing.T) {
		t.Parallel()
		repo := &fakeAuthRepo{}
		svc := serviceauth.NewService(repo, nil)

		err := svc.DeleteSession(context.Background(), "tok-del.sig123")
		require.NoError(t, err)
		assert.Equal(t, []string{"tok-del"}, repo.deletedTokens)
	})
}

func TestInspectSession(t *testing.T) {
	t.Parallel()

	t.Run("anonymous when beta disabled returns open", func(t *testing.T) {
		t.Parallel()
		svc := serviceauth.NewService(&fakeAuthRepo{}, nil)
		resp, err := svc.InspectSession(context.Background(), nil, false)
		require.NoError(t, err)
		assert.Nil(t, resp.User)
		assert.False(t, resp.BetaEnabled)
		assert.True(t, resp.BetaAllowed)
		assert.Equal(t, dto.BetaReasonOpen, resp.BetaReason)
	})

	t.Run("anonymous when beta enabled returns unauthenticated", func(t *testing.T) {
		t.Parallel()
		svc := serviceauth.NewService(&fakeAuthRepo{}, nil)
		resp, err := svc.InspectSession(context.Background(), nil, true)
		require.NoError(t, err)
		assert.Nil(t, resp.User)
		assert.True(t, resp.BetaEnabled)
		assert.False(t, resp.BetaAllowed)
		assert.Equal(t, dto.BetaReasonUnauthenticated, resp.BetaReason)
	})

	t.Run("signed-in allowlisted returns allowlisted", func(t *testing.T) {
		t.Parallel()
		svc := serviceauth.NewService(&fakeAuthRepo{betaAllowed: true}, nil)
		resp, err := svc.InspectSession(context.Background(), &util.AuthContext{
			UserID: "u-1", Email: "ok@example.com", Name: "Ada", Image: "https://img/a.png",
		}, true)
		require.NoError(t, err)
		require.NotNil(t, resp.User)
		assert.Equal(t, "u-1", resp.User.ID)
		assert.Equal(t, "ok@example.com", *resp.User.Email)
		assert.Equal(t, "Ada", *resp.User.Name)
		assert.Equal(t, "https://img/a.png", *resp.User.Image)
		assert.True(t, resp.BetaAllowed)
		assert.Equal(t, dto.BetaReasonAllowlisted, resp.BetaReason)
	})

	t.Run("signed-in not allowlisted returns not_allowlisted", func(t *testing.T) {
		t.Parallel()
		svc := serviceauth.NewService(&fakeAuthRepo{betaAllowed: false}, nil)
		resp, err := svc.InspectSession(context.Background(), &util.AuthContext{
			UserID: "u-2", Email: "no@example.com",
		}, true)
		require.NoError(t, err)
		require.NotNil(t, resp.User)
		assert.False(t, resp.BetaAllowed)
		assert.Equal(t, dto.BetaReasonNotAllowlisted, resp.BetaReason)
	})
}
