"""
A clip stuck on a dead data link must not silence the Echo after it redials.

The clip's send blocks on the full socket and holds the voice plane, and a
polite close() waits behind it. Driven over real sockets: whether a blocked
send ever returns is the kernel's and the library's answer, not ours.
"""
import asyncio

import pytest

websockets = pytest.importorskip("websockets")

HANDSHAKE = (b"GET /data HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\n"
             b"Connection: Upgrade\r\nSec-WebSocket-Version: 13\r\n"
             b"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")


@pytest.fixture
def device(monkeypatch):
    import _oww_stub
    _oww_stub.install()
    import em_device
    import em_wire

    async def _no_push(_device):
        pass

    monkeypatch.setattr(em_device, "push_device_state", _no_push)
    monkeypatch.setattr(em_wire, "VOICE_LEAD_S", 9999)   # fill the socket at once
    yield em_device.Device("dev1", "10.0.0.1", [], None)
    _oww_stub.uninstall()


def test_a_reply_plays_after_a_dead_link_is_replaced(device):
    import em_planes
    conns = []

    async def serve(ws):
        conns.append(ws)
        await ws.wait_closed()

    async def dial(port, reads):
        reader, writer = await asyncio.open_connection("127.0.0.1", port)
        writer.write(HANDSHAKE)
        await reader.readuntil(b"\r\n\r\n")
        drain = None
        if reads:
            async def swallow():
                while await reader.read(65536):
                    pass
            drain = asyncio.create_task(swallow())
        else:
            writer.transport.pause_reading()
        await asyncio.sleep(0.1)
        return writer, drain

    async def run():
        async with websockets.serve(serve, "127.0.0.1", 0, ping_interval=None) as server:
            port = server.sockets[0].getsockname()[1]
            dead, _ = await dial(port, reads=False)
            device.data_ws = conns[0]
            stuck = asyncio.create_task(device.stream_speaker(bytes(12_000_000)))
            await asyncio.sleep(0.5)
            assert not stuck.done(), "the test needs a send that blocks"
            stuck.cancel()

            live, drain = await dial(port, reads=True)
            old, device.data_ws = device.data_ws, conns[1]
            retire = asyncio.create_task(em_planes._retire(old))
            try:
                await asyncio.wait_for(device.stream_speaker(bytes(400_000)), 5)
            finally:
                await retire
                for w in (dead, live):
                    w.transport.abort()
                for ws in conns:
                    ws.transport.abort()
                drain.cancel()

    asyncio.run(run())


def test_a_replaced_connection_is_retired_not_just_closed():
    import _sources
    assert "_retire(replaced)" in _sources.code_only(_sources.def_source("handle_data"))
