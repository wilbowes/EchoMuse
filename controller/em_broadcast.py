"""
Sending one payload to every connected dashboard.

Split out of what is now `em_events.push` so it can be tested without
aiohttp. The loop used to walk the live set of clients while awaiting each
send, and a dashboard connecting or disconnecting during that await changed
the set under it: `RuntimeError: Set changed size during iteration`, raised into
whichever caller was broadcasting — often a device's control handler, which
then dropped the message it was processing.

Sends are concurrent and each is bounded by SEND_TIMEOUT_S. One tab that stops
reading (a suspended phone keeps ACKing with a zero window) used to block
`send_str` for good once the socket buffers filled — measured >100 s on aiohttp
3.14.5, and its heartbeat does not help: the pong timeout closes gracefully,
which waits on the same full buffer. Every caller of em_events.push then hung,
including a voice turn's teardown under voice_lock, so one tab froze turns on
every Echo (persona review 2026-12-19). A send that times out drops the client
and hands it to `on_stuck` to abort the connection.
"""

from __future__ import annotations

import asyncio
from typing import Callable

# Long enough for a slow remote ingress tab to drain a ~1 KB event; short
# enough that a stuck tab costs a caller this once and never again.
SEND_TIMEOUT_S = 2.0


async def broadcast(clients: set, payload: str,
                    on_stuck: Callable[[object], None] | None = None,
                    timeout: float | None = None) -> None:
    """
    Send `payload` to each client; remove the ones whose send fails or
    times out, passing the timed-out ones to `on_stuck`.

    Iterates a snapshot, so the set may change during any await. A client
    added mid-broadcast misses this event, which is fine: it is sent a full
    snapshot when it connects.
    """
    timeout = SEND_TIMEOUT_S if timeout is None else timeout
    targets = list(clients)
    if not targets:
        return
    results = await asyncio.gather(
        *(asyncio.wait_for(ws.send_str(payload), timeout) for ws in targets),
        return_exceptions=True)
    for ws, r in zip(targets, results):
        if isinstance(r, BaseException):
            clients.discard(ws)
            if isinstance(r, asyncio.TimeoutError) and on_stuck is not None:
                on_stuck(ws)
