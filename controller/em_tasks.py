"""
Background tasks that nothing awaits.

`asyncio.create_task` returns a task the event loop holds only weakly, so one
whose result is discarded can be garbage-collected before it finishes (the
asyncio docs say to keep a reference), and an exception it raises is reported
only when it is collected, as "Task exception was never retrieved", long after
and far from the cause. `spawn` keeps each task in a set until it is done and
logs its exception at the moment it happens.
"""

from __future__ import annotations

import asyncio
import logging
from typing import Any

log = logging.getLogger("echomuse.tasks")

_live: set[asyncio.Task] = set()


def spawn(coro, *, name: str | None = None) -> asyncio.Task:
    """Start `coro` as a task held until it finishes. Returns the task."""
    task = asyncio.get_running_loop().create_task(coro, name=name)
    _live.add(task)
    task.add_done_callback(_finished)
    return task


def _finished(task: asyncio.Task) -> None:
    _live.discard(task)
    if task.cancelled():
        return
    exc = task.exception()
    if exc is not None:
        log.error(f"background task {task.get_name()} failed: {exc!r}",
                  exc_info=exc)


def live_count() -> int:
    """Tasks started with spawn and not yet finished."""
    return len(_live)


def log_exception(task: asyncio.Task) -> None:
    """
    Standard done-callback for fire-and-forget asyncio.create_task() calls.

    Without this, an exception raised inside a task nobody awaits vanishes
    silently — asyncio only surfaces it via a "Task exception was never
    retrieved" warning at garbage-collection time, easy to miss in normal
    logs. Attach via task.add_done_callback(_log_task_exception) at every
    fire-and-forget create_task() call site (see M1 in the 2026-07-05
    review — currently applied to the button-triggered voice turn task).
    """
    if task.cancelled():
        return
    exc = task.exception()
    if exc is not None:
        log.error(f"Unhandled exception in background task {task.get_name()}: {exc}", exc_info=exc)


async def wait_queue_or_event(
    queue: asyncio.Queue[Any],
    event: asyncio.Event,
    timeout: float,
) -> tuple[bool, Any]:
    """Race `queue.get()` against `event.wait()`, up to `timeout` seconds.

    Returns (True, item) when `queue` produced an item, or (False, None) when
    `event` fired first or `timeout` elapsed. Cancels both helper tasks in a
    `finally` so cancelling the caller (e.g. a stream timeout firing) never
    leaks a Queue.get() or Event.wait() waiter.
    """
    get_task = asyncio.ensure_future(queue.get())
    vad_task = asyncio.ensure_future(event.wait())
    try:
        done, _ = await asyncio.wait(
            (get_task, vad_task),
            timeout=timeout,
            return_when=asyncio.FIRST_COMPLETED,
        )
    finally:
        # Belt-and-braces: if this coroutine itself gets cancelled
        # while parked in the wait above (e.g. the 20s hard-cap
        # asyncio.timeout_at in run_esphome_voice_turn firing), the
        # CancelledError propagates straight through asyncio.wait()
        # without touching get_task/vad_task — they're independent
        # tasks, not sub-awaits, so nothing cancels them for us.
        # Cancelling both unconditionally here (a no-op if already
        # done) prevents that from leaking a Queue.get() waiter and
        # an Event.wait() waiter on every turn that hits the cap.
        get_task.cancel()
        vad_task.cancel()
    if get_task not in done:
        return False, None
    return True, get_task.result()
