"""
Speech gate — a voice turn's audio reaches Home Assistant only once somebody
is actually speaking.

Why: Whisper does not return nothing for non-speech. A wake with nobody
talking after it — a false wake over music, or a person who changed their
mind — streamed ducked-music residue to HA, whose VAD engaged on it, and
Whisper transcribed it as "Thank you. Thank you." The assistant then answered
("you're very welcome") a question nobody asked. Measured 2026-09-22 on VVV:
four such turns in eight minutes over music.

HA's own VAD cannot be the gate, because it is what engaged. The RMS check
in `_stream_mic_audio` cannot either: residue is by definition above the
room's floor. Silero VAD separates the two cleanly on the recordings we have
— every real utterance peaked 0.72-1.00, both silent turns 0.02-0.03 — and
costs ~0.4ms per 80ms frame. The model ships inside openwakeword, which the
controller already carries, so nothing new is distributed.

The gate HOLDS audio rather than dropping it. Once a frame scores at the
threshold, the held audio is released in order ahead of it. That matters:
HA's microVAD spends its first 760ms returning a -1 sentinel, and trimming
the lead-in to a short preroll would eat the start of short commands ("stop")
— the failure `ha_vad_stalled_verdict` exists for. If the gate never opens,
nothing is sent and the turn ends on the ordinary no-speech timeout.

But only the last RELEASE_LEAD_S of it. Released whole, a late opening hands
HA everything at once: whatever loud non-speech led the turn (a barge's reply
tail and wake word tail), then the pause before the command. HA's segmenter
reads that as a command followed by silence and ends the turn before the
real command, so STT transcribes the residue. C95 2026-11-19: barge, 1.5s
pause, gate opened at +1840ms, HA ended 67ms later on "Yeah."; HA 2026.11.2's
vad.py with pymicro-vad 1.0.1 over the saved turn ends it at 1.89s, and
with only the last 1.0-1.2s released it is still listening. A gate that
opens within RELEASE_LEAD_S of the start (a command run on from the wake
word) still sends everything.

Lives on the controller, not the device, so it covers both listening modes,
every trigger (wake, button, follow-up) and any board built against the wire
spec. Privacy is unaffected: this runs after the Echo's own gate has opened.

Two ways of scoring, chosen per turn by `scoring_for` (#1293). Whispers sit
right at the bar of the one the numbers above came from: 23 of 30 passed at
1 m, against 30 of 30 scored the way Silero is normally run. That way also
passes more ducked-music residue, so it is used only when the Echo was silent.

A private wake's session starts before the wake word has quite ended, so the
Echo has the start of a command run on from it. That tail is speech, and opened
the gate with nobody talking after it: 10 of 44 silent wakes (15LE, 2026-12-26
and 27, December's music turns), all by the fourth frame. So those frames are
held like any other but cannot open it (`tail_frames`). The score then takes a
few frames to fade, so for those the bar is TAIL_THRESHOLD.

Fails open. Without the model the turn streams exactly as before.

`SpeechGate` is pure and tested; `Silero` needs onnxruntime and is not.
"""

from __future__ import annotations

import asyncio
import logging
import math
import os
import threading
from collections import deque

import numpy as np

log = logging.getLogger("echomuse")

# Silero's usual operating point. Speech measured 0.72-1.00, non-speech
# 0.02-0.03, so this is not a tight call on the data we have.
THRESHOLD = 0.5

# Bound on held audio. The no-speech timeout ends a turn after 5s of audio
# with no speech, so this is only reached if that stops being true; keeping
# the newest audio is right then, since speech onset is at the end.
MAX_HOLD_S = 8.0
# How much held audio goes out ahead of the opening frame. Above HA's 760ms
# microVAD warm-up plus its 0.3s speech_seconds, so a short command's onset
# that Silero scored under the bar still reaches HA after the warm-up. Older
# held audio scored as non-speech for over a second; it is residue or pause.
RELEASE_LEAD_S = 1.2
FRAME_S = 0.08

# RESIDUE: 640 samples (40ms) per model call, two per 80ms frame. The frame's
# probability is their mean, which is how openwakeword's wrapper scores and
# what the thresholds above were measured with.
CHUNK = 640
# QUIET: the 512 samples Silero is trained on, the frame scoring as its best
# chunk. Frames are not a whole number of these, so the rest is carried over.
QUIET_CHUNK = 512
RESIDUE, QUIET = "residue", "quiet"
# Silero misses speech that is quiet in absolute terms. Of 20 whispers at about
# -45 dBFS in a room at -54 (15LE, 2026-12-26), replaying the recordings opened
# 14 as they were and 20 with 6 dB added; live, 8 of 10 fresh ones. So a QUIET
# turn is scored as if its room sat at QUIET_FLOOR_DBFS, against the floor the
# Echo reports (-54 to -49 that night). Following the room matters: 6 dB in one
# at -39 opened on its own noise. Only what is scored is raised, never what HA
# is sent.
QUIET_FLOOR_DBFS = -45.0
QUIET_GAIN_MAX_DB = 6.0
# How long after the Echo last spoke its own sound may still be in the room
# and in the echo canceller. Generous: a whispered follow-up straight after a
# reply is judged as it always was.
SETTLE_S = 2.0
# Frames of a private wake's turn that cannot open the gate: listen.WakeLead
# (260ms) in 80ms frames. With 4, none of those 44 opened, and all 60 commands
# said in one breath with the wake word still did, 24 of them one word ("stop",
# "next"), half whispered; at 12, three were lost.
WAKE_TAIL_FRAMES = 4
# And while the tail's score fades, the next frames need more. Live with the
# four alone, a silent wake still opened the gate at 0.63 on the fifth frame,
# where a "stop" said in one breath with the wake word scored 0.98 or more.
# 0.7 to 0.9, for 3 to 5 frames, all part the recordings the same way.
TAIL_FADE_FRAMES = 4
TAIL_THRESHOLD = 0.8


def scoring_for(*, playing: bool, since_spoke_s: float | None) -> str:
    """How to score a turn: QUIET only when the Echo was making no sound.
    `playing` is music from any source, or a reply still sounding;
    `since_spoke_s` is None if it has not spoken since it connected."""
    if playing or (since_spoke_s is not None and since_spoke_s < SETTLE_S):
        return RESIDUE
    return QUIET


def gain_for(scoring: str, noise_floor: float) -> float:
    """Linear gain on what Silero hears. `noise_floor` is the room's RMS, 0..1;
    0 is not measured yet, which gets none."""
    if scoring != QUIET or noise_floor <= 0:
        return 1.0
    db = QUIET_FLOOR_DBFS - 20 * math.log10(noise_floor)
    return 10 ** (min(max(db, 0.0), QUIET_GAIN_MAX_DB) / 20)


def tail_frames(session: int | None) -> int:
    """Frames at the start of a turn that may be the wake word. `session` is
    the one the Echo opened on its own wake, a barge-in's included; None is a
    wake scored here, whose tail is dropped (em_listen.tail_discard), or a
    button or follow-up, which has none."""
    return WAKE_TAIL_FRAMES if session is not None else 0


class SpeechGate:
    """Holds a turn's frames until one scores as speech, then passes the
    last RELEASE_LEAD_S of them and everything after."""

    def __init__(self, threshold: float = THRESHOLD, max_hold_s: float = MAX_HOLD_S,
                 release_lead_s: float = RELEASE_LEAD_S, skip: int = 0):
        self.threshold = threshold
        self.skip = skip         # first frames held but never opening it
        self._held: deque[bytes] = deque(maxlen=max(1, int(max_hold_s / FRAME_S)))
        self._lead = max(0, round(release_lead_s / FRAME_S))
        self.trimmed = 0         # held frames not released when it opened
        self.open = False
        self.peak = 0.0          # highest probability seen while held
        self.frames_seen = 0
        self.opened_at = -1      # frame index that opened it, -1 if never
        self.dropped = 0         # frames pushed out of a full hold

    def push(self, frame: bytes, prob: float) -> list[bytes]:
        """Take one frame and its speech probability; return what may be sent."""
        self.frames_seen += 1
        if self.open:
            return [frame]
        early = self.frames_seen <= self.skip
        fading = self.skip and self.frames_seen <= self.skip + TAIL_FADE_FRAMES
        bar = max(self.threshold, TAIL_THRESHOLD) if fading else self.threshold
        if not early:
            self.peak = max(self.peak, prob)
        if len(self._held) == self._held.maxlen:
            self.dropped += 1
        self._held.append(frame)
        if early or prob < bar:
            return []
        self.open = True
        self.opened_at = self.frames_seen - 1
        out = list(self._held)
        self._held.clear()
        keep = self._lead + 1            # the lead plus the opening frame
        self.trimmed = max(0, len(out) - keep)
        return out[self.trimmed:]

    def summary(self) -> str:
        """One clause for the turn log: what the gate did."""
        if self.open:
            trimmed = (f", first {self.trimmed * FRAME_S * 1000:.0f}ms not sent"
                       if self.trimmed else "")
            return (f"opened at frame {self.opened_at} "
                    f"(+{self.opened_at * FRAME_S * 1000:.0f}ms){trimmed}")
        return (f"never opened: {self.frames_seen} frames held, "
                f"peak {self.peak:.2f} < {self.threshold:.2f}, nothing sent to HA")


_lock = threading.Lock()
_session = None
_load_failed = False


def _model_path() -> str | None:
    override = os.environ.get("SPEECH_GATE_MODEL")
    if override:
        return override
    # Located, never imported: see em_oww_models.resources_dir.
    import em_oww_models
    d = em_oww_models.resources_dir()
    return str(d / "silero_vad.onnx") if d else None


def _get_session():
    """The shared inference session, loaded once. None if unavailable."""
    global _session, _load_failed
    with _lock:
        if _session is not None or _load_failed:
            return _session
        path = _model_path()
        try:
            import onnxruntime as ort
            opts = ort.SessionOptions()
            opts.inter_op_num_threads = 1
            opts.intra_op_num_threads = 1
            _session = ort.InferenceSession(path, sess_options=opts,
                                            providers=["CPUExecutionProvider"])
            log.info(f"Speech gate: Silero VAD loaded ({path})")
        except Exception as e:
            _load_failed = True
            log.warning(f"Speech gate unavailable ({e}) — turns stream ungated")
        return _session


class Silero:
    """Per-turn Silero state over the shared session. Not thread-safe: one
    turn scores its frames in order, one at a time."""

    def __init__(self, session, scoring: str = RESIDUE, gain: float = 1.0):
        self._sess = session
        self.scoring = scoring
        self.gain = gain
        self._chunk = QUIET_CHUNK if scoring == QUIET else CHUNK
        self._rest = np.zeros(0, dtype=np.float32)
        self._h = np.zeros((2, 1, 64), dtype=np.float32)
        self._c = np.zeros((2, 1, 64), dtype=np.float32)
        self._sr = np.array(16000, dtype=np.int64)

    def prob(self, frame: bytes) -> float:
        x = np.frombuffer(frame, dtype=np.int16).astype(np.float32) / 32767.0
        if self.gain != 1.0:
            x = np.clip(x * self.gain, -1.0, 1.0)
        if self.scoring == QUIET:
            x = np.concatenate([self._rest, x])
            self._rest = x[len(x) - len(x) % self._chunk:]
        ps = []
        for i in range(0, len(x) - self._chunk + 1, self._chunk):
            out, self._h, self._c = self._sess.run(
                None, {"input": x[None, i:i + self._chunk], "h": self._h,
                       "c": self._c, "sr": self._sr})
            ps.append(float(out[0][0]))
        if not ps:
            return 0.0
        return max(ps) if self.scoring == QUIET else float(np.mean(ps))


async def frame_prob(vad: Silero, frame: bytes) -> float:
    """The Echo's own score where the frame came with one (em_opus), else ours."""
    speech = getattr(frame, "speech", None)
    if speech is not None:
        return speech
    return await asyncio.get_running_loop().run_in_executor(None, vad.prob, frame)


def new_turn(scoring: str = RESIDUE, noise_floor: float = 0.0) -> Silero | None:
    """A scorer for one turn, or None if the model is unavailable."""
    sess = _get_session()
    return Silero(sess, scoring, gain_for(scoring, noise_floor)) if sess is not None else None


def rms_is_speech(chunk: bytes, noise_floor: float) -> bool:
    """Whether one S16_LE PCM frame clears 3x the room noise floor (min 0.004)."""
    samples = np.frombuffer(chunk, dtype=np.int16)
    if samples.size == 0:
        return False
    rms = float(np.sqrt(np.mean((samples.astype(np.float64) / 32768.0) ** 2)))
    return rms >= max(3.0 * noise_floor, 0.004)
