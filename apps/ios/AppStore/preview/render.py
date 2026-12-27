#!/usr/bin/env python3
"""Cuts the takes of record.sh into the App Store preview: 886×1920, 30 fps, H.264, at most 30 s.

Run from the repo root: python3 apps/ios/AppStore/preview/render.py
Needs ffmpeg and Pillow. Environment: RAW (default ~/Documents/kube-pulse/app-preview/raw),
OUT (default ~/Documents/kube-pulse/app-preview), LANGS (default "de en").
"""

import json
import os
import subprocess
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
BASE = Path.home() / "Documents/kube-pulse/app-preview"
RAW = Path(os.environ.get("RAW", BASE / "raw"))
OUT = Path(os.environ.get("OUT", BASE))
W, H, FPS = 886, 1920, 30
MAX_SECONDS = 30.0
FADE = 0.3
FONT = "/System/Library/Fonts/SFNS.ttf"

# The last scene is cut around the moment the light turns green; its caption comes with the green.
BEFORE_GREEN, AFTER_GREEN = 3.4, 3.7

# Scene (also the caption), offset to its mark, length in the video.
SCENES = [
    ("overview", 0.3, 3.4),
    ("rollout", 0.0, 5.3),
    ("pods", 0.0, 4.2),
    ("certificates", 0.0, 3.6),
    ("history", 0.0, 5.2),
    ("green", 0.0, BEFORE_GREEN + AFTER_GREEN),
]
FAST = 1.4  # fast forward from the end of the pods to the certificates, played in this many seconds


def marks(lang):
    pairs = (line.split() for line in (RAW / f"{lang}.marks").read_text().splitlines())
    times = {name: float(t) for name, t in pairs}
    return {name: t - times["start"] for name, t in times.items()}


def turns_green(video, begin):
    """Second in the take at which the big light turns green. Under load the simulator drops frames; then there is none."""
    rate = 10
    raw = subprocess.run(
        ["ffmpeg", "-v", "error", "-i", str(video),
         "-vf", f"fps={rate},trim=start={begin:.3f},scale={W}:-2,crop=2:2:442:590,scale=1:1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-"],
        check=True, capture_output=True).stdout
    green = [r < 100 and g > 150 and b < 140 for r, g, b in zip(raw[::3], raw[1::3], raw[2::3])]
    first = green.index(True) if True in green else len(green)
    needed = int(AFTER_GREEN * rate)
    if green[first:first + needed] != [True] * needed:  # also too short if the take ends early
        raise SystemExit(f"{video} does not stay green for {AFTER_GREEN} s: record again")
    return begin + first / rate


def font(size, weight):
    f = ImageFont.truetype(FONT, size)
    f.set_variation_by_name(weight)
    return f


def caption(text, path):
    """Dark card with headline and one line, over the lower part of the screen."""
    left, right, top, bottom = 36, W - 36, 1590, 1800
    # Drawn four times as large and scaled down, for smooth corners.
    image = Image.new("RGBA", (W * 4, H * 4), (15, 27, 51, 0))
    ImageDraw.Draw(image).rounded_rectangle([4 * v for v in (left, top, right, bottom)], radius=4 * 44, fill=(15, 27, 51, 255))
    image = image.resize((W, H), Image.Resampling.LANCZOS)
    draw = ImageDraw.Draw(image)
    head, sub = font(60, "Bold"), font(35, "Medium")
    for words, f in ((text["head"], head), (text["sub"], sub)):
        if draw.textlength(words, font=f) > right - left - 60:
            raise SystemExit(f"caption too wide: {words}")
    draw.text((W / 2, top + 76), text["head"], font=head, fill="white", anchor="mm")
    draw.text((W / 2, top + 148), text["sub"], font=sub, fill=(206, 218, 240, 255), anchor="mm")
    image.save(path)


def render(lang, tmp):
    out = OUT / f"kube-pulse-preview-{lang}.mp4"
    out.unlink(missing_ok=True)  # no old video next to a failed run
    at = marks(lang)
    at["green"] = turns_green(RAW / f"{lang}.mov", at["green"]) - BEFORE_GREEN
    captions = json.loads((HERE / "captions.json").read_text(encoding="utf-8"))[lang]
    inputs = ["-i", str(RAW / f"{lang}.mov")]
    chains = [f"[0:v]fps={FPS},scale={W}:-2:flags=lanczos,crop={W}:{H},setsar=1,split={len(SCENES) + 1}"
              + "".join(f"[s{i}]" for i in range(len(SCENES) + 1))]
    for i, (scene, offset, length) in enumerate(SCENES):
        png = tmp / f"{lang}-{scene}.png"
        caption(captions[scene], png)
        inputs += ["-loop", "1", "-framerate", str(FPS), "-t", str(length), "-i", str(png)]
        begin = at[scene] + offset
        chains.append(f"[s{i}]trim={begin:.3f}:{begin + length:.3f},setpts=PTS-STARTPTS[v{i}]")
        fades = f"fade=in:st={BEFORE_GREEN if scene == 'green' else 0.35}:d=0.3:alpha=1"
        if scene != "green":  # the last one stays
            fades += f",fade=out:st={length - 0.35:.3f}:d=0.3:alpha=1"
        chains.append(f"[{i + 1}:v]format=rgba,{fades}[c{i}]")
        chains.append(f"[v{i}][c{i}]overlay=eof_action=pass:format=auto,fps={FPS},format=yuv420p,settb=1/{FPS}[p{i}]")

    # Starts exactly where the pods end, so that no part of the scrolling is missing or shown twice.
    begin, end = at["pods"] + SCENES[2][1] + SCENES[2][2], at["certificates"]
    chains.append(f"[s{len(SCENES)}]trim={begin:.3f}:{end:.3f},setpts=(PTS-STARTPTS)*{FAST / (end - begin):.5f},"
                  f"fps={FPS},format=yuv420p,settb=1/{FPS}[fast]")
    # Scrolling continues without a break: pods, fast forward and certificates are one piece.
    chains.append(f"[p2][fast][p3]concat=n=3:v=1,fps={FPS},settb=1/{FPS}[page]")
    pieces = [("p0", SCENES[0][2]), ("p1", SCENES[1][2]), ("page", SCENES[2][2] + FAST + SCENES[3][2]),
              ("p4", SCENES[4][2]), ("p5", SCENES[5][2])]
    joined, total = pieces[0]
    for n, (name, length) in enumerate(pieces[1:]):
        chains.append(f"[{joined}][{name}]xfade=transition=fade:duration={FADE}:offset={total - FADE:.3f}[x{n}]")
        joined, total = f"x{n}", total + length - FADE
    if total > MAX_SECONDS:
        raise SystemExit(f"{total:.1f} s is longer than Apple allows ({MAX_SECONDS:.0f} s)")

    silence = len(SCENES) + 1
    subprocess.run(
        ["ffmpeg", "-v", "error", "-y", *inputs, "-f", "lavfi", "-t", f"{total:.3f}",
         "-i", "anullsrc=channel_layout=stereo:sample_rate=48000",
         "-filter_complex", ";".join(chains), "-map", f"[{joined}]", "-map", f"{silence}:a",
         "-c:v", "libx264", "-preset", "medium", "-profile:v", "high", "-level", "4.0", "-pix_fmt", "yuv420p",
         "-b:v", "11M", "-maxrate", "12M", "-bufsize", "20M", "-r", str(FPS),
         "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709",
         "-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart", "-t", f"{total:.3f}", str(out)],
        check=True)
    print(f"{out} ({total:.1f} s)")


def main():
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp:
        for lang in os.environ.get("LANGS", "de en").split():
            render(lang, Path(tmp))


if __name__ == "__main__":
    main()
