"""
Wake clips from an Echo that listens privately (docs/listening.md).

Such an Echo sends nothing before its wake word fires, so a false wake could
not be heard afterwards. With wakeClipUpload on for that Echo, each of its own
wakes is followed, once the turn's audio is over, by the ~2 s that led up to
it, as FRAME_TYPE frames on /data. They are stored and reviewed exactly like
the samples the controller cuts from a streaming Echo (em_wake_samples).

    [0x0B][session u32 BE][seq u16 BE][flags][PCM 16 kHz mono S16]

flags bit 0 marks the last frame. Pure: tests/test_wake_clip.py.
"""

from __future__ import annotations

import struct

import em_wake_samples

CAPABILITY = "wake_clip"   # the Echo can send them
FEATURE = "wake_clip"      # this controller stores them
FRAME_TYPE = 0x0B
_HEADER = struct.Struct(">BIHB")
_LAST = 0x01

# Wakes remembered while their clip is on its way: it follows the turn.
_WAKES_KEPT = 8


def build_frame(session: int, seq: int, pcm: bytes, last: bool = False) -> bytes:
    """What the Echo sends; for tests and tools."""
    return _HEADER.pack(FRAME_TYPE, session, seq, _LAST if last else 0) + pcm


class Assembler:
    """One Echo's clip in progress."""

    def __init__(self) -> None:
        self._wakes: dict[int, dict] = {}
        self._session: int | None = None
        self._next = 0
        self._pcm = bytearray()

    def note_wake(self, msg: dict, model: str, ts: float) -> None:
        """Remember a wake's score, which the clip's frames do not repeat."""
        try:
            session = int(msg.get("session") or 0)
            wake = {"model": str(msg.get("model") or model),
                    "device_score": float(msg.get("score") or 0.0),
                    "threshold": float(msg.get("threshold") or 0.0), "ts": ts}
        except (TypeError, ValueError):
            return
        if not session:
            return
        self._wakes.pop(session, None)    # an Echo restarted counts from 1 again
        self._wakes[session] = wake
        while len(self._wakes) > _WAKES_KEPT:
            self._wakes.pop(next(iter(self._wakes)))

    def frame(self, raw: bytes, wanted: bool) -> dict | None:
        """Take one frame; returns the finished sample (em_planes stores it).

        `wanted` is this Echo's stored setting. A clip nobody asked for, one
        with a frame missing and one whose wake is unknown are all dropped.
        """
        if len(raw) < _HEADER.size or not wanted:
            self._reset()
            return None
        _, session, seq, flags = _HEADER.unpack_from(raw)
        if seq == 0:
            self._reset()
            if session in self._wakes:
                self._session = session
        if session != self._session or seq != self._next:
            self._reset()
            return None
        self._next += 1
        self._pcm += raw[_HEADER.size:]
        if len(self._pcm) > em_wake_samples.MAX_CLIP_BYTES:
            self._reset()
            return None
        if not flags & _LAST:
            return None
        wake, pcm = self._wakes.pop(session), bytes(self._pcm)
        self._reset()
        if not pcm:
            return None
        return {"pcm": pcm, "kind": "trigger", "score": None,
                "trigger_source": "device", **wake}

    def _reset(self) -> None:
        self._session, self._next = None, 0
        self._pcm = bytearray()
