#!/usr/bin/env python3
"""
Quick start screenshots, regenerated from code: boots the controller from this
tree with a demo fleet, drives the dashboard in headless Chromium and writes
PNGs with numbered callouts to docs/images/quickstart/.

    /root/.venvs/em312/bin/python docs/screens/capture.py            # every shot
    ... capture.py --only fleet-pending,device-config                  # some
    ... capture.py --theme dark --out /tmp/dark                        # dark copy
    ... capture.py --keep                                              # keep the work dir

Needs: Python with the controller's requirements (aiohttp, websockets, numpy,
pyyaml), Docker, and esbuild 0.20.2 (or npx). Nothing is exposed beyond
127.0.0.1: the controller, its mDNS and ESPHome listeners and the fake Echo
bridge all bind loopback (as controller/scenarios/harness.py), the browser
runs in the digest-pinned Playwright image on the host network, and the fake
Echo's shell runs in a container with no network at all.

How it runs, in order:
  1. vendor/ and dashboard.js: the vendored JS from controller/Dockerfile's
     pinned URLs (once), and this tree's dashboard.jsx compiled as the image
     compiles it. Both paths are gitignored.
  2. The controller (harness.Controller) on a fresh database, approval strict,
     release cache seeded so nothing waits on GitHub.
  3. Phase "setup": shots of the first-run page, before an admin exists.
  4. /api/setup with the bootstrap token from the log, then the demo fleet:
     "Office" approved and connected, a second Echo pending, a controller
     address in the fleet config (all demo values, see DEMO below).
  5. Phase "dashboard": everything else, including the wizard against the
     fake Echo (fake_echo/).
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.request
from dataclasses import dataclass
from pathlib import Path

import yaml

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
STATIC = ROOT / "controller/static"
sys.path.insert(0, str(ROOT / "controller/scenarios"))
sys.path.insert(0, str(HERE))

import harness  # noqa: E402  (controller/scenarios)
from fake_echo.device import Bridge, emos_build, server_binary  # noqa: E402

# The same image and digest as .github/workflows/ci.yml's
# dashboard-console-errors job, so the browser is the one CI checks with.
PLAYWRIGHT_IMAGE = ("mcr.microsoft.com/playwright:v1.63.0-noble@sha256:"
                    "eff16c30e6f3f4af0a03fa4b706120d5e9b0891c344a27d64559aff5900a4a27")
PLAYWRIGHT_DRIVER = "playwright@1.63.0"
DRIVER_CACHE = Path(os.environ.get("XDG_CACHE_HOME", Path.home() / ".cache")) / "em-screens/driver"

# Demo data, as docs/screens/quickstart-shots.md fixes it. No real serials,
# addresses, SSIDs or names (RFC 5737 addresses, locally administered BSSIDs).
DEMO = {
    "admin": ("admin", "quickstart-demo-password"),
    "echo": ("G090DEMO0000X0AB", "Kitchen", "192.0.2.23"),   # the one the wizard sets up
    "controller_ip": "192.0.2.10",                           # what the page is told
    "esphome_base": 16001,                                   # the add-on's default
    "ingress_path": "/api/hassio_ingress/demo-ingress-session",
}

# Phases, in the order they run, and what changes between them. A shot names
# its phase; every shot in a phase sees the same state.
PHASES = {
    "setup":          "first-run page, before any account exists (standalone origin)",
    "signed-out":     "the login page",
    "empty":          "signed in, no Echo yet",
    "wizard-failure": "the wizard against a fake Echo whose lk_a reads back empty (Escrow Boot Image fails)",
    "wizard":         "the wizard against a working fake Echo, start to finish",
    "pending":        "the Echo the wizard set up, registered and waiting for approval",
    "fleet":          "that Echo approved as Kitchen, connected over TLS, Home Assistant attached",
}

TARGET_KEYS = {"text", "button", "field", "tab", "selector"}
CALLOUT_KEYS = TARGET_KEYS | {"label", "nth", "exact", "box", "side", "show_label", "n"}
SHOT_KEYS = {"id", "title", "phase", "steps", "callouts", "crop", "crop_padding",
             "viewport", "labels", "protect", "insecure", "notes"}
STEP_VERBS = {"device", "settings", "tab", "click", "fill", "scroll_to", "scroll_top",
              "wait_for", "pause", "close", "wizard"}


def _target(sid: str, what: str, c: dict) -> dict:
    tk = [k for k in TARGET_KEYS if k in c]
    if len(tk) != 1:
        raise ShotError(f"shot {sid}: {what} needs exactly one of {sorted(TARGET_KEYS)} "
                        f"(has {tk or 'none'})")
    return {k: c[k] for k in (*tk, "nth", "exact") if k in c}


def log(msg: str) -> None:
    print(msg, flush=True)


# ── The shot list ────────────────────────────────────────────────────────────

class ShotError(Exception):
    pass


def load_shots(path: Path, only: set[str] | None) -> tuple[dict, list[dict]]:
    """Read and check the shot list, so a typo fails here, naming the shot,
    before anything boots."""
    doc = yaml.safe_load(path.read_text())
    d = doc.get("defaults", {})
    defaults = {"viewport": {"width": 1280, "height": 860, **(d.get("viewport") or {})},
                "crop_padding": d.get("crop_padding", 16), "labels": d.get("labels", True)}
    shots, seen = [], set()
    for raw in doc.get("shots", []):
        sid = raw.get("id")
        if not sid or not re.fullmatch(r"[a-z0-9][a-z0-9-]*", str(sid)):
            raise ShotError(f"shot {sid!r}: id must be lower-case letters, digits and dashes")
        if sid in seen:
            raise ShotError(f"shot {sid}: id used twice")
        seen.add(sid)
        if bad := set(raw) - SHOT_KEYS:
            raise ShotError(f"shot {sid}: unknown key(s) {sorted(bad)}; known: {sorted(SHOT_KEYS)}")
        steps = []
        for s in raw.get("steps") or []:
            s = {s: True} if isinstance(s, str) else s
            if not isinstance(s, dict) or len(s) != 1 or next(iter(s)) not in STEP_VERBS:
                raise ShotError(f"shot {sid}: step {s!r} is not one of {sorted(STEP_VERBS)}")
            steps.append(s)
        callouts = []
        for i, c in enumerate(raw.get("callouts") or [], 1):
            if not isinstance(c, dict) or "label" not in c:
                raise ShotError(f"shot {sid}: callout {i} needs a label")
            if bad := set(c) - CALLOUT_KEYS:
                raise ShotError(f"shot {sid}: callout {i} has unknown key(s) {sorted(bad)}")
            target = _target(sid, f"callout {i}", c)
            callouts.append({"label": str(c["label"]), "target": target, "n": c.get("n", i),
                             "box": c.get("box", True), "side": c.get("side", "left"),
                             "show_label": c.get("show_label", raw.get("labels", defaults["labels"]))})
        phase = raw.get("phase", "fleet")
        if phase not in PHASES:
            raise ShotError(f"shot {sid}: phase must be one of {list(PHASES)}")
        protect = [_target(sid, f"protect {i}", p if isinstance(p, dict) else {"text": p})
                   for i, p in enumerate(raw.get("protect") or [], 1)]
        shots.append({"id": sid, "title": raw.get("title", ""), "phase": phase,
                      "insecure": bool(raw.get("insecure", False)), "protect": protect,
                      "steps": steps, "callouts": callouts, "crop": raw.get("crop"),
                      "crop_padding": raw.get("crop_padding", defaults["crop_padding"]),
                      "viewport": {**defaults["viewport"], **(raw.get("viewport") or {})}})
    if only:
        missing = only - {s["id"] for s in shots}
        if missing:
            raise ShotError(f"--only names shots not in the list: {sorted(missing)}")
        # A wizard shot needs the wizard shots before it: the wizard cannot
        # skip steps.
        keep = []
        for s in shots:
            if s["id"] in only:
                keep.append(s)
        shots = keep
    return defaults, shots


# ── Static assets ────────────────────────────────────────────────────────────

def prepare_static() -> None:
    """vendor/ from the URLs controller/Dockerfile pins (the image's own
    list, read rather than copied, so the two cannot drift), then this tree's
    dashboard.jsx compiled with the image's esbuild flags."""
    dockerfile = (ROOT / "controller/Dockerfile").read_text()
    pairs = re.findall(r"-o /app/static/vendor/(\S+) \\\s*\n\s*\"?(https://[^\s\"]+)\"?", dockerfile)
    if not pairs:
        raise SystemExit("controller/Dockerfile: could not find the vendored JS URLs")
    for name, url in pairs:
        dst = STATIC / "vendor" / name
        if dst.exists() and dst.stat().st_size:
            continue
        dst.parent.mkdir(parents=True, exist_ok=True)
        log(f"vendor: {name}")
        req = urllib.request.Request(url, headers={"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) "
                                                   "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"})
        with urllib.request.urlopen(req, timeout=60) as r:
            dst.write_bytes(r.read())
    m = re.search(r"esbuild /app/static/dashboard.jsx(.*?)--outfile", dockerfile, re.S)
    flags = re.findall(r"--\S+", m.group(1)) if m else []
    if "--jsx-factory=React.createElement" not in flags:
        raise SystemExit("controller/Dockerfile: could not read the esbuild flags")
    esbuild = shutil.which("esbuild")
    ver = subprocess.run([esbuild, "--version"], capture_output=True, text=True).stdout.strip() if esbuild else ""
    cmd = [esbuild] if ver == "0.20.2" else ["npx", "-y", "esbuild@0.20.2"]
    subprocess.run([*cmd, str(STATIC / "dashboard.jsx"), *flags,
                    f"--outfile={STATIC / 'dashboard.js'}", "--log-level=warning"], check=True)


# ── Versions ─────────────────────────────────────────────────────────────────

def latest_tag(pattern: str, fallback: str) -> str:
    tags = subprocess.run(["git", "tag", "-l", pattern], cwd=ROOT, capture_output=True,
                          text=True).stdout.split()
    ga = [t for t in tags if "-" not in t.split("v", 1)[-1]]
    key = lambda t: tuple(int(x) for x in re.findall(r"\d+", t))  # noqa: E731
    return max(ga, key=key) if ga else fallback


# ── The demo Echo ────────────────────────────────────────────────────────────

@dataclass
class DemoEcho(harness.FakeEcho):
    """harness.FakeEcho as a provisioned Echo: registers from a demo address,
    can be held as pending (one register, answered `pending`, as the firmware
    sees it), and dials the TLS port with the CA and token the wizard
    installed, as the firmware does once /data/local/etc/echomuse has them."""
    ip: str = "192.0.2.23"
    ca: Path | None = None
    token: str | None = None
    tls_port: int = 0

    def _register(self) -> str:
        return json.dumps({
            "type": "register", "device_id": self.device_id, "ip": self.ip,
            "version": self.version, "capabilities": self.capabilities,
            "board": "biscuit", "base_os": "emos"})

    def _dial(self, path: str):
        import ssl
        import websockets
        if self.ca:
            ctx = ssl.create_default_context(cafile=str(self.ca))
            return websockets.connect(f"wss://127.0.0.1:{self.tls_port}{path}", ssl=ctx,
                                      server_hostname="echomuse-controller", max_size=None,
                                      additional_headers={"X-EM-Token": self.token})
        return websockets.connect(f"ws://127.0.0.1:{self.controller.port}{path}", max_size=None)

    async def register_pending(self) -> None:
        async with self._dial("/control") as ws:
            await ws.send(self._register())
            reply = json.loads(await asyncio.wait_for(ws.recv(), 10))
            assert reply.get("type") == "pending", f"{self.device_id}: expected pending, got {reply}"

    async def connect(self) -> None:
        self._ctl = await self._dial("/control")
        await self._ctl.send(self._register())
        ack = json.loads(await asyncio.wait_for(self._ctl.recv(), 10))
        assert ack.get("type") == "ack", f"not admitted: {ack}"
        self.features = ack.get("features", [])
        self._data = await self._dial("/data")
        await self._data.send(json.dumps({"type": "identify", "device_id": self.device_id}))
        self._tasks = [asyncio.create_task(self._read_control()),
                       asyncio.create_task(self._read_data(self._data))]
        # What firmware with its wake word assets in place reports when
        # owwOnDevice is on (the default): listening on the Echo itself.
        await self.send({"type": "listen_state", "state": "local"})
        # One stats report, so the Status tab shows a healthy Echo rather
        # than "waiting for device stats".
        await self.send({"type": "stats", "cpuPct": 14, "memUsedMb": 212, "memTotalMb": 487,
                         "storageUsedMb": 96, "storageTotalMb": 1180,
                         "wifiRssi": -52, "wifiSsid": "HomeNet", "wifiFreqMhz": 5180,
                         "wifiBssid": "02:00:5e:10:00:01", "linkSpeedMbps": 72,
                         "cpuTempC": 41, "maxTempC": 43, "coresOnline": 4, "coresTotal": 4})


async def api(base: str, path: str, token: str | None = None, method: str = "GET", body=None):
    import aiohttp
    headers = {"Authorization": f"Bearer {token}"} if token else {}
    async with aiohttp.ClientSession() as s:
        async with s.request(method, base + path, json=body, headers=headers) as r:
            text = await r.text()
            try:
                data = json.loads(text)
            except ValueError:
                data = text
            if r.status >= 400:
                raise RuntimeError(f"{method} {path}: {r.status} {text[:300]}")
            return data


def bootstrap_token(log_text: str) -> str:
    # The same two-line box CI reads (ci.yml, dashboard-console-errors).
    token = "".join(re.findall(r"│\s+([0-9a-f]{32})\s+│", log_text))
    if len(token) != 64:
        raise RuntimeError("no bootstrap token in the controller log")
    return token


def seed_release_cache(db_path: Path, device_ver: str) -> None:
    """As ci.yml does: the release endpoints answer from the database for the
    hour instead of asking GitHub."""
    con = sqlite3.connect(db_path)
    with con:
        con.executemany("INSERT OR REPLACE INTO system_config (key, value) VALUES (?, ?)", [
            ("latest_version", device_ver),
            ("latest_binary_url", f"https://github.com/wilbowes/EchoMuse/releases/download/{device_ver}/server"),
            ("latest_notes", "Demo release notes."),
            ("last_update_check", str(time.time()))])
    con.close()


# ── The browser ──────────────────────────────────────────────────────────────

def run_browser(phase: str, shots: list[dict], cfg: dict, work: Path, out: Path) -> bool:
    if not shots:
        return True
    DRIVER_CACHE.mkdir(parents=True, exist_ok=True)
    conf = {**cfg, "phase": phase, "shots": shots, "signedIn": phase not in ("setup", "signed-out"),
            "out": "/out", "debugDir": "/work/debug", "screensDir": "/screens"}
    (work / f"shots-{phase}.json").write_text(json.dumps(conf, indent=1))
    log(f"phase {phase}: {len(shots)} shot(s)")
    # The driver is installed once into a cache outside the repo and no
    # browser is downloaded: the image's Chromium is the pinned one.
    script = (f"cd /drv && ( [ -d node_modules/playwright ] || npm install --no-save --silent {PLAYWRIGHT_DRIVER} ) "
              f"&& cp /screens/shoot.mjs /drv/shoot.mjs && node /drv/shoot.mjs /work/shots-{phase}.json")
    r = subprocess.run(
        ["docker", "run", "--rm", "--network", "host", "--cpus", "4", "--cpu-shares", "128",
         "--ipc", "host", "-v", f"{HERE}:/screens:ro", "-v", f"{work}:/work", "-v", f"{out}:/out",
         "-v", f"{DRIVER_CACHE}:/drv", PLAYWRIGHT_IMAGE, "bash", "-lc", script])
    return r.returncode == 0


# ── The run ──────────────────────────────────────────────────────────────────

def _bindable_range(base: int) -> bool:
    return all(harness._bindable(base + o) for o in harness.SATELLITE_SPAN)


def paired_firmware() -> str:
    """The device firmware main's controller pairs with: the top entry of
    controller-ea/CHANGELOG.md says "Pair with firmware vX.Y.Z-ea.N", and the
    GA beside v2.28.0 is that without -ea.N (v2.20.0 today). The dashboard's
    Latest Release tile and the Echo show it, so the screens agree with the
    header's controller version. Falls back to the newest GA v* tag."""
    m = re.search(r"Pair with firmware (v\d+\.\d+\.\d+)", (ROOT / "controller-ea/CHANGELOG.md").read_text())
    return m.group(1) if m else latest_tag("v*", "v0.0.0")


def default_controller_version() -> str:
    """What main is about to release: controller-ea/config.yaml's version
    without its -ea.N (2.28.0-ea.3 -> v2.28.0). The guide describes main, and
    a git-describe string would put an update banner on every shot."""
    m = re.search(r'^version:\s*"?([0-9]+\.[0-9]+\.[0-9]+)', (ROOT / "controller-ea/config.yaml").read_text(), re.M)
    return f"v{m.group(1)}" if m else latest_tag("controller-v*", "dev").removeprefix("controller-")


async def main(args) -> int:
    t0 = time.monotonic()
    defaults, shots = load_shots(Path(args.shots), set(args.only.split(",")) if args.only else None)
    out = Path(args.out).resolve()
    out.mkdir(parents=True, exist_ok=True)
    work = Path(tempfile.mkdtemp(prefix="em-screens-", dir=args.workdir))
    (work / "debug").mkdir()
    log(f"work dir: {work}")

    prepare_static()
    device_ver = args.firmware_version or paired_firmware()
    server_binary(work / "assets/server", device_ver)
    emos = emos_build(work / "assets/emos.img")

    ctl_ver = args.controller_version or default_controller_version()
    env = {"EM_CONTROLLER_VERSION": ctl_ver}
    if _bindable_range(DEMO["esphome_base"]):
        env["EM_ESPHOME_PORT_BASE"] = str(DEMO["esphome_base"])
    else:
        log(f"note: ports {DEMO['esphome_base']}+ are taken here; the ESPHome port shown will differ")
    (work / "controller").mkdir()
    ctl = harness.Controller(work / "controller", DEVICE_APPROVAL="strict", **env)
    serial, label, echo_ip = DEMO["echo"]
    echo: DemoEcho | None = None
    ha = None
    bridge = None
    ok = True
    pending_registered = False
    try:
        await ctl.start()
        # harness.start admits every Echo; the guide's flow is approval.
        ctl.execute("UPDATE system_config SET value = 'strict' WHERE key = 'device_approval'")
        seed_release_cache(ctl.db_path, device_ver)
        base = f"http://127.0.0.1:{ctl.api_port}"
        boot = bootstrap_token(ctl.log())

        async def echo_joined_wifi():
            # The fake emOS joined WiFi: the Echo starts EchoMuse and
            # registers, held as pending — what the wizard's last step waits for.
            nonlocal pending_registered
            await asyncio.sleep(1.5)
            await DemoEcho(ctl, device_id=serial, ip=echo_ip, version=device_ver).register_pending()
            pending_registered = True

        bridge = Bridge(work, serial, on_wifi_joined=echo_joined_wifi)
        bridge.build()
        bridge.start_sandbox()
        await bridge.serve(harness.free_port("fake Echo bridge"))

        cfg = {"base": base, "token": None, "theme": args.theme, "scale": args.scale,
               "defaults": defaults, "bridge": f"http://127.0.0.1:{bridge.port}",
               "wizardSerial": serial, "host": args.host,
               "ingressPath": DEMO["ingress_path"], "controllerIp": DEMO["controller_ip"],
               "firmwareVersion": device_ver,
               "assets": {"server": "/work/assets/server", "serverVersion": device_ver,
                          "emos": "/work/assets/emos.img", "emosMd5": emos["md5"],
                          "emosInfo": emos["info"]}}
        by_phase = {p: [s for s in shots if s["phase"] == p] for p in PHASES}

        async def phase(name: str) -> None:
            nonlocal ok
            ok = await asyncio.to_thread(run_browser, name, by_phase[name], cfg, work, out) and ok

        await phase("setup")
        user, pw = DEMO["admin"]
        cfg["token"] = (await api(base, "/api/setup", method="POST",
                                  body={"token": boot, "username": user, "password": pw}))["token"]
        session = cfg["token"]
        await phase("signed-out")
        await phase("empty")
        if by_phase["wizard-failure"]:
            bridge.build(fail="escrow_lk_unreadable")
            await phase("wizard-failure")
            bridge.build()
        await phase("wizard")

        later = by_phase["pending"] or by_phase["fleet"]
        if later and not pending_registered:
            # The wizard shots were not run (--only): register as they would have.
            await DemoEcho(ctl, device_id=serial, ip=echo_ip, version=device_ver).register_pending()
        await phase("pending")

        if by_phase["fleet"]:
            await api(base, f"/api/devices/{serial}/approve", session, "POST", {"label": label})
            # The credentials the wizard installed on the fake Echo's /data,
            # or fresh ones when the wizard did not run.
            creds_dir = bridge.roots / "twrp/data/local/etc/echomuse"
            if not (creds_dir / "token").exists():
                c = await api(base, "/api/provision/tls_credentials", session, "POST", {"device_id": serial})
                creds_dir.mkdir(parents=True, exist_ok=True)
                (creds_dir / "ca.pem").write_text(c["ca_pem"])
                (creds_dir / "token").write_text(c["token"])
            echo = DemoEcho(ctl, device_id=serial, ip=echo_ip, version=device_ver,
                            ca=creds_dir / "ca.pem", token=(creds_dir / "token").read_text().strip(),
                            tls_port=int(ctl.env["SERVER_TLS_PORT"]))
            await echo.connect()
            port = await harness.wait_for(lambda: ctl.esphome_port(serial), 10, "an ESPHome port")
            ha = harness.FakeHA(port)
            for _ in range(50):
                try:
                    await ha.connect()
                    break
                except Exception:
                    await asyncio.sleep(0.2)
            else:
                log(f"note: Home Assistant (fake) could not attach on {port}")
                ha = None
            await asyncio.sleep(1.0)
            await phase("fleet")
    finally:
        if ha:
            await ha.disconnect()
        if echo:
            await echo.close()
        if bridge:
            await bridge.close()
        ctl.stop()
        if "Traceback" in ctl.log():
            log(f"note: the controller logged a traceback — {work / 'controller/controller.log'}")

    log(f"{'done' if ok else 'FAILED'} in {time.monotonic() - t0:.0f}s; images in {out}")
    if ok and not args.keep:
        shutil.rmtree(work, ignore_errors=True)
    else:
        log(f"kept {work} (debug/ holds failed-shot screenshots and the wizard's commands; "
            f"fake-echo.log every command the fake Echo ran)")
    return 0 if ok else 1


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--shots", default=str(HERE / "shots.yaml"))
    ap.add_argument("--out", default=str(ROOT / "docs/images/quickstart"))
    ap.add_argument("--only", help="comma-separated shot ids")
    ap.add_argument("--theme", choices=("light", "dark"), default="light")
    ap.add_argument("--scale", type=float, default=2, help="device scale factor (default 2)")
    ap.add_argument("--keep", action="store_true", help="keep the work dir even on success")
    ap.add_argument("--workdir", help="parent for the work dir (default: system temp)")
    ap.add_argument("--controller-version",
                    help="EM_CONTROLLER_VERSION to show (default: controller-ea/config.yaml's version without -ea.N)")
    ap.add_argument("--firmware-version",
                    help="Echo firmware to show (default: what controller-ea/CHANGELOG.md pairs with, without -ea.N)")
    ap.add_argument("--host", choices=("home-assistant", "standalone"), default="home-assistant",
                    help="how the dashboard is opened: through a stand-in for Home Assistant's "
                         "ingress (default, as the guide describes), or at the controller's own port")
    args = ap.parse_args()
    # A live service shares this CPU: everything this starts inherits the nice.
    os.nice(19)
    sys.exit(asyncio.run(main(args)))
