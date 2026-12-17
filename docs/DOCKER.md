# CITtok all-in-one Docker setup

One container with everything CITtok needs:

- **CITtok** itself
- **ffmpeg**, which converts uploads to 720p MP4
- **Caddy**, which serves HTTPS with its own certificate (camera recording and installing the
  app on phones need HTTPS) and hands each student's real address to CITtok
- **Nightly backups** at a time you choose, into their own folder
- An admin passcode made for you on the first start

Optionally, a `:screening` image adds the NudeNet model for [automatic screening](SCREENING.md).

There are two ways to run it:

1. [Proxmox in one command](#proxmox-in-one-command): makes a container on your Proxmox server,
   installs Docker and starts CITtok.
2. [Any machine with Docker](#any-machine-with-docker): Docker Compose on a Linux PC, a VM, or a
   container you already have.

> CITtok has no user accounts. Keep it on the school network and never port-forward it to the
> internet.

## What you need

**Proxmox in one command**

- Proxmox VE 8 or 9, kept up to date: Docker 29 inside a container needs `lxc-pve` 6.0.0-2 or
  newer (November 2025). Check with `pveversion -v | grep lxc-pve`; update with
  `apt update && apt full-upgrade` on the host
- A storage for the disks (`local-lvm` by default; `pvesm status` lists yours) with room for
  8 GB plus your video volume (100 GB by default), and a network bridge (`vmbr0`)
- A free IP address on the classroom network (or DHCP, with the address reserved)
- Internet access while installing, to `download.docker.com`, `deb.debian.org`, `ghcr.io`
  and `github.com`. Once running, CITtok needs no internet

The script installs everything else in the container by itself: `ca-certificates`, `curl`,
`git`, `unattended-upgrades`, and Docker (`docker-ce`, `docker-ce-cli`, `containerd.io`,
`docker-compose-plugin`) from Docker's own repository.

**Any machine with Docker**

- Linux on amd64 (x86-64) or arm64. The `:screening` image is amd64 only
- Docker Engine with the Compose plugin 2.24 or newer (`docker compose version`)
- `git` to clone the repository, or just copy `deploy/aio/docker-compose.yml` and
  `.env.example` across
- Ports 80 and 443 free (or change them in `.env`)

**What's inside the image** (nothing to install yourself): CITtok, ffmpeg (with `ffprobe` and
H.264), Caddy 2 for HTTPS, `tini`, `gosu`, `curl`, time zone data, on Debian 13. The
`:screening` image adds Python 3 and NudeNet. CITtok keeps its data in SQLite, so there is no
database server to run.

## Proxmox in one command

In the **Proxmox host shell** (node → *Shell*), as root:

```sh
IP=192.168.1.50/24 GW=192.168.1.1 \
  bash -c "$(curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/proxmox/cittok-lxc.sh)"
```

Change the IP address and gateway to a free address on your network. When it finishes (a few
minutes) it prints the address, the admin passcode and the link to the HTTPS certificate:

```
CITtok:            https://192.168.1.50
Admin:             https://192.168.1.50/admin
HTTPS certificate: http://192.168.1.50/cittok-ca.crt
Admin passcode:    k7Qm2xHdP9tRw4Za
Container:         120
```

What it does:

1. Downloads the newest Debian 13 template (Debian 12 if 13 isn't offered).
2. Creates an **unprivileged** LXC container with `nesting=1,keyctl=1` (what Docker needs), an
   8 GB system disk and a separate 100 GB volume at `/srv/cittok` for videos, the database
   and backups (included in Proxmox backups). It starts with the host.
3. Installs Debian updates, automatic security updates, and Docker from Docker's own repository.
4. Writes `/opt/cittok/docker-compose.yml` and `/opt/cittok/.env`, pulls
   `ghcr.io/citdrum/cittok:latest` (or builds it from GitHub if it can't), and starts it.

Every setting is an environment variable put before `bash`:

| Variable | Default | Meaning |
| --- | --- | --- |
| `CTID` | next free ID | Container ID |
| `IP` | `dhcp` | `192.168.1.50/24` style static address (recommended) or `dhcp` |
| `GW` | none | Gateway, needed with a static `IP` |
| `BRIDGE` | `vmbr0` | Network bridge |
| `VLAN` | none | VLAN tag |
| `STORAGE` | `local-lvm` | Storage for both disks (see `pvesm status`) |
| `TEMPLATE_STORAGE` | `local` | Storage that holds container templates |
| `DISK_GB` | `8` | System disk |
| `VIDEO_GB` | `100` | Video, database and backup volume |
| `CORES` | `2` | CPU cores (ffmpeg uses all it gets) |
| `MEMORY` | `2048` | Memory in MB |
| `CT_HOSTNAME` | `cittok` | Container hostname |
| `HTTPS` | `on` | `off` for plain HTTP only |
| `HTTPS_NAMES` | none | Extra names for the certificate, e.g. `"cittok.myschool.lan"` |
| `TZ_NAME` | the host's | Time zone, e.g. `America/New_York` |
| `IMAGE` | `ghcr.io/citdrum/cittok:latest` | Use `...:screening` for automatic screening |

**Prefer a VM?** Docker is happiest in a VM, and Proxmox recommends VMs for Docker. Make a small
Debian VM (2 cores, 2 GB, a separate disk for `/srv/cittok`), install Docker, then follow
[Any machine with Docker](#any-machine-with-docker). The container route above uses far less
memory and works well on Proxmox VE 8 and 9 as long as the host is up to date (Docker 29 needs
`lxc-pve` 6.0.0-2 or newer from late November 2025; the script warns if the host is older).

Day-to-day commands run inside the container: `pct enter 120`, then `cd /opt/cittok`.

## Any machine with Docker

You need Docker with the Compose plugin (`docker compose version` should work).

```sh
git clone https://github.com/CITDrum/CITtok.git
cd CITtok/deploy/aio
cp .env.example .env
nano .env                    # at least set CITTOK_HTTPS_HOSTS to this machine's IP
docker compose up -d
docker compose logs cittok | grep -A1 "Admin passcode"
```

Only `deploy/aio/docker-compose.yml` and `.env` are needed, so you can copy those two files
anywhere instead of cloning. If `ghcr.io/citdrum/cittok` can't be downloaded (for example
before it is first published), build it from the checkout with `docker compose up -d --build`.

## Settings

Container settings live in `.env` (`/opt/cittok/.env` on Proxmox). After editing, apply them
with `docker compose up -d`.

| Setting | Default | Meaning |
| --- | --- | --- |
| `CITTOK_HTTPS_HOSTS` | empty | IP addresses and names students use, separated by spaces. Turns on HTTPS. Empty = plain HTTP |
| `CITTOK_HTTPS_PORT` | `443` | HTTPS port on the host; plain HTTP links redirect to it |
| `CITTOK_HTTP_PORT` | `80` | HTTP port on the host (compose file only) |
| `CITTOK_PASSCODE` | random | Admin passcode for the **first** start only |
| `CITTOK_SITE_NAME` | `CITtok` | Name in the header and titles |
| `TZ` | `Etc/UTC` | Time zone for the backup time and logs |
| `CITTOK_BACKUP_TIME` | `02:30` | Nightly backup time (24-hour), or `off` |
| `CITTOK_DATA`, `CITTOK_BACKUPS` | `./data`, `./backups` | Folders on the host (compose file only) |
| `CITTOK_CPUS` | `2` | CPU cores the container may use (compose file only) |
| `CITTOK_SCREENING` | `off` | `on` turns on NudeNet screening; needs the `:screening` image |
| `CITTOK_TAG` / `CITTOK_IMAGE` | `latest` | Image tag (compose file) / full image (Proxmox) |

Everything else (report threshold, uploads per hour, blocked words, `require_approval`, disk
warnings, how many backups to keep) is in `cittok.toml` in the data folder
(`/srv/cittok/data/cittok.toml` on Proxmox). It is created with the defaults on the first start.
Restart after editing: `docker compose restart`.

## HTTPS and the certificate

With `CITTOK_HTTPS_HOSTS` set, Caddy makes its own small certificate authority and a certificate
for each listed name and IP. Plain `http://` links redirect to `https://`. Browsers show a
warning until a device trusts that authority, because it isn't one of the public ones.

To remove the warning, install the authority's certificate on classroom devices. Download it
from `http://<server>/cittok-ca.crt` (that link is not redirected):

- **Chromebooks** (managed): Google Admin console → Devices → Networks → Certificates → add
  it and tick *Chromebook* as a certificate authority. Unmanaged: Settings → Privacy and
  security → Security → Manage certificates → Authorities → Import.
- **Windows:** open the file → *Install Certificate* → Local Machine → *Trusted Root
  Certification Authorities*. Or push it with Group Policy / Intune.
- **iPhone/iPad:** open the link in Safari, install the profile, then Settings → General →
  About → Certificate Trust Settings → turn it on.
- **Android:** Settings → Security → Encryption & credentials → Install a certificate → CA
  certificate.

Students can also click through the warning and use the site, but browsers treat such a page as
less trusted: the "install as an app" option won't appear, and some browsers may refuse the
camera, until the certificate is installed.

The authority and certificates are kept in the data folder (`caddy/`), so they survive
restarts and updates and only need installing once. If the server's address changes, update
`CITTOK_HTTPS_HOSTS` and `docker compose up -d`; the authority stays the same.

## Everyday commands

Run these in the folder with `docker-compose.yml` (`/opt/cittok` on Proxmox).

```sh
docker compose ps                         # running? "healthy"?
docker compose logs -f cittok             # follow the logs
docker compose exec cittok cittok passcode   # change the admin passcode
docker compose exec cittok cittok backup     # back up now (or the admin System page)
docker compose restart                    # after editing cittok.toml
```

The `cittok` command inside the container already runs as the right user with the right config.

## Backups and restore

Backups are written nightly into the backups folder (`./backups`, or `/srv/cittok/backups` on
Proxmox), and the newest 7 are kept (`backup_keep` in `cittok.toml`). The admin **System**
page also has *Back up now* and download links. Copy backups somewhere else now and then, or
mount a NAS or second disk at the backups folder.

On Proxmox the whole `/srv/cittok` volume is also included in Proxmox backups of the
container (see [PROXMOX.md, step 8](PROXMOX.md#8-backups)). To keep CITtok's backups on
another disk instead, add a mount point there and point `CITTOK_BACKUPS`/the compose volume at it.

Restore:

```sh
docker compose stop
docker compose run --rm cittok cittok restore -force /backups/cittok-backup-20261215-023000.tar
docker compose up -d
```

The old database is kept beside the restored one as `cittok.db.before-restore-<time>`.

## Updating

```sh
docker compose pull          # or, if you build it yourself: git pull && docker compose build
docker compose up -d
docker image prune -f        # remove the old image
```

Database changes are applied automatically when the new version starts. On Proxmox, take a
snapshot first (`pct snapshot 120 before-update` on the host) so you can roll back.

## Automatic screening

The `:screening` image includes the NudeNet model (about 150 MB more to download, amd64 only). In `.env`:

```sh
CITTOK_TAG=screening                                  # compose file
# CITTOK_IMAGE=ghcr.io/citdrum/cittok:screening       # Proxmox (/opt/cittok/.env)
CITTOK_SCREENING=on
```

then `docker compose up -d`. See [SCREENING.md](SCREENING.md) for what it does and its limits.
Building it yourself: `CITTOK_BUILD_SCREENING=1 docker compose build`.

## Troubleshooting

| Problem | Fix |
| --- | --- |
| Lost the admin passcode | `docker compose exec cittok cittok passcode` |
| "Your connection is not private" | Expected until the certificate is installed (see above) |
| Certificate error when using an address not in `CITTOK_HTTPS_HOSTS` | Add it to `CITTOK_HTTPS_HOSTS`, then `docker compose up -d` |
| Proxmox: Docker fails with `ip_unprivileged_port_start` | Update the Proxmox host (`apt update && apt full-upgrade`) to get the fixed `lxc-pve`, then reboot the container |
| Proxmox: Docker won't start at all in the container | On the host: `pct set 120 --features nesting=1,keyctl=1` then `pct reboot 120` |
| Port 80 or 443 already in use | Set `CITTOK_HTTP_PORT`/`CITTOK_HTTPS_PORT` to free ports in `.env` |
| Uploads stay "processing" | `docker compose logs cittok` for ffmpeg errors |
| Running low on space | Proxmox: `pct resize 120 mp0 +50G` on the host. Elsewhere: move the data folder to a bigger disk |
| Container keeps restarting | `docker compose logs cittok` shows which part stopped and why |
