"""
#1355: a Dot 3's on-device wake word installed, verified, and was gone a
minute later.

The connect-time reconcile pushed all nine asset files at 14:48-14:50 and each
passed its md5 check. The Echo restarted at 14:51:05 and came back with
libonnxruntime.so at 0 bytes (`dlopen failed: file offset ... >= file size: 0`).
It reconnected twice inside the 15-minute debounce, reporting `degraded` with
that error each time, and nothing looked until the user pressed Install. Even
then the Echo needed a restart: a repair that delivers only the runtime sent
no config, and a scorer that failed to start is retried only on a config push.

Three faults, three guards:

1. md5 reads the page cache. Nothing flushed the files to flash, so a reboot
   inside writeback left a new file empty. Every verified rename now flushes
   before and after (`em_shell.FLUSH`).
2. The debounce outranked the Echo's own report. A `degraded` reason naming a
   wake word file now starts a repair (`em_reconcile.on_degraded`).
3. A repair that delivers a file the scorer loads is followed by the config.
"""
import asyncio
import re
import subprocess
import time

import _sources

import em_config_types
import em_control_handlers
import em_db
import em_device
import em_dbwriter
import em_events
import em_listen
import em_oww_assets
import em_oww_sync
import em_reconcile
import em_shell
import em_state
import em_tasks


def _run(coro):
    return asyncio.new_event_loop().run_until_complete(coro)


# ── 1. Flush around every verified rename ───────────────────────────────────

# The exact reason the Dot 3 sent (support bundle, 2026-12-11 14:51:13), with
# the path the redactor left alone.
DLOPEN_ZERO = ("shadow: ort: open /data/local/share/echomuse/oww/libonnxruntime.so: "
               "dlopen failed: file offset for the library \"x\" >= file size: 0 >= 0")


def _sh(script: str, path: str) -> subprocess.CompletedProcess:
    return subprocess.run(["/bin/sh", "-c", script], env={"PATH": path},
                          capture_output=True, text=True, timeout=10)


def test_flush_prefers_busybox_and_falls_back_to_sync(tmp_path):
    log = tmp_path / "calls"
    for name, ok in (("busybox", True), ("sync", True)):
        f = tmp_path / name
        f.write_text(f"#!/bin/sh\necho {name} \"$@\" >> {log}\nexit {0 if ok else 1}\n")
        f.chmod(0o755)
    assert _sh(em_shell.FLUSH, str(tmp_path)).returncode == 0
    assert log.read_text().split("\n")[0] == "busybox sync", log.read_text()

    (tmp_path / "busybox").write_text("#!/bin/sh\nexit 127\n")
    log.unlink()
    assert _sh(em_shell.FLUSH, str(tmp_path)).returncode == 0
    assert "sync" in log.read_text()


def test_flush_never_fails_a_verified_transfer(tmp_path):
    """No busybox and no sync at all: the chain after it must still run."""
    r = _sh(f"{em_shell.FLUSH} && echo AFTER", str(tmp_path))
    assert r.returncode == 0 and "AFTER" in r.stdout


# Each function that promotes a verified file with `mv`. Found through
# _sources so a move of the code does not silently pass this.
PROMOTERS = ("stream_file", "em_oww_sync._sync_locked",
             "em_payloads.sync_start_script", "em_payloads.sync_debloat")


def test_every_verified_rename_is_flushed():
    for name in PROMOTERS:
        body = _sources.code_only(_sources.def_source(name))
        moves = [m.start() for m in re.finditer(r"\bmv \{", body)]
        assert moves, f"{name}: no rename found — has the promotion moved?"
        for at in moves:
            after = body[at:at + 200]
            assert "FLUSH" in after, (
                f"{name}: a verified file is renamed into place with no flush "
                f"after it — a reboot inside writeback leaves it at 0 bytes (#1355)"
            )


def test_stream_file_flushes_the_data_before_the_rename():
    """Data first, so a crash can lose the rename but never empty the file."""
    body = _sources.code_only(_sources.def_source("stream_file"))
    line = next(l for l in body.splitlines() if "mv {landing} {dest}" in l)
    assert line.index("{FLUSH}") < line.index("mv {landing}"), line
    assert line.rindex("{FLUSH}") > line.index("mv {landing}"), line


# ── 2. The Echo's report outranks the debounce ──────────────────────────────

def test_asset_fault_reasons_match_what_shadow_open_returns():
    # Every format string in device/internal/wakeword/shadow/open.go.
    assert em_oww_assets.is_asset_fault(DLOPEN_ZERO)
    assert em_oww_assets.is_asset_fault(
        "shadow: melspectrogram model not installed at "
        "/data/local/share/echomuse/oww/melspectrogram.onnx")
    assert em_oww_assets.is_asset_fault(
        "shadow: classifier model not installed at /x/hey_jarvis_v0.1.onnx")
    assert em_oww_assets.is_asset_fault("shadow: ort: create session: bad model")
    # The config's problem, not the files'.
    assert not em_oww_assets.is_asset_fault("shadow: no wake word model configured")
    for other in ("", None, "mic unavailable", "wake word off"):
        assert not em_oww_assets.is_asset_fault(other)


def test_the_format_strings_are_still_the_firmwares():
    go = (_sources.CONTROLLER.parent /
          "device/internal/wakeword/shadow/open.go").read_text()
    assert '"shadow: %s not installed at %s"' in go
    assert '"shadow: no wake word model configured"' in go
    assert '"shadow: %w"' in go


class Live:
    android_userspace = False


def _fresh(monkeypatch, device_id="D", live=None):
    monkeypatch.setattr(em_reconcile, "stamps", {})
    monkeypatch.setattr(em_reconcile, "connecting", set())
    monkeypatch.setattr(em_reconcile, "owed", set())
    monkeypatch.setattr(em_reconcile, "repairing", set())
    monkeypatch.setattr(em_reconcile, "reported", {})
    monkeypatch.setattr(em_state, "devices", {device_id: live or Live()})
    repairs = []

    async def reconcile(device_id, live):
        repairs.append(device_id)
        return True
    monkeypatch.setattr(em_oww_sync, "reconcile", reconcile)
    return repairs


def _spawn_inline(monkeypatch):
    spawned = []

    def spawn(coro, name=None):
        spawned.append(coro)
    monkeypatch.setattr(em_tasks, "spawn", spawn)
    return spawned


def test_a_report_inside_the_debounce_repairs_now(monkeypatch):
    """The #1355 sequence: a finished run at 14:48, the report at 14:51."""
    repairs = _fresh(monkeypatch)
    spawned = _spawn_inline(monkeypatch)
    em_reconcile.stamps["D"] = time.monotonic()   # debounce held

    em_reconcile.on_degraded("D", Live(), DLOPEN_ZERO)
    assert len(spawned) == 1
    _run(spawned[0])
    assert repairs == ["D"]


def test_other_degraded_reasons_start_nothing(monkeypatch):
    _fresh(monkeypatch)
    spawned = _spawn_inline(monkeypatch)
    em_reconcile.on_degraded("D", Live(), "shadow: no wake word model configured")
    em_reconcile.on_degraded("D", Live(), "")
    assert spawned == []


def test_report_driven_repairs_are_rate_limited(monkeypatch):
    """An Echo that cannot be fixed (a full /data) must not push on every redial."""
    _fresh(monkeypatch)
    spawned = _spawn_inline(monkeypatch)
    em_reconcile.on_degraded("D", Live(), DLOPEN_ZERO)
    em_reconcile.on_degraded("D", Live(), DLOPEN_ZERO)
    assert len(spawned) == 1
    em_reconcile.reported["D"] -= em_reconcile.RETRY_S + 1
    em_reconcile.on_degraded("D", Live(), DLOPEN_ZERO)
    assert len(spawned) == 2
    for c in spawned:
        c.close()


def test_a_report_during_connect_is_left_to_it_when_its_steps_run(monkeypatch):
    """A first connect reports degraded before its assets land: one install."""
    live = Live()
    repairs = _fresh(monkeypatch, live=live)
    spawned = _spawn_inline(monkeypatch)

    async def steps(device_id, live):
        em_reconcile.on_degraded(device_id, live, DLOPEN_ZERO)   # arrives mid-run
        await em_oww_sync.reconcile(device_id, live)
        return True
    monkeypatch.setattr(em_reconcile, "_reconcile_payloads", steps)
    monkeypatch.setattr(em_reconcile, "_collect_crash_log", _noop)
    monkeypatch.setattr(em_reconcile.em_emos_ota, "status_on_connect", _noop)

    _run(em_reconcile.on_connect("D", live))
    assert repairs == ["D"], "the connect's own run repairs; no second install"
    assert spawned == [] and em_reconcile.owed == set()


def test_a_report_during_a_debounced_connect_repairs_at_its_end(monkeypatch):
    """The 14:51 reconnect: debounce held, crash-log check in flight, report lands."""
    live = Live()
    repairs = _fresh(monkeypatch, live=live)
    _spawn_inline(monkeypatch)
    em_reconcile.stamps["D"] = time.monotonic()

    async def crash_log(live, device_id):
        em_reconcile.on_degraded(device_id, live, DLOPEN_ZERO)
    monkeypatch.setattr(em_reconcile, "_collect_crash_log", crash_log)
    monkeypatch.setattr(em_reconcile.em_emos_ota, "status_on_connect", _noop)

    _run(em_reconcile.on_connect("D", live))
    assert repairs == ["D"]
    assert em_reconcile.owed == set() and em_reconcile.connecting == set()


async def _noop(*a, **k):
    return None


def test_the_listen_state_handler_hands_degraded_to_the_reconcile(monkeypatch):
    seen = []
    monkeypatch.setattr(em_reconcile, "on_degraded",
                        lambda d, live, reason: seen.append((d, reason)))
    monkeypatch.setattr(em_dbwriter, "submit", lambda *a, **k: None)
    dev = em_device.Device("D", "192.0.2.1", ["mic", "oww_shadow", "oww_trigger",
                                              em_listen.CAPABILITY], None)
    dev.oww_on_device = "on"
    _run(em_control_handlers.on_listen_state(
        dev, {"type": "listen_state", "state": "degraded", "reason": DLOPEN_ZERO}))
    assert seen == [("D", DLOPEN_ZERO)]


# ── 3. A repair that delivers what the scorer loads is followed by the config ─

class ReconcileLive:
    oww_shadow_capable = True
    mic_capable = True

    def __init__(self):
        self.sent = []

    async def send_control(self, msg):
        self.sent.append(msg)


def _reconcile_with(monkeypatch, pushed):
    live = ReconcileLive()
    monkeypatch.setattr(em_state, "devices", {"D": live})
    monkeypatch.setattr(em_db, "get_effective_device_config",
                        lambda d: {"owwOnDevice": "on", "owwModel": "hey_jarvis"})
    monkeypatch.setattr(em_config_types, "well_typed", lambda d, c: dict(c))
    monkeypatch.setattr(em_oww_sync, "wanted_models", lambda d: ["hey_jarvis"])

    async def push_log(*a, **k):
        return None
    monkeypatch.setattr(em_events, "push_log", push_log)

    async def device_state(live):
        return {"installed": {}, "free_mb": 500}
    monkeypatch.setattr(em_oww_sync, "device_state", device_state)
    # The classifier is present, so the action is "repair", not "deaf": the
    # #1355 case, where only the runtime had gone.
    monkeypatch.setattr(em_oww_assets, "missing_selected_classifier", lambda d, i: None)
    monkeypatch.setattr(em_oww_assets, "missing_assets", lambda d, i: list(pushed))

    async def sync(live, device_id, progress=None):
        return {"ok": True, "pushed": list(pushed), "pruned": []}
    monkeypatch.setattr(em_oww_sync, "sync", sync)
    assert _run(em_oww_sync.reconcile("D", live)) is True
    return live


def test_a_repaired_runtime_is_followed_by_the_config(monkeypatch):
    live = _reconcile_with(monkeypatch, [em_oww_assets.RUNTIME_NAME])
    assert [m["type"] for m in live.sent] == ["config"], (
        "the Echo retries a failed scorer only on a config push (#1355)")


def test_a_repaired_feature_model_is_followed_by_the_config(monkeypatch):
    live = _reconcile_with(monkeypatch, ["melspectrogram.onnx"])
    assert [m["type"] for m in live.sent] == ["config"]


def test_an_unselected_classifier_needs_no_config(monkeypatch):
    live = _reconcile_with(monkeypatch, ["alexa_v0.1.onnx"])
    assert live.sent == []
