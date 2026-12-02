# Dokploy VPS Deployment Artifacts & Automation

This directory contains Dokploy VPS deployment configurations, operational scripts, and automation hooks for CoffeeMode (Architecture: `docs/specs/0005-dokploy-vps-and-deployment-architecture.md`).

## Contents

- `docker-compose.prod.yml`: Production Compose stack for VPS deployment.
- `docker-compose.staging.yml`: Staging Compose stack for VPS deployment.
- `docker-compose.auth.prod.yml` / `docker-compose.auth.staging.yml`: Single-service Auth Compose projects — the deployed auth vehicle (BRAWUKA-1093). See “Standalone Auth Container”.
- `.env.prod.example` / `.env.staging.example`: Application environment templates (mounted into the web container — no bootstrap or recovery credentials).
- No auth env template: the auth-only Compose project reads every auth value from its Dokploy Environment tab, mounts no secret file and commits none (BRAWUKA-1108).
- `.env.prod.db.example`: Postgres initialization inputs for `db-prod` only (`POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD`, `APP_DB_PASSWORD`).
- `nightly-recompute.sh`: Canonical script for nightly `work_stats` recompute and Helpful ranking snapshot.
- `deploy-release.sh`: Production release deployment orchestrator with zero-downtime rolling restart.
- `backup-postgres.sh` / `restore-postgres.sh`: Database backup and disaster recovery drill scripts.
- `smoke-test.sh`: Post-deployment automated smoke tests (health, static assets, spatial queries, workers).
- `cache-rules.json`: Policy contract for the `/cafes/*` shell cache — generated from `web/config/app.yaml` `seo.shellCache` by `web/scripts/generate-cache-rules.mjs` (`npm run gen:cache-rules`); `npm run check:cache-rules` fails CI on drift.
- `cloudflare-cache-rules.json`: Deployable Cloudflare ruleset bodies (`http_request_cache_settings` + `http_response_cache_settings`) generated from the same policy — the exact payload `scripts/devops/apply-cache-rules.sh` applies to the zone (BRAWUKA-834). Never hand-edit: the hand-maintained v7 payload drifted into a catch-all bypass that disabled the allow rule (BRAWUKA-836).

## Web Image Build Arguments (BRAWUKA-981)

The running web services (`coffeemode-web-staging` / `coffeemode-web-prod`) are **Dokploy applications**, not the `web-*` services in the two compose files: Dokploy builds `web/Dockerfile` with context `/web` and starts the result as a Swarm service. Their build arguments live in the Dokploy application config ("Build Arguments"), so they are not version-controlled here — which is exactly how the staging image shipped with `APP_ENV` unset (BRAWUKA-981).

`APP_ENV` is a required build argument of the image:

| Application | Build arguments |
| --- | --- |
| `coffeemode-web-staging` | `APP_ENV=staging`, `API_SERVICE_URL=http://api-staging:8080` |
| `coffeemode-web-prod` | `APP_ENV=production`, `API_SERVICE_URL=http://api-prod:8080` at cutover |

`web/Dockerfile` fails the build when it is missing or any other value, because the value cannot be recovered later: `next.config.ts` serializes the CSP at build time from `APP_ENV`, and the Cloudflare zone injects the Web Analytics beacon into every hostname, so an unset value bakes a policy that blocks that beacon on every page load. `resolveR2PublicHost` reads the same variable and falls back to the production CDN without it. The runtime `env_file` / application environment does **not** supply build arguments; setting `APP_ENV` there only fixes the runtime heartbeat, never the CSP.

`API_SERVICE_URL` is also a required build argument (BRAWUKA-1122, ADR-0012). `next.config.ts` evaluates `rewrites()` during `next build`, so the api-service destination is baked into `routes-manifest.json`; the same variable in the runtime environment only serves SSR fetches (`web/lib/api-client.ts`). An image built without it answers every product `/api/*` with 404 even when the container env sets it — the exact outage that took staging down on 2026-12-03. `web/Dockerfile` now fails closed when the argument is absent. Set both copies on the web Dokploy application.

Adding a build argument to the image requires the matching `ARG` in `web/Dockerfile` and a Dokploy application setting. The staging and production compose files declare `APP_ENV` as a build arg too, for the manual `docker compose up` path only.

## Standalone API Container (BRAWUKA-1122, ADR-0012)

The Go product API is not part of the web image. `api-staging` runs as its own
single-service Dokploy Compose project, separate from the web application:

| Environment | Dokploy Compose project | Compose file |
| --- | --- | --- |
| staging | `coffeemode-api-staging` | `docker-compose.api.staging.yml` |
| production | `coffeemode-api-prod` (at the prod cutover) | not yet written |

The file declares only `api-staging` on the external `dokploy-network`, with
the network alias `api-staging`. **The cutover is internal-only**: there is no
Traefik router and no published port. `/api/*` reaches the container through
the web application's same-origin rewrite (`web/next.config.ts`), so the web
Dokploy application needs `API_SERVICE_URL=http://api-staging:8080` in both its
build arguments and its runtime environment (see above). `/api/auth/*` stays on
the web container's auth passthrough, and `/api/health` answers from the Go
service.

Set these keys in the **API Compose project environment** (the Dokploy Compose
service's Environment tab, or a `--env-file` for a manual run):

| Key | Required | Value |
| --- | --- | --- |
| `DATABASE_URL` | yes | the staging app database (PostGIS 16) |
| `POI_SERVICE_URL` / `POI_SERVICE_TOKEN` | yes | poi-service staging Worker origin and bearer token |
| `IMAGE_SERVICE_URL` / `IMAGE_SERVICE_TOKEN` | yes | image-service staging Worker origin and bearer token |
| `TURNSTILE_SECRET_KEY` | yes | Turnstile secret for `POST /api/places/resolve` |
| `API_IMAGE` | no | pin a locally built tag; defaults to `coffeemode-api-staging:latest` |
| `RUN_MIGRATIONS_ON_BOOT` | no | leave `false` on staging until the ledger is converted (below) |

**Migration ledger (follow-up):** the staging `schema_migrations` table was
written by the retired `web/scripts/migrate.mjs` runner as `(name, applied_at)`
and already carries all 35 migrations through `0035_better_auth.sql`.
`api-service` uses the golang-migrate `(version, dirty)` shape, so
`RUN_MIGRATIONS_ON_BOOT=true` fails against this database until the ledger is
converted. The schema is current, so staging runs with it off; convert the
ledger before the next migration lands.

Manual render of the deployed artifact:

```bash
cd deploy/dokploy
DATABASE_URL=<database url> \
POI_SERVICE_URL=<worker url> POI_SERVICE_TOKEN=<token> \
IMAGE_SERVICE_URL=<worker url> IMAGE_SERVICE_TOKEN=<token> \
TURNSTILE_SECRET_KEY=<secret> \
  docker compose -p coffeemode-api-staging \
    -f docker-compose.api.staging.yml config
```

## Standalone Auth Container (BRAWUKA-1082, ADR-0011)

Auth is not part of the web image. `auth-staging` / `auth-prod` run one reviewed
`AUTH_IMAGE` digest built from `auth-service/Dockerfile` by
`.github/workflows/auth-image.yml`; neither environment builds its own.

### Deployed vehicle: one auth-only Compose project per environment (BRAWUKA-1093)

Auth deploys as its own single-service Dokploy Compose project, separate from
the web application:

| Environment | Dokploy Compose project | Compose file |
| --- | --- | --- |
| staging | `coffeemode-auth-staging` | `docker-compose.auth.staging.yml` |
| production | `coffeemode-auth-prod` (at the prod cutover) | `docker-compose.auth.prod.yml` |

Each file declares only `auth-<env>` on the external `dokploy-network`, with
the network alias `auth-<env>`. **The first cutover is internal-only**: there
is no Traefik router and no published port. `/api/auth/*` reaches the container
through the existing same-origin passthrough
`web/app/api/auth/[...all]/route.ts`, so the web Dokploy application needs only
`AUTH_SERVICE_URL=http://auth-<env>:3001`. `/auth/callback` stays on the web
route and forwards to `/api/auth/callback/google`, so the Google console
registration does not change. The direct `PathPrefix('/api/auth')` router stays
unconfigured in the deployed stack.

Set these keys in the **auth Compose project environment** (the Dokploy Compose
service's Environment tab, or a `--env-file` for a manual run):

| Key | Required | Value |
| --- | --- | --- |
| `AUTH_IMAGE` | yes | reviewed `ghcr.io/...@sha256:<digest>`; an empty value fails the deploy |
| `DATABASE_URL` | yes | the same database the web application uses |
| `BETTER_AUTH_URL` | yes | canonical public origin the auth service issues cookies for; an empty value fails the deploy |
| `BETTER_AUTH_SECRET` | yes | 32+ character signing secret; an empty value fails the deploy |
| `GOOGLE_CLIENT_ID` | yes | Google OAuth client ID for this environment; an empty value fails the deploy |
| `GOOGLE_CLIENT_SECRET` | yes | its secret; an empty value fails the deploy |
| `SERVICE_ACCOUNT_ID` | no | leave unset; the default `00000000-0000-4000-a000-000000000001` is the only supported value (BRAWUKA-1094) |

**Leave `SERVICE_ACCOUNT_ID` unset** (BRAWUKA-1094). The default UUID is the
only supported value. `api-service/db/migrations/0016_seed_service_account.up.sql` seeds
that profile in every database, and `identityBackfillPending` in
`auth-service/src/auth.mjs` exempts exactly one UUID — the configured one. A
non-default override therefore makes the seeded row the orphan: the guard
returns `identity_backfill_pending` and blocks every sign-in, even when the auth
project and the web application carry the same override. An override needs a
later migration that moves the seeded `profiles` row and re-labels the
service-maintained cafes; until that ships, do not set the variable anywhere.

The deployed auth-only project mounts **no secret file** (BRAWUKA-1108). All
four auth values — `BETTER_AUTH_URL`, `BETTER_AUTH_SECRET`, `GOOGLE_CLIENT_ID`
and `GOOGLE_CLIENT_SECRET` — are set in the Compose project environment above,
and the compose file carries only `${VAR:?}` guards. Do not write them into a
file under the repository checkout. This app has no web service, so the
project environment is not shared with the web application; the web container
never receives the signing secret or either Google value.

A **manual whole-stack run** (`docker-compose.staging.yml` /
`docker-compose.prod.yml`) is different: those legacy files still mount
`.env.auth.<env>` and read all four values from it. Create that file by hand
next to the compose file for such a run only; it is gitignored, and no
template ships (BRAWUKA-1108). Never commit it.

The whole-stack files stay for local/manual runs only. For auth they are not
the deployment vehicle: they also declare `web-*`, `cloudflared-*` and (prod)
`db-*`, so deploying one next to the live stack starts a second web container
and a second tunnel connector, and their auth service joins a `traefik-net`
that the host does not have (Traefik watches only `dokploy-network`).

Manual render of the deployed artifact:

```bash
cd deploy/dokploy
AUTH_IMAGE=<reviewed digest> DATABASE_URL=<database url> \
BETTER_AUTH_URL=<public origin> BETTER_AUTH_SECRET=<32+ char secret> \
GOOGLE_CLIENT_ID=<google client id> GOOGLE_CLIENT_SECRET=<google client secret> \
  docker compose -p coffeemode-auth-staging \
    -f docker-compose.auth.staging.yml config
```

- The auth service uses all four auth values from the Compose project
  environment. The `auth_*` tables are created by
  `api-service/db/migrations/0035_better_auth.up.sql` via the `api-service`
  migration step (`api-service/cmd/migrate` / `RUN_MIGRATIONS_ON_BOOT=true`).

### `SERVICE_ACCOUNT_ID` stays at the default (BRAWUKA-1092, BRAWUKA-1094)

`auth-staging` / `auth-prod` read `SERVICE_ACCOUNT_ID` from the **compose
project environment**: the shell or `--env-file` used for `docker compose`
interpolation, or the Dokploy Compose Environment of the stack. The running web
service is a separate Dokploy Application, so it reads the same name from **the
web application's environment**. Both resolve to the same fixed UUID when the
variable is absent:

`00000000-0000-4000-a000-000000000001`

**Do not override it in either place.** The default is the only supported value
(BRAWUKA-1094), and holding the same override in both environments is still not
enough. `api-service/db/migrations/0016_seed_service_account.up.sql` seeds the default
profile in every database, and the identity-backfill guard exempts only the
configured UUID:

- With a non-default `SERVICE_ACCOUNT_ID`, the seeded row becomes the orphan.
  The guard returns `identity_backfill_pending` and blocks every sign-in, even
  when the auth project and the `coffeemode-web-<env>` application carry the
  same override.
- With the default everywhere, the seeded row is the exempt one and the guard
  passes.

A future override needs a migration that moves the seeded `profiles` row to the
new UUID and re-labels the cafes already handed to the service account
(`cafes.created_by`), then a dry run that shows the guard clear. Until such a
migration ships, leave the variable unset in both environments. The default is
repeated in `auth-service/src/auth.mjs`, `api-service/service/cafes/meta.go`, and both
compose files; `web/tests/devops/compose-env-contract.test.ts` fails when any
copy drifts.

### Cutover order (mandatory)

1. Deploy the web image that contains migration 0035; wait for `web-<env>` to
   be healthy.
2. Export Supabase auth and run the backfill dry-run:
   `cd web && node scripts/auth-identity-migration.mjs --input export.json`.
3. Run the same command with `--apply`.
4. Re-run the dry-run. Require **0 conflicts**, the expected user/account
   counts, and every non-service-account profile has an `auth_user` row.
5. Ensure the Compose project environment holds `AUTH_IMAGE`, `DATABASE_URL`,
   `BETTER_AUTH_URL`, `BETTER_AUTH_SECRET`, `GOOGLE_CLIENT_ID` and
   `GOOGLE_CLIENT_SECRET`, then start the `coffeemode-auth-<env>` Compose
   project. Only now may the first sign-in create users.

The auth service refuses OAuth sign-in and session creation with
`identity_backfill_pending` while any non-service-account profile lacks an
`auth_user` row. A fresh database with no profiles passes the guard. Running
auth before the backfill would mint a new UUID on first sign-in and make the
later backfill abort with `email_bound_to_other_user`.

### Publishing the auth image

No `v*` tag convention exists yet, so the operative path is a manual dispatch:

1. GitHub Actions → **Auth Image** → **Run workflow**, on `main` or the
   release commit.
2. Copy the `ghcr.io/<owner>/coffeemode-auth@sha256:<digest>` line from the
   run summary.
3. Set `AUTH_IMAGE` to that digest in the auth Compose project environment
   (`coffeemode-auth-staging`; later `coffeemode-auth-prod`). The release
   pipeline cannot read the Dokploy project environment, so pass the same
   digest with `--auth-image` (or export `AUTH_IMAGE`) in the shell that runs
   it. The whole-stack `.env.staging` / `.env.prod` copy is not read for the
   auth boundary.
4. Deploy the auth-only Compose project once (`-p coffeemode-auth-<env>`).
   The release pipeline never creates it: a pinned digest with no project
   fails the release.
5. Run the release pipeline. `upgrade-staging.sh` / `upgrade-prod.sh` applies
   the digest to the existing project, recreates the container when it differs,
   waits for `/health`, and records the digest in the production release
   boundary.

Never deploy `latest` or a mutable tag.
- `/health` is the container healthcheck. Its query reads `auth_user`, so a
  database that has not run migration 0035 leaves the container unhealthy and
  unable to receive sign-in traffic. A Traefik load-balancer probe applies only
  if the direct `PathPrefix('/api/auth')` router is enabled later.
- The auth image is part of the release boundary (BRAWUKA-1091).
  `upgrade-*.sh` reads `--auth-image`, then `AUTH_IMAGE` from the release
  environment (not the whole-stack `.env.<env>`), recreates the auth container
  when the digest differs, and waits for `/health`. A mutable tag fails the run; the 64-zero placeholder is
  treated as "not configured" so pre-cutover releases still run.
- `AUTH_SURFACE` selects the deployment surface. The default is `compose`: the
  script applies the auth Compose project with an explicit `-p
  coffeemode-auth-<env>`, then resolves the container by the
  `com.docker.compose.project` / `com.docker.compose.service` labels. With the
  BRAWUKA-1093 project names, Compose v2 names the containers
  `coffeemode-auth-staging-auth-staging-1` and
  `coffeemode-auth-prod-auth-prod-1`. Set `AUTH_SURFACE=swarm` only when auth is
  actually deployed as a Swarm service; that path uses
  `coffeemode-auth-<env>_auth-<env>` and `docker service update`. The surface is
  never inferred from `docker info`.
- `rollback-prod.sh` restores the digest recorded for the target boundary, or
  stops the auth container when that boundary predates it.
  `backups/prod/releases.log` rows are
  `<timestamp>|<web tag>|<auth digest>|<snapshot>`; the older three-field rows
  still resolve as auth-less boundaries.
- `SERVICE_ACCOUNT_ID` stays at the default
  `00000000-0000-4000-a000-000000000001` (BRAWUKA-1094). The release script does
  not read the Dokploy Compose project environment, so it renders the compose
  file's default. Do not export an override into the release shell either: the
  identity-backfill guard then blocks every sign-in (see above).
- Staging rollback is manual. There is no `rollback-staging.sh`: re-run
  `upgrade-staging.sh` with the previous web tag and `AUTH_IMAGE`, then restore
  the staging snapshot with
  `scripts/devops/restore.sh --env staging --file <archive> --recreate --yes`.

## Edge Cache Rules: Contract vs Deployable Ruleset (BRAWUKA-834)

`cache-rules.json` is the **policy contract** — the declared scope, TTLs, `sharedCacheAcrossLocales` invariant and `bypass.*` signals. `cloudflare-cache-rules.json` is the **deployable payload** the zone runs. Both are generated from `web/config/app.yaml` `seo.shellCache` via `web/lib/cache-policy.ts` (`npm run gen:cache-rules`); `npm run check:cache-rules` fails CI on drift in the `application-static` job. Never hand-edit either file: the hand-maintained v7 payload drifted into a catch-all bypass that disabled the allow rule (BRAWUKA-836).

`scripts/devops/apply-cache-rules.sh` is the deployment consumer: `--dry-run` prints the payload, `--apply` PUTs each phase entrypoint with `CLOUDFLARE_API_TOKEN` + `CLOUDFLARE_ZONE_ID`. It runs the checker on the exact file and phase it is about to PUT, so a payload that fails the contract, names another phase, or makes the cache-eligible rule unreachable never reaches the zone.

The contract declares no custom cache keys — they are unavailable on this zone's plan — so its signals live under `bypass.*` and locale safety is enforced with bypass rules instead of cache-key inputs.

**Rule order is load-bearing.** Cloudflare evaluates rules in order and the **last matching** action wins, so in the request phase the cache-eligible rule is **last** and every bypass precedes it. A bypass rule can only win where the cache-eligible rule does not match, because that rule's own expression excludes the session cookie, the locale cookie, `zh` `Accept-Language` and staging. The first revision of the payload (`ed012ff0`) had the cache-eligible rule first and the catch-all bypass last, which made caching unreachable for every request; `f6cfc3b0` moved the catch-all first.

The **response phase** implements the contract's `bypass.onResponseSetCookie`: a `/cafes/*` response that carries `Set-Cookie` is pinned `no-store`, so a response the origin marks private can never enter the shared cache. The request-side session-cookie bypass covers the session-refresh path, but it is a request-side proxy for a response-side property; the response rule is what makes the clause enforceable at the edge.

`scripts/devops/check-cache-policy.mjs` is the checked relationship between the two files. It evaluates the payload the way Cloudflare does (last match wins) for representative requests in both phases — default locale, `zh` header, `locale=zh` cookie, session cookie, staging, out-of-scope, and a `Set-Cookie` response — and requires the payload to implement every signal the contract declares: each active `cache: true` rule must carry the exact negation of every declared cookie, cookie prefix, `Accept-Language` substring and hostname, extracted as top-level conjuncts by token depth rather than by substring, so a partial value (`locale=fr`), a case-folded literal (`"SB-"`) or a negated compound fails closed instead of being waved through. It also requires every cache-eligible rule to keep `edge_ttl.mode: respect_origin` with no `default` override, pins every non-cacheable status to `no-store` (304 exempt on purpose), and checks the response-phase `Set-Cookie` no-store rule; disabled rules are skipped the way the edge skips them. The representative cases and payload-shape checks live in `scripts/devops/lib/cache-policy-checks.mjs`, the contract-to-payload coverage in `scripts/devops/lib/cache-policy-coverage.mjs`, and the evaluator they share in `scripts/devops/lib/rules-language.mjs`; the retained suites are `web/tests/devops/apply-cache-rules.test.ts` (applier, zero-PUT refusals) and `web/tests/devops/cache-rules-drift.test.ts` (generated artifacts and their outcomes). The guard is bounded to this policy shape: it is not a general Cloudflare Rules-language prover, and the representative request table is a regression net, not a proof over arbitrary policies.

## Schema Migrations on Every Deploy (BRAWUKA-690, ADR-0012)

`api-service` owns the single-source-of-truth SQL migrations (`api-service/db/migrations/*.up.sql`), applied via `api-service/cmd/migrate` (or `RUN_MIGRATIONS_ON_BOOT=true` on container boot) using the `golang-migrate` `schema_migrations` ledger:

- **Why**: the Dokploy deploy path (`build` + `up`) had no migration step, so `schema_migrations` trailed the repo and queries touching newer columns failed with Postgres `42703` (staging `cafes.source` → `/api/cafes/[id]` 500, BRAWUKA-688 → BRAWUKA-690).
- **When**: every `api-service` container start (when `RUN_MIGRATIONS_ON_BOOT=true`) or explicit `cmd/migrate` pre-deploy step. Current ledger → no-op; concurrent starts are serialized by `golang-migrate` advisory locking, and each pending migration runs in its own transaction.
- **Environment**: uses `DATABASE_URL`. No additional Dokploy configuration, schedule, or webhook is required.
- **Fail-closed**: a migration error exits the container non-zero, so a drifted schema is never served (`restart: unless-stopped` retries on staging; prod's `deploy.update_config.failure_action: rollback` keeps the previous task).
- **Prod first deploy (BRAWUKA-500)**: running `api-service` with `RUN_MIGRATIONS_ON_BOOT=true` (or invoking `cmd/migrate` before starting traffic) migrates the prod database before accepting requests.
- `web/` is a thin frontend with zero runtime `pg` imports and does not run SQL migrations at startup.

## Nightly Recompute & Autopilot Failure Alerting (BRAWUKA-475 / BRAWUKA-476)

The nightly recompute job is scheduled daily at **02:00 UTC** (`0 2 * * *`), executing drift-correcting `work_stats` recomputation and time-decayed Helpful ranking snapshots (`DG148`).

> **Status 2026-09-21 (BRAWUKA-598): the schedule is disabled.** It is bound to
> `coffeemode-web-prod`, which has never been deployed (BRAWUKA-500, owner-deferred),
> so Dokploy aborts each run at container lookup — `Container not found for
> application 'app-bypass-solid-state-pixel-pyvr1z'` — before the command runs.
> Re-enable it as part of BRAWUKA-500 once the prod container is up. The command
> below is byte-identical to the live schedule.

### 1. Dual-Layer Failure Notification Architecture

1. **Dokploy Scheduled Job Inline Callback (Container Safe)**:
   - Production image `node:22-alpine` does not contain `curl`. Dokploy application schedule `nightly-recompute` executes natively with `node -e fetch` for zero external dependencies and safe JSON escaping.
   - Exact configured command in Dokploy Scheduled Jobs:
     ```sh
     [ -f /app/.env ] && set -a && . /app/.env && set +a; if [ -d web ]; then cd web; fi; if ! (npm run recompute:work-stats && npm run snapshot:helpful-ranking); then if [ -n "$MULTICA_AUTOPILOT_WEBHOOK_URL" ]; then node -e 'const url=process.env.MULTICA_AUTOPILOT_WEBHOOK_URL; if(url){await fetch(url,{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({job:"nightly-recompute",error:"Nightly recompute execution failed in container",run:"dokploy:schedule:nightly-recompute"}),signal:AbortSignal.timeout(10000)}).catch(()=>{});}'; fi; exit 1; fi
     ```
2. **Script-Level Execution Hook (`nightly-recompute.sh`)**:
   - Canonical orchestrator for host VPS crontab (`Option B`) or manual maintenance runs.
   - Catches recompute failures, database connection errors, or unexpected non-zero process exits via an internal `EXIT` trap.
   - Uses `node -e fetch` as primary alerting mechanism, with automatic fallback to `curl` or `wget` if Node is unavailable.
   - Structured error log lines to stderr and POST payload:
     ```json
     {
       "job": "nightly-recompute",
       "error": "<error summary>",
       "run": "<run pointer>"
     }
     ```
3. **Dokploy Platform Notification Fallback**:
   - Configured in Dokploy Settings → Notifications as a **Custom Webhook** notification pointing to the same autopilot webhook endpoint.
   - Captures scheduling-layer, container-level, or build errors as defense-in-depth.
### 2. Environment Variables

- `MULTICA_AUTOPILOT_WEBHOOK_URL`: Webhook URL for failure alerting. Configured in Dokploy Environment Variables (never committed to git or exposed in CI logs).
- `CONTAINER_NAME` (optional): Override target container name.
- `DATABASE_URL`: Production pooled database connection string (kept strictly in Dokploy VPS environment).

### 3. Incident Self-Healing Workflow

Upon receiving a failure webhook, the Multica Autopilot **CoffeeMode 运维告警自愈** (`4b90855b-46b2-481f-aeb5-0d739b8dc394`) automatically triggers:
- Creates an incident issue: `[AUTO-OPS] Dokploy 定时任务失败告警 <date>`.
- Assigns to DevOps Engineer with failure summary and run context.
- Diagnoses root causes (database latency, connection pooling, container status, script errors) and initiates remediation.
