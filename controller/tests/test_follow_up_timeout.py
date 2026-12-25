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
    monkeypatch.setattr(em_esphome, "FOLLOW_UP_TIMEOUT", 10)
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
    monkeypatch.setattr(em_speechgate, "new_turn", lambda: None)
    # Turn starts at zero. The first watchdog poll sees six seconds elapsed.
    times = iter([0.0])
    monkeypatch.setattr(em_esphome, "time", SimpleNamespace(monotonic=lambda: next(times, 6.0)))
    asyncio.run(satellite._stream_mic_audio(dev, preroll_discard=0, follow_up_timeout=10))
    assert satellite._no_speech_timeout is (not locked)
    assert b"".join(msg.data for msg in sent) == (audio if locked else b"")
