# shellcheck shell=bash
# ==============================================================================
# Release boundary helpers: the web tag, the auth image and the snapshot
# (BRAWUKA-1091).
#
# releases.log rows written by upgrade-prod.sh after a release lands:
#     <UTC timestamp>|<web tag>|<auth image>|<snapshot taken before that release>
# The auth image is the reviewed reference `<repo>@sha256:<64 hex>` that ran
# AFTER that release; an empty field means the boundary predates the auth
# container. Rows written before this change carry three fields:
#     <UTC timestamp>|<web tag>|<snapshot>
# and are read as "no auth boundary", so an old history still resolves.
#
# Sourced by upgrade-staging.sh, upgrade-prod.sh and rollback-prod.sh. The
# functions contain no logging of their own: callers own the operator output.
# ==============================================================================

AUTH_DIGEST_PATTERN='^[^|@[:space:]]+@sha256:[0-9a-f]{64}$'
AUTH_PLACEHOLDER_PATTERN='@sha256:0{64}$'

auth_digest_valid() {
  [[ "${1:-}" =~ $AUTH_DIGEST_PATTERN ]]
}

# The examples ship 64 zeros until the reviewed digest is published. Treat it
# as "not configured" instead of failing every pre-cutover release.
auth_digest_is_placeholder() {
  [[ "${1:-}" =~ $AUTH_PLACEHOLDER_PATTERN ]]
}

auth_reference_digest() {
  local ref="${1:-}"
  if [[ "$ref" =~ @(sha256:[0-9a-f]{64})$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  fi
}

# Compare by digest: a task may report `repo:tag@sha256:<d>` while the plan
# names `repo@sha256:<d>`. Both name the same image.
auth_reference_matches() {
  local reported="${1:-}" expected="${2:-}" reported_digest expected_digest
  [[ "$reported" == "$expected" ]] && return 0
  reported_digest="$(auth_reference_digest "$reported")"
  expected_digest="$(auth_reference_digest "$expected")"
  [[ -n "$reported_digest" && "$reported_digest" == "$expected_digest" ]]
}

# Precedence: explicit --auth-image > AUTH_IMAGE in the release environment.
# The auth digest lives in the Dokploy Compose project environment, which this
# script cannot read, so the operator exports it or names it explicitly. The
# whole-stack `.env.<env>` copy is not consulted: it is a different surface.
auth_release_requested_digest() {
  local explicit="${1:-}"
  if [[ -n "$explicit" ]]; then
    printf '%s' "$explicit"
  elif [[ -n "${AUTH_IMAGE:-}" ]]; then
    printf '%s' "${AUTH_IMAGE}"
  else
    printf ''
  fi
}

# auth_resolve_requested <env> <explicit>
# Sets AUTH_REQUESTED (empty when no boundary is configured) and rejects a
# placeholder or a mutable reference. Callers provide the logging functions
# (warn/error). Both upgrade scripts call this before any snapshot, migration
# or deploy webhook.
auth_resolve_requested() {
  local env="$1" explicit="${2:-}" requested
  AUTH_REQUESTED=""
  requested="$(auth_release_requested_digest "$explicit")"
  if [[ -n "$requested" ]] && auth_digest_is_placeholder "$requested"; then
    if [[ -n "$explicit" ]]; then
      error "--auth-image cannot be the 64-zero placeholder; pin the published digest."
      return 1
    fi
    warn "AUTH_IMAGE is still the 64-zero placeholder; auth is not configured for ${env}. Auth step skipped."
    return 0
  fi
  if [[ -n "$requested" ]] && ! auth_digest_valid "$requested"; then
    error "AUTH_IMAGE must be an immutable <repo>@sha256:<64 hex> digest, not '${requested}'."
    error "A release boundary cannot name a mutable tag. Publish and pin the reviewed digest first."
    return 1
  fi
  AUTH_REQUESTED="$requested"
  return 0
}

# Load a release history into parallel arrays. The sentinel keeps a trailing
# empty column, so `ts|tag|<digest>|` (--force-skip-backup) keeps its shape.
release_history_load() {
  local log="${1:-}" line
  local -a fields
  RELEASE_TAGS=()
  RELEASE_AUTHS=()
  RELEASE_SNAPSHOTS=()
  RELEASE_COUNT=0
  [[ -f "$log" ]] || return 0
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -n "$line" ]] || continue
    IFS='|' read -r -a fields <<< "${line}|__RELEASE_END__"
    if (( ${#fields[@]} >= 5 )); then
      RELEASE_TAGS+=("${fields[1]}")
      RELEASE_AUTHS+=("${fields[2]}")
      RELEASE_SNAPSHOTS+=("${fields[3]}")
    elif (( ${#fields[@]} == 4 )); then
      RELEASE_TAGS+=("${fields[1]}")
      RELEASE_AUTHS+=("")
      RELEASE_SNAPSHOTS+=("${fields[2]}")
    fi
  done < "$log"
  RELEASE_COUNT="${#RELEASE_TAGS[@]}"
}

# The auth image active after <row>: its recorded digest, or the nearest
# earlier one when that row did not record auth (pre-cutover rows). Empty when
# no row recorded an auth boundary.
release_history_auth_at() {
  local index="${1:-0}"
  while (( index >= 0 )); do
    if [[ -n "${RELEASE_AUTHS[$index]:-}" ]]; then
      printf '%s' "${RELEASE_AUTHS[$index]}"
      return 0
    fi
    index=$((index - 1))
  done
  printf '%s' ""
}

# ------------------------------------------------------------------------------
# Auth deployment surface (Dokploy Compose project or Swarm service)
# ------------------------------------------------------------------------------
# BRAWUKA-1093 deploys auth as a Dokploy Compose project
# (`coffeemode-auth-<env>`), so Compose is the default. The surface is never
# inferred from `docker info`: a Swarm host can also run Compose projects, and
# the auth vehicle is chosen by the release, not by the host's node state.
#
# `auth_release_config` sets the globals every function below reads. Callers
# override with the documented environment variables when the observed host
# names differ.

# auth_release_config <env> <repo-root> <surface>
auth_release_config() {
  local env="$1" repo_root="$2" requested_surface="${3:-compose}"
  case "$requested_surface" in
    compose|swarm)
      AUTH_SURFACE="$requested_surface"
      ;;
    *)
      printf 'AUTH_SURFACE must be compose or swarm, not %s\n' "$requested_surface" >&2
      return 1
      ;;
  esac
  AUTH_SERVICE_NAME="${AUTH_SERVICE_NAME:-auth-${env}}"
  AUTH_COMPOSE_PROJECT="${AUTH_COMPOSE_PROJECT:-coffeemode-auth-${env}}"
  AUTH_COMPOSE_FILE="${AUTH_COMPOSE_FILE:-${repo_root}/deploy/dokploy/docker-compose.auth.${env}.yml}"
  AUTH_COMPOSE_ENV_FILE="${AUTH_COMPOSE_ENV_FILE:-}"
  # Compose v2 names a container `<project>-<service>-1`, i.e.
  # `coffeemode-auth-prod-auth-prod-1` for the BRAWUKA-1093 project. Lookup
  # never relies on it: the container is resolved by Compose labels.
  AUTH_CONTAINER_NAME="${AUTH_CONTAINER_NAME:-${AUTH_COMPOSE_PROJECT}-${AUTH_SERVICE_NAME}-1}"
  AUTH_SWARM_SERVICE="${AUTH_SWARM_SERVICE:-coffeemode-auth-${env}_auth-${env}}"
  AUTH_HEALTH_ATTEMPTS="${AUTH_HEALTH_ATTEMPTS:-20}"
  AUTH_HEALTH_INTERVAL="${AUTH_HEALTH_INTERVAL:-3}"
}

# Compose v2 labels every container with the project and service that created
# it. Resolving by those labels works for the Dokploy project even though the
# directory-derived project name (`dokploy`) is not the deployed one.
auth_compose_running_containers() {
  docker ps -q \
    --filter "label=com.docker.compose.project=${AUTH_COMPOSE_PROJECT}" \
    --filter "label=com.docker.compose.service=${AUTH_SERVICE_NAME}" 2>/dev/null || true
}

auth_compose_all_containers() {
  docker ps -aq \
    --filter "label=com.docker.compose.project=${AUTH_COMPOSE_PROJECT}" \
    --filter "label=com.docker.compose.service=${AUTH_SERVICE_NAME}" 2>/dev/null || true
}

auth_service_exists() {
  if [[ "$AUTH_SURFACE" == "swarm" ]]; then
    docker service inspect "$AUTH_SWARM_SERVICE" >/dev/null 2>&1
  else
    [[ -n "$(auth_compose_all_containers)" ]]
  fi
}

auth_current_reference() {
  local id=""
  if [[ "$AUTH_SURFACE" == "swarm" ]]; then
    docker service inspect --format '{{.Spec.TaskTemplate.ContainerSpec.Image}}' "$AUTH_SWARM_SERVICE" 2>/dev/null || true
    return
  fi
  id="$(auth_compose_all_containers | head -n 1)"
  if [[ -z "$id" ]]; then
    printf ''
    return 0
  fi
  docker inspect --format '{{.Config.Image}}' "$id" 2>/dev/null || true
}

auth_running_containers() {
  if [[ "$AUTH_SURFACE" == "swarm" ]]; then
    docker ps -q --filter "label=com.docker.swarm.service.name=${AUTH_SWARM_SERVICE}" 2>/dev/null || true
  else
    auth_compose_running_containers
  fi
}

# Healthy means a running container for this project reports `healthy` AND the
# target image. The image healthcheck is the `/health` probe, so this waits on
# the endpoint without needing a published port.
auth_wait_healthy() {
  local target="$1"
  local attempts="${2:-${AUTH_HEALTH_ATTEMPTS:-20}}" interval="${3:-${AUTH_HEALTH_INTERVAL:-3}}"
  local attempt id status reported
  for ((attempt = 1; attempt <= attempts; attempt++)); do
    while IFS= read -r id; do
      [[ -n "$id" ]] || continue
      status="$(docker inspect --format '{{.State.Health.Status}}' "$id" 2>/dev/null || true)"
      reported="$(docker inspect --format '{{.Config.Image}}' "$id" 2>/dev/null || true)"
      if [[ "$status" == "healthy" ]] && auth_reference_matches "$reported" "$target"; then
        return 0
      fi
    done < <(auth_running_containers)
    [[ "$attempt" -lt "$attempts" ]] && sleep "$interval"
  done
  return 1
}

# Apply the target image. Swarm: an explicit service update, never
# `docker service rollback` (its "previous spec" need not be the boundary).
# Compose: the auth-only Dokploy project, addressed explicitly with `-p` so a
# run from the compose file's directory cannot create a second `dokploy`
# project. `AUTH_IMAGE` is injected inline; the project environment supplies
# `DATABASE_URL` and the default `SERVICE_ACCOUNT_ID` (BRAWUKA-1094: only the
# default is supported).
auth_apply_image() {
  local target="$1"
  if [[ "$AUTH_SURFACE" == "swarm" ]]; then
    docker service update --image "$target" "$AUTH_SWARM_SERVICE"
    # `service update` does not restore replicas after a stop (scale 0).
    docker service scale "${AUTH_SWARM_SERVICE}=1" >/dev/null
    return
  fi
  if [[ ! -f "$AUTH_COMPOSE_FILE" ]]; then
    printf 'Auth compose file not found: %s\n' "$AUTH_COMPOSE_FILE" >&2
    return 1
  fi
  local env_args=()
  if [[ -n "$AUTH_COMPOSE_ENV_FILE" && -f "$AUTH_COMPOSE_ENV_FILE" ]]; then
    env_args=(--env-file "$AUTH_COMPOSE_ENV_FILE")
  fi
  AUTH_IMAGE="$target" docker compose -p "$AUTH_COMPOSE_PROJECT" \
    "${env_args[@]+"${env_args[@]}"}" -f "$AUTH_COMPOSE_FILE" up -d "$AUTH_SERVICE_NAME"
}

# Stop auth when the target boundary predates the container.
auth_stop() {
  local id
  if [[ "$AUTH_SURFACE" == "swarm" ]]; then
    docker service scale "${AUTH_SWARM_SERVICE}=0"
    return
  fi
  while IFS= read -r id; do
    [[ -n "$id" ]] || continue
    docker stop "$id" >/dev/null || return 1
  done < <(auth_compose_running_containers)
}

# One boundary application shared by both upgrade scripts and the rollback
# restore branch. Callers own the logging functions (log/ok/warn/error).
#   auth_apply_boundary ensure <digest> <failure-hint>
#   auth_apply_boundary stop
auth_apply_boundary() {
  local action="$1" target="${2:-}" hint="${3:-}" current
  if [[ "$action" == "stop" ]]; then
    if ! auth_service_exists; then
      ok "${AUTH_CONTAINER_NAME} is not running; nothing to stop."
      return 0
    fi
    log "Target boundary predates the auth container; stopping ${AUTH_CONTAINER_NAME}..."
    if ! auth_stop; then
      error "Failed to stop ${AUTH_CONTAINER_NAME}; the restored database predates the auth schema."
      return 1
    fi
    ok "${AUTH_CONTAINER_NAME} stopped: the boundary predates the auth container."
    return 0
  fi

  if ! auth_service_exists; then
    if [[ "$AUTH_SURFACE" == "swarm" ]]; then
      error "Auth service '${AUTH_SWARM_SERVICE}' does not exist, but this release pins ${target}."
    else
      error "Auth Compose project '${AUTH_COMPOSE_PROJECT}' has no ${AUTH_SERVICE_NAME} container, but this release pins ${target}."
    fi
    error "Deploy the auth-only Compose project first (deploy/dokploy/README.md); this pipeline never creates it."
    return 1
  fi

  current="$(auth_current_reference)"
  if [[ -n "$current" ]] && auth_reference_matches "$current" "$target"; then
    if [[ -n "$(auth_running_containers)" ]]; then
      ok "Auth image already matches the boundary: ${target}"
    else
      # A stopped container keeps its image. Re-applying starts it instead of
      # skipping, so a retry after a rollback stop can recover.
      log "${AUTH_CONTAINER_NAME} is stopped at ${target}; starting it..."
      if ! auth_apply_image "$target"; then
        error "Failed to start the auth boundary image ${target}."
        return 1
      fi
      ok "Auth image applied: ${target}"
    fi
  else
    log "Recreating ${AUTH_CONTAINER_NAME} at ${target} (running: ${current:-unknown})..."
    if ! auth_apply_image "$target"; then
      error "Failed to apply the auth boundary image ${target}."
      return 1
    fi
    ok "Auth image applied: ${target}"
  fi
  if ! auth_wait_healthy "$target"; then
    error "${AUTH_CONTAINER_NAME} did not become healthy on /health after ${AUTH_HEALTH_ATTEMPTS} attempt(s)."
    [[ -n "$hint" ]] && error "$hint"
    return 1
  fi
  ok "${AUTH_CONTAINER_NAME} is healthy on /health (${target})."
}
