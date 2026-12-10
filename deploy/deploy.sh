#!/usr/bin/env bash
# Coach Buddy deploy script, run on the server (Phase 6 step 2).
#
#   deploy.sh deploy <prod|staging> <40-character git SHA>
#   deploy.sh stop   <prod|staging>     stop an environment (data volumes are kept)
#   deploy.sh status <prod|staging>     the running SHA, the containers and the last backup
#   deploy.sh backup <prod|staging>     dump Postgres and MongoDB into <env>/backups (Phase 6 step 5)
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
#   <env>/backups/<UTC time>/      postgres.dump (pg_dump -Fc) and mongo.archive.gz
#                                  (mongodump --archive --gzip); the last 14 are kept
#   .config/rclone/rclone.conf     optional: remote "cbbackup" (Google Drive); when it is
#                                  there, each backup is also copied off the server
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
KEEP_BACKUPS="${CB_KEEP_BACKUPS:-14}"
RCLONE_IMAGE="rclone/rclone:1.76.0"
RCLONE_DIR="$CB_ROOT/.config/rclone"
OFFSITE_KEEP_DAYS=30

log() { printf '[deploy] %s\n' "$*" >&2; }
fail() { log "error: $*"; exit 1; }

usage() {
  cat >&2 <<'USAGE'
usage: deploy.sh deploy <prod|staging> <git SHA>
       deploy.sh stop   <prod|staging>
       deploy.sh status <prod|staging>
       deploy.sh backup <prod|staging>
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

# backup dumps both databases of the running release. Each dump is written
# under a temporary name and renamed only when it is complete, so a backup
# folder either holds both files or is not there. The passwords stay inside
# the containers (their own environment); nothing secret is on a command line.
backup() {
  local dir stamp out tmp
  dir="$(current_release)"
  [[ -n "$dir" ]] || fail "$ENV_NAME has never been deployed"
  mkdir -p "$ENV_DIR/backups"
  # Waits for a running deploy rather than dumping half-started databases.
  exec 9>"$ENV_DIR/.lock"
  flock -w 600 9 || fail "a deploy of $ENV_NAME has held the lock for 10 minutes"

  umask 077
  stamp="${CB_BACKUP_STAMP:-$(date -u +%Y-%m-%dT%H%M%SZ)}"   # CB_BACKUP_STAMP: tests only
  out="$ENV_DIR/backups/$stamp"
  tmp="$ENV_DIR/backups/.$stamp.partial"
  [[ ! -e "$out" ]] || fail "$out already exists; try again in a second"
  rm -rf "$tmp"
  mkdir -p "$tmp"
  log "dumping Postgres"
  compose "$dir" exec -T postgres pg_dump -U coachbuddy -d coachbuddy -Fc >"$tmp/postgres.dump" \
    || { rm -rf "$tmp"; fail "pg_dump failed"; }
  log "dumping MongoDB"
  # shellcheck disable=SC2016 # expanded by the shell inside the container
  compose "$dir" exec -T mongodb sh -c \
    'exec mongodump --quiet --archive --gzip -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin' \
    >"$tmp/mongo.archive.gz" || { rm -rf "$tmp"; fail "mongodump failed"; }
  [[ -s "$tmp/postgres.dump" && -s "$tmp/mongo.archive.gz" ]] || { rm -rf "$tmp"; fail "a dump is empty"; }
  mv -T "$tmp" "$out"
  log "backup $out ($(du -sh "$out" | cut -f1))"

  # Keep the newest $KEEP_BACKUPS (the names sort by time).
  local old
  while read -r old; do
    rm -rf "$ENV_DIR/backups/$old" && log "removed old backup $old"
  done < <(find "$ENV_DIR/backups" -mindepth 1 -maxdepth 1 -type d -name '20*' -printf '%f\n' | sort -r | tail -n +"$((KEEP_BACKUPS + 1))")

  if [[ -f "$RCLONE_DIR/rclone.conf" ]]; then
    offsite "$out" "$stamp"
  else
    log "no $RCLONE_DIR/rclone.conf: off-server copy skipped"
  fi
}

# offsite copies one backup folder to cbbackup:coachbuddy-backups/<env>/<time>
# and removes copies there older than $OFFSITE_KEEP_DAYS days. rclone runs in
# its own container as the deploy user; it may refresh the token in rclone.conf.
offsite() {
  local src="$1" stamp="$2" remote="cbbackup:coachbuddy-backups/$ENV_NAME"
  rclone_run() {
    docker run --rm --user "$(id -u):$(id -g)" -v "$RCLONE_DIR:/config/rclone" \
      -v "$src:/data:ro" "$RCLONE_IMAGE" "$@"
  }
  log "copying to $remote/$stamp"
  rclone_run copy --retries 3 /data "$remote/$stamp" \
    || fail "the off-server copy failed (the backup on the server is kept)"
  if ! { rclone_run delete --min-age "${OFFSITE_KEEP_DAYS}d" "$remote" &&
    rclone_run rmdirs --leave-root "$remote"; }; then
    log "warning: could not remove old off-server copies"
  fi
}

last_backup() {
  find "$ENV_DIR/backups" -mindepth 1 -maxdepth 1 -type d -name '20*' -printf '%f\n' 2>/dev/null | sort | tail -n 1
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
    b="$(last_backup || true)"
    echo "last backup: ${b:-none}"
    compose "$dir" ps
    ;;
  backup)
    [[ ${#ARGS[@]} -eq 2 ]] || usage
    backup
    ;;
  *)
    usage
    ;;
esac
