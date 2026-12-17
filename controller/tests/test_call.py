"""
em_call: a telephone call on one Echo, carried by a PBX over Asterisk's
chan_websocket (docs/calls.md).

The session tests drive a real CallSession between a fake Echo and a fake
PBX socket, and assert on what each was sent. Nothing here proves how a call
sounds or how long the speaker takes to start: that was measured on a Dot,
not here. scenarios/test_call.py runs the same call through the real
controller process.
"""

import asyncio
import base64
import json
import types

import numpy as np
import pytest

import em_button_events
import em_call
import em_state
import em_wake_listen
import em_wire


# ─── pure helpers ────────────────────────────────────────────────────────────

def test_parse_path_incoming_and_outgoing():
    assert em_call.parse_path("/call/ABC123?dir=in") == ("ABC123", "in")
    assert em_call.parse_path("/call/ABC123?dir=out") == ("ABC123", "out")


def test_parse_path_defaults_to_incoming_and_rejects_garbage():
    assert em_call.parse_path("/call/ABC123") == ("ABC123", "in")
    assert em_call.parse_path("/call/") is None
    assert em_call.parse_path("/call/../x") is None
    assert em_call.parse_path("/call/" + "A" * 65) is None
    assert em_call.parse_path("/control") is None
    assert em_call.parse_path("/call/ABC?dir=sideways") is None


def _basic(user, pw):
    return "Basic " + base64.b64encode(f"{user}:{pw}".encode()).decode()


def test_basic_auth_follows_rfc_7617():
    ok = em_call.basic_auth_ok
    assert ok(_basic("ast", "s3cret"), "ast", "s3cret")
    assert ok("basic " + _basic("ast", "s3cret")[6:], "ast", "s3cret")   # scheme is case-insensitive
    assert ok(_basic("ast", "a:b:c"), "ast", "a:b:c")                    # only the first colon splits
    assert ok(_basic("ünì", "pässwörd"), "ünì", "pässwörd")              # UTF-8
    assert not ok(_basic("ast", "wrong"), "ast", "s3cret")
    assert not ok(_basic("wrong", "s3cret"), "ast", "s3cret")
    assert not ok(None, "ast", "s3cret")
    assert not ok("Bearer x", "ast", "s3cret")
    assert not ok("Basic !!!", "ast", "s3cret")                          # not base64
    assert not ok("Basic " + base64.b64encode(b"\xff\xfe").decode(), "ast", "s3cret")
    assert not ok("Basic " + base64.b64encode(b"nocolon").decode(), "ast", "s3cret")


def test_unset_credentials_match_nobody():
    assert not em_call.basic_auth_ok(_basic("", ""), "", "")
    assert not em_call.basic_auth_ok(_basic("ast", ""), "ast", "")
    assert not em_call.basic_auth_ok(_basic("", "pw"), "", "pw")


def test_upsampler_chunked_equals_whole():
    rng = np.random.default_rng(1)
    x = (rng.standard_normal(16000) * 3000).astype(np.int16)
    whole = em_call.Upsampler3().process(x.tobytes())
    up = em_call.Upsampler3()
    parts = b"".join(up.process(x[i:i + 320].tobytes()) for i in range(0, len(x), 320))
    assert len(whole) == len(parts) == len(x) * 3 * 2
    assert whole == parts


def test_upsampler_keeps_a_tone():
    t = np.arange(1600) / 16000
    x = (np.sin(2 * np.pi * 1000 * t) * 10000).astype(np.int16)
    y = np.frombuffer(em_call.Upsampler3().process(x.tobytes()), dtype=np.int16)
    # Past the filter's start-up the amplitude survives within a few percent.
    assert 9000 < np.abs(y[600:]).max() < 11000


def test_period_packer_keeps_the_remainder():
    p = em_call.PeriodPacker(4096)
    assert p.feed(b"\x01" * 3000) == []
    out = p.feed(b"\x02" * 6000)
    assert [len(x) for x in out] == [4096, 4096]
    assert p.pending == 3000 + 6000 - 8192


@pytest.mark.parametrize("state,held,expect", [
    ("ringing", 100, "answer"),
    ("ringing", 2000, "decline"),
    ("connected", 100, "hangup"),
    ("connected", 2000, "hangup"),
    ("dialing", 100, "hangup"),
    ("setup", 100, "hangup"),
    ("ended", 100, None),
])
def test_button_decision(state, held, expect):
    assert em_call.button_action(state, held, hold_ms=800) == expect


def test_ring_is_whole_speaker_periods():
    pcm = em_call.ring_pcm()
    assert len(pcm) > 0 and len(pcm) % em_wire.SPEAKER_BYTES == 0


# ─── fakes ───────────────────────────────────────────────────────────────────

class FakeDevice:
    def __init__(self, device_id="DEV1"):
        self.device_id = device_id
        self.voice_lock = asyncio.Lock()
        self.oww_paused = asyncio.Event()
        self.oww_paused_since = None
        self.control = []
        self.data = []
        self.wire = []                 # both planes, in the order they were written
        self.leds = []
        self.muted = False
        self.oww_on_device = "on"
        self.listen_reported = "local"
        self.speaker_busy = 0
        self.data_ws = None
        self.answers_pings = True      # as the firmware: a pong with the ping's id
        self.private_turn_task = None
        self.mic_capable = True
        self.led_anim_capable = True
        self.frames_seen_this_connection = False

    async def send_control(self, msg):
        self.control.append(msg)
        self.wire.append(msg["type"])
        if msg["type"] == "ping" and self.answers_pings:
            asyncio.get_running_loop().call_soon(self._pong, msg["id"])

    def _pong(self, ping_id):
        call = em_call.active(self)    # em_control_handlers.on_pong
        if call is not None:
            call.on_pong(ping_id)

    async def push_config(self, **kw):
        await self.send_control({"type": "config", **kw})

    async def send_data(self, b):
        self.data.append(bytes(b))
        self.wire.append(b[0])

    async def send_led_anim(self, anim):
        self.leds.append(anim)


class FakeWS:
    """The PBX's side: an async iterator of its messages, and a send log."""

    def __init__(self, authorization=None):
        self.inbox = asyncio.Queue()
        self.sent = []
        self.closed = False
        self.remote_address = ("127.0.0.1", 5555)
        self.request = types.SimpleNamespace(
            headers={"Authorization": authorization} if authorization else {})

    def __aiter__(self):
        return self

    async def __anext__(self):
        m = await self.inbox.get()
        if m is None:
            raise StopAsyncIteration
        return m

    async def send(self, m):
        self.sent.append(m)

    async def close(self):
        self.closed = True
        await self.inbox.put(None)


class Hooks:
    def __init__(self):
        self.interrupted = 0
        self.resumed = 0
        self.restored = 0

    async def interrupt(self, device_id):
        self.interrupted += 1

    async def resume(self, device_id):
        self.resumed += 1

    async def restore(self, device):
        self.restored += 1


def _session(direction):
    dev, ws, hooks = FakeDevice(), FakeWS(), Hooks()
    s = em_call.CallSession(dev, ws, direction, hooks=hooks, lead_periods=2)
    return dev, ws, hooks, s


def _json_sent(ws):
    return [json.loads(m) for m in ws.sent if isinstance(m, str)]


def _media_start():
    return json.dumps({"event": "MEDIA_START", "format": "slin16",
                       "optimal_frame_size": 640, "ptime": 20})


def _report(session, state):
    """The Echo reports its listening state, as on_listen_state passes it on."""
    session.device.listen_reported = state
    session.on_listen_report()


def _pong(session):
    """The Echo answers the call's last ping, late."""
    dev = session.device
    session.on_pong([m for m in dev.control if m["type"] == "ping"][-1]["id"])


async def _settle():
    for _ in range(20):
        await asyncio.sleep(0)


async def _until(cond, timeout=3.0):
    loop = asyncio.get_running_loop()
    end = loop.time() + timeout
    while not cond():
        assert loop.time() < end, "condition not reached"
        await asyncio.sleep(0.01)


@pytest.fixture(autouse=True)
def _short_waits(monkeypatch):
    monkeypatch.setattr(em_call, "TAIL_QUIET_S", 0.04, raising=False)


@pytest.fixture(autouse=True)
def _no_echo_filter_by_default(monkeypatch):
    # The session tests compare audio byte for byte; the echo tests opt back in.
    monkeypatch.setattr(em_call, "ECHO_FILTER", False)


@pytest.fixture(autouse=True)
def _no_call_left_behind():
    yield
    assert em_call._calls == {}, "a test left a call registered"


# ─── a call, end to end between the fakes ────────────────────────────────────

def test_incoming_rings_then_a_tap_answers():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        assert em_call.active(dev) is s
        assert dev.voice_lock.locked()
        assert dev.oww_paused.is_set() and dev.oww_paused_since is not None
        assert hooks.interrupted == 1
        assert {"command": "ANSWER"} not in _json_sent(ws)
        await _until(lambda: any(d[0] == em_wire.SPEAKER_FRAME_TYPE for d in dev.data))
        assert em_call.LED_RINGING in dev.leds
        # Nothing has opened the microphone yet.
        assert not [m for m in dev.control if m["type"] in ("config", "mic_start")]

        assert await s.on_button(held_ms=120) is True
        await _settle()
        assert s.state == "connected"
        assert {"command": "ANSWER"} in _json_sent(ws)
        assert {"type": "speaker_flush"} in dev.control          # the ring stops
        assert {"type": "config", "owwOnDevice": "off"} in dev.control
        assert {"type": "mic_start"} in dev.control
        assert dev.leds[-1] == em_call.LED_CONNECTED

        await ws.close()
        await asyncio.wait_for(task, 2)
        assert s.state == "ended"
        assert em_call.active(dev) is None
        assert not dev.voice_lock.locked()
        assert not dev.oww_paused.is_set() and dev.oww_paused_since is None
        assert hooks.restored == 1 and hooks.resumed == 1
        assert dev.leds[-1] == em_call.LED_OFF
    asyncio.run(main())


def test_the_answer_digit_answers_only_while_ringing():
    """How something other than the button answers. Ignored once the call is
    up, so a connected far end cannot steer the Echo with its keypad."""
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        await ws.inbox.put(json.dumps({"event": "DTMF_END", "digit": "1"}))
        await _settle()
        assert s.state == "ringing"
        await ws.inbox.put(json.dumps({"event": "DTMF_END", "digit": em_call.ANSWER_DIGIT}))
        await _until(lambda: s.state == "connected")
        await ws.inbox.put(json.dumps({"event": "DTMF_END", "digit": em_call.ANSWER_DIGIT}))
        await _settle()
        assert _json_sent(ws).count({"command": "ANSWER"}) == 1
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_tap_and_a_remote_answer_that_cross_answer_once():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        await asyncio.gather(s.on_button(held_ms=100), s._answer())
        await _settle()
        assert _json_sent(ws).count({"command": "ANSWER"}) == 1
        assert s.state == "connected"
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_second_media_start_does_not_ring_twice():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        first = s._ring_task
        await ws.inbox.put(_media_start())
        await _settle()
        assert s._ring_task is first
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_hold_declines_a_ringing_call():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        await s.on_button(held_ms=2000)
        await _settle()
        assert {"command": "HANGUP"} in _json_sent(ws)
        assert {"command": "ANSWER"} not in _json_sent(ws)
        assert not [m for m in dev.control if m["type"] in ("config", "mic_start")]
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_outgoing_connects_without_the_button_and_a_tap_hangs_up():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        assert {"command": "ANSWER"} not in _json_sent(ws)       # Asterisk answers this leg
        await s.on_button(held_ms=100)
        await s.on_button(held_ms=100)                           # a second tap sends nothing more
        await _settle()
        assert _json_sent(ws).count({"command": "HANGUP"}) == 1
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_hangup_the_pbx_ignores_closes_the_leg_anyway(monkeypatch):
    monkeypatch.setattr(em_call, "HANGUP_GRACE_S", 0.01)

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await s.on_button(held_ms=100)
        await asyncio.wait_for(task, 2)
        assert ws.closed and s.state == "ended"
    asyncio.run(main())


def test_audio_flows_both_ways_when_connected():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")

        # Mic: an 80ms device frame goes to the PBX unchanged.
        s.feed_mic(b"\x10" * em_wire.CHUNK_BYTES)
        await _settle()
        assert b"\x10" * em_wire.CHUNK_BYTES in [m for m in ws.sent if isinstance(m, bytes)]

        # Speaker: 20ms slin16 frames (640 bytes) are upsampled ×3 and sent as
        # whole periods, each followed by its own EOS so the Echo never waits
        # on its 1s prime.
        for _ in range(12):            # 240ms → 23040 bytes at 48 kHz → 5 periods
            await ws.inbox.put(b"\x00\x01" * 320)
        await _settle()
        frames = [d for d in dev.data if d[0] == em_wire.SPEAKER_FRAME_TYPE]
        eos = [d for d in dev.data if d == bytes([em_wire.SPEAKER_EOS_TYPE])]
        assert len(frames) == 5
        assert all(len(f) == 1 + em_wire.SPEAKER_BYTES for f in frames)
        assert len(eos) == len(frames)

        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_no_mic_audio_reaches_the_pbx_before_the_call_is_answered():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        s.feed_mic(b"\x10" * em_wire.CHUNK_BYTES)
        await _settle()
        assert not [m for m in ws.sent if isinstance(m, bytes)]
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_flow_control_and_a_full_queue_keep_the_newest_audio():
    async def main():
        dev, ws, hooks, s = _session("out")
        s.state = "connected"
        s._xoff = True
        s.feed_mic(b"\x01" * 4)
        assert s._mic_q.empty()                                   # MEDIA_XOFF: hold off
        s._xoff = False
        for i in range(3):
            s.feed_mic(bytes([i]) * 4)
        await s._on_text(json.dumps({"event": "MEDIA_XOFF"}))
        assert s._mic_q.empty()                                   # and what was queued goes too
        await s._on_text(json.dumps({"event": "MEDIA_XON"}))
        for i in range(em_call.MIC_QUEUE_MAX + 3):
            s.feed_mic(bytes([i]) * 4)
        assert s._mic_q.qsize() == em_call.MIC_QUEUE_MAX
        assert s._mic_q.get_nowait() == bytes([3]) * 4            # the oldest three went
    asyncio.run(main())


def test_pbx_flow_control_and_stray_messages():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        for raw in ("not json", "[1, 2]", json.dumps({"event": "ERROR", "error_text": "x"}),
                    json.dumps({"event": "STATUS"}), json.dumps({"event": "MEDIA_XOFF"})):
            await ws.inbox.put(raw)
        await _until(lambda: s._xoff)
        await ws.inbox.put(json.dumps({"event": "MEDIA_XON"}))
        await _until(lambda: not s._xoff)
        assert s.state == "connected"
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_busy_echo_refuses_a_second_call():
    async def main():
        dev, ws, hooks, s = _session("in")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")

        ws2 = FakeWS()
        s2 = em_call.CallSession(dev, ws2, "in", hooks=hooks, lead_periods=2)
        await asyncio.wait_for(s2.run(), 2)
        assert s2.state == "ended" and ws2.closed
        assert em_call.active(dev) is s          # the first call is untouched
        assert dev.voice_lock.locked()

        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_an_echo_in_a_voice_turn_refuses_a_call():
    async def main():
        dev, ws, hooks, s = _session("in")
        await dev.voice_lock.acquire()
        await asyncio.wait_for(s.run(), 2)
        assert ws.closed and hooks.interrupted == 0
        assert dev.voice_lock.locked()           # still the turn's
        assert not dev.oww_paused.is_set()
    asyncio.run(main())


def test_the_call_ends_when_the_echo_disconnects(monkeypatch):
    """Field, 2026-12-01: an Echo froze mid-call and the call stayed up on
    the PBX for 15 minutes. Losing the Echo must end the call."""
    monkeypatch.setattr(em_call, "DEVICE_CHECK_S", 0.01)

    async def main():
        dev, ws, hooks = FakeDevice(), FakeWS(), Hooks()
        present = {"yes": True}
        s = em_call.CallSession(dev, ws, "out", hooks=hooks, lead_periods=2,
                                is_current=lambda: present["yes"])
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        present["yes"] = False
        await asyncio.wait_for(task, 2)
        assert {"command": "HANGUP"} in _json_sent(ws)
        assert ws.closed and s.state == "ended"
        assert em_call.active(dev) is None and not dev.voice_lock.locked()
    asyncio.run(main())


def test_everything_is_given_back_even_if_a_cleanup_step_fails():
    async def main():
        dev, ws, hooks, s = _session("out")

        async def boom(device):
            raise RuntimeError("db gone")
        hooks.restore = boom
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None
        assert not dev.voice_lock.locked()
        assert not dev.oww_paused.is_set()
        assert hooks.resumed == 1                # the step after the failed one still ran
        # Nothing falls back to streaming: the stored mode could not be put
        # back, so the stream the call opened is stopped.
        assert [m["type"] for m in dev.control][-2:] == ["mic_stop", "ping"]
    asyncio.run(main())


def test_a_failure_inside_the_call_still_cleans_up():
    async def main():
        dev, ws, hooks, s = _session("out")

        async def boom(device_id):
            raise RuntimeError("player")
        hooks.interrupt = boom
        await asyncio.wait_for(s.run(), 2)
        assert s.state == "ended" and em_call.active(dev) is None
        assert not dev.voice_lock.locked() and hooks.restored == 1
        assert hooks.resumed == 0                # the speaker was never taken
    asyncio.run(main())


def test_a_call_belongs_to_the_device_it_was_set_up_on():
    """A reconnect makes a new Device under the same id. Its button and its
    microphone are not the old connection's call's."""
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        assert em_call.active(dev) is s
        assert em_call.active(FakeDevice(dev.device_id)) is None
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_an_echo_without_led_animations_is_sent_none():
    async def main():
        dev, ws, hooks, s = _session("out")
        dev.led_anim_capable = False
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert dev.leds == []
    asyncio.run(main())


# ─── the ends of a call, where two things happen at once ────────────────────

def _mic_opened(dev):
    return [m for m in dev.control
            if m.get("type") == "mic_start" or m.get("owwOnDevice") == "off"]


def test_an_answer_still_being_sent_when_the_pbx_hangs_up_opens_no_microphone():
    """The tap's ANSWER is on its way to a PBX that has just gone. The call
    gives the Echo back; the tap, resuming, must not open it again."""
    async def main():
        dev, ws, hooks, s = _session("in")
        gate, plain_send = asyncio.Event(), ws.send

        async def held_send(m):
            if "ANSWER" in m:
                await gate.wait()
            await plain_send(m)
        ws.send = held_send
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        tap = asyncio.create_task(s.on_button(100))
        await _settle()
        await ws.close()
        await asyncio.wait_for(task, 2)
        gate.set()
        await asyncio.wait_for(tap, 2)
        assert s.state == "ended" and hooks.restored == 1
        assert _mic_opened(dev) == []
        assert not dev.voice_lock.locked() and em_call.active(dev) is None
    asyncio.run(main())


class FakePlane:
    """The Echo's /data socket, as far as a call's end uses it: a ping whose
    pong the test lets through."""

    def __init__(self):
        self.pong = None

    async def ping(self):
        self.pong = asyncio.get_running_loop().create_future()
        return self.pong


def test_the_call_keeps_the_microphone_until_the_echo_has_its_own_mode_back():
    """Between the call's end and the Echo applying its stored mode it is
    still streaming. Those frames are the call's, and go nowhere: not while
    the mode is being put back, not before the Echo reports it has left
    `stream`, and not while frames it sent before that are still arriving."""
    async def main():
        dev, ws, hooks, s = _session("out")
        dev.data_ws = FakePlane()
        restoring, restored = asyncio.Event(), asyncio.Event()

        async def slow_restore(device):
            restoring.set()
            await restored.wait()
        hooks.restore = slow_restore
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        _report(s, "stream")
        await ws.close()
        await asyncio.wait_for(restoring.wait(), 2)
        assert em_call.active(dev) is s and dev.voice_lock.locked()
        s.feed_mic(b"\x01" * 2560)
        assert s._mic_q.empty()
        assert await s.on_button(100) is True         # and a tap starts no turn meanwhile
        restored.set()
        await _settle()
        # The configuration is pushed; the Echo has not reported leaving `stream`.
        assert em_call.active(dev) is s
        _report(s, "local")
        await _until(lambda: dev.data_ws.pong is not None)
        # It has; what it sent before that may still be on its way on /data.
        assert em_call.active(dev) is s
        dev.data_ws.pong.set_result(None)
        for _ in range(5):                            # late frames, still arriving
            s.feed_mic(b"\x01" * 2560)
            await asyncio.sleep(em_call.TAIL_QUIET_S / 2)
            assert em_call.active(dev) is s
        await asyncio.wait_for(task, 2)               # and then none: the call lets go
        assert em_call.active(dev) is None and not dev.voice_lock.locked()
    asyncio.run(main())


def test_an_echo_that_keeps_reporting_stream_is_pushed_again_and_not_let_go(monkeypatch):
    """Device.send_control logs a failed send and returns, so a push that
    never arrived looks like one that did. The Echo's own report is the
    confirmation: without it the mode is pushed again and the call's audio
    stays the call's."""
    monkeypatch.setattr(em_call, "RESTORE_RETRY_S", 0.03)

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        _report(s, "stream")
        await ws.close()
        await _until(lambda: hooks.restored >= 3)
        assert em_call.active(dev) is s and dev.voice_lock.locked()
        _report(s, "local")
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None
    asyncio.run(main())


def test_a_hangup_before_the_echo_reported_streaming_waits_for_the_echos_answer(monkeypatch):
    """The call opened the microphone and ended before the Echo's `stream`
    report arrived. The `local` on record is from before the call and proves
    nothing, however long it stands. The Echo is held until it has answered a
    ping sent after the push: it reads that behind the push, and its answer
    is handled behind its reports."""
    monkeypatch.setattr(em_call, "RESTORE_RETRY_S", 0.05)

    async def main():
        dev, ws, hooks, s = _session("out")
        dev.answers_pings = False
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await _until(lambda: hooks.restored >= 3)     # no answer: pushed again, not let go
        assert em_call.active(dev) is s and dev.voice_lock.locked()
        _report(s, "stream")                          # the late report of the call's stream
        _report(s, "local")
        await asyncio.sleep(0.05)
        assert em_call.active(dev) is s               # a report alone can be an old one
        _pong(s)
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None
    asyncio.run(main())


def test_a_report_from_before_the_push_does_not_confirm_it():
    """The stored mode is read off the loop before it is pushed. A report
    that arrives during that read is older than the push."""
    async def main():
        dev, ws, hooks, s = _session("out")
        dev.answers_pings = False
        read = asyncio.Event()

        async def slow_restore(device):
            hooks.restored += 1
            await read.wait()
        hooks.restore = slow_restore
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        _report(s, "stream")
        await ws.close()
        await _until(lambda: hooks.restored == 1)
        _report(s, "local")                           # of a push made before the hangup
        read.set()
        await _until(lambda: "ping" in dev.wire)
        await asyncio.sleep(0.1)
        assert em_call.active(dev) is s and dev.voice_lock.locked()
        _pong(s)
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None and hooks.restored == 1
    asyncio.run(main())


def test_an_echo_that_was_not_streaming_is_let_go_as_soon_as_it_answers():
    """Put back to its own mode in mid-call and not opened again yet: the push
    changes nothing on the Echo and no report follows it. Its answer to the
    ping says the push was read."""
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await asyncio.wait_for(task, 1)
        assert em_call.active(dev) is None and hooks.restored == 1
        assert dev.wire.count("ping") == 1
    asyncio.run(main())


def test_an_echo_that_dropped_off_is_not_waited_for():
    async def main():
        dev, ws, hooks = FakeDevice(), FakeWS(), Hooks()
        here = [True]
        s = em_call.CallSession(dev, ws, "out", hooks=hooks, is_current=lambda: here[0])
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        _report(s, "stream")
        here[0] = False
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None and not dev.voice_lock.locked()
    asyncio.run(main())


@pytest.mark.parametrize("case", ["streamed before the call", "reports nothing",
                                  "set to stream during the call"])
def test_an_echo_whose_own_mode_is_not_private_is_not_waited_for(monkeypatch, case):
    """Streaming is how that Echo listens ("On the controller", or firmware
    that streams in every mode), or it cannot say: `stream` after the call is
    its own mode, and waiting for it to end would never finish."""
    monkeypatch.setattr(em_call, "RESTORE_RETRY_S", 5.0)

    async def main():
        dev, ws, hooks, s = _session("out")
        if case == "streamed before the call":
            dev.listen_reported = "stream"
        elif case == "reports nothing":
            dev.listen_reported = None
        else:
            async def to_streaming(device):           # saved in the dashboard in mid-call
                device.oww_on_device = "off"
            hooks.restore = to_streaming
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        if case == "set to stream during the call":
            _report(s, "stream")
        await ws.close()
        await asyncio.wait_for(task, 1)
        assert em_call.active(dev) is None and not dev.voice_lock.locked()
    asyncio.run(main())


def test_an_echo_set_to_private_during_the_call_is_held_until_it_confirms():
    """It streamed before the call because that was its mode ("On the
    controller"); the mode was changed in mid-call. What the restore pushes
    is the private mode, and the call's last frames are still on their way."""
    async def main():
        dev, ws, hooks, s = _session("out")
        dev.oww_on_device, dev.listen_reported = "off", "stream"
        dev.answers_pings = False

        async def to_private(device):                 # saved in the dashboard in mid-call
            hooks.restored += 1
            device.oww_on_device = "on"
        hooks.restore = to_private
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await _until(lambda: "ping" in dev.wire)
        await asyncio.sleep(0.1)
        assert em_call.active(dev) is s and dev.voice_lock.locked()
        _report(s, "local")
        _pong(s)
        await asyncio.wait_for(task, 2)
        assert em_call.active(dev) is None and hooks.restored == 1
    asyncio.run(main())


def test_an_echo_whose_wake_is_being_arbitrated_refuses_a_call():
    """Between a private wake and its turn there is the arbitration hold, with
    neither voice_lock nor oww_paused set. A call taking the Echo then would
    have the wake carry on behind it: acknowledge its session, and queue what
    the room said while the call rang for a turn afterwards."""
    async def main():
        dev, ws, hooks, s = _session("in")
        dev.private_turn_task = asyncio.create_task(asyncio.sleep(30))
        try:
            await asyncio.wait_for(s.run(), 2)
            assert ws.closed and hooks.interrupted == 0 and not dev.voice_lock.locked()
            assert em_call.active(dev) is None
        finally:
            dev.private_turn_task.cancel()
    asyncio.run(main())


def test_an_echo_setting_up_a_turn_refuses_a_call():
    """A button turn and a question from Home Assistant set oww_paused before
    they touch the microphone and before they hold voice_lock."""
    async def main():
        dev, ws, hooks, s = _session("in")
        dev.oww_paused.set()
        await asyncio.wait_for(s.run(), 2)
        assert ws.closed and hooks.interrupted == 0
        assert dev.oww_paused.is_set() and not dev.voice_lock.locked()
    asyncio.run(main())


def test_an_echo_put_back_to_its_own_mode_in_mid_call_is_opened_again():
    """Saving configuration in the dashboard pushes the stored mode, which
    stops a private Echo streaming. The Echo reports that, and the call opens
    the stream again: once for each time the Echo had been streaming."""
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        _report(s, "local")                           # no `stream` yet: nothing to put right
        await _settle()
        assert len(_mic_opened(dev)) == 2             # the push and the mic_start, once
        _report(s, "stream")
        _report(s, "local")                           # a save, straight after
        await _until(lambda: len(_mic_opened(dev)) == 4)
        _report(s, "local")                           # it would not stream: not pushed for ever
        await _settle()
        assert len(_mic_opened(dev)) == 4
        _report(s, "stream")
        dev.muted = True
        _report(s, "local")                           # mute is not undone
        await _settle()
        assert len(_mic_opened(dev)) == 4
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_the_call_holds_the_speaker_so_a_ringing_timer_waits():
    """em_alarm rings between bursts only while speaker_busy is 0."""
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        assert dev.speaker_busy == 1
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert dev.speaker_busy == 0
    asyncio.run(main())


def test_a_call_lets_what_is_playing_finish_first(monkeypatch):
    async def main():
        dev, ws, hooks, s = _session("in")
        dev.speaker_busy = 1                          # a timer burst, or an announcement
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await asyncio.sleep(0.1)
        assert s.state == "setup" and dev.data == [] and dev.speaker_busy == 1
        dev.speaker_busy = 0
        await _until(lambda: s.state == "ringing")
        assert dev.speaker_busy == 1
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert dev.speaker_busy == 0
    asyncio.run(main())


def test_a_call_does_not_wait_for_the_speaker_for_ever(monkeypatch):
    monkeypatch.setattr(em_call, "SPEAKER_WAIT_S", 0.05)

    async def main():
        dev, ws, hooks, s = _session("in")
        dev.speaker_busy = 1
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "ringing")
        assert dev.speaker_busy == 2
        await ws.close()
        await asyncio.wait_for(task, 2)
        assert dev.speaker_busy == 1                  # the other owner's claim is untouched
    asyncio.run(main())


def test_a_cancelled_leg_gives_everything_back():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        assert hooks.restored == 1 and hooks.resumed == 1
        assert not dev.voice_lock.locked() and not dev.oww_paused.is_set()
    asyncio.run(main())


def test_a_leg_cancelled_while_it_is_cleaning_up_still_finishes():
    async def main():
        dev, ws, hooks, s = _session("out")
        restoring, restored = asyncio.Event(), asyncio.Event()

        async def slow_restore(device):
            restoring.set()
            await restored.wait()
        hooks.restore = slow_restore
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.close()
        await asyncio.wait_for(restoring.wait(), 2)
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        restored.set()
        await _until(lambda: not dev.voice_lock.locked())
        assert hooks.resumed == 1 and not dev.oww_paused.is_set()
        assert em_call.active(dev) is None
    asyncio.run(main())


def test_a_ring_cut_short_still_ends_its_speaker_stream():
    """speaker_flush makes the Echo discard speaker audio until the EOS of the
    stream it cut. A ring cancelled between its frames and its EOS would leave
    that armed, and the next reply would be discarded."""
    async def main():
        dev, ws, hooks, s = _session("in")
        gate, plain = asyncio.Event(), dev.send_data

        async def stuck_after_first_frame(b):
            await plain(b)
            if b[0] == em_wire.SPEAKER_FRAME_TYPE:
                await gate.wait()
        dev.send_data = stuck_after_first_frame
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: em_wire.SPEAKER_FRAME_TYPE in dev.wire)
        await ws.close()                                    # the caller gives up
        await asyncio.wait_for(task, 2)
        flush = dev.wire.index("speaker_flush")
        assert dev.wire[:flush].count(em_wire.SPEAKER_FRAME_TYPE) == 1
        assert dev.wire[flush - 1] == em_wire.SPEAKER_EOS_TYPE
    asyncio.run(main())


@pytest.mark.parametrize("direction", ["in", "out"])
def test_a_format_other_than_slin16_is_hung_up_before_anything_opens(direction):
    async def main():
        dev, ws, hooks, s = _session(direction)
        task = asyncio.create_task(s.run())
        await ws.inbox.put(json.dumps({"event": "MEDIA_START", "format": "ulaw"}))
        await _until(lambda: {"command": "HANGUP"} in _json_sent(ws))
        assert s.state not in ("ringing", "connected")
        assert _mic_opened(dev) == [] and dev.data == []
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_media_start_that_names_no_format_is_taken_as_slin16():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(json.dumps({"event": "MEDIA_START"}))
        await _until(lambda: s.state == "connected")
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_audio_that_is_not_whole_samples_or_is_far_too_long_is_dropped():
    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected")
        await ws.inbox.put(b"\x01" * 641)
        await ws.inbox.put(bytes(32002))
        await _settle()
        assert dev.data == [] and s.state == "connected"
        for _ in range(20):
            await ws.inbox.put(b"\x01\x00" * 320)
        await _until(lambda: dev.data)                      # and the call goes on
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


# ─── the route: who may open a call leg ──────────────────────────────────────

def _handle(monkeypatch, *, creds=("ast", "s3cret"), header=_basic("ast", "s3cret"),
            path="/call/DEV1?dir=out", devices=None):
    monkeypatch.setattr(em_call, "USERNAME", creds[0])
    monkeypatch.setattr(em_call, "PASSWORD", creds[1])
    monkeypatch.setattr(em_call, "Hooks", Hooks())

    async def main():
        dev = FakeDevice()
        monkeypatch.setattr(em_state, "devices", {"DEV1": dev} if devices is None else devices)
        ws = FakeWS(header)
        task = asyncio.create_task(em_call.handle(ws, path))
        await _settle()
        got_call = em_call.active(dev) is not None
        if got_call:
            await ws.close()
        await asyncio.wait_for(task, 2)
        return got_call, ws
    return asyncio.run(main())


def test_calls_are_refused_until_both_credentials_are_set(monkeypatch):
    """The default. An install that never set them has no call route at all."""
    for creds in (("", ""), ("ast", ""), ("", "s3cret")):
        got_call, ws = _handle(monkeypatch, creds=creds, header=_basic(*creds))
        assert not got_call and ws.closed


def test_a_call_needs_the_right_login_path_and_a_connected_echo(monkeypatch):
    assert _handle(monkeypatch)[0]
    assert not _handle(monkeypatch, header=None)[0]
    assert not _handle(monkeypatch, header=_basic("ast", "wrong"))[0]
    assert not _handle(monkeypatch, path="/call/DEV1?dir=sideways")[0]
    assert not _handle(monkeypatch, path="/call/OTHER")[0]
    assert not _handle(monkeypatch, devices={})[0]


def test_an_echo_with_no_microphone_refuses_a_call(monkeypatch):
    dev = FakeDevice()
    dev.mic_capable = False
    got_call, ws = _handle(monkeypatch, devices={"DEV1": dev})
    assert not got_call and ws.closed


def test_restore_pushes_the_stored_configuration_back(monkeypatch):
    """The call set owwOnDevice off; the Echo's own value is what is in the
    database, and only an Echo stored as streaming gets its stream back."""
    pushed, started = [], []

    async def apply_live_config(device_id, live, effective):
        pushed.append((device_id, effective))
    monkeypatch.setattr(em_call.em_device_config, "apply_live_config", apply_live_config)

    def run(mode, muted):
        monkeypatch.setattr(em_call.db, "get_effective_device_config",
                            lambda device_id: {"owwOnDevice": mode})
        dev = FakeDevice()
        dev.oww_on_device = mode
        dev.muted = muted

        async def mic_start():
            started.append(mode)
        dev.mic_start = mic_start
        asyncio.run(em_call._restore(dev))

    run("on", False)
    assert pushed == [("DEV1", {"owwOnDevice": "on"})] and started == []
    run("off", False)
    assert started == ["off"]
    run("off", True)                             # muted: the Echo would refuse it
    assert started == ["off"]


# ─── the three places a call is asked about ──────────────────────────────────

def _registered(dev, state):
    s = em_call.CallSession(dev, FakeWS(), "in", hooks=Hooks())
    s.state = state
    em_call._calls[dev.device_id] = s
    return s


def test_the_button_goes_to_a_call_before_anything_else():
    async def main():
        dev = FakeDevice()
        s = _registered(dev, "ringing")
        try:
            # No timer, turn or mute attribute exists on this fake: reaching
            # past the call would raise.
            await em_button_events.handle_button_event(
                dev, {"clickType": 138, "down": False, "heldMs": 90})
            assert {"command": "ANSWER"} in _json_sent(s.ws) and s.state == "connected"
            await em_button_events.handle_button_event(
                dev, {"clickType": 138, "down": True, "heldMs": 90})   # a press, not a release
            assert _json_sent(s.ws) == [{"command": "ANSWER"}]
        finally:
            for t in s._tasks:
                t.cancel()
            del em_call._calls[dev.device_id]
    asyncio.run(main())


def test_the_button_is_its_usual_self_once_the_call_has_ended(monkeypatch):
    dismissed = []

    async def dismiss(device_id):
        dismissed.append(device_id)
    monkeypatch.setattr(em_button_events.esphome, "dismiss_timer_alarm", dismiss)

    async def main():
        dev = FakeDevice()
        dev.timer_alarm_task = object()          # a ringing timer: the first thing a tap does
        s = _registered(dev, "ended")            # ended, and still handing the Echo back
        tap = {"clickType": 138, "down": False, "heldMs": 90}
        try:
            await em_button_events.handle_button_event(dev, tap)
        finally:
            del em_call._calls[dev.device_id]
        assert dismissed == [] and s.ws.sent == []
        await em_button_events.handle_button_event(dev, tap)
        assert dismissed == ["DEV1"]
    asyncio.run(main())


def test_the_wake_listener_waits_out_a_call(monkeypatch):
    """During a call the Echo reports `stream`, which for a private Echo reads
    as a listen report still owed. The listener must not wait on that (it
    warns after 30s) or start anything: it waits for the call."""
    reports = []

    async def await_listen_report(device):
        reports.append(device)
        await asyncio.sleep(0)
    monkeypatch.setattr(em_wake_listen.em_private_listen, "await_listen_report",
                        await_listen_report)

    async def main():
        dev = FakeDevice()
        monkeypatch.setattr(em_state, "devices", {"DEV1": dev})
        _registered(dev, "connected")
        task = asyncio.create_task(em_wake_listen.wake_word_listener(dev))
        await asyncio.sleep(0.05)
        assert reports == [] and not task.done()
        em_state.devices.clear()                 # the connection goes; the listener with it
        del em_call._calls["DEV1"]
        await asyncio.wait_for(task, 2)
        assert reports == []
    asyncio.run(main())


# ─── the second echo stage ───────────────────────────────────────────────────

class PassAEC:
    """Records what the stage hands the canceller; returns near unchanged."""

    def __init__(self):
        self.calls = []

    def process(self, near, far):
        self.calls.append((near.copy(), far.copy()))
        return near


def _noise(n, seed):
    return (np.random.default_rng(seed).standard_normal(n) * 3000).astype(np.int16)


def test_the_switch_reads_what_the_addon_and_a_dotenv_write():
    """em_start writes a false add-on option as "0", never "false"."""
    assert all(em_call._on(v) for v in ("1", "true", "True", "on", ""))
    assert not any(em_call._on(v) for v in ("0", "false", "False", " off ", "no"))


def test_estimate_lag_finds_a_delay_in_band():
    sr = 16000
    far = _noise(6 * sr, 1).astype(float)
    near = np.concatenate([np.zeros(4800), far[:-4800]]) * 0.3 + _noise(6 * sr, 2) * 0.05
    assert abs(em_call.estimate_lag(near, far, sr) - 4800) <= 2
    # near ahead of the reference (delayed too much) comes out negative
    assert abs(em_call.estimate_lag(far[4800:], far[:-4800], sr) + 4800) <= 2


def test_estimate_lag_refuses_unrelated_or_short_signals():
    sr = 16000
    assert em_call.estimate_lag(_noise(6 * sr, 3).astype(float),
                                _noise(6 * sr, 4).astype(float), sr) is None
    assert em_call.estimate_lag(np.ones(100), np.ones(100), sr) is None


def test_echo_stage_delays_the_reference():
    aec = PassAEC()
    st = em_call.EchoStage(aec, sr=16000, delay_ms=10)          # 160 samples of silence
    st.push_far(np.arange(1, 1281, dtype="<i2").tobytes())
    out = st.process(_noise(1280, 5).tobytes())
    assert len(out) == 2560
    far = aec.calls[0][1]
    assert not far[:160].any() and far[160] == 1 and far[-1] == 1120
    # An underrun is silence, never stale reference.
    st.process(_noise(1280, 6).tobytes())
    assert list(aec.calls[1][1][:160]) == list(range(1121, 1281)) and not aec.calls[1][1][160:].any()


def test_echo_stage_keeps_its_delay_when_the_microphone_starts_first():
    """The Echo streams before the far end's first audio arrives. Those
    frames must not use up the pre-delay, or `delay_ms` is no longer true."""
    aec = PassAEC()
    st = em_call.EchoStage(aec, sr=16000, delay_ms=10)          # 160 samples
    for seed in range(3):
        st.process(_noise(1280, seed).tobytes())
    st.push_far(np.arange(1, 1281, dtype="<i2").tobytes())
    st.process(_noise(1280, 9).tobytes())
    far = aec.calls[-1][1]
    assert not far[:160].any() and far[160] == 1


def test_echo_stage_keeps_only_what_the_next_frame_needs_while_muted(monkeypatch):
    """A muted Echo sends no microphone audio, so nothing takes the reference
    out. It stays bounded, and aligned for the moment the Echo is unmuted."""
    monkeypatch.setattr(em_call, "ECHO_BACKLOG_S", 0.05)         # 800 samples
    aec = PassAEC()
    st = em_call.EchoStage(aec, sr=16000, delay_ms=10)
    for i in range(0, 4000, 320):
        st.push_far(np.arange(i + 1, i + 321, dtype="<i2").tobytes())
        assert len(st._far) <= (160 + 800 + 320) * 2
    st.process(_noise(1280, 1).tobytes())                        # unmuted; 4160 samples were sent
    far = aec.calls[0][1]
    # Its first frame is the echo of the newest `delay_ms`, not of what was
    # said while it was muted.
    assert far[:160].tolist() == list(range(4001, 4161)) and not far[160:].any()


def test_echo_stage_stays_bounded_when_microphone_frames_go_missing():
    """One microphone frame in ten never arrives. The reference must not grow
    by that frame each time (8s behind after 80s, before this was bounded)."""
    st = em_call.EchoStage(PassAEC(), sr=16000, delay_ms=300)
    frame, most = bytes(2560), 0
    for i in range(1000):                                         # 80s
        st.push_far(frame)
        if i % 10:
            st.process(frame)
        most = max(most, len(st._far))
    assert most <= int((0.3 + em_call.ECHO_BACKLOG_S) * 16000) * 2 + len(frame)


def test_echo_stage_leaves_the_reference_alone_through_ordinary_jitter():
    aec = PassAEC()
    st = em_call.EchoStage(aec, sr=16000, delay_ms=10)
    st.push_far(np.arange(1, 8001, dtype="<i2").tobytes())       # 0.5s, under the backlog
    st.process(_noise(1280, 1).tobytes())
    assert not aec.calls[0][1][:160].any() and aec.calls[0][1][160] == 1


def test_echo_stage_shift_and_realign():
    st = em_call.EchoStage(PassAEC(), sr=16000, delay_ms=300)
    assert st.delay_ms == 300
    assert not st.realign(None)
    assert not st.realign(200 * 16)                              # inside the window
    assert st.realign(380 * 16) and st.delay_ms == 300 + 380 - em_call.ECHO_TARGET_MS
    assert st.realign(-200 * 16) and st.delay_ms == 530 - 200 - em_call.ECHO_TARGET_MS
    st.shift(-5000)
    assert st.delay_ms == 0 and st.realigns == 2


def test_echo_stage_ignores_paths_that_are_not_the_echo():
    """Field, 2026-12-01, with the phone in the Echo's room: peaks at -343ms
    (the caller heard directly) and +770ms (a loop through the phone) walked
    the delay to 0 and to 2s. Neither may move it."""
    st = em_call.EchoStage(PassAEC(), sr=16000, delay_ms=300)
    assert not st.realign(-343 * 16)
    assert not st.realign(770 * 16)
    assert st.delay_ms == 300 and st.realigns == 0
    assert st.realign(38 * 16) and st.delay_ms == 188          # the real echo


def test_echo_stage_checks_only_when_the_far_end_spoke():
    sr = 16000
    st = em_call.EchoStage(PassAEC(), sr=sr, delay_ms=0)
    for _ in range(int(em_call.ECHO_HISTORY_S * sr / 1280) + 1):
        st.process(bytes(2560))                                   # far end silent
    assert not st.due()
    st = em_call.EchoStage(PassAEC(), sr=sr, delay_ms=0)
    for i in range(int(em_call.ECHO_HISTORY_S * sr / 1280) + 1):
        st.push_far(_noise(1280, i).tobytes())
        st.process(bytes(2560))
    assert st.due() and not st.due()                              # and then waits again
    near, far = st.snapshot()
    assert len(near) == len(far) <= em_call.ECHO_HISTORY_S * sr


def test_no_echo_stage_when_switched_off_or_not_installed(monkeypatch):
    assert em_call.make_echo_stage() is None                      # the fixture's off
    monkeypatch.setattr(em_call, "ECHO_FILTER", True)
    import sys
    monkeypatch.setitem(sys.modules, "pywebrtc_audio", None)      # import raises ImportError
    assert em_call.make_echo_stage() is None


def test_a_call_runs_its_mic_through_the_echo_stage(monkeypatch):
    aec = PassAEC()
    monkeypatch.setattr(em_call, "make_echo_stage",
                        lambda sr=16000: em_call.EchoStage(aec, sr=sr, delay_ms=0))

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected" and s._echo is not None)
        await ws.inbox.put(b"\x07\x00" * 1280)                    # the downlink is the reference
        await _settle()
        s.feed_mic(b"\x10" * 2560)
        await _until(lambda: aec.calls)
        assert aec.calls[0][1][0] == 7
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_frames_that_flow_control_drops_still_pass_the_echo_stage(monkeypatch):
    """A frame the stage never saw would leave its reference a frame behind."""
    aec = PassAEC()
    monkeypatch.setattr(em_call, "make_echo_stage",
                        lambda sr=16000: em_call.EchoStage(aec, sr=sr, delay_ms=0))

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected" and s._echo is not None)
        await ws.inbox.put(json.dumps({"event": "MEDIA_XOFF"}))
        await _until(lambda: s._xoff)
        s.feed_mic(b"\x10" * 2560)
        assert len(aec.calls) == 1 and s._mic_q.empty()
        for i in range(em_call.MIC_QUEUE_MAX + 5):                # and so do those a full queue drops
            s._xoff = False
            s._mic_q = asyncio.Queue(maxsize=1)
            s.feed_mic(b"\x10" * 2560)
        assert len(aec.calls) == em_call.MIC_QUEUE_MAX + 6
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_call_realigns_the_reference_off_the_event_loop(monkeypatch):
    aec = PassAEC()
    stage = em_call.EchoStage(aec, sr=16000, delay_ms=300)
    monkeypatch.setattr(em_call, "make_echo_stage", lambda sr=16000: stage)
    monkeypatch.setattr(stage, "due", lambda: True)
    monkeypatch.setattr(stage, "snapshot", lambda: (np.zeros(1), np.zeros(1)))
    monkeypatch.setattr(em_call, "estimate_lag", lambda near, far, sr: 380 * 16)

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected" and s._echo is not None)
        s.feed_mic(b"\x10" * 2560)
        await _until(lambda: stage.realigns == 1 and not s._echo_busy)
        assert stage.delay_ms == 300 + 380 - em_call.ECHO_TARGET_MS
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_a_call_survives_a_failing_echo_stage(monkeypatch):
    class Boom:
        def process(self, near, far):
            raise RuntimeError("aec")
    monkeypatch.setattr(em_call, "make_echo_stage",
                        lambda sr=16000: em_call.EchoStage(Boom(), sr=sr, delay_ms=0))

    async def main():
        dev, ws, hooks, s = _session("out")
        task = asyncio.create_task(s.run())
        await ws.inbox.put(_media_start())
        await _until(lambda: s.state == "connected" and s._echo is not None)
        s.feed_mic(b"\x10" * 2560)
        await _until(lambda: b"\x10" * 2560 in ws.sent)            # the raw mic still flows
        assert s._echo is None
        await ws.close()
        await asyncio.wait_for(task, 2)
    asyncio.run(main())


def test_aec3_cancels_a_delayed_echo():
    """The real canceller, where it is installed (the image; not CI's unit job)."""
    pytest.importorskip("pywebrtc_audio")
    from pywebrtc_audio import EchoCanceller
    sr, f = 16000, 1280
    far = _noise(12 * sr, 7)
    echo_delay = int(0.55 * sr)                                   # longer than AEC3 finds alone
    near = (np.concatenate([np.zeros(echo_delay), far[:-echo_delay]]) * 0.5).astype(np.int16)
    st = em_call.EchoStage(EchoCanceller(sample_rate=sr), sr=sr, delay_ms=0)
    out = []
    for i in range(0, len(far), f):
        st.push_far(far[i:i + f].tobytes())
        out.append(np.frombuffer(st.process(near[i:i + f].tobytes()), "<i2"))
        if st.due():
            st.realign(em_call.estimate_lag(*st.snapshot(), sr))
    out = np.concatenate(out).astype(float)
    tail = slice(-3 * sr, None)
    erle = 20 * np.log10(np.sqrt(np.mean(near[tail].astype(float) ** 2))
                         / np.sqrt(np.mean(out[tail] ** 2)))
    assert st.realigns >= 1
    assert erle > 20
