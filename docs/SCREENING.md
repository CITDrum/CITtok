# Automatic screening (optional)

CITtok can run a program of your choice on every new video before it is published. If the
program says a video needs a look, the video waits in the admin's **Needs review** queue with the
program's reason next to it, instead of going live. It is off by default, because image models
cost CPU and RAM that a classroom PC may not have, and no model is perfect: reports and the admin
are still the real safety net.

## Turning it on

Add `screen_command` to `cittok.toml` and restart CITtok:

```toml
# The program and any fixed arguments.
screen_command = ["/opt/cittok-screen/bin/python", "/opt/cittok-screen/nudenet_screen.py"]
# How many still frames it gets, spread evenly across the video (default 6, max 30).
screen_frames = 6
# How long one video may take (default 2m).
screen_timeout = "2m"
```

The System page shows whether screening is on.

## The ready-made example: NudeNet

[`deploy/screen/nudenet_screen.py`](../deploy/screen/nudenet_screen.py) holds videos that may show
nudity, using the small [NudeNet](https://github.com/notAI-tech/NudeNet) detector (MIT license,
CPU only, well under a second per frame):

```sh
sudo python3 -m venv /opt/cittok-screen/
sudo /opt/cittok-screen/bin/pip install nudenet
sudo cp deploy/screen/nudenet_screen.py /opt/cittok-screen/
```

Then use the `screen_command` above. Set `CITTOK_SCREEN_THRESHOLD` (0 to 1, default 0.5) in the
service's environment to make it stricter (lower) or looser (higher).

## Writing your own

Any program works: a shell script, Python, a call to another machine on your network.

**Input.** The program is started with the paths of `screen_frames` JPEG frames as its arguments
(at most 640 px wide), in a temporary folder that is deleted afterwards. These environment
variables are set:

| Variable | Value |
| --- | --- |
| `CITTOK_VIDEO_ID` | The video code, like `K7QM4XPA` |
| `CITTOK_VIDEO_FILE` | The converted video file, if you want to look at more than frames |
| `CITTOK_TITLE`, `CITTOK_CAPTION`, `CITTOK_NICKNAME` | What the student typed |

**Output.**

| Exit code | Meaning |
| --- | --- |
| `0` | Looks fine: publish it (or follow `require_approval` as usual) |
| `10` | Hold it for the admin. The first line printed is shown as the reason |
| anything else, a crash, or running past `screen_timeout` | Held too, with "Automatic screening failed" and the error, so a broken screener never lets videos through unchecked |

A minimal example that holds anything with "test" in the title:

```sh
#!/bin/sh
case "$CITTOK_TITLE" in
  *test*) echo "Title mentions a test"; exit 10 ;;
esac
exit 0
```

**What happens next.** A held video shows a purple 🤖 badge with the reason in **Needs review**,
and "Held by automatic screening" in the activity log. **Publish** puts it live (and clears the
reason); **Reject** keeps it hidden. Videos are screened one at a time, after conversion, so a
slow screener delays videos but never blocks the site. Without ffmpeg (Windows testing), no
frames can be made, so the program gets no arguments, only `CITTOK_VIDEO_FILE`.
