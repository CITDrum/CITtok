#!/usr/bin/env python3
"""Example screening program for CITtok: holds videos that may show nudity.

CITtok runs this on every new video when cittok.toml has, for example:

    screen_command = ["/opt/cittok-screen/bin/python", "/opt/cittok-screen/nudenet_screen.py"]

It gets a few JPEG frames from the video as arguments. Exit 0 lets the video
publish; exit 10 holds it in the admin's Needs review queue, and the first
line printed is shown to the admin as the reason. See docs/SCREENING.md.

Setup (Debian/Ubuntu, about 250 MB on disk, no GPU needed):

    sudo python3 -m venv /opt/cittok-screen/
    sudo /opt/cittok-screen/bin/pip install nudenet
    sudo cp nudenet_screen.py /opt/cittok-screen/

It uses NudeNet (https://github.com/notAI-tech/NudeNet, MIT license), a small
detector that runs on the CPU in well under a second per frame. Like any
model it misses things and flags harmless things now and then: it helps the
admin, it does not replace reports and a person checking.
"""
import os
import sys

# Labels that hold a video. NudeNet also reports covered body parts, faces
# and feet; those are ignored.
FLAG = {
    "FEMALE_BREAST_EXPOSED",
    "FEMALE_GENITALIA_EXPOSED",
    "MALE_GENITALIA_EXPOSED",
    "BUTTOCKS_EXPOSED",
    "ANUS_EXPOSED",
}
# How sure the model must be (0 to 1). Lower holds more videos.
THRESHOLD = float(os.environ.get("CITTOK_SCREEN_THRESHOLD", "0.5"))


def main(frames):
    from nudenet import NudeDetector

    detector = NudeDetector()
    for i, frame in enumerate(frames, 1):
        for d in detector.detect(frame):
            if d["class"] in FLAG and d["score"] >= THRESHOLD:
                print(f"Possible nudity in frame {i} of {len(frames)} ({d['score']:.0%} sure)")
                return 10
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
