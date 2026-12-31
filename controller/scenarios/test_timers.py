"""
Timers ring on the Echo that set them, and are stopped by voice from anywhere
in earshot.
"""

import asyncio
import contextlib
import shutil
import time

from aioesphomeapi import VoiceAssistantTimerEventType as T

from harness import FakeEcho, FakeHA, wait_for
from test_voice_turn import SPEECH, _connect, _reply, room


@contextlib.asynccontextmanager
async def two_echoes(ctl):
    """Two Echoes in one room, each with HA linked to its satellite."""
    pairs = []
    try:
        for serial in ("G0K0SCEN00A1", "G0K0SCEN00B2"):
            echo = FakeEcho(ctl, device_id=serial)
            await echo.connect()
            port = await wait_for(lambda: ctl.esphome_port(serial), 10,
                                  f"{serial}'s satellite port")
            ha = FakeHA(port)
            await _connect(ha)
            pairs.append((echo, ha))
        yield pairs
    finally:
        for echo, ha in pairs:
            await ha.disconnect()
            await echo.close()


def _won_by(ctl, serial: str) -> list[str]:
    return [line.split("won by ", 1)[1] for line in ctl.log().splitlines()
            if f"[{serial}] arbitration" in line and "won by " in line]


def test_a_wake_word_over_a_ringing_timer_goes_to_the_echo_ringing(scenario):
    """#862: …0C95 was ringing; the wake word went to …15LE, which heard it
    first, and the wrong Echo lit. Here the neighbour hears it first AND
    louder, so neither time nor level would give it to the ringer."""
    assert shutil.which("ffmpeg"), "the alarm sound is decoded with ffmpeg"

    async def body(ctl):
        async with two_echoes(ctl) as [(near, _), (ringer, ringer_ha)]:
            ringer_ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_FINISHED, "t1", "pasta", 60, 0, False)
            await wait_for(lambda: ringer.voice, 10, "the alarm to play on the ringing Echo")

            # One utterance, heard by both: the neighbour 60 ms sooner, 20 dB louder.
            near_wake = asyncio.create_task(
                near.wake(SPEECH, level=-40.0, peak=-30.0, barge=False))
            await asyncio.sleep(0.06)
            await ringer.wake(SPEECH, level=-60.0, peak=-50.0, barge=False)
            await near_wake

            await wait_for(lambda: _won_by(ctl, near.device_id) and _won_by(ctl, ringer.device_id),
                           5, "both claims to be decided")
            assert _won_by(ctl, ringer.device_id)[0] == f"{ringer.device_id} (ringing)"
            assert _won_by(ctl, near.device_id)[0].startswith(ringer.device_id)
    scenario(body)


class PlayingEcho(FakeEcho):
    """Plays voice audio in real time. A stream that starts while another is
    still playing shares its playback_stats, as in #373's log."""

    async def _read_data(self, ws) -> None:
        self.streams, self.reports = [], []
        now, until, report = bytearray(), 0.0, None

        async def drained(at: float) -> None:
            await asyncio.sleep(max(0.0, at - time.monotonic()))
            self.reports.append(time.monotonic())
            await self.send({"type": "playback_stats", "periods": 1,
                             "underruns": 0, "stats": {}})

        async for raw in ws:
            if not isinstance(raw, bytes) or not raw:
                continue
            if raw[0] == 0x02:
                if not now:
                    began = time.monotonic()
                now += raw[1:]
                self.voice += raw[1:]
                until = max(until, time.monotonic()) + (len(raw) - 1) / 96000
            elif raw[0] == 0x03:
                self.streams.append((began, bytes(now)))
                now = bytearray()
                if report is None or report.done():
                    report = asyncio.create_task(drained(until))


def test_an_announcement_over_a_ringing_timer_plays_and_the_ring_goes_on(scenario, monkeypatch):
    """#373: Home Assistant announces "your timer is done" as the timer rings.
    Both were sent at once, the Echo reported once, and the ring stayed silent
    for the announcement's 13s backstop."""
    assert shutil.which("ffmpeg"), "the alarm sound is decoded with ffmpeg"
    monkeypatch.setattr("test_voice_turn.FakeEcho", PlayingEcho)

    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            said, url = _reply(tts, "done.wav", 1.5)
            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_FINISHED, "t1", "pasta", 60, 0, False)
            await wait_for(lambda: echo.voice, 10, "the alarm to ring")
            await ha.client.send_voice_assistant_announcement_await_response(
                url, 30, "Your pasta timer is done.")
            await wait_for(lambda: len(echo.streams) > 2, 20, "the ring to resume")
            chime = echo.streams[0][1]
            same = [i for i, (_, pcm) in enumerate(echo.streams) if abs(len(pcm) - len(said)) < 8192]
            assert same == [1], (
                f"the announcement was not sent whole, on its own, after the chime it "
                f"interrupted: streams of {[len(p) for _, p in echo.streams]} bytes")
            assert echo.streams[1][0] >= echo.reports[0], "the announcement played over the chime"
            gap = echo.streams[2][0] - echo.reports[1]
            assert echo.streams[2][1] == chime and gap < 3, f"the ring came back after {gap:.1f}s"
    scenario(body)


def test_an_announcement_chime_and_message_stay_together_under_a_timer(scenario, monkeypatch):
    """The Echo rang between an announcement's chime and its message, and its
    amber light went out part way through: it is renewed once per ring, for 5 s,
    and an announcement holds the next ring back (15LE, 2026-12-31)."""
    assert shutil.which("ffmpeg"), "the alarm sound is decoded with ffmpeg"
    monkeypatch.setattr("test_voice_turn.FakeEcho", PlayingEcho)

    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            chime, chime_url = _reply(tts, "chime.wav", 1.5)
            said, url = _reply(tts, "done.wav", 4.0)
            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_FINISHED, "t1", "pasta", 60, 0, False)
            await wait_for(lambda: echo.voice, 10, "the alarm to ring")
            await ha.client.send_voice_assistant_announcement_await_response(
                url, 30, "Your pasta timer is done.", preannounce_media_id=chime_url)
            await wait_for(lambda: len(echo.streams) > 2, 20, "the ring to resume")
            ring = echo.streams[0][1]
            lengths = [len(p) for _, p in echo.streams]
            assert abs(lengths[1] - len(chime) - len(said)) < 16384, (
                f"the chime and the message were not one stream: {lengths} bytes")
            assert echo.streams[2][1] == ring
            back = echo.streams[2][0]
            lights = [(at, m["anim"]) for at, m in zip(echo.control_at, echo.control)
                      if m.get("type") == "led_anim" and at < back - 0.5]
            first = next(i for i, (_, a) in enumerate(lights) if a.get("colors") == [[255, 170, 0]])
            lights = lights[first:]
            assert all(a.get("colors") == [[255, 170, 0]] for _, a in lights), lights
            dark = back - max(at + a["ttlSec"] for at, a in lights)
            assert dark < 0, f"the timer's light went out {dark:.1f}s before the next ring"
    scenario(body)
