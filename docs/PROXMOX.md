# Running CITtok on Proxmox VE

This guide puts CITtok in a small **unprivileged Debian LXC container** on a Proxmox VE host.
A container shares the host's kernel, so it costs far less memory and CPU than a full VM, which
matters on a modest server. CITtok itself is one Go binary with SQLite and uses about 15 MB of
RAM when idle; the only heavy work is ffmpeg converting uploads to 720p, one video at a time.

Written for Proxmox VE 8 and 9. Every step can be done in the web UI; the shell commands are
given because they are exact and easy to copy. Run the `pct`/`pveam` commands in the
**Proxmox host shell** (node → Shell), and everything else **inside the container**
(`pct enter <CTID>`, or the container's Console).

> **Quicker option:** [DOCKER.md](DOCKER.md#proxmox-in-one-command) has a single command for the
> Proxmox host shell that creates the container, installs Docker and starts the all-in-one CITtok
> image (with HTTPS and nightly backups). This page is the manual, Docker-free route.

> CITtok has no user accounts. Keep it on the school network and never port-forward it to the
> internet.

## What you need

**On the Proxmox host**

- Proxmox VE 8 or 9, with a storage for the container's disks (`pvesm status` lists them) and a
  network bridge (usually `vmbr0`)
- Internet access for the container while you install (Debian packages and GitHub); CITtok
  itself never needs the internet once it is running

**Inside the container (Debian 13 or 12)**

| Package | What it's for | Needed? |
| --- | --- | --- |
| `ffmpeg` | Converts uploads to 720p MP4 and makes thumbnails. Includes `ffprobe` and the H.264 encoder (`libx264`) | Yes. Without it uploads are kept as they are and only MP4/WebM files play |
| `ca-certificates`, `curl` | Downloading the config and service files in steps 5 and 6 | Yes, for the install |
| `systemd` | Runs CITtok and the nightly backup | Already in the Debian template |
| `unattended-upgrades` | Installs Debian security updates by itself | Recommended |
| `caddy` | HTTPS, for camera recording and installing the app (step 7) | Optional |
| `python3`, `python3-venv` + `nudenet` (pip) | Automatic screening ([SCREENING.md](SCREENING.md)) | Optional |

All the required ones in one go:

```sh
apt install -y ffmpeg ca-certificates curl unattended-upgrades
```

**To build the CITtok binary** (step 4; on another computer or in the container, only while
building): [Go](https://go.dev/dl/) 1.26 or newer (the version in `go.mod`), `git` and `make`.
The finished binary has no dependencies of its own.

**Not needed:** a database server (SQLite is built into CITtok), a separate web server, Node.js,
PHP, Python (unless you use screening) or Docker.

## Contents

0. [What you need](#what-you-need)
1. [Plan the container](#1-plan-the-container)
2. [Create the container](#2-create-the-container)
3. [Prepare Debian and install ffmpeg](#3-prepare-debian-and-install-ffmpeg)
4. [Get the CITtok binary](#4-get-the-cittok-binary)
5. [Install CITtok and its config](#5-install-cittok-and-its-config)
6. [Run it with systemd](#6-run-it-with-systemd)
7. [Give it a friendly address](#7-give-it-a-friendly-address)
8. [Backups](#8-backups)
9. [Updating](#9-updating)
10. [Troubleshooting](#10-troubleshooting)

## 1. Plan the container

| Setting | Recommended | Why |
| --- | --- | --- |
| Type | Unprivileged LXC | Lightest option; root in the container is not root on the host |
| Template | Debian 13 (or 12) standard | Small, and ffmpeg is in its package archive |
| CPU cores | 2 | ffmpeg uses every core it can see; this caps it so other guests stay responsive |
| Memory | 1024 MB, 512 MB swap | Idle use is tiny; a 720p conversion needs a few hundred MB |
| Root disk | 8 GB | OS, ffmpeg and the binary |
| Video disk | Separate mount point at `/var/lib/cittok`, sized for your videos | Grow it later without touching the OS disk; easy to back up |
| Network | Static IP (or a DHCP reservation) | Students need an address that does not change |

**Sizing the video disk:** converted videos are H.264 720p at roughly 3 to 8 MB per minute.
The original upload is deleted once conversion finishes, but it needs room while it waits, and
CITtok refuses uploads when free space drops below `min_free_disk_mb` (1 GB by default).
50 to 100 GB holds thousands of short clips; you can grow the volume later (step 10).

Pick a free container ID; this guide uses **`120`**. Replace it everywhere if yours differs.

## 2. Create the container

### 2a. Download the Debian template

```sh
pveam update
pveam available --section system | grep debian
# Pick the newest debian-13-standard (or debian-12-standard) and download it to "local":
pveam download local debian-13-standard_13.1-2_amd64.tar.zst   # use the exact name listed
```

### 2b. Create it

Find your storage names with `pvesm status`. This example uses `local-lvm` for both disks and
the usual `vmbr0` bridge; change the IP address, gateway and template name to match yours.

```sh
pct create 120 local:vztmpl/debian-13-standard_13.1-2_amd64.tar.zst \
  --hostname cittok \
  --unprivileged 1 \
  --features nesting=1 \
  --cores 2 --memory 1024 --swap 512 \
  --rootfs local-lvm:8 \
  --mp0 local-lvm:100,mp=/var/lib/cittok,backup=1 \
  --net0 name=eth0,bridge=vmbr0,ip=192.168.1.50/24,gw=192.168.1.1 \
  --nameserver 192.168.1.1 \
  --onboot 1 \
  --password
```

What the less obvious options do:

- `--features nesting=1` lets systemd's sandboxing options (used by the CITtok service) work
  inside an unprivileged container. The web UI turns it on by default; `pct create` does not.
- `--mp0 local-lvm:100,...` makes a separate 100 GB volume for videos and the database, mounted
  at `/var/lib/cittok`. `backup=1` makes sure Proxmox backups include it.
- `--onboot 1` starts the container when the Proxmox host boots.
- Use `ip=dhcp` instead if you'd rather reserve an address on your DHCP server.

**In the web UI** this is *Create CT*: tick *Unprivileged container*, pick the template, set the
disk, CPU, memory and network as above, then before starting it go to
*Resources → Add → Mount Point*, set the path to `/var/lib/cittok` and leave *Backup* ticked.

Optional, if the host is shared with other guests: give CITtok a lower CPU priority so a long
conversion never slows anything else down.

```sh
pct set 120 --cpuunits 50     # default is 100; lower = yields to other guests under load
```

Start it and open a shell:

```sh
pct start 120
pct enter 120
```

## 3. Prepare Debian and install ffmpeg

Inside the container:

```sh
apt update && apt full-upgrade -y
apt install -y ffmpeg ca-certificates curl unattended-upgrades
timedatectl set-timezone America/New_York     # your timezone; see `timedatectl list-timezones`
```

`unattended-upgrades` installs Debian security updates automatically.

Check ffmpeg works and has the H.264 encoder CITtok needs:

```sh
ffmpeg -hide_banner -encoders | grep libx264
```

## 4. Get the CITtok binary

There are no published releases yet, so build the binary. It is a static Linux binary with no
dependencies, so it can be built anywhere and copied in.

**Option A: build on another computer (keeps the container small).**
On any machine with [Go](https://go.dev/dl/) (version in `go.mod` or newer), `git` and `make`:

```sh
git clone https://github.com/CITDrum/CITtok.git
cd CITtok
make release            # writes dist/cittok-linux-amd64 (and arm64)
```

Copy `dist/cittok-linux-amd64` to the Proxmox host (for example with `scp`), then push it into
the container from the host shell:

```sh
pct push 120 cittok-linux-amd64 /usr/local/bin/cittok --perms 0755
```

**Option B: build inside the container.** Debian's own Go package is too old for CITtok, so use
the official tarball from <https://go.dev/dl/>:

```sh
apt install -y git make
cd /tmp
wget https://go.dev/dl/go1.26.0.linux-amd64.tar.gz     # use the current version from go.dev/dl
rm -rf /usr/local/go && tar -C /usr/local -xzf go1.26.0.linux-amd64.tar.gz
export PATH=$PATH:/usr/local/go/bin

git clone https://github.com/CITDrum/CITtok.git /opt/cittok-src
cd /opt/cittok-src
make build
install -m 755 bin/cittok /usr/local/bin/cittok
```

Either way, check it:

```sh
cittok version
```

## 5. Install CITtok and its config

Still inside the container. First check that the video volume from step 2 is mounted:

```sh
findmnt /var/lib/cittok
```

It should print one line ending in your storage (for example `/dev/mapper/...` or a ZFS
`subvol-...`). If it prints nothing, the mount point wasn't added: on the host, stop the
container and add it (`pct stop 120 && pct set 120 --mp0 local-lvm:100,mp=/var/lib/cittok,backup=1 && pct start 120`),
or carry on without it and the videos are kept on the 8 GB root disk, which fills up fast.

```sh
# A system user that owns the data and runs the service (safe to run again)
id cittok >/dev/null 2>&1 || useradd --system --home /var/lib/cittok --shell /usr/sbin/nologin cittok
mkdir -p /var/lib/cittok
chown cittok:cittok /var/lib/cittok
chmod 750 /var/lib/cittok

# Config file
mkdir -p /etc/cittok
curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/cittok.toml \
  -o /etc/cittok/cittok.toml          # or copy deploy/cittok.toml from your checkout
```

Edit `/etc/cittok/cittok.toml` (`nano /etc/cittok/cittok.toml`). Every setting is optional; the
ones you are most likely to change:

| Setting | Default | Notes |
| --- | --- | --- |
| `listen` | `":8080"` | Use `":80"` to drop the port from the address (see step 7) |
| `data_dir` | `"/var/lib/cittok"` | Leave as is: this is the mount point from step 2 |
| `site_name` | `"CITtok"` | Shown in the header and page titles |
| `require_approval` | `false` | Videos publish as soon as they are converted. Set `true` to hold every video for the admin |
| `report_threshold` | `3` | A published video is hidden once this many devices report it |
| `uploads_per_hour` | `5` | Upload limit per device |
| `blocked_words` | `[]` | Extra words to block in titles, captions and nicknames (a built-in list is always on) |
| `min_free_disk_mb` | `1024` | Uploads stop when free space drops below this |
| `warn_free_disk_mb` | `10240` | The admin pages warn when free space drops below this |
| `backup_dir` | `""` | Where `cittok backup` writes; empty means `/var/lib/cittok/backups`. See step 8 |
| `backup_keep` | `7` | How many backup files to keep |
| `secure_cookies` | `false` | Set `true` only if you put HTTPS in front |

Create the database and set the admin passcode (run as the `cittok` user so it owns the files):

```sh
runuser -u cittok -- cittok init
```

To change the passcode later: `runuser -u cittok -- cittok passcode` (this signs out every
admin session).

## 6. Run it with systemd

The repository's unit file runs CITtok as the `cittok` user with a sandbox that only allows
writes to `/var/lib/cittok`, and a lower CPU priority for conversions.

```sh
curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/cittok.service \
  -o /etc/systemd/system/cittok.service   # or copy deploy/cittok.service
systemctl daemon-reload
systemctl enable --now cittok
systemctl status cittok
```

Open `http://192.168.1.50:8080` (your container's IP) from a classroom computer. The admin
pages are at `/admin`.

Logs:

```sh
journalctl -u cittok -f          # follow live
journalctl -u cittok --since today
```

## 7. Give it a friendly address

**Drop the `:8080`.** To serve on port 80, set `listen = ":80"` in the config and let the
service bind a low port without running as root:

```sh
mkdir -p /etc/systemd/system/cittok.service.d
cat > /etc/systemd/system/cittok.service.d/port80.conf <<'EOF'
[Service]
AmbientCapabilities=CAP_NET_BIND_SERVICE
EOF
systemctl daemon-reload && systemctl restart cittok
```

**A name instead of an IP.** Ask whoever runs the school's DNS for a record such as
`cittok.<school domain>` pointing at the container's IP. Without that, a bookmark or a QR code
on the classroom wall works fine.

**Restrict who can reach it (optional).** Proxmox's firewall can limit the container to the
classroom subnet. On the container: *Firewall → Add*, direction *in*, action *ACCEPT*,
source `192.168.1.0/24`, protocol `tcp`, dest. port `8080` (or `80`); then *Firewall → Options*
→ *Firewall: Yes* and *Input Policy: DROP*. The firewall must also be enabled at
*Datacenter → Firewall → Options*. Add a rule for SSH or ping if you use them.

**HTTPS (optional).** Not needed on a closed classroom network. If you want it, put
[Caddy](https://caddyserver.com/) in front (see `deploy/Caddyfile`), then set
`secure_cookies = true`.

## 8. Backups

Everything CITtok stores (the SQLite database, converted videos and thumbnails) lives in
`/var/lib/cittok`, which is the mount point volume. The config is `/etc/cittok/cittok.toml`.
There are two good ways to back it up. Pick one as your main backup; using both is fine as long
as CITtok's own backups don't end up inside the Proxmox backup (see the note in 8b).

### 8a. Proxmox backups of the whole container

Restores the whole container in one step, OS and config included.
*Datacenter → Backup → Add*

- Selection: container `120`
- Storage: a backup target that is **not** the same disk (a NAS share, USB disk, or Proxmox
  Backup Server)
- Schedule: e.g. daily at 02:00
- Mode: **Snapshot** (needs LVM-thin, ZFS or Ceph storage; otherwise use *Stop*, which stops the
  container for a few seconds to minutes during the backup)
- Retention: e.g. keep 7 daily and 4 weekly

Proxmox Backup Server deduplicates, so nightly backups of a mostly unchanged video folder cost
little space. Plain `vzdump` files to a NAS copy everything every time; with many videos, back
up less often or keep fewer copies.

One-off backup from the host shell:

```sh
vzdump 120 --mode snapshot --storage <backup-storage> --compress zstd
```

Restore: *Backups* tab of the storage → select the file → *Restore*, or
`pct restore 120 <backup-file> --storage local-lvm`.

### 8b. CITtok's own backups

`cittok backup` writes one `.tar` file with a consistent copy of the database plus every video
and thumbnail, while CITtok keeps running. The admin **System** page has a *Back up now* button
and lists backups with a Download link. Backups go to `backup_dir` and only the newest
`backup_keep` (7) are kept.

By default `backup_dir` is `/var/lib/cittok/backups`, on the same volume as the videos, so it
won't survive that disk failing, and a Proxmox backup of the container would copy every video
twice. Give backups their own mount point instead, on a different disk, and leave it out of
Proxmox backups (`backup=0`). On the host:

```sh
pct set 120 --mp1 <other-storage>:200,mp=/mnt/backup,backup=0   # a storage on another disk
```

Or bind-mount a folder that already exists on the host, such as a mounted NAS share:
`pct set 120 --mp1 /mnt/pve/nas/cittok,mp=/mnt/backup,backup=0`. In an unprivileged container,
that host folder must be owned by the mapped user (`chown 100000:100000` on the host makes it
root in the container, then `chown` it to `cittok` inside).

Inside the container:

```sh
mkdir -p /mnt/backup/cittok && chown cittok:cittok /mnt/backup/cittok
nano /etc/cittok/cittok.toml        # set: backup_dir = "/mnt/backup/cittok"

# The services may only write where they're told to; allow the backup folder.
for u in cittok cittok-backup; do
  mkdir -p /etc/systemd/system/$u.service.d
  printf '[Service]\nReadWritePaths=/mnt/backup/cittok\n' > /etc/systemd/system/$u.service.d/backup-dir.conf
done

# Nightly backup at about 02:30
curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/cittok-backup.service \
  -o /etc/systemd/system/cittok-backup.service
curl -fsSL https://raw.githubusercontent.com/CITDrum/CITtok/main/deploy/cittok-backup.timer \
  -o /etc/systemd/system/cittok-backup.timer
systemctl daemon-reload
systemctl restart cittok
systemctl enable --now cittok-backup.timer
systemctl list-timers cittok-backup.timer       # shows the next run
```

Back up by hand: `runuser -u cittok -- cittok backup` (add `-db-only` for just the database,
a few MB).

Restore:

```sh
systemctl stop cittok
runuser -u cittok -- cittok restore -force /mnt/backup/cittok/cittok-backup-20261215-023000.tar
systemctl start cittok
```

Without `-force` it refuses to replace an existing database; with it, the old database is kept
beside it. To move CITtok to a new container, install it there (steps 2 to 6, skipping
`cittok init`), restore the backup, then start the service.

### Snapshots before changes

Before an update, take a quick snapshot you can roll back to (LVM-thin and ZFS only):

```sh
pct snapshot 120 before-update
pct rollback 120 before-update      # if something goes wrong
pct delsnapshot 120 before-update   # once you are happy
```

## 9. Updating

**CITtok.** Database changes are applied automatically when the new version starts.

```sh
# On the host: snapshot first (or, inside the container: runuser -u cittok -- cittok backup -db-only)
pct snapshot 120 before-update

# Build the new binary (step 4, Option A or B), then:
pct push 120 cittok-linux-amd64 /usr/local/bin/cittok.new --perms 0755   # Option A, on the host
pct enter 120
mv /usr/local/bin/cittok.new /usr/local/bin/cittok
systemctl restart cittok
cittok version
journalctl -u cittok -n 20
```

With Option B, run `git pull && make build && install -m 755 bin/cittok /usr/local/bin/cittok`
in `/opt/cittok-src`, then restart. Compare `deploy/cittok.toml` and the `deploy/*.service` files in
the new version with your copies, in case new settings were added.

A video that was converting during the restart is picked up again when CITtok starts. The admin
System page shows the running version.

**Debian.** `unattended-upgrades` covers security updates. Run `apt update && apt full-upgrade`
now and then, and keep the Proxmox host itself updated.

## 10. Troubleshooting

| Problem | Fix |
| --- | --- |
| `cittok.service` fails with `status=226/NAMESPACE` | Nesting is off. On the host: `pct set 120 --features nesting=1`, then `pct reboot 120` |
| Uploads stay "processing" | `journalctl -u cittok` for ffmpeg errors; check `ffmpeg -version` works in the container |
| Uploads refused, or a low-disk warning on the admin pages | Grow the video volume on the host: `pct resize 120 mp0 +50G` (works while running) |
| Conversions slow down other guests | Lower `--cpuunits` (step 2) or `--cores`; CITtok converts one video at a time |
| Conversions are very slow | Give the container more cores: `pct set 120 --cores 4` |
| Can't reach the site | `systemctl status cittok`; `ss -ltnp | grep cittok` to see the port; check the Proxmox firewall rules |
| Forgot the admin passcode | `runuser -u cittok -- cittok passcode` |
| Permission denied in `/var/lib/cittok` | `chown -R cittok:cittok /var/lib/cittok` |
| Backup fails with "read-only file system" | The backup folder is missing from `ReadWritePaths` (step 8b) |
