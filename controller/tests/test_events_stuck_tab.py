"""
A dashboard tab that stops reading must not stall em_events.push.

Against real aiohttp and a real socket: the client completes the WebSocket
handshake and then never reads. Once the kernel buffers fill, an unbounded
send_str blocked >100 s (persona review 2026-12-19), and every push caller —
including a voice turn's teardown under voice_lock — hung with it. Buffers are
shrunk so they fill in a few events instead of ~20 s of traffic.
"""

import asyncio
import base64
import os
import socket

from aiohttp import web

import em_auth
import em_broadcast
import em_db
import em_events
import em_routes_events


def test_a_tab_that_stops_reading_does_not_stall_push(monkeypatch):
    monkeypatch.setattr(em_broadcast, "SEND_TIMEOUT_S", 0.5, raising=False)

    async def a_user(_request):
        return {"username": "t"}
    monkeypatch.setattr(em_auth, "ws_resolve_session", a_user)
    monkeypatch.setattr(em_db, "get_all_devices", lambda: [])

    async def go():
        app = web.Application()
        em_routes_events.register(app)
        runner = web.AppRunner(app)
        await runner.setup()
        site = web.TCPSite(runner, "127.0.0.1", 0)
        await site.start()
        listener = site._server.sockets[0]
        # Accepted sockets inherit the listener's send buffer on Linux.
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4096)
        port = listener.getsockname()[1]

        s = socket.socket()
        s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4096)
        s.connect(("127.0.0.1", port))
        key = base64.b64encode(os.urandom(16)).decode()
        s.sendall((f"GET /api/events HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\n"
                   f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\n"
                   f"Sec-WebSocket-Version: 13\r\n\r\n").encode())
        for _ in range(200):
            if em_events.clients:
                break
            await asyncio.sleep(0.01)
        assert em_events.clients, "handshake never completed"
        # From here the client reads nothing.
        payload = {"type": "log", "msg": "x" * 16384}
        loop = asyncio.get_running_loop()
        worst = 0.0
        for _ in range(200):
            t0 = loop.time()
            await asyncio.wait_for(em_events.push(payload), 5)
            worst = max(worst, loop.time() - t0)
            if not em_events.clients:
                break
        s.close()
        await runner.cleanup()
        return worst

    worst = asyncio.run(go())
    assert not em_events.clients, "the stuck tab was never dropped"
    assert worst < 2.0, f"a push waited {worst:.1f}s on a tab that stopped reading"
    assert not getattr(em_events, "transports", {})
