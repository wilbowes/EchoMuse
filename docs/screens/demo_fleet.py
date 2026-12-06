"""
The device card guide's demo fleet (`demo: device-card` in a shot list),
as docs/screens/device-card-shots.md fixes it.

capture.py has already approved Kitchen, connected it over TLS (with
kitchen_extras below) and attached a stand-in for Home Assistant. seed() adds
the rest, through the code paths a real fleet uses wherever there is one:

  - Bedroom and Lounge: registered, approved by the admin API, given TLS
    credentials by /api/provision/tls_credentials and connected over wss,
    each with Home Assistant attached.
  - Kitchen's boot health (eMMC wear, boot reason) and 64-bit kernel ride its
    register message; its stats repeat every 20 s, as the firmware's do, so
    the link quality strip gets real (loopback, so 0% loss) minutes.
  - Kitchen's Config: Playback scoped to Device through the device config
    API, as the dashboard's Push config does.
  - Kitchen's Activity: real voice turns (FakeEcho.wake into the controller,
    answered by FakeHA's pipeline): a reply with two underruns, a reply cut
    off by a barge and the turn that cut it, a button press, a false wake
    that ends on the controller's no-speech timeout, and a plain answer. The
    listen state stays `local` (the default), so Near-misses reads "—", as
    users see it.
  - Kitchen's Logs: `log` messages from the Echo, as the firmware sends them.

Database writes, where no code path gets there without hardware or time:
  - one timeline (_retime): the turns spread over the afternoon (they take
    seconds, and rows all stamped the same minute read as fake), Kitchen's
    log lines moved with them, its first-seen and boot times before them;
  - Kitchen's rollback slot (firmware_previous: only a real OTA sets it);
  - each Echo's emOS version, and the newest emOS release, both the newest
    GA emos-v* tag (read over the device shell on a real Echo).

A shot list's `demo_options:` changes this (OPTIONS, all off by default):
  - bluetooth: true: Kitchen's Bluetooth proxy on, pushed as its Config's
    06 Bluetooth section through the device config API (as Push config
    sends it), Home Assistant's Bluetooth client attached to the proxy port
    and subscribed to raw adverts (aioesphomeapi, as HA's ESPHome
    integration does), and Kitchen scanning: advert batches on the data
    plane as frame 0x06 (data.go, SendBleAdverts) and its scanner stats
    (bluetooth.Stats) on every stats report.
  - turns: day: Kitchen's turns as a day of ordinary use (DAY_TURNS, at
    fixed clock times, the newest the latest such time 20 minutes or more
    before the shots): all answered but the reply a barge-in cut off, no
    underruns, no false wake.
  - kitchen_firmware: paired: Kitchen on the paired firmware like the
    others, so no update is waiting (capture.py reads this).

All values are invented: obviously fake serials, RFC 5737 addresses,
locally administered BLE addresses.
"""

from __future__ import annotations

import asyncio
import re
import subprocess
import time
from pathlib import Path

import harness  # controller/scenarios

OPTIONS = {"bluetooth": (True, False), "turns": ("card", "day"), "kitchen_firmware": ("older", "paired")}


def check_options(opts: dict) -> str | None:
    """What is wrong with a shot list's demo_options, or None."""
    for k, v in (opts or {}).items():
        if k not in OPTIONS:
            return f"unknown option {k!r}; known: {sorted(OPTIONS)}"
        if v not in OPTIONS[k]:
            return f"{k} must be one of {list(OPTIONS[k])}"
    return None

ROOT = Path(__file__).resolve().parents[2]
KITCHEN_IP = "192.0.2.21"

OTHERS = [  # serial, label, address, stats that differ from the defaults
    ("G090DEMO0000X0CD", "Bedroom", "192.0.2.22", {"wifiRssi": -61, "cpuPct": 9, "cpuTempC": 33, "maxTempC": 34}),
    ("G090DEMO0000X0EF", "Lounge",  "192.0.2.23", {"wifiRssi": -47, "cpuPct": 11, "cpuTempC": 34, "maxTempC": 35}),
]

# Stats and register fields as the shot list fixes them.
KITCHEN_STATS = {"cpuPct": 27, "coresOnline": 2, "coresTotal": 4, "wifiRssi": -55,
                 "wifiFreqMhz": 5180, "cpuTempC": 33.5, "maxTempC": 35}
# A Dot 2 on emOS runs FireOS 5's 64-bit 3.18.19 kernel; the 32-bit server
# is told "armv8l" by it (dashboard.jsx, _archShort).
REGISTER_64BIT = {"kernel_arch": "armv8l", "kernel_release": "3.18.19"}
# What current firmware announces on a Dot 2 (control.go, capabilities()):
# the fixed list, plus mic, stock_sound (biscuit has a Voicing) and thermal
# (it has a thermal zone). Not ssh (only an image with tinysshd), not
# ambient_light (no sensor on a Dot 2).
CAPS = ["speaker", "leds", "led_anim", "buttons", "oww_shadow", "oww_trigger", "button_hold",
        "audio_mix", "aec_hw_ref", "oww_local_only", "output_chain", "wake_cue", "volume_cue",
        "remote_volume_arc", "response_level", "wake_mic", "pairing", "wake_word_off", "sendspin",
        "identify_ring", "ble_connect", "mic", "stock_sound", "thermal"]

# The on-device wake word files (em_oww_assets.desired_assets): the vendored
# runtime, the shared feature models from the openwakeword package, and the
# four stock classifiers. This run has neither the image's runtime nor the
# package, so it gets placeholder files in their places (EM_OWW_RUNTIME_DIR,
# and a stand-in `openwakeword` on the controller's PYTHONPATH, which the
# controller only locates and never imports while every Echo listens on
# itself), and each Echo's shell reports holding the same files: the
# Updates tab's On-device wake word panel then reads Installed through its
# real code.
RUNTIME_FILES = ("libonnxruntime.so", "silero_vad.onnx", "embedding_stream.onnx")
PACKAGE_MODELS = ("melspectrogram.onnx", "embedding_model.onnx", "hey_jarvis_v0.1.onnx",
                  "alexa_v0.1.onnx", "hey_mycroft_v0.1.onnx", "hey_rhasspy_v0.1.onnx")
OWW_DIR = "/data/local/share/echomuse/oww"      # em_oww_assets.DEVICE_DIR
_assets: dict[str, str] = {}                    # name -> md5


def controller_env(work: Path) -> dict:
    """The controller's environment for this demo: the placeholder assets."""
    import hashlib
    rt = work / "oww/runtime"
    pkg = work / "oww/pkg"
    models = pkg / "openwakeword/resources/models"
    rt.mkdir(parents=True, exist_ok=True)
    models.mkdir(parents=True, exist_ok=True)
    (pkg / "openwakeword/__init__.py").write_text("# stand-in, located only (docs/screens/demo_fleet.py)\n")
    for d, names in ((rt, RUNTIME_FILES), (models, PACKAGE_MODELS)):
        for name in names:
            body = f"docs screenshot placeholder: {name}\n".encode()
            (d / name).write_bytes(body)
            _assets[name] = hashlib.md5(body).hexdigest()
    return {"EM_OWW_RUNTIME_DIR": str(rt), "PYTHONPATH": str(pkg)}


def shell_answer(cmd: str) -> str:
    """What an Echo's shell says to the controller's probes. The asset
    inventory (em_oww_sync.device_state) lists the files above; anything else
    answers nothing, as on an Echo with no crash log and no trial mark."""
    if OWW_DIR not in cmd:
        return ""
    mtime = int(time.time()) - 6 * 86400
    rows = [f"{md5} {mtime} {OWW_DIR}/{name}" for name, md5 in sorted(_assets.items())]
    return "\n".join(rows + ["FREE /dev/block/mmcblk0p20 1180 96 1084 8% /data"])
KITCHEN_REGISTER = {**REGISTER_64BIT, "boot_id": "demo-boot-0001", "boot_reason": "reboot",
                    # EXT_CSD as the firmware reports it: rev 8, life 0-10%
                    # used, pre-EOL normal.
                    "emmc": {"rev": 8, "preEol": 1, "lifeA": 1, "lifeB": 1,
                             "name": "DEMO8G", "date": "01/2018"}}


def kitchen_extras(serial: str) -> dict:
    """capture.py's Kitchen, as this demo needs it (DemoEcho fields)."""
    return {"stats": KITCHEN_STATS, "register_extra": KITCHEN_REGISTER, "rtt_ms": 40, "capabilities": CAPS,
            "shell_answer": shell_answer,
            "console": "root@emos:/ # ",   # HOSTNAME=emos for the server's children (emos/init/init.c)
            "mic_speech": harness.tone(1.0, harness.MIC_RATE, hz=200)}


# Kitchen's turns, oldest first: (how long before the shots, (kind, score),
# what was said, the reply). kind: wake; barge (cuts off the turn before it,
# whose reply is still playing); button; false (the wake word fired and
# nobody spoke).
TURNS = [
    (5 * 3600 + 610, ("wake", 0.74), "what's the weather like today", "Sunny, with a high of 24."),
    (3 * 3600 + 1320, ("wake", 0.83), "tell me about the history of bread", "Bread is one of the oldest foods."),
    (3 * 3600 + 1310, ("barge", 0.79), "stop", "Okay."),
    (2 * 3600 + 900, ("button", None), "add milk to the shopping list", "Added milk to your shopping list."),
    (1 * 3600 + 1210, ("false", 0.52), None, None),
    (380, ("wake", 0.81), "what time is it", "It's twenty to six."),
]
# A day of ordinary use (`turns: day`), oldest first: (clock time on the
# page, UTC as the browser has it, (kind, score), what was said, the reply).
# The barge cuts off the reply before it, 9 s in. Scores distinct: _retime
# matches the controller's wake lines to their turn by score.
DAY_TURNS = [
    ("07:12:40", ("wake", 0.81), "what's the weather like today", "Sunny, with a high of 24."),
    ("07:48:05", ("button", None), "add milk to the shopping list", "Added milk to your shopping list."),
    ("12:31:20", ("wake", 0.77), "set a timer for ten minutes", "Timer set for ten minutes."),
    ("17:55:02", ("wake", 0.84), "tell me about the history of bread", "Bread is one of the oldest foods."),
    ("17:55:11", ("barge", 0.79), "stop", "Okay."),
    ("18:20:30", ("wake", 0.86), "turn on the lounge lights", "Turned on the lounge lights."),
    ("19:05:15", ("wake", 0.80), "what time is it", "It's five past seven."),
]
DAY_STAGES = {0: (0.45, 0.7), 1: (0.5, 0.6), 2: (0.35, 0.55), 3: (0.5, 0.85), 4: (0.3, 0.4),
              5: (0.4, 0.65), 6: (0.45, 0.75)}


def _day_turns(now: float) -> list:
    """DAY_TURNS in TURNS' shape (seconds before the shots), the newest at
    the latest occurrence of its clock time 20 minutes or more ago."""
    secs = [sum(int(x) * m for x, m in zip(c.split(":"), (3600, 60, 1))) for c, *_ in DAY_TURNS]
    day = (now - 1200) // 86400 * 86400
    last = day + secs[-1]
    if last > now - 1200:
        last -= 86400
    return [(now - (last - (secs[-1] - t)), *rest) for t, (_, *rest) in zip(secs, DAY_TURNS)]


def _plan(opts: dict) -> dict:
    """Kitchen's turns, their underruns and HA's stage times, as opts pick.
    `ago(now)` is each turn's age, asked again by _retime: the day's are
    clock times, which the minute or so of playing them would move."""
    if opts.get("turns") == "day":
        return {"turns": _day_turns(time.time()), "underruns": {}, "stages": DAY_STAGES,
                "ago": lambda now: [ago for ago, *_ in _day_turns(now)]}
    return {"turns": TURNS, "underruns": UNDERRUNS, "stages": STAGES,
            "ago": lambda now: [ago for ago, *_ in TURNS]}


# Turn index -> underruns on its playback report. On the newest turn, so its
# warn line is the Logs tab's top row.
UNDERRUNS = {5: 2}
# Seconds HA spends transcribing and answering, per turn (index -> (stt,
# intent+tts)), so the Activity bars show all three stages.
STAGES = {0: (0.45, 0.7), 1: (0.5, 0.85), 2: (0.3, 0.4), 3: (0.55, 0.6), 5: (0.4, 0.75)}


async def _answer(h, text: str, reply_text: str, tts_url: str, hear_s: float,
                  stt_s: float, respond_s: float) -> None:
    """FakeHA.answer with HA's own pace: hear, transcribe, think, speak."""
    h.event("RUN_START")
    h.event("STT_START")
    await harness.wait_for(lambda: len(h.audio) > 0, 5, "mic audio to reach HA")
    h.event("STT_VAD_START")
    await asyncio.sleep(hear_s)
    h.event("STT_VAD_END")
    await asyncio.sleep(stt_s)
    h.event("STT_END", {"text": text})
    h.event("INTENT_START")
    await asyncio.sleep(respond_s)
    h.event("INTENT_END", {"conversation_id": "c1"})
    h.event("TTS_START", {"text": reply_text})
    h.event("TTS_END", {"url": tts_url})
    h.event("RUN_END")

# What the Echo logs, as `log` messages (on_log persists them as source
# "device"). Invented lines, in the firmware's style: as it comes up, and
# after the turn with the underruns. The controller logs each wake itself.
BOOT_LOGS = [
    ("info", "wifi: connected to HomeNet (5180 MHz, -55 dBm)"),
    ("info", "link: wss to echomuse-controller, token accepted"),
    ("info", "oww: hey_jarvis_v0.1 loaded, listening on the Echo"),
]
UNDERRUN_LOG = ("warn", "audio: 2 underruns during playback (period 1024)")
BUTTON_LOG = ("info", "button: tap, voice turn")      # sent with the button press
SETUP_BEFORE_FIRST_TURN = 40 * 60   # Kitchen set up this long before its first turn


def newest_emos() -> str:
    """The newest GA emos-v* tag (emos-v0.11 today)."""
    key = lambda t: tuple(int(x) for x in t.removeprefix("emos-v").split("."))  # noqa: E731
    tags = subprocess.run(["git", "tag", "-l", "emos-v*"], cwd=ROOT, capture_output=True,
                          text=True).stdout.split()
    ga = [t for t in tags if "-" not in t.removeprefix("emos-v")]
    return max(ga, key=key) if ga else "emos-v0.11"


async def _attach_ha(ctl, serial: str):
    """HA's ESPHome integration on this Echo's satellite port, or None."""
    port = await harness.wait_for(lambda: ctl.esphome_port(serial), 10, f"{serial}'s ESPHome port")
    ha = harness.FakeHA(port)
    for _ in range(50):
        try:
            await ha.connect()
            return ha
        except Exception:
            await asyncio.sleep(0.2)
    return None


async def _other_echoes(ctl, api, base, session, demo_echo, version, work: Path, closers: list):
    for serial, label, ip, stats in OTHERS:
        await demo_echo(ctl, device_id=serial, ip=ip, version=version).register_pending()
        await api(base, f"/api/devices/{serial}/approve", session, "POST", {"label": label})
        c = await api(base, "/api/provision/tls_credentials", session, "POST", {"device_id": serial})
        d = work / "creds" / serial
        d.mkdir(parents=True, exist_ok=True)
        (d / "ca.pem").write_text(c["ca_pem"])
        echo = demo_echo(ctl, device_id=serial, ip=ip, version=version, ca=d / "ca.pem",
                         token=c["token"], tls_port=int(ctl.env["SERVER_TLS_PORT"]), stats=stats,
                         register_extra=REGISTER_64BIT, console="/ # ", rtt_ms=35, capabilities=CAPS,
                         shell_answer=shell_answer)
        await echo.connect()
        closers.append(echo.close)
        if ha := await _attach_ha(ctl, serial):
            closers.append(ha.disconnect)


async def _turns(ctl, kitchen, ha, plan: dict) -> None:
    TURNS, UNDERRUNS, STAGES = plan["turns"], plan["underruns"], plan["stages"]  # noqa: N806
    tts = harness.TtsServer()
    await tts.start()
    speech = harness.tone(1.0, harness.MIC_RATE, hz=200)
    try:
        for i, (_, (kind, score), said, reply) in enumerate(TURNS):
            ha.audio.clear()
            kitchen.underruns = UNDERRUNS.get(i, 0)
            # A turn the next one cuts off keeps "playing" a while.
            cut_off = i + 1 < len(TURNS) and TURNS[i + 1][1][0] == "barge"
            kitchen.playback_s = 4.0 if cut_off else 0.0
            if kind == "false":
                async def hold_open(h):
                    # HA's run stays open with nothing heard; the controller
                    # ends the turn on its no-speech timeout and aborts it.
                    h.event("RUN_START")
                    h.event("STT_START")
                ha.pipeline = hold_open
                sid = await kitchen.wake(b"", score=score)
                await harness.wait_for(lambda: kitchen.closed(sid), 15, "the false wake to end")
            else:
                pcm = harness.tone(0.6 + 0.1 * (i % 3), 48000, hz=330)
                url = tts.add(f"reply{i}.wav", harness.wav_bytes(pcm, 48000))
                stt_s, respond_s = STAGES.get(i, (0.4, 0.6))
                ha.pipeline = lambda h, s=said, r=reply, u=url, n=i, a=stt_s, b=respond_s: _answer(
                    h, s, r, u, hear_s=0.4 + 0.15 * (n % 3), stt_s=a, respond_s=b)
                eos = kitchen.voice_eos
                if kind == "button":
                    # A tap, as the firmware reports it: the controller asks
                    # for the mic (mic_start, lock_mic) and the Echo streams.
                    await kitchen.send({"type": "log", "level": BUTTON_LOG[0], "message": BUTTON_LOG[1]})
                    await kitchen.send({"type": "button", "clickType": 138, "down": False})
                else:
                    await kitchen.wake(speech, score=score, barge=kind == "barge")
                await harness.wait_for(lambda: kitchen.voice_eos > eos, 20, f"turn {i + 1}'s reply")
            if cut_off:
                await asyncio.sleep(0.5)
                continue            # still playing: the barge comes now
            # The turn's row is written as it ends; a wake before that is
            # declined as busy, correctly.
            await harness.wait_for(lambda: len(ctl.turns(kitchen.device_id)) > i, 15, f"turn {i + 1} to end")
            if UNDERRUNS.get(i):
                level, message = UNDERRUN_LOG
                await kitchen.send({"type": "log", "level": level, "message": message})
            await asyncio.sleep(1.1)    # each turn's log lines in their own seconds
    finally:
        await tts.stop()


async def _retime(ctl, kitchen, plan: dict) -> dict:
    """One timeline for Kitchen. Its turns are spread over the afternoon
    (TURNS' "how long before the shots"), and each log line moves with the
    turn it is about, matched by what it says rather than when it landed:
    a wake or barge-in line by its score, the button line to the button
    turn, the underrun warning to the turn with UNDERRUNS. It keeps its
    offset from that turn's start (clamped to -1.5..+5 s). The lines from
    before the first turn (first seen, connected, boot) move to
    SETUP_BEFORE_FIRST_TURN before it; this boot a minute before that.
    Returns the timeline, for the run's output."""
    TURNS, UNDERRUNS = plan["turns"], plan["underruns"]  # noqa: N806
    did = kitchen.device_id
    turns = await harness.wait_for(lambda: len(ctl.turns(did)) >= len(TURNS) and ctl.turns(did),
                                   10, "the turn rows")
    now = time.time()
    new_ts = [now - ago for ago in plan["ago"](now)]
    for t, ts in zip(turns, new_ts):
        ctl.execute("UPDATE turns SET ts = ? WHERE id = ?", ts, t["id"])
    by_score = {f"score={score:.3f}": i for i, (_, (_, score), _, _) in enumerate(TURNS) if score}
    button = next(i for i, (_, (kind, _), _, _) in enumerate(TURNS) if kind == "button")
    underrun = next(iter(UNDERRUNS), None)

    def owner(message: str):
        if message == BUTTON_LOG[1]:
            return button
        if message == UNDERRUN_LOG[1] and underrun is not None:
            return underrun
        m = re.search(r"score=\d\.\d{3}", message)
        return by_score.get(m.group(0)) if m else None

    # device_logs.ts is epoch milliseconds; turns.ts epoch seconds.
    logs = ctl.query("SELECT id, ts, message FROM device_logs WHERE device_id = ? ORDER BY id", did)
    first_seen = new_ts[0] - SETUP_BEFORE_FIRST_TURN
    setup_move = first_seen * 1000 - logs[0]["ts"]
    for row in logs:
        i = owner(row["message"])
        if i is None:
            ts = row["ts"] + setup_move if row["ts"] < turns[0]["ts"] * 1000 else None
        else:
            offset = max(-1500, min(5000, row["ts"] - turns[i]["ts"] * 1000))
            ts = new_ts[i] * 1000 + offset
        if ts is not None:          # anything else (the console's lines) keeps its time
            ctl.execute("UPDATE device_logs SET ts = ? WHERE id = ?", int(ts), row["id"])
    first_seen = int(first_seen)
    ctl.execute("UPDATE device_boots SET first_seen = ? WHERE device_id = ?", first_seen - 60, did)
    ctl.execute("UPDATE devices SET first_seen = ? WHERE device_id = ?", first_seen, did)
    fmt = lambda t: time.strftime("%H:%M:%S", time.gmtime(t))  # noqa: E731
    return {"first seen": fmt(first_seen), "booted": fmt(first_seen - 60),
            "turns": [fmt(t) for t in new_ts]}


# `bluetooth: true`. What Kitchen's scanner hears: a house's worth of BLE
# devices (locally administered random addresses, 0xC0 top bits as BLE
# random static ones have), each a flags + manufacturer-data payload.
BLE_PEERS = [(f"C2:00:5E:10:{0x20 + i:02X}:{0x31 + 7 * i:02X}", -48 - (i * 5) % 41) for i in range(14)]
BLE_BDADDR = "02:00:5E:10:00:B7"          # the chip's own, diagnostics only
ble = {"sent": 0, "seen": 0}  # adverts forwarded / heard since the scanner started


async def _ble_scanner(kitchen) -> None:
    """Kitchen's scanner while the proxy is on: a batch every second on the
    data plane (frame 0x06, {"adverts": [...]}, data.go's SendBleAdverts),
    each advert {addr, addrType, rssi, data(base64)} (bluetooth.Advert).
    The scanner coalesces repeats within a batch (scanner.go, batchKey),
    so it hears more than it sends: seen runs ~1.6x sent."""
    import base64
    import json
    n = 0
    while True:
        batch = []
        for i, (addr, rssi) in enumerate(BLE_PEERS):
            if (n + i) % 3:                 # not every peer every second
                continue
            payload = bytes([2, 1, 6, 5, 0xFF, 0xFF, 0xFF, i, n & 0xFF])
            batch.append({"addr": addr, "addrType": 1, "rssi": rssi + (n % 3) - 1,
                          "data": base64.b64encode(payload).decode()})
        await kitchen._data.send(bytes([0x06]) + json.dumps({"adverts": batch}).encode())
        ble["sent"] += len(batch)
        ble["seen"] += len(batch) + (len(batch) * 3) // 5
        n += 1
        await asyncio.sleep(1.0)


def _ble_stats() -> dict:
    """bluetooth.Stats as the stats report carries it (`ble`)."""
    return {"ble": {"scanning": True, "advertsSeen": ble["seen"], "advertsSent": ble["sent"],
                    "uniqueAddrs": len(BLE_PEERS), "hciErrors": 0, "yields": 0, "yieldedMs": 0,
                    "restarts": 0, "bdAddr": BLE_BDADDR}}


def _kitchen_stats(bluetooth: bool) -> dict:
    return {"type": "stats", "memUsedMb": 212, "memTotalMb": 487,
            "storageUsedMb": 96, "storageTotalMb": 1180, "wifiSsid": "HomeNet",
            "wifiBssid": "02:00:5e:10:00:01", "linkSpeedMbps": 72, **KITCHEN_STATS,
            **(_ble_stats() if bluetooth else {})}


async def _stats_ticks(kitchen, bluetooth: bool) -> None:
    while True:
        await asyncio.sleep(20)
        await kitchen.send(_kitchen_stats(bluetooth))


async def _bluetooth_on(ctl, kitchen, closers: list) -> None:
    """Kitchen's proxy up and Home Assistant's Bluetooth client on it."""
    from aioesphomeapi import APIClient
    did = kitchen.device_id

    def port():
        rows = ctl.query("SELECT ble_proxy_port FROM devices WHERE device_id = ?", did)
        return rows and rows[0]["ble_proxy_port"]
    p = await harness.wait_for(port, 10, "Kitchen's Bluetooth proxy port")
    client = APIClient("127.0.0.1", p, None, client_info="Home Assistant (scenario)")
    for _ in range(50):
        try:
            await client.connect(login=True)
            break
        except Exception:
            await asyncio.sleep(0.2)
    else:
        raise RuntimeError(f"Home Assistant (fake) could not attach to the Bluetooth proxy on {p}")
    await client.device_info()
    await client.list_entities_services()
    client.subscribe_states(lambda state: None)
    client.subscribe_bluetooth_le_raw_advertisements(lambda adverts: None)

    async def close():
        await client.disconnect()
    closers.append(close)
    # The scanner's first report is the controller's baseline (#410), then
    # it hears and sends.
    await kitchen.send(_kitchen_stats(True))
    task = asyncio.create_task(_ble_scanner(kitchen))

    async def stop():
        task.cancel()
    closers.append(stop)


async def seed(ctl, api, base: str, session: str, kitchen, ha, demo_echo, version: str,
               work: Path, opts: dict | None = None) -> list:
    """Bring the fleet to the device card guide's state, changed by opts
    (OPTIONS). Returns coroutine functions that close what was opened, for
    capture.py's cleanup."""
    opts = opts or {}
    bluetooth = bool(opts.get("bluetooth"))
    plan = _plan(opts)
    closers: list = []
    ticks = asyncio.create_task(_stats_ticks(kitchen, bluetooth))

    async def stop_ticks():
        ticks.cancel()
    closers.append(stop_ticks)
    await _other_echoes(ctl, api, base, session, demo_echo, version, work, closers)

    # Playback on Device, everything else following the fleet: what Push
    # config sends (config_sections plus the full effective config).
    fleet = await api(base, "/api/global/config", session)
    fleet = fleet.get("config", fleet) if isinstance(fleet, dict) else {}
    # With `bluetooth`, 06 Bluetooth too, its proxy switched on.
    sections, extra = ["playback"], {}
    if bluetooth:
        sections, extra = ["playback", "bluetooth"], {"bleProxyEnabled": True}
    await api(base, f"/api/devices/{kitchen.device_id}/config", session, "POST",
              {**fleet, **extra, "config_sections": sections})
    if bluetooth:
        await _bluetooth_on(ctl, kitchen, closers)

    for level, message in BOOT_LOGS:
        await kitchen.send({"type": "log", "level": level, "message": message})
    if ha is None:
        raise RuntimeError("Kitchen's Activity needs Home Assistant (fake) attached")
    await asyncio.sleep(1.1)
    await _turns(ctl, kitchen, ha, plan)
    ha.pipeline = None
    await asyncio.sleep(1.0)           # push_log persists in an executor
    timeline = await _retime(ctl, kitchen, plan)
    print(f"Kitchen's timeline (container clock, UTC): {timeline}", flush=True)

    emos = newest_emos()
    ctl.execute("UPDATE devices SET firmware_previous = 'v2.18.1' WHERE device_id = ?", kitchen.device_id)
    ctl.execute("UPDATE devices SET emos_version = ?", emos)
    ctl.execute("INSERT OR REPLACE INTO system_config (key, value) VALUES ('latest_emos_version', ?)", emos)
    if bluetooth:
        await kitchen.send(_kitchen_stats(True))   # the panel's counts as of the shots
    return closers
