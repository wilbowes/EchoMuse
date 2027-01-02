"""
New firmware on trial: it goes back to the old slot by itself unless the Echo
comes back to this controller on it.

The half on the Echo is device_payloads/start_server.sh, which explains why.
The mark is written in the same shell command that switches slots, and removed
here over the shell plane once the Echo has registered on the new firmware:
that proves the two things the next update needs, a control link and a shell.
An Echo whose start script predates this ignores the mark until it restarts.
"""

from __future__ import annotations

import asyncio
import logging
import posixpath
import time

import em_shell
import em_state

log = logging.getLogger("echomuse.api")

MARK = "/data/local/etc/echomuse/firmware.trial"
TRIAL_S = 600

# How long to go on trying to end a trial. Well inside TRIAL_S, and past a
# reconnect: the Echo registers before its shell plane is ready.
SETTLE_S = 180
RETRY_S = 5


def switch_cmd(slot: str) -> str:
    """Put `slot` on trial, switch to it and restart the firmware.

    The mark is on flash before the symlink moves. Power lost between the two
    leaves a mark for a slot that is not running, which the Echo discards.
    """
    return (f"mkdir -p {posixpath.dirname(MARK)} && "
            f"echo {slot} > {MARK}.tmp && mv {MARK}.tmp {MARK} && "
            f"{em_shell.FLUSH} && "
            f"ln -sf {slot} /data/local/bin/server && "
            f"kill $PPID")


# The marker only after the mark is gone, so a silent shell is not a success.
END_CMD = (f"rm -f {MARK}; {em_shell.FLUSH}; "
           f"[ -e {MARK} ] || echo {em_shell.OK_MARK}")


async def end(device_id: str) -> bool:
    """Keep the firmware the Echo is running now. False if it never answered,
    in which case it goes back by itself."""
    deadline = time.monotonic() + SETTLE_S
    while True:
        live = em_state.devices.get(device_id)
        if live is not None and em_shell.OK_MARK in await em_shell.run(live, END_CMD):
            return True
        if time.monotonic() >= deadline:
            log.warning(f"[api] [{device_id}] firmware trial not ended: no answer from the Echo")
            return False
        await asyncio.sleep(RETRY_S)
