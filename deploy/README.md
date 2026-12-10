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

## Backups (step 5)

`deploy.sh backup prod` dumps both databases of the running release into
`/opt/coachbuddy/prod/backups/<UTC time>/`: `postgres.dump` (`pg_dump -Fc`) and
`mongo.archive.gz` (`mongodump --archive --gzip`, every database). Redis holds
only rate-limit counters and is not backed up. A dump that fails leaves no
folder behind; the newest 14 are kept; `deploy.sh status prod` shows the last
one. A backup waits for a running deploy to finish. The files are readable only
by `cbdeploy`.

One-time setup on the server (as your admin user):

1. Install the `deploy.sh` that has `backup` (step 3's download, with the SHA
   of the merge that added it; compare the hash with the one in that pull
   request).
2. Run it every night at 03:17 server time, as `cbdeploy`:
   ```bash
   echo '17 3 * * * /opt/coachbuddy/bin/deploy.sh backup prod >>/opt/coachbuddy/prod/backup.log 2>&1' \
     | sudo crontab -u cbdeploy -
   sudo crontab -u cbdeploy -l
   ```
   (This replaces any other cron lines of `cbdeploy`; it has none otherwise.)
3. Take the first one by hand and check it:
   ```bash
   cd /opt/coachbuddy && sudo -u cbdeploy bin/deploy.sh backup prod
   sudo -u cbdeploy bin/deploy.sh status prod | head -2
   ```

### Off the server: Google Drive (D7)

When `/opt/coachbuddy/.config/rclone/rclone.conf` exists, each backup is also
copied to your Google Drive, folder `coachbuddy-backups/<env>/<UTC time>/`, by
rclone running in its own container (`rclone/rclone`, pinned in `deploy.sh`).
Copies older than 30 days are removed there. rclone gets the `drive.file`
scope: it sees only the files it created, not the rest of your Drive. If the
copy fails, the run fails (cron's `backup.log` says why) and the backup on the
server is kept. Without the file, backups stay on the server only.

One-time setup:

1. **On a computer with a browser** (Windows: `winget install Rclone.Rclone`,
   then open a new PowerShell): sign in to Google and copy the token it prints,
   the whole `{"access_token":...}` line:
   ```bash
   rclone authorize "drive" "eyJzY29wZSI6ImRyaXZlLmZpbGUifQ=="
   ```
   (The quoted text is `{"scope":"drive.file"}` in base64.)
2. **On the server**, create the config, readable only by `cbdeploy`:
   ```bash
   sudo install -d -o cbdeploy -g cbdeploy -m 700 /opt/coachbuddy/.config /opt/coachbuddy/.config/rclone
   sudo install -o cbdeploy -g cbdeploy -m 600 /dev/null /opt/coachbuddy/.config/rclone/rclone.conf
   sudoedit /opt/coachbuddy/.config/rclone/rclone.conf
   ```
   with these four lines, the token from step 1 after `token = `:
   ```ini
   [cbbackup]
   type = drive
   scope = drive.file
   token = {"access_token":"...","token_type":"Bearer","refresh_token":"...","expiry":"..."}
   ```
3. **On the server**, a backup now, then look for `coachbuddy-backups` in Drive:
   ```bash
   cd /opt/coachbuddy && sudo -u cbdeploy bin/deploy.sh backup prod
   ```
   It ends with `copying to cbbackup:coachbuddy-backups/prod/...`.

To restore from Drive, download the folder to `/opt/coachbuddy/prod/backups/`
and follow "Restore".

### Restore

Into the running environment (here `prod`), replacing what is there. Stop the
gateway first so nothing writes meanwhile, and start it again afterwards:

```bash
cd /opt/coachbuddy
E=/opt/coachbuddy/prod; R="$(readlink -f "$E/current")"
B="$E/backups/<UTC time>"
C="sudo -u cbdeploy env IMAGE_TAG=$(basename "$R") docker compose -p coachbuddy-prod --project-directory $R --env-file $E/.env -f $R/compose.yml -f $R/compose.prod.yml"
$C stop gateway-go agents-python
$C exec -T postgres pg_restore -U coachbuddy -d coachbuddy --clean --if-exists --no-owner <"$B/postgres.dump"
$C exec -T mongodb sh -c 'exec mongorestore --quiet --archive --gzip --drop -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin' <"$B/mongo.archive.gz"
$C start gateway-go agents-python
```

The `MASTER_ENCRYPTION_KEY_HEX` of the `.env` must be the one the backup was
taken with, or the stored API keys cannot be read (coaches add them again).
Restoring prod's backup into staging works the same way with `staging` in the
paths and project name; stored keys are then unreadable there, by design.

## Monitoring (step 5)

No error tracker for now (D8). Each service's logs rotate at 10 MB × 3
(`compose.yml`); read them with `docker logs coachbuddy-prod-<service>-1`.

`.github/workflows/uptime.yml` checks production from outside every 15
minutes: the web app and `/api/v1/health` (gateway, the three databases and
mcp-rust) must answer 200, with three tries over two minutes so a deploy does
not count. A failure is a red run in Actions, and GitHub emails and notifies
you (scheduled runs notify the person who last changed the schedule line).
GitHub pauses schedules after 60 days without a commit; Actions > Uptime >
Enable workflow resumes it. Actions > Uptime > Run workflow checks now.

## Everyday use

By hand, as `cbdeploy` from `/opt/coachbuddy` (see step 8):

```bash
deploy.sh deploy prod <SHA>     # also how to roll back: deploy an earlier SHA
deploy.sh status prod           # also the last backup
deploy.sh backup prod           # a backup now (also runs nightly)
deploy.sh stop staging          # data volumes are kept
```

A deploy that does not become healthy within 4 minutes starts the previous
SHA again and exits with an error, printing the containers and their last log
lines. Database migrations run when the gateway starts, so a migration must
keep the previous release working for one release (add first, remove a release
later), or a rollback breaks.
