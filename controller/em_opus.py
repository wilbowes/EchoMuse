"""
em_opus.py: turn audio that arrives as Opus.

An Echo sends what it hears after a wake as one Opus packet per 80 ms frame,
about 22 kbps where raw PCM is 256, when this controller announces
`opus_turns`. `TurnDecoder.unwrap` turns such a frame back into the raw frame
it stands for, so nothing past the socket knows which one arrived.

libopus is called through ctypes: the image already has it, for ffmpeg. On a
machine without it the feature is not announced and Echoes send raw audio.
"""

from __future__ import annotations

import ctypes
import functools
import logging
import struct

import em_listen
import em_wire

log = logging.getLogger("echomuse.opus")

FEATURE = "opus_turns"
FRAME_TYPE = 0x09
RATE = 16000
MAX_SAMPLES = RATE * 120 // 1000        # the longest packet Opus has
_HEADER = struct.Struct(">BIHB")        # type, session, seq, speech
_RESET_STATE = 4028                     # OPUS_RESET_STATE


@functools.lru_cache(maxsize=1)
def _lib():
    """libopus, or None where there is none."""
    try:
        lib = ctypes.CDLL("libopus.so.0")
        lib.opus_decoder_create.restype = ctypes.c_void_p
        lib.opus_decoder_create.argtypes = [
            ctypes.c_int32, ctypes.c_int, ctypes.POINTER(ctypes.c_int)]
        lib.opus_decoder_destroy.restype = None
        lib.opus_decoder_destroy.argtypes = [ctypes.c_void_p]
        lib.opus_decode.restype = ctypes.c_int
        lib.opus_decode.argtypes = [
            ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int32,
            ctypes.POINTER(ctypes.c_int16), ctypes.c_int, ctypes.c_int]
        lib.opus_decoder_ctl.restype = ctypes.c_int
        # Variadic: only the fixed arguments are declared.
        lib.opus_decoder_ctl.argtypes = [ctypes.c_void_p, ctypes.c_int]
        return lib
    except (OSError, AttributeError) as e:
        log.warning("libopus not available (%s): Echoes will send raw audio", e)
        return None


def announce(features: list[str]) -> list[str]:
    """`features`, less Opus where this machine cannot decode it. Announcing it
    regardless would lose every request: the Echo sends what it is told it can."""
    return [f for f in features if f != FEATURE or _lib() is not None]


class TurnDecoder:
    """One Echo's decoder. Opus predicts each frame from the ones before, so it
    is reset where the Echo resets its encoder: a new session, or frame 0."""

    def __init__(self) -> None:
        self._dec = None
        self._session: int | None = None
        self._pcm = (ctypes.c_int16 * MAX_SAMPLES)()
        self.speech: float | None = None    # of the frame last unwrapped
        self.packets = 0
        self.bad = 0

    def unwrap(self, raw):
        """The raw frame an Opus frame stands for; any other message unchanged;
        None for an Opus frame that does not decode. `speech` is then the
        Echo's own score for it, None for a raw frame, which has none."""
        self.speech = None
        if not isinstance(raw, bytes) or not raw or raw[0] != FRAME_TYPE:
            return raw
        if len(raw) <= _HEADER.size:
            return self._drop("no packet")
        _, session, seq, speech = _HEADER.unpack_from(raw)
        lib = _lib()
        if lib is None:
            return self._drop("no libopus")
        if self._dec is None:
            err = ctypes.c_int()
            self._dec = lib.opus_decoder_create(RATE, 1, ctypes.byref(err))
            if not self._dec:
                return self._drop(f"no decoder, error {err.value}")
        if session != self._session or seq == 0:
            lib.opus_decoder_ctl(self._dec, _RESET_STATE)
            self._session = session
        packet = raw[_HEADER.size:]
        n = lib.opus_decode(self._dec, packet, len(packet), self._pcm, MAX_SAMPLES, 0)
        if n <= 0:
            return self._drop(f"error {n}")
        if self.packets == 0:
            log.info("first turn audio as Opus: %d bytes for %d ms", len(packet), n * 1000 // RATE)
        self.packets += 1
        self.speech = speech / 255
        pcm = ctypes.string_at(self._pcm, n * 2)
        if session:
            return em_listen.build_frame(session, seq, pcm)
        return bytes([em_wire.MIC_FRAME_TYPE]) + seq.to_bytes(2, "big") + pcm

    def _drop(self, why: str) -> None:
        self.bad += 1
        if self.bad == 1 or self.bad % 100 == 0:
            log.warning("Opus frame dropped (%s), %d so far", why, self.bad)
        return None

    def __del__(self) -> None:
        if self._dec and _lib is not None and _lib() is not None:
            _lib().opus_decoder_destroy(self._dec)
            self._dec = None
