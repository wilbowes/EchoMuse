"""Draws docs/images/ring/patterns.svg: what each ring pattern looks like.

Colours and patterns are the firmware's and the controller's, brightened for a
screen (an LED at 180 of 255 looks fully lit in a room). Sources: em_scenes.py,
em_timers.py TIMER_ANIM, device/cmd/server.go pulse*, internal/server/volume.go,
emos/init/init.c. Run it again after changing any of them:

    python3 docs/screens/ring_strip.py
"""
import math
from pathlib import Path

OUT = Path(__file__).resolve().parents[1] / "images/ring/patterns.svg"
GREEN, RED, CYAN = (40, 230, 70), (255, 45, 45), (30, 215, 225)
TIMER, ORANGE, AMBER = (255, 190, 20), (255, 84, 10), (255, 120, 10)
WHITE, VIOLET, BLUE, HEAD = (245, 245, 245), (165, 95, 255), (45, 70, 255), (60, 235, 255)
OFF = (44, 50, 50)


def dim(c, f):
    return tuple(round(o + (v - o) * f) for v, o in zip(c, OFF))


def solid(c, f=1.0):
    return [dim(c, f)] * 12


def orbit(ground, head, at):
    leds = [ground] * 12
    leds[at] = head
    return leds


spin = [OFF] * 12
spin[2], spin[1] = GREEN, dim(GREEN, 0.35)
# LED 0 is at 240 degrees on a Dot 2nd gen and the volume fills clockwise from it.
volume = [CYAN if (i - 8) % 12 < 6 else OFF for i in range(12)]
stopped = [BLUE] * 12
stopped[3] = RED

RINGS = [
    ("Listening", "solid green", solid(GREEN), ""),
    ("Working on it", "a light running round", spin, "turn"),
    ("Speaking", "moves with the voice", solid(GREEN), "pulse"),
    ("Muted", "solid red", solid(RED), ""),
    ("Volume", "part of the ring", volume, ""),
    ("Timer", "fast pulse, with an alarm", solid(TIMER), "pulse"),
    ("Can't connect", "slow orange pulse", solid(ORANGE), "pulse"),
    ("Needs pairing again", "lights take turns", [dim(ORANGE, 0.95 if i % 2 else 0.15) for i in range(12)], ""),
    ("Starting up", "don't unplug it", orbit(BLUE, HEAD, 4), "turn"),
    ("About to restart", "don't unplug it", solid(AMBER), ""),
    ("Can't join the WiFi", "a red light, not moving", stopped, ""),
    ("Waiting for approval", "slow white pulse", solid(WHITE), "pulse"),
]


def ring(cx, cy, leds, motion):
    out = [f'<circle cx="{cx}" cy="{cy}" r="58" fill="#1c2222"/><circle cx="{cx}" cy="{cy}" r="36" fill="#2a3131"/>']
    for i, c in enumerate(leds):
        a = math.radians(i * 30 - 90)
        a0, a1 = a - math.radians(11), a + math.radians(11)
        x0, y0, x1, y1 = (cx + 48 * math.cos(a0), cy + 48 * math.sin(a0), cx + 48 * math.cos(a1), cy + 48 * math.sin(a1))
        out.append(f'<path d="M{x0:.1f} {y0:.1f}A48 48 0 0 1 {x1:.1f} {y1:.1f}" stroke="rgb{c}" stroke-width="9" stroke-linecap="round" fill="none"/>')
    if motion == "turn":
        out.append(f'<path d="M{cx - 13} {cy - 9}A16 16 0 1 1 {cx - 15} {cy + 6}" stroke="#aeb9b6" stroke-width="2.5" fill="none"/>'
                   f'<path d="M{cx - 20} {cy + 3}l4 8l6 -7z" fill="#aeb9b6"/>')
    elif motion == "pulse":
        for r in (6, 12, 18):
            out.append(f'<circle cx="{cx}" cy="{cy}" r="{r}" stroke="#aeb9b6" stroke-width="2" fill="none" opacity="{1.1 - r / 22:.2f}"/>')
    return "".join(out)


def main():
    cols, w, h = 4, 220, 200
    rows = math.ceil(len(RINGS) / cols)
    body = []
    for n, (name, how, leds, motion) in enumerate(RINGS):
        cx, cy = n % cols * w + w // 2, n // cols * h + 74
        body.append(ring(cx, cy, leds, motion))
        esc = [t.replace("&", "&amp;") for t in (name, how)]
        body.append(f'<text x="{cx}" y="{cy + 84}" font-size="17" font-weight="700" fill="#14201d">{esc[0]}</text>'
                    f'<text x="{cx}" y="{cy + 105}" font-size="14.5" fill="#4b5a56">{esc[1]}</text>')
    W, H = cols * w, rows * h + 6
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" '
                   f'font-family="Helvetica,Arial,sans-serif" text-anchor="middle"><rect width="{W}" height="{H}" rx="10" fill="#f6f7f5"/>'
                   + "".join(body) + "</svg>\n")
    print(OUT, len(RINGS), "rings")


if __name__ == "__main__":
    main()
