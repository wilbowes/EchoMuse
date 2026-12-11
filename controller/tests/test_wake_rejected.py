"""Home Assistant's wake-word verification can decline an otherwise valid wake."""

import logging

import _oww_stub

_oww_stub.install()
try:
    import em_esphome
finally:
    _oww_stub.uninstall()

from esphome.vendor import api_pb2  # noqa: E402
from esphome.vendor.api_pb2 import VoiceAssistantEvent as ET  # noqa: E402


def satellite() -> "em_esphome.EchoMuseSatellite":
    s = em_esphome.EchoMuseSatellite(
        device_id="G090LF0000000001", label="Test", mac_address="02:EC:00:00:00:01",
        oww_model_id="hey_jarvis_v0.1", on_disconnected_cb=lambda *_: None,
        oww_model_info=None)
    s._turn_active = True
    return s


def send(s, event_type, **data) -> None:
    msg = api_pb2.VoiceAssistantEventResponse(event_type=event_type)
    for name, value in data.items():
        msg.data.add(name=name, value=value)
    s._handle_voice_event(msg)


def test_rejection_unblocks_the_turn_without_becoming_a_pipeline_error(caplog):
    s = satellite()
    send(s, ET.VOICE_ASSISTANT_RUN_START)
    caplog.set_level(logging.INFO, logger="echomuse.esphome")
    send(s, ET.VOICE_ASSISTANT_WAKE_WORD_REJECTED, reason="wake-word-not-verifiable")

    assert any("wake-word-not-verifiable" in record.message for record in caplog.records)
    assert s._wake_rejected
    assert s._run_finished
    assert not s._pipeline_error
    assert s._ha_vad_end.is_set()
    assert s._tts_event.is_set()
    assert s._tts_abort.is_set()
    assert not s._continue_conversation


def test_run_end_after_rejection_has_no_additional_effects():
    s = satellite()
    send(s, ET.VOICE_ASSISTANT_RUN_START)
    send(s, ET.VOICE_ASSISTANT_WAKE_WORD_REJECTED, reason="not-verifiable")
    state = (
        s._run_finished,
        s._ha_never_started,
        s._ha_ended_early,
        s._pipeline_error,
    )

    send(s, ET.VOICE_ASSISTANT_RUN_END)

    assert state == (
        s._run_finished,
        s._ha_never_started,
        s._ha_ended_early,
        s._pipeline_error,
    )
    assert s._wake_rejected


def test_the_run_barrier_still_discards_rejection_events():
    s = satellite()
    s._barrier.abort()
    s._barrier.begin_turn()

    send(s, ET.VOICE_ASSISTANT_WAKE_WORD_REJECTED, reason="stale")

    assert not s._wake_rejected
    assert s._barrier.active


def test_rejection_is_a_neutral_activity_outcome_not_a_failure():
    from pathlib import Path
    import em_diagnose
    import em_leds

    controller = Path(em_esphome.__file__).parent
    dashboard = (controller / "static" / "dashboard.jsx").read_text()

    assert "wake_rejected" not in em_diagnose.FAILED_OUTCOMES
    assert "wake_rejected" not in em_leds._OUTCOME_ANIM
    assert "Rejected by Home Assistant" in dashboard


def test_rejection_cleanup_closes_session_and_releases_turn_resources():
    from pathlib import Path

    controller = Path(em_esphome.__file__).parent
    source = (controller / "em_turn.py").read_text()

    assert 'listen_close_reason = "wake_rejected"' in source
    assert "await device.listen_close(reason=listen_close_reason)" in source
    assert "em_state.wake_arbiter.release(device.device_id)" in source
    assert "await em_player.resume_interrupted(device.device_id)" in source
