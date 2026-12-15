# CITtok

A lightweight, self-hosted short-video feed for one classroom, inspired by TikTok and Vine.

- Anonymous uploads, one shared feed, emoji reactions only
- Every video waits for admin approval before it appears
- One Go binary + SQLite + ffmpeg; runs on an ordinary Linux PC (about 15 MB of RAM when idle)

**Status:** phase 0 (foundation). The server, database and admin passcode sign-in work; uploads and the feed arrive in phase 1.

## Quick start (development)

```sh
make build
echo "choose-a-passcode" | CITTOK_DATA_DIR=./data ./bin/cittok init
make run        # http://localhost:8080, admin at /admin
make test
```

See [docs/INSTALL.md](docs/INSTALL.md) for installing on a classroom PC, or [docs/PROXMOX.md](docs/PROXMOX.md) for a Proxmox VE server.

## Layout

```
cmd/cittok/          entry point: serve, init, passcode, version
internal/config/     cittok.toml + environment variables
internal/db/         SQLite (WAL), embedded SQL migrations
internal/admin/      admin passcode, sessions, login rate limit
internal/httpapp/    routes, middleware, page rendering
web/                 embedded templates and static files
deploy/              systemd unit, Dockerfile, docker compose, Caddyfile
```

## License

MIT. See [LICENSE](LICENSE).
