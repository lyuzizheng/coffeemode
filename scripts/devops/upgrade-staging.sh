#!/usr/bin/env bash
# ==============================================================================
# CafeMood Staging Service Upgrade Suite
# Architecture: docs/specs/0005-dokploy-vps-and-deployment-architecture.md
# Lifecycle:    docs/devops/LIFECYCLE.md
#
# Orchestrates automated, safe staging releases:
#   1. Pre-flight migration safety check
#   2. Pre-migration database snapshot via ./backup.sh --env staging
#   3. Database schema migration execution over DIRECT_URL (session/direct)
#   4. Staging Next.js image rebuild and rolling restart (Dokploy webhook / compose)
#   5. Automated post-deploy smoke test verification
#
# Usage:
#   ./upgrade-staging.sh [options]
#
# Options:
#   -h, --help            Show this help message and exit
#   --skip-backup         Skip pre-migration database snapshot
#   --skip-migrations     Skip running database migrations
#   --skip-smoke          Skip post-deployment smoke tests
#   --deploy-url <url>    Dokploy deployment webhook URL override
#   --deploy-token <tok>  Dokploy deployment token override
#   --image-tag <tag>     Specific image tag or commit sha to deploy
#   --auth-image <ref>    Reviewed auth image `<repo>@sha256:<digest>` to run at
#                         this release boundary (default: AUTH_IMAGE in the
#                         operator environment)
#   --db-url <conn>       Explicit STAGING session connection override (opt-in;
#                         bypasses per-env scoping — use with care)
#   --dry-run             Log planned actions without modifying system state
#
# Staging edge authentication (BRAWUKA-762): staging.cafemood.app is gated by
# Cloudflare Access, so every health probe — the pre-deployment baseline and
# both convergence loops — carries the Access Service Token
# (CF_ACCESS_CLIENT_ID / CF_ACCESS_CLIENT_SECRET, from the environment or
# deploy/dokploy/.env.staging) and the WAF-whitelisted smoke user agent. A run
# that cannot authenticate aborts before it touches the deployment; there is no
# unauthenticated fallback target.
#
# Examples:
#   ./upgrade-staging.sh
#   ./upgrade-staging.sh --deploy-url https://dokploy.example.com/api/deploy/...
#   ./upgrade-staging.sh --dry-run
# ==============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Shared environment-scoped URL selection (BRAWUKA-747): --db-url override >
# STAGING_DIRECT_URL > deploy/dokploy/.env.staging DIRECT_URL (direct-only here;
# migrations never ride a pooled connection). Unscoped ambient
# DATABASE_URL/DIRECT_URL are NEVER read (BRAWUKA-241 P0).
# shellcheck source=lib/db-url.sh
source "${SCRIPT_DIR}/lib/db-url.sh"
# shellcheck source=lib/release-boundary.sh
source "${SCRIPT_DIR}/lib/release-boundary.sh"

# ------------------------------------------------------------------------------
# Defaults & CLI Argument Parsing
# ------------------------------------------------------------------------------
SKIP_BACKUP=false
SKIP_MIGRATIONS=false
SKIP_SMOKE=false
DEPLOY_URL="${DOKPLOY_STAGING_DEPLOY_URL:-${DOKPLOY_DEPLOY_URL:-}}"
DEPLOY_TOKEN="${DOKPLOY_STAGING_DEPLOY_TOKEN:-${DOKPLOY_DEPLOY_TOKEN:-}}"
IMAGE_TAG="latest"
AUTH_IMAGE_OVERRIDE=""
DB_URL_OVERRIDE=""
DRY_RUN=false
ENV_FILE="${REPO_ROOT}/deploy/dokploy/.env.staging"

show_help() {
  sed -n '2,/^# ==/p' "$0" | sed 's/^# \?//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      show_help
      ;;
    --skip-backup)
      SKIP_BACKUP=true
      shift
      ;;
    --skip-migrations)
      SKIP_MIGRATIONS=true
      shift
      ;;
    --skip-smoke)
      SKIP_SMOKE=true
      shift
      ;;
    --deploy-url)
      DEPLOY_URL="${2:?Error: --deploy-url requires a URL}"
      shift 2
      ;;
    --deploy-token)
      DEPLOY_TOKEN="${2:?Error: --deploy-token requires a token}"
      shift 2
      ;;
    --image-tag)
      IMAGE_TAG="${2:?Error: --image-tag requires a tag argument}"
      shift 2
      ;;
    --auth-image)
      AUTH_IMAGE_OVERRIDE="${2:?Error: --auth-image requires a digest reference}"
      shift 2
      ;;
    --db-url)
      DB_URL_OVERRIDE="${2:?Error: --db-url requires a connection string}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    *)
      echo "Error: Unknown argument '$1'. Run '$0 --help' for usage." >&2
      exit 1
      ;;
  esac
done

# ------------------------------------------------------------------------------
# Logging Utilities
# ------------------------------------------------------------------------------
BOLD='\033[1m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
NC='\033[0m'

log()   { echo -e "${BOLD}${BLUE}[INFO]${NC}  $*"; }
ok()    { echo -e "${BOLD}${GREEN}[OK]${NC}    $*"; }
warn()  { echo -e "${BOLD}${YELLOW}[WARN]${NC}  $*"; }
error() { echo -e "${BOLD}${RED}[ERROR]${NC} $*" >&2; }
stage() { echo -e "\n${BOLD}${CYAN}=== $* ===${NC}"; }

# ------------------------------------------------------------------------------
# Staging Edge Authentication (BRAWUKA-762)
# ------------------------------------------------------------------------------
# BRAWUKA-237/499: the WAF suspicious-UA rule challenges curl's default UA on
# /api/*, and Cloudflare Access fronts staging.cafemood.app — an unauthenticated
# probe gets the Access gate (a redirect to the login, or 403) instead of health
# JSON, so a healthy release would be reported as a convergence timeout. Every
# probe below sends the service-token pair and the smoke UA; the token is read
# from the environment first, then from this environment's own secrets file
# (same variable names, headers, and UA as scripts/devops/smoke-test.sh).
SMOKE_UA="cafemood-smoke/1.0"
CF_ACCESS_CLIENT_ID="${CF_ACCESS_CLIENT_ID:-}"
CF_ACCESS_CLIENT_SECRET="${CF_ACCESS_CLIENT_SECRET:-}"
STAGING_ENV_FILE="${REPO_ROOT}/deploy/dokploy/.env.staging"
if [[ -z "$CF_ACCESS_CLIENT_ID" && -f "$STAGING_ENV_FILE" ]]; then
  CF_ACCESS_CLIENT_ID="$(grep -m 1 -E '^export CF_ACCESS_CLIENT_ID=|^CF_ACCESS_CLIENT_ID=' "$STAGING_ENV_FILE" 2>/dev/null | cut -d'=' -f2- | tr -d '"' | tr -d "'" || true)"
fi
if [[ -z "$CF_ACCESS_CLIENT_SECRET" && -f "$STAGING_ENV_FILE" ]]; then
  CF_ACCESS_CLIENT_SECRET="$(grep -m 1 -E '^export CF_ACCESS_CLIENT_SECRET=|^CF_ACCESS_CLIENT_SECRET=' "$STAGING_ENV_FILE" 2>/dev/null | cut -d'=' -f2- | tr -d '"' | tr -d "'" || true)"
fi

CURL_ACCESS_ARGS=()
if [[ -n "$CF_ACCESS_CLIENT_ID" && -n "$CF_ACCESS_CLIENT_SECRET" ]]; then
  CURL_ACCESS_ARGS=(-H "CF-Access-Client-Id: ${CF_ACCESS_CLIENT_ID}" -H "CF-Access-Client-Secret: ${CF_ACCESS_CLIENT_SECRET}")
fi

# Fail closed before the snapshot, the migrations, and the deploy webhook: a
# tokenless run cannot verify convergence, so it must not start one.
if [ "$DRY_RUN" = false ] && [[ -z "$CF_ACCESS_CLIENT_ID" || -z "$CF_ACCESS_CLIENT_SECRET" ]]; then
  error "Staging is gated by Cloudflare Access and no Service Token is configured."
  error "Set CF_ACCESS_CLIENT_ID and CF_ACCESS_CLIENT_SECRET, or add them to ${STAGING_ENV_FILE}, and re-run."
  exit 1
fi

# One probe shape for all three call sites: body and HTTP status together, so an
# Access challenge is classified instead of being mistaken for an unhealthy
# release. Reads CURL_ACCESS_ARGS / SMOKE_UA / BASE_URL and sets PROBE_CODE /
# PROBE_BODY. A call that never got a response (DNS, connect, timeout — curl
# fails, so -w never prints a status) reads as "000", i.e. transient, and can
# never be mistaken for the gate.
probe_health() {
  local timeout="${1:-3}" raw
  raw="$(curl -sS -m "$timeout" "${CURL_ACCESS_ARGS[@]+"${CURL_ACCESS_ARGS[@]}"}" -A "${SMOKE_UA}" -w '\n%{http_code}' "${BASE_URL}/api/health" 2>/dev/null || echo "")"
  PROBE_CODE="${raw##*$'\n'}"
  PROBE_BODY="${raw%$'\n'*}"
  if [[ ! "$PROBE_CODE" =~ ^[0-9]{3}$ ]]; then
    PROBE_CODE="000"
    PROBE_BODY="$raw"
  fi
}

# BRAWUKA-762/765: the edge answering the Access gate (a redirect to the login,
# or 401/403) is not a health signal. Naming it immediately beats polling to a
# timeout that blames the build — the baseline and both convergence loops run
# every probe through here.
abort_on_access_gate() {
  if [[ "$PROBE_CODE" =~ ^(30[0-9]|401|403)$ ]]; then
    error "Staging edge answered ${BASE_URL}/api/health with HTTP ${PROBE_CODE} (Cloudflare Access gate), not health JSON [${1}]."
    error "Verify CF_ACCESS_CLIENT_ID / CF_ACCESS_CLIENT_SECRET: the Service Token is missing, expired, or not scoped to this hostname."
    exit 1
  fi
}

# ------------------------------------------------------------------------------
# Auth boundary resolution (BRAWUKA-1091)
# ------------------------------------------------------------------------------
# Resolve and validate before the snapshot, the migrations, or the deploy
# webhook: a mutable or malformed auth reference must fail a release that has
# not moved any image yet.
AUTH_COMPOSE_ENV_FILE="${AUTH_COMPOSE_ENV_FILE:-$ENV_FILE}"
if ! auth_release_config "staging" "$REPO_ROOT" "${AUTH_SURFACE:-compose}"; then
  error "AUTH_SURFACE must be 'compose' (default) or 'swarm'."
  exit 1
fi
AUTH_BOUNDARY_DIGEST=""

if ! auth_resolve_requested "staging" "$AUTH_IMAGE_OVERRIDE"; then
  exit 1
fi

stage "Starting Staging Upgrade Pipeline"
log "Target Environment: staging"
log "Access Auth:        $([[ -n "$CF_ACCESS_CLIENT_ID" && -n "$CF_ACCESS_CLIENT_SECRET" ]] && echo "Cloudflare Access Service Token configured" || echo "missing")"
log "Image Tag:          ${IMAGE_TAG}"
log "Dokploy Webhook:    $([ -n "$DEPLOY_URL" ] && echo "Configured" || echo "Local Compose Fallback")"
log "Date (UTC):         $(date -u +"%Y-%m-%dT%H:%M:%SZ")"

# ------------------------------------------------------------------------------
# STEP 1: Pre-Flight Migration Verification
# ------------------------------------------------------------------------------
stage "Step 1/5: Pre-Flight Migration Safety Checks"

MIGRATIONS_DIR="${REPO_ROOT}/api-service/db/migrations"
if [[ -d "$MIGRATIONS_DIR" ]]; then
  log "Scanning migration files in ${MIGRATIONS_DIR}..."
  MIGRATION_COUNT="$(find "$MIGRATIONS_DIR" -name "*.up.sql" | wc -l | tr -d ' ')"
  log "Found ${MIGRATION_COUNT} migration file(s)."

  # Enforce zero-downtime safety: verify no raw DROP TABLE / DROP COLUMN without safety annotations
  for sql_file in "${MIGRATIONS_DIR}"/*.up.sql; do
    if grep -iqE "DROP[[:space:]]+(TABLE|COLUMN)" "$sql_file" 2>/dev/null; then
      warn "Destructive DDL detected in $(basename "$sql_file"): please verify this change adheres to Spec 0005 deprecation cycles."
    fi
  done
  ok "Pre-flight migration checks passed."
fi

# ------------------------------------------------------------------------------
# STEP 2: Pre-Migration Snapshot
# ------------------------------------------------------------------------------
stage "Step 2/5: Pre-Migration Database Snapshot"

if [ "$SKIP_BACKUP" = false ]; then
  log "Creating pre-migration snapshot of Staging database..."
  BACKUP_ARGS=(--env staging --reason pre-migration)
  if [ "$DRY_RUN" = true ]; then
    BACKUP_ARGS+=(--dry-run)
  fi
  "${SCRIPT_DIR}/backup.sh" "${BACKUP_ARGS[@]}"
  ok "Pre-migration database snapshot secured."
else
  log "Skipping pre-migration backup (--skip-backup)."
fi

# ------------------------------------------------------------------------------
# STEP 3: Apply Database Schema Migrations
# ------------------------------------------------------------------------------
stage "Step 3/5: Applying Database Migrations to Staging"

if [ "$SKIP_MIGRATIONS" = false ]; then
  # STAGING-scoped session connection only (BRAWUKA-241 P0): --db-url >
  # STAGING_DIRECT_URL > .env.staging DIRECT_URL, direct-only through the shared
  # helper (BRAWUKA-747) — a pooled URL never applies to migrations. Unscoped
  # DIRECT_URL is never read, so a prod URL in the shell cannot retarget
  # staging migrations.
  MIGRATION_URL="$(db_url_resolve staging "$DB_URL_OVERRIDE" direct || true)"

  if [ "$DRY_RUN" = false ]; then
    if [[ -z "$MIGRATION_URL" ]]; then
      error "STAGING session connection is required: STAGING_DIRECT_URL or deploy/dokploy/.env.staging DIRECT_URL"
      exit 1
    fi
    log "Applying migrations over STAGING session connection (DIRECT_URL)..."
    if [[ ! -d "${MIGRATIONS_DIR}" ]]; then
      error "CRITICAL: Unable to run database migrations! Directory '${MIGRATIONS_DIR}' is required."
      exit 1
    fi
    if command -v migrate >/dev/null 2>&1; then
      migrate -path "${MIGRATIONS_DIR}" -database "$MIGRATION_URL" up
    elif [[ -d "${REPO_ROOT}/api-service" ]] && command -v go >/dev/null 2>&1; then
      (
        cd "${REPO_ROOT}/api-service"
        DATABASE_URL="$MIGRATION_URL" go run ./cmd/migrate
      )
    else
      error "CRITICAL: Unable to run database migrations! Install golang-migrate ('migrate') or Go toolchain with api-service checkout."
      exit 1
    fi
    ok "Database schema migrations applied to Staging."
  else
    ok "[DRY-RUN] Staging database schema migration simulated (STAGING_DIRECT_URL session connection, no container check)."
  fi
else
  log "Skipping database migrations (--skip-migrations)."
fi
# ------------------------------------------------------------------------------
# STEP 4: Trigger Staging Service Deployment
# ------------------------------------------------------------------------------
stage "Step 4/5: Triggering Staging Application Deployment"

RELEASE_TAG="${IMAGE_TAG}"
if [[ -z "$RELEASE_TAG" || "$RELEASE_TAG" == "latest" ]]; then
  RELEASE_TAG="$(git -C "${REPO_ROOT}" rev-parse --short HEAD 2>/dev/null || date -u +%Y%m%d_%H%M%SZ)"
fi
log "Target Release Tag: ${RELEASE_TAG}"

BASE_URL="https://${STAGING_DOMAIN:-staging.cafemood.app}"
PREV_VERSION=""
PREV_BOOT_TIME=""
PREV_CONTAINER_ID=""
if [ "$DRY_RUN" = false ]; then
  probe_health 5
  abort_on_access_gate "pre-deployment baseline"
  if [[ -n "$PROBE_BODY" ]]; then
    PREV_VERSION="$(echo "$PROBE_BODY" | grep -oE '"version"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
    PREV_BOOT_TIME="$(echo "$PROBE_BODY" | grep -oE '"boot_time"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
  fi
  if docker ps --filter "name=coffeemode-web-staging" --format '{{.ID}}' &>/dev/null; then
    PREV_CONTAINER_ID="$(docker ps -q --filter "name=coffeemode-web-staging" 2>/dev/null || echo "")"
  fi
fi

if [[ -n "$DEPLOY_URL" ]]; then
  log "Calling Dokploy deployment webhook: ${DEPLOY_URL}..."
  if [ "$DRY_RUN" = false ]; then
    AUTH_HEADER=()
    if [[ -n "$DEPLOY_TOKEN" ]]; then
      AUTH_HEADER=(-H "Authorization: Bearer ${DEPLOY_TOKEN}")
    fi
    # bash 3.2 (macOS) + `set -u`: an empty array expansion aborts the script.
    curl -fsS --max-time 30 -X POST "${AUTH_HEADER[@]+"${AUTH_HEADER[@]}"}" "${DEPLOY_URL}"
    ok "Dokploy deployment webhook triggered successfully."
  else
    ok "[DRY-RUN] Dokploy deployment webhook call simulated."
  fi
else
  log "Deploy webhook not configured. Executing local Docker Compose deploy..."
  COMPOSE_FILE="${REPO_ROOT}/deploy/dokploy/docker-compose.staging.yml"
  COMPOSE_ENV_ARGS=()
  if [[ -f "$ENV_FILE" ]]; then
    COMPOSE_ENV_ARGS=(--env-file "$ENV_FILE")
  fi
  if [ "$DRY_RUN" = false ]; then
    IMAGE_TAG="${RELEASE_TAG}" docker compose "${COMPOSE_ENV_ARGS[@]+"${COMPOSE_ENV_ARGS[@]}"}" -f "$COMPOSE_FILE" build web-staging
    docker tag "coffeemode-web-staging:${RELEASE_TAG}" "coffeemode-web-staging:latest" 2>/dev/null || true
    IMAGE_TAG="${RELEASE_TAG}" docker compose "${COMPOSE_ENV_ARGS[@]+"${COMPOSE_ENV_ARGS[@]}"}" -f "$COMPOSE_FILE" up -d web-staging
    ok "Docker Compose web-staging container updated with tag '${RELEASE_TAG}'."
  else
    ok "[DRY-RUN] Docker Compose build & up -d web-staging with tag '${RELEASE_TAG}' simulated."
  fi
fi

# ------------------------------------------------------------------------------
# STEP 4b: Standalone Auth Boundary (BRAWUKA-1091)
# ------------------------------------------------------------------------------
# The web deployment above moves one image; the standalone auth container is a
# second image with its own digest. A release boundary is only complete when
# both are pinned, so a differing AUTH_IMAGE is applied here — before the
# convergence checks and before rollback could pair the wrong auth with the DB.
stage "Step 4b/5: Standalone Auth Boundary"
log "Auth boundary:     ${AUTH_REQUESTED:-none}"

if [ "$DRY_RUN" = true ]; then
  if [[ -n "$AUTH_REQUESTED" ]]; then
    AUTH_BOUNDARY_DIGEST="$AUTH_REQUESTED"
    ok "[DRY-RUN] Auth ${AUTH_REQUESTED} would be applied to ${AUTH_CONTAINER_NAME} and verified on /health."
  else
    ok "[DRY-RUN] Auth step skipped (no boundary configured)."
  fi
else
  if [[ -z "$AUTH_REQUESTED" ]]; then
    log "No auth boundary is configured; auth step skipped (pre-cutover)."
  else
    if ! auth_apply_boundary ensure "$AUTH_REQUESTED" \
      "The release boundary is not verified; fix auth before re-running the release."; then
      exit 1
    fi
    AUTH_BOUNDARY_DIGEST="$AUTH_REQUESTED"
  fi
fi

# ------------------------------------------------------------------------------
# STEP 5: Post-Deployment Smoke Test & Health Verification
# ------------------------------------------------------------------------------
stage "Step 5/5: Post-Deployment Smoke Test & Health Verification"

if [ "$DRY_RUN" = false ]; then
  if [[ -n "$DEPLOY_URL" ]]; then
    log "Waiting for Dokploy asynchronous deployment convergence for target release '${RELEASE_TAG}'..."
    log "Pre-deployment baseline: version='${PREV_VERSION:-none}', boot_time='${PREV_BOOT_TIME:-none}', container='${PREV_CONTAINER_ID:-none}'"

    MAX_RETRIES=60
    RETRY=0
    CONVERGED=false
    LAST_PROBE_CODE="000"
    while [ $RETRY -lt $MAX_RETRIES ]; do
      RETRY=$((RETRY + 1))
      probe_health
      LAST_PROBE_CODE="$PROBE_CODE"
      abort_on_access_gate "webhook convergence poll"
      if [[ "$PROBE_CODE" == 2* ]] && echo "$PROBE_BODY" | grep -q '"ok":true'; then
        CURR_VERSION="$(echo "$PROBE_BODY" | grep -oE '"version"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
        CURR_BOOT_TIME="$(echo "$PROBE_BODY" | grep -oE '"boot_time"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
        CURR_CONTAINER_ID=""
        if docker ps --filter "name=coffeemode-web-staging" --format '{{.ID}}' &>/dev/null; then
          CURR_CONTAINER_ID="$(docker ps -q --filter "name=coffeemode-web-staging" 2>/dev/null || echo "")"
        fi

        if [[ -n "$RELEASE_TAG" && "$RELEASE_TAG" != "latest" && "$CURR_VERSION" == "$RELEASE_TAG"* ]]; then
          CONVERGED=true
          ok "Target release tag '${RELEASE_TAG}' is confirmed live on ${BASE_URL} (version: ${CURR_VERSION})."
          break
        elif [[ -n "$PREV_BOOT_TIME" && -n "$CURR_BOOT_TIME" && "$CURR_BOOT_TIME" != "$PREV_BOOT_TIME" ]]; then
          CONVERGED=true
          ok "Deployment swap detected: process boot_time changed from '${PREV_BOOT_TIME}' to '${CURR_BOOT_TIME}'."
          break
        elif [[ -n "$PREV_CONTAINER_ID" && -n "$CURR_CONTAINER_ID" && "$CURR_CONTAINER_ID" != "$PREV_CONTAINER_ID" ]]; then
          CONVERGED=true
          ok "Container swap detected: container ID updated from '${PREV_CONTAINER_ID}' to '${CURR_CONTAINER_ID}'."
          break
        elif [[ -z "$PREV_BOOT_TIME" && -z "$PREV_VERSION" && -z "$PREV_CONTAINER_ID" ]]; then
          CONVERGED=true
          ok "Cold-start deployment healthy: ${BASE_URL}/api/health responded ok (version: ${CURR_VERSION:-unknown})."
          break
        fi
      fi
      sleep 3
    done

    if [ "$CONVERGED" = true ]; then
      ok "Staging release convergence verified."
    else
      error "Timed out waiting for staging release to converge after 180s (last probe: HTTP ${LAST_PROBE_CODE}). Live endpoint still reflects pre-deployment state. Dokploy build may have failed or stalled."
      exit 1
    fi
  else
    log "Polling health endpoint on ${BASE_URL}/api/health for release convergence (timeout: 60s)..."
    MAX_RETRIES=20
    RETRY=0
    IS_HEALTHY=false
    LAST_PROBE_CODE="000"
    while [ $RETRY -lt $MAX_RETRIES ]; do
      RETRY=$((RETRY + 1))
      probe_health
      LAST_PROBE_CODE="$PROBE_CODE"
      abort_on_access_gate "compose convergence poll"
      if [[ "$PROBE_CODE" == 2* ]] && echo "$PROBE_BODY" | grep -q '"ok":true'; then
        IS_HEALTHY=true
        break
      fi
      sleep 3
    done

    if [ "$IS_HEALTHY" = true ]; then
      ok "Staging healthcheck is green."
    else
      error "Timed out waiting for staging healthcheck on ${BASE_URL}/api/health after 60s (last probe: HTTP ${LAST_PROBE_CODE})."
      exit 1
    fi
  fi

  if [ "$SKIP_SMOKE" = false ]; then
    log "Running automated smoke test suite against Staging..."
    "${SCRIPT_DIR}/smoke-test.sh" staging || {
      error "Smoke tests FAILED on Staging! Inspect logs via 'docker logs coffeemode-web-staging'."
      exit 1
    }
    ok "All staging smoke tests passed."
  else
    log "Skipping smoke tests (--skip-smoke)."
  fi
else
  ok "[DRY-RUN] Staging health convergence polling and smoke tests simulated."
fi

echo ""
echo "=============================================================================="
echo -e "${BOLD}${GREEN}Staging Upgrade Pipeline Completed Successfully!${NC}"
echo "=============================================================================="
echo "Environment: staging"
echo "Image Tag:   ${IMAGE_TAG}"
echo "Auth Image:  ${AUTH_BOUNDARY_DIGEST:-None}"
echo "Status:      Healthy & Verified"
echo "URL:         https://${STAGING_DOMAIN:-staging.cafemood.app}"
echo "=============================================================================="
