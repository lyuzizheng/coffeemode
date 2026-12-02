# service/search

Implements CoffeeMode's unified search (`GET /api/search`) over PostGIS/FTS cafes and stored POIs with version-checked caching.

## Responsibilities
- **Concurrent 3-branch fan-out (`Execute`)**: Uses `util/async.Go` (never raw `go func()`) to run Postgres cafe search (`FTS/ILIKE`, city, dimension scores, `max_stay`, and `cafe_is_open_at` SQL pushdown), `poi-service` stored POIs, and optional signed-in live Google Autocomplete predictions concurrently.
- **Merge & ranking**: Deduplicates external POIs/predictions against own cafes (own cafes win), applies conditional `minRelevanceScore` truncation, sorts by relevance + optional `good_first` boost + haversine distance + name + id, and caps at top-10 (`maxSuggestionLimit`).
- **Versioned in-memory cache (`ExecuteCached`, `MemoryCache`)**: TTL 60s, max 500 entries, keyed by `city:q:filtersHash` (+ UTC-minute bucket when `open_now=true`), invalidated early whenever `cafesDataVersion()` (`count(*):max(updated_at)`) changes.
- **Telemetry**: Emits the ADR-0005 `search.telemetry` structured log via `logger.CtxInfo` on both cache hits and misses.
