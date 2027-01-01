"""Per-turn notification sounds, separate from the voice/music stream.

The device owns the mixer and the wake cue. This object only schedules
processing and terminal cues, using the same lifecycle as the Assist turn.
"""
from __future__ import annotations

import asyncio
import logging

log = logging.getLogger("echomuse.notifications")

QUIET_ERRORS = {"duplicate_wake_up_detected", "stt-no-text-recognized"}


class TurnCues:
    def __init__(self, device):
        self.device = device
        self.capable = bool(getattr(device, "notification_cues_capable", False))
        self.processing = self.capable and bool(
            getattr(device, "notification_processing", False))
        self.delay = max(0, min(2000, getattr(device, "notification_delay_ms", 750))) / 1000
        self.task = None
        self.stop = asyncio.Event()
        self.spoken = False
        self.recognized = False
        self.error = None
        self.complete = False

    async def _send(self, name):
        try:
            await self.device.play_cue(name)
        except Exception:
            # Feedback is optional; never let a cue failure abort Assist.
            log.debug("Notification cue %s failed", name, exc_info=True)

    def thinking(self):
        if self.processing and self.task is None and not self.stop.is_set():
            self.task = asyncio.create_task(self._processing())

    async def _processing(self):
        try:
            await asyncio.wait_for(self.stop.wait(), timeout=self.delay)
            return
        except asyncio.TimeoutError:
            pass
        if self.stop.is_set():
            return
        await self._send("processing")
        try:
            await self.stop.wait()
        finally:
            await self._send("stop_processing")

    def speech_result(self, text):
        self.recognized = bool(text.strip())

    def reply(self):
        self.spoken = True
        self.stop.set()

    def failed(self, code):
        self.error = code or "pipeline-error"
        self.stop.set()

    async def finish(self, *, cancelled=False):
        self.stop.set()
        if self.task is not None:
            await self.task
        if not self.capable or cancelled:
            return
        if self.error is not None:
            if self.error not in QUIET_ERRORS:
                await self._send("error")
        elif self.complete and self.recognized and not self.spoken:
            await self._send("completion")
