"""
Connecting from away, as this controller runs it: the private listener that
relayed Echoes arrive on, the standing connection to the relay, and each
Echo's switch. docs/relay-security.md has the rules; em_relay the protocol.
"""

from __future__ import annotations

import asyncio
import logging
import os
import shutil
import tempfile

import websockets

import em_db as db
import em_link_gate
import em_relay
import em_state
import em_tasks
import em_wire

log = logging.getLogger("echomuse.relay")

CAPABILITY = "relay"
HOST_KEY = "relay_host"
CODE_KEY = "relay_access_code"

_relay: em_relay.Relay | None = None
_relay_task: asyncio.Task | None = None
_listener = None
_dir: str | None = None
_home_key = None
# One change of relay at a time. Two at once each made a connection, and only
# the later one could ever be closed.
_change = asyncio.Lock()


async def _db(fn, *args):
    return await asyncio.get_running_loop().run_in_executor(None, fn, *args)


async def start(route, tls_ctx, tls_dir: str) -> None:
    """Open the private listener and connect, if a relay is set. `route` is
    em_controller._route; the mark is made here, so no caller can hand over a
    router that forgets it and lands relayed Echoes on the LAN's rules."""
    global _listener, _dir, _home_key
    _home_key = await _db(em_relay.load_home_key, tls_dir)
    # A Unix socket in a directory only this user can enter: nothing on the
    # network, this host's own loopback included, can arrive here.
    _dir = tempfile.mkdtemp(prefix="em-relay-")

    async def arrived(ws):
        em_link_gate.mark_relayed(ws)
        watch = asyncio.create_task(em_relay.watch_queue(ws))
        try:
            await route(ws, secure=True)
        finally:
            # Watched until it is closed: a polite close goes on answering
            # pings, and refusing one bad message was enough to start it.
            try:
                await ws.close()
            finally:
                watch.cancel()

    _listener = await websockets.unix_serve(
        arrived, os.path.join(_dir, "link"), ssl=tls_ctx,
        ping_interval=em_wire.WS_PING_INTERVAL_S,
        ping_timeout=em_wire.WS_PING_TIMEOUT_S,
        max_size=em_link_gate.UNPROVED_MAX)   # raised once it passes the gate
    await apply()


async def _disconnect() -> None:
    global _relay, _relay_task
    task, _relay, _relay_task = _relay_task, None, None
    if task is not None:
        task.cancel()
        await asyncio.gather(task, return_exceptions=True)


async def apply() -> None:
    """Connect to the relay the settings name, or to none."""
    async with _change:
        await _apply()


async def _apply() -> None:
    global _relay, _relay_task
    await _disconnect()
    host = await _db(db.get_config, HOST_KEY)
    if not host or _listener is None:
        return
    if why := em_relay.host_problem(host):
        log.error(f"relay address {why} - not connecting")
        return
    _relay = em_relay.Relay(host, _home_key, os.path.join(_dir, "link"), _allowed,
                            code=await _db(db.get_config, CODE_KEY) or "")
    _relay_task = em_tasks.spawn(_relay.run())


async def stop() -> None:
    global _listener, _dir
    async with _change:
        await _disconnect()
    if _listener is not None:
        _listener.close()
        await _listener.wait_closed()
    if _dir is not None:
        shutil.rmtree(_dir, ignore_errors=True)
    _listener = _dir = None


async def _allowed() -> list[str]:
    return await _db(db.relay_keys)


async def push_allowed() -> None:
    """After any change to who may connect. A failure closes the relay
    connection, which closes every stream with it (rule 7)."""
    if _relay is None:
        return
    try:
        await _relay.push_allowed()
    except Exception as e:  # noqa: BLE001
        log.warning(f"could not update the relay's list ({type(e).__name__}) - reconnecting")
        await apply()


async def revoked(device_id: str) -> None:
    """This Echo may no longer connect from away. Cut here first: the relay
    is told afterwards, because one that wants to can stall being told."""
    em_link_gate.cut_relayed(device_id)
    await push_allowed()


async def cut_all() -> None:
    for row in await _db(db.get_all_devices):
        em_link_gate.cut_relayed(row["device_id"])


def status() -> dict:
    return {"configured": _relay is not None,
            "connected": bool(_relay and _relay.connected),
            "version": _relay.version if _relay else None,
            "outdated": bool(_relay and _relay.connected and em_relay.outdated(_relay.version)),
            "error": _relay.last_error if _relay else None}


def _at_home(device) -> bool:
    return bool(getattr(device, "secure", False)) and not em_link_gate.is_relayed(device.control_ws)


async def tell(device) -> None:
    """Give an Echo its settings. On connect, and when they change. An Echo
    away from home is told nothing: it would only cut itself off."""
    if CAPABILITY not in device.capabilities or not _at_home(device):
        return
    host = await _db(db.get_config, HOST_KEY)
    on = bool(host) and _home_key is not None and await _db(db.relay_enabled, device.device_id)
    msg = {"type": "relay_config", "enabled": on}
    if on:
        msg |= {"host": host, "home": em_relay.home_id(_home_key)}
    await device.send_control(msg)


async def tell_all() -> None:
    for device in list(em_state.devices.values()):
        try:
            await tell(device)
        except Exception as e:  # noqa: BLE001  one dead link must not stop the rest
            log.warning(f"[{device.device_id}] relay settings not sent: {type(e).__name__}")


async def on_relay_key(device, msg: dict) -> None:
    """The Echo's public key, in answer to tell(). Rule 4: only at home, over
    TLS, from a connection that presented the Echo's token."""
    key = msg.get("key")
    if (not _at_home(device) or not em_relay.valid_key(key)
            or not await em_link_gate.presented_its_token(device.control_ws, device.device_id)):
        log.warning(f"[{device.device_id}] relay key ignored")
        return
    if await _db(db.set_relay_key, device.device_id, key):
        await push_allowed()


async def set_enabled(device_id: str, on: bool) -> str | None:
    """The switch. Returns why it cannot be turned on, or None when done."""
    live = em_state.devices.get(device_id)
    if on:
        if live is None or not _at_home(live):
            return "This Echo has to be at home and paired first."
        if CAPABILITY not in live.capabilities:
            return "This Echo needs newer firmware."
        if not await _db(db.get_config, HOST_KEY):
            return "No relay is set."
        if not await _db(db.relay_listening_ok, device_id):
            return "Set Listening to On this Echo first."
    await _db(db.set_relay_enabled, device_id, on)
    if on:
        await push_allowed()
    else:
        await revoked(device_id)
    if live is not None and _at_home(live):
        await tell(live)
    return None
