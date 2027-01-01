"""Custom cue lifecycle and config input contract."""
import asyncio
import base64
import unittest

import em_config_types as types
from em_notification_cues import TurnCues


class Device:
    notification_cues_capable = True
    notification_processing = True
    notification_delay_ms = 20

    def __init__(self):
        self.calls = []

    async def play_cue(self, name):
        self.calls.append(name)


class TestTurnCues(unittest.IsolatedAsyncioTestCase):
    async def test_fast_silent_action(self):
        d = Device()
        turn = TurnCues(d)
        turn.thinking()
        turn.speech_result("lights on")
        turn.complete = True
        await turn.finish()
        self.assertEqual(d.calls, ["completion"])

    async def test_slow_silent_action_replaces_processing(self):
        d = Device()
        turn = TurnCues(d)
        turn.thinking()
        turn.thinking()  # duplicate VAD endpoint must not play twice
        await asyncio.sleep(.06)
        turn.speech_result("lights on")
        turn.complete = True
        await turn.finish()
        self.assertEqual(d.calls, ["processing", "stop_processing", "completion"])

    async def test_reply_cancels_pending_processing(self):
        d = Device()
        turn = TurnCues(d)
        turn.thinking()
        turn.reply()
        await asyncio.sleep(.06)
        turn.complete = True
        await turn.finish()
        self.assertEqual(d.calls, [])

    async def test_reply_stops_playing_processing(self):
        d = Device()
        turn = TurnCues(d)
        turn.thinking()
        await asyncio.sleep(.06)
        turn.reply()
        await turn.finish()
        self.assertEqual(d.calls, ["processing", "stop_processing"])

    async def test_error_and_quiet_errors(self):
        for code in ("tts-failed", "cloud-auth-failed",
                     "duplicate_wake_up_detected", "stt-no-text-recognized"):
            d = Device()
            turn = TurnCues(d)
            turn.thinking()
            turn.failed(code)
            turn.speech_result("test")
            turn.complete = True
            await turn.finish()
            self.assertEqual(d.calls, ["error"] if code in
                             ("tts-failed", "cloud-auth-failed") else [])

    async def test_cancel_after_processing(self):
        d = Device()
        turn = TurnCues(d)
        turn.thinking()
        await asyncio.sleep(.06)
        turn.speech_result("test")
        turn.complete = True
        await turn.finish(cancelled=True)
        self.assertEqual(d.calls, ["processing", "stop_processing"])

    async def test_no_speech_and_legacy(self):
        for capable, text in ((True, ""), (False, "lights on")):
            d = Device()
            d.notification_cues_capable = capable
            turn = TurnCues(d)
            turn.speech_result(text)
            turn.complete = True
            await turn.finish()
            self.assertEqual(d.calls, [])

    async def test_unconfigured_processing(self):
        d = Device()
        d.notification_processing = False
        turn = TurnCues(d)
        turn.thinking()
        await asyncio.sleep(.06)
        await turn.finish()
        self.assertEqual(d.calls, [])

    async def test_feedback_failure_does_not_abort_turn(self):
        class Disconnected(Device):
            async def play_cue(self, name):
                raise ConnectionError("disconnected")
        turn = TurnCues(Disconnected())
        turn.thinking()
        await asyncio.sleep(.06)
        turn.failed("tts-failed")
        await turn.finish()


class TestCueConfig(unittest.TestCase):
    def test_encoded_pcm_limit_and_validation(self):
        good = base64.b64encode(bytes(96000)).decode()
        self.assertEqual(types.invalid_keys({"notificationWake": good}), [])
        for invalid in ("not base64!", "YQ==", good+"AAAA", 3, None):
            self.assertEqual(types.invalid_keys({"notificationWake": invalid}),
                             ["notificationWake"])
        self.assertEqual(types.invalid_keys({"notificationWake": ""}), [])
        self.assertTrue(types.problems({"notificationWake": "invalid"}, {}))

    def test_delay_volume_bounds(self):
        for key, max_value in (("notificationDelayMs", 2000), ("notificationVolume", 100)):
            for valid in (0, max_value):
                self.assertEqual(types.invalid_keys({key: valid}), [])
            for invalid in (-1, max_value + 1, 0.5, True):
                self.assertEqual(types.invalid_keys({key: invalid}), [key])


if __name__ == "__main__":
    unittest.main()
