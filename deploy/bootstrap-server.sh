#!/usr/bin/env bash
# One-time setup of a fresh Ubuntu 22.04 / 24.04 (or Debian 12) server for the Unstick hub. Run as root; safe to run again.
#
#   sudo ./deploy/bootstrap-server.sh --deploy-key 'ssh-ed25519 AAAA... unstick-ci'
#
# What it does:
#   - installs Docker Engine + the compose plugin from Docker's own apt repository
#   - turns on automatic security updates and a firewall that lets in only SSH (22), HTTP (80) and HTTPS (443)
#   - creates the "deploy" user and /opt/unstick (where the config and the secret env files live)
#   - installs deploy.sh as /usr/local/sbin/unstick-deploy (root-owned) and authorises the CI key to run ONLY that
# What it does not do: create the secret files (hub.env, backup.env, .env: see deploy/README.md), touch DNS, or change how
# you log in over SSH. Read it before you run it; it is short on purpose.
set -euo pipefail

deploy_key=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --deploy-key) deploy_key="${2:?--deploy-key needs the public key text}"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[ "$(id -u)" = 0 ] || { echo "run as root (sudo)" >&2; exit 1; }
[ -n "$deploy_key" ] || { echo "usage: $0 --deploy-key '<ssh public key for CI>'" >&2; exit 2; }
case "$deploy_key" in
  ssh-ed25519\ * | ssh-rsa\ * | ecdsa-sha2-*) ;;
  *) echo "--deploy-key must be a public key line (ssh-ed25519 AAAA...)" >&2; exit 2 ;;
esac
case "$deploy_key" in *$'\n'* | *\"*) echo "--deploy-key must be a single plain line" >&2; exit 2 ;; esac

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
[ -f "$here/deploy.sh" ] || { echo "deploy.sh must sit next to this script" >&2; exit 1; }

# shellcheck source=/dev/null
. /etc/os-release
case "$ID" in ubuntu | debian) ;; *) echo "this script supports Ubuntu and Debian ($ID found)" >&2; exit 1 ;; esac
export DEBIAN_FRONTEND=noninteractive

echo "== packages"
apt-get update -qq
apt-get install -y -qq ca-certificates curl gnupg ufw unattended-upgrades >/dev/null

echo "== Docker Engine"
if ! command -v docker >/dev/null 2>&1; then
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL "https://download.docker.com/linux/$ID/gpg" -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$ID $VERSION_CODENAME stable" \
    > /etc/apt/sources.list.d/docker.list
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin >/dev/null
fi
systemctl enable --now docker >/dev/null 2>&1 || true

echo "== automatic security updates"
cat > /etc/apt/apt.conf.d/20auto-upgrades <<'APT'
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
APT

echo "== firewall (published container ports bypass ufw by design: only 80/443 are published)"
ufw allow 22/tcp >/dev/null
for port in $(sshd -T 2>/dev/null | awk '$1 == "port" { print $2 }'); do ufw allow "$port/tcp" >/dev/null; done # never lock out a non-standard SSH port
ufw allow 80/tcp >/dev/null
ufw allow 443/tcp >/dev/null
ufw allow 443/udp >/dev/null
ufw --force enable >/dev/null

echo "== deploy user and /opt/unstick"
id deploy >/dev/null 2>&1 || useradd --create-home --shell /bin/bash deploy
usermod -aG docker deploy
install -d -o deploy -g deploy -m 0750 /opt/unstick
install -m 0755 -o root -g root "$here/deploy.sh" /usr/local/sbin/unstick-deploy

echo "== authorise the CI key for the deploy command only"
install -d -o deploy -g deploy -m 0700 /home/deploy/.ssh
printf '%s\n' "command=\"/usr/local/sbin/unstick-deploy\",no-port-forwarding,no-agent-forwarding,no-X11-forwarding,no-pty $deploy_key" \
  > /home/deploy/.ssh/authorized_keys
chown deploy:deploy /home/deploy/.ssh/authorized_keys
chmod 600 /home/deploy/.ssh/authorized_keys

cat <<'NEXT'

Server is ready for the hub. Still to do by hand (details in deploy/README.md):
  1. Create /opt/unstick/hub.env, /opt/unstick/backup.env and /opt/unstick/.env from the deploy/*.example files, owned by
     the deploy user with mode 600 (they hold the APNs key and the backup bucket credentials):
       sudo install -m 600 -o deploy -g deploy /dev/null /opt/unstick/hub.env     # then edit it
     Nothing else is needed on the server.
  2. Point the DNS name in .env (HUB_DOMAIN) at this server's public IP address; Caddy gets the certificate by itself.
  3. In GitHub, add the DEPLOY_* secrets and variables and set DEPLOY_ENABLED=true, then run the "Deploy hub" workflow.
NEXT
