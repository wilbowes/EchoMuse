#!/usr/bin/env python3
"""Preview Markdown pages as GitHub renders them, before they reach main.

Each page goes through GitHub's own Markdown API (`gh api markdown`, gfm mode,
so alerts, <details> and tables come out as on github.com; the soft line
breaks gfm mode adds are removed, as a file view shows none), is wrapped
in github-markdown-css at GitHub's 980 px content width, and is screenshotted
by the same digest-pinned Playwright image the screenshot pipeline uses. Images
resolve against the page's own directory (any page in the repo, README included), so new screenshots show before they
are pushed.

    python3 docs/screens/gh_preview.py docs/device-card.md docs/fixing-problems.md
    # -> /tmp/gh-preview/<page>/part0.png, part1.png, ... (2000 px slices)

Needs `gh` signed in (the API call sends the page's text to GitHub, which is
fine for pages of this public repo), Docker, and Pillow for the slicing.
"""
import argparse, html, pathlib, re, subprocess, sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
CACHE = pathlib.Path.home() / ".cache/em-screens"
CSS_URL = "https://cdn.jsdelivr.net/npm/github-markdown-css@5.8.1/github-markdown-light.css"
sys.path.insert(0, str(ROOT / "docs/screens"))
from capture import PLAYWRIGHT_IMAGE, PLAYWRIGHT_DRIVER  # one pin for both tools

SHOT_JS = """
import { chromium } from '/drv/node_modules/playwright/index.mjs';
const [,, page, out] = process.argv;
const b = await chromium.launch();
const p = await b.newPage({ viewport: { width: 1012, height: 900 } });
await p.goto('file://' + page, { waitUntil: 'load' });
await (await p.$('article')).screenshot({ path: out });
await b.close();
"""


def css() -> str:
    path = CACHE / "css/github-markdown-light.css"
    if not path.exists():
        path.parent.mkdir(parents=True, exist_ok=True)
        subprocess.run(["curl", "-sfL", "-o", str(path), CSS_URL], check=True)
    return path.read_text()


def render(md: pathlib.Path) -> str:
    body = subprocess.run(["gh", "api", "markdown", "-f", "mode=gfm",
                           "-f", "context=wilbowes/EchoMuse", "-F", f"text=@{md}"],
                          check=True, capture_output=True, text=True).stdout
    # gfm mode (the only mode that renders [!WARNING] alerts) also turns every
    # soft line break into <br>, which a file view on github.com does not.
    # Undo that outside <pre>; our pages use no deliberate hard breaks.
    parts = re.split(r"(<pre.*?</pre>)", body, flags=re.S)
    body = "".join(p if p.startswith("<pre") else p.replace("<br>\n", "\n") for p in parts)
    return (f"<!doctype html><meta charset=utf-8><base href='file:///repo/{md.parent.relative_to(ROOT)}/'>"
            f"<title>{html.escape(md.name)}</title><style>{css()}"
            "body{margin:0;background:#fff}article{box-sizing:border-box;width:1012px;padding:16px}"
            "</style><article class='markdown-body'>" + body + "</article>")


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("pages", nargs="+", type=pathlib.Path)
    ap.add_argument("--out", type=pathlib.Path, default=pathlib.Path("/tmp/gh-preview"))
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    (args.out / "shot.mjs").write_text(SHOT_JS)
    for page in args.pages:
        md = page.resolve()
        name = md.stem
        (args.out / f"{name}.html").write_text(render(md))
        drv = CACHE / "driver"
        subprocess.run(["docker", "run", "--rm", "-v", f"{drv}:/drv", "-v", f"{args.out}:/out",
                        "-v", f"{ROOT}:/repo:ro", PLAYWRIGHT_IMAGE, "sh", "-c",
                        f"cd /drv && ( [ -d node_modules/playwright ] || npm install --no-save --silent "
                        f"{PLAYWRIGHT_DRIVER} ) && node /out/shot.mjs /out/{name}.html /out/{name}.png"],
                       check=True)
        from PIL import Image
        im = Image.open(args.out / f"{name}.png")
        d = args.out / name
        d.mkdir(exist_ok=True)
        for old in d.glob("part*.png"):
            old.unlink()
        n = (im.height + 1999) // 2000
        for i in range(n):
            im.crop((0, i * 2000, im.width, min(im.height, (i + 1) * 2000))).save(d / f"part{i}.png")
        print(f"{page}: {im.width}x{im.height}, {n} slices in {d}")


if __name__ == "__main__":
    main()
