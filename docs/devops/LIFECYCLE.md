# CafeMood End-to-End DevOps & Infrastructure Lifecycle Plan

This document establishes the canonical operational lifecycle, deployment runbooks, and disaster recovery procedures for CafeMood. It governs cold-start server provisioning, automated dual-stack staging/production upgrades, zero-downtime rolling swaps, and offsite disaster recovery in accordance with Spec 0000 (Founder Manifesto, Principle 5: Extreme Cost-Efficiency) and Spec 0005 (Dokploy VPS Staging/Prod Separation and Webhook CI/CD Architecture).

---

## Table of Contents

1. [Core Principles & Invariants](#1-core-principles--invariants)
2. [Dual-Stack Architecture & Isolation Matrix](#2-dual-stack-architecture--isolation-matrix)
3. [Lifecycle Phase Breakdown](#3-lifecycle-phase-breakdown)
   - [Phase 1: Local Development & Preflight Verification](#phase-1-local-development--preflight-verification)
   - [Phase 2: Pull Request & Automated CI Gates](#phase-2-pull-request--automated-ci-gates)
   - [Phase 3: Staging Continuous Deployment](#phase-3-staging-continuous-deployment)
   - [Phase 4: Production Promotion & Zero-Downtime Deployment](#phase-4-production-promotion--zero-downtime-deployment)
   - [Phase 5: Instant Production Rollback](#phase-5-instant-production-rollback)
   - [Phase 6: Automated Backups & Disaster Recovery](#phase-6-automated-backups--disaster-recovery)
   - [Phase 7: Cold-Start VPS Provisioning](#phase-7-cold-start-vps-provisioning)
4. [Operational Script Reference](#4-operational-script-reference)
5. [Disaster Recovery & Recovery Drill Playbook](#5-disaster-recovery--recovery-drill-playbook)
6. [Troubleshooting & Emergency Runbook](#6-troubleshooting--emergency-runbook)

---

## 1. Core Principles & Invariants

1. **Zero External SaaS Overhead (Spec 0000, Principle 5)**:
   - Core infrastructure management, health checks, automated backups, and CI gates remain 100% self-hosted on VPS and Cloudflare Workers.
   - Commercial APM platforms (Datadog, New Relic) and third-party SaaS monitoring tools are strictly prohibited.
   - Self-contained in-repo scripts (`scripts/devops/smoke-test.sh`) execute all post-deployment verification.

2. **Strict Dual-Stack Isolation**:
   - Staging and Production stacks run on completely isolated Docker bridge networks and databases.
   - Database credentials, storage buckets, and secrets are strictly partitioned. Production and Staging containers never share volumes, database ports, or backend subnets.

3. **Database Pre-Migration Snapshot Invariant**:
   - Every database migration in Production MUST be preceded by an automated atomic snapshot (`scripts/devops/backup.sh --env prod --reason pre-migration`).
   - If an upgrade fails or triggers healthcheck errors, the rollback script restores that release's boundary snapshot under the image it deployed on top of. The failure trap prints the exact command, adding `--image-tag <last recorded release>` when the attempt never reached its `releases.log` append.

4. **Zero-Downtime Migration & Deployment Invariants**:
   - Migrations follow additive, non-breaking DDL: nullable columns, constant defaults, and concurrent index creation (`CREATE INDEX CONCURRENTLY`).
   - Destructive operations (`DROP TABLE`, `DROP COLUMN`) require explicit Owner approval and two-phase release deprecation cycles.
   - Container updates use Docker Swarm / Dokploy `order: start-first` to ensure new containers pass health checks before old containers are drained.

---

## 2. Dual-Stack Architecture & Isolation Matrix

```text
                                  Internet
                                     │
                    ┌────────────────┴────────────────┐
                    │     Cloudflare Edge Network     │
                    │  (WAF / DNS / CDN / SSL Strict) │
                    └────────────────┬────────────────┘
                                     │
                                     ▼
                     VPS Host (Dokploy / Docker Engine)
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
                    │ db-staging            │   │ db-prod               │
                    │ PostGIS 16 on VPS     │   │ PostGIS 16 on VPS     │
                    │ dokploy-network :5432 │   │ dokploy-network :5432 │
                    │ (sslmode=disable)     │   │ (sslmode=disable)     │
                    └───────────────────────┘   └───────────────────────┘
                         auth-staging                 auth-prod
```

| Dimension | Staging Environment | Production Environment |
| --- | --- | --- |
| **Primary Ingress Domain** | `<staging-site-host>` | `cafemood.app` (apex) |
| **Secondary Domain** | None | `www.cafemood.app` (301 redirect to apex) |
| **Backend Docker Network** | `coffeemode-staging-network` | `coffeemode-prod-network` |
| **Ingress Network** | `traefik-net` | `traefik-net` |
| **Database** | Dokploy Postgres `db-staging` (PostGIS 16) | Dokploy Postgres `db-prod` (PostGIS 16) |
| **Auth** | `auth-staging` container (Better Auth, reviewed digest) | `auth-prod` container (same digest) |
| **App Connection** | `DATABASE_URL` internal (`db-staging:5432`, `sslmode=disable`) | `DATABASE_URL` internal (`db-prod:5432`, `sslmode=disable`) |
| **Migration/Backup Connection** | `DIRECT_URL` internal (`:5432`, `sslmode=disable`) | `DIRECT_URL` internal (`:5432`, `sslmode=disable`) |
| **WAN Database Exposure**| none — no published port, `dokploy-network` only | none — no published port, `dokploy-network` only |
| **Local Backup Dir**   | `backups/staging/` | `backups/prod/` |
| **Cloudflare R2 Bucket**  | `coffeemode-images-staging` | `coffeemode-images-prod` |
| **Cloudflare R2 Backups** | `s3://coffeemode-backups/staging/` (REQUIRED — the VPS database is the only running copy) | `s3://coffeemode-backups/prod/` (REQUIRED — the VPS database is the only running copy) |
| **Public Image CDN Host** | `<staging-images-host>` | `images.cafemood.app` |
| **Worker Services**       | `image-service-staging`, `poi-service-staging` | `image-service-prod`, `poi-service-prod` |
| **Local Backup Retention**| 7 days | 14 days (30 days in Cloudflare R2) |
---

## 3. Lifecycle Phase Breakdown

```text
Local Dev (Docker / MinIO) ──> PR CI Gates (ci.yml) ──> Merge to main
                                                              │
                     ┌────────────────────────────────────────┴────────────────────────────────────────┐
                     ▼                                                                                 ▼
         Phase 3: Staging Deploy                                                           Phase 4: Prod Promotion
        (Auto-deploy from main)                                                          (Signed tag v* on main)
                     │                                                                                 │
                     ▼                                                                                 ▼
          upgrade-staging.sh                                                                upgrade-prod.sh
  ┌───────────────────────────────┐                                                 ┌───────────────────────────────┐
  │ 1. Pre-flight migration check │                                                 │ 1. Staging verification gate  │
  │ 2. backup.sh staging          │                                                 │ 2. backup.sh prod (snapshot)  │
  │ 3. api-service/cmd/migrate    │                                                 │ 3. Zero-downtime DDL check    │
  │ 4. Dokploy rolling update     │                                                 │ 4. api-service/cmd/migrate    │
  │ 5. Wait for convergence       │                                                 │ 5. Dokploy rolling swap       │
  │ 6. smoke-test.sh staging      │                                                 │ 6. Wait for convergence       │
  └───────────────────────────────┘                                                 │ 7. smoke-test.sh prod         │
                                                                                    └───────────────┬───────────────┘
                                                                                                    │
                                                                                            (Anomaly Detected)
                                                                                                    ▼
                                                                                           Phase 5: Rollback
                                                                                           rollback-prod.sh
```

### Phase 1: Local Development & Preflight Verification
- **Local Stack**: Run local PostgreSQL + PostGIS 16 and MinIO S3 emulation:
  ```bash
  docker compose up -d postgres minio
  ```
- **Preflight & Invariants Check**:
  ```bash
  .agents/scripts/preflight.sh
  .agents/scripts/harness-self-test.sh
  ```
- **Local Application Verification**:
  ```bash
  npm run verify
  ```

### Phase 2: Pull Request & Automated CI Gates
Every pull request triggers GitHub Actions CI (`.github/workflows/ci.yml`) enforcing canonical gates per Spec 0003:
1. `docs-gate`: Validates documentation consistency, implementation slices, and test coverage matrix.
2. `application-static` + `application-e2e` (parallel): typecheck, ESLint, i18n key parity, structure guard, route guard (apiRoute/origin allowlists), standalone build, bundle budget audit; Playwright E2E smoke + Lighthouse CI budgets. Unit tests retired (BRAWUKA-682).
3. `api-service-gate` (`make -C api-service ci` + `make -C api-service itest` against PostGIS) + `integration-gate` (`npm run test:devops`): validates Go API lint/tests, real PostGIS migrations, spatial queries, concurrent checkins, and DevOps/MinIO round-trips.

### Phase 3: Staging Continuous Deployment
- **Trigger**: Automated on every push/merge to `main` following green CI checks.
- **Executor**: `scripts/devops/upgrade-staging.sh`.
- **Workflow**:
  1. Validates pending migrations for safety.
  2. Creates staging pre-migration database backup.
  3. Executes database migrations via `api-service/cmd/migrate` (`go run ./cmd/migrate` / `migrate -path api-service/db/migrations -database "$DATABASE_URL" up`) over `DIRECT_URL` (staging service, internal `:5432`).
  4. Triggers Dokploy staging deploy webhook (or Docker compose rolling rebuild) and waits for release convergence on `/api/health`.
  5. Applies the standalone auth boundary (BRAWUKA-1091): `AUTH_IMAGE` or
     `--auth-image` carries a `<repo>@sha256:<digest>` reference; a differing
     digest recreates `auth-staging`, and the run waits for its `/health`
     healthcheck. The 64-zero placeholder means "not configured" and skips the
     step; any other value, including a mutable tag, fails the release. An
     unhealthy auth container also fails it.
  6. Runs post-deployment automated smoke tests (`scripts/devops/smoke-test.sh staging`).
  7. Runs full user-journey verification against a real PostGIS Postgres
     (setup → journey suites → cleanup), per Spec 0003 §Commands:
     ```bash
     STAGING_DATABASE_URL=postgres://<host-with-CREATEDB>/coffeemode \
       scripts/devops/run-staging-journey.sh --suite all
     ```
     In CI the `staging-journey` workflow starts a runner-local
     `postgis/postgis:16-3.4` container and points `STAGING_DATABASE_URL` at it
     (BRAWUKA-525); auth rows are seeded in that same database.
     Each suite provisions isolated `{prefix}_{pid}_{uuid}` databases and
     drops them in `afterAll`; orphans from crashed runs are swept by
     `web/scripts/cleanup-stale-test-dbs.mjs --apply` (dry-run by default).
     Never run two instances concurrently against one server.

**Staging edge credentials (BRAWUKA-762)**: `<staging-site-host>` is gated by
Cloudflare Access, so `upgrade-staging.sh` requires `CF_ACCESS_CLIENT_ID` and
`CF_ACCESS_CLIENT_SECRET` (from the environment, or from
`deploy/dokploy/.env.staging`) before it takes a snapshot, migrates, or triggers
a deploy. Every health probe carries that Service Token pair plus the
`cafemood-smoke/1.0` UA the WAF rule whitelists (BRAWUKA-237). A tokenless run
aborts with a named error before the pipeline starts, and every probe — the
pre-deployment baseline and both convergence polls — classifies the HTTP status:
the edge answering with the Access gate (a redirect to the login, or 401/403)
aborts immediately with that status instead of polling to a timeout that blames
the build. `upgrade-prod.sh` needs no token (production is not Access-gated) but
identifies its probes with the same UA.

**Staging rollback is manual (BRAWUKA-1091).** There is no
`rollback-staging.sh`. To revert a staging release, run the pipeline against the
previous web tag with the previous auth digest, then restore the staging
snapshot by hand:
```bash
AUTH_IMAGE=<previous-auth-digest> ./scripts/devops/upgrade-staging.sh --image-tag <previous-web-tag>
./scripts/devops/restore.sh --env staging --file <pre-release-archive> --recreate --yes
```
Staging has no release-history file to resolve this pairing, so the operator
names both images and the snapshot explicitly. Production resolves them from
`backups/prod/releases.log`.

### Phase 4: Production Promotion & Zero-Downtime Deployment
- **Trigger**: Git signed release tag (`v*`) created on `main` following verified staging validation and Reviewer & Architect approval.
- **Executor**: `scripts/devops/upgrade-prod.sh`.
- **Workflow**:
  1. **Pre-Promotion Staging Gate**: Executes smoke tests against Staging. If Staging is degraded or failing, production upgrade is immediately aborted.
  2. **Mandatory Safety Snapshot**: Automatically creates a pre-migration snapshot via `scripts/devops/backup.sh --env prod --reason pre-migration`.
  3. **Zero-Downtime Migration Safety Check**: Enforces non-locking DDL (`CREATE INDEX CONCURRENTLY`, nullable fields).
  4. **Migration Execution**: Applies pending migrations over `DIRECT_URL` (production service, internal `:5432`).
  5. **Zero-Downtime Rolling Swap & Convergence**: Triggers Dokploy rolling update. Waits for deployment convergence before running smoke tests. Traefik directs traffic to the new container once `/api/health` reports healthy.
  6. **Standalone Auth Boundary (Step 5b)**: Applies `--auth-image` / `AUTH_IMAGE` through the auth Compose project (`AUTH_SURFACE=compose` by default, explicit `-p coffeemode-auth-<env>`), recreates the container when the digest differs, and waits for `/health`. A legacy three-field boundary applies no auth image.
  7. **Post-Deployment Verification**: Runs automated smoke tests (`scripts/devops/smoke-test.sh prod`).

**Standalone auth image and cutover order (BRAWUKA-1082)**: publish the auth
image by manual dispatch of the **Auth Image** workflow (no `v*` tag convention
exists yet), copy the `@sha256:` digest from the run summary, and set
`AUTH_IMAGE` in both environments. The auth container is recreated only after
the web migration step. On the cutover release the mandatory order is: web +
migration 0035 → backfill dry-run → `--apply` → verify 0 conflicts → start
`auth-<env>`. The auth service refuses sign-in and session creation with
`identity_backfill_pending` while any non-service-account profile lacks an
`auth_user` row.

The auth digest is part of the release boundary (BRAWUKA-1091): `upgrade-prod.sh`
reads `AUTH_IMAGE` (or `--auth-image`), recreates `auth-prod` when the running
digest differs, waits for its `/health` healthcheck, and records
`<timestamp>|<web tag>|<auth digest>|<snapshot>` in `backups/prod/releases.log`.
Rollback restores that digest together with the previous web image; when the
target boundary predates the auth container (a legacy three-field row), it stops
`auth-prod` instead. `AUTH_SURFACE` selects the surface explicitly: `compose`
(default, the Dokploy project `coffeemode-auth-<env>`) or `swarm` (the service
`coffeemode-auth-<env>_auth-<env>`); it is never inferred from `docker info`.

`SERVICE_ACCOUNT_ID` stays at the default
`00000000-0000-4000-a000-000000000001` (BRAWUKA-1094). The release script does
not read the Dokploy Compose project environment, so an override set there would
not reach the container it recreates. Do not export one into the release shell
either: migration 0016 seeds the default profile and the identity-backfill guard
exempts only the configured UUID, so a non-default value blocks every sign-in.

### Phase 5: Instant Production Rollback
- **Trigger**: Anomaly, elevated error rates, or failed post-deploy smoke tests.
- **Executor**: `scripts/devops/rollback-prod.sh`.
- **Workflow**:
  1. Parses the release history log (`releases.log`, one `timestamp|image tag|auth digest|pre-migration snapshot` row per landed release; older `timestamp|image tag|snapshot` rows remain valid and resolve as boundaries without auth) and pairs the **web and auth images recorded immediately before the release being undone** with **that release's own boundary snapshot**: undoing release C runs image B and auth digest B against the `pre-C` archive. `--plan-only` prints the resolved pairing and exits.
  2. Fails closed instead of guessing: a first deployment, a release recorded without a snapshot, an image with no later boundary, or an archive that is missing from disk all abort with an actionable error — the script never falls back to an older archive. A deployment that failed before its release-history append has no recorded image, so `--image-tag` names the image the rollback **runs** — the target previous image, not the failed release (the `upgrade-prod.sh` failure trap prints the exact command).
  3. Reverts the web application container to the resolved image: `docker service update --image <repo>:<TAG>` in Swarm mode, or a parameterized `IMAGE_TAG` compose update otherwise — never `docker service rollback`, whose "previous service spec" need not be the resolved image (a tag can be redeployed, and a release that failed before its container update never became anyone's previous spec).
  4. Verifies the container reports the resolved image before the database is touched: the report must name the whole reference Step 1 selected, `<repo>:<TAG>`, optionally pinned to the digest that tag resolved to (`<repo>:<TAG>@sha256:<digest>`). A missing report, a different tag, or another repository carrying the same tag aborts with the restore skipped, so a snapshot is never restored under an image the plan did not select.
  5. Restores the production database from the resolved boundary snapshot using `scripts/devops/restore.sh --env prod --file <SNAPSHOT> --recreate --yes`. `--recreate` builds a replacement database, restores and verifies it against the archive's relation baseline, then promotes it (both database renames commit in one transaction, so an interrupted promotion leaves the original database serving) and retires the old one; the live database is never dropped before its replacement passes. In-place `pg_restore --clean` cannot revert the schema (PostGIS extension dependencies, surviving migration ledger).
  6. Restores the auth boundary before verification: applies the digest recorded for the target boundary and waits for `/health`, or stops `auth-prod` when that boundary predates the auth container. A digest that never becomes healthy fails the rollback instead of reporting a verified stack.
  7. Runs smoke tests to confirm healthy production recovery.

### Phase 6: Automated Backups & Disaster Recovery
- **Daily Scheduled Cron**:
  ```bash
  # Production daily backup at 02:00 UTC
  0 2 * * * /path/to/coffeemode/scripts/devops/backup.sh --env prod --reason scheduled >> /var/log/coffeemode-backup.log 2>&1

  # Staging weekly backup on Sunday at 03:00 UTC
  0 3 * * 0 /path/to/coffeemode/scripts/devops/backup.sh --env staging --reason scheduled >> /var/log/coffeemode-backup.log 2>&1
  ```
- **Grandfather-Father-Son (GFS) Lifecycle**:
  - **Daily Tier**: Automated daily backups retained for 14 days (prod) or 7 days (staging).
  - **Weekly Tier**: Backups taken on Sundays retained for 28 days (4 weeks).
- **Database Backup Source**:
  - `pg_dump -Fc` runs against the env's `DIRECT_URL` (`coffeemode-*-db:5432`, `sslmode=disable`) with the server-matched client (`lib/pg-client.sh`) and gzip-9; single session, never parallel.
  - REQUIRED (not optional): the VPS database is the only running copy, so `pg_dump → R2` is the only offsite copy.
- **Configuration Archiving**:
  - Atomic PostgreSQL compressed dump (`pg_dump -Fc` with gzip-9).
  - Deployment and environment configuration archiving (`.tar.gz` with SHA256 checksums).
  - No physical volume tar: the database volume belongs to the Dokploy `postgres` service; the dump is the logical backup.
- **Offsite Replication**: Backups and checksums are replicated offsite to Cloudflare R2 bucket `s3://coffeemode-backups/<env>/`.
### Phase 7: Cold-Start VPS Provisioning
- **Target**: Blank Ubuntu or Debian LTS server.
- **Orchestration**: Run `scripts/devops/bootstrap.sh` from the repository:
  1. Installs core utilities, security tools, swap, and production kernel sysctl parameters, then installs the host DNS upstream fallback and refuses to continue while the live resolver file has no nameserver — this runs before Docker can create a container (`scripts/devops/dns-fallback.sh`, BRAWUKA-770/776 — see §6).
  2. Hardens firewall (UFW) and sets up fail2ban for SSH brute-force defense.
  3. Installs Docker CE, Docker Compose plugin, and initializes Docker Swarm.
  4. Configures Dokploy PaaS and Traefik reverse proxy on ports 80/443.
  5. Provisions Cloudflare R2 buckets (`coffeemode-images-staging`, `coffeemode-images-prod`, `coffeemode-backups`), CORS rules, and DNS records.
  6. Creates isolated bridge networks (`coffeemode-staging-network`, `coffeemode-prod-network`).
  7. Verifies the Dokploy `postgres` services (PostGIS present) and runs migrations over `DIRECT_URL` (internal `:5432`); the `auth_*` tables are checked after migration.
  8. Seeds service account profile (`00000000-0000-4000-a000-000000000001`).
  9. Builds and deploys web containers and runs end-to-end smoke tests.

---

## 4. Operational Script Reference

All operational scripts live canonically under `scripts/devops/` and are fully executable, idempotent, and self-documenting via `--help`. Legacy paths under `deploy/dokploy/` provide thin forwarding wrappers delegating to these canonical scripts:

| Script | Purpose | Key Flags |
| --- | --- | --- |
| `provision-vps.sh` | Hardens and provisions a blank Ubuntu/Debian server | `--ssh-port`, `--swap-size`, `--skip-dns`, `--skip-docker`, `--dry-run` |
| `dns-fallback.sh` | Idempotent host DNS upstream fallback: keeps DHCP nameservers first and appends a public resolver via dhcpcd's `resolv.conf.tail`; writes nothing where another manager owns the file, and exits 1 while the live file has no nameserver (BRAWUKA-770/776/777/778) | `apply`, `check`, `revert`, `--dry-run` |
| `bootstrap.sh` | End-to-end cold-start orchestrator from zero to live | `--env [staging\|prod\|both]`, `--skip-vps-prep`, `--skip-cloudflare`, `--dry-run` |
| `upgrade-staging.sh` | Upgrades staging service with migrations and smoke tests | `--deploy-url`, `--skip-backup`, `--image-tag`, `--dry-run` |
| `upgrade-prod.sh` | Zero-downtime production upgrade with staging gate & safety snapshot | `--skip-staging-gate`, `--deploy-url`, `--image-tag`, `--dry-run` |
| `rollback-prod.sh` | Instant rollback of container image and database to the boundary before a release | `--backup-file`, `--image-tag`, `--plan-only`, `--yes`, `--dry-run` |
| `backup.sh` | Atomic `pg_dump -Fc` compressed backup (server-matched client, `lib/pg-client.sh`) + config archive + R2 GFS upload | `--env`, `--type [db\|vol\|full]`, `--reason`, `--retention-days`, `--dry-run` |
| `restore.sh` | Restores database archive as the authorized recovery role (`<ENV>_RESTORE_URL`, operator shell only), normalizes ownership, verifies PostGIS and the archive's relation baseline, dry-run and drill modes (server-matched client); `--recreate` verifies a replacement before swapping it in | `--env`, `--file`, `--download-r2`, `--drill`, `--recreate`, `--yes`, `--dry-run` |
| `smoke-test.sh` | In-repo post-deployment automated health verification | `staging\|prod`, `--url <override>`, `--timeout <sec>`, `--cf-client-id <id>`, `--cf-client-secret <sec>` |
| `auth-service/Dockerfile` | Standalone Better Auth image; CI publishes one digest (`AUTH_IMAGE`) consumed by both Dokploy stacks | — |
---

## 5. Disaster Recovery & Recovery Drill Playbook

### Disaster Recovery Scenario A: Data Corruption or Bad Migration in Production
1. Immediately stop incoming writes (if necessary) and inspect the pairing a rollback would apply (target image + boundary snapshot):
   ```bash
   ./scripts/devops/rollback-prod.sh --plan-only
   ```
2. Execute the rollback with that pairing. If the failed deployment never reached its `releases.log` append, name it explicitly as the `upgrade-prod.sh` failure trap instructs (`--backup-file <snapshot> --image-tag <last recorded release>`):
   ```bash
   ./scripts/devops/rollback-prod.sh
   ```
3. If restoring to a specific known snapshot:
   ```bash
   ./scripts/devops/restore.sh --env prod --file /backups/coffeemode_prod_pre-migration_YYYYMMDD_HHMMSSZ.dump.gz --recreate --yes
   ```
4. Verify production health:
   ```bash
   ./scripts/devops/smoke-test.sh prod
   ```

### Disaster Recovery Scenario B: Total VPS Hardware Failure (Cold-Start Rebuild)
1. Provision a new VPS instance at your provider (Ubuntu 24.04 or Debian 12 LTS).
2. Clone repository:
   ```bash
   git clone https://github.com/lyuzizheng/coffeemode.git /opt/coffeemode
   cd /opt/coffeemode
   ```
3. Run cold-start bootstrap:
   ```bash
   ./scripts/devops/bootstrap.sh --env both
   ```
4. Re-verify that the rebuilt host cannot hand Docker an empty upstream resolver set (cold start already stops before container creation when it can), and fix it in place if it can:
   ```bash
   ./scripts/devops/dns-fallback.sh check   # exit 1 = fallback missing from the tail, or the live file has no nameserver; exit 0 = verified or not-applicable (the status line says which)
   ./scripts/devops/dns-fallback.sh apply   # idempotent; DHCP nameservers stay first
   ```
5. Restore production database from offsite Cloudflare R2 backup:
   ```bash
   ./scripts/devops/restore.sh --env prod --download-r2 coffeemode_prod_scheduled_YYYYMMDD_HHMMSSZ.dump.gz --yes
   ```
6. Run smoke tests:
   ```bash
   ./scripts/devops/smoke-test.sh prod
   ```

### Scheduled Recovery Drill (Quarterly Exercise)
To verify backup viability without touching production or staging data, run non-destructive recovery drills:
```bash
./scripts/devops/restore.sh --env staging --file /path/to/backup.dump.gz --drill
```
In drill mode (`--drill`), the script always targets the STAGING Dokploy Postgres:
1. Validates the SHA256 checksum and that `pg_restore` can read the archive's table of contents (the gzip stream is drained, so a valid archive larger than the pipe buffer is never rejected by a `SIGPIPE`).
2. Creates a scratch database `restore_drill_<timestamp>_<pid>` on staging.
3. Restores schema, tables, and spatial data into the scratch database; a nonzero `pg_restore` exit status fails the drill.
4. Executes PostGIS extension checks, row count audits (`cafes`, `checkins`, `profiles`: each must be readable with a numeric count, and the three must not all be empty), and the spatial query against that seeded data. A drill passes only if all three required relations exist as real tables (a same-name view is rejected), each is row-audited, and the spatial query matches at least one cafe; an archive missing a table, a view masquerading as one, or whose cafes all fall outside the radius, fails. An archive that predates the migrations (no application relations) also fails: an empty schema cannot certify that the application restores; that archive is only valid for a `--recreate` rollback.
5. Drops the scratch database — on the failure paths as well as the success path, with `WITH (FORCE)` so a session that still holds it cannot keep it alive. A drop that still fails is reported (`Cleanup FAILED: drill scratch database '<name>'`) and exits nonzero; the restored data can remain readable in that database until it is removed. On such a failure the operator must drop the reported scratch database and confirm its removal:
   ```bash
   psql "$ADMIN_URL" -c "DROP DATABASE IF EXISTS \"<reported-name>\" WITH (FORCE);"
   psql "$ADMIN_URL" -tAc "SELECT count(*) FROM pg_database WHERE datname = '<reported-name>';"  # must print 0
   ```

The drill is strict by design (BRAWUKA-728): an unreadable archive, a nonzero
`pg_restore` exit status, a missing required table, a restore in which all three
required tables are empty, a missing PostGIS extension, a failed spatial query,
or a spatial query that matches zero cafes each exit nonzero. A required name
that restores as a view is rejected, not audited. An individual table may legitimately restore empty; only the
all-empty set is rejected. A drill that cannot verify the restore never reports
`PASSED`, so a green drill is evidence the archive was actually restorable.

---

## 6. Troubleshooting & Emergency Runbook
### Emergency Contacts & Role Handoff
- **DevOps Engineer**: `CafeMood DevOps Engineer` (ID: `1ef2f9d7-6869-40ec-ac8f-c36b6fc83e98`)
- **Reviewer & Architect**: `Reviewer & Architect` (ID: `39d21aed-70bd-47ec-8c74-f3215135cccf`)
- **Owner (Major Decisions & Escalations)**: `Zizheng Lyu` (ID: `4e729c90-66e8-400c-910f-ea0a6e79ee61`)
### Common Triage Commands
- **Check container health**:
  ```bash
  docker ps --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}"
  ```
- **Inspect web application logs**:
  ```bash
  docker logs --tail 100 -f coffeemode-web-prod
  ```
- **Verify database and Auth connectivity** (per-env scoped vars only):
  ```bash
  psql "$PROD_DIRECT_URL" -c "SELECT PostGIS_Version();"     # prod
  psql "$STAGING_DIRECT_URL" -c "SELECT PostGIS_Version();"  # staging
  ```
- **Verify Traefik ingress status**:
  ```bash
  docker logs --tail 100 -f dokploy-traefik
  ```
- **Check disk space**:
  ```bash
  df -h
  docker system df
  ```
- **Prune dangling Docker images**:
  ```bash
  docker image prune -f
  ```

### Manual Docker Compose Execution Note
Docker Compose interpolates variable expressions like `${DATABASE_URL:?...}` from the host shell environment and project `.env`, not the service `env_file`. When running compose commands manually outside Dokploy, always pass the target environment file:
```bash
# Staging manual compose run
docker compose --env-file deploy/dokploy/.env.staging -f deploy/dokploy/docker-compose.staging.yml up -d

# Production manual compose run
docker compose --env-file deploy/dokploy/.env.prod -f deploy/dokploy/docker-compose.prod.yml up -d
```

### Dokploy Resource Limits Need a Unit Suffix
Dokploy hands `memoryLimit` / `memoryReservation` straight to the Docker API, which parses a bare number as **bytes**. `512` therefore means 512 bytes, not 512 MB, and the service is rejected before any container is created:
```text
(HTTP code 400) unexpected - rpc error: code = InvalidArgument
desc = invalid memory value 512: Must be at least 4MiB
```
Always carry the unit — `512M`, `1G`. This surfaced on 2026-09-21 as a build failure for the (since retired) `coffeemode-mcp-grafana` app (BRAWUKA-599). Neither `coffeemode-web-prod` nor `coffeemode-web-staging` sets a memory limit today, so no current service carries the misconfiguration.

### Host DNS Upstream Fallback (dhcpcd hosts — BRAWUKA-764/BRAWUKA-770)
**Why.** Docker snapshots the host `/etc/resolv.conf` into every container's embedded resolver (`127.0.0.11`) **at container-creation time**, and it never refills a running container after the host recovers. If the host file is regenerated with no nameserver while the uplink is down, every container created in that window keeps `# NO EXTERNAL NAMESERVERS DEFINED` for its whole life. That is the 2026-09-26 n150 outage: staging deploys failed for ~19h with `Could not resolve host: github.com`, and web→POI answered 502 because the app could not resolve its upstream.

**Policy** (Owner decision on BRAWUKA-764). DHCP nameservers stay first and a public resolver is appended as a fallback — never a replacement, and never a `/etc/docker/daemon.json` `dns` override, which would drop the LAN resolver and costs a Docker restart.

**Applicability.** The mechanism is dhcpcd's own tail file. n150 runs `dhcpcd-base` 10.1.0, launched per-interface by ifupdown (no `dhcpcd.service`, no systemd-resolved, no NetworkManager, no openresolv). Its hook `/usr/lib/dhcpcd/dhcpcd-hooks/20-resolv.conf` appends `/etc/resolv.conf.tail` to every file it regenerates — including the branch that runs when DHCP returned no nameserver at all, which is the window this guards. `scripts/devops/dns-fallback.sh` verifies that shape first and reports `not-applicable`, writing nothing, on hosts where it does not hold: a `/etc/resolv.conf` symlink to a resolved/NetworkManager stub, an installed `resolvconf`, no dhcpcd hook, a hook that never reads the tail, or a live file that does not carry dhcpcd's own first line `# Generated by dhcpcd`. That signature is the ownership evidence — an installed hook says nothing about which manager wrote the file now, and appending the tail to a NetworkManager-owned file would claim a fallback that never takes effect (BRAWUKA-778).

**Provisioning.** `scripts/devops/provision-vps.sh` runs `dns-fallback.sh apply` as Step 4/8 on both paths — a blank host and a host where Docker is already installed — because the risk belongs to the host, not to the Docker install. Cold start and disaster recovery therefore carry the same guarantee as the manual n150 fix. The step **fails closed** (BRAWUKA-776): when the live file has no nameserver, `apply` exits 1 and provisioning stops before Step 5 with `Refusing to continue`, because every container created from that point would snapshot the empty set. `--dry-run` rehearses the same check without blocking (it writes nothing and reports what a real run would do), and `--skip-dns` is the explicit operator override for a host deliberately managed elsewhere.

**Apply (idempotent).**
```bash
./scripts/devops/dns-fallback.sh apply    # appends `nameserver 1.1.1.1` to /etc/resolv.conf.tail
sudo dhcpcd <iface>                       # optional: regenerate /etc/resolv.conf now
```
The tail file is the durable part; the live file is regenerated by dhcpcd on the next lease event, and any existing tail entries are preserved. Re-running never duplicates the line, and a tail entry written without a final newline gets one first, so two nameserver records can never fuse into one bogus address (BRAWUKA-777).

**Verify.**
```bash
./scripts/devops/dns-fallback.sh check    # exit 1 when the fallback is missing or the live file has no nameserver
grep -c '^nameserver' /etc/resolv.conf    # must be >= 1
```
`check` reports a failure — not a warning — when the live file currently has no nameserver line, because a container created in that state snapshots the empty set.

Exit codes are the contract: `0` **ok** (fallback installed, or `not-applicable` on this host, and the live file has a nameserver), `1` **not-ready** (the live file has no nameserver line or cannot be read, so the fallback is not in effect and container creation must wait), `2` **usage error**. `check` additionally reports **fail** — also exit 1 — when the fallback is missing from the tail file, which is a configuration fault rather than a regeneration wait. The final output line carries the machine-readable status (`dns-fallback: ok|fail|not-ready|not-applicable`); that is the line provisioning summarises and the one to quote in an incident thread.

The not-ready output names a concrete command only where this script confirmed dhcpcd ownership: `dhcpcd <iface>`. On every other host it says to regenerate `/etc/resolv.conf` through whichever manager owns it. It never infers a command from a binary that happens to be installed or from a symlink target — a NetworkManager host with an unused `resolvconf` on PATH is told to recover through its own manager, not to run `resolvconf -u` or dhcpcd (BRAWUKA-778). `revert` reports the same distinction: on a dhcpcd host the live file still carries the fallback until the next regeneration, and on any other host the script never wrote it.

**Containers: existing vs. created during the outage.** Only containers created **after** the fallback is in the live file inherit it.
- A container created during the outage keeps its empty snapshot and must be **recreated**; waiting for the host to recover does nothing:
  ```bash
  docker ps --format '{{.Names}}' | while read -r c; do printf '%s: ' "$c"; docker exec "$c" getent hosts github.com >/dev/null 2>&1 && echo ok || echo FAIL; done
  docker service update --force <swarm-service>   # swarm services: dokploy, dokploy-postgres, postgres-back-up-*, app-copy-*
  docker restart <container>                      # plain containers: dokploy-traefik, dokploy-mcp-server, coffeemode-ci-postgres
  ```
- Containers created after the fix need no action; confirm the inherited upstream with `docker exec <container> cat /etc/resolv.conf`.

**Rollback.**
```bash
./scripts/devops/dns-fallback.sh revert   # drops only the fallback line, keeps other tail entries
sudo dhcpcd <iface>                       # regenerate /etc/resolv.conf from the remaining entries
```
`revert` is idempotent and deletes the tail file only when nothing else remains in it. The live file needs no restore: dhcpcd rebuilds it from interface state at the next regeneration (the one-off `/etc/resolv.conf.bak-20260927` from the incident is a copy of that live file, not part of the guarantee).
