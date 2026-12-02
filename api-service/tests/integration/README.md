# CoffeeMode Go API Service — Integration Test Suite

Black-box end-to-end integration tests (`//go:build integration`) verifying the real compiled `api-service` binary against real Docker PostGIS (all 35 migrations, PostGIS spatial queries, SQL functions, triggers, constraints) and in-memory HTTP stubs for external upstreams (`poi-service`, `image-service`, Cloudflare Turnstile).

## Architecture

- **`harness.go`**, **`http_helpers.go`**, **`seed.go`**: Compiles the `api-service` binary once per test process (in `os.TempDir()`, or with `-cover` when `GOCOVERDIR` is set via `make itest-cover`), spawns it on an ephemeral `127.0.0.1:<port>` against `TEST_DATABASE_URL` and local stubs, waits for `GET /ping` -> `200`, and provides:
  - `MustTruncateAll(ctx)`: FK-safe truncation of all transactional tables while preserving the seeded CafeMood service-account profile (`00000000-0000-4000-a000-000000000001`).
  - `SeedUserSession(ctx, email, displayName, allowBeta)` / `SeedExpiredSession(...)`: inserts real `auth_user`, `auth_session`, `profiles`, and optional `beta_allowlist` rows.
  - `DoJSON`, `DoWithCookie`, `OriginHeader`, `DecodeJSON`, `DecodeMap`, `RequireStatus`.
- **`stub_poi.go`**, **`stub_image.go`**, **`stub_turnstile.go`**: In-memory `httptest.NewServer` stand-ins (`POIStub`, `ImageStub`, `TurnstileStub`).

## Scenario Matrix

| Scenario | File | Coverage |
|---|---|---|
| **S0** | `s0_boot_test.go` | `/ping`, `/metrics`, `GET/HEAD /api/health`, `/api/heartbeat` (real `SELECT 1`), `/api/config` (`runtime_config` banners + `Cache-Control`), `GET /api/session` (anonymous, authenticated, expired). |
| **S1** | `s1_auth_beta_origin_test.go` | Better Auth `cm_auth.session_token` cookie (`.signature` stripping), expired session deleted on read, CSRF `Origin` mismatch (`403 forbidden_origin`), closed-beta gate (`401` anon, `403 beta_not_allowed` + expired cookies), rate-limit (`429 rate_limited` + `Retry-After`). |
| **S2** | `s2_cafes_test.go` | `POST /api/cafes` (fused cafe + first check-in + `work_stats` + `409 cafe_exists`), PostGIS `GET /api/cafes` nearby ordering, `GET /api/cafes/:id`, `PATCH /api/cafes/:id/visibility`, `DELETE /api/cafes/:id` (`409 cafe_has_other_checkins` -> service-account transfer vs solo soft-delete), `GET /api/cafes/:id/recovery`, `GET /api/cafes/sitemap`. |
| **S3** | `s3_checkins_test.go` | `POST /api/checkins` (`201` fresh, `200` idempotency replay, incremental `work_stats`), `GET /api/checkins/last`, `PATCH /api/checkins/:id`, `DELETE /api/checkins/:id`, `POST /api/checkins/:id/like` (toggle + DB trigger `likes_count` sync + `403 self_like_forbidden`), `GET /api/cafes/:id/checkins` (`newest` + `helpful` + cursor validation). |
| **S4** | `s4_search_nav_test.go` | `GET /api/search` (PostGIS/FTS + stored POI merge + `open_now` SQL function `cafe_is_open_at` + `X-Search-Mode` / `X-Search-Cache` miss -> hit), `POST /api/navigations`, `GET /api/navigations/prompt` (guest skip + signed-in prompt), `POST /api/navigations/:id/resolve`. |
| **S5** | `s5_profile_onboarding_test.go` | `GET/PATCH /api/profile`, `GET /api/profile/cafes`, `GET /api/profile/checkins`, `GET /api/profile/export` (`Content-Disposition: attachment`, `Cache-Control: no-store`), `PATCH /api/profile/identity` (handle set, cooldown, uniqueness), `POST /api/onboarding/locate`, `DELETE /api/profile` (atomic teardown, cafe transfer to service account, `auth_user` deleted, cookies expired). |
| **S6** | `s6_places_images_test.go` | `GET /api/places/search`, `GET /api/places/autocomplete`, `GET /api/places/details`, `POST /api/places/external`, `POST /api/places/resolve` (Turnstile fail-closed + maps URL host allowlist), `POST /api/images/upload` (presign + `image_upload_intents` DB row). |
| **S7** | `s7_concurrency_and_edges_test.go` | Concurrent check-in/like/delete races, helpful-ranking snapshot pagination & expired cursor handling, photo attachment/unreferenced cleanup & edge cases. |

## Running Locally

```bash
# 1. Start PostGIS and apply migrations (via api-service/cmd/migrate)
docker compose up -d --wait postgres
DATABASE_URL=postgres://coffeemode:coffeemode@127.0.0.1:5432/coffeemode go -C api-service run ./cmd/migrate

# 2. Run all integration tests (S0-S7)
make -C api-service itest

# 3. Run integration tests with GOCOVERDIR binary coverage report
make -C api-service itest-cover

# Run a single scenario
cd api-service && go test -tags integration -count=1 -v ./tests/integration/... -run TestS2_CafesLifecycle
```
