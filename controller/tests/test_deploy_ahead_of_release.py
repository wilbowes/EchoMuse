"""
A device running a NEWER build than the release is never downgraded unasked.

Both update endpoints compared version strings only, so a GA controller's
"Deploy all" flashed GA firmware over every Echo on EA firmware or a local
build — while DeployAllModal, which counts Echoes by version.firmware_update,
told the user they would be left alone (persona review 2026-12-19).
"""

import asyncio
import json

import pytest

import em_db
import em_emos_ota
import em_ota
import em_releases
import em_routes_updates as r
import em_state
import em_tasks
import version


@pytest.mark.parametrize("running, target, force, want", [
    ("v2.20.0", "v2.20.0", False, "already_running"),
    ("v2.20.0", "v2.20.0", True, None),
    ("v2.19.0", "v2.20.0", False, None),                 # an update
    ("v2.21.0-ea.2", "v2.20.0", False, "ahead"),         # EA on a GA controller
    ("v2.20.0-3-gabc1234", "v2.20.0", False, "ahead"),   # a build past the tag
    ("v2.21.0-ea.2", "v2.20.0", True, None),             # force downgrades
    ("v2.20.0-ea.3", "v2.20.0", False, None),            # EA -> its GA is an update
    (None, "v2.20.0", False, None),                      # never reported
    ("dev", "v2.20.0", False, None),                     # unparseable: old rule
    ("v2.20.0", "local-20261219-2200", False, None),
])
def test_install_refusal(running, target, force, want):
    assert version.install_refusal(running, target, force) == want


class _Req:
    def __init__(self, body):
        self._body = body
    async def json(self):
        return self._body


def test_deploy_all_skips_a_device_ahead_of_the_release(monkeypatch):
    rows = {
        "EA":  {"approved": 1, "firmware_ver": "v2.21.0-ea.2"},
        "OLD": {"approved": 1, "firmware_ver": "v2.19.0"},
        "CUR": {"approved": 1, "firmware_ver": "v2.20.0"},
    }
    monkeypatch.setattr(em_state, "devices", {k: object() for k in rows})
    monkeypatch.setattr(em_db, "get_device", lambda d: rows[d])

    async def latest():
        return {"version": "v2.20.0", "url": "x"}
    monkeypatch.setattr(em_releases, "firmware_to_install", latest)
    spawned = []
    monkeypatch.setattr(em_tasks, "spawn", lambda coro: (spawned.append(coro), coro.close()))
    monkeypatch.setattr(em_ota, "run_update", lambda d, *_: _noop(d))
    monkeypatch.setattr(em_emos_ota, "busy", lambda d: False)

    res = asyncio.run(r._post_deploy_all.__wrapped__(_Req({})))
    out = json.loads(res.text)
    assert out["started"] == ["OLD"]
    assert {"device_id": "EA", "reason": "ahead_of_release"} in out["skipped"]
    assert {"device_id": "CUR", "reason": "already_current"} in out["skipped"]


def test_deploy_all_skips_a_device_mid_emos_update(monkeypatch):
    monkeypatch.setattr(em_state, "devices", {"X": object()})
    monkeypatch.setattr(em_db, "get_device", lambda d: {"approved": 1, "firmware_ver": "v2.19.0"})

    async def latest():
        return {"version": "v2.20.0", "url": "x"}
    monkeypatch.setattr(em_releases, "firmware_to_install", latest)
    monkeypatch.setattr(em_tasks, "spawn", lambda coro: coro.close())
    monkeypatch.setattr(em_ota, "run_update", lambda d, *_: _noop(d))
    monkeypatch.setattr(em_emos_ota, "busy", lambda d: True)

    out = json.loads(asyncio.run(r._post_deploy_all.__wrapped__(_Req({}))).text)
    assert out["started"] == []
    assert out["skipped"][0]["reason"] == "update_in_progress"


async def _noop(_d):
    return None
