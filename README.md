# CITtok

A lightweight, self-hosted short-video feed for one classroom, inspired by TikTok and Vine.

- Anonymous uploads, emoji reactions only
- Home page gallery of every video (sorted by Newest or Most loved), plus a full-screen swipe feed at `/feed`
- "My uploads" lets students see and take down what they posted from their own browser, still without an account
- Videos publish right away; the admin can edit or remove them, and reported videos are hidden until reviewed (set `require_approval = true` to approve everything first)
- Reports carry a reason; the admin sees reported videos (even below the hiding threshold), can keep or remove them, and has an activity log of every moderation event at `/admin/log`
- Big uploads go up in pieces and pick up where they stopped after a dropped connection or a page reload
- Admin System page: disk space with low-storage warnings, "delete for good" to free space, and one-click backups
- `cittok backup` / `cittok restore` (plus a nightly systemd timer), and `cittok loadtest` to check a server can handle a class
- Record with the camera right on the upload page, add subtitles (.srt or .vtt, or kept from inside the video), and install CITtok as an app on phones, tablets and Chromebooks
- Optional automatic screening: plug in a program (an example using the NudeNet model is included) that holds doubtful videos for the admin
- One Go binary + SQLite + ffmpeg; runs on an ordinary Linux PC (about 15 MB of RAM when idle, about 25 MB serving 60 students)

**Status:** phase 4 (polish). Phase 1 was the classroom MVP (anonymous uploads, ffmpeg conversion, gallery, swipe feed, emoji reactions, reports, admin edits); phase 2 added report reasons, the reported queue, the activity log, My uploads and Most loved. Phase 3 added resumable uploads, backups and restore, disk-space warnings, the System page, a load-test command, and the install and admin guides. Phase 4 adds camera recording, subtitles, the installable app and optional automatic screening.

## Quick start (development)

```sh
make build
echo "choose-a-passcode" | CITTOK_DATA_DIR=./data ./bin/cittok init
make run        # http://localhost:8080, admin at /admin
make test
```

**Docker / Proxmox:** an all-in-one image runs CITtok, ffmpeg, HTTPS and nightly backups in one
container, and one command sets it up on Proxmox VE. See [docs/DOCKER.md](docs/DOCKER.md).

See [docs/INSTALL.md](docs/INSTALL.md) for installing, HTTPS, backups and upgrades, [docs/PROXMOX.md](docs/PROXMOX.md) for a Proxmox VE server, [docs/ADMIN.md](docs/ADMIN.md) for running it day to day, and [docs/SCREENING.md](docs/SCREENING.md) for automatic screening.

## Layout

```
cmd/cittok/          entry point: serve, init, passcode, backup, restore, loadtest, version
internal/config/     cittok.toml + environment variables
internal/db/         SQLite (WAL), embedded SQL migrations
internal/admin/      admin passcode, sessions, login rate limit
internal/video/      video store, ffmpeg conversion queue, reactions, reports
internal/moderation/ word filter for titles, captions and nicknames
internal/backup/     backup and restore (.tar with a SQLite snapshot + videos)
internal/loadtest/   simulated classroom traffic
internal/httpapp/    routes, middleware, page rendering
web/                 embedded templates and static files
deploy/              systemd unit + nightly backup timer, Caddyfile, screen/ example screening program
deploy/aio/          all-in-one Docker image (CITtok + ffmpeg + Caddy HTTPS + backups) and compose file
deploy/proxmox/      one-command Proxmox VE install (LXC + Docker)
```

## License

MIT. See [LICENSE](LICENSE).
