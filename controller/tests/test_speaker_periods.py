"""
#331: the limiter's look-ahead tail can push the final buffer back over a
device period, and the pad that follows it must not go negative.

`Device.stream_speaker_chunks` drains `pending` in whole periods, then
appends `stream_eq.flush()` — the limiter's held look-ahead — and pads what
is left up to one period. It padded straight from there, and

    chunk += bytes(SPEAKER_BYTES - len(chunk))

raises `ValueError: negative count` the moment the flush pushes the
remainder past a period. Measured on the 2026-08-25 soak as one turn ending
`tts_error` with `tts_bytes=0`, ~1.7s after playback had started.

The numbers come from the importable half of the chain (em_wire, em_eq,
em_limiter) and the ordering is pinned against the source.
"""

import asyncio

import numpy as np
import pytest

import _sources
import em_device
import em_eq
import em_limiter
import em_opus_reply
import em_wire
from test_voice_opus import make_device

SPEAKER_BYTES = em_wire.SPEAKER_BYTES


def _stream_body() -> str:
    """
    stream_speaker_chunks with comments stripped.

    The comments there necessarily quote the expression they exist to warn
    about, so a source search that includes them matches the warning rather
    than the code — which is how the first version of this test failed.
    """
    body = _sources.def_source("stream_speaker_chunks")
    return "\n".join(
        line for line in body.splitlines() if not line.lstrip().startswith("#")
    )


def _tail_bytes() -> int:
    """The real flush tail, measured off a real chain rather than derived."""
    eq = em_eq.StreamingEQ(48000, limiter=em_limiter.Limiter(48000))
    pcm = (np.random.default_rng(0).integers(-8000, 8000, 48000)
           .astype(np.int16).tobytes())
    eq.process(pcm)
    return len(eq.flush())


def test_the_limiter_actually_holds_a_tail():
    """If this ever became zero the bug would vanish for the wrong reason."""
    assert _tail_bytes() > 0


def test_the_tail_can_push_the_remainder_past_a_period():
    """
    The arithmetic that makes the bug reachable, stated as a fact about the
    real constants rather than a comment that can go stale.

    The drain loop leaves 0..SPEAKER_BYTES-1 bytes. Anything above
    SPEAKER_BYTES - tail overflows once the tail is appended, which for a
    uniform remainder is tail/SPEAKER_BYTES of all responses.
    """
    tail = _tail_bytes()
    largest_remainder = SPEAKER_BYTES - 1
    assert largest_remainder + tail > SPEAKER_BYTES, (
        "the tail can no longer overflow a period — if that is deliberate, "
        "this test should be deleted along with the second drain"
    )


def test_the_flush_is_drained_before_the_remainder_is_padded():
    """
    The fix, and the thing that must not be tidied away: a period has to be
    drained AFTER the flush. Padding straight from the flush is the bug, and
    it fails as a ValueError rather than as bad audio.
    """
    body = _stream_body()
    flush = body.index("stream_eq.flush()")
    pad = body.index("em_opus_reply.last_units(")
    between = body[flush:pad]
    assert "drain_whole_periods()" in between, (
        "the limiter tail must be drained into whole periods before the "
        "remainder is padded, or the pad length goes negative"
    )


def test_the_pad_can_never_be_negative_by_construction():
    """
    em_opus_reply.last_units pads whatever it is given up to whole units, so no
    remainder length can make the pad negative, and none of it is lost.
    """
    fr = em_opus_reply.RawFramer()
    for length in (0, 1, SPEAKER_BYTES - 1, SPEAKER_BYTES, SPEAKER_BYTES + 478):
        audio = b"\x01" * length
        units = em_opus_reply.last_units(audio, fr)
        assert all(len(u) == SPEAKER_BYTES for u in units)
        assert b"".join(units).rstrip(b"\0") == audio


@pytest.mark.parametrize("codec", ["pcm", "opus"])
def test_a_tail_that_spills_past_a_period_still_ends_the_reply(codec):
    """#331 itself, run: the remainder is one sample short of a unit when the
    limiter's tail arrives."""
    if codec == "opus" and em_opus_reply._load() is None:
        pytest.skip("no libopus.so.0 here")   # test_voice_opus fails for this in CI
    caps = ["output_chain"] + (["voice_opus"] if codec == "opus" else [])
    dev = make_device(caps)
    unit = em_opus_reply.framer(codec == "opus").unit
    tail = b"\x02" * _tail_bytes()

    class Chain:
        def process(self, pcm):
            return pcm

        def flush(self):
            return tail

    async def source():
        yield bytes(3 * unit - 2)

    asyncio.run(em_device.Device.stream_speaker_chunks(dev, source(), Chain()))
    assert dev.sent[-1] == bytes([em_wire.SPEAKER_EOS_TYPE])
    assert len(dev.sent) == 5, "three whole units, the spilled tail, and the end"
