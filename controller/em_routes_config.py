"""
Fleet config routes: the global device config every Echo inherits for the
sections it does not override, read and saved.
"""

from __future__ import annotations

import asyncio
import logging

from aiohttp import web

import em_auth as auth
import em_ble_proxy
import em_config_sections
import em_config_types
import em_db as db
import em_device_config
import em_endpoints
import em_http
import em_payloads
import em_reconcile
import em_state
import em_tasks

log = logging.getLogger("echomuse.api")


def register(app: web.Application) -> None:
    app.router.add_post("/api/notifications/test", _test_notification)
    app.router.add_get("/api/notifications/preview", _preview_chime)
    app.router.add_get("/api/notifications/active", _indicators)
    app.router.add_post("/api/notifications/active", _indicators)
    app.router.add_get("/api/notifications", _notifications)
    app.router.add_post("/api/notifications", _notifications)
    app.router.add_get("/api/global/config",   _get_global_config)
    app.router.add_post("/api/global/config",  _post_global_config)


@auth.require_auth
async def _get_global_config(request: web.Request) -> web.Response:
    """GET /api/global/config — fleet-wide default device config."""
    loop = asyncio.get_event_loop()
    config = await loop.run_in_executor(None, db.get_global_device_config)
    return em_http.ok(em_device_config.redact_console_pw(config))


@auth.require_admin
async def _post_global_config(request: web.Request) -> web.Response:
    """
    POST /api/global/config

    Persists new fleet-wide device defaults, then pushes each connected
    device its freshly resolved EFFECTIVE config.

    Since v8 that means every connected device, not just fully-inheriting
    ones: a device overriding only Ring still follows the fleet for
    Microphones, Wake word and the rest, so it has to receive this change.
    Each device gets its own resolved config rather than the raw body —
    sending the body would blow away exactly the overrides being respected.

    The body REPLACES the stored config. A body that would drop existing
    keys is refused with 409 unless it sets replace=true — see
    em_device_config.dropped_keys.
    """
    config = await em_http.json_body(request)
    loop = asyncio.get_event_loop()

    explicit_replace = bool(config.pop("replace", False))
    # Per-Echo only (em_config_sections.DEVICE_KEYS): never stored for the
    # fleet, so a fleet body cannot turn SSH on everywhere.
    for key in em_config_sections.DEVICE_KEYS:
        config.pop(key, None)
    # Raw (defaults NOT underlaid): see get_global_device_config_raw — a
    # newly-added default must not look like a key this body is deleting.
    stored = await loop.run_in_executor(None, db.get_global_device_config_raw)
    # A fresh database is seeded with them (DEFAULT_DEVICE_CONFIG). Stripped
    # from the body alone, every save looked like it was deleting them.
    for key in em_config_sections.DEVICE_KEYS:
        stored.pop(key, None)
    em_device_config.resolve_console_pw(config, stored)
    if (err := em_device_config.validate_console_timeout(config)):
        return em_http.error("bad_console_timeout", err, 400)
    if (bad := em_config_types.problems(config, stored)):
        return em_http.error("bad_config_value", "; ".join(bad), 400)
    endpoints_before = stored.get("controllerEndpoints") or []
    if "controllerEndpoints" in config:
        eps, err = em_endpoints.normalise(
            config["controllerEndpoints"], em_state.link["port"], em_state.link["tls_port"])
        if err:
            return em_http.error("bad_controller_endpoints", f"Controller address list {err}.", 400)
        config["controllerEndpoints"] = eps
    dropped = em_device_config.dropped_keys(config, stored)
    if dropped and not explicit_replace:
        return em_http.error(
            "would_drop_keys",
            f"This body would delete {len(dropped)} existing setting(s): "
            f"{', '.join(dropped)}. Config POSTs replace rather than merge — "
            f"send the full config (read-modify-write), or pass replace=true "
            f"if the deletion is intended.",
            409,
        )

    await loop.run_in_executor(None, db.set_global_device_config, config)

    # Push every connected device its own resolved effective config.
    pushed = []
    for device_id, live in list(em_state.devices.items()):
        effective = await loop.run_in_executor(
            None, db.get_effective_device_config, device_id
        )
        await em_device_config.apply_live_config(device_id, live, effective)
        pushed.append(device_id)

    if pushed:
        log.info(f"[api] Global config pushed to {len(pushed)} device(s): {pushed}")

    if (config.get("controllerEndpoints") or []) != endpoints_before:
        # Connected devices get the file now; the rest on their next connect,
        # which must not be skipped by a reconcile stamp from before the change.
        em_reconcile.stamps.clear()
        for device_id, live in list(em_state.devices.items()):
            em_tasks.spawn(em_payloads.push_endpoints(live, device_id))

    # Reconcile BT proxies for every approved device — offline ones included
    # (proxy mDNS/port lifecycle is independent of the device connection,
    # unlike the config push above). No longer filtered on inheritance: a
    # device overriding some other section still tracks the fleet's
    # bleProxyEnabled, and reconcile is idempotent either way.
    all_rows = await loop.run_in_executor(None, db.get_all_devices)
    for row in all_rows:
        if row["approved"]:
            await em_ble_proxy.reconcile(row["device_id"])

    return em_http.ok({"config": config, "pushed_to": pushed})


@auth.require_admin
async def _indicators(request):
    import em_esphome
    try:
        command = await em_http.json_body(request) if request.method == "POST" else None
        response = em_http.ok(em_esphome._controller.indicators(command))
        response.headers["Cache-Control"] = "no-store"
        return response
    except (KeyError, TypeError, ValueError):
        return em_http.error("invalid_indicator", "This indicator is no longer available.", 400)


@auth.require_admin
async def _notifications(request):
    import em_esphome
    import em_notification

    if request.method == "POST":
        try:
            data = await em_http.json_body(request)
            prefs = em_notification.preferences
            if isinstance(data, dict) and "deletePattern" in data:
                data = prefs.remove_pattern(data["deletePattern"], data.get("replacement"))
            elif isinstance(data, dict) and "restorePattern" in data:
                data = prefs.restore_pattern(data["restorePattern"])
            elif isinstance(data, dict) and data.get("deleted", []) != prefs.data["deleted"]:
                raise ValueError("Notification list changed. Reopen Notifications to refresh.")
            em_esphome._controller.save(data, publish=True)
        except ValueError as exc:
            return em_http.error("invalid_style", str(exc), 400)
    return em_http.ok(dict(em_notification.preferences.data, presets=em_notification.PRESETS,
                            chimes=em_notification.CHIMES, priorities=em_notification.PRIORITY_STYLES))


@auth.require_admin
async def _preview_chime(request):
    import io
    import wave
    import em_notification

    name = request.query.get("name")
    if name not in em_notification.CHIME_AUDIO:
        return em_http.error("unknown_sound", "Unknown notification sound.", 400)
    out = io.BytesIO()
    with wave.open(out, "wb") as wav:
        wav.setparams((1, 2, 48000, 0, "NONE", "not compressed"))
        wav.writeframes(em_notification.CHIME_AUDIO[name])
    return web.Response(body=out.getvalue(), content_type="audio/wav")


@auth.require_admin
async def _test_notification(request):
    import em_esphome

    data = await em_http.json_body(request)
    if not isinstance(data, dict) or not isinstance(data.get("device_id"), str):
        return em_http.error("invalid_target", "Select one Dot.", 400)
    server = em_esphome.get_server(data["device_id"])
    if server is None:
        return em_http.error("offline", "This Dot is unavailable.", 409)
    if "stop" in data:
        if not isinstance(data["stop"], str):
            return em_http.error("invalid_test", "Invalid test ID.", 400)
        return em_http.ok({"stopped": server.ring.stop_test(data["stop"])})
    if "draft" in data and not isinstance(data["draft"], dict):
        return em_http.error("invalid_draft", "Invalid style.", 400)
    try:
        token = server.ring.start_test(data.get("style"), True,
                                       data.get("draft"), data.get("phase", "both"))
    except ValueError as exc:
        return em_http.error("test_unavailable", str(exc), 400)
    return em_http.ok({"token": token, "duration": server.ring.test_duration})
