"""Only HA continuations negotiate a longer listening window."""
import asyncio
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest

import _oww_stub

_oww_stub.install()
try:
    import em_controller
    import em_device
    import em_esphome
    import em_leds
    import em_speechgate
    import em_turn
finally:
    _oww_stub.uninstall()


@pytest.mark.parametrize("private,enabled,capable,expected", [
    (False, True, False, 10),
    (True, True, True, 10),
    (False, False, True, 10),
    (True, True, False, None),
    (False, False, False, None),
])
def test_turn_windows(monkeypatch, private, enabled, capable, expected):
    caps = ["no_speech_timeout_s"] if capable else []
    d = em_device.Device("dev1", "10.0.0.1", caps, None)
    d.wake_word_enabled = enabled
    monkeypatch.setattr(em_device.Device, "private_listening", property(lambda _: private))
    d.follow_up_s = 10
    controls, turns = [], []

    async def send_control(msg):
        if msg["type"] == "mic_start":
            controls.append(msg)

    async def trigger_voice_turn(trigger_label, follow_up_timeout, **kwargs):
        turns.append((trigger_label, follow_up_timeout))
        if len(turns) == 2:
            d.barge_detected = True
            d.barge_decided.set()
        return len(turns) == 1

    monkeypatch.setattr(d, "send_control", send_control)
    monkeypatch.setattr(em_esphome, "trigger_voice_turn", trigger_voice_turn)
    for name in ("leds_listening", "leds_turn_end"):
        monkeypatch.setattr(em_leds, name, AsyncMock())
    monkeypatch.setattr(em_device, "push_device_state", AsyncMock())
    for name in ("interrupt", "resume_interrupted"):
        monkeypatch.setattr(em_controller.em_player, name, AsyncMock())

    initial = "wakeword" if enabled else "button"
    asyncio.run(em_turn.run_voice_locked(d, trigger_label=initial, is_wakeword=enabled))
    assert turns == [(initial, None), ("continuation", expected), ("barge-in", None)]
    start = {"type": "mic_start"}
    if private or not enabled:
        start["lock_mic"] = True
        if capable:
            start["no_speech_timeout_s"] = 10
    assert controls[0] == start


def test_a_turn_opened_by_a_question_carries_its_window(monkeypatch):
    d = em_device.Device("dev1", "10.0.0.1", [], None)
    seen = []

    async def trigger_voice_turn(follow_up_timeout, **kwargs):
        seen.append(follow_up_timeout)
        return False

    monkeypatch.setattr(d, "send_control", AsyncMock())
    monkeypatch.setattr(em_esphome, "trigger_voice_turn", trigger_voice_turn)
    for name in ("leds_listening", "leds_turn_end"):
        monkeypatch.setattr(em_leds, name, AsyncMock())
    monkeypatch.setattr(em_device, "push_device_state", AsyncMock())
    for name in ("interrupt", "resume_interrupted"):
        monkeypatch.setattr(em_controller.em_player, name, AsyncMock())
    for window in (12, None):
        asyncio.run(em_turn.run_voice_locked(
            d, trigger_label="start_conversation", follow_up_timeout=window))
    assert seen == [12, None]


@pytest.mark.parametrize("locked", [False, True])
def test_first_audio_after_six_seconds(monkeypatch, locked):
    satellite = em_esphome.EchoMuseSatellite(
        device_id="G090LF0000000001", label="Test", mac_address="02:EC:00:00:00:01",
        oww_model_id="hey_jarvis_v0.1", on_disconnected_cb=lambda *_: None,
        oww_model_info=None)
    satellite._turn_active = True
    dev = em_device.Device("dev1", "10.0.0.1", [], None)
    dev.mic_gated = locked
    dev.beam_lock = AsyncMock()
    audio = b"\x00\x40" * 1280
    dev.voice_queue.put_nowait(audio)
    dev.voice_queue.put_nowait(em_esphome.VAD_SENTINEL_END)
    sent = []
    monkeypatch.setattr(satellite, "_send_one", sent.append)
    monkeypatch.setattr(em_speechgate, "new_turn", lambda *_: None)
    # Turn starts at zero. The first watchdog poll sees six seconds elapsed.
    times = iter([0.0])
    monkeypatch.setattr(em_esphome, "time", SimpleNamespace(monotonic=lambda: next(times, 6.0)))
    asyncio.run(satellite._stream_mic_audio(dev, preroll_discard=0, follow_up_timeout=10))
    assert satellite._no_speech_timeout is (not locked)
    assert b"".join(msg.data for msg in sent) == (audio if locked else b"")


class _ClockQueue(asyncio.Queue):
    """Queue whose items are (timestamp, payload); each get() advances the clock."""

    def __init__(self, clock):
        super().__init__()
        self._clock = clock

    async def get(self):
        ts, payload = await super().get()
        self._clock.now = ts
        return payload


def _make_turn_fixture(monkeypatch, clock, *, save_utterances=False):
    satellite = em_esphome.EchoMuseSatellite(
        device_id="G090LF0000000001", label="Test", mac_address="02:EC:00:00:00:01",
        oww_model_id="hey_jarvis_v0.1", on_disconnected_cb=lambda *_: None,
        oww_model_info=None)
    satellite._transport = SimpleNamespace(is_closing=lambda: False)
    dev = em_device.Device("dev1", "10.0.0.1", [], None)
    dev.voice_queue = _ClockQueue(clock)
    dev.beam_lock = AsyncMock()
    dev.save_utterances = save_utterances
    sent = []

    def send_one(msg):
        sent.append(msg)
        if getattr(msg, "end", False):
            satellite._tts_event.set()

    monkeypatch.setattr(satellite, "_send_one", send_one)
    monkeypatch.setattr(em_speechgate, "new_turn", lambda *_: None)
    monkeypatch.setattr(em_esphome.em_turn_record, "persist_turn", AsyncMock())
    monkeypatch.setattr(em_esphome.em_events, "push", AsyncMock())
    monkeypatch.setattr(
        em_esphome, "time",
        SimpleNamespace(monotonic=lambda: clock.now, time=lambda: 0.0),
    )
    monkeypatch.setattr(
        em_esphome.em_turn_record, "time",
        SimpleNamespace(monotonic=lambda: clock.now, time=lambda: 0.0),
    )
    return satellite, dev, sent


def test_late_follow_up_speech_gets_full_20s_stream_window(monkeypatch):
    clock = SimpleNamespace(now=0.0)
    satellite, dev, sent = _make_turn_fixture(monkeypatch, clock, save_utterances=True)
    silence = b"\x00\x00" * 1280
    speech = b"\x00\x40" * 1280

    # Wait 14s in a 15s follow-up window, then speak until 33.5s (19.5s of
    # speech — well past the old fixed 20s cap from turn start).
    for item in (
        (0.1, silence),
        (7.0, silence),
        (13.5, silence),
        (14.0, speech),
        (20.5, speech),
        (28.0, speech),
        (33.5, speech),
        (33.9, em_esphome.VAD_SENTINEL_END),
    ):
        dev.voice_queue.put_nowait(item)

    # HA's VAD engaged so the stalled-VAD fallback does not end early.
    orig_beam_lock = dev.beam_lock

    async def lock_and_ha_vad():
        satellite._ha_vad_start.set()
        await orig_beam_lock()

    dev.beam_lock = lock_and_ha_vad
    trace = em_esphome.em_turn_record.TurnTrace(trigger="continuation", t0=0.0)

    async def run():
        with monkeypatch.context() as patch:
            patch.setattr(asyncio.get_running_loop(), "time", lambda: clock.now)
            await satellite.run_esphome_voice_turn(
                dev, on_thinking=AsyncMock(), post_turn_play=AsyncMock(return_value=0),
                trace=trace, preroll_discard=0, follow_up_timeout=15,
            )

    asyncio.run(run())

    audio = b"".join(getattr(m, "data", b"") for m in sent)
    assert len(audio) == 7 * len(speech)
    assert trace.t_vad_end_ms == 33900
    assert not satellite._no_speech_timeout
    assert not satellite._turn_active
    assert len(dev.last_utterance_pcm) == 7 * len(speech)
