package middleware_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/config"
	"coffeemode-api/middleware"
	"coffeemode-api/util"
)

func TestRateLimiterLRUAndMultiWindow(t *testing.T) {
	t.Parallel()

	t.Run("enforces single-window limit and refills after window expires", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		rl := middleware.NewRateLimiter(100, 100)
		rl.SetClock(func() time.Time { return now })

		r1 := rl.Check("k1", 10*time.Second, 2)
		assert.True(t, r1.Allowed)
		assert.Equal(t, 1, r1.Remaining)

		r2 := rl.Check("k1", 10*time.Second, 2)
		assert.True(t, r2.Allowed)
		assert.Equal(t, 0, r2.Remaining)

		r3 := rl.Check("k1", 10*time.Second, 2)
		assert.False(t, r3.Allowed)
		assert.Equal(t, 10, r3.RetryAfter)

		now = now.Add(11 * time.Second)
		r4 := rl.Check("k1", 10*time.Second, 2)
		assert.True(t, r4.Allowed)
		assert.Equal(t, 1, r4.Remaining)
	})

	t.Run("evicts least-recently-used key when maxBuckets reached", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		rl := middleware.NewRateLimiter(1000, 2)
		rl.SetClock(func() time.Time { return now })

		rl.Check("a", time.Minute, 1) // exhausted
		rl.Check("b", time.Minute, 1) // exhausted
		// Touch "a" so "b" becomes LRU
		assert.False(t, rl.Check("a", time.Minute, 1).Allowed)

		// Inserting "c" must evict "b", keeping "a" exhausted
		assert.True(t, rl.Check("c", time.Minute, 1).Allowed)
		assert.Equal(t, 2, rl.Len())
		assert.False(t, rl.Check("a", time.Minute, 1).Allowed)
		// "b" was evicted so it gets a fresh bucket
		assert.True(t, rl.Check("b", time.Minute, 1).Allowed)
	})

	t.Run("multi-window denies when any window is exhausted and picks longest RetryAfter", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		rl := middleware.NewRateLimiter(1000, 100)
		rl.SetClock(func() time.Time { return now })

		windows := []config.RateLimitWindow{
			{WindowMs: 10000, MaxRequests: 2},
			{WindowMs: 60000, MaxRequests: 2},
		}
		client := middleware.ClientIdentity{ID: "anon:abc", IP: "203.0.113.1"}

		assert.True(t, rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search").Allowed)
		assert.True(t, rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search").Allowed)

		denied := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
		assert.False(t, denied.Allowed)
		assert.Equal(t, 60, denied.RetryAfter)
	})

	t.Run("denied short window does not burn longer window quota", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		rl := middleware.NewRateLimiter(1000, 100)
		rl.SetClock(func() time.Time { return now })

		windows := []config.RateLimitWindow{
			{WindowMs: 10000, MaxRequests: 1},
			{WindowMs: 60000, MaxRequests: 3},
		}
		client := middleware.ClientIdentity{ID: "anon:noburn", IP: "203.0.113.9"}

		// First request consumes 1 token from both windows (short: 0 left, long: 2 left).
		first := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
		assert.True(t, first.Allowed)
		assert.Equal(t, 0, first.Remaining)

		// Next 5 requests are denied by the short window; they must NOT decrement the long window!
		for range 5 {
			denied := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
			assert.False(t, denied.Allowed)
			assert.Equal(t, 10, denied.RetryAfter)
		}

		// After the short window expires (11s), the long window must still have 2 tokens left.
		now = now.Add(11 * time.Second)
		afterShortReset := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
		assert.True(t, afterShortReset.Allowed)

		// After another short window reset (22s), the 3rd and final long-window token is still available.
		now = now.Add(11 * time.Second)
		thirdAllowed := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
		assert.True(t, thirdAllowed.Allowed)

		// Now the long window is exhausted; after short reset (33s), long window denies.
		now = now.Add(11 * time.Second)
		longDenied := rl.CheckMultiWindow(context.Background(), "search", client, windows, "GET /api/search")
		assert.False(t, longDenied.Allowed)
	})
}

func TestRateLimitMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("returns 429 rate_limited with Retry-After and no message field", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		rl := middleware.NewRateLimiter(100, 100)
		rl.SetClock(func() time.Time { return now })

		mw := middleware.RateLimitMiddleware(
			"test-bucket",
			middleware.WithRateLimiter(rl),
			middleware.WithRateLimitWindows([]config.RateLimitWindow{{WindowMs: 60000, MaxRequests: 1}}),
		)

		runOnce := func(reqID string) *app.RequestContext {
			c := app.NewContext(0)
			c.Request.Header.Set("cf-connecting-ip", "198.51.100.7")
			c.SetHandlers(app.HandlersChain{
				mw,
				func(_ context.Context, c *app.RequestContext) { c.Status(http.StatusOK) },
			})
			c.Next(meta.WithRequestID(context.Background(), reqID))
			return c
		}

		c1 := runOnce("req-1")
		assert.Equal(t, http.StatusOK, c1.Response.StatusCode())

		c2 := runOnce("req-2")
		assert.Equal(t, http.StatusTooManyRequests, c2.Response.StatusCode())
		assert.Equal(t, "60", string(c2.Response.Header.Peek("Retry-After")))

		body, err := util.UnmarshalToMap(c2.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "rate_limited", body["error"])
		assert.Equal(t, "req-2", body["request_id"])
		_, hasMessage := body["message"]
		assert.False(t, hasMessage, "429 rate_limited envelope must omit message (BRAWUKA-280)")
	})

	t.Run("bypassUnknownClients allows anon:unknown without consuming bucket", func(t *testing.T) {
		t.Parallel()
		rl := middleware.NewRateLimiter(100, 100)
		mw := middleware.RateLimitMiddleware(
			"health",
			middleware.WithRateLimiter(rl),
			middleware.WithRateLimitWindows([]config.RateLimitWindow{{WindowMs: 60000, MaxRequests: 1}}),
			middleware.WithBypassUnknownClients(),
		)

		for range 3 {
			c := app.NewContext(0)
			c.SetHandlers(app.HandlersChain{
				mw,
				func(_ context.Context, c *app.RequestContext) { c.Status(http.StatusOK) },
			})
			c.Next(context.Background())
			assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		}
		assert.Equal(t, 0, rl.Len())
	})

	t.Run("GetClientIdentity distinguishes user, cf-connecting-ip, and anon:unknown (ignoring XFF)", func(t *testing.T) {
		t.Parallel()

		cUser := app.NewContext(0)
		util.CtxSetAuthContext(cUser, &util.AuthContext{UserID: "user-42"})
		cUser.Request.Header.Set("cf-connecting-ip", "203.0.113.9")
		assert.Equal(t, "user:user-42", middleware.GetClientIdentity(cUser, false).ID)
		ipOnlyID := middleware.GetClientIdentity(cUser, true)
		assert.True(t, len(ipOnlyID.ID) == len("anon:")+32)
		assert.Equal(t, "203.0.113.9", ipOnlyID.IP)

		cSpoof := app.NewContext(0)
		cSpoof.Request.Header.Set("X-Forwarded-For", "1.2.3.4")
		cSpoof.Request.Header.Set("X-Real-IP", "5.6.7.8")
		assert.Equal(t, "anon:unknown", middleware.GetClientIdentity(cSpoof, false).ID)
	})
}
