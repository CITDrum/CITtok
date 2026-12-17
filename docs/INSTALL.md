# Installing CITtok

CITtok runs on any 64-bit Linux PC. It needs ffmpeg and one folder for data.
Keep it on the classroom network: there are no user logins, so do not expose it to the internet.

Running a Proxmox VE server? See [PROXMOX.md](PROXMOX.md) for a step-by-step guide using a small LXC container.

## Option 1: binary + systemd

```sh
# 1. Build (or download a release binary) and install it
make build
sudo install -m 755 bin/cittok /usr/local/bin/cittok

# 2. Install ffmpeg and create a service user
sudo apt install ffmpeg
id cittok >/dev/null 2>&1 || sudo useradd --system --home /var/lib/cittok --shell /usr/sbin/nologin cittok
sudo mkdir -p /var/lib/cittok /etc/cittok
sudo chown cittok:cittok /var/lib/cittok
sudo cp deploy/cittok.toml /etc/cittok/cittok.toml

# 3. Create the database and set the admin passcode
sudo -u cittok cittok init

# 4. Start the service
sudo cp deploy/cittok.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now cittok
```

Open `http://<this-pc>:8080`. The admin pages are at `/admin`.

## Option 2: Docker (all-in-one)

One container with CITtok, ffmpeg, HTTPS (Caddy) and nightly backups:

```sh
cd deploy/aio
cp .env.example .env      # set CITTOK_HTTPS_HOSTS to this machine's IP for HTTPS
docker compose up -d
docker compose logs cittok | grep -A1 "Admin passcode"
```

See [DOCKER.md](DOCKER.md) for settings, the certificate, backups and updates, and for a
one-command install on Proxmox VE.

## HTTPS: camera recording and the installable app

Everything works over plain `http://` on the classroom network, with two exceptions that
browsers only allow on `https://` pages (or on `localhost`):

- **Recording with the camera** on the upload page. Without HTTPS, phones and tablets still get a
  **Record with camera** button that opens their own camera app; laptops and Chromebooks can only
  upload a file.
- **Installing CITtok as an app** (the **Install app** button, or "Add to Home Screen").

To turn them on, put [Caddy](https://caddyserver.com) in front of CITtok on the same server. With
`tls internal` Caddy makes its own certificate, so no internet access or domain is needed:

```sh
sudo apt install caddy
sudo tee /etc/caddy/Caddyfile >/dev/null <<'CADDY'
cittok.local {
	tls internal
	reverse_proxy localhost:8080
}
CADDY
sudo systemctl reload caddy
```

Set `secure_cookies = true` in `cittok.toml` and restart CITtok. Then each device needs to trust
Caddy's certificate once: copy `/var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt`
from the server and install it as a trusted certificate authority (on managed Chromebooks, push it
from the Google Admin console under Devices > Networks > Certificates). Students then use
`https://cittok.local`. The [all-in-one Docker setup](DOCKER.md) does all of this for you with `CITTOK_HTTPS_HOSTS`.

## Everyday commands

| Command | What it does |
| --- | --- |
| `cittok init` | Create the data folder and database, and set the first admin passcode |
| `cittok passcode` | Change the admin passcode (signs out every admin session) |
| `cittok serve` | Run the web server (what systemd runs) |
| `cittok backup` | Write a backup file (safe while CITtok is running) |
| `cittok restore FILE` | Put a backup back (stop CITtok first) |
| `cittok loadtest -url URL` | Pretend to be a class of students, to check the server keeps up |
| `cittok version` | Print the version |

On a systemd install, run them as the service user with the config file, for example
`sudo -u cittok cittok -config /etc/cittok/cittok.toml backup`.
Set `CITTOK_PASSCODE` to skip the passcode prompt in scripts.

## Storage

Converted videos take roughly 3 to 8 MB per minute. The admin **System** page (`/admin/system`)
shows free space, what each folder uses, and roughly how many more hours of video fit.

- Below `warn_free_disk_mb` (10 GB by default) every admin page shows a yellow warning, and the
  activity log and the service log (`journalctl -u cittok`) note it once.
- Below `min_free_disk_mb` (1 GB by default) the warning turns red and new uploads are refused
  with a friendly message. An upload that is bigger than the space left is refused before it starts.

To free space, remove or reject videos, then use **Delete for good** (on a video, or the
"Free … GB" button on the System page, which deletes the files of every removed, rejected and
failed video at once). Removed videos keep their files until then, so a mistake can be undone.

## Backups

Everything CITtok stores lives in the data folder (`/var/lib/cittok`). A backup is one `.tar`
file holding a consistent snapshot of the database plus every converted video and thumbnail.
Videos are already compressed, so the file is about the size of the `media` folder.

**Back up by hand:**

```sh
sudo -u cittok cittok -config /etc/cittok/cittok.toml backup            # everything
sudo -u cittok cittok -config /etc/cittok/cittok.toml backup -db-only   # database only, a few MB
```

Or press **Back up now** on the admin System page. Backups go to `backup_dir`
(default `/var/lib/cittok/backups`), and only the newest `backup_keep` (7) are kept.
The System page lists them with a Download link.

**Back up every night** with the systemd timer:

```sh
sudo cp deploy/cittok-backup.service deploy/cittok-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now cittok-backup.timer
systemctl list-timers cittok-backup.timer      # shows the next run (02:30)
```

**Keep backups on another disk.** A backup on the same disk as the videos won't survive that
disk failing, and the System page says so. Mount a USB drive or NAS share, then:

```sh
sudo mkdir -p /mnt/backup/cittok && sudo chown cittok:cittok /mnt/backup/cittok
# in /etc/cittok/cittok.toml
backup_dir = "/mnt/backup/cittok"
```

and add `/mnt/backup/cittok` to the `ReadWritePaths=` line of both `cittok.service` and
`cittok-backup.service`, then `sudo systemctl daemon-reload && sudo systemctl restart cittok`.

**Docker:** the all-in-one container backs up nightly into its `backups` folder by itself; see
[DOCKER.md](DOCKER.md#backups-and-restore).

### Restoring

```sh
sudo systemctl stop cittok
sudo -u cittok cittok -config /etc/cittok/cittok.toml restore -force /var/lib/cittok/backups/cittok-backup-20261215-023000.tar
sudo systemctl start cittok
```

Restore writes the database and videos into the data folder. Without `-force` it refuses to
replace an existing database; with it, the old database is kept beside it as
`cittok.db.before-restore-<time>`. To move CITtok to a new machine, install it there, copy the
backup file over and restore it before the first start (no `init` needed: the passcode is in the
backup).

## Upgrading

```sh
sudo -u cittok cittok -config /etc/cittok/cittok.toml backup -db-only   # just in case
sudo install -m 755 cittok /usr/local/bin/cittok
sudo systemctl restart cittok
```

Database changes apply automatically on start. The System page shows the running version.

## Checking it can handle your class

`cittok loadtest` pretends to be a class of students: each one opens the gallery, loads the
thumbnails, opens the swipe feed and watches the start of a few videos. Run it from another
computer on the classroom network while CITtok has a few videos in it:

```sh
cittok loadtest -url http://cittok.local:8080 -viewers 30 -duration 2m
```

It only reads, unless you add `-react` (each reaction tap is undone straight away). Watch
`top` on the server while it runs. You want zero errors and a 95th percentile under a second.
Requests marked "limited" were slowed down by CITtok's own rate limits, which is expected.

Reference run (4-core VM, 16 GB RAM, 24 videos in the gallery, ffmpeg converting a newly
uploaded video during each run):

| Viewers | Requests/s | Errors | 95th pct (pages) | 95th pct (video start) | Server memory |
| --- | --- | --- | --- | --- | --- |
| 30 | 130 | 0 | 3 ms | 5 ms | 24 MB |
| 60 (with `-react`) | 346 | 0 | 4 ms | 4 ms | 24 MB |

In the 60-viewer run about a quarter of the reaction taps were turned away by the reaction rate
limit (shown as "limited"), as intended. At those rates the 60 viewers pulled about 1.2 Gbit/s of video, so on a real classroom the
network (especially Wi-Fi), not CITtok, is the limit. If videos stall during the test, check
the network first.
