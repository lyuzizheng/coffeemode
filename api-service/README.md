# CoffeeMode Go API Service (`api-service`)

Standalone Go HTTP API backend for CoffeeMode / CafeMood, built with Cloudwego Hertz, `bytedance/sonic`, `pgx/v5`, and `sqlc`.

## Prerequisites

- Go `1.25.6` (pinned via `GOTOOLCHAIN ?= go1.25.6` in `Makefile`)
- Docker (for local PostGIS via repo-root `docker-compose.yml`)
- Optional: `sqlc` (for regenerating `dal/model/` after editing `db/query/*.sql`), `golangci-lint` (`v2.11.4`), `goimports` (`make` falls back to `go run` when not installed globally)

## Quick Start

From the repository root:

```bash
# 1. Start PostGIS and apply migrations (via api-service/cmd/migrate)
docker compose up -d --wait postgres
DATABASE_URL=postgres://coffeemode:coffeemode@127.0.0.1:5432/coffeemode go -C api-service run ./cmd/migrate

# 2. Configure local environment (or copy api-service/config.example.yml -> api-service/config.yml)
cp api-service/config.example.yml api-service/config.yml

# 3. Run the API server (default :8080)
make -C api-service run

# 4. Verify liveness, readiness, and session probe
curl http://localhost:8080/ping
curl http://localhost:8080/api/health
curl http://localhost:8080/api/heartbeat
curl http://localhost:8080/api/session
```

To proxy `web/` product `/api/*` requests to `api-service` while keeping `/api/auth/*` on `auth-service`, start `web/` with `API_SERVICE_URL=http://127.0.0.1:8080` (wired in `web/next.config.ts`).

## Common Commands

| Command | Purpose |
| --- | --- |
| `make -C api-service run` | Build and run `./output/coffeemode-api` |
| `make -C api-service build` | Build stripped production binary into `output/coffeemode-api` |
| `make -C api-service test` | Run unit tests (`go test -v ./...`) |
| `make -C api-service test-cover` | Run unit tests with `-race -cover` |
| `make -C api-service lint` | Run `golangci-lint` + `scripts/lint-comprehensive.sh` |
| `make -C api-service lint-fix` | Format (`goimports` + `gofmt`) and auto-fix lint issues |
| `make -C api-service generate` | Run `go generate ./...` and `sqlc generate` |
| `make -C api-service ci` | Full local CI gate (`fmt-check`, `lint-strict`, `build-check`, `test-cover`) |
| `make -C api-service itest` | Run black-box integration tests (`S0`–`S7`) against real PostGIS (`-tags integration`) |
| `make -C api-service itest-cover` | Run integration tests with `GOCOVERDIR` binary coverage report |
| `go -C api-service run ./cmd/migrate` | Apply embedded `db/migrations/*.up.sql` against `DATABASE_URL` |
| `make -C api-service docker-build` | Build container image from `api-service/dockerfile` |

## Key Environment Variables

All keys in `config.example.yml` can be provided via `config.yml` or `UPPER_SNAKE_CASE` environment variables (`config/config.go`):

| Variable | Default / Required | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | **Required** | Postgres connection string (`POSTGRES_CONNECTION_STRING` alias) |
| `SERVER_PORT` | `:8080` | Hertz listen address (`PORT` alias) |
| `ENVIRONMENT` | `development` | `local \| development \| testing \| staging \| prod \| production` (`APP_ENV` alias) |
| `SITE_URL` | `http://localhost:3000` | Public origin for CSRF and URL construction (`NEXT_PUBLIC_SITE_URL` alias) |
| `ALLOWED_HOSTS` | `""` | CSV host allowlist for CSRF origin checks (`NEXT_PUBLIC_ALLOWED_HOSTS` alias) |
| `BETA_MODE` | `""` (falls back to `app.yaml`) | Closed-beta override (`1/on/true/yes` or `0/off/false/no`) |
| `RUN_MIGRATIONS_ON_BOOT` | `false` | Apply embedded `db/migrations/*.up.sql` at startup |
| `AUTH_SERVICE_URL` | `""` | Internal Better Auth service URL |
| `POI_SERVICE_URL` / `POI_SERVICE_TOKEN` | `""` | Cloudflare `poi-service` Worker endpoint & bearer token |
| `IMAGE_SERVICE_URL` / `IMAGE_SERVICE_TOKEN` | `""` | Cloudflare `image-service` Worker endpoint & bearer token |
| `TURNSTILE_SECRET_KEY` | `""` | Cloudflare Turnstile secret for `POST /api/places/resolve` |
| `APPLE_MAPKIT_*` | `""` | `TEAM_ID`, `KEY_ID`, `PRIVATE_KEY`, `ORIGIN` for `/api/mapkit-token` |
| `CACHE_ENABLED` / `CACHE_BACKEND` / `CACHE_DEFAULT_TTL_SECONDS` | `true` / `memory` / `300` | In-memory TTL + tag cache configuration |
| `APP_CONFIG_PATH` / `RATE_LIMITS_CONFIG_PATH` | auto (`../web/config/*.yaml`) | Optional overrides for typed product YAML configs |

## Directory Map

```text
api-service/
  main.go                   Composition root: config -> logger -> metrics -> dal -> cache -> integration -> service -> Hertz
  router.go                 All HTTP route registrations (including GET /api/session) and per-route middleware chains
  cmd/migrate/              Standalone migration CLI applying embedded db/migrations/*.up.sql via golang-migrate
  config/                   Viper runtime config + typed product config (web/config/app.yaml, rate-limits.yaml)
  common/                   Cross-cutting primitives: cache, enums, errs (Spec 0011), logger, meta, metrics, response
  middleware/               PanicRecovery, CORS, LoggerMetadata, Metrics, Origin, Auth/OptionalAuth, BetaGate, RateLimit
  handler/                  Generic Hertz wrappers (handler.go, helper.go) + thin domain handlers (<domain>/)
  service/                  Domain business logic (<domain>/ with mandatory README.md) + init.go wiring
  dal/                      Domain repositories (<domain>/), pgxpool (postgres/), migrations, sqlc output (model/)
  db/                       Embedded SQL migrations (migrations/) and sqlc query files (query/)
  dto/                      Request/response DTO structs shared across handler and service layers
  integration/              Outbound HTTP/SDK clients (authservice, imageservice, mapkit, poiservice, turnstile)
  util/                     Shared helpers: async, cities, context.go, dbutil (pgtype.go), geo, hours, json.go (sonic), validation (checkin.go)
  scripts/                  lint-comprehensive.sh custom convention gate
  tests/integration/        Black-box real-PostGIS integration suite (S0-S7) + GOCOVERDIR coverage
  docs/                     Architecture, coding standards, and code conventions
```

## Documentation

- [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) — Layer boundaries, startup order, transaction/cache/async patterns, Spec 0011 error envelope, middleware stack, and testing layers.
- [docs/BACKEND_CODING_STANDARDS.md](./docs/BACKEND_CODING_STANDARDS.md) — Code-level patterns, error handling, logging, typed context keys, JSON via `sonic`, and anti-patterns.
- [docs/CODE_CONVENTIONS.md](./docs/CODE_CONVENTIONS.md) — Quick-reference rule table mapped to `.golangci.yml` and `scripts/lint-comprehensive.sh`.
- [handler/README.md](./handler/README.md) — Handler wrapper conventions (`WrapHandler`, `WrapCustomHandler`, `WrapCreatedHandler`, `HandleServiceCallWithReq`).
- [tests/integration/README.md](./tests/integration/README.md) — Real-PostGIS integration suite architecture and scenario matrix.
- `service/<domain>/README.md` — Per-domain responsibilities, invariants, and side effects.
