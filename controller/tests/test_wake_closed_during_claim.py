"""A session the Echo closes while its wake is being arbitrated runs no turn."""
import asyncio

import pytest

import _oww_stub

_oww_stub.install()

import em_device  # noqa: E402
import em_leds  # noqa: E402
import em_private_listen as P  # noqa: E402
import em_state  # noqa: E402


@pytest.fixture(autouse=True, scope="module")
def _drop_the_stub():
    yield
    _oww_stub.uninstall()


@pytest.mark.parametrize("closed", [True, False])
def test_no_turn_on_a_session_the_echo_closed_during_the_claim(monkeypatch, closed):
    d = em_device.Device("dev1", "192.0.2.1", ["mic", "oww_local_only"], None)
    d.wake_arb_ms = 300
    sent, turns, dark = [], [], []

    async def send(msg):
        sent.append(msg["type"])
    d.send_control = send

    async def claim(device, *a, **kw):
        if closed:
            device.listen_router.close(5)     # listen_end arrives mid-claim
        return device.device_id

    async def turn(device, **kw):
        turns.append(kw["session"])

    async def leds_off(device):
        dark.append(device.device_id)

    monkeypatch.setattr(em_state, "devices", {"dev1": d, "dev2": em_device.Device("dev2", "192.0.2.2", [], None)})
    monkeypatch.setattr(P.esphome, "can_serve_turn", lambda _id: True)
    monkeypatch.setattr(P.em_wake_claim, "claim_wake", claim)
    monkeypatch.setattr(P.em_wake_claim, "wake_heard_at", lambda *a: 0.0)
    monkeypatch.setattr(P.em_wake_claim, "device_level", lambda *a: None)
    monkeypatch.setattr(P.em_dbwriter, "submit", lambda *a, **k: None)
    monkeypatch.setattr(P.em_turn, "run_voice_locked", turn)
    monkeypatch.setattr(em_leds, "leds_off", leds_off)
    ev = {"session": 5, "score": 0.8, "threshold": 0.5, "age_ms": 80,
          "floor": None, "model": None, "barge": False, "arrived": 0.0}
    asyncio.run(P._private_wake_turn(d, ev))
    if closed:
        assert not turns and "listen_ack" not in sent and dark == ["dev1"]
    else:
        assert turns == [5] and "listen_ack" in sent
