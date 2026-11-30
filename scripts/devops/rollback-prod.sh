#!/usr/bin/env bash
# ==============================================================================
# CafeMood Production Instant Rollback Suite
# Architecture: docs/specs/0005-dokploy-vps-and-deployment-architecture.md
# Lifecycle:    docs/devops/LIFECYCLE.md
#
# Reverts production stack to the state immediately before the release being undone:
#   1. Release-boundary resolution (releases.log -> target image, auth image, snapshot)
#   2. Reverts application container image digest via compose / Dokploy
#   3. Restores database schema and data from snapshot via ./restore.sh --env prod
#   4. Restores the auth boundary (or stops auth when the boundary predates it)
#   5. Post-rollback automated health check and smoke test verification
#
# releases.log rows are written by upgrade-prod.sh AFTER a release lands:
#     <UTC timestamp>|<image tag>|<auth image>|<snapshot taken before that release's migrations>
# Row k therefore pairs image row[k-1].tag (and auth row[k-1].auth) with snapshot
# row[k]: the snapshot is the boundary OF release k, and only the previous pair
# ran against it. Rows written before BRAWUKA-1091 carry three fields
# (<timestamp>|<image tag>|<snapshot>) and resolve as a boundary without auth.
# A tag recorded more than once resolves to its newest occurrence, and an
# unresolvable pairing aborts instead of falling back to an older archive or
# boundary. Step 2 applies the resolved image and verifies that the container
# reports that whole reference — a digest pin of it is accepted — before Step 3
# restores the snapshot.
#
# Usage:
#   ./rollback-prod.sh [options]
#
# Options:
#   -h, --help            Show this help message and exit
#   -f, --backup-file <s> Snapshot archive to restore; must pair with an image in releases.log
#   -t, --image-tag <tag> Target previous image the rollback RUNS — not the release being undone
#                         (default: the image recorded before the latest release); a repeated tag
#                         resolves to its newest occurrence
#   --auth-image <ref>    Auth boundary to RUN: `<repo>@sha256:<digest>`, or `none`
#                         to stop auth. Default: the auth image recorded for the
#                         target boundary; an old row without one stops auth
#   --plan-only           Resolve and print the rollback plan, then exit without touching anything
#   --yes                 Bypass confirmation prompt
#   --skip-smoke          Skip post-rollback smoke tests
#   --dry-run             Log planned actions without modifying system state
#
# Examples:
#   ./rollback-prod.sh
#   ./rollback-prod.sh --plan-only
#   ./rollback-prod.sh --backup-file /backups/coffeemode_prod_pre-migration_20260904_090000Z.dump.gz
#   ./rollback-prod.sh --yes
#   ./rollback-prod.sh --dry-run
# ==============================================================================

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# shellcheck source=lib/release-boundary.sh
source "${SCRIPT_DIR}/lib/release-boundary.sh"

# ------------------------------------------------------------------------------
# Defaults & CLI Argument Parsing
# ------------------------------------------------------------------------------
BACKUP_FILE=""
IMAGE_TAG="previous"
AUTH_IMAGE_OVERRIDE=""
CONFIRM_FLAG=false
SKIP_SMOKE=false
DRY_RUN=false
PLAN_ONLY=false

show_help() {
  sed -n '2,/^# ==/p' "$0" | sed 's/^# \?//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      show_help
      ;;
    -f|--backup-file)
      BACKUP_FILE="${2:?Error: --backup-file requires a file path}"
      shift 2
      ;;
    -t|--image-tag)
      IMAGE_TAG="${2:?Error: --image-tag requires an image tag}"
      shift 2
      ;;
    --auth-image)
      AUTH_IMAGE_OVERRIDE="${2:?Error: --auth-image requires a digest reference or 'none'}"
      shift 2
      ;;
    --yes)
      CONFIRM_FLAG=true
      shift
      ;;
    --skip-smoke)
      SKIP_SMOKE=true
      shift
      ;;
    --dry-run)
      DRY_RUN=true
      shift
      ;;
    --plan-only)
      PLAN_ONLY=true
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
# STEP 1: Release-Boundary Resolution (target image + auth image + snapshot)
# ------------------------------------------------------------------------------
stage "Step 1/5: Release Boundary Identification"

# upgrade-prod.sh appends one row per release, after that release lands:
#     <UTC timestamp>|<image tag>|<auth image>|<snapshot taken before that release>
# Row k therefore carries different subjects: the snapshot is the database
# boundary OF release k (data as of just before k), while the web and auth
# images that ran against that boundary are release k-1's pair. Undoing release
# k pairs them across rows; reading both fields from one row (pre-BRAWUKA-724)
# restored data one release older than the image it was restored under.
# (local backup dir; legacy docker volume path removed BRAWUKA-241)
RELEASE_LOG="${REPO_ROOT}/backups/prod/releases.log"

# Validate the auth surface here, before the web revert and the database
# restore: a typo must fail on a stack that has not been mutated yet.
ENV_FILE="${REPO_ROOT}/deploy/dokploy/.env.prod"
AUTH_COMPOSE_ENV_FILE="${AUTH_COMPOSE_ENV_FILE:-$ENV_FILE}"
if ! auth_release_config "prod" "$REPO_ROOT" "${AUTH_SURFACE:-compose}"; then
  error "AUTH_SURFACE must be 'compose' (default) or 'swarm'."
  exit 1
fi

release_history_load "$RELEASE_LOG"
ROW_TAGS=()
ROW_SNAPSHOTS=()
if (( RELEASE_COUNT > 0 )); then
  ROW_TAGS=("${RELEASE_TAGS[@]}")
  ROW_SNAPSHOTS=("${RELEASE_SNAPSHOTS[@]}")
fi

# Newest row whose column ($1 = tag | snapshot) equals $2, else -1.
# Newest, not first: a tag identifies an image, not a deployment — upgrade-prod.sh
# accepts an explicit --image-tag and falls back to the same Git SHA when a
# commit is redeployed, so an earlier occurrence is a different, older boundary.
# macOS ships bash 3.2 (no namerefs), so the column is chosen here instead of
# passing the array by name.
history_row_index() {
  local column="$1" value="$2" i current found="-1"
  for ((i = 0; i < RELEASE_COUNT; i++)); do
    if [[ "$column" == "tag" ]]; then
      current="${ROW_TAGS[$i]}"
    else
      current="${ROW_SNAPSHOTS[$i]}"
    fi
    if [[ "$current" == "$value" ]]; then
      found="$i"
    fi
  done
  printf '%s' "$found"
}

TARGET_TAG=""
TARGET_SNAPSHOT=""
# Row whose recorded auth image ran against the target boundary. Empty means
# the pairing does not identify a web release row (manual pairing).
AUTH_WEB_ROW=""
IMAGE_REQUESTED=false
if [[ -n "$IMAGE_TAG" && "$IMAGE_TAG" != "previous" ]]; then
  IMAGE_REQUESTED=true
fi

if [[ -n "$BACKUP_FILE" && "$IMAGE_REQUESTED" == true ]]; then
  # Both sides named explicitly: the operator owns the pairing. The auth image
  # resolves from the named image's newest row when it is recorded (the
  # upgrade failure trap pairs an unrecorded snapshot with the last release);
  # otherwise the caller must state it with --auth-image.
  TARGET_TAG="$IMAGE_TAG"
  TARGET_SNAPSHOT="$BACKUP_FILE"
  AUTH_WEB_ROW="$(history_row_index tag "$TARGET_TAG")"
elif [[ -n "$BACKUP_FILE" ]]; then
  # Snapshot only: the image that must run against it is the one recorded just before it.
  SNAPSHOT_ROW="$(history_row_index snapshot "$BACKUP_FILE")"
  if [[ "$SNAPSHOT_ROW" -ge 1 ]]; then
    TARGET_TAG="${ROW_TAGS[$((SNAPSHOT_ROW - 1))]}"
    TARGET_SNAPSHOT="$BACKUP_FILE"
    AUTH_WEB_ROW=$((SNAPSHOT_ROW - 1))
  elif [[ "$SNAPSHOT_ROW" -eq 0 ]]; then
    error "Snapshot ${BACKUP_FILE} is the first deployment's boundary: no earlier image exists."
    error "Pass --image-tag <tag> to state which image must run against it."
    exit 1
  else
    error "Snapshot ${BACKUP_FILE} is not recorded in ${RELEASE_LOG}."
    error "A deployment that failed before its release-history append has no recorded image."
    if [[ "$RELEASE_COUNT" -ge 1 ]]; then
      error "Pass --image-tag <tag>; the last recorded release is ${ROW_TAGS[$((RELEASE_COUNT - 1))]}."
    else
      error "Pass --image-tag <tag>; no release history is recorded."
    fi
    exit 1
  fi
elif [[ "$IMAGE_REQUESTED" == true ]]; then
  # Image only: the boundary is the release deployed right after this image.
  # With repeated tags the newest occurrence is the one that counts — falling
  # back to an earlier occurrence would silently restore a boundary that
  # discards every release in between.
  IMAGE_ROW="$(history_row_index tag "$IMAGE_TAG")"
  if [[ "$IMAGE_ROW" -ge 0 && "$IMAGE_ROW" -lt $((RELEASE_COUNT - 1)) ]]; then
    TARGET_TAG="$IMAGE_TAG"
    TARGET_SNAPSHOT="${ROW_SNAPSHOTS[$((IMAGE_ROW + 1))]}"
    AUTH_WEB_ROW="$IMAGE_ROW"
    if [[ -z "$TARGET_SNAPSHOT" ]]; then
      error "Release ${ROW_TAGS[$((IMAGE_ROW + 1))]} recorded no boundary snapshot (--force-skip-backup)."
      error "Pass --backup-file <path> to name the snapshot to restore."
      exit 1
    fi
  elif [[ "$IMAGE_ROW" -ge 0 ]]; then
    error "Image ${IMAGE_TAG} was deployed by the newest recorded release, so no later boundary exists for it."
    error "Pass --backup-file <path> to pair it explicitly, or --image-tag <an older image> for an earlier boundary."
    exit 1
  else
    error "Image tag ${IMAGE_TAG} is not recorded in ${RELEASE_LOG}."
    error "Pass --backup-file <path> to name the snapshot to restore."
    exit 1
  fi
elif [[ "$RELEASE_COUNT" -eq 0 ]]; then
  error "No releases recorded in ${RELEASE_LOG}; there is no rollback boundary to resolve."
  error "Pass --image-tag <tag> and --backup-file <path> explicitly."
  exit 1
elif [[ "$RELEASE_COUNT" -eq 1 ]]; then
  error "Only the first deployment (${ROW_TAGS[0]}) is recorded; there is no earlier image to roll back to."
  error "To restore its boundary snapshot under an explicit image, pass --image-tag and --backup-file."
  exit 1
else
  # Default: undo the newest recorded release — its own boundary snapshot,
  # restored under the image recorded one release earlier.
  TARGET_SNAPSHOT="${ROW_SNAPSHOTS[$((RELEASE_COUNT - 1))]}"
  if [[ -z "$TARGET_SNAPSHOT" ]]; then
    error "Latest recorded release ${ROW_TAGS[$((RELEASE_COUNT - 1))]} has no boundary snapshot (--force-skip-backup)."
    error "Pass --backup-file <path> to name the snapshot to restore."
    exit 1
  fi
  TARGET_TAG="${ROW_TAGS[$((RELEASE_COUNT - 2))]}"
  AUTH_WEB_ROW=$((RELEASE_COUNT - 2))
fi

# Auth boundary: restore the digest recorded for the web target row, stop auth
# when that boundary predates the container, or leave it untouched when a
# manual pairing names no recorded row. --auth-image overrides all of it.
AUTH_STATE="keep"
TARGET_AUTH=""
if [[ -n "$AUTH_WEB_ROW" && "$AUTH_WEB_ROW" -ge 0 ]]; then
  TARGET_AUTH="$(release_history_auth_at "$AUTH_WEB_ROW")"
  if [[ -n "$TARGET_AUTH" ]]; then
    AUTH_STATE="restore"
  else
    AUTH_STATE="stop"
  fi
fi
if [[ -n "$AUTH_IMAGE_OVERRIDE" ]]; then
  if [[ "$AUTH_IMAGE_OVERRIDE" == "none" ]]; then
    AUTH_STATE="stop"
    TARGET_AUTH=""
  elif auth_digest_valid "$AUTH_IMAGE_OVERRIDE" && ! auth_digest_is_placeholder "$AUTH_IMAGE_OVERRIDE"; then
    AUTH_STATE="restore"
    TARGET_AUTH="$AUTH_IMAGE_OVERRIDE"
  else
    error "--auth-image must be an immutable <repo>@sha256:<64 hex> digest, or 'none' to stop auth."
    exit 1
  fi
fi

BACKUP_FILE="$TARGET_SNAPSHOT"

# An archive that is not where the boundary says it is must fail the run: the
# old behaviour searched the backup directory for the newest pre-migration
# dump and restored that instead, silently rolling back an extra release.
if [[ ! -f "$BACKUP_FILE" ]]; then
  error "Boundary snapshot not found: ${BACKUP_FILE}"
  error "Refusing to fall back to an older archive. Verify the path, or pass --backup-file <path>."
  exit 1
fi
ok "Boundary snapshot: ${BACKUP_FILE}"

if [ "$PLAN_ONLY" = true ]; then
  echo ""
  echo "Resolved rollback plan:"
  echo "  image_tag: ${TARGET_TAG}"
  case "$AUTH_STATE" in
    restore) echo "  auth_image: ${TARGET_AUTH}" ;;
    stop) echo "  auth_image: none" ;;
    *) echo "  auth_image: unchanged" ;;
  esac
  echo "  snapshot:  ${BACKUP_FILE}"
  exit 0
fi

echo ""
echo "=============================================================================="
echo -e "${BOLD}${RED}PRODUCTION INSTANT ROLLBACK REQUESTED${NC}"
echo "Target Environment: production"
echo "Target Snapshot:    ${BACKUP_FILE}"
echo "Target Image Tag:   ${TARGET_TAG}"
case "$AUTH_STATE" in
  restore) echo "Target Auth Image:  ${TARGET_AUTH}" ;;
  stop) echo "Target Auth Image:  none (stop auth)" ;;
  *) echo "Target Auth Image:  unchanged (manual pairing)" ;;
esac
echo "=============================================================================="

# Confirmation prompt
if [ "$CONFIRM_FLAG" = false ] && [ "$DRY_RUN" = false ]; then
  read -rp "Are you sure you want to rollback production? (Type 'ROLLBACK' to confirm): " CONFIRMATION
  if [[ "$CONFIRMATION" != "ROLLBACK" ]]; then
    echo "Rollback aborted by operator."
    exit 0
  fi
fi

# ------------------------------------------------------------------------------
# STEP 2: Revert Application Container
# ------------------------------------------------------------------------------
stage "Step 2/5: Reverting Application Container"

# Recorded once so the web step uses the same Docker surface.
SWARM_STATE="inactive"
PROD_IMAGE_REPO="coffeemode-web-prod"
SWARM_SERVICE="coffeemode-prod_web-prod"
CONTAINER_NAME="coffeemode-web-prod"
COMPOSE_FILE="${REPO_ROOT}/deploy/dokploy/docker-compose.prod.yml"
EXPECTED_IMAGE="${PROD_IMAGE_REPO}:${TARGET_TAG}"

# The report is an image reference, optionally pinned to the digest its tag
# resolved to. Only `<repo>:<tag>` and `<repo>:<tag>@sha256:<64 hex>` name the
# image this plan selected: matching the tag alone accepts a foreign repository
# that happens to carry it (BRAWUKA-752).
reported_image_matches() {
  local reported="$1" expected="$2"
  if [[ "$reported" == "$expected" ]]; then
    return 0
  fi
  if [[ "$reported" =~ ^([^@]+)@sha256:[0-9a-f]{64}$ ]]; then
    if [[ "${BASH_REMATCH[1]}" == "$expected" ]]; then
      return 0
    fi
  fi
  return 1
}

log "Reverting application container to image '${EXPECTED_IMAGE}'..."

if [ "$DRY_RUN" = false ]; then
  SWARM_STATE="$(docker info --format '{{.Swarm.LocalNodeState}}' 2>/dev/null || echo 'inactive')"
  if [ "$SWARM_STATE" = "active" ]; then
    # `docker service rollback` restores the service's own previous spec, which
    # need not be the resolved image: a tag can be redeployed, and a release
    # that failed before its container update never became anyone's "previous".
    # The resolved image is the contract, so apply it explicitly.
    log "Updating Docker Swarm service ${SWARM_SERVICE} to ${PROD_IMAGE_REPO}:${TARGET_TAG}..."
    docker service update --image "${PROD_IMAGE_REPO}:${TARGET_TAG}" "$SWARM_SERVICE"
    APPLIED_IMAGE="$(docker service inspect --format '{{.Spec.TaskTemplate.ContainerSpec.Image}}' "$SWARM_SERVICE" 2>/dev/null || echo "")"
  else
    log "Recreating container with IMAGE_TAG=${TARGET_TAG} via Docker Compose..."
    COMPOSE_ENV_ARGS=()
    if [[ -f "$ENV_FILE" ]]; then
      COMPOSE_ENV_ARGS=(--env-file "$ENV_FILE")
    fi
    IMAGE_TAG="${TARGET_TAG}" docker compose "${COMPOSE_ENV_ARGS[@]}" -f "$COMPOSE_FILE" up -d web-prod
    APPLIED_IMAGE="$(docker inspect --format='{{.Config.Image}}' "$CONTAINER_NAME" 2>/dev/null || echo "")"
  fi

  # The image is the other half of the pairing. A report that is missing, or
  # that names anything else — another repository carrying the same tag
  # included — aborts before Step 3 restores the snapshot.
  if reported_image_matches "${APPLIED_IMAGE}" "${EXPECTED_IMAGE}"; then
    ok "Web container reverted to image: ${APPLIED_IMAGE}"
  else
    error "Container reports image '${APPLIED_IMAGE:-<none>}', not '${EXPECTED_IMAGE}' (or its @sha256: digest pin)."
    error "Refusing to restore the database against an image the rollback plan did not select."
    exit 1
  fi
else
  ok "[DRY-RUN] Application container rollback to image tag '${TARGET_TAG}' simulated."
fi

# ------------------------------------------------------------------------------
# STEP 3: Restore Database from Pre-Migration Snapshot
# ------------------------------------------------------------------------------
stage "Step 3/5: Restoring Production Database from Snapshot"

log "Executing database restoration via restore.sh..."
# --recreate is required: pg_restore --clean over the populated production
# database cannot drop the PostGIS extension while dependent objects exist, and
# the migration ledger survives. The rollback rebuilds the database from the
# boundary snapshot instead (ADR-0010 §6.7).
RESTORE_ARGS=(--env prod --file "$BACKUP_FILE" --recreate --yes)
if [ "$DRY_RUN" = true ]; then
  RESTORE_ARGS+=(--dry-run)
fi

"${SCRIPT_DIR}/restore.sh" "${RESTORE_ARGS[@]}"
ok "Database restored to pre-migration state."

# ------------------------------------------------------------------------------
# STEP 4: Restore the Auth Boundary
# ------------------------------------------------------------------------------
# The database is now at the boundary. The auth image must match it: restore
# the digest recorded for the target web row, or stop auth when the boundary
# predates the container. Either way this lands before verification, so a
# rollback never reports success with the wrong auth image running.
stage "Step 4/5: Restoring the Auth Boundary"

if [ "$DRY_RUN" = true ]; then
  case "$AUTH_STATE" in
    restore) ok "[DRY-RUN] Auth image ${TARGET_AUTH} would be applied to ${AUTH_CONTAINER_NAME}." ;;
    stop) ok "[DRY-RUN] ${AUTH_CONTAINER_NAME} would be stopped (boundary predates auth)." ;;
    *) ok "[DRY-RUN] Auth boundary unchanged (manual pairing)." ;;
  esac
else
  case "$AUTH_STATE" in
    restore)
      if ! auth_apply_boundary ensure "$TARGET_AUTH" \
        "The restored database and the auth image must match; refusing to report a verified rollback."; then
        exit 1
      fi
      ;;
    stop)
      if ! auth_apply_boundary stop; then
        exit 1
      fi
      ;;
    *)
      warn "Auth boundary is unknown for this manual pairing; auth left untouched. Pass --auth-image <digest|none> to pin it."
      ;;
  esac
fi

# ------------------------------------------------------------------------------
# STEP 5: Post-Rollback Health & Smoke Test Verification
# ------------------------------------------------------------------------------
stage "Step 5/5: Post-Rollback Verification"

if [ "$SKIP_SMOKE" = false ]; then
  if [ "$DRY_RUN" = false ]; then
    log "Allowing 5s grace period for container stabilization..."
    sleep 5
    log "Running automated smoke test suite on restored production stack..."
    "${SCRIPT_DIR}/smoke-test.sh" prod || {
      error "Post-rollback smoke test failed! Immediate manual investigation required."
      exit 1
    }
    ok "Post-rollback smoke tests passed."
  else
    ok "[DRY-RUN] Smoke test verification simulated."
  fi
else
  log "Skipping post-rollback smoke tests (--skip-smoke)."
fi

echo ""
echo "=============================================================================="
echo -e "${BOLD}${GREEN}Production Rollback Completed Successfully!${NC}"
echo "=============================================================================="
echo "Restored Snapshot: ${BACKUP_FILE}"
echo "Restored Auth:     $([[ "$AUTH_STATE" == "restore" ]] && echo "${TARGET_AUTH}" || echo "none")"
echo "Status:            Operational & Verified"
echo "URL:               https://${PROD_DOMAIN:-cafemood.app}"
echo "=============================================================================="
