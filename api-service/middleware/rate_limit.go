package middleware

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
	"coffeemode-api/config"
	"coffeemode-api/util"
)

const (
	defaultRateLimitCleanupEvery = 1000
	defaultRateLimitMaxBuckets   = 10_000
	unknownAnonClientID          = "anon:unknown"
)

// RateLimitResult reports the outcome of consuming one token from a bucket window.
type RateLimitResult struct {
	Allowed    bool
	Remaining  int
	ResetAt    time.Time
	RetryAfter int // Seconds the client should wait before retrying.
}

// ClientIdentity identifies the caller for rate-limit bucketing and abuse alerts.
type ClientIdentity struct {
	ID string
	IP string
}

type tokenBucketEntry struct {
	key         string
	tokens      int
	resetAt     time.Time
	window      time.Duration
	maxRequests int
}

// RateLimiter is a thread-safe, bounded in-memory LRU token-bucket limiter
// matching web/lib/rate-limit.ts (max 10,000 entries, periodic expired sweep).
type RateLimiter struct {
	mu                 sync.Mutex
	cleanupEvery       int
	maxBuckets         int
	checksSinceCleanup int
	nowFn              func() time.Time
	lru                *list.List
	entries            map[string]*list.Element
}

// DefaultRateLimiter is the shared process-wide RateLimiter singleton.
var DefaultRateLimiter = NewRateLimiter(defaultRateLimitCleanupEvery, defaultRateLimitMaxBuckets)

// NewRateLimiter constructs a bounded LRU RateLimiter.
func NewRateLimiter(cleanupEvery, maxBuckets int) *RateLimiter {
	if cleanupEvery <= 0 {
		cleanupEvery = defaultRateLimitCleanupEvery
	}
	if maxBuckets <= 0 {
		maxBuckets = defaultRateLimitMaxBuckets
	}
	return &RateLimiter{
		cleanupEvery: cleanupEvery,
		maxBuckets:   maxBuckets,
		nowFn:        time.Now,
		lru:          list.New(),
		entries:      make(map[string]*list.Element),
	}
}

// SetClock overrides the limiter's clock (intended for deterministic unit tests).
func (rl *RateLimiter) SetClock(nowFn func() time.Time) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if nowFn == nil {
		rl.nowFn = time.Now
		return
	}
	rl.nowFn = nowFn
}

// Reset clears all live buckets (intended for tests and graceful shutdown).
func (rl *RateLimiter) Reset() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.lru.Init()
	rl.entries = make(map[string]*list.Element)
	rl.checksSinceCleanup = 0
}

// Len returns the current number of tracked buckets.
func (rl *RateLimiter) Len() int {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return len(rl.entries)
}

// Check consumes one token for key under window and maxRequests.
func (rl *RateLimiter) Check(key string, window time.Duration, maxRequests int) RateLimitResult {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.nowFn()
	rl.maybeCleanupLocked(now)
	if denied, ok := rl.checkDeniedLocked(key, window, maxRequests, now); ok {
		return denied
	}
	return rl.consumeLocked(key, window, maxRequests, now)
}

func (rl *RateLimiter) checkDeniedLocked(
	key string,
	window time.Duration,
	maxRequests int,
	now time.Time,
) (RateLimitResult, bool) {
	elem, ok := rl.entries[key]
	if !ok {
		return RateLimitResult{}, false
	}
	entry, ok := elem.Value.(*tokenBucketEntry)
	if !ok || !now.Before(entry.resetAt) || entry.window != window || entry.maxRequests != maxRequests {
		return RateLimitResult{}, false
	}
	if entry.tokens > 0 {
		return RateLimitResult{}, false
	}
	rl.lru.MoveToFront(elem)
	retryAfter := int(math.Ceil(entry.resetAt.Sub(now).Seconds()))
	if retryAfter < 0 {
		retryAfter = 0
	}
	return RateLimitResult{
		Allowed:    false,
		Remaining:  0,
		ResetAt:    entry.resetAt,
		RetryAfter: retryAfter,
	}, true
}

func (rl *RateLimiter) consumeLocked(
	key string,
	window time.Duration,
	maxRequests int,
	now time.Time,
) RateLimitResult {
	if elem, ok := rl.entries[key]; ok {
		entry, ok := elem.Value.(*tokenBucketEntry)
		if ok && now.Before(entry.resetAt) && entry.window == window && entry.maxRequests == maxRequests {
			rl.lru.MoveToFront(elem)
			entry.tokens--
			return RateLimitResult{
				Allowed:    true,
				Remaining:  entry.tokens,
				ResetAt:    entry.resetAt,
				RetryAfter: 0,
			}
		}
		// Expired or config-changed entry: remove before re-inserting as MRU.
		rl.lru.Remove(elem)
		delete(rl.entries, key)
	}

	rl.evictOldestIfFullLocked()
	entry := &tokenBucketEntry{
		key:         key,
		tokens:      maxRequests - 1,
		resetAt:     now.Add(window),
		window:      window,
		maxRequests: maxRequests,
	}
	rl.entries[key] = rl.lru.PushFront(entry)
	return RateLimitResult{
		Allowed:    true,
		Remaining:  entry.tokens,
		ResetAt:    entry.resetAt,
		RetryAfter: 0,
	}
}

func (rl *RateLimiter) maybeCleanupLocked(now time.Time) {
	rl.checksSinceCleanup++
	if rl.checksSinceCleanup < rl.cleanupEvery {
		return
	}
	rl.checksSinceCleanup = 0

	for elem := rl.lru.Back(); elem != nil; {
		prev := elem.Prev()
		entry, ok := elem.Value.(*tokenBucketEntry)
		if !ok || now.After(entry.resetAt) {
			rl.lru.Remove(elem)
			if ok {
				delete(rl.entries, entry.key)
			}
		}
		elem = prev
	}
}

func (rl *RateLimiter) evictOldestIfFullLocked() {
	if len(rl.entries) < rl.maxBuckets {
		return
	}
	oldest := rl.lru.Back()
	if oldest == nil {
		return
	}
	rl.lru.Remove(oldest)
	if entry, ok := oldest.Value.(*tokenBucketEntry); ok {
		delete(rl.entries, entry.key)
	}
}

// CheckMultiWindow evaluates every window for bucketName and client atomically.
// All windows are checked before any token is consumed so 429-denied requests never
// burn longer-window quota. If any window denies, the longest RetryAfter wins.
func (rl *RateLimiter) CheckMultiWindow(
	ctx context.Context,
	bucketName string,
	client ClientIdentity,
	windows []config.RateLimitWindow,
	route string,
) RateLimitResult {
	baseKey := bucketName + ":" + client.ID
	var mostConstrained *RateLimitResult
	var denied *RateLimitResult
	var deniedWindow config.RateLimitWindow

	rl.mu.Lock()
	now := rl.nowFn()
	rl.maybeCleanupLocked(now)

	for _, w := range windows {
		key := windowKey(baseKey, w.WindowMs, len(windows))
		if res, isDenied := rl.checkDeniedLocked(key, time.Duration(w.WindowMs)*time.Millisecond, w.MaxRequests, now); isDenied {
			if denied == nil || res.RetryAfter > denied.RetryAfter {
				cp := res
				denied = &cp
				deniedWindow = w
			}
		}
	}
	if denied == nil {
		for _, w := range windows {
			key := windowKey(baseKey, w.WindowMs, len(windows))
			res := rl.consumeLocked(key, time.Duration(w.WindowMs)*time.Millisecond, w.MaxRequests, now)
			if mostConstrained == nil || res.Remaining < mostConstrained.Remaining {
				cp := res
				mostConstrained = &cp
			}
		}
	}
	rl.mu.Unlock()

	if denied != nil {
		logger.CtxWarn(ctx, "rate_limit.denied",
			zap.String("bucket", bucketName),
			zap.String("client_id", client.ID),
			zap.String("client_ip", client.IP),
			zap.Int("window_ms", deniedWindow.WindowMs),
			zap.Int("max_requests", deniedWindow.MaxRequests),
			zap.Int("retry_after", denied.RetryAfter),
			zap.String("route", route),
		)
		return *denied
	}
	if mostConstrained != nil {
		return *mostConstrained
	}
	return RateLimitResult{Allowed: true}
}

func windowKey(baseKey string, windowMs, total int) string {
	if total > 1 {
		return baseKey + ":" + strconv.Itoa(windowMs)
	}
	return baseKey
}

// GetClientIdentity builds the rate-limit identity for a request, matching
// web/lib/rate-limit.ts:
//   - Authenticated callers (when !ipOnly): user:<id>
//   - Anonymous callers with cf-connecting-ip: anon:<sha256(ip)[:32]>
//   - Anonymous callers without cf-connecting-ip: anon:unknown (fail-closed)
//
// X-Forwarded-For and X-Real-IP are deliberately never consulted.
func GetClientIdentity(c *app.RequestContext, ipOnly bool) ClientIdentity {
	if !ipOnly {
		if authCtx := util.CtxGetAuthContext(c); authCtx != nil && authCtx.UserID != "" {
			return ClientIdentity{ID: "user:" + authCtx.UserID}
		}
	}
	ip := strings.TrimSpace(string(c.GetHeader("cf-connecting-ip")))
	if ip == "" {
		return ClientIdentity{ID: unknownAnonClientID}
	}
	sum := sha256.Sum256([]byte(ip))
	hash := hex.EncodeToString(sum[:])[:32]
	return ClientIdentity{ID: "anon:" + hash, IP: ip}
}

type rateLimitMiddlewareConfig struct {
	ipOnly               bool
	bypassUnknownClients bool
	limiter              *RateLimiter
	windows              []config.RateLimitWindow
}

// RateLimitOption customizes RateLimitMiddleware.
type RateLimitOption func(*rateLimitMiddlewareConfig)

// WithIPOnly forces rate-limit scoping by client IP even when authenticated.
func WithIPOnly() RateLimitOption {
	return func(cfg *rateLimitMiddlewareConfig) {
		cfg.ipOnly = true
	}
}

// WithBypassUnknownClients skips rate limiting for edge-less callers (anon:unknown).
// Only for internal infra probe routes (e.g. GET/HEAD /api/health).
func WithBypassUnknownClients() RateLimitOption {
	return func(cfg *rateLimitMiddlewareConfig) {
		cfg.bypassUnknownClients = true
	}
}

// WithRateLimiter injects a custom RateLimiter instance (intended for unit tests).
func WithRateLimiter(rl *RateLimiter) RateLimitOption {
	return func(cfg *rateLimitMiddlewareConfig) {
		cfg.limiter = rl
	}
}

// WithRateLimitWindows overrides the bucket's window definitions (intended for unit tests).
func WithRateLimitWindows(windows []config.RateLimitWindow) RateLimitOption {
	return func(cfg *rateLimitMiddlewareConfig) {
		cfg.windows = windows
	}
}

// RateLimitMiddleware enforces a declared rate-limits.yaml bucket on a route.
// Panics at route registration if bucket is not declared in config.RateLimits
// (unless explicit windows are provided via WithRateLimitWindows).
func RateLimitMiddleware(bucket string, opts ...RateLimitOption) app.HandlerFunc {
	cfg := &rateLimitMiddlewareConfig{
		limiter: DefaultRateLimiter,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	windows := cfg.windows
	if len(windows) == 0 {
		windows = config.RateLimits[bucket]
	}
	if len(windows) == 0 {
		panic(fmt.Sprintf("unknown or empty rate-limit bucket %q", bucket))
	}

	limiter := cfg.limiter
	if limiter == nil {
		limiter = DefaultRateLimiter
	}

	return func(ctx context.Context, c *app.RequestContext) {
		client := GetClientIdentity(c, cfg.ipOnly)
		if cfg.bypassUnknownClients && client.ID == unknownAnonClientID {
			c.Next(ctx)
			return
		}

		route := string(c.Method()) + " " + string(c.Path())
		res := limiter.CheckMultiWindow(ctx, bucket, client, windows, route)
		if !res.Allowed {
			c.Header("Retry-After", strconv.Itoa(res.RetryAfter))
			response.WriteError(ctx, c, errs.New(errs.CodeRateLimited, ""))
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}
