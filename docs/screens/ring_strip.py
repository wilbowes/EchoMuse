"""Draws the Echo pictures in docs/images/ring/: patterns.svg (what each ring
pattern looks like) and buttons.svg (which button is which).

The Echo is the setup wizard's own drawing: volume up at 12 o'clock, action at
3, volume down at 6, mute at 9. The twelve LEDs straddle each hour, so none is
at dead bottom; 0 below is the one just left of 6 o'clock, counting clockwise.

Only patterns people see in ordinary use are drawn. The others (approval, Identify,
a failed start, the solid orange after a failed update) are described on the page.

Colours and patterns are the firmware's and the controller's, brightened for a
screen. Sources: em_scenes.py, em_timers.py TIMER_ANIM, device/cmd/server.go
pulse*, internal/server/volume.go, emos/init/init.c anim_render. Run it again
after changing any of them:

    python3 docs/screens/ring_strip.py
"""
import math
from pathlib import Path

OUT = Path(__file__).resolve().parents[1] / "images/ring"
GREEN, RED, CYAN = (52, 226, 84), (255, 52, 44), (60, 225, 235)
TIMER, ORANGE = (255, 200, 40), (255, 92, 20)
WHITE, BLUE, HEAD, OFF = (245, 245, 240), (36, 72, 255), (80, 232, 255), (24, 24, 24)
GREY = "#b0b0b0"
LINE = f'fill="none" stroke="{GREY}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"'
BUTTONS = {
    "up": (100, 47, f'<path d="M-5.5 0H5.5M0 -5.5V5.5" {LINE}/>'),
    "action": (153, 100, f'<circle r="5" fill="{GREY}"/>'),
    "down": (100, 153, f'<path d="M-5.5 0H5.5" {LINE}/>'),
    "mute": (47, 100, f'<rect x="-3.5" y="-7.5" width="7" height="9.5" rx="3.5" fill="{GREY}"/>'
                      f'<path d="M-6 1.5Q-6 8.5 0 8.5Q6 8.5 6 1.5M0 8.5V11M-3.5 11H3.5M-8 -8L8 10" {LINE}/>'),
}
DEFS = ('<defs><radialGradient id="s" cx="38%" cy="32%" r="65%"><stop offset="0" stop-color="#505050"/>'
        '<stop offset=".55" stop-color="#2c2c2c"/><stop offset="1" stop-color="#181818"/></radialGradient>'
        '<radialGradient id="i" cx="42%" cy="36%" r="58%"><stop offset="0" stop-color="#383838"/>'
        '<stop offset="1" stop-color="#202020"/></radialGradient></defs>')


def dim(c, f):
    return tuple(round(o + (v - o) * f) for v, o in zip(c, OFF))


def leds(base, **at):
    """Twelve LEDs of one colour, with some changed: leds(BLUE, _0=RED)."""
    return [at.get(f"_{k}", base) for k in range(12)]


def fill(n, trail, head):
    return [trail if k < n else head if k == n else OFF for k in range(12)]


PATTERNS = [
    ("Listening", "solid green", leds(GREEN), ""),
    ("Working on it", "a light running round", leds(OFF, _7=GREEN, _6=dim(GREEN, 0.35)), "turn"),
    ("Speaking", "moves with the voice", leds(GREEN), "pulse"),
    ("Muted", "solid red", leds(RED), ""),
    # Fills from the ring driver's LED 0, the second one clockwise from the bottom on a Dot 2nd gen.
    ("Volume", "part of the ring", [CYAN if 1 <= k <= 6 else OFF for k in range(12)], ""),
    ("Timer", "fast pulse, with an alarm", leds(TIMER), "pulse"),
    ("Can't connect", "slow orange pulse", leds(ORANGE), "pulse"),
    ("Needs pairing again", "lights take turns", [ORANGE if k % 2 else dim(ORANGE, 0.12) for k in range(12)], ""),
    ("Starting up", "fills from the bottom", fill(7, BLUE, HEAD), "turn"),
    ("Joining the WiFi", "two bottom lights pulse", leds(BLUE, _0=HEAD, _11=HEAD), "pulse"),
    # anim_finale: pairs light from the bottom up both sides, meet at the top, flash white and fade.
    ("Connected", "a burst up both sides", leds(BLUE, **{f"_{k}": HEAD for k in (0, 1, 2, 3, 8, 9, 10, 11)}), "burst"),
    # cmd/wifisetup.go setupRing: RingWaiting, the pulse; the two lights that go round are RingOpen.
    ("Ready for new WiFi", "slow blue pulse", leds(BLUE), "pulse"),
]


def echo(colours, motion=""):
    """An Echo from above in a 200 by 200 box."""
    def p(a, r):
        return f"{100 + r * math.sin(math.radians(a)):.1f} {100 - r * math.cos(math.radians(a)):.1f}"
    out = ['<circle cx="100" cy="100" r="98" fill="#0d0d0d"/><circle cx="100" cy="100" r="96" fill="url(#s)"/>'
           '<circle cx="100" cy="100" r="83.5" fill="none" stroke="#0b0b0b" stroke-width="14"/>']
    for k, c in enumerate(colours):
        a = 195 + 30 * k
        out.append(f'<path d="M{p(a - 11.5, 83.5)}A83.5 83.5 0 0 1 {p(a + 11.5, 83.5)}" '
                   f'fill="none" stroke="rgb{c}" stroke-width="10"/>')
    out.append('<circle cx="100" cy="100" r="76" fill="url(#i)"/>')
    for x, y, g in BUTTONS.values():
        out.append(f'<g transform="translate({x} {y})"><circle r="12.5" fill="#3a3a3a" stroke="#4a4a4a"/>{g}</g>')
    if motion == "turn":
        out.append('<path d="M84 92A18 18 0 1 1 86 111" fill="none" stroke="#fff" stroke-width="3.5"/>'
                   '<path d="M79 105l5 12l9 -8z" fill="#fff"/>')
    elif motion == "burst":
        out += [f'<path d="M100 122Q{100 + 26 * d} 116 {100 + 20 * d} 88" fill="none" stroke="#fff" stroke-width="3.5"/>'
                f'<path d="M{100 + 20 * d} 78l-7 12h14z" fill="#fff"/>' for d in (-1, 1)]
    elif motion == "pulse":
        out += [f'<circle cx="100" cy="100" r="{r}" fill="none" stroke="#fff" stroke-width="3" opacity="{o}"/>'
                for r, o in ((6, 1), (14, .7), (22, .4))]
    return "".join(out)


def write(name, w, h, body, anchor="middle"):
    OUT.mkdir(parents=True, exist_ok=True)
    (OUT / name).write_text(
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" '
        f'font-family="Helvetica,Arial,sans-serif" text-anchor="{anchor}">{DEFS}'
        f'<rect width="{w}" height="{h}" rx="10" fill="#f6f7f5"/>{body}</svg>\n')
    print(OUT / name)


def main():
    cols, w, h, size = 4, 225, 212, 136
    body = []
    for n, (name, how, colours, motion) in enumerate(PATTERNS):
        cx, top = n % cols * w + w // 2, n // cols * h + 16
        body.append(f'<g transform="translate({cx - size // 2} {top}) scale({size / 200})">{echo(colours, motion)}</g>'
                    f'<text x="{cx}" y="{top + size + 23}" font-size="17" font-weight="700" fill="#14201d">{name}</text>'
                    f'<text x="{cx}" y="{top + size + 43}" font-size="14.5" fill="#4b5a56">{how}</text>')
    write("patterns.svg", cols * w, math.ceil(len(PATTERNS) / cols) * h + 8, "".join(body))

    def label(x, y, anchor, title, what, x1, y1, x2, y2):
        return (f'<path d="M{x1} {y1}L{x2} {y2}" stroke="#8fa09b" stroke-width="2"/>'
                f'<g text-anchor="{anchor}"><text x="{x}" y="{y}" font-size="17" font-weight="700" fill="#14201d">{title}</text>'
                f'<text x="{x}" y="{y + 20}" font-size="14.5" fill="#4b5a56">{what}</text></g>')
    # The Echo is drawn at 1.2 times from (240, 30): a button at (x, y) is at (240 + 1.2x, 30 + 1.2y).
    write("buttons.svg", 720, 300,
          f'<g transform="translate(240 30) scale(1.2)">{echo(leds(OFF))}</g>'
          + label(560, 56, "start", "Volume up", "a little louder", 376, 82, 552, 60)
          + label(560, 146, "start", "Action", "talk, or cancel", 440, 150, 552, 146)
          + label(560, 236, "start", "Volume down", "a little quieter", 376, 219, 552, 236)
          + label(160, 146, "end", "Mute", "microphones off or on", 281, 150, 168, 146))


if __name__ == "__main__":
    main()
