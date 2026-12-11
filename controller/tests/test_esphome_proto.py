"""Compatibility with the ESPHome wake-word verification wire protocol."""

import em_esphome

from esphome import message_registry
from esphome.feature_flags import VoiceAssistantFeature, VoiceAssistantSubscriptionFlag
from esphome.vendor import api_pb2


def test_voice_assistant_request_wake_word_audio_round_trip():
    request = api_pb2.VoiceAssistantRequest(
        start=True,
        wake_word_id="hey_jarvis",
        wake_word_audio_bytes=48000,
        wake_word_probability=0.75,
        wake_word_probability_cutoff=0.5,
    )
    fields = request.DESCRIPTOR.fields_by_name
    assert [fields[name].number for name in (
        "wake_word_id", "wake_word_audio_bytes", "wake_word_probability",
        "wake_word_probability_cutoff",
    )] == [6, 7, 8, 9]
    msg_type, wire = message_registry.encode(request)
    assert message_registry.decode(msg_type, wire) == request


def test_voice_assistant_subscription_round_trip():
    request = api_pb2.SubscribeVoiceAssistantRequest(subscribe=True, flags=8)
    msg_type, wire = message_registry.encode(request)
    assert wire == b"\x08\x01\x10\x08"
    assert message_registry.decode(msg_type, wire) == request


def test_wake_word_verification_constants():
    assert api_pb2.VoiceAssistantEvent.VOICE_ASSISTANT_WAKE_WORD_REJECTED == 13
    assert VoiceAssistantFeature.WAKE_WORD_AUDIO == 1 << 7
    assert VoiceAssistantSubscriptionFlag.API_AUDIO == 1 << 2
    assert VoiceAssistantSubscriptionFlag.WAKE_WORD_AUDIO == 1 << 3


def test_wake_word_audio_is_not_advertised():
    satellite = em_esphome.EchoMuseSatellite(
        device_id="G090LF0000000001", label="Test",
        mac_address="02:EC:00:00:00:01", oww_model_id="hey_jarvis",
        oww_model_info=None, on_disconnected_cb=lambda *_: None,
    )
    (response,) = satellite.handle_message(api_pb2.DeviceInfoRequest())
    assert not response.voice_assistant_feature_flags & VoiceAssistantFeature.WAKE_WORD_AUDIO
