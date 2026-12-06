#!/usr/bin/env bash
# Tests for deploy.sh without a server: a stand-in `docker` on PATH records
# every call and fails `up` for the SHAs listed in $FAKE_FAIL_SHAS. The compose
# files come from this checkout through a file:// URL.
#   deploy/test-deploy.sh        (CI runs it in the "compose files" job)
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

mkdir -p "$work/bin" "$work/raw" "$work/root/prod" "$work/root/staging"
cat >"$work/bin/docker" <<'SHIM'
#!/usr/bin/env bash
echo "IMAGE_TAG=${IMAGE_TAG:-} $*" >>"$FAKE_DOCKER_LOG"
case "$*" in
  "image ls"*) cat "$FAKE_IMAGES" ;;
  "image rm "*) echo "${*: -1}" >>"$FAKE_REMOVED" ;;
  *" up "*) for s in $FAKE_FAIL_SHAS; do [[ "$IMAGE_TAG" == "$s" ]] && exit 1; done ;;
esac
exit 0
SHIM
chmod +x "$work/bin/docker"
touch "$work/root/prod/.env" "$work/root/staging/.env" "$work/removed" "$work/images"

export PATH="$work/bin:$PATH" CB_ROOT="$work/root" CB_RAW_BASE="file://$work/raw"
export FAKE_DOCKER_LOG="$work/docker.log" FAKE_REMOVED="$work/removed" FAKE_IMAGES="$work/images" FAKE_FAIL_SHAS=""

sha() { printf '%040d' "$1" | tr 0 a | sed "s/^a/$1/"; }   # 40 hex characters, distinct per n
release() { mkdir -p "$work/raw/$1"; cp "$here/../compose.yml" "$here/../compose.prod.yml" "$work/raw/$1/"; }
run() { "$here/deploy.sh" "$@"; }
pass=0
ok() { pass=$((pass + 1)); echo "ok - $*"; }
no() { echo "not ok - $*"; exit 1; }

A=$(sha 1); B=$(sha 2); C=$(sha 3); D=$(sha 4); E=$(sha 5)
for s in "$A" "$B" "$C" "$D" "$E"; do release "$s"; done

# 1. A good deploy: pulled, started with --wait, recorded, linked.
run deploy prod "$A" 2>/dev/null
grep -q "IMAGE_TAG=$A compose -p coachbuddy-prod .* pull --quiet" "$FAKE_DOCKER_LOG" || no "pull"
grep -q "IMAGE_TAG=$A compose -p coachbuddy-prod .* up -d --no-build --remove-orphans --wait" "$FAKE_DOCKER_LOG" || no "up --wait"
[[ "$(basename "$(readlink -f "$CB_ROOT/prod/current")")" == "$A" ]] || no "current link"
grep -q " $A$" "$CB_ROOT/prod/deployed.log" || no "deployed.log"
ok "deploy records the SHA and links the release"

# 2. A release that does not come up: the previous one is started again, nothing recorded.
: >"$FAKE_DOCKER_LOG"
FAKE_FAIL_SHAS="$B" run deploy prod "$B" 2>/dev/null && no "a failed deploy must exit non-zero"
grep -q "IMAGE_TAG=$A compose .* up -d" "$FAKE_DOCKER_LOG" || no "previous release restarted"
[[ "$(basename "$(readlink -f "$CB_ROOT/prod/current")")" == "$A" ]] || no "current stays on A"
grep -q " $B$" "$CB_ROOT/prod/deployed.log" && no "B must not be recorded"
ok "a failed deploy starts the previous release again"

# 3. Bad input is refused before anything runs.
: >"$FAKE_DOCKER_LOG"
run deploy prod abc123 2>/dev/null && no "short SHA accepted"
run deploy production "$A" 2>/dev/null && no "unknown environment accepted"
SSH_ORIGINAL_COMMAND="deploy prod $A; rm -rf /" run 2>/dev/null && no "shell syntax accepted"
SSH_ORIGINAL_COMMAND="deploy prod $(sha 9)" run 2>/dev/null && no "a SHA with no compose files must fail"
[[ ! -s "$FAKE_DOCKER_LOG" ]] || no "docker must not be called for bad input"
ok "bad input is refused"

# 4. The forced-command form works, and the last three deploys are kept.
for s in "$C" "$D" "$E"; do SSH_ORIGINAL_COMMAND="deploy prod $s" run 2>/dev/null; done
for s in "$A" "$B" "$C" "$D" "$E"; do echo "ghcr.io/vkhod/coachbuddy/gateway-go:$s"; done >"$FAKE_IMAGES"
echo "ghcr.io/vkhod/coachbuddy/gateway-go:$A" >>"$FAKE_IMAGES"
run deploy prod "$E" 2>/dev/null
sort -u "$FAKE_REMOVED" >"$work/removed.sorted"
printf '%s\n' "ghcr.io/vkhod/coachbuddy/gateway-go:$A" "ghcr.io/vkhod/coachbuddy/gateway-go:$B" | sort >"$work/expected"
diff -u "$work/expected" "$work/removed.sorted" >/dev/null || no "prune removed $(tr '\n' ' ' <"$work/removed.sorted")"
[[ -d "$CB_ROOT/prod/releases/$C" && ! -d "$CB_ROOT/prod/releases/$A" ]] || no "old releases pruned"
ok "SSH_ORIGINAL_COMMAND works and only the last three releases are kept"

# 5. Staging: stop and status use the running release.
run deploy staging "$D" 2>/dev/null
: >"$FAKE_DOCKER_LOG"
run stop staging 2>/dev/null
grep -q "IMAGE_TAG=$D compose -p coachbuddy-staging .* down$" "$FAKE_DOCKER_LOG" || no "stop"
[[ "$(run status staging 2>/dev/null | head -1)" == "staging: $D" ]] || no "status"
grep -q " down -v" "$FAKE_DOCKER_LOG" && no "stop must keep the volumes"
ok "stop and status"

echo "$pass passed"
