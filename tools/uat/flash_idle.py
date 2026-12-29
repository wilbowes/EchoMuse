"""
Release UAT: does an Echo left alone leave its flash alone?

    python flash_idle.py SERIAL [SERIAL ...] [--minutes 30] [--out flash.json]

Reads the kernel's own count of writes to the eMMC, waits, and reads it again.
Leave the Echoes alone meanwhile: no wakes, music, settings or updates. Reading
the count writes nothing.

Why (2026-12-29): each stats tick ran Android's wpa_cli, which makes and
deletes a file in /data/misc/wifi/sockets. An Echo on the 64-bit emOS image
made about 490 writes an hour doing nothing, for months, with every other check
green. Idle emOS Echoes without that fault made none in 18 minutes.

Over the limit is a FAIL, and the report lists what changed under /data. Look
at the FOLDERS as well as the files: that file was always gone again, and only
its folder's time showed it.

FireOS has no limit yet. Android writes by itself (VVV: about 1,700 an hour,
2026-12-29), so its result is "measured", never a pass. Sending each command to
a FireOS Echo also writes a small script file, which is in its count.
"""

from __future__ import annotations

import argparse
import json
import sys
import time

# Writes an hour, by base OS. An idle emOS Echo makes none; the allowance is
# for a DHCP renewal or a volume press.
LIMIT_PER_HOUR = {"emos": 20}
MIN_MINUTES = 20   # shorter, and one renewal is over the limit

# Nothing but the shell and cat: FireOS 5's toolbox has no cut or head.
READ = ('read u rest < /proc/uptime; echo "FLASH $(cat /proc/sys/kernel/random/boot_id)'
        ' ${u%%.*} $(cat /sys/block/mmcblk0/stat)"')


def parse(out: str) -> dict:
    """The READ line as {boot, up, writes, kb}. Kernel block statistics:
    field 5 is completed writes, field 7 the 512-byte sectors written."""
    for line in out.splitlines():
        f = line.split()
        if len(f) >= 10 and f[0] == "FLASH" and all(x.isdigit() for x in f[2:10]):
            return {"boot": f[1], "up": int(f[2]), "writes": int(f[7]), "kb": int(f[9]) // 2}
    raise ValueError("the Echo did not give its write count")


def verdict(before: dict, after: dict, base: str) -> dict:
    """{result, writes, kb, minutes, per_hour, limit}. Time is the Echo's own."""
    limit = LIMIT_PER_HOUR.get(base)
    minutes = (after["up"] - before["up"]) / 60
    if after["boot"] != before["boot"] or minutes <= 0:
        return {"result": "inconclusive", "detail": "the Echo restarted", "limit": limit}
    writes = after["writes"] - before["writes"]
    r = {"writes": writes, "kb": after["kb"] - before["kb"], "minutes": round(minutes, 1),
         "per_hour": round(writes * 60 / minutes, 1), "limit": limit}
    if limit is None:
        return {"result": "measured", **r}
    if r["per_hour"] > limit:
        return {"result": "FAIL", **r}
    if minutes < MIN_MINUTES:
        return {"result": "inconclusive", "detail": f"under {MIN_MINUTES} minutes", **r}
    return {"result": "pass", **r}


def changed(echo, minutes: float) -> list[str]:
    """Files and folders under /data that changed during the run. After the
    last reading: listing a folder can itself write its access time."""
    out = echo.run(f"find /data -xdev -mmin -{int(minutes) + 1} 2>/dev/null", timeout=60)
    return sorted({l.strip() for l in out.splitlines() if l.startswith("/data")})[:40]


def check(echoes: dict, minutes: float, sleep=time.sleep, say=print) -> dict:
    """echoes: {serial: rig.Echo}. -> {serial: verdict}"""
    before = {s: parse(e.run(READ)) for s, e in echoes.items()}
    say(f"{len(before)} Echo(es) read. Leave them alone for {minutes:g} minutes.")
    sleep(minutes * 60)
    after = {s: parse(e.run(READ)) for s, e in echoes.items()}
    results = {}
    for s, e in echoes.items():
        r = {"base": e.base, **verdict(before[s], after[s], e.base)}
        if r["result"] in ("FAIL", "measured") and r["writes"]:
            r["changed"] = changed(e, r["minutes"])
        results[s] = r
    return results


def line(serial: str, r: dict) -> str:
    text = f"…{serial[-4:]} ({r['base']}): {r['result']}"
    if "per_hour" in r:
        text += f", {r['writes']} writes ({r['kb']} KB) in {r['minutes']} min = {r['per_hour']:g} an hour"
        text += f", limit {r['limit']}" if r["limit"] is not None else ", no limit set for this base"
    if r.get("detail"):
        text += f" ({r['detail']})"
    return "\n".join([text, *(f"    changed: {p}" for p in r.get("changed", []))])


def main() -> int:
    import rig
    ap = argparse.ArgumentParser(description=__doc__.strip().split("\n")[0])
    ap.add_argument("serial", nargs="+")
    ap.add_argument("--minutes", type=float, default=30)
    ap.add_argument("--out", default="flash.json")
    a = ap.parse_args()
    echoes = {s: rig.Echo(s) for s in a.serial}
    try:
        results = check(echoes, a.minutes)
    finally:
        for e in echoes.values():
            e.close()
    with open(a.out, "w") as f:
        json.dump(results, f, indent=1)
    for s, r in results.items():
        print(line(s, r))
    return 1 if any(r["result"] in ("FAIL", "inconclusive") for r in results.values()) else 0


if __name__ == "__main__":
    sys.exit(main())
