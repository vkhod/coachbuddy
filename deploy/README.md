# Deploying Coach Buddy to the server

Phase 6. CI pushes the four images to GHCR on every merge to `main`
(`ghcr.io/vkhod/coachbuddy/<service>:<git SHA>`). On the server, `deploy.sh`
runs one SHA as one environment: `prod` (`cocoach.vkhod.dev`) or `staging`
(`cocoach-staging.vkhod.dev`, started on demand, behind a password). The deploy
workflow (step 4) calls it over SSH; you can also run it by hand.

| File | Where it goes | What it is |
|---|---|---|
| `../compose.prod.yml` | fetched by `deploy.sh` per SHA | GHCR images, memory limits, ports on 127.0.0.1, fixed subnet |
| `deploy.sh` | `/opt/coachbuddy/bin/deploy.sh` | pull, start, wait for health, fall back to the previous SHA on failure, keep the last three |
| `env.example` | `/opt/coachbuddy/<env>/.env` | settings and secrets per environment |
| `cocoach.caddy` | `/etc/caddy/conf.d/cocoach.caddy` | both sites: `/api/*` to the gateway, the rest to the web app |
| `test-deploy.sh` | CI only | tests `deploy.sh` with a stand-in `docker` |

Ports and subnets: production web 8241, gateway 8242, `172.31.241.0/24`;
staging 8251, 8252, `172.31.251.0/24` (plan section 2.5; 5000, 6780, 8231 and
8232 are taken on the server).

Memory limits (in `compose.prod.yml`, from plan section 2.6): MongoDB 512 MB,
agents 640 MB, web 256 MB, Postgres 192 MB, Redis and gateway 96 MB each, mcp
64 MB. About 1.9 GB for one environment at its limits; steady state is lower.

## One-time server setup (step 3, you run these)

Run as your admin user. Nothing here touches the other projects except the one
`import` line in the main Caddyfile.

1. **Images**: in GitHub, each of the four packages (`coachbuddy/gateway-go`,
   `agents-python`, `mcp-rust`, `pwa-nextjs`) > Package settings > Change
   visibility > Public, so the server pulls without a token.

2. **DNS**: `A` records for `cocoach.vkhod.dev` and `cocoach-staging.vkhod.dev`
   pointing at the server (plus `AAAA` if the other sites have one).

3. **Deploy user and folders**:
   ```bash
   sudo adduser --system --group --shell /bin/bash --home /opt/coachbuddy cbdeploy
   sudo usermod -aG docker cbdeploy
   sudo install -d -o cbdeploy -g cbdeploy -m 750 /opt/coachbuddy/{bin,prod,staging,branding}
   sudo install -o root -g root -m 755 deploy/deploy.sh /opt/coachbuddy/bin/deploy.sh
   ```
   The server needs no clone of the repo: download `deploy.sh` at the commit
   you deploy and compare its hash with your local copy
   (`git show <SHA>:deploy/deploy.sh | sha256sum`) before installing it:
   ```bash
   curl -fsSL -o /tmp/deploy.sh \
     https://raw.githubusercontent.com/vkhod/coachbuddy/<full SHA>/deploy/deploy.sh
   sha256sum /tmp/deploy.sh
   sudo install -o root -g root -m 755 /tmp/deploy.sh /opt/coachbuddy/bin/deploy.sh && rm /tmp/deploy.sh
   ```
   Being in the `docker` group is as powerful as root; the forced command below
   is what limits the key to `deploy.sh`.

4. **Settings**: for each of `prod` and `staging`, copy `env.example`, fill it
   in (new secrets per environment, `openssl rand -hex 32`), and use the
   staging values in the staging file (8251, 8252, `172.31.251.0/24`,
   `https://cocoach-staging.vkhod.dev`):
   ```bash
   sudo install -o cbdeploy -g cbdeploy -m 600 /dev/null /opt/coachbuddy/prod/.env
   sudoedit /opt/coachbuddy/prod/.env
   ```
   Check that the two subnets are free:
   `docker network inspect $(docker network ls -q) --format '{{.Name}} {{range .IPAM.Config}}{{.Subnet}}{{end}}'`.

5. **Deploy key** (the workflow's key, step 4): make a key pair just for this,
   `ssh-keygen -t ed25519 -N '' -C coachbuddy-deploy -f cb_deploy`, and add the
   public half for `cbdeploy`, limited to the script:
   ```bash
   sudo install -d -o cbdeploy -g cbdeploy -m 700 /opt/coachbuddy/.ssh
   echo "command=\"/opt/coachbuddy/bin/deploy.sh\",restrict $(cat cb_deploy.pub)" \
     | sudo tee /opt/coachbuddy/.ssh/authorized_keys
   sudo chown cbdeploy:cbdeploy /opt/coachbuddy/.ssh/authorized_keys
   sudo chmod 600 /opt/coachbuddy/.ssh/authorized_keys
   ```
   The private half goes into the GitHub Environments in step 4, then delete
   the local copy.

6. **Caddy**: in the wod2beats repo, add `import /etc/caddy/conf.d/*.caddy` to
   the Caddyfile (so its deploy keeps the line), and on the server:
   ```bash
   sudo install -d /etc/caddy/conf.d
   sudo install -m 644 deploy/cocoach.caddy /etc/caddy/conf.d/cocoach.caddy
   printf 'basic_auth {\n\tcoach %s\n}\n' "$(caddy hash-password)" \
     | sudo tee /etc/caddy/cocoach-staging.auth >/dev/null
   sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
   ```
   `caddy validate` catches a bad file before the reload, so the other sites
   keep running.

7. **Swap** (recommended in plan 2.6; 2 GB):
   ```bash
   sudo fallocate -l 2G /swapfile && sudo chmod 600 /swapfile
   sudo mkswap /swapfile && sudo swapon /swapfile
   echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
   ```

8. **First deploy by hand**, with the SHA of a merge to `main` whose four
   `publish` jobs are green. Run it from a folder `cbdeploy` can read, such as
   its home: Docker Compose reads the current folder, and from `/root` it
   stops with `stat .: permission denied`.
   ```bash
   cd /opt/coachbuddy
   sudo -u cbdeploy /opt/coachbuddy/bin/deploy.sh deploy prod <full SHA>
   sudo -u cbdeploy /opt/coachbuddy/bin/deploy.sh status prod
   docker exec coachbuddy-prod-gateway-go-1 /app/gateway invite create -note "first coach"
   ```

## Automatic deploys (step 4, `.github/workflows/deploy.yml`)

After every merge to `main`, once the four `publish` jobs are green:

1. **staging** gets that SHA (`cocoach-staging.vkhod.dev`);
2. **production** waits for your approval in GitHub (the run shows "Review
   deployments"), then gets the same SHA;
3. staging is stopped again, so it only runs while a release waits for you.

A newer merge deploys staging even while an older release still waits for
approval; reject the older one in its run. A rejected release leaves staging
running until the next release or a manual stop.

By hand, Actions > Deploy > Run workflow: `deploy` any SHA to `staging` or
`prod` (production still asks for approval; deploying an earlier SHA is the
rollback), or `stop` staging.

One-time setup in GitHub, Settings > Environments:

- **production**: Required reviewers: you. Deployment branches: `main` only.
- **staging**: Deployment branches: `main` only.
- In **both**, three secrets:
  - `DEPLOY_HOST`: the server's host name or address.
  - `DEPLOY_SSH_KEY`: the private half of the `cbdeploy` key (step 5 above).
  - `DEPLOY_KNOWN_HOSTS`: the server's host key, from
    `ssh-keyscan -t ed25519 <host>`; the job refuses any other host key. Only
    the `ssh-ed25519 AAAA...` part is used, so the whole keyscan output, one
    line with or without the host in front, all work. The job log prints the
    key's `SHA256:` fingerprint; compare it with
    `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on the server.

The job connects as `cbdeploy`, so `deploy.sh` runs from `/opt/coachbuddy`.

## Everyday use

By hand, as `cbdeploy` from `/opt/coachbuddy` (see step 8):

```bash
deploy.sh deploy prod <SHA>     # also how to roll back: deploy an earlier SHA
deploy.sh status prod
deploy.sh stop staging          # data volumes are kept
```

A deploy that does not become healthy within 4 minutes starts the previous
SHA again and exits with an error, printing the containers and their last log
lines. Database migrations run when the gateway starts, so a migration must
keep the previous release working for one release (add first, remove a release
later), or a rollback breaks.
