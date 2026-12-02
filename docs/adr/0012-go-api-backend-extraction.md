# 0012. Standalone Go API Backend Extraction (`api-service/`)

## Status

Accepted

2026-12-01, Epic #827 (Tickets #828–#835). Complements ADR-0001 (Next.js frontend/SSR on VPS) and ADR-0011 (standalone Better Auth container).

## Context

1. **Product API complexity outgrew Next.js route handlers.** CafeMood's product API surface (`/api/cafes*`, `/api/checkins*`, `/api/search`, `/api/navigations*`, `/api/profile*`, `/api/onboarding/locate`, `/api/places*`, `/api/images/upload`, `/api/health`, `/api/heartbeat`, `/api/config`, `/api/mapkit-token`) involves transactional PostGIS queries, row-locked `work_stats` aggregation, multi-variant WebP image processing, concurrent 3-branch search fan-out, and strict rate-limiting/CSRF/closed-beta middleware. Keeping all of this inside the Next.js Node.js process couples API scaling, memory footprint, and image processing to SSR page rendering.
2. **Auth is already extracted (ADR-0011).** Better Auth runs in a dedicated `auth-service/` container and persists `auth_user` / `auth_session` in the shared Postgres database. Product API handlers only need to read `auth_session JOIN auth_user` and `beta_allowlist` from Postgres, without holding OAuth or signing secrets.
3. **Same-origin browser contract must remain unchanged.** Browser clients call same-origin `/api/*` with host-only `cm_auth.session_token` cookies and Spec 0011 flat JSON error envelopes (`{ "error", "message", "details", "request_id" }`). Introducing a separate API subdomain would force CORS preflights and cross-site cookie changes.
4. **Proven Go backend architecture is available.** The sibling `our_village/server_our_village` codebase establishes a clean, lint-enforced Go layered architecture (Cloudwego Hertz, `bytedance/sonic`, `pgx/v5`, `sqlc`, generic handler wrappers, `dbutil`, `async.Go`, and per-domain service READMEs).

## Decision

### 1. Standalone Go Service (`api-service/`)

Extract the product API backend from `web/app/api/*` + `web/lib/*` into a standalone Go service under `api-service/` (`go.mod` module `coffeemode-api`, Go `1.25.6`):

- **HTTP & JSON**: Cloudwego Hertz (`github.com/cloudwego/hertz`) + `bytedance/sonic` via `api-service/util/json.go`.
- **Database**: `pgx/v5` (`pgxpool`) + `sqlc` (`api-service/dal/model/` generated from `api-service/db/query/*.sql`) against the shared CafeMood PostGIS database and immutable 35-migration schema (`api-service/db/migrations/`).
- **Strict Layering**: `handler -> service -> dal -> db`, with outbound HTTP/SDK clients (`poiservice`, `imageservice`, `turnstile`, `mapkit`, `authservice`) isolated under `integration/` and callable only by `service/`. Enforced automatically by `api-service/scripts/lint-comprehensive.sh` and `api-service/.golangci.yml`.
- **Shared Product Config**: `api-service/config/product.go` loads the same typed `web/config/app.yaml` and `web/config/rate-limits.yaml` files (DG107), ensuring zero parameter drift between `web/` and `api-service/`.
- **API Parity**: Every route path, HTTP status code, header (`Retry-After`, `Cache-Control`, `X-Search-Mode`, `X-Search-Cache`, `Content-Disposition`), and Spec 0011 error code (`api-service/common/errs/errors.go`) matches `web/shared/errors.ts` and existing `web/` contracts 1:1.
- **Pure-Go Image Processing**: `api-service/service/images/processor.go` decodes JPEG/PNG/WebP and encodes 3 WebP variants (`original`, `card` 400x300, `thumbnail` 200x200) in pure Go without CGO or `libwebp`.

### 2. Auth Boundary Preserved

- `auth-service/` remains the sole owner of Google OAuth and `/api/auth/*` (ADR-0011).
- `api-service/` never receives `BETTER_AUTH_SECRET` or Google OAuth secrets. Its `middleware/auth.go` strips the `.signature` suffix from `cm_auth.session_token`, verifies the opaque token against `auth_session JOIN auth_user`, deletes expired rows on read, and triggers async 24-hour sliding refresh via `util/async.GoWithTimeout`.
- `middleware/beta_gate.go` reads `beta_allowlist` per request with no process-local cache so revocations take effect immediately.

### 3. Same-Origin Cutover Strategy (Phase 2 Cutover Completed)

Cutover uses Next.js `beforeFiles` rewrites in `web/next.config.ts` controlled by the `API_SERVICE_URL` environment variable:

- `web/next.config.ts` rewrites `/api/:path((?!auth(?:/|$)).*)` to `${API_SERVICE_URL}/api/:path` before Next.js route matching, keeping `/api/auth/*` routed to `auth-service` (`web/app/api/auth/[...all]/route.ts`) while preserving a single browser origin and host-only cookies.
- **Phase 2 Cutover Completed (2026-12-02, Epic #838 / Tickets #839–#842)**:
  - `web/` SSR and proxy now call `api-service` (including `GET /api/session`) with zero runtime `pg` imports (`web-runtime-no-pg` ESLint guard).
  - Legacy Next.js backend modules (`web/app/api/*` except `/api/auth/[...all]`, `web/lib/db/*`, `web/db/migrations/`, `web/scripts/migrate.mjs`, `web/tests/integration/*`) have been deleted.
  - `api-service/db/migrations/` (applied via `api-service/cmd/migrate`) is now the single source of truth for schema migrations.
  - Real-PostGIS backend verification runs in `api-service/tests/integration/` (`S0`–`S7`, `make -C api-service itest` and `make -C api-service itest-cover` with `GOCOVERDIR`).

## Rejected Options

| Option | Why Rejected |
| --- | --- |
| Keep all product APIs in Next.js route handlers | Continues coupling CPU/memory-heavy image processing, PostGIS search fan-out, and API concurrency to the SSR Node.js container. |
| Expose `api-service/` on a separate `api.cafemood.app` subdomain | Breaks host-only `cm_auth.session_token` cookies (ADR-0011) and requires CORS preflights across every mutation. |
| Separate Postgres database for `api-service/` | Splits `auth_session`, `beta_allowlist`, `profiles`, `cafes`, and `checkins` across stores, breaking atomic account deletion and single-transaction writes. |
| Rewrite migrations or diverge `app.yaml` / `rate-limits.yaml` | Introduces schema and threshold drift during dual-run cutover; sharing the exact migrations and YAML configs guarantees parity. |
| CGO-backed `libwebp` in Go | Complicates cross-compilation, Docker base images, and CI toolchains; pure-Go WebP encoding eliminates native runtime dependencies. |

## Consequences and Risks

| Risk | Mitigation | Residual Exposure |
| --- | --- | --- |
| Schema drift between duplicate migration directories | Resolved in Phase 2 (Epic #838): `web/db/migrations/` deleted; `api-service/db/migrations/` (applied via `api-service/cmd/migrate`) is the sole migration source of truth. | Standard migration immutability discipline. |
| Behavioral drift after cutover | Black-box real-PostGIS integration suite (`api-service/tests/integration/`, scenarios `S0`–`S7` + `itest-cover` `GOCOVERDIR`) verifies every endpoint, header, trigger, concurrency edge, and error code against live PostGIS in CI (`api-service-gate`). | External live provider round-trips (Google Places, real OAuth) remain staging-verified. |
| In-memory rate limiter split across containers | Single-instance deployment matches ADR-0006; all product API traffic hits `api-service`'s single in-memory limiter. | Multi-instance horizontal scaling will still require a shared store (ADR-0006). |
| Additional container to operate | `api-service/dockerfile` builds a small static binary; `api-service/tests/integration/` and `make -C api-service ci` gate every change. | One extra service in Dokploy compose and health monitoring. |

## Verification

- `make -C api-service ci` — `fmt-check` (`goimports` + `gofmt`), `golangci-lint`, `scripts/lint-comprehensive.sh`, `go build ./...`, and `go test -race -cover ./...`.
- `make -C api-service itest` / `make -C api-service itest-cover` — black-box compiled-binary integration suite (`api-service/tests/integration/`, `S0`–`S7`) against Docker PostGIS with all 35 migrations and in-memory HTTP stubs for external Workers/Turnstile.
- `web/next.config.ts` `rewrites()` — verified proxy routing of `/api/*` (excluding `/api/auth/*`) to `API_SERVICE_URL`, with `web-runtime-no-pg` enforcing zero runtime Postgres access in `web/`.
