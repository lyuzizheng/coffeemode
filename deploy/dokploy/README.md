# Dokploy VPS Deployment Artifacts & Automation

This directory contains Dokploy VPS deployment configurations, operational scripts, and automation hooks for CoffeeMode (Architecture: `docs/specs/0005-dokploy-vps-and-deployment-architecture.md`).

## Contents

- `docker-compose.prod.yml`: Production Compose stack for VPS deployment.
- `docker-compose.staging.yml`: Staging Compose stack for VPS deployment.
- `docker-compose.auth.prod.yml` / `docker-compose.auth.staging.yml`: Single-service Auth Compose projects — the deployed auth vehicle (BRAWUKA-1093). See “Standalone Auth Container”.
- `.env.prod.example` / `.env.staging.example`: Application environment templates (mounted into the web container — no bootstrap or recovery credentials).
- `.env.auth.prod.example` / `.env.auth.staging.example`: Auth-container-only templates (`BETTER_AUTH_URL`, `BETTER_AUTH_SECRET`) for a **manual whole-stack run**. The auth-only Compose project does not mount them: it reads all four auth credentials from its Dokploy Environment tab (BRAWUKA-1102/1107); never into the web container.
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

| Application | Build argument |
| --- | --- |
| `coffeemode-web-staging` | `APP_ENV=staging` |
| `coffeemode-web-prod` | `APP_ENV=production` |

`web/Dockerfile` fails the build when it is missing or any other value, because the value cannot be recovered later: `next.config.ts` serializes the CSP at build time from `APP_ENV`, and the Cloudflare zone injects the Web Analytics beacon into every hostname, so an unset value bakes a policy that blocks that beacon on every page load. `resolveR2PublicHost` reads the same variable and falls back to the production CDN without it. The runtime `env_file` / application environment does **not** supply build arguments; setting `APP_ENV` there only fixes the runtime heartbeat, never the CSP.

Adding a build argument to the image requires the matching `ARG` in `web/Dockerfile` and a Dokploy application setting. The staging and production compose files declare `APP_ENV` as a build arg too, for the manual `docker compose up` path only.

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
| `BETTER_AUTH_URL` | yes | public origin of this environment (`https://staging.cafemood.app`); an empty value fails the deploy |
| `BETTER_AUTH_SECRET` | yes | signing secret, 32+ random characters; an empty value fails the deploy |
| `GOOGLE_CLIENT_ID` | yes | Google OAuth client ID for this environment; an empty value fails the deploy |
| `GOOGLE_CLIENT_SECRET` | yes | its secret; an empty value fails the deploy |
| `SERVICE_ACCOUNT_ID` | no | default `00000000-0000-4000-a000-000000000001`; must match the web app when overridden |

**A `SERVICE_ACCOUNT_ID` override must exist in the auth Compose project
environment, not only on the web application** (BRAWUKA-1090 review). The
identity-backfill guard treats every profile without an `auth_user` row as
orphaned except this UUID; a mismatch blocks every sign-in.

**No auth credential comes from a file in the deploy checkout** (BRAWUKA-1107).
Dokploy clones the repository into a fresh `code/` directory at each deploy, so
a gitignored `.env.auth.<env>` placed there disappears (or never exists) and the
deploy fails with `env file ... not found`. The signing pair and the Google pair
are Compose project credentials: the Dokploy Environment tab of
`coffeemode-auth-<env>`. This app has no web service, so the project environment
is not shared with the web application; the web container never receives the
signing secret or either Google value.

A **manual whole-stack run** (`docker-compose.staging.yml` /
`docker-compose.prod.yml`) is different: those files still mount
`.env.auth.<env>`, and have no project-level Google entry. Create that file by
hand next to the compose file for that run and add all four keys; never commit
it.

The whole-stack files stay for local/manual runs only. For auth they are not
the deployment vehicle: they also declare `web-*`, `cloudflared-*` and (prod)
`db-*`, so deploying one next to the live stack starts a second web container
and a second tunnel connector, and their auth service joins a `traefik-net`
that the host does not have (Traefik watches only `dokploy-network`).

Manual render of the deployed artifact:

```bash
cd deploy/dokploy
AUTH_IMAGE=<reviewed digest> DATABASE_URL=<database url> \
BETTER_AUTH_URL=<public origin> BETTER_AUTH_SECRET=<signing secret> \
GOOGLE_CLIENT_ID=<google client id> GOOGLE_CLIENT_SECRET=<google client secret> \
  docker compose -p coffeemode-auth-staging \
    -f docker-compose.auth.staging.yml \
    --env-file .env config
```

- The auth service uses `DATABASE_URL`, the signing pair and the Google pair
  from the Compose project environment. The `auth_*` tables are created by
  `web/db/migrations/0035_better_auth.sql` via the web entrypoint migration
  step.

### Set `SERVICE_ACCOUNT_ID` in both places (BRAWUKA-1092)

`auth-staging` / `auth-prod` read `SERVICE_ACCOUNT_ID` from the **compose
project environment**: the shell or `--env-file` used for `docker compose`
interpolation, or the Dokploy Compose Environment of the stack. It defaults to
`00000000-0000-4000-a000-000000000001`. The running web service is a separate
Dokploy Application, so it reads the same name from **the web application's
environment**. An override must exist in both, with the same UUID:

1. the compose project environment of the stack that runs `auth-<env>`;
2. the environment of the `coffeemode-web-<env>` application.

A value only on the web application leaves the auth containers on the default.
The identity-backfill guard then treats the configured service-account profile
as an orphan and blocks every sign-in with `identity_backfill_pending`. The
reverse (auth only) makes the web app attribute service-maintained cafes to the
default UUID. The default is repeated in `auth-service/src/auth.mjs`,
`web/lib/db/cafes/meta.ts` and both compose files;
`web/tests/devops/compose-env-contract.test.ts` fails when any copy drifts.

### Cutover order (mandatory)

1. Deploy the web image that contains migration 0035; wait for `web-<env>` to
   be healthy.
2. Export Supabase auth and run the backfill dry-run:
   `cd web && node scripts/auth-identity-migration.mjs --input export.json`.
3. Run the same command with `--apply`.
4. Re-run the dry-run. Require **0 conflicts**, the expected user/account
   counts, and every non-service-account profile has an `auth_user` row.
5. Ensure the Compose project environment holds `AUTH_IMAGE`, `DATABASE_URL`,
   `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`, then start the
   `coffeemode-auth-<env>` Compose project. Only now may the first sign-in
   create users.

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
- Only the default `SERVICE_ACCOUNT_ID` is supported by pipeline-driven
  releases until BRAWUKA-1094. A non-default value must be exported into the
  environment that runs the release (or added to the env file passed to the
  render); the Dokploy Compose project environment alone is not read by the
  release script.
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

## Schema Migrations on Every Deploy (BRAWUKA-690)

Every web container runs the idempotent migration runner (`web/scripts/migrate.mjs`) **before** the Next.js server starts, via the image entrypoint `web/docker-entrypoint.sh`:

- **Why**: the Dokploy deploy path (`build` + `up`) had no migration step, so `schema_migrations` trailed the repo and queries touching newer columns failed with Postgres `42703` (staging `cafes.source` → `/api/cafes/[id]` 500, BRAWUKA-688 → BRAWUKA-690).
- **When**: every container start — each staging/prod deploy, `docker compose up`, swarm task replacement, and restart. Current ledger → no-op; concurrent starts are serialized by `pg_advisory_lock`, and each pending migration runs in its own transaction.
- **Environment**: uses the container's own `DATABASE_URL` — the injection both compose files already declare (`${DATABASE_URL:?...}` + `env_file`). No additional Dokploy configuration, schedule, or webhook is required.
- **Fail-closed**: a migration error exits the container non-zero, so a drifted schema is never served (`restart: unless-stopped` retries on staging; prod's `deploy.update_config.failure_action: rollback` keeps the previous task). With `DATABASE_URL` unset (local/CI runs without a database) migrations are skipped and the app keeps its documented fail-closed `db_unavailable` contract.
- **Prod first deploy (BRAWUKA-500)**: the gate lives in the image, so the first `web-prod` start migrates the prod database before the server accepts traffic — no manual step to forget.
- The manual pre-deploy path (`upgrade-staging.sh` / `upgrade-prod.sh` migration step, run from a repo checkout) still works; the entrypoint re-verifies the ledger at start, so drift cannot reappear even when a deploy skips the script.

Image requirement: `web/Dockerfile` copies `db/migrations` and `docker-entrypoint.sh` into the runtime stage — those `COPY` lines are load-bearing, do not remove them.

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
