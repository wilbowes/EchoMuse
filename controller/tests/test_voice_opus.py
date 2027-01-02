"""
Opus replies (em_opus_reply.py): what goes on the wire, and that nobody who cannot
decode it is ever sent it. Packets are decoded back through libopus itself.
"""

import asyncio
import ctypes
import os
import types

import numpy as np
import pytest

import em_device
import em_opus_reply
import em_wire

RATE = em_wire.SPEAKER_RATE
CHAIN = ["output_chain"]


@pytest.fixture
def libopus():
    lib = em_opus_reply._load()
    if lib is None:
        # A skip in CI would be this file quietly testing nothing.
        if os.environ.get("CI"):
            pytest.fail("libopus.so.0 is missing on the CI runner")
        pytest.skip("no libopus.so.0 here")
    return lib


def decode(lib, packets) -> np.ndarray:
    lib.opus_decoder_create.restype = ctypes.c_void_p
    err = ctypes.c_int()
    dec = ctypes.c_void_p(lib.opus_decoder_create(RATE, 1, ctypes.byref(err)))
    assert err.value == 0
    out, buf = [], (ctypes.c_int16 * 5760)()
    for p in packets:
        n = lib.opus_decode(dec, p, len(p), buf, 5760, 0)
        assert n == em_opus_reply.PACKET_SAMPLES, "every packet is one 40 ms frame"
        out.append(np.array(buf[:n], np.int16))
    lib.opus_decoder_destroy(dec)
    return np.concatenate(out)


def tone(samples: int, hz: float = 440.0) -> bytes:
    t = np.arange(samples) / RATE
    return (8000 * np.sin(2 * np.pi * hz * t)).astype("<i2").tobytes()


class Passthrough:
    def process(self, pcm):
        return pcm

    def flush(self):
        return b""


def make_device(caps):
    """Just enough of a Device for the two reply senders to run for real."""
    sent = []

    async def send_data(data):
        sent.append(bytes(data))

    async def set_speaking(_value):
        pass

    async def no_pacing(_sent, _started):
        return 0.0   # test_voice_pacing drives that, over both codecs

    dev = types.SimpleNamespace(
        _voice_plane=asyncio.Lock(), _hold_voice_lead=no_pacing, clip_write_seconds=0.0,
        device_id="TEST", capabilities=caps, cancel_event=asyncio.Event(),
        begin_data_stream=lambda: None, send_data=send_data,
        _set_speaking=set_speaking, playback_send_t0=None, sent=sent)
    dev.output_chain_on_device = em_device.Device.output_chain_on_device.fget(dev)
    dev.voice_opus_capable = em_device.Device.voice_opus_capable.fget(dev)
    return dev


def send(caps, pcm, chunk=5000, chunks=True):
    async def source():
        for i in range(0, len(pcm), chunk):
            yield pcm[i:i + chunk]

    async def go():
        dev = make_device(caps)
        if chunks:
            await em_device.Device.stream_speaker_chunks(dev, source(), Passthrough())
        else:
            await em_device.Device.stream_speaker(dev, pcm)
        return dev.sent
    return asyncio.run(go())


@pytest.mark.parametrize("caps, opus", [
    ([], False),
    (CHAIN, False),
    (["voice_opus"], False),            # the limiter would run before the codec
    (["voice_opus", "output_chain"], True),
])
def test_only_a_device_that_can_decode_it_is_sent_opus(libopus, caps, opus):
    for chunks in (True, False):
        types_sent = {f[0] for f in send(caps, tone(RATE), chunks=chunks)}
        want = em_wire.VOICE_OPUS_TYPE if opus else em_wire.SPEAKER_FRAME_TYPE
        assert types_sent == {want, em_wire.SPEAKER_EOS_TYPE}


@pytest.mark.parametrize("chunks", [True, False])
def test_raw_replies_are_byte_for_byte_what_they_were(chunks):
    pcm = tone(RATE // 2 + 77)
    sent = send(CHAIN, pcm, chunks=chunks)
    assert sent[-1] == bytes([em_wire.SPEAKER_EOS_TYPE])
    assert all(len(f) == em_wire.SPEAKER_BYTES + 1 for f in sent[:-1])
    audio = b"".join(f[1:] for f in sent[:-1])
    assert audio[:len(pcm)] == pcm
    assert not any(audio[len(pcm):]) and len(audio) - len(pcm) < em_wire.SPEAKER_BYTES


@pytest.mark.parametrize("chunks", [True, False])
@pytest.mark.parametrize("extra", [0, 1, 1600, 1700, 1919])
def test_the_last_word_survives_the_codec(libopus, chunks, extra):
    """The encoder holds 312 samples back. `extra` places the end of the reply
    either side of where the padding alone would have covered that."""
    samples = 10 * em_opus_reply.PACKET_SAMPLES + extra
    pcm = bytes((samples - 480) * 2) + tone(480, 1000)     # 10 ms at the very end
    sent = send(["voice_opus", "output_chain"], pcm, chunks=chunks)
    assert sent[-1] == bytes([em_wire.SPEAKER_EOS_TYPE])
    heard = decode(libopus, [f[1:] for f in sent[:-1]])
    assert len(heard) >= samples + 312
    end = heard[samples + 312 - 240:samples + 312].astype(float)
    assert np.sqrt(np.mean(end ** 2)) > 2000, "the end of the reply was cut off"


def test_a_reply_is_a_tenth_of_the_data(libopus):
    pcm = tone(5 * RATE)
    size = sum(map(len, send(["voice_opus", "output_chain"], pcm, chunks=False)))
    assert size < len(pcm) / 10


def test_an_empty_reply_sends_only_its_end(libopus):
    for chunks in (True, False):
        frames = send(["voice_opus", "output_chain"], b"", chunks=chunks)
        assert frames == [bytes([em_wire.SPEAKER_EOS_TYPE])]


def test_no_libopus_means_raw_audio_not_silence(monkeypatch):
    monkeypatch.setattr(em_opus_reply, "_lib", None)
    monkeypatch.setattr(em_opus_reply, "_lib_tried", True)
    assert em_opus_reply.framer(True).codec == "pcm"


def test_an_encoder_that_will_not_start_means_raw_audio(monkeypatch, libopus):
    def refuse(_lib):
        raise RuntimeError("no")
    monkeypatch.setattr(em_opus_reply, "OpusFramer", refuse)
    assert em_opus_reply.framer(True).codec == "pcm"
