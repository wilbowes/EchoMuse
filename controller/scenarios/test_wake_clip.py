"""
Wake clips: the audio before a wake arrives after the turn, is stored for
review, and never without the setting (docs/listening.md).
"""

import asyncio
import json
import urllib.request

from harness import wait_for
from test_voice_turn import SPEECH, _reply, room

import em_wake_clip

FRAME = 2560


async def _send_clip(echo, sid: int) -> bytes:
    pcm = b"".join(bytes([i + 1]) * FRAME for i in range(25))
    for i in range(25):
        await echo._data.send(em_wake_clip.build_frame(
            sid, i, pcm[i * FRAME:(i + 1) * FRAME], i == 24))
    return pcm


async def _switch(ctl, device_id: str, on: bool) -> None:
    req = urllib.request.Request(
        f"http://127.0.0.1:{ctl.api_port}/api/devices/{device_id}/wake_clip",
        method="POST", data=json.dumps({"enabled": on}).encode(),
        headers={"Authorization": f"Bearer {ctl.admin_token()}",
                 "Content-Type": "application/json"})
    await asyncio.to_thread(lambda: urllib.request.urlopen(req, timeout=10).read())


def _samples(ctl):
    return ctl.query("SELECT * FROM wake_samples ORDER BY id")


def test_a_wakes_clip_is_stored_only_while_the_setting_is_on(scenario):
    async def body(ctl):
        async with room(ctl) as (echo, ha, tts):
            assert em_wake_clip.FEATURE in echo.features
            _pcm, url = _reply(tts)
            ha.pipeline = lambda h: h.answer("what time is it", "It is noon.", url)

            # Off, as every Echo starts: a clip sent anyway is not kept.
            sid = await echo.wake(SPEECH)
            await wait_for(lambda: echo.voice_eos >= 1 and echo.closed(sid), 20, "the first turn")
            await _send_clip(echo, sid)

            await _switch(ctl, echo.device_id, True)
            await wait_for(lambda: any(m.get("wakeClipUpload") is True for m in echo.sent("config")),
                           10, "the Echo to be told")
            await echo.send({"type": "listen_state", "state": "local", "wakeClips": True})
            await wait_for(lambda: "sends the audio before each wake" in ctl.log(), 10,
                           "the controller to note what the Echo reports")

            rings = echo.rings_off()
            await wait_for(lambda: echo.rings_off() >= max(rings, 1), 20, "the first turn to end")
            sid = await echo.wake(SPEECH, score=0.87)
            await wait_for(lambda: echo.voice_eos >= 2 and echo.closed(sid), 20, "the second turn")
            pcm = await _send_clip(echo, sid)
            await wait_for(lambda: _samples(ctl), 10, "the clip to be stored")

            rows = _samples(ctl)
            assert len(rows) == 1, "only the clip that was asked for"
            assert rows[0]["device_score"] == 0.87 and rows[0]["trigger_source"] == "device"
            wav = ctl.workdir / "recordings" / "wake_samples" / rows[0]["audio_file"]
            assert wav.read_bytes().endswith(pcm)
    scenario(body)
