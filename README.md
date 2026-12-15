# CITtok

A lightweight, self-hosted short-video feed for one classroom, inspired by TikTok and Vine.

- Anonymous uploads, emoji reactions only
- Home page gallery of every video, plus a full-screen swipe feed at `/feed`
- Videos publish right away; the admin can edit or remove them, and reported videos are hidden until reviewed (set `require_approval = true` to approve everything first)
- One Go binary + SQLite + ffmpeg; runs on an ordinary Linux PC (about 15 MB of RAM when idle)

**Status:** phase 1 (classroom MVP). Anonymous uploads, conversion with ffmpeg, the gallery, video pages, the swipe feed, emoji reactions, reports and admin tools (edit, remove, review reported videos) all work.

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
