# CITtok

A lightweight, self-hosted short-video feed for one classroom, inspired by TikTok and Vine.

- Anonymous uploads, emoji reactions only
- Home page gallery of every video (sorted by Newest or Most loved), plus a full-screen swipe feed at `/feed`
- "My uploads" lets students see and take down what they posted from their own browser, still without an account
- Videos publish right away; the admin can edit or remove them, and reported videos are hidden until reviewed (set `require_approval = true` to approve everything first)
- Reports carry a reason; the admin sees reported videos (even below the hiding threshold), can keep or remove them, and has an activity log of every moderation event at `/admin/log`
- One Go binary + SQLite + ffmpeg; runs on an ordinary Linux PC (about 15 MB of RAM when idle)

**Status:** phase 2 (community). On top of the phase 1 MVP (anonymous uploads, ffmpeg conversion, gallery, video pages, swipe feed, emoji reactions, reports, admin edits), phase 2 adds report reasons, a "reported but still visible" queue with Keep and Remove, an activity log, My uploads, the Most loved sort, and rate limits on reports and reactions.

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
