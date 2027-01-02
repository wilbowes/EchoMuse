"""
Connecting from away: setting up the owner's relay, and each Echo's switch.
docs/relay-security.md has the rules; em_relay_service does the work.
"""

from __future__ import annotations

import asyncio
import logging
import secrets

from aiohttp import web

import em_auth as auth
import em_db as db
import em_events
import em_http
import em_relay
import em_relay_service as relay

log = logging.getLogger("echomuse.api")

# How long setting an address waits to say whether it worked.
CONNECT_WAIT_S = 12.0


def register(app: web.Application) -> None:
    app.router.add_get("/api/relay",                _get_relay)
    app.router.add_post("/api/relay/code",          _post_relay_code)
    app.router.add_post("/api/relay",               _post_relay)
    app.router.add_delete("/api/relay",             _delete_relay)
    app.router.add_post("/api/devices/{id}/relay",  _post_device_relay)


async def _db(fn, *args):
    return await asyncio.get_running_loop().run_in_executor(None, fn, *args)


async def _state() -> dict:
    return {"host": await _db(db.get_config, relay.HOST_KEY) or "",
            "codeSet": bool(await _db(db.get_config, relay.CODE_KEY)),
            **relay.status()}


@auth.require_admin
async def _get_relay(request: web.Request) -> web.Response:
    """GET /api/relay — the address and whether it is connected. Never the code."""
    return em_http.ok(await _state())


@auth.require_admin
async def _post_relay_code(request: web.Request) -> web.Response:
    """POST /api/relay/code — make a new access code, and show it this once.

    Generated here so it is never a chosen password: the relay faces the
    internet and this is what keeps strangers off it. A relay already running
    keeps the old one until its owner changes it there.
    """
    code = secrets.token_urlsafe(32)
    await _db(db.set_config, relay.CODE_KEY, code)
    await relay.apply()
    log.info(f"[api] {request['user']['username']} made a new relay access code")
    return em_http.ok({"code": code})


@auth.require_admin
async def _post_relay(request: web.Request) -> web.Response:
    """POST /api/relay {host} — use this relay, and say whether it answered."""
    body = await em_http.json_body(request)
    host = em_http.require_str(body, "host").strip().lower()
    # What gets pasted is the address bar's text.
    host = host.removeprefix("https://").rstrip("/").rstrip(".")
    if why := em_relay.host_problem(host):
        return em_http.error("bad_relay_host", f"That address {why}.", 400)
    if not await _db(db.get_config, relay.CODE_KEY):
        return em_http.error("no_relay_code", "Make an access code first.", 409)
    await _db(db.set_config, relay.HOST_KEY, host)
    await relay.apply()
    for _ in range(int(CONNECT_WAIT_S * 10)):
        if relay.status()["connected"] or relay.status()["error"]:
            break
        await asyncio.sleep(0.1)
    await relay.tell_all()
    log.info(f"[api] {request['user']['username']} set the relay address")
    return em_http.ok(await _state())


@auth.require_admin
async def _delete_relay(request: web.Request) -> web.Response:
    """DELETE /api/relay — stop using a relay. Echoes away are cut off."""
    await _db(db.set_config, relay.HOST_KEY, "")
    await _db(db.set_config, relay.CODE_KEY, "")
    await _db(db.clear_relay_enabled)
    await relay.cut_all()
    await relay.apply()
    await relay.tell_all()
    log.info(f"[api] {request['user']['username']} removed the relay")
    return em_http.ok(await _state())


@auth.require_admin
async def _post_device_relay(request: web.Request) -> web.Response:
    """POST /api/devices/{id}/relay {enabled} — whether this Echo may connect
    from away."""
    device_id = request.match_info["id"]
    body = await em_http.json_body(request)
    on = body.get("enabled")
    if not isinstance(on, bool):
        return em_http.error("bad_request", "enabled must be true or false", 400)
    if await _db(db.get_device, device_id) is None:
        return em_http.error("device_not_found", f"No device: {device_id}", 404)
    if why := await relay.set_enabled(device_id, on):
        return em_http.error("relay_unavailable", why, 409)
    log.info(f"[api] {request['user']['username']} turned connecting from away "
             f"{'on' if on else 'off'} for {device_id}")
    await em_events.push({"type": "device_updated", "device_id": device_id})
    return em_http.ok({"enabled": on})
