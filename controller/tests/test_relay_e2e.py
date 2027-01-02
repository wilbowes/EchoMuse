"""
The real relay, the controller's real relay client and device gate, and real
TLS inside. Needs the relay binary: EM_RELAY_BIN, or skipped.
"""

import asyncio
import base64
import contextlib
import json
import os
import socket
import ssl
import subprocess
from types import SimpleNamespace

import pytest
import websockets

import em_db as db
import em_link_gate
import em_pki
import em_relay

BIN = os.environ.get("EM_RELAY_BIN")
if os.environ.get("CI") and not BIN:
    raise RuntimeError("CI must build the relay: these tests may not be skipped there")
pytestmark = pytest.mark.skipif(not BIN, reason="EM_RELAY_BIN not set")
HOST, CODE = "relay.example.com", "c" * 32


def _port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


async def _until(cond, what, secs=5):
    for _ in range(int(secs * 50)):
        if cond():
            return
        await asyncio.sleep(0.02)
    raise AssertionError(what)


@contextlib.asynccontextmanager
async def world(tmp_path, code=CODE):
    """relay + controller half; yields a namespace the tests drive."""
    from cryptography.hazmat.primitives.asymmetric import ed25519
    db.init(str(tmp_path / "t.db"))
    tls = em_pki.ensure_pki(str(tmp_path / "t.db"))
    echo = ed25519.Ed25519PrivateKey.generate()
    db.register_new_device("G0X", "192.0.2.4", "v1")
    db.approve_device("G0X", "Nan's", None)
    db.set_device_token("G0X", "tok")
    db.confirm_device_token("G0X", "tok")
    with db._tx() as c:
        c.execute("UPDATE devices SET relay_key=?, relay_enabled=1", (em_relay.public_key(echo),))

    seen = []

    async def listener(ws):
        em_link_gate.mark_relayed(ws)
        ok = await em_link_gate.link_auth_ok(ws, "G0X", True, "control")
        seen.append(ok)
        if not ok:
            await ws.close()
            return
        async for m in ws:
            await ws.send(m)

    port, sock = _port(), str(tmp_path / "s")
    relay = subprocess.Popen([BIN], stderr=subprocess.PIPE, env={
        "PORT": str(port), "RELAY_HOST": HOST, "RELAY_ACCESS_CODE": CODE,
        "RELAY_BEHIND_TLS_PROXY": "1", "RELAY_ADDR_HEADER": "x-client-ip"})
    base = f"ws://127.0.0.1:{port}"
    key = em_relay.load_home_key(tls)

    async def allowed():
        return db.relay_keys()

    r = em_relay.Relay(HOST, key, sock, allowed, code=code, base_url=base)
    w = SimpleNamespace(relay=r, echo=echo, tls=tls, base=base, home=em_relay.home_id(key),
                        seen=seen, proc=relay)
    try:
        async with websockets.unix_serve(listener, sock, ssl=em_pki.server_ssl_context(tls),
                                         max_size=10 * 1024 * 1024):
            for _ in range(100):
                with contextlib.suppress(OSError):
                    socket.create_connection(("127.0.0.1", port), 0.2).close()
                    break
                await asyncio.sleep(0.02)
            task = asyncio.create_task(r.run())
            try:
                yield w
            finally:
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)
    finally:
        relay.kill()
        w.log = relay.communicate()[1].decode()


@contextlib.asynccontextmanager
async def echo_dial(w, key=None, token="tok", ca=None):
    """An Echo: the relay handshake, then the ordinary wss dial inside it."""
    key = key or w.echo
    outer = await websockets.connect(w.base + "/v1/echo", compression=None, max_size=65536)
    nonce = json.loads(await outer.recv())["nonce"]
    text = em_relay.signed_text("echo", HOST, w.home, nonce)
    await outer.send(json.dumps({
        "v": 1, "key": em_relay.public_key(key), "home": w.home,
        "sig": base64.b64encode(key.sign(text)).decode()}))
    assert json.loads(await outer.recv())["type"] == "ready"

    async def carry(reader, writer):
        async def up():
            while d := await reader.read(32768):
                await outer.send(d)
        async def down():
            async for d in outer:
                writer.write(d)
                await writer.drain()
        ts = [asyncio.create_task(up()), asyncio.create_task(down())]
        with contextlib.suppress(Exception):
            await asyncio.wait(ts, return_when=asyncio.FIRST_COMPLETED)
        for t in ts:
            t.cancel()
        await asyncio.gather(*ts, return_exceptions=True)
        writer.close()

    srv = await asyncio.start_server(carry, "127.0.0.1", 0)
    ctx = ssl.create_default_context(cafile=ca or os.path.join(w.tls, "ca.pem"))
    try:
        async with websockets.connect(
                f"wss://127.0.0.1:{srv.sockets[0].getsockname()[1]}/control", ssl=ctx,
                server_hostname=em_pki.TLS_SERVER_NAME, max_size=10**7,
                additional_headers={"X-EM-Token": token} if token else {}) as ws:
            yield ws
    finally:
        await outer.close()
        srv.close()


def test_an_echo_talks_to_its_controller(tmp_path):
    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            async with echo_dial(w) as ws:
                for n in (1, 70000, 1_500_000):   # past one frame, past any buffer
                    blob = os.urandom(n)
                    await ws.send(blob)
                    async with asyncio.timeout(20):
                        assert await ws.recv() == blob
        # Rule 11, on everything the process prints and not just its logger.
        assert len(w.log.splitlines()) == 1 and "relay listening" in w.log, w.log
    asyncio.run(go())


@pytest.mark.parametrize("token", [None, "wrong"])
def test_a_token_is_always_needed(tmp_path, token):
    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            with pytest.raises(websockets.exceptions.ConnectionClosed):
                async with asyncio.timeout(5), echo_dial(w, token=token) as ws:
                    await ws.recv()
            assert w.seen == [False]
    asyncio.run(go())


def test_a_controller_with_another_ca_is_refused(tmp_path):
    """What an attacker running the relay would have to present."""
    async def go():
        other = tmp_path / "other"
        other.mkdir()
        bad = em_pki.ensure_pki(str(other / "x.db"))
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            with pytest.raises(ssl.SSLCertVerificationError):
                async with echo_dial(w, ca=os.path.join(bad, "ca.pem")):
                    pass
            assert w.seen == []   # the token was never sent
    asyncio.run(go())


def test_an_unlisted_key_never_reaches_the_controller(tmp_path):
    from cryptography.hazmat.primitives.asymmetric import ed25519

    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            with pytest.raises(websockets.exceptions.ConnectionClosed):
                async with echo_dial(w, key=ed25519.Ed25519PrivateKey.generate()):
                    pass
            assert w.seen == []
    asyncio.run(go())


def test_switching_off_cuts_a_live_echo(tmp_path):
    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            async with echo_dial(w) as ws:
                await ws.send("hi")
                assert await ws.recv() == "hi"
                with db._tx() as c:
                    c.execute("UPDATE devices SET relay_enabled=0")
                await w.relay.push_allowed()
                async with asyncio.timeout(5):
                    with pytest.raises(websockets.exceptions.ConnectionClosed):
                        await ws.recv()
    asyncio.run(go())


def test_a_wrong_access_code_is_refused(tmp_path):
    async def go():
        async with world(tmp_path, code="d" * 32) as w:
            await _until(lambda: w.relay.last_error, "no error")
            assert not w.relay.connected
    asyncio.run(go())


def test_the_relay_cannot_open_what_was_not_allowed(tmp_path):
    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            for bad in ({}, {"echo": "x", "id": "y"},
                        {"echo": em_relay.public_key(w.echo), "id": 5},
                        {"echo": em_relay.public_key(w.echo), "id": "z" * 65}):
                w.relay._open(bad)
            assert not w.relay._streams
    asyncio.run(go())


def test_the_controller_checks_the_switch_itself(tmp_path):
    """A relay that ignores the removal still gets nobody in."""
    async def go():
        async with world(tmp_path) as w:
            await _until(lambda: w.relay.connected, "never connected")
            with db._tx() as c:
                c.execute("UPDATE devices SET relay_enabled=0")   # relay not told
            with pytest.raises(websockets.exceptions.ConnectionClosed):
                async with asyncio.timeout(5), echo_dial(w) as ws:
                    await ws.recv()
            assert w.seen == [False]
    asyncio.run(go())
