"""
Announcements Home Assistant sends, as the person in the room meets them.
"""

import asyncio

from harness import wait_for
from test_voice_turn import _reply, room


def test_the_action_button_stops_an_announcement_and_asks_nothing(scenario):
    """2026-12-28, on 15LE: a press over an announcement left it talking and
    started a turn, which heard the announcement as the question. The answer
    then waited for it to end, with the ring on "thinking" for 26 s."""
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            _, long_url = _reply(tts, "long.wav", seconds=30)
            said = asyncio.create_task(
                ha.client.send_voice_assistant_announcement_await_response(
                    long_url, 60, "a long message"))
            await wait_for(lambda: echo.voice, 15, "the announcement to start")

            await echo.send({"type": "button", "clickType": 138, "down": True})
            await echo.send({"type": "button", "clickType": 138, "down": False, "heldMs": 80})
            await wait_for(lambda: echo.sent("speaker_flush"), 3, "the Echo to be told to stop")
            finished = await asyncio.wait_for(said, 5)
            assert not finished.success, "HA must not be told it was heard"
            # 4 s of lead, of a 30 s message at 48 kHz mono.
            assert len(echo.voice) < 10 * 48000 * 2, "the rest was still sent"
            assert not ha.starts, "a press that stops an announcement asks nothing"

            # The next announcement is not caught by that press.
            before, (_, url) = len(echo.voice), _reply(tts, "next.wav")
            finished = await ha.client.send_voice_assistant_announcement_await_response(
                url, 30, "another message")
            assert finished.success and len(echo.voice) > before
    scenario(body)
