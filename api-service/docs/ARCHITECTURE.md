# Backend Architecture (`api-service`)

## Scope

This document owns:

- Package boundaries and dependency direction inside `api-service/`
- Startup and service initialization order (`main.go`, `service/init.go`)
- Core architecture patterns (transactions, caching, async tasks, Spec 0011 error envelope, middleware stack)
- Testing layers (unit tests + black-box PostGIS integration tests)

This document does **not** own:

- Product behavior or API contracts (canonical in `docs/specs/`)
- Repo-wide agent procedure (canonical in `AGENTS.md` and `.agents/`)
- Code-level style rules (see [BACKEND_CODING_STANDARDS.md](./BACKEND_CODING_STANDARDS.md) and [CODE_CONVENTIONS.md](./CODE_CONVENTIONS.md))
- Domain-specific side effects and invariants (see `service/<domain>/README.md`)

## Layer Rules

Strict unidirectional layering: `handler -> service -> dal -> db`.

| Layer | Can Call | Cannot Call |
| --- | --- | --- |
| `handler/` | `service/`, `common/`, `dto/`, `util/` | `dal/`, `integration/` directly (enforced by `scripts/lint-comprehensive.sh`) |
| `service/` | `dal/`, `integration/`, other `service/` packages, `common/`, `dto/`, `util/` | `handler/`, raw external HTTP directly |
| `dal/` | `dal/model` (`sqlc`), `dal/postgres`, `util/dbutil`, `dto/` | `service/`, `handler/`, `integration/`, business policy |
| `integration/` | External HTTP/SDK APIs, `common/`, `util/` | `dal/`, `service/`, `handler/` |

### Repository Placement

Domain repositories live under `dal/<domain>/` (`dal/auth`, `dal/cafes`, `dal/checkins`, `dal/images`, `dal/navigations`, `dal/profile`, `dal/search`, `dal/stats`, `dal/system`):

- Each repository defines a `Repository` interface, SQL/pgx implementation, and `NewRepository(...)` constructor.
- Signature types live in `dal/<domain>`, `dal/model`, or `dto/` — never in `service/`.
- Generated `sqlc` queries live in `dal/model/` (generated from `db/query/*.sql` via `make generate`). Never hand-edit `dal/model/`.

## Startup & Initialization Order

### Composition Root (`main.go`)

`main()` initializes subsystems in strict dependency order:

1. `config.Init()` — loads Viper runtime config (`config.yml` + env vars), validates required settings, and loads typed product configs (`web/config/app.yaml`, `web/config/rate-limits.yaml`).
2. `logger.NewLogger(...)` + `hlog.SetLogger(zapLogger)` — initializes structured Zap logging and bridges Hertz's internal logger.
3. `metrics.Initialize(...)` — registers Prometheus HTTP and business counters.
4. `dal.Init(config.AppConfig)` + optional `dal.RunMigrations(...)` — opens the `pgxpool.Pool` (`defer postgres.Close()`).
5. `cache.Init(...)` — initializes `common/cache.Global` (`memory` adapter or `NoOp` when disabled).
6. `integration.Init(config.AppConfig)` — initializes outbound clients (`authservice`, `poiservice`, `imageservice`, `turnstile`, `mapkit`).
7. `service.Init()` — wires DAL repositories and integration clients into domain service singletons.
8. `server.Default(...)` — attaches the global middleware chain, calls `registerRoutes(h)`, and starts `h.Spin()`.

### Service Wiring Order (`service/init.go`)

Dependencies are constructed bottom-up so downstream services receive initialized upstream singletons:

```go
pool := postgres.GetPool()
queries := model.New(pool)

servicesystem.Init(dalsystem.NewRepository(queries), version, env)       // 1. Probes + runtime_config
serviceauth.Init(dalauth.NewRepository(queries))                         // 2. Better Auth sessions + beta allowlist
serviceplaces.Init(poiservice, turnstile, mapkit)                        // 3. POI proxy, resolve, MapKit JWT
serviceimages.Init(dalimages.NewRepository(queries), imageservice, proc) // 4. Presign, WebP variants, R2 cleanup
servicestats.Init(dalstats.NewRepository(pool, queries))                 // 5. work_stats aggregation engine
servicecafes.Init(cafesRepo, stats, places, images)                      // 6. Cafes lifecycle (depends on 3, 4, 5)
servicecheckins.Init(checkinsRepo, stats, images)                        // 7. Check-ins lifecycle (depends on 4, 5)
servicenav.Init(dalnav.NewRepository(queries))                           // 8. Navigation prompt queue
serviceprofile.Init(profileRepo, stats, images)                          // 9. Profile, identity, export, teardown (4, 5)
serviceonboarding.Init(serviceprofile.GetService())                      // 10. Geolocation locate (depends on 9)
servicesearch.Init(searchRepo, poiservice.GetClient())                   // 11. Unified search + versioned cache
```

## Middleware Stack Order

### Global Chain (`main.go`)

Registered on the Hertz root server in order:

1. `middleware.PanicRecovery()` — catches panics, logs stack traces via `logger.CtxErrorf`, and writes Spec 0011 `500 internal_error`.
2. `middleware.CORSConfig()` — CORS policy headers.
3. `middleware.LoggerMetadataMiddleware()` — attaches `meta.LogMetadata` (with `request_id`), records latency, and emits structured access logs (skipping `/ping`, `/metrics`, `/api/health`, and `ACCESS_LOG_SKIP_PATHS`).
4. `middleware.MetricsMiddleware()` — records Prometheus HTTP request count and duration histograms.

### Per-Route Chain (`router.go`)

Product routes under `/api` compose route middleware in strict security order:

1. `middleware.OriginMiddleware()` — CSRF same-origin check on state-changing routes (`POST`, `PATCH`, `DELETE`), returning `403 forbidden_origin` on mismatch.
2. `middleware.AuthMiddleware()` or `middleware.OptionalAuthMiddleware()` — strips Better Auth's `.signature` suffix from `cm_auth.session_token`, resolves `auth_session JOIN auth_user`, deletes expired rows on read, and attaches `*util.AuthContext`.
3. `middleware.BetaGateMiddleware()` — enforces closed-beta `beta_allowlist` admission (`401 unauthorized` or `403 beta_not_allowed` + expired cookies).
4. `middleware.RateLimitMiddleware("<bucket>", ...)` — token-bucket enforcement backed by `web/config/rate-limits.yaml` (`429 rate_limited` + `Retry-After`).

## Core Architecture Patterns

### Database & Transactions

Multi-table writes always run inside an explicit `pgx` transaction with `WithTx(tx)` and `dbutil.Wrap*`:

```go
tx, err := r.pool.Begin(ctx)
if err != nil {
	return dbutil.Wrap(ctx, "OpName.BeginTx", err)
}
defer func() { _ = tx.Rollback(ctx) }()

q := r.queries.WithTx(tx)
// Execute all queries/writes through q (or tx.QueryRow/tx.Exec for dynamic SQL)

if err := dbutil.Wrap(ctx, "OpName.CommitTx", tx.Commit(ctx)); err != nil {
	return err
}
```

Row-locking order for concurrent mutations is fixed (`cafe -> checkin`, and ascending `cafe.id` order during account deletion) to prevent deadlocks.

### Caching (`common/cache`)

`common/cache` exposes a byte-oriented `Cache` interface (`Get`, `Set`, `SetWithTags`, `Delete`, `DeleteByTags`) backed by `eko/gocache/lib/v4` + `patrickmn/go-cache` with an in-memory tag index (or `NoOp` when disabled).

- Domain services may also keep bounded, data-version-invalidated in-memory caches where needed (e.g. `service/search/cache.go` checks `cafesDataVersion()` before serving cached results).
- Never cache closed-beta `beta_allowlist` decisions in memory; revocations must take effect on the next request.

### Async Execution (`util/async`)

All background work in `service/` must use `util/async.Go` or `util/async.GoWithTimeout`:

```go
async.GoWithTimeout(ctx, "refresh-session", 5*time.Second, func(ctx context.Context) {
	// Panic-recovered, tracked by WaitGroup, logged with duration
})
```

Raw `go func()` in `service/` is forbidden and blocked by `scripts/lint-comprehensive.sh`.

### Spec 0011 Error Envelope (`common/errs` + `common/response`)

All API error responses use CoffeeMode's flat JSON envelope (matching `web/shared/errors.ts` 1:1):

```json
{
  "error": "cafe_exists",
  "message": "A cafe with this external reference already exists",
  "details": { "cafe_id": "..." },
  "request_id": "..."
}
```

- `common/errs` owns the canonical `ErrorCode` registry, default HTTP statuses, passthrough status sanitization (`SanitizePassthroughStatus`), and `*errs.APIError`.
- `common/response.WriteError` populates `request_id` (always present on `5xx`), stamps `LogMetadata.ErrorCode`, and serializes with `bytedance/sonic` via `util/json.go`.

## Testing Layers

1. **Integration-first real-PostGIS suite (`tests/integration/`, `//go:build integration`, `S0`–`S7`)**: primary verification layer. Black-box end-to-end tests that compile the real `api-service` binary, run it against real Docker PostGIS with all 35 migrations (applied via `cmd/migrate`), and stub only external upstreams (`poi-service`, `image-service`, Turnstile). Run via `make -C api-service itest` or `make -C api-service itest-cover` (`GOCOVERDIR` binary coverage). See [tests/integration/README.md](../tests/integration/README.md).
2. **Unit tests (`*_test.go`)**: fast, isolated tests for pure logic (`util/`, `config/`, `common/`, middleware helpers). Run via `make -C api-service test` or `make -C api-service test-cover` (`-race -cover`).
3. **Static & convention gates**: `make -C api-service ci-quality` runs `fmt-check`, `golangci-lint`, `scripts/lint-comprehensive.sh`, and `go build ./...`.
4. **Migrations CLI (`cmd/migrate`)**: standalone CLI (`go -C api-service run ./cmd/migrate`) applying embedded `db/migrations/*.up.sql` via `golang-migrate` (`schema_migrations` ledger).
5. **Session probe (`GET /api/session`)**: lightweight session/beta status endpoint used by thin `web/` SSR and middleware.
