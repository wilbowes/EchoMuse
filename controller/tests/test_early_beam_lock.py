"""
A turn on an unlocked mic stream locks the beam while the speech gate still holds.

mic_start without lock_mic — continuation turns, and the defensive restarts
after a turn — leaves the Echo's beamformer on ch6 omni, ~14 dB quieter than
a locked beam (#1285). The wake scorer still hears a wake on that stream;
Silero does not hear speech, and beam_lock() only ever ran once the gate
opened: each waits for the other. One turn in four ended no_speech — "64
frames held, peak 0.10 < 0.50, nothing sent to HA" after a 0.784 wake
score. The ungated branch (gate is None) already locked on RMS speech;
these pin the same lock for a turn that HAS a gate — and that it does not
set speech_seen, which would disarm the no-speech timeout the gate owns
while it holds.

The scorer is stubbed, as in test_speechgate.py: every frame scores under
the gate's bar, so the gate holds and never opens.
"""

import asyncio

import numpy as np

import _oww_stub

_oww_stub.install()
try:
    import em_esphome
    import em_speechgate
    import em_turnclock
finally:
    _oww_stub.uninstall()


def satellite() -> "em_esphome.EchoMuseSatellite":
    s = em_esphome.EchoMuseSatellite(
        device_id="G090LF0000000001", label="Test", mac_address="02:EC:00:00:00:01",
        oww_model_id="hey_jarvis_v0.1", on_disconnected_cb=lambda *_: None,
        oww_model_info=None)
    s._turn_active = True
    return s


class FakeDevice:
    """What _stream_mic_audio reads: a queue, a cancel event, a noise floor."""

    def __init__(self):
        self.voice_queue = asyncio.Queue()
        self.cancel_event = asyncio.Event()
        self.noise_floor = 0.01
        self.listen_session = None
        self.beam_locks = 0

    def speech_scoring(self):
        return em_speechgate.QUIET

    async def beam_lock(self):
        self.beam_locks += 1


class HeldScorer:
    """Stands in for Silero: every frame scores under the gate's bar, so the
    gate holds the stream and never opens. Records what it returned, so a
    test can prove a lock fired while the gate was still closed."""

    def __init__(self):
        self.probs = []

    scoring, gain = em_speechgate.QUIET, 1.0

    def prob(self, _frame: bytes) -> float:
        self.probs.append(0.03)
        return 0.03


def frame(amplitude: int) -> bytes:
    """One 80ms frame of int16 at a constant amplitude (RMS = amplitude/32768)."""
    return np.full(1280, amplitude, dtype=np.int16).tobytes()


def test_rms_speech_while_the_gate_still_holds_locks_the_beam(monkeypatch):
    scorer = HeldScorer()
    monkeypatch.setattr(em_speechgate, "new_turn", lambda *_a: scorer)

    async def main():
        s = satellite()
        dev = FakeDevice()
        for _ in range(4):
            dev.voice_queue.put_nowait(frame(16384))
        dev.voice_queue.put_nowait(em_esphome.VAD_SENTINEL_END)
        await s._stream_mic_audio(dev, preroll_discard=0)
        await asyncio.sleep(0)          # let the spawned beam_lock run
        return dev

    dev = asyncio.run(main())
    assert dev.beam_locks == 1, \
        "the beam is never locked while the gate holds — the #1285 deadlock"
    assert max(scorer.probs) < em_speechgate.THRESHOLD, \
        "the gate never opened, so this cannot be the gate-open lock"


def test_frames_below_the_noise_floor_never_lock_the_beam(monkeypatch):
    monkeypatch.setattr(em_speechgate, "new_turn", lambda *_a: HeldScorer())

    async def main():
        s = satellite()
        dev = FakeDevice()
        for _ in range(4):
            # 0.016 RMS: above the old device VAD's absolute bar, under 3×
            # the floor — ducked-music residue, not speech.
            dev.voice_queue.put_nowait(frame(512))
        dev.voice_queue.put_nowait(em_esphome.VAD_SENTINEL_END)
        await s._stream_mic_audio(dev, preroll_discard=0)
        await asyncio.sleep(0)
        return dev

    dev = asyncio.run(main())
    assert dev.beam_locks == 0, "residue under the 3×-floor bar must not lock the beam"


def test_the_early_lock_does_not_disarm_the_no_speech_timeout(monkeypatch):
    monkeypatch.setattr(em_speechgate, "new_turn", lambda *_a: HeldScorer())
    # The real verdict with the 5s window shortened, so the test does not
    # wait it out. What is proved is the input: RMS speech under a held gate
    # must not count as speech_seen, or a quiet omni stream the gate never
    # opens would sit open until HA's own cap instead of ending no_speech.
    verdict = em_turnclock.no_speech_verdict
    monkeypatch.setattr(em_turnclock, "no_speech_verdict",
                        lambda **kw: verdict(no_speech_timeout=0.3, **kw))

    async def main():
        s = satellite()
        dev = FakeDevice()
        for _ in range(3):
            dev.voice_queue.put_nowait(frame(16384))
        await asyncio.wait_for(s._stream_mic_audio(dev, preroll_discard=0), 5)
        return s, dev

    s, dev = asyncio.run(main())
    assert dev.beam_locks == 1
    assert s._no_speech_timeout, \
        "the early lock must not set speech_seen — the gate owns the timeout while it holds"
