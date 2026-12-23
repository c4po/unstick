# Running the Unstick hub on a server

One small Linux server, four containers, deliberately **one instance**: the hub keeps its state in a single SQLite file
and holds long-poll requests in memory, so it must not be scaled out.

```
 internet ──443──▶ Caddy (TLS, Let's Encrypt) ──▶ hub (Node, SQLite on a volume)
                                                    ▲
                                  Litestream ───────┘ streams every change to an S3-compatible bucket
```

| File | Purpose |
| --- | --- |
| `compose.yml` | The stack: `restore` (one-shot, pulls the database back from the bucket on an empty volume), `hub`, `litestream`, `caddy`. |
| `Caddyfile`, `litestream.yml` | Reverse proxy and backup configuration. No secrets in either. |
| `hub.env.example`, `backup.env.example`, `env.example` | Templates for the three secret files that live **only on the server**. |
| `bootstrap-server.sh` | One-time server setup (Docker, firewall, updates, the `deploy` user). |
| `deploy.sh` | Installed as `/usr/local/sbin/unstick-deploy`. The only thing the CI key may run. |
| `test/` | Tests for `deploy.sh` (fake Docker) and a real backup → restore round trip. Both run in CI. |

## What you need

- A server with a public IPv4 address, 1 vCPU / 1 GB RAM is plenty. Ubuntu 24.04 (or 22.04 / Debian 12), x86-64 (the CI builds
  `linux/amd64` images; for an ARM server change the runner or add a multi-arch build).
- A DNS name pointing at it (`unstick.bonesoul.com` in the examples). Ports 80 and 443 must be reachable: Caddy gets and renews the
  certificate by itself.
- An S3-compatible bucket for backups (Cloudflare R2, Backblaze B2, AWS S3, …) with a key that can only touch that bucket.
- The APNs `.p8` key, key id and team id. The key must be allowed for **Production** (TestFlight and App Store builds receive
  production device tokens); Sandbox as well if you also install Xcode builds against this hub.

## First-time setup

1. **Create the CI deploy key** on your own computer (no passphrase, used only by GitHub Actions):
   `ssh-keygen -t ed25519 -N '' -C unstick-ci -f unstick-ci`. Keep the private half for step 6.
2. **Bootstrap the server** (as root, from a checkout of this repository or after copying `deploy.sh` and `bootstrap-server.sh` over):
   `sudo ./deploy/bootstrap-server.sh --deploy-key "$(cat unstick-ci.pub)"`.
3. **Create the three secret files** in `/opt/unstick/`, owned by `deploy`, mode 600, from the `*.example` files here
   (`hub.env`, `backup.env`, `.env`). The hub refuses to start with a half-filled APNs section, which is intended.
   **Decide who may sign up** before the first start: set `HUB_REGISTER_TOKEN` (invite-only) or `HUB_REGISTRATION=closed`.
   An empty token with `open` lets anyone on the internet create accounts.
4. **DNS**: an `A` record for `HUB_DOMAIN` pointing at the server.
5. **GitHub → Settings → Environments → `production`**: add yourself as a required reviewer and limit deployment branches to `main`.
6. **Secrets and variables** (see `docs/DEPLOY.md` for the full table):
   environment secrets `DEPLOY_SSH_KEY` (private key from step 1) and `DEPLOY_KNOWN_HOSTS`
   (`ssh-keyscan -t ed25519 <server>`; compare the fingerprint with the one your provider shows before you save it);
   repository variables `DEPLOY_HOST`, `DEPLOY_DOMAIN`, and finally `DEPLOY_ENABLED=true`.
7. **Make the image pullable**: the first CI run on `main` pushes `ghcr.io/<owner>/unstick/hub`. In GitHub → your profile →
   Packages → unstick/hub → Package settings, set the visibility to Public (the code is public anyway), so the server can pull
   without credentials.
8. **Run the "Deploy hub" workflow**, approve it, and check `https://<your domain>/healthz`.

## Day to day

| Task | How |
| --- | --- |
| Ship a change | Merge a pull request into `main`. CI must be green; "Deploy hub" builds `sha-<commit>` and, after your approval, deploys it. |
| Roll back | Actions → Deploy hub → Run workflow → tag of the build you want (`sha-…`). Or on the server: `sudo -u deploy /usr/local/sbin/unstick-deploy deploy sha-…`. |
| A deploy failed | The script puts the previous version and config back by itself and says so in the log. |
| Logs | `cd /opt/unstick && docker compose logs -f hub` (Caddy: `logs caddy`). 45-second `GET /v1/asks/…` lines are long-polls, not slowness. |
| Status | `docker compose ps`; `curl https://<domain>/healthz` |
| Change a secret | Edit the file in `/opt/unstick`, then `docker compose up -d` (compose recreates only what changed). |
| Rotate the APNs key | New key in the Apple developer portal → update `APNS_KEY_P8` / `APNS_KEY_ID` → `docker compose up -d hub` → revoke the old key. |
| Rotate the CI deploy key | New key pair → re-run `bootstrap-server.sh --deploy-key …` (it replaces the authorised key) → update the `DEPLOY_SSH_KEY` secret. |

### Database schema and rollbacks

New versions may migrate the database on start (additive, one-way). A hub **refuses to start on a database whose schema is newer
than it knows**. So rolling back across a migration needs the database restored from before it (below), not just an older image.
Migrations are additive and rare; the deploy log tells you when this is the case.

## Disaster recovery

The `restore` service runs on every `docker compose up`: with an existing database it does nothing; on an empty volume (a new
server) it pulls the latest copy from the bucket before the hub starts. So **moving to a new server** is: bootstrap it, put the three
secret files there, point DNS at it, run "Deploy hub". If the bucket credentials are wrong the hub does not start. That is on
purpose: starting empty next to a good backup would be worse.

To go back to an earlier point in time on a running server:

```sh
cd /opt/unstick
docker compose stop caddy litestream hub
docker compose run --rm --entrypoint sh restore -c 'mkdir -p /data/old && mv /data/hub.db* /data/old/'
docker compose run --rm restore restore -config /etc/litestream.yml -timestamp 2026-12-23T10:00:00Z /data/hub.db
docker compose up -d
```

Practice this once on a throw-away server before you need it. CI runs the same sequence against a local replica on every change
(`test/backup-roundtrip.sh`), but only a drill with your real bucket proves your credentials and retention.

## Security notes

- The CI key can run **only** `unstick-deploy deploy <tag> [files]`; sshd enforces this (forced command, no shell, no forwarding).
  Still, that command installs a `compose.yml`, so whoever holds the key can run arbitrary containers on this server. That is why the
  secret lives in a protected GitHub environment (approval required, `main` only) and why the host key is pinned.
- The `deploy` user is in the `docker` group, which is root-equivalent on this machine. Nothing else runs here.
- Secrets exist only in `/opt/unstick/*.env` and in GitHub environment secrets. They are never in the repository, the image, or logs.
- Published ports are 80 and 443 only. The hub listens on the private Docker network.
- The hub container is read-only, drops all Linux capabilities and cannot gain new ones. Logs rotate (5 × 10 MB per container).
