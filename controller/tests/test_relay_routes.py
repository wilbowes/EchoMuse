"""The owner's relay setup and each Echo's switch, through the real handlers."""

import asyncio
import json
import socket
import ssl
from pathlib import Path
from types import SimpleNamespace

import pytest
import websockets

pytest.importorskip("aiohttp")
from aiohttp import web  # noqa: E402
from aiohttp.test_utils import make_mocked_request  # noqa: E402

import em_db as db  # noqa: E402
import em_relay  # noqa: E402
import em_relay_service as relay  # noqa: E402
import em_routes_relay as routes  # noqa: E402


@pytest.fixture
def env(tmp_path, monkeypatch):
    db.init(str(tmp_path / "t.db"))
    db.register_new_device("G0X", "192.0.2.4", "v1")
    db.approve_device("G0X", "Nan's", None)
    state = SimpleNamespace(connected=True, error=None, applied=0, told=0)

    async def apply():
        state.applied += 1

    async def tell_all():
        state.told += 1
    monkeypatch.setattr(relay, "apply", apply)
    monkeypatch.setattr(relay, "tell_all", tell_all)
    monkeypatch.setattr(relay, "status", lambda: {
        "configured": True, "connected": state.connected, "version": "dev", "error": state.error})
    return state


def call(handler, body=None, **match):
    req = make_mocked_request("POST", "/x", match_info=match)

    async def _json():
        return body
    req.json = _json
    req["user"] = {"username": "wil"}
    resp = asyncio.run(handler.__wrapped__(req))
    return resp.status, json.loads(resp.text), resp.text


def test_the_code_is_strong_and_shown_once(env):
    _, first, _ = call(routes._post_relay_code)
    code = db.get_config(relay.CODE_KEY)
    assert code in json.dumps(first) and len(code) >= 24
    _, _, text = call(routes._get_relay)
    assert code not in text and '"codeSet": true' in text
    call(routes._post_relay_code)
    assert db.get_config(relay.CODE_KEY) != code


def test_an_address_needs_a_code_first(env):
    assert call(routes._post_relay, {"host": "a.example"})[0] == 409
    assert not db.get_config(relay.HOST_KEY)


@pytest.mark.parametrize("typed", ["relay.example.app", "https://relay.example.app/", " Relay.Example.App. "])
def test_a_pasted_address_is_tidied(env, typed):
    call(routes._post_relay_code)
    assert call(routes._post_relay, {"host": typed})[0] == 200
    assert db.get_config(relay.HOST_KEY) == "relay.example.app"
    assert env.told == 1


@pytest.mark.parametrize("typed", ["http://relay.example.app", "192.0.2.1", "a.example/x", "u@a.example", "", 5])
def test_a_bad_address_is_refused(env, typed):
    call(routes._post_relay_code)
    try:
        status = call(routes._post_relay, {"host": typed})[0]
    except web.HTTPBadRequest as e:  # em_http.require_str
        status = e.status
    assert status == 400
    assert not db.get_config(relay.HOST_KEY)


def test_removing_it_forgets_the_code_too(env):
    call(routes._post_relay_code)
    call(routes._post_relay, {"host": "a.example"})
    call(routes._delete_relay)
    assert not db.get_config(relay.HOST_KEY) and not db.get_config(relay.CODE_KEY)
    assert env.told == 2


def test_removing_it_cuts_echoes_here_and_not_only_by_the_relay_going(env, monkeypatch):
    cut = []
    monkeypatch.setattr(relay.em_link_gate, "cut_relayed", cut.append)
    call(routes._delete_relay)
    assert cut == ["G0X"]


def test_a_later_relay_does_not_switch_old_echoes_back_on(env):
    db.set_relay_enabled("G0X", True)
    call(routes._delete_relay)
    assert not db.relay_enabled("G0X")


def test_the_relay_and_the_controller_agree_on_its_version():
    src = (Path(__file__).resolve().parents[2] / "relay" / "main.go").read_text()
    assert f'const version = "{em_relay.RELAY_VERSION}"' in src


@pytest.mark.parametrize("version,old", [
    (em_relay.RELAY_VERSION, False), ("99.0.0", False), ("0.9.9", True), (None, True), ("junk", True)])
def test_an_old_relay_is_noticed(version, old):
    assert em_relay.outdated(version) == old


def test_the_switch(env, monkeypatch):
    assert call(routes._post_device_relay, {"enabled": True}, id="nobody")[0] == 404
    assert call(routes._post_device_relay, {"enabled": "yes"}, id="G0X")[0] == 400
    status, _, text = call(routes._post_device_relay, {"enabled": True}, id="G0X")
    assert status == 409 and "at home" in text and not db.relay_enabled("G0X")
    assert call(routes._post_device_relay, {"enabled": False}, id="G0X")[0] == 200


@pytest.mark.parametrize("err,says", [
    (socket.gaierror(-5, "x"), "No server"), (ssl.SSLCertVerificationError("x"), "certificate"),
    (websockets.exceptions.ConnectionClosedError(None, None), "access code"),
    (TimeoutError(), "did not answer"), (ConnectionRefusedError(), "did not answer"),
    (em_relay.Refused("x"), "not as an EchoMuse relay"),
    (websockets.exceptions.InvalidMessage("x"), "not as an EchoMuse relay")])
def test_a_failure_is_said_plainly(err, says):
    assert says in em_relay.explain(err)
