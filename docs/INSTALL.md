# Installing Coach Buddy for a box

This guide is for running your own Coach Buddy for one box (gym) on one Linux
server, from the published images. It is the same setup that runs
`cocoach.vkhod.dev`; the details for that server, staging and the GitHub
deploy workflow are in [deploy/README.md](../deploy/README.md).

Read [Privacy](#privacy) before inviting coaches.

## What you need

- **A Linux server** with Docker Engine and the Compose plugin (`docker compose version`).
  - **Memory**: 4 GB. One install is limited to about 1.9 GB in total
    (MongoDB 512 MB, agents 640 MB, web 256 MB, Postgres 192 MB, Redis and
    gateway 96 MB each, mcp 64 MB); steady use is lower. Add 2 GB of swap.
  - **Disk**: a few GB for the images; the data and the backups of a box are small.
- **A domain name** pointing at the server (`A` record, plus `AAAA` if the server has IPv6).
- **A web server with HTTPS** in front. The examples use [Caddy](https://caddyserver.com),
  which gets the certificate itself.
- **An AI key per coach** (Gemini, OpenAI or Anthropic), which each coach adds
  in the app. Plans are built only with a real key; there is no offline mode.
  Optionally one key of the box's own, lent to coaches without one, with a
  monthly cap (`LENT_API_KEY`).

Coach Buddy needs no other inbound ports: the services listen on `127.0.0.1` only.

## 1. User and folders

As an admin user on the server:

```bash
sudo adduser --system --group --shell /bin/bash --home /opt/coachbuddy cbdeploy
sudo usermod -aG docker cbdeploy
sudo install -d -o cbdeploy -g cbdeploy -m 750 /opt/coachbuddy/{bin,prod,branding}
```

Membership of the `docker` group is as powerful as root; only admins should
log in as `cbdeploy`.

## 2. The deploy script

Pick a release: a commit on `main` of
[vkhod/coachbuddy](https://github.com/vkhod/coachbuddy/commits/main) whose
"Docker build" run is green (its four images are then published). Use the full
40-character SHA everywhere below as `<SHA>`.

```bash
curl -fsSL -o /tmp/deploy.sh \
  https://raw.githubusercontent.com/vkhod/coachbuddy/<SHA>/deploy/deploy.sh
less /tmp/deploy.sh            # read it: it runs as cbdeploy with Docker access
sudo install -o root -g root -m 755 /tmp/deploy.sh /opt/coachbuddy/bin/deploy.sh && rm /tmp/deploy.sh
```

## 3. Settings

Start from [deploy/env.example](../deploy/env.example):

```bash
sudo install -o cbdeploy -g cbdeploy -m 600 /dev/null /opt/coachbuddy/prod/.env
sudoedit /opt/coachbuddy/prod/.env
```

| Setting | Value |
|---|---|
| `JWT_SECRET`, `INTERNAL_GATEWAY_TOKEN`, `POSTGRES_PASSWORD`, `MONGO_PASSWORD`, `REDIS_PASSWORD` | each its own `openssl rand -hex 32` |
| `MASTER_ENCRYPTION_KEY_HEX` | `openssl rand -hex 32`. Encrypts the coaches' AI keys. Keep a copy somewhere safe: without it, a restored backup has unreadable keys (coaches add them again). Never change it on a running install. |
| `WEB_HOST_PORT`, `GATEWAY_HOST_PORT` | two free ports, e.g. `8241` and `8242` |
| `CB_SUBNET`, `TRUSTED_PROXIES` | the same unused private range, e.g. `172.31.241.0/24`. Check: `docker network inspect $(docker network ls -q) --format '{{.Name}} {{range .IPAM.Config}}{{.Subnet}}{{end}}'` |
| `PUBLIC_WEB_ORIGIN` | `https://<your domain>` |
| `PUBLIC_SHARE_BASE_URL` | `https://<your domain>/s` |
| `LENT_API_KEY`, `LENT_API_PROVIDER`, `LENT_MONTHLY_PLANS` | optional lent key: empty turns it off; default provider `gemini`, 30 new plans per coach per month |
| `BRANDING_DIR`, `BRANDING_FILE` | optional, see [Branding](#branding) |
| `MODELS_FILE` | empty (the built-in model list) |

Nothing has a default: a missing secret stops the services at start.

## 4. HTTPS (Caddy)

Everything under `/api/` goes to the gateway, the rest to the web app, on one
origin (the session cookie and the live plan progress need that).
`/etc/caddy/Caddyfile`, or a file it imports:

```caddyfile
coach.example-box.com {
	encode zstd gzip
	header {
		Strict-Transport-Security "max-age=31536000"
		X-Content-Type-Options "nosniff"
		Referrer-Policy "strict-origin-when-cross-origin"
		-Server
	}
	handle /api/* {
		reverse_proxy 127.0.0.1:8242 {
			flush_interval -1
		}
	}
	handle {
		reverse_proxy 127.0.0.1:8241
	}
}
```

```bash
sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
```

Another proxy works too if it keeps those two routes, does not buffer the
`/api/` responses (plan progress is a server-sent event stream), and sets
`X-Forwarded-For` (the sign-in limit counts per address).

## 5. Start

```bash
cd /opt/coachbuddy
sudo -u cbdeploy bin/deploy.sh deploy prod <SHA>
sudo -u cbdeploy bin/deploy.sh status prod
```

The first start pulls the images and takes a few minutes. The
gateway creates the database tables itself. Then open `https://<your domain>`.

## 6. The first coach

Sign-up is by invite code only. Make one (valid 7 days, single use):

```bash
docker exec coachbuddy-prod-gateway-go-1 /app/gateway invite create -note "head coach"
```

Open `https://<your domain>/login?invite=<code>`, create the account, and add
an AI key on the welcome screen (or skip it when the box lends one). Repeat
for each coach; `invite list` and `invite revoke <code>` manage the codes.

## Branding

The app can carry the box's name, colours, logo and icon: put `branding.json`
and its images in `/opt/coachbuddy/branding`, set
`BRANDING_FILE=/config/branding/branding.json` in `.env`, and deploy again.
Fields and a complete example: [config/branding/README.md](../config/branding/README.md).

## Updating and rolling back

```bash
cd /opt/coachbuddy
sudo -u cbdeploy bin/deploy.sh deploy prod <newer SHA>
```

A release that does not become healthy within 4 minutes is replaced by the
previous one again, and the command fails with the reason. Rolling back is a
deploy of an earlier SHA. The last three releases are kept. Install a new
`deploy.sh` (step 2) when a release changes it.

## Backups

```bash
echo '17 3 * * * /opt/coachbuddy/bin/deploy.sh backup prod >>/opt/coachbuddy/prod/backup.log 2>&1' \
  | sudo crontab -u cbdeploy -
cd /opt/coachbuddy && sudo -u cbdeploy bin/deploy.sh backup prod     # the first one now
```

Each night both databases are dumped to `/opt/coachbuddy/prod/backups/`; the
newest 14 are kept, and `status` shows the last one. Copy them off the server
too, for example to Google Drive (built in, see
[deploy/README.md, "Off the server"](../deploy/README.md#off-the-server-google-drive-d7)).
Restoring: [deploy/README.md, "Restore"](../deploy/README.md#restore).
Try a restore once before relying on them.

## Privacy

Coach Buddy stores and sends information about your athletes. Tell your
coaches these rules before they start.

- **Injury comments are health information.** What a coach writes in the
  comment ("Dana's left shoulder is sore", "two athletes over 60") is sent to
  the AI provider of the key in use (Google, OpenAI or Anthropic) to build the
  plan, and stored with the plan.
- **Describe injuries without names**: "one athlete with a sore left
  shoulder", not "Dana's shoulder". The plan does not need to know who it is;
  the coach does. The app does not check comments for names yet.
- **The screenshot** of the WOD is sent to the provider and stored too. Crop
  out whiteboard names and faces.
- **Shared links**: the athlete view (the default) never contains the
  comment, the injuries or the coach's notes: only the WOD, the tiers and the
  timeline. A link made with "include coach notes" adds the warm-up, who needs
  attention today, and each injury with the comment's words about it; share
  those links only with other coaches.
- **Where it is kept**: the server's databases, its backups, and wherever the
  backups are copied (for example your Google Drive). Deleting a plan in the
  app deletes it, its screenshot and all its versions from the databases; backups age out
  after 14 days on the server (30 on Drive).
- **AI keys** are encrypted on the server and never shown in full again.
- **The provider's own terms** decide what it keeps and whether it trains on
  the requests; for health information, prefer a paid API account whose terms
  exclude training and limit retention.

Each box is responsible for telling its athletes and following its local
rules on health data.
