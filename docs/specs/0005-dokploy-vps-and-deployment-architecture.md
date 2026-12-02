# 0005. Dokploy VPS Staging/Prod Separation and Webhook CI/CD Architecture

## Goal

Define and codify the canonical production-ready technical architecture for running CafeMood on a Dokploy-managed Virtual Private Server (VPS). This architecture enforces isolation between Staging and Production stacks, establishes dual Cloudflare edge and R2 storage environments, and standardizes automated webhook-based CI/CD without third-party SaaS overhead or external cost cliffs.

## Status

Accepted (2026-09-04 — BRAWUKA-50 architecture and deployment specification; revised with reviewer findings).

## Stable decisions

```text
1. Self-Hosted Dokploy VPS PaaS & Deployment Modes:
   CafeMood deploys on a dedicated self-hosted Dokploy PaaS running on a single
   hardened Linux VPS (Debian/Ubuntu LTS) with Docker Engine and Traefik reverse proxy.
   Dokploy supports two compose deployment modes:
   - Docker Swarm Stack Mode (RECOMMENDED for zero-downtime): With Docker Swarm
     initialized on the VPS (`docker swarm init`), Dokploy deploys via `docker stack deploy`,
     which honors `deploy.update_config` with `order: start-first`.
   - Plain Docker Compose Mode: Deploys via `docker compose --env-file .env.<env> up -d`
     (brief in-place container recreation), where Traefik dynamically shifts traffic
     once the new container's healthcheck passes on `/api/health`.
     Note on Compose Variable Interpolation: Variable expressions in compose files
     (`${DATABASE_URL:?...}`) interpolate from the host shell and project environment,
     not the service `env_file`. When running manually outside Dokploy, pass
     `--env-file .env.<env>` so Docker Compose resolves variables before starting containers.

2. Dual-Stack Environment Architecture (Backend & Data Isolation):
   Staging and Production environments run as separate Dokploy compose stacks,
   each backed by its own Dokploy VPS Postgres service and its own standalone
   Better Auth container (ADR-0010/0011, BRAWUKA-1082).
   - Database, storage, and backend networks are 100% isolated:
     - Staging Database: Dokploy VPS Postgres `db-staging`
       (`postgis/postgis:16-3.4`, application data, BRAWUKA-507)
     - Production Database: Dokploy VPS Postgres `db-prod`
       (`postgis/postgis:16-3.4`, application data, BRAWUKA-1011)
     - App runtime connects over `DATABASE_URL`; migrations/backups/restores run over
       `DIRECT_URL`. Both use the environment's internal service on `:5432` with
       explicit `sslmode=disable` (no published port, `dokploy-network` only).
     - Auth rows live in that same database (`public.auth_*`); no hosted auth
       project or Data API remains.
    - No host-published database port and no database DNS name outside `dokploy-network`.
      GitHub Actions `staging-journey` verification runs against an ephemeral runner-local Postgres
      container (`docker compose up -d --wait postgres`, `postgis/postgis:16-3.4`, BRAWUKA-525),
      completely decoupling ephemeral CI scratch database load from the staging database.
      The previous Dokploy VPS CI Postgres service (`coffeemode-ci-postgres`, BRAWUKA-474) and
      tunnel route are deprecated and scheduled for decommission.
     - Independent local backup dirs (`backups/staging/`, `backups/prod/`).
   - Web Ingress Network: The web containers attach to their respective backend
     bridge network plus the shared external `traefik-net` bridge for Traefik ingress.
   - Cloudflare Edge Isolation:
     - Staging: image-service-staging, poi-service-staging, coffeemode-images-staging R2 bucket,
       <staging-site-host> subdomain routing.
     - Production: image-service-prod, poi-service-prod, coffeemode-images-prod R2 bucket,
       cafemood.app apex and www routing.
3. Trunk-Based CI/CD Branching Model:
   CafeMood operates strictly on a trunk-based git workflow (Spec 0003):
   - Staging Auto-Deploy: Every merge or push to `main` triggers Staging deployment
     following successful GitHub Actions CI verification gates.
   - Production Promotion: Promoted strictly from signed Git release tags (`v*`)
     created on `main` following verified staging validation.

4. Concrete Deployment & Migration Orchestration:
   Because Dokploy compose webhooks do not execute arbitrary host lifecycle scripts,
   deployments are orchestrated via `deploy/dokploy/deploy-release.sh` (which delegates to
   the DevOps lifecycle suite in `scripts/devops/` per `docs/devops/LIFECYCLE.md`):
   - Step 1: Pre-migration database backup (`deploy/dokploy/backup-postgres.sh`)
   - Step 2: Database schema migration execution (`go -C api-service run ./cmd/migrate`, applying `api-service/db/migrations/*.up.sql`)
   - Step 3: Deployment trigger (Dokploy webhook or compose pull/up)
   - Auth image: published by `.github/workflows/auth-image.yml`; set
     `AUTH_IMAGE` in the auth Compose project environment and apply it after the
     schema migration step, never before it. The first-cutover operator must also
     pass the same digest to the release pipeline (`--auth-image` or exported
     `AUTH_IMAGE`): the pipeline cannot read the auth project environment.
     `upgrade-*.sh` recreates the auth container when the digest differs and
     fails the release when `/health` is not healthy
   - Auth rollback: `rollback-prod.sh` restores the auth digest recorded for the
     target release boundary together with the web image, and stops `auth-<env>`
     when that boundary predates the auth container
   - Step 4: Post-deployment automated smoke test (`deploy/dokploy/smoke-test.sh`)

   Post-ADR-0012, `api-service` owns the single-source-of-truth SQL migrations
   (`api-service/db/migrations/*.up.sql`), applied via `api-service/cmd/migrate`
   or on `api-service` container start when `RUN_MIGRATIONS_ON_BOOT=true`
   (fail-closed: migration failure blocks the start). Step 2 keeps its place for
   the pre-deploy backup ordering, and `web/` is a thin frontend with zero
   runtime `pg` imports.

5. Lean CI/CD & Zero External SaaS Overhead:
   In strict accordance with the Founder Manifesto (Spec 0000, Principle 5: Extreme
   Cost-Efficiency), no commercial APM or third-party monitoring platforms (e.g. Datadog,
   New Relic, or third-party Lighthouse SaaS) are permitted.
   - Exception: Lightweight HTTP log sink webhooks for application-level alerts were
     permitted (the retired 429 rate-limit ingest per Spec 0001 §DG129). **No such
     sink exists any more** — application logs go to Grafana Cloud over OTLP, which
     the stack already pays for, so this exception is currently unused. Core
     container health checks, CI gates, and deployment verification remain 100%
     self-hosted.

6. Database Safety & Migration Invariants:
   - Automated database snapshot/backup is MANDATORY prior to executing any schema
     migration in production.
   - Migrations adhere strictly to zero-downtime rules: nullable columns or default
     values on additions, concurrent index creation (CONCURRENTLY), and non-breaking DDL.
   - Destructive DDL (DROP TABLE, DROP COLUMN) is strictly forbidden without explicit
     Owner approval and two-phase data deprecation.

7. Cloudflare Dual Services & CDN Edge Invariants:
   - Dedicated credentials and bindings for Staging vs. Production Cloudflare services.
   - Cloudflare CDN edge rules MUST bypass caching on Better Auth cookies
     (`cm_auth.` / `__Secure-cm_auth.` / `cm_viewer`),
     Set-Cookie headers, and every request carrying a non-default-locale signal
     (locale= cookie, zh Accept-Language); the zone plan has no custom cache keys,
     so locale safety is a bypass contract, not a Vary (BRAWUKA-821/834).
   - Cloudflare Managed Transforms must inject CF-IPCity and CF-IPCountry visitor
     location headers for city resolution (DG128).

8. Secret Hygiene:
   - Database credentials, Dokploy API/deploy tokens, auth signing/Google
     secrets, and Cloudflare tokens MUST NEVER be committed to git.
   - Secrets are managed exclusively via Dokploy environment variables and Multica agent env.
```

## Architecture & service mapping blueprint

### 1. Service topology & container architecture

Dokploy manages multi-service Docker Compose stacks behind an integrated Traefik reverse proxy. Incoming traffic arrives at the VPS on ports 80 and 443, where Traefik handles TLS termination (Let's Encrypt automated ACME HTTP/DNS challenge) and routes to target application containers via Docker network labels. With BRAWUKA-238 the Cloudflare-proxied path terminates at `cloudflared` (token-mode tunnel, `restart: unless-stopped`), which forwards to Traefik over `traefik-net` — no inbound ports need to stay open for tunneled hostnames.

In addition to the application stacks, Dokploy historically managed an isolated CI Postgres service (`coffeemode-ci-postgres`, BRAWUKA-474). Per Owner decision (2026-09-18, BRAWUKA-525), GitHub Actions `staging-journey` has migrated to an ephemeral runner-local Postgres container (`docker compose up -d --wait postgres`), eliminating Cloudflare Tunnel, Access Service Token, and VPS external dependencies. The Dokploy `coffeemode-ci-postgres` service and `ci-db.cafemood.app` tunnel route are deprecated and scheduled for decommission after verification.

```text
                                  Internet
                                     │
                    ┌────────────────┴────────────────┐
                    │     Cloudflare Edge Network     │
                    │   (WAF / DNS / Proxy / SSL)     │
                    └────────────────┬────────────────┘
                                     │
                                     ▼
                                     │ (tunnel → traefik-net)
                                     │
                    ┌────────────────┴────────────────┐
                    │      Traefik Reverse Proxy      │
                    │      (:80 / :443 TLS Term)      │
                    └────────┬───────────────┬────────┘
                             │               │
                             │ (traefik-net) │
                             │               │
             Host: <staging-site-host>    │ Host: cafemood.app
                             │               │
            ┌────────────────▼───┐       ┌───▼────────────────┐
            │   Staging Stack    │       │  Production Stack  │
            ├────────────────────┤       ├────────────────────┤
            │ coffeemode-web-    │       │ coffeemode-web-    │
            │ staging (:3000)    │       │ prod (:3000)       │
            │         │          │       │         │          │
            │ DATABASE_URL ──────┼──┐    │ DATABASE_URL ──────┼──┐
            └────────────────────┘  │    └────────────────────┘  │
                                    ▼                           ▼
                    ┌───────────────────────┐   ┌───────────────────────┐
                    │ Coffeemode-staging-db │   │ Coffeemode-prod-db    │
                    │ PostGIS 16 on VPS     │   │ PostGIS 16 on VPS     │
                    │ dokploy-network :5432 │   │ dokploy-network :5432 │
                    └───────────────────────┘   └───────────────────────┘
                     (auth-staging)               (auth-prod)

               GitHub Actions CI Runner (staging-journey)
                                    │
                                    ▼ (runner-local container)
                    ┌───────────────────────────────┐
                    │ runner-local postgres         │
                    │ (docker compose postgres)     │
                    │ (postgis/postgis:16-3.4)      │
                    │ Ephemeral scratch test DBs    │
                    └───────────────────────────────┘
```

### 2. Network & storage isolation guarantees

1. **Network topology**:
   - `coffeemode-staging-network`: Isolated bridge connecting `coffeemode-web-staging` and `cloudflared-staging`.
   - `coffeemode-prod-network`: Isolated bridge connecting `coffeemode-web-prod` and `cloudflared-prod`.
   - `traefik-net`: External bridge shared by the web tier (`web-staging`, `web-prod`), the tunnel tier (`cloudflared-staging`, `cloudflared-prod`), and Traefik for HTTP ingress routing.
   - Application databases run as Dokploy Postgres services on each stack's own bridge
     network (`coffeemode-staging-network` / `coffeemode-prod-network`). Cross-env
     isolation is enforced at the container, volume, database, and role level.
   - Dokploy CI Postgres (`coffeemode-ci-postgres`) is deprecated (BRAWUKA-525; staging-journey
     runs on runner-local postgres). When deployed, it ran in an isolated Docker network with
     port 5432 bound to localhost (127.0.0.1) on the VPS, forwarded privately over Cloudflare Tunnel
     (`ci-db.cafemood.app`), with zero public inbound ports open.
   - No database port is published on the VPS. The application reaches `coffeemode-*-db` over
     `dokploy-network` on `:5432` with `sslmode=disable`; there is no host or public route.
2. **Persistent storage mounts**:
   - Local backup dirs: `backups/staging/` (retention: 7 days), `backups/prod/` (retention: 14 days local, 30 days R2).
   - Application postgres data volumes: one named volume per environment,
     never shared (ADR-0010).
   - CI Postgres data volume is local and ephemeral (BRAWUKA-474); scratch databases are
     created and dropped per test suite and are excluded from backups and `backup-postgres.sh`.

3. **Resource allocation & limits**:
   - `coffeemode-web-prod`: CPU limit: 2.0 cores, Memory limit: 2 GB (Reservation: 1.0 core, 1 GB).
   - `coffeemode-web-staging`: CPU limit: 1.0 core, Memory limit: 1 GB.
   - `db-staging` / `db-prod`: CPU limit: 1.5 cores (Reservation: 0.5 cores), Memory limit: 1536 MB (Reservation: 512 MB).
   - `coffeemode-ci-postgres` (deprecated, pending decommission): CPU limit: 2.0 cores (Reservation: 0.5 cores), Memory limit: 2048 MB (Reservation: 512 MB).
   - `cloudflared-staging` / `cloudflared-prod`: CPU limit: 0.5 core, Memory limit: 256 MB (Reservation: 0.1 core, 64 MB).

### 3. Cloudflare dual services & edge matrix

The full three-environment matrix — including local development, auth image
digests, Postgres connection modes, and access rules — is canonical in
spec 0010 §1. The table below covers the deployed staging/production edge only.
| Dimension | Staging Environment | Production Environment |
| --- | --- | --- |
| Primary Web Domain | `<staging-site-host>` | `cafemood.app` (apex) |
| Secondary Web Domain | None | `www.cafemood.app` (301 redirect to apex) |
| Cloudflare Proxy Mode | Orange-cloud (Proxied) | Orange-cloud (Proxied) |
| SSL / TLS Encryption | Full (Strict) | Full (Strict) |
| Min TLS Version | TLS 1.2 (observe, then tighten to 1.3) | TLS 1.2 (observe, then tighten to 1.3) |
| Edge Caching Rule | Bypass cache for all routes | Cache HTML shells (`s-maxage`); Bypass on `cm_auth.`/`cm_viewer`/`locale` cookies & `Set-Cookie` |
| Edge Locale Safety (intended policy) | Bypass all routes | Cache `/cafes/*` only when the request cannot resolve to a non-default locale — no `locale=` cookie, no `zh` in Accept-Language (i18n/request.ts precedence: cookie → Accept-Language → en). Custom cache keys are unavailable on this zone's plan, so safety is a bypass contract; generated `deploy/dokploy/cache-rules.json` (contract) + `deploy/dokploy/cloudflare-cache-rules.json` (deployable payload incl. the response-phase Set-Cookie no-store rule, BRAWUKA-834; complement fallback BRAWUKA-836) |
| Cloudflare Managed Transforms | Add visitor location headers (`CF-IPCity`, `CF-IPCountry`) | Add visitor location headers (`CF-IPCity`, `CF-IPCountry`) |
| Image Storage (R2 Bucket) | `coffeemode-images-staging` | `coffeemode-images-prod` |
| Public Image CDN Domain | `<staging-images-host>` | `images.cafemood.app` (`R2_ALLOWED_PUBLIC_HOSTS` in `web/lib/images/constants.ts`) |
| Image Worker Service | `image-service-staging` | `image-service-prod` |
| POI Worker Service | `poi-service-staging` | `poi-service-prod` |
| Worker D1 Database | `poi-store-staging` | `poi-store` |
| Worker KV Namespace | `poi-cache-staging` | `poi-cache` |
| Auth Service | `auth-staging` container (reviewed digest) | `auth-prod` container (same digest) |
| Rate Limiter Backend | `memory` (single container, ADR-0006) | `memory` (single container, ADR-0006; a multi-replica deploy needs a new shared-store decision — the Postgres backend was deleted by BRAWUKA-378) |

## CI/CD & deployment flow specification

### 1. Trunk-based deployment pipeline & trigger conditions

```text
  Developer PR ──> CI Gates (ci.yml) ──> Merge to main
                                              │
                     ┌────────────────────────┴────────────────────────┐
                     ▼                                                 ▼
             Staging Pipeline                                 Production Promotion
          (Automated from main)                             (Signed tag v* on main)
                     │                                                 │
                     ▼                                                 ▼
          deploy-release.sh staging                         deploy-release.sh prod
  ┌─────────────────────────────────────────┐           ┌─────────────────────────────────────────┐
  │ 1. backup-postgres.sh staging           │           │ 1. backup-postgres.sh prod              │
  │ 2. api-service/cmd/migrate (migrations) │           │ 2. api-service/cmd/migrate (migrations) │
  │ 3. Dokploy webhook / compose + poll     │           │ 3. Dokploy webhook / compose + poll     │
  │ 4. smoke-test.sh staging                │           │ 4. smoke-test.sh prod                   │
  └─────────────────────────────────────────┘           └─────────────────────────────────────────┘
```

1. **Staging Continuous Deployment Flow**:
   - **Trigger**: Merge or push to `main` branch after GitHub Actions test gates pass.
   - **Execution**: Run `deploy/dokploy/deploy-release.sh staging`:
     1. Creates staging database backup (`backup.sh --env staging --reason pre-migration` against the staging `DIRECT_URL`).
     2. Applies schema migrations over `DIRECT_URL` (staging service, internal `:5432`) via repo checkout.
     3. Triggers Dokploy staging deploy webhook (or `docker compose up -d`) and polls `/api/health` for convergence.
     4. Executes automated smoke tests (`deploy/dokploy/smoke-test.sh staging`).

2. **Production Promotion Flow**:
   - **Trigger**: Creation of signed Git release tag `v*` on `main` following staging verification, **plus manual owner approval** (GitHub Environment `production` required reviewer) **plus a green `staging-journey` run on the promoted commit** (spec 0010 §5 owns this boundary).
   - **Execution**: Run `deploy/dokploy/deploy-release.sh prod`:
     1. Creates mandatory production database backup (`backup.sh --env prod --reason pre-migration` against the production `DIRECT_URL`).
     2. Applies schema migrations over `DIRECT_URL` (production service, internal `:5432`) via repo checkout.
     3. Triggers Dokploy production deployment and polls `/api/health` for release convergence.
     4. Executes automated smoke tests (`deploy/dokploy/smoke-test.sh prod`).
### 2. Zero-downtime container rolling swap strategy

When the VPS runs in Docker Swarm mode, Dokploy stack deployments honor:

```yaml
deploy:
  update_config:
    order: start-first
    failure_action: rollback
    delay: 5s
    monitor: 15s
    max_failure_ratio: 0
```

- Traefik probes `GET /api/health` every 5 seconds.
- In Swarm mode, the new container starts and attains healthy status before the old container is drained and stopped.
- In plain Compose mode, container swap is fast in-place, and Traefik directs incoming HTTP requests to the healthy container.

### 3. Database safety & rollback runbook

1. **Pre-migration snapshot**:
   `scripts/devops/backup.sh --env <env> --reason pre-migration` executes `pg_dump -Fc`
   against the environment's `DIRECT_URL` (internal `:5432`, `sslmode=disable`)
   before every migration, using the client whose major matches the server
   (`scripts/devops/lib/pg-client.sh`).
   REQUIRED: the VPS database is the only running copy, so `pg_dump → R2`
   (`s3://coffeemode-backups/<env>/`) is the only offsite copy.
   Snapshots are stored in `backups/<env>/coffeemode_${ENV}_pre-migration_<tier>_<TIMESTAMP>.dump.gz`.
   Retention: 14 days locally for production (30 days in R2), 7 days locally for staging.

2. **Zero-downtime migration rules** (migrations run over `DIRECT_URL`, the internal service handle):
   - Adding columns: MUST be nullable or specify a constant default (`DEFAULT '...'`).
   - Adding indexes: MUST use `CREATE INDEX CONCURRENTLY` to avoid table locking.
   - Modifying columns: Add new column, backfill data, switch application code, drop old column in a subsequent release.
   - Destructive DDL (`DROP TABLE`, `DROP COLUMN`) is prohibited without explicit Owner approval and data deprecation across two release cycles.

3. **Rollback runbook**:
   - **Application rollback**: Roll back to the previous Git commit/image tag via Dokploy dashboard or webhook.
   - **Database rollback**:
     ```bash
     scripts/devops/restore.sh --env prod --file backups/prod/coffeemode_prod_pre-migration_<tier>_<TIMESTAMP>.dump.gz --yes
     ```
   - **Recovery drill** (non-destructive, always on staging):
     ```bash
     scripts/devops/restore.sh --env staging --file <backup>.dump.gz --drill
     ```

### 4. Scheduled jobs & nightly recompute architecture (Dokploy Cron)

Per BRAWUKA-475, the nightly work_stats recompute and Helpful ranking snapshot execution migrated from GitHub Actions to Dokploy VPS cron:
- **Zero GitHub Secrets Leakage**: `DATABASE_URL` (production pooled connection string) does not enter GitHub secrets or CI environments; it remains strictly confined to the Dokploy environment on the VPS host.
- **Execution Window**: Scheduled daily at 02:00 UTC (`0 2 * * *`), comfortably clear of the 03:00 UTC staging-journey verification window.
- **Canonical Orchestrator**: `deploy/dokploy/nightly-recompute.sh` invokes `npm run recompute:work-stats && npm run snapshot:helpful-ranking` within the production web container via `docker exec`.
- **Deployment Reconfigurability**:
  - *Dokploy Scheduled Job*: Created as an `application` schedule on `coffeemode-web-prod` (`0 2 * * *`, command: `[ -f /app/.env ] && set -a && . /app/.env && set +a; if [ -d web ]; then cd web; fi; if ! (npm run recompute:work-stats && npm run snapshot:helpful-ranking); then if [ -n "$MULTICA_AUTOPILOT_WEBHOOK_URL" ]; then node -e 'const url=process.env.MULTICA_AUTOPILOT_WEBHOOK_URL; if(url){await fetch(url,{method:"POST",headers:{"content-type":"application/json"},body:JSON.stringify({job:"nightly-recompute",error:"Nightly recompute execution failed in container",run:"dokploy:schedule:nightly-recompute"}),signal:AbortSignal.timeout(10000)}).catch(()=>{});}'; fi; exit 1; fi`).
  - *VPS Host Crontab Alternative*: `0 2 * * * /path/to/coffeemode/deploy/dokploy/nightly-recompute.sh >> /var/log/nightly-recompute.log 2>&1`.
  - *Current status (2026-09-21, BRAWUKA-598)*: the schedule is **disabled**. It is bound to `coffeemode-web-prod`, which has never been deployed (BRAWUKA-500, owner-deferred), so Dokploy aborts every run at container lookup — `Container not found for application 'app-bypass-solid-state-pixel-pyvr1z'` — before the command executes. Re-enable it as part of BRAWUKA-500 once the prod container is running; the command above is byte-identical to the live schedule. The prod app env also still lacks `DATABASE_URL` and `MULTICA_AUTOPILOT_WEBHOOK_URL`, both of which the job needs.
- **Failure Alerting & Self-Healing Webhook (BRAWUKA-476)**:
  - *Dual-Layer Defense*: Script-level failure trap in `deploy/dokploy/nightly-recompute.sh` catches application-level non-zero exits, formatting structured JSON error lines and POSTing `{"job":"nightly-recompute","error":"<summary>","run":"<log_pointer>"}` to `MULTICA_AUTOPILOT_WEBHOOK_URL`. In addition, Dokploy native custom webhook notification is configured with the same endpoint to capture platform-level/container failures.
  - *Autopilot Self-Healing*: The webhook triggers Multica Autopilot `CoffeeMode 运维告警自愈` (`4b90855b-46b2-481f-aeb5-0d739b8dc394`), which automatically provisions an incident ticket (`[AUTO-OPS] Dokploy 定时任务失败告警 <date>`) assigned to DevOps for immediate triage and remediation.
### 5. Automated smoke test verification checklist
- [ ] Healthcheck endpoint `GET /api/health` returns `{"ok":true}` and version/boot_time markers with HTTP 200.
- [ ] Root page `GET /` returns HTTP 200 with HTML shell and title CafeMood.
- [ ] PostGIS spatial query `GET /api/cafes?lat=1.3521&lng=103.8198&radius_km=5` returns HTTP 200 with `{"cafes":[...]}`.
- [ ] Next.js standalone static asset resolution: extracts `/_next/static/` asset path from `/` and verifies HTTP 200.
- [ ] Security header: `X-Content-Type-Options: nosniff`.
- [ ] Cloudflare Worker POI service proxy: `GET /api/places/search?q=coffee` returns HTTP 200.
- [ ] Cloudflare R2 images CDN edge connectivity: probes public image CDN host and verifies edge responsiveness (HTTP 200, 403, or 404).

## Edge cases

| Scenario | Architectural Handling |
| --- | --- |
| VPS host reboot or crash | Dokploy and Docker daemon restart on system boot. Containers configure `restart: unless-stopped`. Traefik recovers Let's Encrypt certificates from persistent acme.json volume. |
| Production database migration failure | Pre-migration snapshot exists. Deploy pipeline (`deploy-release.sh`) halts prior to deployment swap. The live container continues serving traffic against the unmodified schema. |
| Cloudflare CDN caching session cookies | Traefik / Next.js emit `Cache-Control: private, no-cache` on authenticated responses. Cloudflare CDN cache rule explicitly configured to BYPASS caching whenever a request cookie starts with `cm_auth.` / `cm_viewer` or a response carries `Set-Cookie`. |
| Locale cache poisoning | Next.js App Router sets `s-maxage` on public pages (`/cafes/[id]`, sitemaps) and negotiates locale via `locale` cookie → `Accept-Language`. The zone plan has no custom cache keys, so the Cloudflare rule caches `/cafes/*` only for requests that cannot resolve to a non-default locale (bypass on `locale=` cookie and `zh` Accept-Language) — a locale-signalled request can never be served a cross-locale shell (BRAWUKA-821/834). |
| Docker disk space exhaustion from images | Dokploy scheduled system prune removes dangling images and exited build containers. Host backup retention policy prunes local archives older than 14 days (prod) or 7 days (staging). |
| Webhook-mode deployment race | Dokploy deploys asynchronously following webhook trigger. Deploy pipeline polls `/api/health` until release tag or boot_time updates before executing smoke tests, preventing false green certification of the pre-existing container. |
## Acceptance criteria

```text
- docs/specs/0005-dokploy-vps-and-deployment-architecture.md is indexed in docs/specs/README.md.
- Dual-stack Staging and Production isolation rules are codified across compute, database, storage, and edge.
- Docker Compose configuration templates exist for both Staging and Production in deploy/dokploy/.
- Concrete release orchestrator script exists in deploy/dokploy/deploy-release.sh.
- Dokploy Postgres services (prod + staging, PostGIS 16), backup/restore scripts with a drill, and the zero-downtime migration protocol are documented and implemented (ADR-0010).
- Automated smoke test script exists in deploy/dokploy/smoke-test.sh.
- Comprehensive operational lifecycle runbook exists in docs/devops/LIFECYCLE.md.
- .agents/scripts/preflight.sh and .agents/scripts/harness-self-test.sh pass with no errors or broken links.
- Spec 0010 is indexed in docs/specs/README.md and owns the three-environment
  matrix and secret-ownership rules this spec references.
```
