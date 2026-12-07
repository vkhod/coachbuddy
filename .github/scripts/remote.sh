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

dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
umask 077
printf '%s\n' "$DEPLOY_SSH_KEY" >"$dir/key"
printf '%s\n' "$DEPLOY_KNOWN_HOSTS" >"$dir/known_hosts"

# The host key must match DEPLOY_KNOWN_HOSTS: no trust on first use.
ssh -i "$dir/key" -o IdentitiesOnly=yes \
  -o UserKnownHostsFile="$dir/known_hosts" -o StrictHostKeyChecking=yes \
  -o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=30 \
  "cbdeploy@$DEPLOY_HOST" "$*"
