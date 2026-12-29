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
        assert x.shape in ((1, sg.CHUNK), (1, sg.QUIET_CHUNK))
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


# ── Two ways of scoring (#1293) ───────────────────────────────────────────────

def test_the_quiet_way_scores_512_samples_carried_across_frames():
    """1280 is not a whole number of 512s: 2, 3, 2, 3 chunks a frame, with
    nothing skipped or scored twice."""
    seen = []

    class Rec(_Session):
        def run(self, outs, feeds):
            seen.append(feeds["input"][0].copy())
            return super().run(outs, feeds)

    v = sg.Silero(Rec(), sg.QUIET)
    pcm = np.arange(1280 * 4, dtype=np.int16)
    counts = []
    for i in range(4):
        before = len(seen)
        v.prob(pcm[i * 1280:(i + 1) * 1280].tobytes())
        counts.append(len(seen) - before)
    assert counts == [2, 3, 2, 3]
    assert all(len(s) == 512 for s in seen)
    assert np.allclose(np.concatenate(seen), pcm / 32767.0)


def test_the_quiet_way_takes_the_best_chunk_not_the_mean():
    x = np.zeros(1280, dtype=np.int16)
    x[:512] = 16384
    assert abs(sg.Silero(_Session(), sg.QUIET).prob(x.tobytes()) - 0.5) < 1e-3
    assert sg.Silero(_Session()).prob(x.tobytes()) < 0.25


def test_sensitive_only_when_the_echo_was_silent():
    assert sg.scoring_for(playing=False, since_spoke_s=None) == sg.QUIET
    assert sg.scoring_for(playing=False, since_spoke_s=sg.SETTLE_S) == sg.QUIET
    assert sg.scoring_for(playing=True, since_spoke_s=None) == sg.RESIDUE
    assert sg.scoring_for(playing=False, since_spoke_s=0.3) == sg.RESIDUE


def test_the_default_is_the_old_way():
    """em_alarm scores speech over a ringing alarm and asks for nothing."""
    assert sg.Silero(_Session()).scoring == sg.RESIDUE


class _Dev:
    """What Device.speech_scoring reads, without building a Device."""
    device_id = "G000TEST"
    speaking = False
    speaker_busy = 0
    spoke_at = None
    sendspin = None


def _scoring(monkeypatch, reported="idle", **kw):
    import em_device
    import em_player
    monkeypatch.setattr(em_player, "reported_state", lambda _id: reported)
    d = _Dev()
    for k, v in kw.items():
        setattr(d, k, v)
    return em_device.Device.speech_scoring(d)


def test_every_sound_the_echo_makes_keeps_the_old_way(monkeypatch):
    import time
    assert _scoring(monkeypatch) == sg.QUIET
    assert _scoring(monkeypatch, sendspin={"state": "connected"}) == sg.QUIET
    assert _scoring(monkeypatch, spoke_at=time.monotonic() - 60) == sg.QUIET
    # Music the turn has itself paused still reads as playing here.
    assert _scoring(monkeypatch, reported="playing") == sg.RESIDUE
    assert _scoring(monkeypatch, sendspin={"state": "playing"}) == sg.RESIDUE
    assert _scoring(monkeypatch, speaking=True) == sg.RESIDUE
    assert _scoring(monkeypatch, speaker_busy=1) == sg.RESIDUE
    assert _scoring(monkeypatch, spoke_at=time.monotonic()) == sg.RESIDUE


def test_the_end_of_a_reply_is_noted_where_speaking_clears():
    import _sources
    body = _sources.code_only(_sources.def_source("_set_speaking"))
    assert "self.spoke_at = time.monotonic()" in body
    turn = _sources.code_only(_sources.def_source("_stream_mic_audio"))
    assert "em_speechgate.new_turn(device.speech_scoring(), device.noise_floor)" in turn



def test_a_quiet_room_is_scored_louder_and_a_noisy_one_is_not():
    db = lambda how, floor_db: 20 * np.log10(sg.gain_for(how, 10 ** (floor_db / 20)))
    assert abs(db(sg.QUIET, -49) - 4) < 0.01
    assert abs(db(sg.QUIET, -70) - sg.QUIET_GAIN_MAX_DB) < 0.01
    assert db(sg.QUIET, sg.QUIET_FLOOR_DBFS) == db(sg.QUIET, -39) == 0
    assert db(sg.RESIDUE, -60) == 0                 # music turns are untouched
    assert sg.gain_for(sg.QUIET, 0.0) == 1.0        # floor not measured yet


def test_the_gain_reaches_the_model_and_never_the_audio_sent():
    x = (np.ones(1280) * 8192).astype(np.int16).tobytes()
    assert abs(sg.Silero(_Session(), sg.QUIET, 2.0).prob(x) - 0.5) < 1e-3
    assert abs(sg.Silero(_Session(), sg.QUIET, 100.0).prob(x) - 1.0) < 1e-3   # clipped
    assert sg.SpeechGate().push(x, 0.9) == [x]


# ── The wake word's own tail ──────────────────────────────────────────────────

def test_the_wake_words_tail_cannot_open_the_gate():
    g = sg.SpeechGate(skip=4)
    # A silent wake, live on 15LE (2026-12-27 03:08:30): it opened on the fifth.
    fades = (0.04, 0.56, 0.65, 0.72, 0.63, 0.58, 0.50, 0.40, 0.32, 0.31)
    assert [g.push(b"x", p) for p in fades] == [[]] * len(fades)
    assert not g.open and g.peak == 0.63       # never what the tail itself scored


def test_the_bar_is_the_usual_one_once_the_tail_has_faded():
    g = sg.SpeechGate(skip=4)
    assert [bool(g.push(b"x", 0.55)) for _ in range(9)] == [False] * 8 + [True]
    assert sg.SpeechGate().push(b"x", 0.55)    # no tail, no higher bar


def test_a_command_run_on_from_the_wake_word_is_sent_whole():
    g = sg.SpeechGate(skip=4)
    out = [g.push(bytes([i]), 0.9) for i in range(6)]
    assert out == [[], [], [], [], [bytes([i]) for i in range(5)], [bytes([5])]]


def test_only_a_session_the_echo_opened_has_a_tail():
    import _sources
    assert sg.tail_frames(7) == sg.WAKE_TAIL_FRAMES
    assert sg.tail_frames(None) == 0
    assert "skip=em_speechgate.tail_frames(device.listen_session)" in _sources.code_only(
        _sources.def_source("_stream_mic_audio"))


def test_the_tail_is_as_long_as_the_echos_lead():
    import re
    from pathlib import Path
    go = (Path(__file__).resolve().parents[2] / "device/internal/listen/listen.go").read_text()
    lead = int(re.search(r"WakeLead = (\d+) \* time.Millisecond", go).group(1))
    assert (sg.WAKE_TAIL_FRAMES - 1) * 80 < lead <= sg.WAKE_TAIL_FRAMES * 80
