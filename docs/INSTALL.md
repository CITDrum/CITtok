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
sudo useradd --system --home /var/lib/cittok --shell /usr/sbin/nologin cittok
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

## Option 2: Docker Compose

```sh
cd deploy
docker compose up -d
docker compose exec -it cittok cittok init
```

## Everyday commands

| Command | What it does |
| --- | --- |
| `cittok init` | Create the data folder and database, and set the first admin passcode |
| `cittok passcode` | Change the admin passcode (signs out every admin session) |
| `cittok serve` | Run the web server (what systemd runs) |
| `cittok version` | Print the version |

Set `CITTOK_PASSCODE` to skip the passcode prompt in scripts.

## Backups

Everything lives in `/var/lib/cittok`. Stop the service and copy that folder, or wait for the
`cittok backup` command planned for phase 3.
