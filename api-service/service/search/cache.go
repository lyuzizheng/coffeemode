package search

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/util"
)

const openNowBucketMs = 60_000

type cacheEntry struct {
	key        string
	expiresAt  time.Time
	version    string
	searchMode string
	payload    []byte // serialized dto.SearchResponse so callers never mutate shared state
}

// MemoryCache is the bounded, version-validated in-memory cache for GET /api/search (DG137-C).
type MemoryCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List
}

// NewMemoryCache constructs a new empty MemoryCache.
func NewMemoryCache() *MemoryCache {
	return &MemoryCache{
		entries: make(map[string]*list.Element),
		lru:     list.New(),
	}
}

// Key computes the deterministic cache key `city:q:filtersHash` (+ `:m<utcMinute>` for open_now).
func CacheKey(f Filters, now time.Time) string {
	base := fmt.Sprintf("%s:%s:%s", f.City, f.Q, filtersHash(f))
	if !f.OpenNow {
		return base
	}
	bucket := now.UnixMilli() / openNowBucketMs
	return fmt.Sprintf("%s:m%d", base, bucket)
}

type canonicalFilters struct {
	Lat           *float64 `json:"lat"`
	Lng           *float64 `json:"lng"`
	OpenNow       bool     `json:"open_now"`
	IncludeLive   bool     `json:"include_live"`
	FilterWifi    *int     `json:"filter_wifi"`
	FilterOutlets *int     `json:"filter_outlets"`
	FilterSeats   *int     `json:"filter_seats"`
	FilterTemp    *int     `json:"filter_temp"`
	FilterCoffee  *int     `json:"filter_coffee"`
	FilterOverall *int     `json:"filter_overall"`
	FilterMaxStay *string  `json:"filter_max_stay"`
	Limit         *int     `json:"limit"`
	Ranking       *string  `json:"ranking"`
	ViewerID      *string  `json:"viewer_id"`
}

func filtersHash(f Filters) string {
	var ranking, viewerID *string
	if f.Ranking != "" {
		r := f.Ranking
		ranking = &r
	}
	if f.ViewerID != "" {
		v := f.ViewerID
		viewerID = &v
	}
	canonical := canonicalFilters{
		Lat:           f.Lat,
		Lng:           f.Lng,
		OpenNow:       f.OpenNow,
		IncludeLive:   f.IncludeLive,
		FilterWifi:    f.FilterWifi,
		FilterOutlets: f.FilterOutlets,
		FilterSeats:   f.FilterSeats,
		FilterTemp:    f.FilterTemp,
		FilterCoffee:  f.FilterCoffee,
		FilterOverall: f.FilterOverall,
		FilterMaxStay: f.FilterMaxStay,
		Limit:         f.Limit,
		Ranking:       ranking,
		ViewerID:      viewerID,
	}
	raw, _ := util.MarshalToBytes(canonical) //nolint:errcheck // canonical struct is always JSON-marshalable
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:24]
}

// Get returns a cloned cached SearchResponse + searchMode when fresh and matching currentVersion.
func (c *MemoryCache) Get(key, currentVersion string, now time.Time) (*dto.SearchResponse, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[key]
	if !ok {
		return nil, "", false
	}
	entry, ok := elem.Value.(*cacheEntry)
	if !ok || !entry.expiresAt.After(now) || entry.version != currentVersion {
		c.lru.Remove(elem)
		delete(c.entries, key)
		return nil, "", false
	}
	var cloned dto.SearchResponse
	if err := util.Unmarshal(entry.payload, &cloned); err != nil {
		c.lru.Remove(elem)
		delete(c.entries, key)
		return nil, "", false
	}
	c.lru.MoveToFront(elem)
	if cloned.Results == nil {
		cloned.Results = []dto.SearchResultItem{}
	}
	return &cloned, entry.searchMode, true
}

// Set stores a serialized copy of resp under key with configured TTL and maxEntries eviction.
func (c *MemoryCache) Set(key, version, searchMode string, resp *dto.SearchResponse, now time.Time) {
	if resp == nil {
		return
	}
	payload, err := util.MarshalToBytes(resp)
	if err != nil {
		return
	}

	ttlSec := config.ProductConfig.Search.EdgeCache.TTLSeconds
	if ttlSec <= 0 {
		ttlSec = 60
	}
	maxEntries := config.ProductConfig.Search.EdgeCache.MaxEntries
	if maxEntries <= 0 {
		maxEntries = 500
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := &cacheEntry{
		key:        key,
		expiresAt:  now.Add(time.Duration(ttlSec) * time.Second),
		version:    version,
		searchMode: searchMode,
		payload:    payload,
	}
	if elem, exists := c.entries[key]; exists {
		elem.Value = entry
		c.lru.MoveToFront(elem)
		return
	}
	if len(c.entries) >= maxEntries {
		c.evictLocked(now, maxEntries)
	}
	c.entries[key] = c.lru.PushFront(entry)
}

func (c *MemoryCache) evictLocked(now time.Time, maxEntries int) {
	// Drop expired entries first.
	for elem := c.lru.Back(); elem != nil; {
		prev := elem.Prev()
		entry, ok := elem.Value.(*cacheEntry)
		if !ok || !entry.expiresAt.After(now) {
			c.lru.Remove(elem)
			if ok {
				delete(c.entries, entry.key)
			}
		}
		elem = prev
	}

	// If still at capacity, evict the least-recently-used entry.
	for len(c.entries) >= maxEntries && c.lru.Len() > 0 {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.lru.Remove(oldest)
		if entry, ok := oldest.Value.(*cacheEntry); ok {
			delete(c.entries, entry.key)
		}
	}
}

// Clear drops every cached entry (intended for unit tests).
func (c *MemoryCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]*list.Element)
	c.lru.Init()
}
