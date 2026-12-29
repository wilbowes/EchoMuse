"""
Wake clips from a privately listening Echo (em_wake_clip): what is stored, what
is refused, and the per-Echo switch that asks for them.
"""

import asyncio
import json
from types import SimpleNamespace

import pytest

pytest.importorskip("aiohttp")
from aiohttp.test_utils import make_mocked_request  # noqa: E402

import em_config_sections  # noqa: E402
import em_listen  # noqa: E402
import em_routes_devices as routes  # noqa: E402
import em_wake_clip  # noqa: E402
import em_wake_samples  # noqa: E402
from test_ssh_route import env  # noqa: E402,F401

WAKE = {"session": 7, "score": 0.87, "threshold": 0.5, "model": "Hey_EchoMuse"}


def clip(session=7, frames=25, start=0):
    return [em_wake_clip.build_frame(session, i, bytes([i + 1]) * 2560, i == frames - 1)
            for i in range(start, frames)]


def run(frames, wanted=True, wake=WAKE):
    a = em_wake_clip.Assembler()
    if wake:
        a.note_wake(wake, "configured", 1000.0)
    return a, [s for f in frames if (s := a.frame(f, wanted)) is not None]


def test_a_whole_clip_becomes_one_sample_with_its_wake():
    _, got = run(clip())
    assert len(got) == 1
    assert got[0]["pcm"] == b"".join(bytes([i + 1]) * 2560 for i in range(25))
    assert {k: v for k, v in got[0].items() if k != "pcm"} == {
        "kind": "trigger", "score": None, "trigger_source": "device",
        "model": "Hey_EchoMuse", "device_score": 0.87, "threshold": 0.5, "ts": 1000.0}


@pytest.mark.parametrize("frames, kw", [
    (clip(), {"wanted": False}),                 # nobody asked for it
    (clip(), {"wake": None}),                    # no wake behind it
    (clip(session=8), {}),                       # another session's
    (clip(start=1), {}),                         # its start is missing
    (clip()[:10] + clip()[11:], {}),             # a frame lost in the middle
    (clip()[:-1], {}),                           # never finished
    ([b"\x0b\x00"], {}),                         # shorter than its header
])
def test_nothing_else_is_stored(frames, kw):
    assert run(frames, **kw)[1] == []


def test_a_clip_cannot_grow_without_bound():
    n = em_wake_samples.MAX_CLIP_BYTES // 2560 + 2
    frames = [em_wake_clip.build_frame(7, i, bytes(2560), i == n - 1) for i in range(n)]
    a, got = run(frames)
    assert got == [] and len(a._pcm) == 0


def test_a_clip_cut_short_by_the_next_wake_does_not_spoil_that_one():
    a = em_wake_clip.Assembler()
    a.note_wake(WAKE, "", 1.0)
    a.note_wake({**WAKE, "session": 8}, "", 2.0)
    got = [s for f in clip(7)[:5] + clip(8) if (s := a.frame(f, True))]
    assert [s["ts"] for s in got] == [2.0]


def test_malformed_wakes_are_ignored():
    a = em_wake_clip.Assembler()
    for bad in ({}, {"session": "x"}, {"session": 3, "score": "loud"}):
        a.note_wake(bad, "", 1.0)
    assert a._wakes == {}


def test_only_a_report_of_private_listening_says_clips_are_on():
    caps = ["mic", "oww_local_only"]
    assert em_listen.resolve("on", caps, "local", "", True).clips is True
    assert em_listen.resolve("on", caps, "local").clips is False
    assert em_listen.resolve("on", caps, "degraded", "", True).clips is False
    assert em_listen.resolve("off", caps, "stream", "", True).clips is False


def test_it_is_off_by_default_and_never_the_fleets():
    assert em_config_sections.DEVICE_KEY_DEFAULTS["wakeClipUpload"] is False
    assert not any("wakeClipUpload" in s["keys"] for s in em_config_sections.SECTIONS.values())


def _post(body, device_id="dev"):
    req = make_mocked_request("POST", f"/api/devices/{device_id}/wake_clip",
                              match_info={"id": device_id})

    async def _json():
        return body
    req.json = _json
    resp = asyncio.run(routes._post_device_wake_clip.__wrapped__(req))
    return resp.status, json.loads(resp.text)


def test_the_switch_stores_pushes_and_keeps_the_rest(env):  # noqa: F811
    env.devices["dev"] = SimpleNamespace(capabilities=["wake_clip"])
    assert _post({"enabled": True})[0] == 200
    assert env.db.config == {"owwModel": "hey_mycroft", "wakeClipUpload": True}
    assert env.pushed[-1]["wakeClipUpload"] is True
    assert _post({"enabled": False})[0] == 200
    assert env.db.config["wakeClipUpload"] is False


def test_the_switch_refuses_what_it_cannot_do(env):  # noqa: F811
    assert _post({"enabled": "yes"})[0] == 400
    assert _post({"enabled": True}, "nobody")[0] == 404
    env.devices["dev"] = SimpleNamespace(capabilities=["mic"])
    assert _post({"enabled": True})[0] == 409
    assert "wakeClipUpload" not in env.db.config
    assert _post({"enabled": False})[0] == 200      # off always works
