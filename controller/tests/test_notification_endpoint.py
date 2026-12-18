"""Controller ESPHome and admin HTTP behavior without a physical Dot."""
import asyncio
import json
from unittest.mock import AsyncMock, Mock, patch

from aiohttp import web
from aiohttp.test_utils import TestClient, TestServer

import em_notification as rings
import em_notification_endpoint as endpoint
from esphome.vendor import api_pb2 as api


def test_controller_actions_and_clear(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    (tmp_path / "data").mkdir()
    prefs = rings.Preferences(tmp_path / "settings.json")
    monkeypatch.setattr(rings, "preferences", prefs)
    fleet = endpoint.ControllerEndpoint({}, "test")
    fleet.mac = "02:ec:00:00:00:01"
    protocol = fleet.connect()

    def dispatch(msg):
        return list(protocol.handle_message(msg))

    def send(key, rows):
        args = [api.ExecuteServiceArgument(string_=v) for v in ("washer", json.dumps(rows))]
        dispatch(api.ExecuteServiceRequest(key=key, args=args))

    async def run():
        import em_esphome
        import em_routes_config as routes

        monkeypatch.setattr(em_esphome, "_controller", fleet)
        app = web.Application()
        routes.register(app)
        url = "/api/notifications"
        active = url + "/active"
        async with TestClient(TestServer(app)) as client:
            assert (await client.get(active)).status == 401
            assert (await client.post(active, json={})).status == 401
            with patch.object(routes.auth, "resolve_session", AsyncMock(return_value={"role": "admin"})):
                listing = dispatch(api.ListEntitiesRequest())
                actions = [m for m in listing if isinstance(m, api.ListEntitiesServicesResponse)]
                assert [[a.name for a in m.args] for m in actions] == [["source", "profiles"], ["source", "active"]]
                send(12, {"ready": {"label": "Ready", "dots": ["*"]}})
                send(13, {"first": "ready/medium", "second": "ready/medium"})
                rows = (await (await client.get(active)).json())["active"]
                assert len(rows) == 2 and len(fleet.private["*"]) == 1
                result = await client.post(active, json={"action": "clear", "key": rows[0]["key"]})
                assert len((await result.json())["active"]) == 1
                send(13, {"first": "ready/medium", "second": "ready/medium"})
                assert len(fleet.indicators()["active"]) == 1
                send(13, {})
                assert not fleet.private and fleet.private_timer is None
                fleet.client = None
                config = await (await client.get(url)).json()
                config["style"] = rings.CRITICAL
                assert (await client.post(url, json=config)).status == 200
                assert (await client.post(url, json={"style": "missing"})).status == 400
                assert (await client.post(url + "/test", json={})).status == 400
                assert (await client.post(url + "/test", json={"device_id": "offline"})).status == 409
                preview = await client.get(url + "/preview", params={"name": "Alarm"})
                assert (await preview.read()).startswith(b"RIFF")
                assert (await client.get(url + "/preview")).status == 400

    asyncio.run(run())


def test_switch_priority_and_fallback(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    (tmp_path / "data").mkdir()
    prefs = rings.Preferences(tmp_path / "settings.json")
    monkeypatch.setattr(rings, "preferences", prefs)
    dot = Mock()
    dot.ring.enabled = False
    dot.get_satellite.return_value = None
    fleet = endpoint.ControllerEndpoint({"dot": dot}, "test")
    protocol = endpoint.ControllerProtocol(fleet)

    def switch(style, enabled):
        code = next(k for k, v in fleet.switches().items() if v == style)
        result = list(protocol.handle_message(api.SwitchCommandRequest(key=code, state=enabled)))
        assert result[0].state == enabled

    async def run():
        medium = rings.PRIORITY_STYLES["medium"]
        switch(medium, True)
        switch(rings.CRITICAL, True)
        assert fleet.winner == rings.CRITICAL
        switch(rings.CRITICAL, False)
        dot.ring.set_broadcast.assert_called_with(True, style=medium, announce=False)
        fleet.indicators({"action": "switch", "key": medium})
        assert fleet.winner is None
        fleet.select("High")
        assert fleet.selection_state().state == "High"
        fleet.set_enabled(True)
        assert fleet.winner == rings.PRIORITY_STYLES["high"]
        fleet.indicators({"action": "manual", "key": "controller"})
        assert not fleet.enabled
        await fleet.stop()

    asyncio.run(run())
