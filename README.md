# CITtok

A lightweight, self-hosted short-video feed for one classroom, inspired by TikTok and Vine.

- Anonymous uploads, one shared feed, emoji reactions only
- Every video waits for admin approval before it appears
- One Go binary + SQLite + ffmpeg; runs on an ordinary Linux PC (about 15 MB of RAM when idle)

**Status:** phase 1 (classroom MVP). Anonymous uploads, conversion with ffmpeg, the admin review queue (approve, reject, edit, remove), the swipe-through feed, emoji reactions and reports all work.

## Quick start (development)

```sh
make build
echo "choose-a-passcode" | CITTOK_DATA_DIR=./data ./bin/cittok init
make run        # http://localhost:8080, admin at /admin
make test
```

See [docs/INSTALL.md](docs/INSTALL.md) for installing on a classroom PC.

## Layout

```
cmd/cittok/          entry point: serve, init, passcode, version
internal/config/     cittok.toml + environment variables
internal/db/         SQLite (WAL), embedded SQL migrations
internal/admin/      admin passcode, sessions, login rate limit
internal/video/      video store, ffmpeg conversion queue, reactions, reports
internal/moderation/ word filter for titles, captions and nicknames
internal/httpapp/    routes, middleware, page rendering
web/                 embedded templates and static files
deploy/              systemd unit, Dockerfile, docker compose, Caddyfile
```

## License

MIT. See [LICENSE](LICENSE).
