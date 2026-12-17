#!/usr/bin/env bash
# CITtok on Proxmox VE, in one command: makes an unprivileged Debian LXC
# container, installs Docker in it and starts the CITtok all-in-one image.
#
# Run it in the Proxmox host shell (node -> Shell), as root:
#   bash -c "$(curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/proxmox/cittok-lxc.sh)"
#
# Settings are environment variables, for example:
#   CTID=120 IP=192.168.1.50/24 GW=192.168.1.1 VIDEO_GB=200 bash cittok-lxc.sh
# See docs/DOCKER.md ("Proxmox in one command") for the full list.
set -euo pipefail

CTID="${CTID:-$(pvesh get /cluster/nextid)}"
CT_HOSTNAME="${CT_HOSTNAME:-cittok}"
STORAGE="${STORAGE:-local-lvm}"           # disks for the container
TEMPLATE_STORAGE="${TEMPLATE_STORAGE:-local}"
DISK_GB="${DISK_GB:-8}"                  # OS + Docker image
VIDEO_GB="${VIDEO_GB:-100}"              # videos, database and backups
CORES="${CORES:-2}"
MEMORY="${MEMORY:-2048}"
BRIDGE="${BRIDGE:-vmbr0}"
IP="${IP:-dhcp}"                         # or e.g. 192.168.1.50/24 (recommended)
GW="${GW:-}"
VLAN="${VLAN:-}"
HTTPS="${HTTPS:-on}"                     # off = plain HTTP on port 80
HTTPS_NAMES="${HTTPS_NAMES:-}"           # extra names, e.g. "cittok.myschool.lan"
TZ_NAME="${TZ_NAME:-$(cat /etc/timezone 2>/dev/null || timedatectl show -p Timezone --value 2>/dev/null || echo Etc/UTC)}"
IMAGE="${IMAGE:-ghcr.io/citdrum/cittok:latest}"
REPO="${REPO:-https://github.com/CITDrum/CITtok.git}"

say() { printf '\n\033[1;34m==> %s\033[0m\n' "$*"; }
die() { printf '\033[1;31mError: %s\033[0m\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run this as root in the Proxmox host shell"
command -v pct >/dev/null || die "pct not found: run this on a Proxmox VE host, not inside a guest"
if pct status "$CTID" >/dev/null 2>&1; then die "container $CTID already exists; set CTID to a free ID"; fi

# Docker 29 needs the lxc-pve fix from late November 2025 (6.0.0-2 on PVE 8).
lxcver="$(dpkg-query -W -f '${Version}' lxc-pve 2>/dev/null || echo 0)"
if dpkg --compare-versions "$lxcver" lt 6.0.0-2; then
  echo "Warning: lxc-pve $lxcver is older than 6.0.0-2. Docker may fail to start containers"
  echo "(\"ip_unprivileged_port_start\" error). Update the host first: apt update && apt full-upgrade"
  read -rp "Continue anyway? [y/N] " a; [[ "$a" =~ ^[Yy] ]] || exit 1
fi

say "Finding the newest Debian template"
pveam update >/dev/null || true
TEMPLATE="$(pveam available --section system | awk '{print $2}' | grep -E '^debian-13-standard_.*_amd64' | sort -V | tail -1)"
[ -n "$TEMPLATE" ] || TEMPLATE="$(pveam available --section system | awk '{print $2}' | grep -E '^debian-12-standard_.*_amd64' | sort -V | tail -1)"
[ -n "$TEMPLATE" ] || die "no Debian template found (pveam available --section system)"
if ! pveam list "$TEMPLATE_STORAGE" | grep -q "$TEMPLATE"; then
  pveam download "$TEMPLATE_STORAGE" "$TEMPLATE"
fi

net="name=eth0,bridge=$BRIDGE,ip=$IP"
[ -n "$GW" ] && net="$net,gw=$GW"
[ -n "$VLAN" ] && net="$net,tag=$VLAN"

say "Creating container $CTID ($CT_HOSTNAME)"
pct create "$CTID" "$TEMPLATE_STORAGE:vztmpl/$TEMPLATE" \
  --hostname "$CT_HOSTNAME" \
  --unprivileged 1 \
  --features nesting=1,keyctl=1 \
  --cores "$CORES" --memory "$MEMORY" --swap 512 \
  --rootfs "$STORAGE:$DISK_GB" \
  --mp0 "$STORAGE:$VIDEO_GB,mp=/srv/cittok,backup=1" \
  --net0 "$net" \
  --onboot 1 \
  --ostype debian \
  --description "CITtok classroom video site (Docker all-in-one). Data: /srv/cittok"
pct start "$CTID"

say "Waiting for the network"
for _ in $(seq 1 60); do
  if pct exec "$CTID" -- getent hosts deb.debian.org >/dev/null 2>&1; then break; fi
  sleep 2
done
pct exec "$CTID" -- getent hosts deb.debian.org >/dev/null || die "container $CTID has no network/DNS; check IP, GW and bridge"

CT_IP="$(pct exec "$CTID" -- hostname -I | awk '{print $1}')"
hosts=""
if [ "$HTTPS" = on ]; then hosts="$CT_IP $HTTPS_NAMES"; fi

say "Installing Docker and CITtok inside the container (a few minutes)"
pct exec "$CTID" -- env TZ_NAME="$TZ_NAME" IMAGE="$IMAGE" REPO="$REPO" HOSTS="$hosts" bash -s <<'INNER'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
ln -sf "/usr/share/zoneinfo/$TZ_NAME" /etc/localtime && echo "$TZ_NAME" >/etc/timezone || true
apt-get update -q
apt-get full-upgrade -yq
apt-get install -yq ca-certificates curl git unattended-upgrades

# Docker from Docker's own apt repository.
install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
. /etc/os-release
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian $VERSION_CODENAME stable" \
  >/etc/apt/sources.list.d/docker.list
apt-get update -q
apt-get install -yq docker-ce docker-ce-cli containerd.io docker-compose-plugin
systemctl enable --now docker

mkdir -p /opt/cittok /srv/cittok/data /srv/cittok/backups
cat >/opt/cittok/docker-compose.yml <<EOF
# CITtok all-in-one. Settings: /opt/cittok/.env and /srv/cittok/data/cittok.toml
name: cittok
services:
  cittok:
    image: \${CITTOK_IMAGE:-$IMAGE}
    container_name: cittok
    restart: unless-stopped
    env_file: .env
    ports:
      - "80:8080"
      - "443:8443"
    volumes:
      - /srv/cittok/data:/var/lib/cittok
      - /srv/cittok/backups:/backups
    stop_grace_period: 15s
EOF
if [ ! -f /opt/cittok/.env ]; then
  cat >/opt/cittok/.env <<EOF
# CITtok settings (see docs/DOCKER.md). Apply with: cd /opt/cittok && docker compose up -d
CITTOK_HTTPS_HOSTS=$HOSTS
CITTOK_HTTPS_PORT=443
TZ=$TZ_NAME
CITTOK_BACKUP_TIME=02:30
#CITTOK_SITE_NAME=CITtok
#CITTOK_SCREENING=on      # with CITTOK_IMAGE=ghcr.io/citdrum/cittok:screening
EOF
fi

cd /opt/cittok
if ! docker compose pull; then
  echo "Could not download $IMAGE; building it from source instead."
  rm -rf /opt/cittok/src
  git clone --depth 1 "$REPO" /opt/cittok/src
  docker build -f /opt/cittok/src/deploy/aio/Dockerfile -t "$IMAGE" /opt/cittok/src
fi
docker compose up -d

for _ in $(seq 1 60); do
  [ -f /srv/cittok/data/cittok.db ] && break
  sleep 1
done
INNER

say "Done"
pass="$(pct exec "$CTID" -- cat /srv/cittok/data/admin-passcode.txt 2>/dev/null || true)"
if [ "$HTTPS" = on ]; then
  echo "CITtok:            https://$CT_IP"
  echo "Admin:             https://$CT_IP/admin"
  echo "HTTPS certificate: http://$CT_IP/cittok-ca.crt  (install it on classroom devices to stop the warning)"
else
  echo "CITtok:            http://$CT_IP"
  echo "Admin:             http://$CT_IP/admin"
fi
[ -n "$pass" ] && echo "Admin passcode:    $pass   (also in /srv/cittok/data/admin-passcode.txt in the container)"
echo "Container:         $CTID   (pct enter $CTID; settings in /opt/cittok/.env)"
if [ "$IP" = dhcp ]; then
  echo "Note: the address came from DHCP. Reserve it on your DHCP server so it never changes"
  echo "      (the HTTPS certificate is made for this address)."
fi
