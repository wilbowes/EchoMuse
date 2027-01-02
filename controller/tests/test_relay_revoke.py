"""
Cutting an Echo off, and what a hostile relay may do to this controller
(docs/relay-security.md rules 1, 2, 3, 6, 7, 10, 13). Each test here is for
something an independent review broke or removed without any test noticing
(2026-12-28).
"""

import asyncio
import base64
import contextlib
import hashlib
import json
import os
import re
import ssl
import time
from pathlib import Path
from types import SimpleNamespace

import pytest
import websockets
from websockets.exceptions import ConnectionClosed, InvalidStatus

import _oww_stub
import _sources
import em_db as db
import em_link_gate
import em_pki
import em_relay
import em_relay_service as service
import em_state

DEV = "G0X"


@pytest.fixture
def home(tmp_path, monkeypatch):
    db.init(str(tmp_path / "t.db"))
    db.register_new_device(DEV, "192.0.2.4", "v1")
    db.approve_device(DEV, "Nan's", None)
    db.set_device_token(DEV, "tok")
    db.confirm_device_token(DEV, "tok")
    db.set_relay_enabled(DEV, True)
    monkeypatch.setattr(db, "relay_listening_ok", lambda _d: True)
    return em_pki.ensure_pki(str(tmp_path / "t.db"))


@pytest.fixture
def controller():
    _oww_stub.install()
    import em_controller
    yield em_controller
    _oww_stub.uninstall()


def listening(tls, route, body):
    """body(dial) with the real private listener up in front of route."""
    async def go():
        await service.start(route, em_pki.server_ssl_context(tls), tls)
        ctx = ssl.create_default_context(cafile=os.path.join(tls, "ca.pem"))

        def dial(path="/control", token="tok"):
            return websockets.unix_connect(
                os.path.join(service._dir, "link"), f"wss://x{path}", ssl=ctx,
                server_hostname=em_pki.TLS_SERVER_NAME, max_size=None,
                additional_headers={"X-EM-Token": token} if token else {})
        try:
            async with asyncio.timeout(20):
                await body(dial)
        finally:
            await service.stop()
    asyncio.run(go())


async def closed(ws):
    async with asyncio.timeout(3):
        with pytest.raises(ConnectionClosed):
            while True:
                await ws.recv()


async def gated(ws, secure):
    """Every plane's first step, then an echo for as long as it is open."""
    if not await em_link_gate.link_auth_ok(ws, DEV, secure, "control"):
        await ws.close()
        return
    async for m in ws:
        await ws.send(m)


def test_whatever_arrives_there_is_marked(home):
    seen = []

    async def route(ws, secure):
        seen.append((em_link_gate.is_relayed(ws), secure))

    async def body(dial):
        async with dial() as ws:
            await closed(ws)
    listening(home, route, body)
    assert seen == [(True, True)]


def test_main_hands_the_listener_the_unmarked_route():
    src = _sources.code_only(_sources.def_source("main"))
    assert "em_relay_service.start(_route," in src


@pytest.mark.parametrize("path,first", [
    ("/control", {"type": "register", "device_id": DEV}),
    ("/data", {"type": "identify", "device_id": DEV}),
    (f"/shell/{DEV}", None)])
@pytest.mark.parametrize("token,enabled", [("tok", False), (None, True), ("bad", True)])
def test_every_plane_is_gated(home, controller, monkeypatch, path, first, token, enabled):
    """Through the real handlers. The control plane is up, so only the gate
    can be what refuses /data and /shell."""
    db.set_relay_enabled(DEV, enabled)
    calls = []
    real = em_link_gate._relay_auth_ok

    async def spy(*a):
        calls.append(await real(*a))
        return calls[-1]
    monkeypatch.setattr(em_link_gate, "_relay_auth_ok", spy)
    monkeypatch.setitem(em_state.devices, DEV, SimpleNamespace(
        device_id=DEV, secure=True, control_ws=None))

    async def body(dial):
        async with dial(path, token) as ws:
            if first:
                await ws.send(json.dumps(first))
            await closed(ws)
    listening(home, controller._route, body)
    assert calls == [False]


def test_switching_off_cuts_every_connection_old_ones_too(home):
    async def body(dial):
        async with dial() as a, dial() as b, dial("/data") as c:
            for ws in (a, b, c):
                await ws.send("hi")
                assert await ws.recv() == "hi"
            await service.set_enabled(DEV, False)
            for ws in (a, b, c):
                await closed(ws)
    listening(home, gated, body)


def test_one_being_admitted_is_cut_as_well(home, monkeypatch):
    """Switched off after its checks were read and before it is registered."""
    reached, go_on = asyncio.Event(), asyncio.Event()
    real = em_link_gate._relay_auth_ok

    async def slow(*a):
        ok = await real(*a)
        reached.set()
        await go_on.wait()
        return ok
    monkeypatch.setattr(em_link_gate, "_relay_auth_ok", slow)

    async def body(dial):
        async with dial() as ws:
            await reached.wait()
            await service.set_enabled(DEV, False)
            go_on.set()
            await closed(ws)
    listening(home, gated, body)


def test_handle_control_registers_through_the_gate():
    src = _sources.code_only(_sources.def_source("handle_control"))
    assert "em_link_gate.register(device, ws)" in src
    assert "em_state.devices[device_id] = " not in src


@pytest.mark.parametrize("home_open", [True, False])
def test_a_late_refusal_gives_way_to_the_connection_at_home(home, monkeypatch, home_open):
    class _Sock:
        close_code = None if home_open else 1006
        transport = SimpleNamespace(abort=lambda: None)
        protocol = SimpleNamespace(max_message_size=0)
        request = SimpleNamespace(headers={"X-EM-Token": "tok"})
    at_home = SimpleNamespace(device_id=DEV, control_ws=_Sock())
    ws = _Sock()
    away = SimpleNamespace(device_id=DEV, control_ws=ws)
    em_link_gate.mark_relayed(ws)
    monkeypatch.setitem(em_state.devices, DEV, at_home)
    db.set_relay_enabled(DEV, False)
    assert asyncio.run(em_link_gate.register(away, ws)) is False
    assert em_state.devices[DEV] is (at_home if home_open else away)
    db.set_relay_enabled(DEV, True)
    assert asyncio.run(em_link_gate.register(away, ws)) is True
    assert em_state.devices[DEV] is away


def test_a_hostile_relay_cannot_hold_up_a_removal(home, monkeypatch):
    """It never reads the new list. The Echo is cut before it is asked."""
    order = []

    async def stuck():
        order.append("told")
        await asyncio.sleep(60)
    ws = SimpleNamespace(transport=SimpleNamespace(abort=lambda: order.append("cut")))
    em_link_gate.mark_relayed(TOKEN := _Hashable(ws.transport))
    em_link_gate.claim_relayed(TOKEN, DEV)
    monkeypatch.setattr(service, "push_allowed", stuck)

    async def go():
        with pytest.raises(TimeoutError):
            async with asyncio.timeout(0.2):
                await service.set_enabled(DEV, False)
    asyncio.run(go())
    assert order == ["cut", "told"]


class _Hashable:
    def __init__(self, transport):
        self.transport = transport


def _relay(ws=None):
    from cryptography.hazmat.primitives.asymmetric import ed25519

    async def allowed():
        return []
    r = em_relay.Relay("relay.example.com", ed25519.Ed25519PrivateKey.generate(), "/x", allowed,
                       base_url="ws://127.0.0.1:1")
    r._ws = ws
    return r


def test_telling_the_relay_gives_up_and_drops_it(monkeypatch):
    monkeypatch.setattr(em_relay, "PUSH_S", 0.1)
    aborted = []

    async def never(_m):
        await asyncio.sleep(60)
    ws = SimpleNamespace(send=never, transport=SimpleNamespace(abort=lambda: aborted.append(1)))

    async def go():
        async with asyncio.timeout(2):
            with pytest.raises(TimeoutError):
                await _relay(ws).push_allowed()
    asyncio.run(go())
    assert aborted


def test_a_relay_that_does_not_read_is_dropped():
    aborted = []
    ws = SimpleNamespace(transport=SimpleNamespace(
        get_write_buffer_size=lambda: em_relay.MAX_QUEUED + 1, abort=lambda: aborted.append(1)))
    asyncio.run(asyncio.wait_for(em_relay.watch_queue(ws), 3))
    assert aborted


def test_streams_end_with_the_home_connection(monkeypatch):
    """Rule 7 on this side."""
    async def go():
        r = _relay()
        stream = asyncio.create_task(asyncio.sleep(60))

        class _Ws:
            transport = SimpleNamespace(get_write_buffer_size=lambda: 0, abort=lambda: None)

            async def send(self, _m):
                r._streams.add(stream)

            def __aiter__(self):
                return self

            async def __anext__(self):
                raise StopAsyncIteration

            async def close(self):
                pass

        class _Ctx:
            async def __aenter__(self):
                return _Ws()

            async def __aexit__(self, *_a):
                return False

        async def greet(*_a, **_k):
            return {"type": "ready"}
        monkeypatch.setattr(r, "_dial", lambda _role: _Ctx())
        monkeypatch.setattr(r, "_greet", greet)
        await r._session()
        await asyncio.sleep(0)
        assert stream.cancelled() or stream.cancelling()
    asyncio.run(go())


def test_a_relay_that_keeps_asking_is_dropped():
    async def ask(r, n):
        for _ in range(n):
            r._open({"type": "open", "id": "x", "echo": "nobody"})

    async def go():
        with pytest.raises(em_relay.Refused):
            await ask(_relay(), em_relay.MAX_BAD_OPENS + 1)
        slow = _relay()   # the same number, days apart
        await ask(slow, em_relay.MAX_BAD_OPENS)
        slow._bad_since -= 61
        await ask(slow, em_relay.MAX_BAD_OPENS)
    asyncio.run(go())


def test_both_ends_allow_an_echo_the_same_streams():
    hub = (Path(__file__).resolve().parents[2] / "relay" / "hub.go").read_text()
    assert re.search(rf"maxStreamsPerEcho = {em_relay.STREAMS_PER_ECHO}\b", hub)


def test_a_ping_flood_nobody_reads_the_answers_to_is_ended(home, monkeypatch):
    """The relay can open the inner TLS itself, with no token, and flood it.
    Unwatched, one stream held 397 MB in 16 s."""
    monkeypatch.setattr(em_relay, "MAX_QUEUED", 200_000)
    held, ended = [0], []

    async def route(ws, secure):
        async def look():
            while True:
                held[0] = max(held[0], ws.transport.get_write_buffer_size())
                await asyncio.sleep(0.02)
        t = asyncio.create_task(look())
        try:
            await ws.wait_closed()
            ended.append(1)
        finally:
            t.cancel()

    async def body(_dial):
        ctx = ssl.create_default_context(cafile=os.path.join(home, "ca.pem"))
        r, w = await asyncio.open_unix_connection(
            os.path.join(service._dir, "link"), ssl=ctx, server_hostname=em_pki.TLS_SERVER_NAME, limit=1024)
        w.write(b"GET /control HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                b"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")
        await r.readuntil(b"\r\n\r\n")
        ping = b"\x89\xfd\0\0\0\0" + b"x" * 125   # masked with zeros, and never read back
        with pytest.raises((OSError, asyncio.TimeoutError)):
            async with asyncio.timeout(10):
                while not ended:
                    w.write(ping * 500)
                    await w.drain()
                raise ConnectionResetError
        assert ended
        w.transport.abort()
    listening(home, route, body)
    assert held[0] < 30_000_000


def test_a_refused_connection_is_watched_until_it_is_closed(home, monkeypatch):
    """A route that returns at once leaves a polite close, which goes on
    answering pings for 10 s: 345 MB from one stream, 2026-12-30."""
    monkeypatch.setattr(em_relay, "MAX_QUEUED", 200_000)
    held, seen = [0], []

    async def route(ws, secure):
        seen.append(ws)

    async def body(_dial):
        ctx = ssl.create_default_context(cafile=os.path.join(home, "ca.pem"))
        r, w = await asyncio.open_unix_connection(
            os.path.join(service._dir, "link"), ssl=ctx, server_hostname=em_pki.TLS_SERVER_NAME, limit=1024)
        w.write(b"GET /control HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                b"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")
        await r.readuntil(b"\r\n\r\n")
        ping = b"\x89\xfd\0\0\0\0" + b"x" * 125
        with pytest.raises(OSError):
            async with asyncio.timeout(6):
                while True:
                    w.write(ping * 500)
                    await w.drain()
                    if seen:
                        held[0] = max(held[0], seen[0].transport.get_write_buffer_size())
        w.transport.abort()
    listening(home, route, body)
    assert seen and held[0] < 30_000_000


@pytest.mark.parametrize("role", ["home", "accept"])
def test_a_relay_that_floods_before_it_says_ready_is_dropped(monkeypatch, role):
    """The greeting was not watched, so withholding `ready` left a flood 10 s."""
    monkeypatch.setattr(em_relay, "MAX_QUEUED", 200_000)

    async def hostile(r, w):
        head = (await r.readuntil(b"\r\n\r\n")).decode()
        key = re.search(r"(?i)sec-websocket-key: (\S+)", head).group(1)
        take = base64.b64encode(hashlib.sha1(
            (key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest()).decode()
        ask = json.dumps({"v": 1, "nonce": base64.b64encode(bytes(32)).decode()}).encode()
        w.write((f"HTTP/1.1 101 x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                 f"Sec-WebSocket-Accept: {take}\r\n\r\n").encode() + bytes([0x81, len(ask)]) + ask)
        with contextlib.suppress(OSError):
            while True:
                w.write((b"\x89\x7d" + b"x" * 125) * 500)
                await w.drain()
        w.transport.abort()

    async def go():
        srv = await asyncio.start_server(hostile, "127.0.0.1", 0, limit=1024)
        r = _relay()
        r._base = f"ws://127.0.0.1:{srv.sockets[0].getsockname()[1]}"
        began = time.monotonic()
        with contextlib.suppress(ConnectionClosed, OSError):
            await (r._session() if role == "home" else r._stream("aWQ="))
        took = time.monotonic() - began
        srv.close()
        return took
    assert asyncio.run(go()) < 5, "it was only dropped when the greeting timed out"


def test_two_refused_at_once_still_give_way_to_home(home, monkeypatch):
    class _Sock:
        close_code = None
    at_home, first, second = (SimpleNamespace(device_id=DEV, control_ws=_Sock()) for _ in range(3))
    gates = {id(d.control_ws): asyncio.Event() for d in (first, second)}
    for d in (first, second):
        em_link_gate.mark_relayed(d.control_ws)
    monkeypatch.setitem(em_state.devices, DEV, at_home)

    async def refuse(ws, *_a):
        await gates[id(ws)].wait()
        return False
    monkeypatch.setattr(em_link_gate, "link_auth_ok", refuse)

    async def go():
        tasks = []
        for d in (first, second):
            tasks.append(asyncio.create_task(em_link_gate.register(d, d.control_ws)))
            await asyncio.sleep(0)
        for d in (first, second):
            gates[id(d.control_ws)].set()
            await asyncio.sleep(0.01)
        return await asyncio.gather(*tasks)
    assert asyncio.run(go()) == [False, False]
    assert em_state.devices[DEV] is at_home


def test_the_stream_header_has_one_name():
    src = (Path(__file__).resolve().parents[2] / "relay" / "server.go").read_text()
    assert f'const streamHeader = "{em_relay.STREAM_HEADER}"' in src


def test_stopping_does_not_wait_for_a_relay_that_reads_slowly(monkeypatch):
    """Its polite close waited 10 to 18 s for the queue to empty."""
    aborted = []

    class _Ws:
        transport = SimpleNamespace(get_write_buffer_size=lambda: 0, abort=lambda: aborted.append(1))

        async def send(self, _m):
            pass

        def __aiter__(self):
            return self

        async def __anext__(self):
            await asyncio.sleep(60)

    class _Ctx:
        async def __aenter__(self):
            return _Ws()

        async def __aexit__(self, *_a):
            assert aborted, "closed politely"

    async def greet(*_a, **_k):
        return {"type": "ready"}

    async def go():
        r = _relay()
        monkeypatch.setattr(r, "_dial", lambda _role: _Ctx())
        monkeypatch.setattr(r, "_greet", greet)
        t = asyncio.create_task(r._session())
        await asyncio.sleep(0.05)
        t.cancel()
        await asyncio.gather(t, return_exceptions=True)
    asyncio.run(go())
    assert aborted


def test_redirects_are_not_followed():
    """Followed, they let the relay point this controller at its own LAN."""
    async def go():
        hits = []

        async def target(_r, w):
            hits.append(1)
            w.close()
        there = await asyncio.start_server(target, "127.0.0.1", 0)
        port = there.sockets[0].getsockname()[1]

        async def bounce(r, w):
            await r.readuntil(b"\r\n\r\n")
            w.write(f"HTTP/1.1 302 Found\r\nLocation: ws://127.0.0.1:{port}/x\r\nContent-Length: 0\r\n\r\n".encode())
            await w.drain()
            w.close()
        here = await asyncio.start_server(bounce, "127.0.0.1", 0)
        r = _relay()
        r._base = f"ws://127.0.0.1:{here.sockets[0].getsockname()[1]}"
        with pytest.raises(InvalidStatus):
            async with r._dial("home"):
                pass
        assert not hits
        there.close()
        here.close()
    asyncio.run(go())


def test_changes_at_once_leave_one_connection(home, monkeypatch):
    live = set()

    class _Fake:
        connected, last_error, version = False, None, None

        def __init__(self, *_a, **_k):
            pass

        async def run(self):
            live.add(self)
            try:
                await asyncio.sleep(60)
            finally:
                live.discard(self)
    monkeypatch.setattr(em_relay, "Relay", _Fake)
    db.set_config(service.HOST_KEY, "relay.example.com")

    async def body(_dial):
        await asyncio.gather(*(service.apply() for _ in range(5)))
        await asyncio.sleep(0.05)
        assert len(live) == 1
        db.set_config(service.HOST_KEY, "")
        await asyncio.gather(service.apply(), service.apply())
        await asyncio.sleep(0.05)
        assert not live
    listening(home, gated, body)


@pytest.mark.parametrize("token,size,ok", [("tok", 1_000_000, True), ("tok", 1_000, True), ("bad", 100_000, False)])
def test_little_is_taken_from_a_connection_not_yet_proved(home, token, size, ok):
    async def body(dial):
        async with dial(token=token) as ws:
            if ok:
                await asyncio.sleep(0.2)
                await ws.send(b"x" * size)
                assert len(await ws.recv()) == size
            else:
                await closed(ws)
    listening(home, gated, body)


def test_before_the_gate_a_large_message_ends_it(home):
    got = []

    async def route(ws, secure):
        got.append(await ws.recv())

    async def body(dial):
        async with dial() as ws:
            await ws.send(b"x" * (em_link_gate.UNPROVED_MAX + 1))
            await closed(ws)
    listening(home, route, body)
    assert got == []


def test_switching_to_streaming_cuts_an_echo_that_is_away(home, controller, monkeypatch):
    """Rule 13, on a live connection."""
    import em_device
    import em_device_config

    async def quiet(*_a, **_k):
        return None
    cut = []
    ws = _Hashable(SimpleNamespace(abort=lambda: cut.append(1)))
    ws.send = quiet
    em_link_gate.mark_relayed(ws)
    em_link_gate.claim_relayed(ws, DEV)
    live = em_device.Device(DEV, "relay", ["oww_trigger", "oww_shadow"], ws)
    for mode, cuts in (("on", 0), ("off", 1)):
        asyncio.run(em_device_config.apply_live_config(DEV, live, {"owwOnDevice": mode}))
        assert len(cut) == cuts, mode


def test_deleting_an_echo_revokes_it():
    src = _sources.code_only(_sources.def_source("_delete_device"))
    assert src.index("db.delete_device") < src.index("em_relay_service.revoked(device_id)")


def test_credentials_are_never_issued_away_from_home(home, monkeypatch):
    import em_credentials
    import em_routes_link
    from aiohttp.test_utils import make_mocked_request
    ws = _Hashable(None)
    em_link_gate.mark_relayed(ws)
    monkeypatch.setitem(em_state.devices, DEV, SimpleNamespace(
        control_ws=ws, secure=True, pairing_capable=True))
    monkeypatch.setattr(em_state, "tls_dir", home)
    ran = []

    async def run(*_a, **_k):
        ran.append(1)
    monkeypatch.setattr(em_credentials.em_shell, "run", run)
    asyncio.run(em_credentials.issue_credentials(DEV))
    assert not ran and db.get_device_link_auth(DEV) == ("tok", True)

    monkeypatch.setattr(em_routes_link.em_pairing, "pending_request", lambda _d: {"via": "link"})
    req = make_mocked_request("POST", "/x", match_info={"id": DEV})
    req["user"] = {"username": "wil"}
    assert asyncio.run(em_routes_link._post_pair.__wrapped__(req)).status == 409


def test_the_config_route_never_returns_the_code(home):
    import em_routes_system
    from aiohttp.test_utils import make_mocked_request
    db.set_config(service.CODE_KEY, "s3cret-code")
    resp = asyncio.run(em_routes_system._get_system_config.__wrapped__(make_mocked_request("GET", "/x")))
    assert "s3cret-code" not in resp.text and json.loads(resp.text)["relay_access_code"] is True
