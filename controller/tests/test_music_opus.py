"""Music goes as Opus to an Echo that can take it, and raw to any other."""

import ctypes
import math
import os
import struct

import pytest

import em_opus_reply as eo
import em_wire

RAW = 0x04
CHUNK = em_wire.SPEAKER_BYTES


def _tone(n):
    return b"".join(struct.pack("<h", int(9000 * math.sin(i * 0.06))) for i in range(n))


@pytest.fixture
def lib():
    lib = eo._load()
    if lib is None:
        assert not os.environ.get("CI"), "CI must have libopus"
        pytest.skip("no libopus")
    return lib


def _decode(frames):
    lib = ctypes.CDLL("libopus.so.0")
    lib.opus_decoder_create.restype = ctypes.c_void_p
    err = ctypes.c_int()
    dec = ctypes.c_void_p(lib.opus_decoder_create(48000, 1, ctypes.byref(err)))
    out, buf = b"", (ctypes.c_int16 * 5760)()
    for f in frames:
        assert f[0] == em_wire.MUSIC_OPUS_TYPE
        n = lib.opus_decode(dec, f[1:], len(f) - 1, buf, 5760, 0)
        assert n > 0
        out += bytes(buf)[:n * 2]
    return out


def test_raw_is_what_it_always_was():
    out, pcm = eo.MusicOut(RAW, False), _tone(CHUNK // 2)
    assert out.push(pcm) == [bytes([RAW]) + pcm] and out.finish() == []


def test_it_is_a_sixth_and_all_there(lib):
    out, pcm = eo.MusicOut(RAW, True), _tone(48000 * 4)
    frames = [f for i in range(0, len(pcm), CHUNK) for f in out.push(pcm[i:i + CHUNK])] + out.finish()
    assert sum(map(len, frames)) < len(pcm) / 5
    got = _decode(frames)
    assert len(got) >= len(pcm)
    tail = struct.unpack("<480h", got[len(pcm) - 960:len(pcm)])
    assert max(map(abs, tail)) > 3000, "the end of the track was lost"


def test_without_libopus_music_is_raw(monkeypatch):
    monkeypatch.setattr(eo, "_load", lambda: None)
    assert eo.MusicOut(RAW, True).push(bytes(CHUNK))[0][0] == RAW


ALL = ["music_opus", "output_chain", "audio_mix"]


@pytest.mark.parametrize("caps,opus", [
    (ALL, True), (ALL[1:], False), (["music_opus", "audio_mix"], False), (ALL[:2], False)])
def test_only_an_echo_that_can(caps, opus):
    import _oww_stub
    _oww_stub.install()
    try:
        import em_device
        assert em_device.Device("d", "x", caps, None).music_opus_capable is opus
    finally:
        _oww_stub.uninstall()


def test_a_feed_reaches_the_echo_whole(lib, monkeypatch):
    """The real player: every frame Opus, then one end of stream."""
    import asyncio

    import em_player
    from test_player import MixingDevice, FakeProc

    class _Echo(MixingDevice):
        music_opus_capable = True
    echo, sent = _Echo(), []

    async def send(frame):
        sent.append(frame)

    async def go():
        echo.send_data = send
        s = em_player.MediaSession(echo.device_id)
        monkeypatch.setattr(em_player, "_get_device", lambda _d: echo)
        proc = FakeProc(20)

        async def spawn(*_a, **_k):
            return proc
        monkeypatch.setattr(s, "_spawn_decoder", spawn)
        s.url = "http://x/y"
        await asyncio.wait_for(s._feed(s.url), 15)
    asyncio.run(go())
    assert sent[-1] == bytes([em_player.MUSIC_EOS_TYPE])
    assert len(_decode(sent[:-1])) >= 20 * CHUNK
