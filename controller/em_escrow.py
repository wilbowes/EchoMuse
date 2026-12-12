"""
em_escrow.py — which Echo each escrowed boot image belongs to (#1345)
=====================================================================

The provisioning wizard reads an Echo's boot partition before it writes
anything and hands the operator a copy (`echomuse-stock-boot-*.img`,
`echomuse-boot-before-patch-*.img`). "Restore escrowed boot image" will write
a chosen copy back. Two Dots of one model on one FireOS build produce
byte-identical images, so a name or a guess cannot say which file is whose;
the content can.

At escrow the wizard records (serial, md5, size, kind) here. At a restore
from a file it asks `check(serial, md5)`:

  match      the md5 was escrowed from this serial (any earlier run too);
             identical twins pass, because the same bytes ARE that Echo's.
  foreign    this serial has records and none is this md5: refuse. `owner`
             is the last four of a serial that did escrow it, if any.
  no_record  nothing recorded for this serial (another controller, a copy
             made before this existed): the wizard falls back to comparing
             the image's header with the partition, and asks.

No image is kept, only digests: a few hundred bytes per Echo, in
`boot_escrows.json` beside the DB. Serials are stored whole (they are the
device identity, `devices.id`), and never leave the controller.

Pure stdlib; no aiohttp, no db.
"""

from __future__ import annotations

import json
import os
import re
import time
from pathlib import Path

RECORDS_FILE = "boot_escrows.json"
KEEP_PER_SERIAL = 8  # re-runs append (stock, then an emOS read); oldest go
_SERIAL = re.compile(r"^[A-Za-z0-9]{6,32}$")
_MD5 = re.compile(r"^[0-9a-f]{32}$")
KINDS = ("stock", "before-patch")


def records_path(db_path: str | None = None) -> Path:
    """`boot_escrows.json` beside the SQLite DB (DB_PATH, as em_oww_models)."""
    if db_path is None:
        db_path = os.environ.get("DB_PATH", "echomuse.db")
    return Path(db_path).resolve().parent / RECORDS_FILE


def clean_serial(s) -> str | None:
    return s if isinstance(s, str) and _SERIAL.match(s) else None


def clean_md5(s) -> str | None:
    if not isinstance(s, str):
        return None
    s = s.lower()
    return s if _MD5.match(s) else None


def _load(path: Path) -> dict:
    try:
        d = json.loads(path.read_text())
    except (OSError, ValueError):
        return {}
    return d if isinstance(d, dict) else {}


def record(path: Path, serial: str, md5: str, size: int, kind: str,
           now: float | None = None) -> None:
    """Add one escrow. A repeat of a known md5 moves it to newest."""
    serial, md5 = clean_serial(serial), clean_md5(md5)
    if not serial or not md5:
        raise ValueError("serial or md5 malformed")
    if kind not in KINDS:
        raise ValueError(f"kind must be one of {KINDS}")
    if not isinstance(size, int) or isinstance(size, bool) or size <= 0:
        raise ValueError("size must be a positive integer")
    d = _load(path)
    rows = [r for r in d.get(serial, []) if isinstance(r, dict) and r.get("md5") != md5]
    rows.append({"md5": md5, "size": size, "kind": kind,
                 "at": int(now if now is not None else time.time())})
    d[serial] = rows[-KEEP_PER_SERIAL:]
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(".part")
    tmp.write_text(json.dumps(d, indent=1, sort_keys=True))
    os.replace(tmp, path)


def check(path: Path, serial: str | None, md5: str) -> dict:
    """{"verdict": match|foreign|no_record, "owner": last four or None}."""
    md5 = clean_md5(md5)
    if not md5:
        raise ValueError("md5 malformed")
    serial = clean_serial(serial)
    d = _load(path)
    mine = [r for r in d.get(serial, []) if isinstance(r, dict)] if serial else []
    if any(r.get("md5") == md5 for r in mine):
        return {"verdict": "match", "owner": serial[-4:]}
    owner = next((s[-4:] for s, rows in sorted(d.items())
                  if s != serial and isinstance(rows, list)
                  and any(isinstance(r, dict) and r.get("md5") == md5 for r in rows)), None)
    return {"verdict": "foreign" if mine else "no_record", "owner": owner}
