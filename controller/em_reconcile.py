"""
What a device has installed, brought back in line when it connects.

A device arriving is the one moment we know what it has: its wake word
assets, start script, controller address list and (on Android) the debloat
payload are checked here, debounced per device. An emOS device's previous
boot is examined for a crash first, and its update trial confirmed, neither
debounced.
"""

from __future__ import annotations

import asyncio
import logging
import re
import time

import em_crashlog
import em_db as db
import em_dbwriter
import em_emos_ota
import em_events
import em_ota
import em_oww_assets
import em_oww_sync
import em_payloads
import em_shell
import em_state
import em_tasks

log = logging.getLogger("echomuse.api")


# How long a device is left alone after a connect-time reconcile. Devices on
# this fleet reconnect constantly — a data-plane blip, an OTA, a controller
# restart — and none of those change what is installed on the device, so
# without a debounce the shell plane would carry three round trips every time.
# Fifteen minutes is chosen against how the payloads actually change: they
# change when someone deploys a controller or edits a config, which is minutes
# to days apart, never seconds.
DEBOUNCE_S = 15 * 60

# How soon a run that did not finish may try again on the same connection's
# next reconnect. A failed run keeps nothing it was owed, so waiting out the
# full debounce left 035T without its wake word for 15 minutes (2026-10-24);
# a minute still stops a device that fails every time from pushing on every
# blip.
RETRY_S = 60


# device_id -> monotonic time of the last connect-time reconcile.
stamps: dict[str, float] = {}

# The Echo's own report overrides the debounce (#1355). A Dot 3 lost
# libonnxruntime.so to a restart 59 s after a verified install; it reconnected
# twice inside the 15 minutes reporting `degraded` with a dlopen error naming
# the file, and nothing looked until someone pressed Install by hand. The
# debounce rests on "a reconnect changes nothing installed", and a degraded
# report naming a file is the Echo saying that it has.
#
# connecting: devices inside on_connect. A report that arrives then is left
#             to it (owed), so a first connect does not install twice.
# owed:       reported during on_connect; repaired at its end if its
#             debounced steps did not run.
# repairing:  a report-driven repair is in flight.
# reported:   monotonic time of the last report-driven repair, at most one
#             per RETRY_S, so an Echo that cannot be fixed (a full /data)
#             cannot push on every redial.
connecting: set[str] = set()
owed: set[str] = set()
repairing: set[str] = set()
reported: dict[str, float] = {}


def _due(device_id: str, now: float,
                   debounce_s: float = DEBOUNCE_S) -> bool:
    """Whether this device's connect-time reconcile should run, and claim it."""
    last = stamps.get(device_id)
    if last is not None and (now - last) < debounce_s:
        return False
    # Stamped BEFORE the work rather than after: the run takes shell round
    # trips and possibly a multi-megabyte push, and a device that reconnects
    # mid-run must not start a second one against the same shell plane.
    stamps[device_id] = now
    return True


async def _collect_crash_log(live, device_id: str) -> None:
    """
    Report an emOS device's previous boot if it did not end cleanly.

    emOS saves the ram console on every boot (em_crashlog explains how a crash
    is told from a restart). A marker on the device records which copy has been
    handled, so each boot is examined once however often the device reconnects,
    and a controller restart does not report the same crash twice. The marker
    is written only after a successful read, so a device that did not answer
    is asked again on its next connect.
    """
    kmsg, seen = em_crashlog.KMSG_PATH, em_crashlog.SEEN_PATH
    probe = ""
    for attempt in range(2):
        probe = await em_shell.run(
            live, f"busybox md5sum {kmsg} 2>/dev/null; cat {seen} 2>/dev/null; "
                  f"echo {em_shell.OK_MARK}")
        if em_shell.OK_MARK in probe:
            break
        if attempt == 0:
            await asyncio.sleep(em_shell.CONNECT_RETRY_S)
            if em_state.devices.get(device_id) is not live:
                return
    else:
        log.info(f"[api] [{device_id}] crash log: no answer from the device")
        return
    m = re.search(r"\b([0-9a-f]{32})\s+" + re.escape(kmsg), probe)
    if not m:
        return  # nothing saved: a cold boot, or init that predates the copy
    md5 = m.group(1)
    if probe.count(md5) > 1:
        return  # this copy was already handled
    await asyncio.sleep(1.0)  # let the probe's shell session close
    out = await em_shell.run(live, f"cat {kmsg}; echo {em_shell.OK_MARK}", timeout=60.0)
    if em_shell.OK_MARK not in out:
        log.info(f"[api] [{device_id}] crash log: read incomplete, will retry "
                 f"on the next connect")
        return
    text = out[:out.rindex(em_shell.OK_MARK)]
    # On this boot's row: the log explains how this boot's reason came about.
    if getattr(live, "boot_id", None):
        em_dbwriter.submit(db.set_boot_prev_clean, device_id, live.boot_id,
                           em_crashlog.is_clean(text))
    msg = em_crashlog.summarise(text)
    if msg:
        log.warning(f"[api] [{device_id}] previous boot did not end cleanly — "
                    f"kernel log saved to the device's log events")
        await em_events.push_log(device_id, "error", "kernel", msg)
    await asyncio.sleep(1.0)
    await em_shell.run(live, f"echo {md5} > {seen}")


async def on_connect(device_id: str, live) -> None:
    """
    Bring a freshly-connected device's three installed payloads back in line.

    A device arriving is the one moment we know what it has, and until
    2026-09-02 nothing used it: `em_oww_sync.reconcile` ran here but returned
    early unless the device scored locally and then checked only the SELECTED
    classifier, while `em_payloads.sync_start_script` and `em_payloads.sync_debloat` ran ONLY inside
    an OTA or from the Maintenance button. So a device already on the latest
    firmware never received a payload change at all — Office sat without three
    of the four stock classifiers for a fortnight with every panel calling it
    healthy.

    Three rules:

    - **Sequential, never gathered.** All three talk to the same device over
      the same shell plane; running them concurrently contends for one session
      for no gain, since none of them is on the critical path of anything.
    - **One failure must not skip the other two.** They are unrelated payloads
      and a device with a stale debloat list should still get its wake word
      models. Each is best-effort in its own right, and this only stops them
      taking each other down.
    - **Debounced per device** (`DEBOUNCE_S`), because reconnects are
      routine on this fleet and the payloads are not. The one override is
      the Echo's own `degraded` report naming a wake word file
      (`on_degraded`, #1355).

    Runs as a background task off the connect handler: nothing about the
    handshake should wait on a shell round trip over a link measured at 5-7%
    packet loss.

    An emOS device's crash log is checked first and is NOT debounced: a device
    that crashed and came back inside the window is exactly the one to look
    at, and the on-device marker already makes a repeat check one round trip.
    """
    connecting.add(device_id)
    ran = False
    try:
        ran = await _on_connect(device_id, live)
    finally:
        connecting.discard(device_id)
    if device_id in owed:
        owed.discard(device_id)
        if not ran:
            await _repair_assets(device_id, live)


async def _on_connect(device_id: str, live) -> bool:
    """on_connect's work. Returns whether the debounced steps ran."""
    try:   # first, and not debounced: new firmware on trial is on a clock
        await em_ota.confirm_on_connect(live, device_id)
    except Exception as e:
        log.warning(f"[api] [{device_id}] firmware trial check failed ({e})", exc_info=True)
    if not live.android_userspace:
        try:
            await _collect_crash_log(live, device_id)
        except Exception as e:
            log.warning(f"[api] [{device_id}] crash log check failed ({e})")
        # Not debounced either: an image on trial has TRIAL_SECS to be
        # confirmed, and this is what confirms it after a controller restart.
        try:
            await em_emos_ota.status_on_connect(live, device_id)
        except Exception as e:
            log.warning(f"[api] [{device_id}] emOS status check failed ({e})")
    if not _due(device_id, time.monotonic()):
        return False
    if not await _reconcile_payloads(device_id, live):
        _after_failure(device_id, live)
    return True


def on_degraded(device_id: str, live, reason: str) -> None:
    """
    The Echo has just reported `degraded`. If the reason is a wake word file
    it cannot load, check and repair its assets now, whatever the debounce.
    """
    if not em_oww_assets.is_asset_fault(reason):
        return
    if device_id in connecting:
        owed.add(device_id)
        return
    now = time.monotonic()
    last = reported.get(device_id)
    if device_id in repairing or (last is not None and now - last < RETRY_S):
        return
    reported[device_id] = now
    em_tasks.spawn(_repair_assets(device_id, live), name=f"oww-repair-{device_id}")


async def _repair_assets(device_id: str, live) -> None:
    if device_id in repairing:
        return
    repairing.add(device_id)
    try:
        log.info(f"[api] [{device_id}] reconcile: the Echo cannot load a wake "
                 f"word file — checking its assets now")
        await em_oww_sync.reconcile(device_id, live)
    except Exception as e:
        log.warning(f"[api] [{device_id}] reconcile: asset repair failed ({e})")
    finally:
        repairing.discard(device_id)


async def _reconcile_payloads(device_id: str, live) -> bool:
    """The debounced steps. Returns whether every one of them finished."""
    # Held as callables, not coroutines: building all three up front and
    # abandoning two of them leaves un-awaited coroutines to warn about later.
    steps = [
        ("oww assets", lambda: em_oww_sync.reconcile(device_id, live)),
        ("start script", lambda: em_payloads.sync_start_script(live, device_id)),
        ("controller address", lambda: em_payloads.sync_endpoints(live, device_id)),
    ]
    # The debloat payload is Android-only: a pm-hide list and a Magisk
    # service.d script. emOS has neither a package manager nor Magisk, so
    # pushing it there spends a shell round trip to run `pm hide` against
    # nothing and leave a boot script no init will read. Gated on the device
    # having POSITIVELY said it is on emOS — see Device.android_userspace for
    # why absence keeps today's behaviour.
    if live.android_userspace:
        steps.append(("debloat", lambda: em_payloads.sync_debloat(live, device_id)))
    finished = True
    for name, make in steps:
        # Re-read each time, and compare IDENTITY rather than presence: these
        # take seconds, and a device that dropped and redialled part-way
        # through is a different object in the registry. The one we are
        # holding then has a shell plane nobody is on the other end of, so
        # "still connected" would be true of the registry and false of us.
        if em_state.devices.get(device_id) is not live:
            log.info(f"[api] [{device_id}] reconcile: device went away — "
                     f"stopping before {name}")
            return False
        try:
            # Only an explicit False is a failure: start script and debloat
            # return nothing, and raise when they fail.
            if await make() is False:
                finished = False
        except Exception as e:
            finished = False
            log.warning(f"[api] [{device_id}] reconcile: {name} failed ({e}) "
                        f"— continuing with the rest")
    return finished


def _after_failure(device_id: str, live) -> None:
    """
    A run that did not finish must not hold the debounce. Approving a device
    bounces its link about 3s after it connects, to hand it credentials, which
    lands in the middle of the first push; its redial was then turned away by
    this run's stamp and every reconnect for 15 minutes after it (035T,
    2026-10-24: Hey_Verona.onnx cut off, no wake word).
    """
    current = em_state.devices.get(device_id)
    if current is not None and current is not live:
        # It redialled while this run was failing, and that connect found the
        # stamp held: run again for the connection it has now.
        log.info(f"[api] [{device_id}] reconcile: did not finish and the device "
                 f"has reconnected — running again")
        stamps[device_id] = time.monotonic()
        em_tasks.spawn(_rerun(device_id, current), name=f"reconcile-{device_id}")
        return
    log.info(f"[api] [{device_id}] reconcile: did not finish — next connect "
             f"after {RETRY_S}s tries again")
    stamps[device_id] = time.monotonic() - DEBOUNCE_S + RETRY_S


async def _rerun(device_id: str, live) -> None:
    # Once only: a second failure here waits for a reconnect, so a device
    # that keeps failing cannot spin.
    if not await _reconcile_payloads(device_id, live):
        log.info(f"[api] [{device_id}] reconcile: did not finish again — next "
                 f"connect after {RETRY_S}s tries again")
        stamps[device_id] = time.monotonic() - DEBOUNCE_S + RETRY_S


def forget(device_id: str) -> None:
    """
    Drop a device's debounce stamp, so its next connect reconciles immediately.

    Called when a device is deleted: a re-added device is exactly the one whose
    payloads are least likely to be right, and it would otherwise inherit the
    silence of the row that was removed.
    """
    stamps.pop(device_id, None)
    reported.pop(device_id, None)
