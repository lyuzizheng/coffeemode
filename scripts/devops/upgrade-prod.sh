#!/usr/bin/env bash
# ==============================================================================
# CafeMood Production Zero-Downtime Upgrade Suite
# Architecture: docs/specs/0005-dokploy-vps-and-deployment-architecture.md
# Lifecycle:    docs/devops/LIFECYCLE.md
#
# Orchestrates production releases with multi-layer safety invariants:
#   1. Pre-Promotion Gate: Enforces green Staging smoke tests before proceeding
#   2. Mandatory Safety Snapshot: Runs ./backup.sh --env prod --reason pre-migration
#   3. Zero-Downtime Migration Rules: Pre-flight checks for non-breaking DDL
#   4. Database Migration Execution: Applies migrations over DIRECT_URL (environment
#      session/direct connection — never the transaction pooler)
#   5. Zero-Downtime Rolling Swap: Triggers Dokploy/Traefik container update (start-first)
#   6. Post-Deployment Verification: Runs smoke-test.sh prod
#   7. Instant Rollback Trap: Alerts with rollback-prod.sh on any pipeline failure
#
# Usage:
#   ./upgrade-prod.sh [options]
#
# Options:
#   -h, --help                Show this help message and exit
#   --skip-staging-gate       Bypass Staging verification gate (requires emergency override)
#   --force-skip-backup       Force skip pre-migration snapshot (strictly discouraged)
#   --skip-smoke              Skip post-deployment smoke tests
#   --deploy-url <url>        Dokploy production deploy webhook URL
#   --deploy-token <tok>      Dokploy production deploy webhook token
#   --image-tag <tag>         Specific release image tag or commit sha
#   --auth-image <ref>        Reviewed auth image `<repo>@sha256:<digest>` that
#                             runs at this release boundary (default: AUTH_IMAGE
#                             in the operator environment, then the last
#                             recorded boundary)
#   --db-url <conn>           Explicit PROD session connection override (opt-in;
#                             bypasses per-env scoping — use with care)
#   --dry-run                 Log planned actions without modifying system state
#
# Examples:
#   ./upgrade-prod.sh
#   ./upgrade-prod.sh --image-tag v1.2.0
#   ./upgrade-prod.sh --dry-run
# ==============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Shared environment-scoped URL selection (BRAWUKA-747): --db-url override >
# PROD_DIRECT_URL > deploy/dokploy/.env.prod DIRECT_URL (direct-only here;
# migrations never ride a pooled connection). Unscoped ambient
# DATABASE_URL/DIRECT_URL are NEVER read (BRAWUKA-241 P0).
# shellcheck source=lib/db-url.sh
source "${SCRIPT_DIR}/lib/db-url.sh"
# shellcheck source=lib/release-boundary.sh
source "${SCRIPT_DIR}/lib/release-boundary.sh"

# Declared before the failure trap: Step 5 appends here, rollback-prod.sh reads
# the same file to pair a boundary snapshot with the image that must run on it.
RELEASE_HISTORY_DIR="${REPO_ROOT}/backups/prod"
RELEASE_LOG="${RELEASE_HISTORY_DIR}/releases.log"

# ------------------------------------------------------------------------------
# Defaults & CLI Argument Parsing
# ------------------------------------------------------------------------------
SKIP_STAGING_GATE=false
SKIP_BACKUP=false
SKIP_SMOKE=false
DEPLOY_URL="${DOKPLOY_PROD_DEPLOY_URL:-${DOKPLOY_DEPLOY_URL:-}}"
DEPLOY_TOKEN="${DOKPLOY_PROD_DEPLOY_TOKEN:-${DOKPLOY_DEPLOY_TOKEN:-}}"
IMAGE_TAG="latest"
AUTH_IMAGE_OVERRIDE=""
DB_URL_OVERRIDE=""
DRY_RUN=false
SNAPSHOT_PATH=""
ENV_FILE="${REPO_ROOT}/deploy/dokploy/.env.prod"
TIMESTAMP="$(date -u +"%Y%m%d_%H%M%SZ")"
show_help() {
  sed -n '2,/^# ==/p' "$0" | sed 's/^# \?//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      show_help
      ;;
    --skip-staging-gate)
      SKIP_STAGING_GATE=true
      shift
      ;;
    --force-skip-backup)
      SKIP_BACKUP=true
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
# Logging Utilities & Error Trap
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
# Auth boundary resolution (BRAWUKA-1091)
# ------------------------------------------------------------------------------
# Resolve and validate before the snapshot, the migrations, or the deploy
# webhook: a mutable or malformed auth reference must fail a release that has
# not moved any image yet. The failure trap is installed below on purpose.
AUTH_COMPOSE_ENV_FILE="${AUTH_COMPOSE_ENV_FILE:-$ENV_FILE}"
if ! auth_release_config "prod" "$REPO_ROOT" "${AUTH_SURFACE:-compose}"; then
  error "AUTH_SURFACE must be 'compose' (default) or 'swarm'."
  exit 1
fi
AUTH_BOUNDARY_DIGEST=""

if ! auth_resolve_requested "prod" "$AUTH_IMAGE_OVERRIDE"; then
  exit 1
fi
# No AUTH_IMAGE in the environment: carry the boundary that is already running
# so every post-cutover row pins a digest instead of silently dropping it.
if [[ -z "$AUTH_REQUESTED" && -f "$RELEASE_LOG" ]]; then
  release_history_load "$RELEASE_LOG"
  if [[ "$RELEASE_COUNT" -gt 0 ]]; then
    AUTH_REQUESTED="$(release_history_auth_at "$((RELEASE_COUNT - 1))")"
    if [[ -n "$AUTH_REQUESTED" ]]; then
      log "No AUTH_IMAGE configured; carrying the last recorded auth boundary ${AUTH_REQUESTED}."
    fi
  fi
fi

# Failure Trap: prints immediate rollback command if deployment fails mid-flight
on_failure() {
  local exit_code="$?"
  local rollback_cmd last_recorded
  echo ""
  echo "=============================================================================="
  echo -e "${BOLD}${RED}[CRITICAL] Production Upgrade Pipeline Failed (Exit Code: ${exit_code})!${NC}"
  echo "=============================================================================="
  if [[ -n "$SNAPSHOT_PATH" ]]; then
    echo "A pre-migration database snapshot was created at:"
    echo "  ${SNAPSHOT_PATH}"
    echo ""
    rollback_cmd="./scripts/devops/rollback-prod.sh --backup-file \"${SNAPSHOT_PATH}\""
    if [[ -f "$RELEASE_LOG" ]] && ! grep -qF -- "$SNAPSHOT_PATH" "$RELEASE_LOG"; then
      # This attempt never reached its Step 5 release-history append, so
      # rollback-prod.sh cannot pair that boundary with an image on its own;
      # the image it deployed on top of is the last recorded release.
      last_recorded="$(tail -n 1 "$RELEASE_LOG" | cut -d'|' -f2 || true)"
      if [[ -n "$last_recorded" ]]; then
        rollback_cmd="${rollback_cmd} --image-tag \"${last_recorded}\""
      fi
    fi
    echo "To restore production to the state before this deployment, run:"
    echo -e "  ${BOLD}${YELLOW}${rollback_cmd}${NC}"
  else
    echo "No pre-migration snapshot was taken for this attempt (--force-skip-backup),"
    echo "so there is no release boundary to restore."
    echo "Supply a verified snapshot and the image that must run against it:"
    echo -e "  ${BOLD}${YELLOW}./scripts/devops/rollback-prod.sh --backup-file <snapshot> --image-tag <previous-release-tag>${NC}"
  fi
  echo "=============================================================================="
  exit "$exit_code"
}
trap on_failure ERR

# BRAWUKA-237/762: the WAF suspicious-UA rule challenges curl's default UA on
# /api/*, so every production health probe identifies as the whitelisted smoke
# UA — same constant and contract as scripts/devops/smoke-test.sh and
# upgrade-staging.sh. Production is not behind Cloudflare Access, so no service
# token is required here.
SMOKE_UA="cafemood-smoke/1.0"

stage "Starting Production Zero-Downtime Upgrade Pipeline"
log "Target Environment: production"
log "Release Image Tag:  ${IMAGE_TAG}"
log "Dokploy Webhook:    $([ -n "$DEPLOY_URL" ] && echo "Configured" || echo "Local Compose Fallback")"
log "Date (UTC):         $(date -u +"%Y-%m-%dT%H:%M:%SZ")"

# ------------------------------------------------------------------------------
# STEP 1: Pre-Promotion Staging Verification Gate
# ------------------------------------------------------------------------------
stage "Step 1/6: Pre-Promotion Staging Verification Gate"

if [ "$SKIP_STAGING_GATE" = false ]; then
  log "Verifying Staging stack health before permitting production promotion..."
  if [ "$DRY_RUN" = false ]; then
    "${SCRIPT_DIR}/smoke-test.sh" staging || {
      error "Production promotion BLOCKED: Staging smoke tests failed!"
      error "Fix staging regressions before attempting production deployment."
      exit 1
    }
    ok "Staging verification gate green. Proceeding to production promotion."
  else
    ok "[DRY-RUN] Staging smoke test verification simulated (Green)."
  fi
else
  warn "Pre-promotion Staging gate bypassed (--skip-staging-gate)."
fi

# ------------------------------------------------------------------------------
# STEP 2: Mandatory Production Safety Snapshot
# ------------------------------------------------------------------------------
stage "Step 2/6: Mandatory Production Database Safety Snapshot"

if [ "$SKIP_BACKUP" = false ]; then
  log "Creating mandatory pre-migration safety snapshot of Production database..."
  BACKUP_ARGS=(--env prod --reason pre-migration)
  if [ "$DRY_RUN" = true ]; then
    BACKUP_ARGS+=(--dry-run)
  fi

  BACKUP_OUTPUT="$("${SCRIPT_DIR}/backup.sh" "${BACKUP_ARGS[@]}")"
  echo "$BACKUP_OUTPUT"

  # Extract snapshot filepath from output
  SNAPSHOT_PATH="$(echo "$BACKUP_OUTPUT" | grep -E "Database Archive:[[:space:]]+" | awk '{print $NF}' || echo "")"
  ok "Production pre-migration snapshot secured: ${SNAPSHOT_PATH:-simulated}"
else
  warn "DANGER: Pre-migration snapshot skipped (--force-skip-backup)!"
fi

# ------------------------------------------------------------------------------
# STEP 3: Pre-Flight Zero-Downtime Migration Safety Check
# ------------------------------------------------------------------------------
stage "Step 3/6: Pre-Flight Zero-Downtime Migration Checks"

MIGRATIONS_DIR="${REPO_ROOT}/web/db/migrations"
# PROD-scoped session connection only (BRAWUKA-241 P0): --db-url override >
# PROD_DIRECT_URL > .env.prod DIRECT_URL, direct-only through the shared helper
# (BRAWUKA-747) — a pooled URL never applies to migrations. Unscoped DIRECT_URL
# is never read, so a staging URL in the shell cannot retarget prod migrations.

if [[ -d "$MIGRATIONS_DIR" ]]; then
  # BRAWUKA-337 drift signal: report the repo-vs-ledger gap by name before
  # the zero-downtime scan, so the log shows drift instead of silently
  # scanning every file as "pending". Non-blocking (warn): Step 4 below
  # converges the ledger via migrate.mjs.
  if [ "$DRY_RUN" = false ] && PROBE_DRIFT_URL="$(db_url_resolve prod "$DB_URL_OVERRIDE" direct 2>/dev/null)"; then
    if ! (cd "${REPO_ROOT}/web" && DATABASE_URL="$PROBE_DRIFT_URL" node scripts/check-migration-drift.mjs); then
      warn "Prod ledger trails the repo — Step 4 will converge it via migrate.mjs (staging must already be green)."
    fi
  fi
  log "Checking pending migrations for zero-downtime rule compliance..."
  # Best-effort applied-migration lookup over the PROD session connection;
  # failures degrade to scanning all files rather than aborting the pipeline.
  APPLIED_MIGRATIONS=""
  PROBE_URL=""
  if [ "$DRY_RUN" = false ] && PROBE_URL="$(db_url_resolve prod "$DB_URL_OVERRIDE" direct 2>/dev/null)" && command -v psql >/dev/null 2>&1; then
    APPLIED_MIGRATIONS="$(psql "$PROBE_URL" -t -c "SELECT name FROM schema_migrations;" 2>/dev/null || echo "")"
  fi

  for sql_file in "${MIGRATIONS_DIR}"/*.sql; do
    MIG_NAME="$(basename "$sql_file")"
    if echo "$APPLIED_MIGRATIONS" | grep -qF "$MIG_NAME"; then
      continue # Skip historical already-applied migrations
    fi
    if grep -iqE "CREATE[[:space:]]+INDEX" "$sql_file" 2>/dev/null && ! grep -iqE "CONCURRENTLY" "$sql_file" 2>/dev/null; then
      warn "Table locking risk in pending migration ${MIG_NAME}: 'CREATE INDEX' without CONCURRENTLY."
    fi
  done
  ok "Zero-downtime migration analysis complete."
fi

# ------------------------------------------------------------------------------
# STEP 4: Production Database Schema Migration
# ------------------------------------------------------------------------------
stage "Step 4/6: Executing Database Schema Migrations"

if [ "$DRY_RUN" = false ]; then
  MIGRATION_URL=""
  if ! MIGRATION_URL="$(db_url_resolve prod "$DB_URL_OVERRIDE" direct)"; then
    error "PROD session connection is required: PROD_DIRECT_URL or deploy/dokploy/.env.prod DIRECT_URL"
    exit 1
  fi
  log "Applying migrations over PROD session connection (DIRECT_URL)..."
  if [[ -f "${REPO_ROOT}/web/scripts/migrate.mjs" ]]; then
    (
      cd "${REPO_ROOT}/web"
      DATABASE_URL="$MIGRATION_URL" node scripts/migrate.mjs
    )
  else
    error "CRITICAL: Unable to execute database migrations! Repository checkout at '${REPO_ROOT}/web/scripts/migrate.mjs' is required."
    exit 1
  fi
  ok "Database schema migrations applied to Production."
else
  ok "[DRY-RUN] Production database schema migration simulated (PROD_DIRECT_URL session connection, no container check)."
fi

# ------------------------------------------------------------------------------
# STEP 5: Zero-Downtime Rolling Container Replacement
# ------------------------------------------------------------------------------
stage "Step 5/6: Zero-Downtime Rolling Container Replacement"

# Resolve release image tag (SHA or timestamp if not specified)
RELEASE_TAG="${IMAGE_TAG}"
if [[ -z "$RELEASE_TAG" || "$RELEASE_TAG" == "latest" ]]; then
  RELEASE_TAG="$(git -C "${REPO_ROOT}" rev-parse --short HEAD 2>/dev/null || date -u +%Y%m%d_%H%M%SZ)"
fi
log "Target Release Tag: ${RELEASE_TAG}"

BASE_URL="https://${PROD_DOMAIN:-cafemood.app}"
PREV_VERSION=""
PREV_BOOT_TIME=""
PREV_CONTAINER_ID=""
if [ "$DRY_RUN" = false ]; then
  PRE_PROBE="$(curl -fsS -m 5 -A "${SMOKE_UA}" "${BASE_URL}/api/health" 2>/dev/null || echo "")"
  if [[ -n "$PRE_PROBE" ]]; then
    PREV_VERSION="$(echo "$PRE_PROBE" | grep -oE '"version"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
    PREV_BOOT_TIME="$(echo "$PRE_PROBE" | grep -oE '"boot_time"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
  fi
  if docker ps --filter "name=coffeemode-web-prod" --format '{{.ID}}' &>/dev/null; then
    PREV_CONTAINER_ID="$(docker ps -q --filter "name=coffeemode-web-prod" 2>/dev/null || echo "")"
  fi
fi

COMPOSE_FILE="${REPO_ROOT}/deploy/dokploy/docker-compose.prod.yml"
COMPOSE_ENV_ARGS=()
if [[ -f "$ENV_FILE" ]]; then
  COMPOSE_ENV_ARGS=(--env-file "$ENV_FILE")
fi

if [[ -n "$DEPLOY_URL" ]]; then
  log "Triggering Dokploy production deployment webhook..."
  if [ "$DRY_RUN" = false ]; then
    AUTH_HEADER=()
    if [[ -n "$DEPLOY_TOKEN" ]]; then
      AUTH_HEADER=(-H "Authorization: Bearer ${DEPLOY_TOKEN}")
    fi
    # bash 3.2 (macOS) + `set -u`: an empty array expansion aborts the script.
    curl -fsS --max-time 30 -X POST "${AUTH_HEADER[@]+"${AUTH_HEADER[@]}"}" "${DEPLOY_URL}"
    ok "Dokploy deployment webhook triggered."
  else
    ok "[DRY-RUN] Dokploy production deploy webhook call simulated."
  fi
else
  log "Executing local Docker Compose zero-downtime rolling update (start-first)..."
  if [ "$DRY_RUN" = false ]; then
    IMAGE_TAG="${RELEASE_TAG}" docker compose "${COMPOSE_ENV_ARGS[@]+"${COMPOSE_ENV_ARGS[@]}"}" -f "$COMPOSE_FILE" build web-prod
    docker tag "coffeemode-web-prod:${RELEASE_TAG}" "coffeemode-web-prod:latest" 2>/dev/null || true
    IMAGE_TAG="${RELEASE_TAG}" docker compose "${COMPOSE_ENV_ARGS[@]+"${COMPOSE_ENV_ARGS[@]}"}" -f "$COMPOSE_FILE" up -d web-prod
    ok "Production web container updated with tag '${RELEASE_TAG}'."
  else
    ok "[DRY-RUN] Docker Compose build & up -d web-prod with tag '${RELEASE_TAG}' simulated."
  fi
fi

# ------------------------------------------------------------------------------
# STEP 5b: Standalone Auth Boundary (BRAWUKA-1091)
# ------------------------------------------------------------------------------
# The web swap above moves one image. The standalone auth container is a second
# image with its own digest, and a rollback must restore the pair that ran
# against the boundary snapshot. Apply the auth boundary here, before the
# release row is written and before verification.
stage "Step 5b/6: Standalone Auth Boundary"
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
      "The release boundary is not recorded; fix auth before re-running the release."; then
      exit 1
    fi
    AUTH_BOUNDARY_DIGEST="$AUTH_REQUESTED"
  fi
fi

# Record release metadata for instant rollback auto-discovery. The auth image
# is the third field; rows written before BRAWUKA-1091 carry three fields and
# remain readable (lib/release-boundary.sh).
mkdir -p "$RELEASE_HISTORY_DIR"
if [ "$DRY_RUN" = false ]; then
  echo "${TIMESTAMP}|${RELEASE_TAG}|${AUTH_BOUNDARY_DIGEST}|${SNAPSHOT_PATH:-}" >> "$RELEASE_LOG"
  ok "Recorded release in ${RELEASE_LOG} (auth: ${AUTH_BOUNDARY_DIGEST:-none})."
else
  ok "[DRY-RUN] Recorded release ${RELEASE_TAG} (auth: ${AUTH_BOUNDARY_DIGEST:-none}) in releases.log simulated."
fi

# ------------------------------------------------------------------------------
# STEP 6: Post-Deployment Production Verification
# ------------------------------------------------------------------------------
stage "Step 6/6: Post-Deployment Production Verification"

if [ "$DRY_RUN" = false ]; then
  if [[ -n "$DEPLOY_URL" ]]; then
    log "Waiting for Dokploy asynchronous deployment convergence for target release '${RELEASE_TAG}'..."
    log "Pre-deployment baseline: version='${PREV_VERSION:-none}', boot_time='${PREV_BOOT_TIME:-none}', container='${PREV_CONTAINER_ID:-none}'"

    MAX_RETRIES=60
    RETRY=0
    CONVERGED=false
    while [ $RETRY -lt $MAX_RETRIES ]; do
      RETRY=$((RETRY + 1))
      HEALTH_BODY="$(curl -fsS -m 3 -A "${SMOKE_UA}" "${BASE_URL}/api/health" 2>/dev/null || echo "")"
      if echo "$HEALTH_BODY" | grep -q '"ok":true'; then
        CURR_VERSION="$(echo "$HEALTH_BODY" | grep -oE '"version"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
        CURR_BOOT_TIME="$(echo "$HEALTH_BODY" | grep -oE '"boot_time"\s*:\s*"[^"]+"' | cut -d'"' -f4 || echo "")"
        CURR_CONTAINER_ID=""
        if docker ps --filter "name=coffeemode-web-prod" --format '{{.ID}}' &>/dev/null; then
          CURR_CONTAINER_ID="$(docker ps -q --filter "name=coffeemode-web-prod" 2>/dev/null || echo "")"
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
      ok "Production release convergence verified."
    else
      error "Timed out waiting for production release to converge after 180s. Live endpoint still reflects pre-deployment state. Dokploy build may have failed or stalled."
      exit 1
    fi
  else
    log "Polling health endpoint on ${BASE_URL}/api/health for release convergence (timeout: 60s)..."
    MAX_RETRIES=20
    RETRY=0
    IS_HEALTHY=false
    while [ $RETRY -lt $MAX_RETRIES ]; do
      RETRY=$((RETRY + 1))
      if curl -fsS -m 3 -A "${SMOKE_UA}" "${BASE_URL}/api/health" 2>/dev/null | grep -q '"ok":true'; then
        IS_HEALTHY=true
        break
      fi
      sleep 3
    done

    if [ "$IS_HEALTHY" = true ]; then
      ok "Production healthcheck is green."
    else
      error "Timed out waiting for production healthcheck on ${BASE_URL}/api/health after 60s."
      exit 1
    fi
  fi

  if [ "$SKIP_SMOKE" = false ]; then
    log "Executing automated smoke test suite against Production..."
    "${SCRIPT_DIR}/smoke-test.sh" prod || {
      error "Production smoke test FAILED!"
      exit 1
    }
    ok "All production smoke tests passed."
  else
    log "Skipping production smoke tests (--skip-smoke)."
  fi
else
  ok "[DRY-RUN] Production health convergence polling and smoke tests simulated."
fi

# Success: clear failure trap
trap - ERR

echo ""
echo "=============================================================================="
echo -e "${BOLD}${GREEN}Production Zero-Downtime Upgrade Completed Successfully!${NC}"
echo "=============================================================================="
echo "Environment: production"
echo "Release Tag: ${IMAGE_TAG}"
echo "Auth Image:  ${AUTH_BOUNDARY_DIGEST:-None}"
echo "Snapshot:    ${SNAPSHOT_PATH:-None}"
echo "Status:      Healthy & Live"
echo "URL:         https://${PROD_DOMAIN:-cafemood.app}"
echo "=============================================================================="
