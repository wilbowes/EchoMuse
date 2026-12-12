"""Lay the README's three screenshots out as one image, hero.png, whole and
uncropped: the dashboard (readme.yaml shoots it narrow, so its Echoes sit two
by two) in the left column, Kitchen's card on its Status tab
(device-status) top right and on its Activity tab
(device-activity) bottom right. Columns are equal in width; each shot is
scaled to it. The dashboard is the shorter column, so its panel runs on in
the page colour, which is the dashboard's own background. The card shots are
cropped to the card by readme.yaml (crop_padding 0); here their corners,
which still hold a little of the blurred backdrop, are masked to the card's
radius. Page colour, border and radius are dashboard.html's light tokens.

Run after capture.py and before shrink.py, so it reads the full-colour PNGs:

    /root/.venvs/em312/bin/python docs/screens/capture.py --shots docs/screens/readme.yaml
    python3 docs/screens/compose_readme.py [docs/images/readme]
    python3 docs/screens/shrink.py docs/images/readme

Needs Pillow (any python3 with PIL, as shrink.py).
"""
import re
import sys
from pathlib import Path

from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parents[2]
D = Path(sys.argv[1]) if len(sys.argv) > 1 else ROOT / "docs/images/readme"

GUTTER = 20        # CSS px: between the columns, between the two cards, round the edge
COLUMN_W = 450     # CSS px: hero.png is 3 x 20 + 2 x 450 = 960 CSS px wide
CARD_W = 900       # CSS px: the card's width at readme.yaml's viewports (dashboard.jsx)


def tokens() -> dict:
    """The light theme's --bg, --border and --radius-dialog."""
    css = (ROOT / "controller/static/dashboard.html").read_text()
    first = lambda name: re.search(rf"--{name}:\s*([^;]+);", css).group(1).strip()  # noqa: E731
    return {"bg": first("bg"), "border": first("border"),
            "radius": int(first("radius-dialog").removesuffix("px"))}


def rounded(im: Image.Image, radius: int) -> Image.Image:
    """A mask for im with rounded corners."""
    mask = Image.new("L", im.size, 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, im.width - 1, im.height - 1), radius, fill=255)
    return mask


def main() -> None:
    t = tokens()
    names = ("dashboard", "device-status", "device-activity")
    dash, status, activity = (Image.open(D / f"{n}.png").convert("RGB") for n in names)
    s = status.width / CARD_W                       # the device scale (2 by default)
    g, cw = round(GUTTER * s), round(COLUMN_W * s)
    fit = lambda im: im.resize((cw, round(im.height * cw / im.width)), Image.LANCZOS)  # noqa: E731
    dash, status, activity = fit(dash), fit(status), fit(activity)

    right_h = status.height + g + activity.height
    h = max(right_h, dash.height)
    canvas = Image.new("RGB", (3 * g + 2 * cw, 2 * g + h), t["bg"])
    draw = ImageDraw.Draw(canvas)

    # Left: the dashboard at the top of a panel the column's height, the rest
    # in its own page colour, one border round the lot.
    r = round(t["radius"] * s)
    panel = Image.new("RGB", (cw, h), t["bg"])
    panel.paste(dash, (0, 0))
    canvas.paste(panel, (g, g), rounded(panel, r))
    draw.rounded_rectangle((g, g, g + cw - 1, g + h - 1), r, outline=t["border"], width=max(1, round(s)))

    # Right: the two cards (centred, should this column be the shorter). Each
    # draws its own border; only its corners are masked, at its radius scaled.
    y = g + (h - right_h) // 2
    cr = round(t["radius"] * cw / CARD_W)
    for im in (status, activity):
        canvas.paste(im, (2 * g + cw, y), rounded(im, cr))
        y += im.height + g
    canvas.save(D / "hero.png", optimize=True)
    print(f"hero.png {canvas.width}x{canvas.height}")


if __name__ == "__main__":
    main()
