"""
Opus encoding for reply audio.

A reply is 48 kHz mono S16, 768 kbps raw; 64 kbps Opus carries the same speech
in a twelfth of the data, which is what a weak WiFi link needs. Only an Echo
that announces `voice_opus` is sent it, as VOICE_OPUS_TYPE frames of one packet
each; every other Echo, and a controller without libopus, uses the raw frames.

libopus comes from the image (ffmpeg already needs it) through ctypes, so there
is no Python package to add. Encoding 40 ms takes 0.12 ms at complexity 5
(x86-64, 2026-12-22), so it runs on the event loop.

A framer turns PCM into data-plane frames. Both kinds take `unit` bytes of PCM
at a time, worth `seconds` of playback, and need `tail` more bytes of silence
after the last sample before everything has come out of the codec.
"""

from __future__ import annotations

import ctypes
import logging

import em_wire

log = logging.getLogger("echomuse.opus")

# 40 ms per packet: about the 42.7 ms of a raw period, so the message rate and
# the pacing granularity stay what they were. RFC 6716 allows 2.5-60 ms.
PACKET_SAMPLES = em_wire.SPEAKER_RATE * 40 // 1000
BITRATE = 64_000
COMPLEXITY = 5
MUSIC_BITRATE = 128_000    # mono
MAX_PACKET = 1500

# opus_defines.h
_OK = 0
_APPLICATION_AUDIO = 2049
_SET_BITRATE = 4002
_SET_COMPLEXITY = 4010
_GET_LOOKAHEAD = 4027

_lib = None
_lib_tried = False


def _load():
    """libopus, or None. Looked for once: its absence is the image's, and does
    not change while we run."""
    global _lib, _lib_tried
    if not _lib_tried:
        _lib_tried = True
        try:
            lib = ctypes.CDLL("libopus.so.0")
            lib.opus_encoder_create.restype = ctypes.c_void_p
            lib.opus_encoder_create.argtypes = [
                ctypes.c_int32, ctypes.c_int, ctypes.c_int, ctypes.POINTER(ctypes.c_int)]
            lib.opus_encode.restype = ctypes.c_int32
            lib.opus_encode.argtypes = [
                ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_int32]
            lib.opus_encoder_destroy.restype = None
            lib.opus_encoder_destroy.argtypes = [ctypes.c_void_p]
            _lib = lib
        except (OSError, AttributeError) as e:
            log.warning(f"[opus] libopus not usable ({e}): replies go out as raw audio")
    return _lib


class RawFramer:
    """Raw periods: SPEAKER_FRAME_TYPE frames, understood by every firmware."""
    codec = "pcm"
    unit = em_wire.SPEAKER_BYTES
    seconds = em_wire.SPEAKER_PERIOD_SECONDS
    tail = 0

    def frame(self, pcm: bytes) -> bytes:
        return bytes([em_wire.SPEAKER_FRAME_TYPE]) + pcm


class OpusFramer:
    """One stream's encoder. Make a new one per stream: the Echo starts each
    stream with a fresh decoder, and the two must agree."""
    codec = "opus"
    unit = PACKET_SAMPLES * 2
    seconds = PACKET_SAMPLES / em_wire.SPEAKER_RATE

    def __init__(self, lib, frame_type: int = em_wire.VOICE_OPUS_TYPE, bitrate: int = BITRATE):
        self._lib = lib
        self._type = frame_type
        err = ctypes.c_int()
        self._enc = lib.opus_encoder_create(
            em_wire.SPEAKER_RATE, 1, _APPLICATION_AUDIO, ctypes.byref(err))
        if err.value != _OK or not self._enc:
            self._enc = None
            raise RuntimeError(f"opus_encoder_create: {err.value}")
        self._out = ctypes.create_string_buffer(MAX_PACKET)
        lookahead = ctypes.c_int32()
        for request, arg in ((_SET_BITRATE, ctypes.c_int32(bitrate)),
                             (_SET_COMPLEXITY, ctypes.c_int32(COMPLEXITY)),
                             (_GET_LOOKAHEAD, ctypes.byref(lookahead))):
            rc = lib.opus_encoder_ctl(ctypes.c_void_p(self._enc), ctypes.c_int(request), arg)
            if rc != _OK:
                raise RuntimeError(f"opus_encoder_ctl({request}): {rc}")
        # What the encoder still holds when the last sample goes in (6.5 ms).
        self.tail = lookahead.value * 2

    def frame(self, pcm: bytes) -> bytes:
        n = self._lib.opus_encode(self._enc, pcm, PACKET_SAMPLES, self._out, MAX_PACKET)
        if n < 0:
            raise RuntimeError(f"opus_encode: {n}")
        return bytes([self._type]) + self._out.raw[:n]

    def __del__(self):
        if getattr(self, "_enc", None):
            self._lib.opus_encoder_destroy(self._enc)
            self._enc = None


def framer(voice_opus: bool):
    """The framer for one reply to an Echo that did, or did not, announce
    `voice_opus`. Anything wrong with the encoder means raw audio, never a
    silent reply."""
    lib = _load() if voice_opus else None
    if lib is not None:
        try:
            return OpusFramer(lib)
        except RuntimeError as e:
            log.warning(f"[opus] encoder not started ({e}): this reply goes out as raw audio")
    return RawFramer()


def last_units(pending: bytes, fr) -> list[bytes]:
    """The end of a stream: what is left (under one unit) padded with silence
    to whole units, with room for the codec's tail."""
    if not pending and not fr.tail:
        return []
    size = len(pending) + fr.tail
    size += -size % fr.unit
    padded = bytes(pending) + bytes(size - len(pending))
    return [padded[i:i + fr.unit] for i in range(0, size, fr.unit)]


class MusicOut:
    """One music feed's frames: Opus, or raw for an Echo that cannot take it
    or a controller without libopus."""

    def __init__(self, raw_type: int, opus: bool):
        self._raw_type = raw_type
        self._pending = bytearray()
        self._enc = None
        lib = _load() if opus else None
        if lib is not None:
            try:
                self._enc = OpusFramer(lib, em_wire.MUSIC_OPUS_TYPE, MUSIC_BITRATE)
            except RuntimeError as e:
                log.warning(f"[opus] encoder not started ({e}): this music goes out as raw audio")

    def push(self, pcm: bytes) -> list[bytes]:
        if self._enc is None:
            return [bytes([self._raw_type]) + pcm]
        self._pending += pcm
        out = []
        while len(self._pending) >= self._enc.unit:
            out.append(self._enc.frame(bytes(self._pending[:self._enc.unit])))
            del self._pending[:self._enc.unit]
        return out

    def finish(self) -> list[bytes]:
        """What the encoder still owes, before the end of the stream."""
        if self._enc is None:
            return []
        return [self._enc.frame(u) for u in last_units(bytes(self._pending), self._enc)]
