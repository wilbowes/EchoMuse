"""
The speech gate: a turn's audio reaches HA only once a frame scores as speech,
and when it does, HA receives the last RELEASE_LEAD_S of the held stream, in
order, then everything after.

Silero itself needs onnxruntime, which the suite does not have, so the model
is stubbed; its per-turn state handling is tested against a stub session.
"""

import numpy as np

import em_speechgate as sg


def _frames(n):
    return [bytes([i]) * 2560 for i in range(n)]


def test_holds_everything_below_threshold():
    g = sg.SpeechGate(threshold=0.5)
    for f in _frames(20):
        assert g.push(f, 0.03) == []
    assert not g.open
    assert g.peak == 0.03


def test_opening_releases_the_held_stream_in_order_then_passes_through():
    g = sg.SpeechGate(threshold=0.5)
    fs = _frames(6)
    for f in fs[:3]:
        g.push(f, 0.1)
    # The opening frame comes out LAST, after what was held before it: HA must
    # receive exactly the ungated stream, only later.
    assert g.push(fs[3], 0.9) == fs[:4]
    assert g.open and g.opened_at == 3
    # Once open, nothing is scored against the bar: speech has pauses.
    assert g.push(fs[4], 0.0) == [fs[4]]
    assert g.push(fs[5], 0.0) == [fs[5]]


def test_a_late_opening_releases_only_the_lead():
    # C95 2026-11-19 (barge heard as "Yeah."): loud residue, a 1.5s pause, the command
    # at frame 23. Released whole, HA's segmenter ended the turn on the
    # residue before the command arrived.
    g = sg.SpeechGate(threshold=0.5, release_lead_s=0.4)     # 5 frames
    fs = _frames(24)
    for f in fs[:23]:
        assert g.push(f, 0.1) == []
    assert g.push(fs[23], 0.9) == fs[18:24]
    assert g.trimmed == 18
    assert "first 1440ms not sent" in g.summary()


def test_an_opening_inside_the_lead_releases_everything():
    # A command run on from the wake word opens the gate early; nothing of
    # it may be cut.
    g = sg.SpeechGate(threshold=0.5, release_lead_s=0.4)
    fs = _frames(5)
    for f in fs[:4]:
        g.push(f, 0.1)
    assert g.push(fs[4], 0.9) == fs
    assert g.trimmed == 0
    assert "not sent" not in g.summary()


def test_the_default_lead_outlasts_ha_vad_warm_up():
    # HA's pymicro-vad 1.0.1 returns -1 for its first 760ms, and its
    # VoiceCommandSegmenter then needs speech_seconds=0.3 of speech (HA
    # 2026.11.2 assist_pipeline/vad.py). A shorter lead hands HA a command's
    # onset inside the warm-up, the failure ha_vad_stalled_verdict exists for.
    assert sg.RELEASE_LEAD_S >= 0.76 + 0.3
    g = sg.SpeechGate(threshold=0.5)
    fs = _frames(40)
    for f in fs[:39]:
        g.push(f, 0.0)
    out = g.push(fs[39], 1.0)
    assert len(out) * sg.FRAME_S >= sg.RELEASE_LEAD_S


def test_threshold_is_inclusive():
    g = sg.SpeechGate(threshold=0.5)
    assert g.push(b"x", 0.5) == [b"x"]


def test_hold_is_bounded_and_keeps_the_newest():
    g = sg.SpeechGate(threshold=0.5, max_hold_s=0.4, release_lead_s=8.0)   # 5 frames
    fs = _frames(8)
    for f in fs[:7]:
        g.push(f, 0.0)
    assert g.dropped == 2
    assert g.push(fs[7], 1.0) == fs[3:8]


def test_summary_says_nothing_was_sent_when_it_never_opened():
    g = sg.SpeechGate()
    for f in _frames(3):
        g.push(f, 0.02)
    assert "nothing sent" in g.summary()
    assert "peak 0.02" in g.summary()


class _Session:
    """Stub ONNX session: probability = mean |x| of the chunk; counts state."""

    def __init__(self):
        self.calls = []

    def run(self, _outs, feeds):
        x = feeds["input"]
        assert x.shape == (1, sg.CHUNK)
        self.calls.append(float(feeds["h"][0, 0, 0]))
        h = feeds["h"] + 1.0     # state must be carried from call to call
        return [np.array([[float(np.abs(x).mean())]]), h, feeds["c"]]


def test_silero_scores_two_chunks_per_frame_and_carries_state():
    sess = _Session()
    v = sg.Silero(sess)
    loud = (np.ones(1280) * 16384).astype(np.int16).tobytes()
    p = v.prob(loud)
    assert abs(p - 0.5) < 1e-3
    v.prob(loud)
    assert sess.calls == [0.0, 1.0, 2.0, 3.0]


def test_a_new_turn_starts_from_clean_state():
    sess = _Session()
    sg.Silero(sess).prob(bytes(2560))
    sess.calls.clear()
    sg.Silero(sess).prob(bytes(2560))
    assert sess.calls[0] == 0.0


def test_rms_is_speech_scales_with_noise_floor():
    assert sg.rms_is_speech(b"", 0.0) is False
    quiet = np.zeros(1280, dtype=np.int16).tobytes()
    loud = np.full(1280, 16384, dtype=np.int16).tobytes()
    mid = np.full(1280, 512, dtype=np.int16).tobytes()
    assert sg.rms_is_speech(quiet, 0.0) is False
    assert sg.rms_is_speech(loud, 0.01) is True
    assert sg.rms_is_speech(mid, 0.01) is False
    assert sg.rms_is_speech(mid, 0.0) is True
