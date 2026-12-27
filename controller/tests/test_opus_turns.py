"""
Turn audio as Opus (em_opus). fixtures/opus_turns.bin is what the firmware's own
encoder sent (TestWriteOpusFixture in device/internal/client), so these fail if
either half's idea of the frame moves.
"""

import asyncio
import re
import struct
from pathlib import Path

import numpy as np
import pytest

import em_listen
import em_opus
import em_speechgate
import em_wire
import _sources

ROOT = Path(__file__).resolve().parents[2]


def frames() -> list[bytes]:
    blob = (Path(__file__).parent / "fixtures" / "opus_turns.bin").read_bytes()
    out = []
    while blob:
        n = struct.unpack(">H", blob[:2])[0]
        out.append(blob[2:2 + n])
        blob = blob[2 + n:]
    return out


def tone_dbfs(pcm: bytes) -> float:
    x = np.frombuffer(pcm, "<i2") / 32768
    t = np.arange(len(x)) / em_opus.RATE
    return 20 * np.log10(2 * abs(np.mean(x * np.exp(-2j * np.pi * 440 * t))))


def test_libopus_is_here():
    """The image and CI both install it. Failing, not skipping: without it
    every Echo quietly goes back to raw audio."""
    assert em_opus._lib() is not None


def test_a_session_frame_becomes_the_raw_frame_it_stands_for():
    dec, pcm = em_opus.TurnDecoder(), b""
    for i, f in enumerate(frames()[:10]):
        session, seq, chunk = em_listen.parse_frame(dec.unwrap(f))
        assert (session, seq, len(chunk)) == (5, i, 2560)
        pcm += chunk
    assert tone_dbfs(pcm[2560:]) == pytest.approx(-12, abs=1)


def test_a_bounded_turn_becomes_a_mic_frame():
    dec = em_opus.TurnDecoder()
    turns = frames()[10:]
    first = [dec.unwrap(f) for f in turns[:5]]
    second = [dec.unwrap(f) for f in turns[5:]]
    for i, raw in enumerate(first):
        assert raw[0] == em_wire.MIC_FRAME_TYPE
        assert int.from_bytes(raw[1:3], "big") == i
        assert len(raw) == em_wire.MIC_HEADER_LEN + 2560
    assert first == second, "the second turn was decoded with the first one's state"


def test_everything_else_passes_untouched():
    dec = em_opus.TurnDecoder()
    for m in ("text", b"", b"\x01\x00\x01pcm", b"\x06{}", b"\x08{}",
              em_listen.build_frame(3, 0, b"\0" * 2560)):
        assert dec.unwrap(m) is m


def test_a_bad_packet_is_dropped_and_the_next_still_decodes():
    dec, good = em_opus.TurnDecoder(), frames()
    assert dec.unwrap(good[0][:8]) is None                 # header alone
    assert dec.unwrap(good[0][:3]) is None
    assert dec.unwrap(good[0][:8] + b"\xff" * 5) is None   # not a packet
    assert dec.bad == 3
    assert len(em_listen.parse_frame(dec.unwrap(good[0]))[2]) == 2560


def test_not_announced_where_it_cannot_be_decoded(monkeypatch):
    assert em_opus.announce(em_wire.CONTROLLER_FEATURES) == em_wire.CONTROLLER_FEATURES
    monkeypatch.setattr(em_opus, "_lib", lambda: None)
    got = em_opus.announce(em_wire.CONTROLLER_FEATURES)
    assert em_opus.FEATURE not in got
    assert len(got) == len(em_wire.CONTROLLER_FEATURES) - 1
    assert em_opus.TurnDecoder().unwrap(frames()[0]) is None


def test_the_ack_and_the_data_plane_use_it():
    assert "em_opus.announce(" in _sources.code_only(_sources.def_source("handle_control"))
    body = _sources.code_only(_sources.def_source("handle_data"))
    unwrap = body.index("turn_opus.unwrap(raw)")
    assert unwrap < body.index("raw[0]"), "a frame is read before it is unwrapped"


def test_both_halves_name_the_same_frame_and_feature():
    client = ROOT / "device" / "internal" / "client"
    code = re.search(r"frameTypeOpus\s*=\s*byte\((0x[0-9a-f]+)\)", (client / "data.go").read_text())
    assert int(code.group(1), 16) == em_opus.FRAME_TYPE
    assert f'FeatureOpusTurns = "{em_opus.FEATURE}"' in (client / "control.go").read_text()


def test_only_turn_audio_is_encoded():
    """The always-on stream is scored by the controller and stays raw."""
    go = (ROOT / "device" / "internal" / "client" / "data.go").read_text()
    assert "routeWakeFrame(state, chunk, at, sendFrame, sendListenFrame)" in go
    assert go.count("sendTurnFrame(buf[") == 2


# ── The Echo's own speech score ───────────────────────────────────────────────

def test_the_echos_score_reaches_the_gate_unchanged():
    dec, f = em_opus.TurnDecoder(), frames()[0]
    for byte, want in ((0, 0.0), (127, 0.498), (128, 0.502), (255, 1.0)):
        dec.unwrap(f[:7] + bytes([byte]) + f[8:])
        assert dec.speech == pytest.approx(want, abs=1e-3)
    assert (127 / 255 >= em_speechgate.THRESHOLD, 128 / 255 >= em_speechgate.THRESHOLD) == (False, True)


def test_a_raw_or_lost_frame_does_not_keep_the_last_ones_score():
    dec, f = em_opus.TurnDecoder(), frames()[0]
    for other in (em_listen.build_frame(3, 0, b"\0" * 2560), f[:8], f[:8] + b"\xff" * 5):
        dec.unwrap(f)
        assert dec.speech is not None
        dec.unwrap(other)
        assert dec.speech is None


class _Vad:
    def prob(self, frame):
        return 0.25


@pytest.mark.parametrize("frame,want", [
    (em_listen.Scored(b"\0" * 2560, 0.9), 0.9),
    (em_listen.Scored(b"\0" * 2560, 0.0), 0.0),       # silence, not a missing score
    (em_listen.Scored(b"\0" * 2560, None), 0.25),
    (em_listen.Frame(b"\0" * 2560, 1.0, 1.0, 0.7), 0.7),
    (em_listen.Frame(b"\0" * 2560, 1.0), 0.25),
    (b"\0" * 2560, 0.25)])
def test_the_gate_scores_only_what_came_without_one(frame, want):
    assert asyncio.run(em_speechgate.frame_prob(_Vad(), frame)) == want


def test_a_score_survives_waiting_for_its_wake():
    r = em_listen.SessionRouter()
    assert r.frame(9, em_listen.Scored(b"ab", 0.6), 0.0) == []
    assert [f.speech for f in r.open(9, 0.1)] == [0.6]


def test_both_planes_hand_the_score_on_and_the_turn_uses_it():
    body = _sources.code_only(_sources.def_source("handle_data"))
    assert body.count("device.turn_opus.speech") == 2
    assert "em_speechgate.frame_prob(vad, payload)" in _sources.code_only(_sources.def_source("_stream_mic_audio"))


def test_nothing_scores_an_echos_audio_past_its_own_score():
    """A ringing alarm listens for speech on the same audio as a turn, and did
    its own scoring. Whatever hears an Echo asks frame_prob."""
    callers = [p.name for p in _sources.MODULES
               if ".prob(" in _sources.code_only(p.read_text())
               or "vad.prob" in _sources.code_only(p.read_text())]
    assert callers == ["em_speechgate.py"]
    assert _sources.code_only(_sources.def_source("dismiss_by_speech")).count(
        "await em_speechgate.frame_prob(vad, frame)") == 2


def test_both_halves_score_alike():
    go = (ROOT / "device" / "internal" / "client" / "turnscore.go").read_text()
    def const(name):
        return float(re.search(rf"{name}\s*=\s*(-?[\d.]+)", go).group(1))
    assert const("residueChunk") == em_speechgate.CHUNK
    assert const("quietChunk") == em_speechgate.QUIET_CHUNK
    assert const("quietFloorDBFS") == em_speechgate.QUIET_FLOOR_DBFS
    assert const("quietGainMaxDB") == em_speechgate.QUIET_GAIN_MAX_DB
    assert const("playbackSettle") == em_speechgate.SETTLE_S
