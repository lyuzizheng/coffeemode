# 0010. Environments and Secrets

## Goal

Define the canonical local / staging / production environment matrix and the
ownership rules for every secret and credential, so that "local development and
integration tests run against staging" is safe, repeatable, and auditable.

This spec owns **which backends exist per environment and who may hold which
secret**. Spec 0003 owns **how the test layers and CI gates run** against them;
spec 0005 owns **how the VPS, Dokploy stacks, and Cloudflare edge are wired**.
When a decision touches more than one of these, the matrix below is the single
source of truth and the other specs reference it.

## Status

Accepted (BRAWUKA-335; revised 2026-11-30 by BRAWUKA-1082 / ADR-0011: Supabase
Auth is retired in favour of a standalone Better Auth container per
environment).

## Stable decisions

### 1. Environment matrix

One row per environment. No cell may be left implicit — a backend not listed
here does not exist for that environment.

| Dimension | Local (developer machine) | Staging | Production |
| --- | --- | --- | --- |
| Auth service | local `auth-service` (`:3001`, Docker or `npm start`) + local Postgres | standalone `auth-staging` container (internal `:3001`) | standalone `auth-prod` container (internal `:3001`) |
| Auth providers | Google when a local client is configured; otherwise seeded `auth_session` rows for tests | Google OAuth | Google OAuth |
| Auth image | local build from `auth-service/Dockerfile` | reviewed `AUTH_IMAGE` digest | same reviewed `AUTH_IMAGE` digest |
| Postgres instance | `postgis/postgis:16-3.4` container (docker-compose) | Dokploy VPS Postgres (`postgis/postgis:16-3.4`, app data, BRAWUKA-507) | Dokploy VPS Postgres (`postgis/postgis:16-3.4`, app data, ADR-0010) |
| Postgres connection | `localhost:5432` direct | runtime + migrations: `dokploy-network` internal `:5432` (`sslmode=disable`); CI journey: runner-local `localhost:5432` | runtime + migrations: `dokploy-network` internal `:5432` (`sslmode=disable`), no published port |
| Object storage | MinIO container (compose) | R2 `coffeemode-images-staging` | R2 `coffeemode-images-prod` |
| Backup storage | none | R2 `coffeemode-backups/staging/` (7-day local retention) | R2 `coffeemode-backups/prod/` (14-day local, 30-day R2) |
| Workers | miniflare-poi / miniflare-image (compose, `wrangler dev --local`) | `poi-service-staging`, `image-service-staging` (D1 `poi-store-staging`, KV `poi-cache-staging`) | `poi-service-prod`, `image-service-prod` (D1 `poi-store`, KV `poi-cache`) |
| Web domain | `localhost:3000` | `<staging-site-host>` | `cafemood.app` + `www.cafemood.app` (301) |
| Image CDN domain | MinIO local URL | `<staging-images-host>` | `images.cafemood.app` |
| Who can access | the developer only | public URL; test data only, no real user data | public; real user data |

### 2. Data-store ruling (resolves the spec 0001 / `.env.example` contradiction)

**Application data and auth rows for both environments live in Dokploy VPS Postgres; the hosted Supabase project is retired (ADR-0010/0011, BRAWUKA-1082).**
Staging moved first (BRAWUKA-507, owner decision 2026-09-20) to
the staging service; production follows on its own service
(`postgis/postgis:16-3.4`, reachable over `dokploy-network` at `:5432`,
`sslmode=disable`, no published port). Concrete hosts live in the project's
private infrastructure record (BRAWUKA-1016). Both env files reflect the internal
connection shape; `DATABASE_URL` and `DIRECT_URL` name the environment's own
service. Restores, drills and `rollback-prod.sh` use a separate operator-only
`STAGING_RESTORE_URL` / `PROD_RESTORE_URL` exported in the shell: the authorized
recovery role that can drop and recreate the PostGIS extension. The recovery URL
is never stored in a compose `env_file` (`.env.prod`, `.env.staging`): those
files are mounted into the web container, so a credential there would be
readable by the application (BRAWUKA-1015). Postgres bootstrap inputs
(`POSTGRES_*`, `APP_DB_PASSWORD`) live in `deploy/dokploy/.env.prod.db`, mounted
by `db-prod` only. The application
role is `LOGIN` without `SUPERUSER` or `CREATEDB` and is never a restore source
(ADR-0010 §3). The original all-Supabase ruling in spec 0001 §Data layer and the
2026-08-28 revision of ADR-0002 are superseded for the data layer; ADR-0011
supersedes the retained hosted Auth. The UUID identity contract and OAuth
callback path are unchanged.

For CI testing, post-merge verification (`staging-journey`) runs against an ephemeral
runner-local Postgres container (`postgis/postgis:16-3.4`, started via
`docker compose up -d --wait postgres`, BRAWUKA-525). This replaces the earlier
external Dokploy CI Postgres / Cloudflare Access tunnel path (BRAWUKA-474), eliminating
tunnel latency, Access token secrets, Dokploy dependency, and network ECONNRESET
jitter while completely isolating scratch database creation and teardown from the
environment database. Staging auth runs in its own container against the
environment database; there is no hosted auth project.
Local development keeps a **local** `postgis/postgis:16-3.4` container as the
default `DATABASE_URL` and a local auth-service container. Both are local, so
the dev loop stays offline-capable and can never write shared staging rows.

### 3. Authentication and test-session acquisition

Auth runs in a standalone Better Auth container per environment (ADR-0011,
BRAWUKA-1082). It stores `auth_user`, `auth_session`, `auth_account`, and
`auth_verification` in the environment's own Postgres. The browser talks to
`/api/auth/*` on the same origin; the web passthrough route
`web/app/api/auth/[...all]/route.ts` forwards it to `AUTH_SERVICE_URL`
(`http://auth-<env>:3001`). The deployed auth-only project has no Traefik
router and no published port (BRAWUKA-1093). OAuth callbacks keep the existing
`/auth/callback` registration. Sign-in starts with a same-origin
`POST /auth/sign-in`; the route returns the auth service's redirect and copies
its `Set-Cookie` headers onto it, so the browser stores the OAuth state cookie
(BRAWUKA-1110).

- **Local manual development**: run `auth-service` against the local Postgres
  (`AUTH_SERVICE_URL=http://localhost:3001`, `BETTER_AUTH_URL=http://localhost:3000`).
  Google sign-in needs a local Google client; without one, seeded
  `auth_user`/`auth_session` rows exercise every signed-in surface.
- **Unit / component tests**: no auth service. Route suites mock
  `@/lib/auth/get-user`; component suites use the static provider list.
- **Integration tests against local Postgres**: a real `auth_user` +
  `auth_session` row and the `cm_auth.session_token` cookie. The token is the
  opaque value the production verifier reads; no JWT is minted.
- **Staging journey suites**: a per-run session is inserted into the staging
  database (or a runner-local clone) and deleted in `afterAll`. Interactive
  Google OAuth stays a manual staging check, never an automated gate.
- **Agent-QA sessions**: `scripts/agent-qa/session.mjs` inserts a session row
  from `STAGING_DATABASE_URL`; the connection string never reaches the browser
  or a prompt.
- **Secrets**: all four auth values — `BETTER_AUTH_URL`, `BETTER_AUTH_SECRET`,
  `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` — are the auth Compose
  project's environment (the Dokploy Environment tab of
  `coffeemode-auth-<env>`). The deployed auth-only project mounts no secret
  file, so a clean clone deploy reads only the compose file (BRAWUKA-1108). A
  manual whole-stack run reads all four from a hand-created
  `.env.auth.<env>` (`deploy/dokploy/README.md`). The web container receives
  `AUTH_SERVICE_URL` and `BETTER_AUTH_URL`, never the signing or provider
  secret. No `NEXT_PUBLIC_*` variable carries a secret.
- **Image provenance**: `auth-image.yml` builds one image from
  `auth-service/Dockerfile` (Docker Official Node base + the official
  `better-auth` npm package) and publishes its digest. Both environments
  deploy that digest; no environment builds its own.
- **Rotations**: rotate `BETTER_AUTH_SECRET` by deploying a new value and
  accepting one forced re-login. Rotate the Google client in its console and
  the auth env together; existing sessions remain valid because their rows do
  not depend on the provider token.
### 4. Shared-staging data isolation

- **Scratch databases per suite**: every staging-bound suite provisions its own
  database `{prefix}_{pid}_{uuid}` via `provisionTestDatabase`
  (`web/tests/helpers/db.ts`) on the runner-local postgres container (BRAWUKA-525),
  cloned from a migrated template database, and drops it in `afterAll`. This
  mechanism gives strong isolation and is parallel-safe while keeping the
  environment database pristine.
- **Hard rule**: no test may write the shared staging business schema
  (`profiles`, `cafes`, `checkins`, …). Guards: `assertSafeSeedClient` /
  `assertSafeSeedTarget` fail closed, and any non-local `DATABASE_URL` requires
  `ALLOW_REMOTE_INTEGRATION_DB=1`. A `host`/`hostaddr`/`socketPath` query
  override is refused by default for the same reason — it would dial a host the
  URL does not name — and the same single opt-in lifts both checks; it is not a
  per-parameter switch, and it never covers an unreadable connection string.
  `web/scripts/lib/test-db-policy.mjs` owns the rule for every caller.
- **Agent-QA exception**: agent-QA journeys get a narrow, enumerated exception
  to the hard rule — not a general relaxation:
  - Agent-QA writes enter the shared staging business schema **only through the
    deployed application's own API surface** (same code paths a real user's
    browser uses), under `agent-qa-*` auth identities.
  - Fixture/script writes to the business schema remain prohibited — the
    exception does not weaken `assertSafeSeedClient` / `assertSafeSeedTarget` or
    the scratch-DB rule for staging-bound suites.
  - Every agent-QA run must produce a written-entity ledger (ids + types) for
    auditability and cleanup.
- **Orphan sweep**: `web/scripts/cleanup-stale-test-dbs.mjs --apply` drops
  leftover scratch DBs (name pattern + zero backends). The staging journey
  runner executes it after every run.
- **Serialization**: staging runs are serialized — one journey run at a time,
  enforced by the workflow `concurrency` group (§5) and the runner's own guard.
  With the runner-local postgres container (BRAWUKA-525), there is no shared
  cross-runner database state to protect; the workflow concurrency group serializes
  runs to avoid concurrent load on the shared staging auth/database service.
  Within a run, Vitest workers each get their own scratch DB.
- **Required privilege**: the role behind `STAGING_DATABASE_URL` has
  `CREATEDB` and superuser privileges on the runner-local postgres container
  (`postgresql://coffeemode:coffeemode@localhost:5432/coffeemode`, hardcoded in
  workflow).
- **Rejected alternatives**: shared-schema + truncate (races, pollutes business
  data); transaction rollback (cannot span HTTP requests); a separate database
  per run (cost, config drift, provision latency).

### 5. CI/CD gate ownership and secret boundaries

- **PR gates stay hermetic**: `ci.yml` never depends on staging, live provider
  keys, or external network services (spec 0003 test policy). A staging outage
  must never block a merge.
- **`staging-journey` gate**: a dedicated workflow
  (`.github/workflows/staging-journey.yml`) running `run-staging-journey.sh` on
  `push` to `main`, on a nightly `schedule`, and on `workflow_dispatch`.
  `concurrency: staging-journey` with `cancel-in-progress: false` serializes
  runs. Secrets come from the GitHub Environment `staging`. Failure opens a
  tracking issue / notifies; it never blocks PR merge. (Closes G5: the script
  previously had no CI entry.)
- **Production promotion**: signed tag `v*` on `main` **plus** manual owner
  approval (GitHub Environment `production` required reviewer) **plus** a green
  `staging-journey` run on the promoted commit. Spec 0005 §CI/CD owns the
  release mechanics; this spec owns the approval boundary.
- **Secret ownership matrix**:

| Secret | Lives in | Never in |
| --- | --- | --- |
| `BETTER_AUTH_SECRET` | `coffeemode-auth-<env>` Compose project environment (Dokploy Environment tab); no mounted secret file (BRAWUKA-1108). `.env.auth.<env>` only for a manual whole-stack run | web container, client bundle, `NEXT_PUBLIC_*`, prompts, committed files |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | `coffeemode-auth-<env>` Compose project environment (Dokploy Environment tab) for the deployed auth-only project; `.env.auth.<env>` only for a manual whole-stack run (`deploy/dokploy/README.md`, BRAWUKA-1102) | web container, client bundle, `NEXT_PUBLIC_*`, prompts, committed files |
| prod `DATABASE_URL`/`DIRECT_URL` | Dokploy prod env, GH Environment `production` | local `.env`, client bundle, `NEXT_PUBLIC_*` |
| staging `DATABASE_URL` / `STAGING_DATABASE_URL` | Dokploy staging env, GH Environment `staging` | client bundle, `NEXT_PUBLIC_*`, prompts, committed files |
| `AUTH_IMAGE` digest, `AUTH_SERVICE_URL` | Dokploy env / compose | — (non-secret routing values) |
| R2 access keys, Cloudflare tunnel/API tokens | Dokploy env, GH Environment per env | local `.env` unless actively debugging that integration |
| `OTEL_EXPORTER_OTLP_HEADERS` (Grafana Cloud OTLP gateway Basic auth) | Dokploy env per env | — (ingest-only token; never `NEXT_PUBLIC_*`) |
| `TURNSTILE_SECRET_KEY` (Cloudflare siteverify) | Dokploy env per env | client bundle, `NEXT_PUBLIC_*` — the paired `NEXT_PUBLIC_TURNSTILE_SITE_KEY` is public by design and reaches the bundle only via the Dockerfile build arg (BRAWUKA-564) |


- **Client bundle rule**: only `NEXT_PUBLIC_*` values may reach the browser.
  Anything that can write (auth secret, Google secret, R2 keys, DB URLs) is
  server-side.

### 6. Threshold ownership

This spec introduces no new tunable numbers. Should one become necessary (e.g.
a scratch-DB retention TTL), it lands in `web/config/app.yaml` and is mirrored
in spec 0009 §3 per that spec's two-location rule — never inline in a script.

## Edge cases

| Scenario | Handling |
| --- | --- |
| Staging auth container unreachable during a PR | Nothing happens — PR gates are hermetic by design; only the post-merge/nightly `staging-journey` reports failure. |
| Crashed staging run leaves scratch DBs | Next run's `cleanup-stale-test-dbs.mjs --apply` sweep drops them (name pattern + zero backends). |
| Concurrent staging runs | Workflow `concurrency` group serializes; a second runner instance exits on the script-level guard. |
| Auth secret leaks into a client bundle | `secret-scan` (gitleaks) + the `NEXT_PUBLIC_*`-only rule above; rotate the secret and force one re-login. |
| Developer offline | Local Postgres + local auth-service keep the full dev loop working; Google sign-in is the only network-dependent step. |
| Test user left behind on staging | `afterAll` deletes the session and user; a failed run leaves a `test+*` auth row that the next run's cleanup removes — no business data. |

## Tests / acceptance criteria

- This spec is indexed in `docs/specs/README.md` and cross-referenced from
  specs 0001 (data layer), 0003 (test layers / CI design), and 0005 (edge
  matrix / promotion flow).
- The matrix in §1 names a concrete backend for every environment × dimension
  cell; "TBD" is not a valid cell.
- `web/.env.example` and `web/README.md` no longer claim a self-hosted Postgres
  for app data.
- Spec 0003 records: the staging-journey layer, the registered↔measured
  set-equality rule, and the hermetic-PR / staging-verification gate split.
- Spec 0005 records the manual-approval + staging-green promotion boundary.
- `.agents/scripts/preflight.sh` and `.agents/scripts/harness-self-test.sh`
  pass; independent semantic review per `.agents/docs-semantic-review.md`.
