# CITtok admin guide

This guide is for the teacher (or whoever holds the admin passcode) running CITtok day to day.
For installing it, see [INSTALL.md](INSTALL.md).

## Signing in

Open `/admin` (for example `http://cittok.local:8080/admin`) and enter the passcode. The browser
stays signed in for 12 hours (`session_ttl`). **Sign out** is in the top bar. After 10 sign-in attempts
from one computer within 15 minutes, it has to wait.

Forgot the passcode? On the server run `cittok passcode` (see INSTALL.md). That also signs out
every admin browser.

## How videos get published

1. A student uploads a video. No account: the nickname is optional, and a short code (like
   `K7QM4XPA`) lets them check on it. Big videos upload in pieces, so a dropped Wi-Fi connection
   just pauses the upload; picking the same file again after a page reload carries on.
2. The server converts it (one at a time) to a small MP4 with a thumbnail.
3. It appears in the gallery and the swipe feed straight away.
   With `require_approval = true` in cittok.toml it waits in **Needs review** instead.

Titles, captions, nicknames and subtitles pass a word filter first. Add your own words with
`blocked_words` in cittok.toml.

Students can also **record with the camera** right on the upload page (this needs HTTPS; see
INSTALL.md), and add **subtitles**: an `.srt` or `.vtt` file sent with the video, or added later
from **My uploads**. Subtitles already inside a video file (some phone and editing apps add them)
are kept automatically. Viewers turn them on and off with the **CC** button.

If **automatic screening** is set up ([SCREENING.md](SCREENING.md)), a video the screener isn't
sure about waits in **Needs review** with a 🤖 badge and the reason, instead of going live.

## The admin tabs

| Tab | What it's for |
| --- | --- |
| **Needs review** | Videos hidden by reports (or every new video if `require_approval` is on). **Publish** puts it back, **Reject** keeps it hidden. Below that, **Reported but still visible** lists videos with some reports: **Keep** clears the reports, **Remove** takes it down. |
| **Published** | Everything students can see. **Remove** takes a video down. |
| **Rejected / Removed** | Hidden videos. **Publish** brings one back; **Delete for good** frees its disk space (it can't come back after that). |
| **Processing / Failed** | Videos being converted, or that couldn't be (an unreadable or non-video file). |
| **Activity log** | Every upload, admin action, report-hiding, backup and storage warning, newest first. Filter by video code. |
| **System** | Disk space, backups and server details. A ⚠️ on the tab means storage is low. |

Click a video's title to **edit** its title, caption or nickname, add, replace or remove its
subtitles, see its report reasons, or view its history.

## Reports

Anyone can report a video and pick a reason. When `report_threshold` (3) different browsers have
reported it, the video is hidden and moves to **Needs review**. Before that it shows under
**Reported but still visible**, so you can act early. Report and reaction buttons are
rate-limited so one student can't spam them.

Students can also take down their own uploads from **My uploads** in the same browser.

## Storage

The **System** page shows how full the disk is, what each folder uses, and roughly how many more
hours of video fit.

- **Yellow warning** on every admin page: free space is below `warn_free_disk_mb` (10 GB).
  Plenty of time to act.
- **Red warning:** below `min_free_disk_mb` (1 GB). New uploads are refused with a polite
  message until you free space.

To free space: remove or reject old videos, then press the **Free … GB** button on the System page
(it deletes the files of every removed, rejected and failed video), or **Delete for good** on one
video. Or give the server a bigger disk.

## Backups

On the **System** page:

- **Back up now** makes a full backup (database + every video) while CITtok keeps running. The
  page refreshes until it is done.
- **Back up database only** is small and quick: it keeps titles, reactions, reports and the log,
  but not the videos.
- The list below shows the newest backups with a **Download** link. Only the newest 7
  (`backup_keep`) are kept.

If the page says backups are on the same disk as the videos, copy them somewhere else now and
then (Download works), or ask whoever set up the server to point `backup_dir` at another disk and
turn on the nightly backup timer (INSTALL.md, "Backups").

The page warns when there has been no backup for over a week.

To put a backup back, see "Restoring" in [INSTALL.md](INSTALL.md); it needs the server's command
line.

## Installing it as an app

Over HTTPS, browsers offer to install CITtok: an **Install app** button appears in the top bar
(Chrome, Edge, Chromebooks), or use **Share > Add to Home Screen** on an iPhone or iPad. It opens
full screen like a phone app, with shortcuts to the feed and upload page. It still needs the
classroom network; without it, it shows a short "You're offline" page. Videos are never stored on
the device.

## Settings

Admin pages only manage videos. Everything else is in `cittok.toml` on the server; restart
CITtok after changing it. The most useful ones:

| Setting | Default | What it does |
| --- | --- | --- |
| `site_name` | `CITtok` | Name in the header |
| `require_approval` | `false` | Hold every new video for review |
| `report_threshold` | `3` | Reports that hide a video |
| `uploads_per_hour` | `5` | Uploads per student browser per hour |
| `blocked_words` | `[]` | Extra words to block in titles, captions and nicknames |
| `warn_free_disk_mb` | `10240` | Show the low-storage warning below this |
| `min_free_disk_mb` | `1024` | Refuse uploads below this |
| `backup_dir` | data folder `/backups` | Where backups go |
| `backup_keep` | `7` | How many backups to keep |
| `screen_command` | (off) | Program that checks every new video; see [SCREENING.md](SCREENING.md) |
