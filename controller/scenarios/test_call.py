"""
A telephone call on an Echo (docs/calls.md), through the real controller.

The PBX is a websocket client speaking Asterisk's chan_websocket messages, as
em_call's module docstring gives them. What is asserted is what the person at
the Echo and the person on the phone would notice: it rings, a tap answers,
each hears the other, and afterwards the Echo answers its wake word as before.
"""

import asyncio
import base64
import json
import struct

import websockets

import harness
from harness import wait_for
from test_voice_turn import SPEECH, _reply, _turn_row, room

# The echo filter is off so the scenario can compare microphone audio byte for
# byte; tests/test_call.py covers the filter.
LOGIN = {"EM_CALL_USERNAME": "pbx", "EM_CALL_PASSWORD": "a-long-random-value",
         "EM_CALL_ECHO_FILTER": "0"}
AUTH = {"Authorization": "Basic " + base64.b64encode(
    f"{LOGIN['EM_CALL_USERNAME']}:{LOGIN['EM_CALL_PASSWORD']}".encode()).decode()}


def _dial(ctl, echo, direction, headers=AUTH):
    return websockets.connect(
        f"ws://127.0.0.1:{ctl.port}/call/{echo.device_id}?dir={direction}",
        additional_headers=headers, max_size=None)


def _mode_pushes(echo):
    return [m["owwOnDevice"] for m in echo.sent("config") if "owwOnDevice" in m]


async def _collect(pbx, commands: list, audio: bytearray) -> None:
    async for msg in pbx:
        if isinstance(msg, bytes):
            audio.extend(msg)
        else:
            commands.append(json.loads(msg))


def test_a_call_rings_is_answered_carries_both_voices_and_leaves_the_echo_as_it_was(scenario):
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            commands, heard_by_phone = [], bytearray()
            async with _dial(ctl, echo, "in") as pbx:
                reader = asyncio.create_task(_collect(pbx, commands, heard_by_phone))
                await pbx.send(json.dumps({"event": "MEDIA_START", "format": "slin16",
                                           "optimal_frame_size": 640, "ptime": 20}))

                # It rings, and nothing has opened the microphone.
                await wait_for(lambda: len(echo.voice) > 0, 5, "the Echo to ring")
                assert any((m.get("anim") or {}).get("pattern") == "pulse"
                           for m in echo.sent("led_anim"))
                assert "off" not in _mode_pushes(echo)
                assert commands == []

                # A tap on the action button answers.
                await echo.send({"type": "button", "clickType": 138, "down": False, "heldMs": 90})
                await wait_for(lambda: {"command": "ANSWER"} in commands, 5, "the answer")
                await wait_for(lambda: "off" in _mode_pushes(echo) and echo.sent("mic_start"),
                               5, "the Echo to be told to stream for the call")
                assert not ha.starts, "the tap started a voice turn as well as answering"
                await echo.send({"type": "listen_state", "state": "stream"})

                # The phone hears the Echo: mic frames arrive unchanged.
                said = harness.tone(0.8, harness.MIC_RATE, hz=300)
                frames = [said[i:i + harness.FRAME_BYTES]
                          for i in range(0, len(said), harness.FRAME_BYTES)]
                for seq, frame in enumerate(frames):
                    await echo._data.send(bytes([0x01]) + struct.pack(">H", seq) + frame)
                await wait_for(lambda: len(heard_by_phone) >= len(said), 5,
                               "the Echo's voice to reach the phone")
                assert bytes(heard_by_phone[:len(said)]) == said
                assert not ha.starts and not ha.audio, "call audio reached Home Assistant"

                # The Echo hears the phone: 16 kHz in, 48 kHz speaker periods out.
                rang, eos_before = len(echo.voice), echo.voice_eos
                caller = harness.tone(0.5, harness.MIC_RATE, hz=500)
                for i in range(0, len(caller), 640):
                    await pbx.send(caller[i:i + 640])
                await wait_for(lambda: len(echo.voice) - rang >= 4096 * 10, 5,
                               "the caller's voice to reach the Echo's speaker")
                assert echo.voice_eos > eos_before

                # The phone hangs up.
                reader.cancel()
            await wait_for(lambda: _mode_pushes(echo)[-1:] == ["on"], 5,
                           "the Echo's own listening mode to be put back")
            # The call ends once the Echo reports it is no longer streaming.
            assert "call ended" not in ctl.log()
            await echo.send({"type": "listen_state", "state": "local"})
            await wait_for(lambda: "call ended" in ctl.log(), 5, "the call to end")

            # And it is an assistant again: wake word, question, answer.
            reply_pcm, url = _reply(tts)
            ha.pipeline = lambda h: h.answer("what time is it", "It is noon.", url)
            before = echo.voice_eos
            await echo.wake(SPEECH)
            await wait_for(lambda: echo.voice_eos > before and reply_pcm[:4096] in bytes(echo.voice),
                           20, "a reply after the call")
            assert (await _turn_row(ctl, echo, 1))["outcome"] == "ok"
    scenario(body, **LOGIN)


def test_a_call_the_echo_placed_connects_without_a_tap_and_a_tap_hangs_up(scenario):
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            commands, audio = [], bytearray()
            async with _dial(ctl, echo, "out") as pbx:
                reader = asyncio.create_task(_collect(pbx, commands, audio))
                await pbx.send(json.dumps({"event": "MEDIA_START", "format": "slin16"}))
                await wait_for(lambda: "off" in _mode_pushes(echo) and echo.sent("mic_start"),
                               5, "the call to connect")
                assert commands == []            # Asterisk answers this leg itself
                await echo.send({"type": "button", "clickType": 138, "down": False, "heldMs": 90})
                await wait_for(lambda: {"command": "HANGUP"} in commands, 5, "the hangup")
                reader.cancel()
            await wait_for(lambda: _mode_pushes(echo)[-1:] == ["on"], 5,
                           "the Echo's own listening mode to be put back")
    scenario(body, **LOGIN)


def test_an_echo_put_back_to_its_own_mode_in_mid_call_is_opened_again(scenario):
    """Saving configuration in the dashboard pushes the stored mode, and a
    private Echo stops streaming. The call follows what the Echo reports."""
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            commands, audio = [], bytearray()
            async with _dial(ctl, echo, "out") as pbx:
                reader = asyncio.create_task(_collect(pbx, commands, audio))
                await pbx.send(json.dumps({"event": "MEDIA_START", "format": "slin16"}))
                await wait_for(lambda: _mode_pushes(echo).count("off") == 1, 5, "the call to connect")
                await echo.send({"type": "listen_state", "state": "stream"})
                await echo.send({"type": "listen_state", "state": "local"})
                await wait_for(lambda: _mode_pushes(echo).count("off") == 2, 5,
                               "the call to open the microphone again")
                await echo.send({"type": "listen_state", "state": "stream"})
                reader.cancel()
            await wait_for(lambda: _mode_pushes(echo)[-1:] == ["on"], 5,
                           "the Echo's own listening mode to be put back")
            await asyncio.sleep(0.5)
            assert "call ended" not in ctl.log()     # not before the Echo says it stopped
            await echo.send({"type": "listen_state", "state": "local"})
            await wait_for(lambda: "call ended" in ctl.log(), 5, "the call to end")
    scenario(body, **LOGIN)


def test_the_wake_word_while_a_call_rings_is_neither_a_turn_nor_a_barge(scenario):
    """The private listener sees a locked voice_lock and a busy speaker, which
    during a reply means a barge: the ring would be flushed and the session's
    audio queued for a turn."""
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            commands, audio = [], bytearray()
            async with _dial(ctl, echo, "in") as pbx:
                reader = asyncio.create_task(_collect(pbx, commands, audio))
                await pbx.send(json.dumps({"event": "MEDIA_START", "format": "slin16"}))
                await wait_for(lambda: len(echo.voice) > 0, 5, "the Echo to ring")
                flushes = len(echo.sent("speaker_flush"))
                sid = await echo.wake(harness.tone(0.3, harness.MIC_RATE, hz=300))
                await wait_for(lambda: echo.closed(sid), 5, "the wake to be declined")
                await asyncio.sleep(0.3)
                assert len(echo.sent("speaker_flush")) == flushes, "the ring was cut short"
                assert not echo.sent("listen_ack") and not ha.starts
                assert "Barge-in" not in ctl.log()

                # It still rings, and the button still answers.
                await echo.send({"type": "button", "clickType": 138, "down": False, "heldMs": 90})
                await wait_for(lambda: {"command": "ANSWER"} in commands, 5, "the answer")
                reader.cancel()
            await wait_for(lambda: "call ended" in ctl.log(), 5, "the call to end")
    scenario(body, **LOGIN)


def test_home_assistant_does_not_reach_into_a_call(scenario):
    """An announcement is not played over a call, and a question Home
    Assistant asks waits for the call's end before it opens the microphone."""
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            _, url = _reply(tts)
            commands, audio = [], bytearray()
            async with _dial(ctl, echo, "out") as pbx:
                reader = asyncio.create_task(_collect(pbx, commands, audio))
                await pbx.send(json.dumps({"event": "MEDIA_START", "format": "slin16"}))
                await wait_for(lambda: echo.sent("mic_start"), 5, "the call to connect")
                stops, spoken = len(echo.sent("mic_stop")), len(echo.voice)

                said = await ha.client.send_voice_assistant_announcement_await_response(url, 10, "Dinner")
                assert said.success is False
                asked = asyncio.create_task(
                    ha.client.send_voice_assistant_announcement_await_response(
                        url, 10, "Who is it?", start_conversation=True))
                assert (await asked).success is False
                await asyncio.sleep(0.5)
                assert len(echo.voice) == spoken, "an announcement played over the call"
                assert len(echo.sent("mic_stop")) == stops, "the call's microphone was stopped"
                assert not [m for m in echo.sent("mic_start") if m.get("lock_mic")]
                assert not ha.starts
                reader.cancel()
            # The call is over: now the question's turn opens the microphone.
            await wait_for(lambda: [m for m in echo.sent("mic_start") if m.get("lock_mic")],
                           10, "the question to be listened for once the call ended")
    scenario(body, **LOGIN)


def test_no_call_reaches_an_echo_without_the_login_or_before_one_is_set(scenario):
    async def refused(ctl, echo, headers):
        async with _dial(ctl, echo, "out", headers) as pbx:
            await wait_for(lambda: pbx.close_code is not None, 5, "the leg to be closed")

    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            mic_starts = len(echo.sent("mic_start"))
            await refused(ctl, echo, None)
            await refused(ctl, echo, {"Authorization": "Basic " + base64.b64encode(b"pbx:wrong").decode()})
            assert len(echo.sent("mic_start")) == mic_starts, "a refused call opened the microphone"
            assert "off" not in _mode_pushes(echo)
            assert ctl.log().count("refused") == 2
    scenario(body, **LOGIN)


def test_calls_are_off_until_a_login_is_set(scenario):
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            async with _dial(ctl, echo, "out") as pbx:
                await wait_for(lambda: pbx.close_code is not None, 5, "the leg to be closed")
            assert "call credentials are not set" in ctl.log()
            assert "off" not in _mode_pushes(echo)
    scenario(body)
