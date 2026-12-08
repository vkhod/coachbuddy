#!/usr/bin/env bash
# Runs one deploy.sh command on the server as cbdeploy (deploy.yml).
#   remote.sh deploy <staging|prod> <sha>
#   remote.sh stop staging
# Needs DEPLOY_HOST, DEPLOY_SSH_KEY and DEPLOY_KNOWN_HOSTS. The key's forced
# command runs deploy.sh with these words, whatever else is sent.
set -euo pipefail

: "${DEPLOY_HOST:?DEPLOY_HOST is not set in this GitHub Environment}"
: "${DEPLOY_SSH_KEY:?DEPLOY_SSH_KEY is not set in this GitHub Environment}"
: "${DEPLOY_KNOWN_HOSTS:?DEPLOY_KNOWN_HOSTS is not set in this GitHub Environment}"

# Secrets pasted from Windows or a phone can carry CR characters and spaces.
host="$(printf '%s' "$DEPLOY_HOST" | tr -d '\r[:space:]')"

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
umask 077
printf '%s\n' "$DEPLOY_SSH_KEY" | tr -d '\r' >"$dir/key"

# DEPLOY_KNOWN_HOSTS may be "<host> ssh-ed25519 AAAA...", just
# "ssh-ed25519 AAAA...", or the full ssh-keyscan output. Only the ed25519 key
# is taken, filed under a fixed alias, so the host name or address written in
# the secret does not have to match DEPLOY_HOST.
pubkey="$(printf '%s\n' "$DEPLOY_KNOWN_HOSTS" | tr -d '\r' |
  awk '{for (i = 1; i < NF; i++) if ($i == "ssh-ed25519") { print $i, $(i + 1); exit }}')"
if [ -z "$pubkey" ]; then
  echo "::error::DEPLOY_KNOWN_HOSTS holds no ssh-ed25519 key (expected: ssh-ed25519 AAAA...)"
  exit 1
fi
printf 'deploy-target %s\n' "$pubkey" >"$dir/known_hosts"
echo "Expecting the server's host key $(ssh-keygen -lf "$dir/known_hosts" | awk '{print $2}')"

# The host key must match DEPLOY_KNOWN_HOSTS: no trust on first use.
ssh -i "$dir/key" -o IdentitiesOnly=yes \
  -o UserKnownHostsFile="$dir/known_hosts" -o HostKeyAlias=deploy-target \
  -o StrictHostKeyChecking=yes \
  -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=30 \
  "cbdeploy@$host" "$*"
