# Local Dev Stack — Real Postgres + Local Workers (Compose Full Kit, S2)

How to run CafeMood's full chain locally without any Cloudflare/R2 credentials:
a real Postgres/PostGIS via Docker, MinIO as an R2 stand-in, both Workers
under `workerd`/`miniflare` via compose, and the standalone Better Auth
service against the same local Postgres (ADR-0011). One
`docker compose up -d --wait` brings the data/worker kit; `auth-service` is
started separately because it is a Node package, not a compose service.

Why this exists: migrations 0001–0008 and the `checkin_likes` triggers were
previously validated by reasoning only (no live Postgres anywhere). The
integration suite in this doc exercises them against a real database.

## Prerequisites

- Docker (compose v2). macOS: OrbStack or Docker Desktop.
- Node 22+ (`web/`, `poi-service/`, `image-service/` each have their own
  `node_modules`).

## 1. Full kit via Compose (postgres + MinIO + D1/KV + Workers)

```bash
docker compose up -d --wait        # brings postgres, minio, miniflare-poi, miniflare-image
docker compose ps                  # all should be healthy/running
docker compose logs -f miniflare-poi miniflare-image  # tail worker logs
```

`--wait` blocks until every service with a `healthcheck` is healthy (postgres,
minio, and both workers). The bucket is created by `minio-init` (one-shot,
`mc mb` + anonymous read); it re-runs safely via `docker compose run --rm minio-init`
if you ever wipe volumes.

| Service | Image / runtime | Defaults / bindings |
| --- | --- | --- |
| postgres | `postgis/postgis:16-3.4` | `postgres://coffeemode:coffeemode@localhost:5432/coffeemode` (superuser) |
| minio | `bitnamilegacy/minio:2025.7.23-debian-12-r5` | access key `coffeemode` / secret `coffeemode123`, S3 API on `localhost:9000`, console on `localhost:9001` |
| minio-init | `bitnamilegacy/minio` (same image; bundles `mc`) | creates bucket `coffeemode` + anonymous read (mirrors a public R2 bucket) |
| miniflare-poi | `node:22-bookworm-slim` + `wrangler dev` (workerd/miniflare) | `http://localhost:8787` (host) / `http://miniflare-poi:8787` (compose network); D1 `poi-store` (`11111111-1111-…`) + KV `poi-cache` (`22222222-2222-…`) from `poi-service/wrangler.toml`; secrets via env `POI_SERVICE_TOKEN=local-dev-token`, `GOOGLE_PLACES_API_KEY=dummy` |
| miniflare-image | `node:22-bookworm-slim` + `wrangler dev` (workerd) | `http://localhost:8788` / `http://miniflare-image:8788`; R2 presigning → MinIO via `R2_ENDPOINT=http://minio:9000` (inside compose) and `R2_PUBLIC_URL=http://localhost:9000/coffeemode`; bucket `coffeemode`; secrets via `IMAGE_SERVICE_TOKEN=local-dev-token`, `R2_ACCESS_KEY_ID/SECRET` |

**Auth runs locally, not against a hosted project (ADR-0011).** Start the
standalone service against the compose Postgres:

```bash
cd auth-service
cp .env.example .env      # set BETTER_AUTH_SECRET (32+ chars) and a local Google client
npm ci
npm start                 # http://localhost:3001
```

Then run the web app with `AUTH_SERVICE_URL=http://localhost:3001` and
`BETTER_AUTH_URL=http://localhost:3000`. Google sign-in needs a local OAuth
client with `http://localhost:3000/auth/callback` registered; seeded
`auth_user`/`auth_session` rows exercise signed-in pages without one.

**Local Cloudflare script mocks.** Both workers run under `wrangler dev`
(which is `workerd` + `miniflare` under the hood) — no Cloudflare account
needed. D1/KV/R2 bindings are local: D1 lives in `.wrangler/state` inside the
named volume `poi-worker-state` (and `image-worker-state` for the image worker);
the bind mount `. :/workspace` is shadowed at `.wrangler` by the named volume, so
state is persisted across `docker compose` restarts via the volume, not as loose
files on the host. KV is in-memory via miniflare, and R2 is MinIO. The web app's
`web/.env.example` already points `POI_SERVICE_URL=http://localhost:8787` and
`IMAGE_SERVICE_URL=http://localhost:8788` at these compose services.

## 2. Migrations + integration tests

```bash
cd web
npm run db:migrate            # applies web/db/migrations/*.sql 0001→0008 in order
npm run test:integration      # = RUN_INTEGRATION=1 vitest run tests/integration
```

- `test:integration` requires a local Postgres host by default and provisions a
  per-run throwaway database (`coffeemode_test_<pid>_<random>`), applies every
  migration through the same runner, and verifies on real SQL:
  all 8 migrations + PostGIS + both `checkin_likes` triggers; the like toggle
  (like/unlike/self-like 403/legacy un-like); the 0008 no-self trigger on
  direct inserts; the 0004 sync trigger on direct and profile-cascade writes; the
  fused cafe+first-check-in transaction with `work_stats`, stored photo/gallery
  state, and consumed upload intent; `recordNavigation` and stored navigation state.
- The test DB is dropped afterwards; cleanup failures fail the run. Set
  `ALLOW_REMOTE_INTEGRATION_DB=1` only for an explicitly disposable test server.
- Plain `npm test` (unit suite) skips the integration file automatically —
  machines without Docker stay green.

## 3. Workers — compose-managed (and manual alternative)

**Compose-managed (default).** No manual `wrangler dev` needed — `docker compose
up -d --wait` already runs both workers. Their logs are:

```bash
docker compose logs -f miniflare-poi    # poi-service (D1/KV)
docker compose logs -f miniflare-image  # image-service (R2 → MinIO)
```

- `miniflare-poi` applies D1 migrations on startup (`wrangler d1 migrations apply
  poi-store --local` from `poi-service/migrations/0001_init.sql`) and then
  serves on `:8787`. Stored-POI search (`/poi/search`) works fully offline
  against local D1/KV. `/poi/resolve` hits Google Places — stub it by pointing
  `GOOGLE_PLACES_BASE_URL` at a local server.
- `miniflare-image` serves on `:8788`. With `R2_ENDPOINT=http://minio:9000`
  both presigned PUTs (`aws4fetch` SigV4) and the complete-flow `HEAD` check go
  to MinIO. `R2_PUBLIC_URL=http://localhost:9000/coffeemode` (bucket is
  anonymously readable). sharp processing runs as plain Node in
  `web/lib/images/processor.ts` — the "VPS" side is the host.

**Manual `wrangler dev` (host, still supported).** If you prefer to run workers
on the host instead of compose, stop the compose workers and run them directly:

```bash
docker compose stop miniflare-poi miniflare-image

cd poi-service
# Secrets — create poi-service/.dev.vars (gitignored), dummy values fine:
#   POI_SERVICE_TOKEN=local-dev-token
#   GOOGLE_PLACES_API_KEY=dummy
wrangler d1 migrations apply poi-store --local   # apply migrations/0001_init.sql to local D1
wrangler dev --port 8787                         # http://localhost:8787

cd image-service
# Create .dev.vars (gitignored):
#   IMAGE_SERVICE_TOKEN=local-dev-token
#   R2_ACCESS_KEY_ID=coffeemode
#   R2_SECRET_ACCESS_KEY=coffeemode123
#   R2_BUCKET_NAME=coffeemode     # MUST match the compose bucket (minio-init)
#   R2_ENDPOINT=http://localhost:9000
#   R2_PUBLIC_URL=http://localhost:9000/coffeemode
wrangler dev --port 8788                         # http://localhost:8788
```

Both paths share the same `wrangler.toml` local bindings (`poi-service/wrangler.toml`
now uses deterministic local UUIDs `111…`/`222…` so manual and compose never
reject the placeholder ids; `image-service/wrangler.toml` defaults to the local
`coffeemode` bucket and MinIO endpoints).

## 4. Web app wiring

```bash
cd web
cp .env.example .env.local
# .env.example already points data + workers at the compose kit:
#   DATABASE_URL=postgres://coffeemode:coffeemode@localhost:5432/coffeemode
#   POI_SERVICE_URL=http://localhost:8787
#   POI_SERVICE_TOKEN=local-dev-token
#   IMAGE_SERVICE_URL=http://localhost:8788
#   IMAGE_SERVICE_TOKEN=local-dev-token
# Auth service (run `auth-service` separately, see §1):
#   AUTH_SERVICE_URL=http://localhost:3001
#   BETTER_AUTH_URL=http://localhost:3000
# For production, replace those with the deployed Worker URLs and the internal
# auth-service URL.
# Staging redirect allowlist: docs/agent/pending-user-actions.md §1a.
npm run dev
```

Auth: local manual flows use the local auth-service above. Tests seed real
`auth_user`/`auth_session` rows (`web/tests/helpers/auth-db.ts`) and never need
a provider round-trip.

## 5. What still needs real Cloudflare

- Deploying either Worker — `npm run deploy -- --env <staging|production>` from
  `image-service/` or `poi-service/`; local dev needs no account, and the guarded
  entrypoint (`scripts/deploy.mjs`) refuses to ship the local-dev defaults above.
- **Web-side image display**: `web/lib/images/loader.ts` and `next.config.ts`
  hardcode the real CDN host and a build-time drift guard (`images.cafemood.app`),
  so a browser round-trip through the UI still resolves to production R2 —
  only the API/DB/image-service worker flow is local. Relaxing the drift guard
  for a local `R2_PUBLIC_URL` is a future, explicit opt-in.
- R2 lifecycle cleanup and any behavior specific to real R2 edge semantics.
- Google Places live resolution and OAuth provider round-trips (the mock's
  Google key is `dummy`; live search requires a real `GOOGLE_PLACES_API_KEY`).
