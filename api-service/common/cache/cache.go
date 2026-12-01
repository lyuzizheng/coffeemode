// Package cache provides an in-memory TTL cache with tag-based invalidation
// backed by eko/gocache/lib/v4 and patrickmn/go-cache.
package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	gocachelib "github.com/eko/gocache/lib/v4/cache"
	gocachestore "github.com/eko/gocache/lib/v4/store"
	gocacheadapter "github.com/eko/gocache/store/go_cache/v4"
	gocache "github.com/patrickmn/go-cache"

	"coffeemode-api/common/logger"
)

const defaultCleanupInterval = 10 * time.Minute

var (
	// ErrCacheMiss is returned when a key does not exist or has expired.
	ErrCacheMiss   = errors.New("cache miss")
	ErrCacheGet    = errors.New("memory cache get failed")
	ErrCacheSet    = errors.New("memory cache set failed")
	ErrCacheDelete = errors.New("memory cache delete failed")
)

// Cache defines the byte-oriented TTL + tag-invalidation cache contract.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	SetWithTags(ctx context.Context, key string, value []byte, ttl time.Duration, tags []string) error
	Delete(ctx context.Context, key string) error
	DeleteByTags(ctx context.Context, tags []string) error
}

// Config configures the cache subsystem.
type Config struct {
	Enabled    bool
	Backend    string
	DefaultTTL time.Duration
}

// Global is the active cache instance initialized by Init.
var Global Cache = NewNoOp()

// Init initializes the global cache instance.
func Init(cfg Config) {
	if !cfg.Enabled {
		logger.CtxInfof(context.Background(), "[cache] disabled, using no-op adapter")
		Global = NewNoOp()
		return
	}

	ttl := cfg.DefaultTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	switch cfg.Backend {
	case "", "memory":
		logger.CtxInfof(context.Background(), "[cache] initializing in-memory cache with default TTL %v", ttl)
		Global = NewMemory(ttl)
	default:
		logger.CtxWarnf(context.Background(), "[cache] unknown backend %q, falling back to memory", cfg.Backend)
		Global = NewMemory(ttl)
	}
}

// MemoryAdapter implements Cache using gocache + go-cache with an in-memory tag index.
type MemoryAdapter struct {
	client      *gocachelib.Cache[[]byte]
	tagIndex    map[string]map[string]struct{}
	tagIndexMux sync.RWMutex
}

// NewMemory creates a new in-memory cache adapter with defaultExpiration.
func NewMemory(defaultExpiration time.Duration) *MemoryAdapter {
	goc := gocache.New(defaultExpiration, defaultCleanupInterval)
	st := gocacheadapter.NewGoCache(goc)
	return &MemoryAdapter{
		client:   gocachelib.New[[]byte](st),
		tagIndex: make(map[string]map[string]struct{}),
	}
}

// Get retrieves the cached bytes for key, returning ErrCacheMiss when absent.
func (a *MemoryAdapter) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := a.client.Get(ctx, key)
	if err != nil {
		var notFoundErr *gocachestore.NotFound
		if errors.As(err, &notFoundErr) {
			return nil, ErrCacheMiss
		}
		return nil, errors.Join(fmt.Errorf("cache get: %w", err), ErrCacheGet)
	}
	return val, nil
}

// Set stores value under key with ttl.
func (a *MemoryAdapter) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := a.client.Set(ctx, key, value, gocachestore.WithExpiration(ttl)); err != nil {
		return errors.Join(fmt.Errorf("cache set: %w", err), ErrCacheSet)
	}
	return nil
}

// SetWithTags stores value under key with ttl and associates key with tags for bulk invalidation.
func (a *MemoryAdapter) SetWithTags(
	ctx context.Context,
	key string,
	value []byte,
	ttl time.Duration,
	tags []string,
) error {
	if err := a.Set(ctx, key, value, ttl); err != nil {
		return err
	}
	if len(tags) == 0 {
		return nil
	}

	a.tagIndexMux.Lock()
	defer a.tagIndexMux.Unlock()
	for _, tag := range tags {
		if a.tagIndex[tag] == nil {
			a.tagIndex[tag] = make(map[string]struct{})
		}
		a.tagIndex[tag][key] = struct{}{}
	}
	return nil
}

// Delete removes key from the cache (ignoring missing keys).
func (a *MemoryAdapter) Delete(ctx context.Context, key string) error {
	if err := a.client.Delete(ctx, key); err != nil {
		var notFoundErr *gocachestore.NotFound
		if !errors.As(err, &notFoundErr) {
			return errors.Join(fmt.Errorf("cache delete: %w", err), ErrCacheDelete)
		}
	}
	return nil
}

// DeleteByTags removes every key registered under any of tags.
func (a *MemoryAdapter) DeleteByTags(ctx context.Context, tags []string) error {
	a.tagIndexMux.Lock()
	defer a.tagIndexMux.Unlock()

	for _, tag := range tags {
		keys, ok := a.tagIndex[tag]
		if !ok {
			continue
		}
		for key := range keys {
			_ = a.client.Delete(ctx, key) //nolint:errcheck // ignore already-evicted entries
		}
		delete(a.tagIndex, tag)
	}
	return nil
}

// NoOp is a disabled cache implementation that always misses.
type NoOp struct{}

// NewNoOp returns a new no-op cache adapter.
func NewNoOp() *NoOp { return &NoOp{} }

func (n *NoOp) Get(ctx context.Context, _ string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrCacheMiss
}

func (n *NoOp) Set(ctx context.Context, _ string, _ []byte, _ time.Duration) error {
	return ctx.Err()
}

func (n *NoOp) SetWithTags(ctx context.Context, _ string, _ []byte, _ time.Duration, _ []string) error {
	return ctx.Err()
}

func (n *NoOp) Delete(ctx context.Context, _ string) error {
	return ctx.Err()
}

func (n *NoOp) DeleteByTags(ctx context.Context, _ []string) error {
	return ctx.Err()
}
