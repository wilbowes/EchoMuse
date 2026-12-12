"""
A fresh install must be able to save Fleet Config.

The migrations seed the fleet row with the whole of DEFAULT_DEVICE_CONFIG,
which includes the per-Echo SSH keys. POST /api/global/config strips those
from the body, and its guard against dropped settings then refused every
save as deleting them (2.28.0-ea.2 and ea.3). Upgraded databases never held
the keys, so only a database built from nothing shows it: these tests drive
the real handlers against one.
"""

import asyncio
import json

import pytest

pytest.importorskip("aiohttp")
from aiohttp.test_utils import make_mocked_request  # noqa: E402

import em_config_sections  # noqa: E402
import em_db  # noqa: E402
import em_routes_config as routes  # noqa: E402


@pytest.fixture
def fresh(tmp_path, monkeypatch):
    em_db.init(str(tmp_path / "echomuse.db"))
    monkeypatch.setattr(routes.em_state, "devices", {})


def _get():
    req = make_mocked_request("GET", "/api/global/config")
    return json.loads(asyncio.run(routes._get_global_config.__wrapped__(req)).text)


def _post(body):
    req = make_mocked_request("POST", "/api/global/config")

    async def _json():
        return dict(body)
    req.json = _json
    resp = asyncio.run(routes._post_global_config.__wrapped__(req))
    return resp.status, json.loads(resp.text)


def test_a_fresh_install_saves_what_the_dashboard_loaded(fresh):
    cfg = _get()
    changed = not cfg["streamReply"]
    status, body = _post({**cfg, "streamReply": changed})
    assert status == 200, body
    stored = em_db.get_global_device_config_raw()
    assert stored["streamReply"] is changed
    assert set(cfg) - set(stored) == em_config_sections.DEVICE_KEYS
    # And again, now that the per-Echo keys are gone from the row.
    assert _post(_get())[0] == 200


def test_the_guard_still_refuses_a_partial_body(fresh):
    before = em_db.get_global_device_config_raw()
    status, body = _post({"owwThreshold": 0.5})
    assert status == 409 and body["code"] == "would_drop_keys"
    assert "owwModel" in body["error"]
    assert "sshEnabled" not in body["error"]
    assert em_db.get_global_device_config_raw() == before


def test_a_fleet_save_never_stores_an_ssh_setting(fresh):
    status, _ = _post({**_get(), "sshEnabled": True, "sshAuthorizedKeys": "k"})
    assert status == 200
    assert not em_config_sections.DEVICE_KEYS & set(em_db.get_global_device_config_raw())
