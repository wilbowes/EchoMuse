"""Shrink the rendered screenshots before committing them: 256-colour palette,
no dithering. Flat UI survives it unchanged to the eye and the set drops from
~8 MB to ~2.7 MB, which matters because every re-render is a new copy in git
history. Needs Pillow (not in the controller venv; any python3 with PIL).

    python3 docs/screens/shrink.py [docs/images/quickstart]
"""
import glob
import os
import sys

from PIL import Image

d = sys.argv[1] if len(sys.argv) > 1 else "docs/images/quickstart"
before = after = 0
for p in sorted(glob.glob(os.path.join(d, "*.png"))):
    before += os.path.getsize(p)
    im = Image.open(p)
    if im.mode != "P":
        im = im.convert("RGB").quantize(colors=256, method=Image.Quantize.MEDIANCUT,
                                        dither=Image.Dither.NONE)
    im.save(p, optimize=True)
    after += os.path.getsize(p)
print(f"{before // 1024} KB -> {after // 1024} KB")
