#!/usr/bin/env bash
# Coach Buddy deploy script, run on the server (Phase 6 step 2).
#
#   deploy.sh deploy <prod|staging> <40-character git SHA>
#   deploy.sh stop   <prod|staging>     stop an environment (data volumes are kept)
#   deploy.sh status <prod|staging>     the running SHA and the containers
#
# The deploy workflow calls it over SSH as the deploy user, whose key in
# authorized_keys is limited to this script:
#   command="/opt/coachbuddy/bin/deploy.sh",restrict ssh-ed25519 AAAA... coachbuddy-deploy
# With a forced command, the words the client sent arrive in
# SSH_ORIGINAL_COMMAND; they are checked word by word like normal arguments.
#
# Layout (CB_ROOT, default /opt/coachbuddy):
#   bin/deploy.sh                  this script, installed by hand (it does not update itself)
#   <env>/.env                     the environment's settings and secrets (deploy/env.example)
#   <env>/releases/<sha>/          compose.yml and compose.prod.yml of that commit
#   <env>/current                  link to the running release
#   <env>/deployed.log             one line per successful deploy: time and SHA
#
# A deploy downloads the two compose files of the commit from GitHub, pulls the
# images ghcr.io/vkhod/coachbuddy/<service>:<sha>, starts them and waits until
# every service is healthy (the gateway applies database migrations as it
# starts). If that fails, the previous release is started again and the
# script exits with an error. Afterwards it keeps the Coach Buddy images and
# releases of the last three deploys of each environment and removes older ones.
set -euo pipefail

REPO="vkhod/coachbuddy"
CB_ROOT="${CB_ROOT:-/opt/coachbuddy}"
RAW_BASE="${CB_RAW_BASE:-https://raw.githubusercontent.com/$REPO}"
WAIT_SECONDS="${CB_WAIT_SECONDS:-240}"
KEEP=3

log() { printf '[deploy] %s\n' "$*" >&2; }
fail() { log "error: $*"; exit 1; }

usage() {
  cat >&2 <<'USAGE'
usage: deploy.sh deploy <prod|staging> <git SHA>
       deploy.sh stop   <prod|staging>
       deploy.sh status <prod|staging>
USAGE
  exit 2
}

# Arguments: from SSH_ORIGINAL_COMMAND under a forced command, else the command line.
if [[ -n "${SSH_ORIGINAL_COMMAND:-}" ]]; then
  # Only plain words; no quoting, globbing or shell syntax is interpreted.
  [[ "$SSH_ORIGINAL_COMMAND" =~ ^[a-z0-9\ ]+$ ]] || fail "unexpected characters in the command"
  read -r -a ARGS <<<"$SSH_ORIGINAL_COMMAND"
  # Some clients send the script name first.
  [[ "${ARGS[0]:-}" == "deploy.sh" ]] && ARGS=("${ARGS[@]:1}")
else
  ARGS=("$@")
fi

ACTION="${ARGS[0]:-}"
ENV_NAME="${ARGS[1]:-}"
[[ "$ENV_NAME" == "prod" || "$ENV_NAME" == "staging" ]] || usage

ENV_DIR="$CB_ROOT/$ENV_NAME"
ENV_FILE="$ENV_DIR/.env"
PROJECT="coachbuddy-$ENV_NAME"
[[ -f "$ENV_FILE" ]] || fail "$ENV_FILE is missing (see deploy/env.example)"

# compose runs docker compose for one release directory.
compose() {
  local dir="$1"; shift
  IMAGE_TAG="$(basename "$dir")" docker compose -p "$PROJECT" --project-directory "$dir" \
    --env-file "$ENV_FILE" -f "$dir/compose.yml" -f "$dir/compose.prod.yml" "$@"
}

current_release() {
  if [[ -L "$ENV_DIR/current" ]]; then readlink -f "$ENV_DIR/current"; fi
}

fetch_release() {
  local sha="$1" dir="$ENV_DIR/releases/$1" tmp
  [[ -f "$dir/compose.yml" && -f "$dir/compose.prod.yml" ]] && return 0
  tmp="$(mktemp -d "$ENV_DIR/releases/.fetch.XXXXXX")"
  for f in compose.yml compose.prod.yml; do
    curl -fsSL --retry 3 --max-time 30 -o "$tmp/$f" "$RAW_BASE/$sha/$f" \
      || { rm -rf "$tmp"; fail "cannot download $f for $sha"; }
  done
  mv "$tmp" "$dir"
}

start_release() {
  local dir="$1"
  log "pulling images for $(basename "$dir")"
  compose "$dir" pull --quiet
  log "starting $(basename "$dir") and waiting up to ${WAIT_SECONDS}s for the services"
  compose "$dir" up -d --no-build --remove-orphans --wait --wait-timeout "$WAIT_SECONDS"
}

# prune keeps the images and releases of the last $KEEP deploys of each
# environment (and the running ones) and removes older Coach Buddy images.
prune() {
  local keep=() env log_file sha dir
  for env in prod staging; do
    log_file="$CB_ROOT/$env/deployed.log"
    [[ -f "$log_file" ]] || continue
    while read -r sha; do keep+=("$sha"); done < <(awk '{print $2}' "$log_file" | tac | awk '!seen[$0]++' | head -n "$KEEP")
    if [[ -L "$CB_ROOT/$env/current" ]]; then keep+=("$(basename "$(readlink -f "$CB_ROOT/$env/current")")"); fi
  done
  local keep_list=" ${keep[*]} "
  docker image ls --format '{{.Repository}}:{{.Tag}}' "ghcr.io/$REPO/*" | while read -r ref; do
    [[ "$keep_list" == *" ${ref##*:} "* ]] && continue
    docker image rm "$ref" >/dev/null 2>&1 && log "removed image $ref" || true
  done
  for dir in "$ENV_DIR"/releases/*/; do
    [[ -d "$dir" ]] || continue
    sha="$(basename "$dir")"
    [[ "$keep_list" == *" $sha "* ]] || rm -rf "$dir"
  done
}

deploy() {
  local sha="$1" dir previous
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || fail "the SHA must be the full 40-character commit id"
  mkdir -p "$ENV_DIR/releases"
  exec 9>"$ENV_DIR/.lock"
  flock -n 9 || fail "another deploy of $ENV_NAME is running"

  fetch_release "$sha"
  dir="$ENV_DIR/releases/$sha"
  previous="$(current_release)"

  if ! start_release "$dir"; then
    compose "$dir" ps -a >&2 || true
    compose "$dir" logs --tail 50 >&2 || true
    if [[ -n "$previous" && "$previous" != "$dir" ]]; then
      log "starting the previous release $(basename "$previous") again"
      start_release "$previous" || log "the previous release did not come up either"
    fi
    fail "$sha did not become healthy on $ENV_NAME"
  fi

  ln -sfn "$dir" "$ENV_DIR/current"
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$sha" >>"$ENV_DIR/deployed.log"
  log "$ENV_NAME runs $sha"
  prune
}

case "$ACTION" in
  deploy)
    [[ ${#ARGS[@]} -eq 3 ]] || usage
    deploy "${ARGS[2]}"
    ;;
  stop)
    [[ ${#ARGS[@]} -eq 2 ]] || usage
    dir="$(current_release)"
    [[ -n "$dir" ]] || fail "$ENV_NAME has never been deployed"
    compose "$dir" down
    log "$ENV_NAME stopped (data kept; deploy again to start it)"
    ;;
  status)
    [[ ${#ARGS[@]} -eq 2 ]] || usage
    dir="$(current_release)"
    [[ -n "$dir" ]] || fail "$ENV_NAME has never been deployed"
    echo "$ENV_NAME: $(basename "$dir")"
    compose "$dir" ps
    ;;
  *)
    usage
    ;;
esac
