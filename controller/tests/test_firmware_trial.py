"""
New firmware goes back to the old slot by itself unless the Echo comes back to
its controller on it (em_firmware_trial, start_server.sh).

The Echo's half runs the real start_server.sh, in every shell found here, with
its paths moved into a scratch directory and its waits shortened. The stand-in
firmware is a shell script that says which slot it is and then stays up, which
is the case the fast-exit rollback cannot see.
"""

import asyncio
import os
import re
import shutil
import signal
import subprocess
import time
from pathlib import Path

import pytest

import em_firmware_trial as trial
import em_ota
import em_shell
import em_state

SCRIPT = Path(__file__).resolve().parent.parent / "device_payloads" / "start_server.sh"
TRIAL_SECS = 5   # over the script's 2 s of slack, in the shortened copy
# An Echo's /system/bin/sh is mksh; CI has dash.
SHELLS = [[s] for s in ("dash", "mksh") if shutil.which(s)] or [["sh"]]

STAYS_UP = '#!/bin/sh\necho "{slot}" >> "{root}/ran"\n{extra}\nexec sleep 300\n'


class Echo:
    def __init__(self, root: Path, shell: list[str]):
        self.root, self.shell, self.proc = root, shell, None
        self.bin = root / "data/local/bin"
        self.etc = root / "data/local/etc/echomuse"
        self.mark = self.etc / "firmware.trial"
        for d in (self.bin, self.etc, root / "tmp", root / "shims"):
            d.mkdir(parents=True)
        self.firmware("server_a")
        self.firmware("server_b")
        self.run_slot("server_b")
        # Nothing in the script may touch this machine's radio, mixer or processes.
        for name in ("ip", "tinymix", "ps", "sync"):
            p = root / "shims" / name
            p.write_text("#!/bin/sh\nexit 0\n")
            p.chmod(0o755)
        # A real sync takes seconds here, which is most of the shortened trial.
        bb = root / "shims/busybox"
        bb.write_text('#!/bin/sh\n[ "$1" = sync ] && exit 0\nexec "$@"\n')
        bb.chmod(0o755)
        text = SCRIPT.read_text()
        for a, b in (("/tmp/", f"{root}/tmp/"),   # first: root may itself be under /tmp
                     (" /data/local", f" {root}/data/local"), ("=/data/local", f"={root}/data/local"),
                     ('"/data/local', f'"{root}/data/local'),
                     ("/sys/power/wake_lock", f"{root}/tmp/wake_lock"),
                     ("/dev/__properties__", f"{root}/none"),
                     ("TRIAL_SECS=600", f"TRIAL_SECS={TRIAL_SECS}"),
                     ("MIN_RUNTIME=15", "MIN_RUNTIME=2"),
                     ("        sleep 5\n        LEFT=$(( LEFT - 5 ))",
                      "        sleep 1\n        LEFT=$(( LEFT - 1 ))"),
                     ("sleep 300\n", "sleep 30\n"), ("sleep 2\n", "sleep 0.1\n"),
                     ("sleep 3\n", "sleep 0.1\n")):
            assert a in text, f"start_server.sh no longer has {a!r}"
            text = text.replace(a, b)
        self.script = root / "start_server.sh"
        self.script.write_text(text)

    def firmware(self, slot: str, extra: str = "", body: str = STAYS_UP) -> None:
        p = self.bin / slot
        p.write_text(body.format(slot=slot, root=self.root, extra=extra))
        p.chmod(0o755)

    def run_slot(self, slot: str) -> None:
        link = self.bin / "server"
        link.unlink(missing_ok=True)
        link.symlink_to(slot)

    def start(self) -> None:
        env = {**os.environ, "PATH": f"{self.root}/shims:{os.environ['PATH']}"}
        self.proc = subprocess.Popen([shutil.which(self.shell[0]), *self.shell[1:], str(self.script)], env=env,
                                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                     start_new_session=True)

    def power_cut(self) -> None:
        if self.proc:
            try:
                os.killpg(self.proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            self.proc.wait()
            self.proc = None

    def ran(self) -> list[str]:
        p = self.root / "ran"
        return p.read_text().split() if p.exists() else []

    def slot(self) -> str:
        return os.readlink(self.bin / "server")

    def log(self) -> str:
        p = self.etc / "supervisor.log"
        return p.read_text() if p.exists() else ""

    def wait(self, ok, secs: float, what: str) -> None:
        end = time.monotonic() + secs
        while time.monotonic() < end:
            if ok():
                return
            time.sleep(0.05)
        raise AssertionError(f"{what}: ran={self.ran()} slot={self.slot()}\n{self.log()}")


@pytest.fixture(params=SHELLS, ids=lambda s: s[0])
def echo(tmp_path, request):
    e = Echo(tmp_path, request.param)
    yield e
    e.power_cut()


def test_firmware_that_never_reaches_the_controller_goes_back(echo):
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.ran() == ["server_b", "server_a"], TRIAL_SECS + 8, "no rollback")
    assert echo.slot() == "server_a" and not echo.mark.exists()
    time.sleep(1.5)
    assert echo.ran() == ["server_b", "server_a"], "the old firmware must be left running"


def test_firmware_that_ignores_the_signal_goes_back(echo):
    echo.firmware("server_b", body=(
        '#!/bin/sh\necho "{slot}" >> "{root}/ran"\ntrap "" TERM\n{extra}'
        'while :; do sleep 0.2; done\n'))
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.ran() == ["server_b", "server_a"], TRIAL_SECS + 20, "no rollback")


def test_a_trial_ended_in_time_is_kept(echo):
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.ran() == ["server_b"], 5, "did not start")
    echo.mark.unlink()
    time.sleep(TRIAL_SECS + 2)
    assert echo.ran() == ["server_b"] and echo.slot() == "server_b"


def test_crashes_do_not_extend_the_trial(echo):
    """Each start lasts past MIN_RUNTIME, so the fast-exit count never fills."""
    echo.firmware("server_b", body='#!/bin/sh\necho "{slot}" >> "{root}/ran"\n{extra}sleep 3\n')
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.ran()[-1:] == ["server_a"], TRIAL_SECS + 8, "no rollback")


def test_firmware_that_takes_the_echo_down_goes_back(echo):
    """The clock never runs out when every boot is cut short, so starts count."""
    echo.mark.write_text("server_b\n")
    for n in range(1, 5):
        echo.start()
        echo.wait(lambda: len(echo.ran()) == n, 5, f"boot {n} did not start")
        echo.power_cut()
    assert echo.ran() == ["server_b"] * 3 + ["server_a"]
    assert not echo.mark.exists()


def test_a_mark_for_the_other_slot_is_dropped(echo):
    """Power lost after the mark and before the switch."""
    echo.mark.write_text("server_a\n")
    echo.start()
    echo.wait(lambda: echo.ran() == ["server_b"], 5, "did not start")
    assert not echo.mark.exists() and echo.slot() == "server_b"


def test_nothing_to_go_back_to_stays_where_it_is(echo):
    (echo.bin / "server_a").unlink()
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: len(echo.ran()) == 2, TRIAL_SECS + 8, "not restarted")
    time.sleep(1)
    assert echo.ran() == ["server_b"] * 2 and echo.slot() == "server_b"
    assert not echo.mark.exists()


def test_a_second_update_gets_its_own_trial(echo):
    """Both inside one run of the script, which is what an Echo that has not
    restarted between two updates does."""
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.ran() == ["server_b"], 5, "did not start")
    echo.mark.unlink()
    time.sleep(TRIAL_SECS)
    echo.mark.write_text("server_a\n")
    echo.run_slot("server_a")
    subprocess.run(["pkill", "-TERM", "-g", str(echo.proc.pid), "-f", "^sleep 300$"], check=True)
    echo.wait(lambda: echo.ran() == ["server_b", "server_a"], 5, "the update did not start")
    time.sleep(1.5)
    assert echo.slot() == "server_a", "rolled back on the first update's clock"


def test_a_crash_loop_still_goes_back_and_ends_the_trial(echo):
    echo.firmware("server_b", body='#!/bin/sh\necho "{slot}" >> "{root}/ran"\n{extra}exit 1\n')
    echo.mark.write_text("server_b\n")
    echo.start()
    echo.wait(lambda: echo.proc.poll() is not None, 10, "still running")
    assert echo.proc.returncode == 0, "init restarts it on the old slot"
    assert echo.ran() == ["server_b"] * 3
    assert echo.slot() == "server_a" and not echo.mark.exists()


# ── The controller's half ────────────────────────────────────────────────────

def test_both_sides_agree():
    text = SCRIPT.read_text()
    assert re.search(rf"^TRIAL={re.escape(trial.MARK)}\s", text, re.M)
    assert re.search(rf"^TRIAL_SECS={trial.TRIAL_S}\s", text, re.M)
    assert trial.SETTLE_S < trial.TRIAL_S
    assert em_ota.GIVE_UP_S > trial.TRIAL_S, "the watch must outlast the trial"
    go = (SCRIPT.parents[2] / "device/internal/client/control.go").read_text()
    assert f'trialMark = "{trial.MARK}"' in go


def test_the_mark_is_on_flash_before_the_switch():
    cmd = trial.switch_cmd("server_b")
    assert cmd.index(trial.MARK) < cmd.index("sync") < cmd.index("ln -sf server_b") < cmd.index("kill $PPID")


def test_an_unanswered_end_is_not_a_success(monkeypatch):
    answers = ["", "", em_shell.OK_MARK]

    async def run(live, cmd, timeout=30.0):
        return answers.pop(0)

    monkeypatch.setattr(em_shell, "run", run)
    monkeypatch.setattr(trial, "RETRY_S", 0)
    monkeypatch.setitem(em_state.devices, "E", object())
    assert asyncio.run(trial.end("E")) and answers == []
    answers[:] = [""] * 3
    monkeypatch.setattr(trial, "SETTLE_S", 0)
    assert not asyncio.run(trial.end("E"))


def test_a_trial_nobody_is_watching_ends_on_connect(monkeypatch):
    ended = []

    async def end(device_id):
        ended.append(device_id)
        return True

    async def quiet(*a, **k):
        return None

    monkeypatch.setattr(trial, "end", end)
    monkeypatch.setattr(em_ota.em_events, "push_log", quiet)

    class Live:
        firmware_trial = True

    asyncio.run(em_ota.confirm_on_connect(Live(), "E"))
    assert ended == ["E"]
    asyncio.run(em_ota.confirm_on_connect(object(), "E"))     # older firmware
    monkeypatch.setattr(em_ota, "in_progress", {"E"})          # the update settles it
    asyncio.run(em_ota.confirm_on_connect(Live(), "E"))
    assert ended == ["E"]


def _watch(monkeypatch, versions, **kw):
    """_monitor_reconnect over a run of stored versions; None is offline."""
    left = list(versions)

    async def no_wait(_):
        left.pop(0)

    monkeypatch.setattr(em_ota.asyncio, "sleep", no_wait)
    monkeypatch.setattr(em_ota.db, "get_device", lambda _: {"firmware_ver": left[0]})

    class Devices:
        def __contains__(self, _):
            return left[0] is not None

    monkeypatch.setattr(em_state, "devices", Devices())
    return asyncio.run(em_ota._monitor_reconnect("E", "v2", previous_version="v1", **kw))


def test_a_late_return_is_read_right(monkeypatch):
    """Connected shows before the new version is stored, so one old reading is
    not a rollback: calling it one would let good firmware be undone."""
    assert _watch(monkeypatch, [None, None, "v1", "v2"], either=True)
    assert not _watch(monkeypatch, [None, None, "v1", "v1", "v2"], either=True)
    assert not _watch(monkeypatch, [None, "v1", None, "v1", "v1", "v2"], either=True)
    assert _watch(monkeypatch, [None, "v1", "v1", "v1", "v2"]), "the first watch waits on"


# ── Sending the file ─────────────────────────────────────────────────────────

class Shell:
    """The device's end of a shell socket: a real sh, a piece at a time."""

    def __init__(self, stall_at: int | None = None):
        self.sent, self.queued, self.most, self.stall_at = "", 0, 0, stall_at
        self.pieces = 0

    async def send(self, text):
        self.sent += text
        self.queued += len(text)
        self.most = max(self.most, self.queued)

    async def recv(self):
        if self.pieces == self.stall_at:
            await asyncio.sleep(3600)
        self.pieces += 1
        out = subprocess.run(["sh"], input=self.sent.encode(), capture_output=True).stdout
        self.sent, self.queued = "", 0
        # Split where a socket might, to prove the marker is not matched per message.
        self.late = out[3:]
        if out[:3]:
            self.recv, real = self._rest, self.recv
            self._real = real
            return out[:3]
        return out

    async def _rest(self):
        self.recv = self._real
        return self.late


def _send(data, dest, **kw):
    sh = Shell(**kw)
    wrong = asyncio.run(em_shell._send_chunks(sh, em_shell._b64_lines(data), "base64 -d", str(dest)))
    return sh, wrong


@pytest.mark.parametrize("size", [0, 1, 57 * 2300, 57 * 2300 + 1, 1_000_003])
def test_a_file_arrives_whole(tmp_path, size):
    data, dest = os.urandom(size), tmp_path / "f.part"
    dest.write_bytes(b"left over from a transfer that was cut off" * 9)
    sh, wrong = _send(data, dest)
    assert wrong is None and dest.read_bytes() == data


def test_only_one_piece_is_ever_queued(tmp_path):
    """The keepalive ping waits behind what is queued (D144)."""
    sh, wrong = _send(os.urandom(2_000_000), tmp_path / "f")
    assert wrong is None and sh.pieces > 10
    assert sh.most < 200_000


def test_a_stopped_link_is_noticed_and_says_where(tmp_path, monkeypatch):
    monkeypatch.setattr(em_shell, "CHUNK_STALL_S", 0.2)
    _, wrong = _send(os.urandom(500_000), tmp_path / "f", stall_at=2)
    assert "part 3 of 4" in wrong


def test_a_failed_write_stops_at_once(tmp_path):
    _, wrong = _send(b"x" * 10, tmp_path / "missing" / "f")
    assert "could not write part 1 of 1" in wrong
