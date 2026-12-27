"""When a voice turn should stop waiting, as a pure function.

Split out of `em_esphome._stream_mic_audio` for the reason `em_button.decide`
and `em_linkauth.decide` were: the test suite does not import em_esphome, so
this was timing logic with two clocks and two limits and no coverage — and it
cost a real voice turn (#139) before anyone looked at it.

THE TWO CLOCKS ANSWER DIFFERENT QUESTIONS, and conflating them is the bug this
module exists to prevent:

  - "Has the user said anything?" can only be asked once their audio is
    arriving. It is measured from the FIRST REAL FRAME.
  - "Is any audio coming at all?" is measured from turn start, and is about
    the device and the link, not the person.

Measured from turn start alone, a slow link masquerades as a silent user. On
this fleet that is not hypothetical: ordinary WiFi loss (5-7%, on a link whose
actual latency is 6ms) drives TCP retransmission delays of 400-1400ms, and a
measured 1373ms gap before the first frame shortened a 5s window to 3.6s and
answered `no_speech` to someone who had spoken clearly. The device had
captured that audio perfectly and TCP was holding it.
"""

from __future__ import annotations

import asyncio
import contextlib
from collections.abc import AsyncIterator, Callable

# Seconds of quiet, measured from the first real audio frame, before an
# accidental wake is closed quietly. Matches the device's own noSpeechTimeout.
NO_SPEECH_TIMEOUT = 5.0

# Seconds from the first frame of speech before we accept that HA's VAD is not
# going to engage on this turn. Home Assistant's microVAD returns a "no answer"
# sentinel for its first 760ms whatever the input (measured across digital
# silence, room tone at 0.0021 and 0.0043, continuous speech and a 1kHz tone),
# and its VoiceCommandSegmenter then needs 0.3s of audio above its speech
# threshold before it declares a command started. So the earliest an
# STT_VAD_START can physically arrive is ~1.06s of audio, and a real turn was
# measured at 1.077s. This is more than twice that: it must never expire on a
# turn HA was about to endpoint normally.
HA_VAD_GRACE = 2.5

# Seconds of consecutive non-speech before we endpoint a turn ourselves, once
# HA's VAD has been ruled out. Deliberately longer than both of the endpointing
# rules it stands in for — HA's own default silence window is 0.7s and the
# device's vadSilenceMs default is 900ms — because our test is a crude RMS bar
# against the room's noise floor rather than a model, so it needs more evidence
# before it acts. Cutting somebody off mid-sentence is worse than the stall
# this exists to prevent.
FALLBACK_SILENCE = 1.0

# Seconds to wait for the first real frame before giving up on the turn
# entirely. Bounds the other side: audio that never arrives must still end the
# turn, or a device that dies immediately after the wake holds the HA pipeline
# open until HA's own timeout. A healthy device delivers its first
# post-preroll frame in ~300ms, so this only elapses on a genuinely stalled
# link and the ordinary path never reaches it.
FIRST_AUDIO_GRACE = 5.0

# Seconds to wait for Home Assistant's reply to BEGIN before the turn is
# abandoned. Hardcoded 30.0 until #805, where the reporter's tool-using
# conversation agent was making 5 model calls and 4 tool turns and was still
# going at 27s — a question needing one more round-trip crosses 30s in
# ordinary use, and the abandoned turn is silent: no TTS, no error anywhere
# the user can see, which from across the room is a deaf Echo.
#
# Reachable as the add-on option `tts_wait_timeout` (`EM_TTS_WAIT_TIMEOUT`).
# The default is deliberately unchanged, so no existing deployment moves.
TTS_WAIT_DEFAULT = 30.0

# The ceiling is not arbitrary. The thinking ring clears itself on
# `em_scenes.SPIN_TTL` (135s) measured from the same moment, so a wait that
# outlasts the ring does not fix the silent failure — it swaps one for
# another: an Echo that looks idle while the controller is still waiting.
TTS_WAIT_MAX = 120.0

# Hard cap in seconds on mic streaming. Starts with the wait before speech so
# a silent stream still ends even if no-speech detection never fires, then
# restarts once when speech is first heard so a late answer in a long
# follow-up window still gets its full streaming time.
STREAM_TIMEOUT = 20.0

# The longest a follow-up question can wait for speech (`followUpTimeoutS`).
FOLLOW_UP_MAX = 15

# The listening ring's dead-man TTL. The microphone can be open for the whole
# wait and then a full stream, and the ring must not go dark before it closes.
LISTENING_TTL = int(FOLLOW_UP_MAX + STREAM_TIMEOUT) + 5


def no_speech_windows(
    follow_up_timeout: int | None, mic_gated: bool
) -> dict[str, float]:
    """Keyword overrides for `no_speech_verdict` on a follow-up turn.

    A locked stream withholds even its first frame until speech, so its
    first-audio grace must match the follow-up window as well.
    """
    if follow_up_timeout is None:
        return {}
    windows: dict[str, float] = {"no_speech_timeout": follow_up_timeout}
    if mic_gated:
        windows["first_audio_grace"] = follow_up_timeout
    return windows


@contextlib.asynccontextmanager
async def stream_timeout() -> AsyncIterator[Callable[[], None]]:
    """Bound even a silent stream and give the first speech a fresh 20s."""
    loop = asyncio.get_running_loop()
    initial = loop.time() + STREAM_TIMEOUT
    async with asyncio.timeout_at(initial) as cap:
        restarted = False

        def on_speech() -> None:
            nonlocal restarted
            now = loop.time()
            if not restarted and now < initial:
                cap.reschedule(now + STREAM_TIMEOUT)
                restarted = True

        yield on_speech


def follow_up_seconds(value) -> int:
    """The `followUpTimeoutS` setting in whole seconds, held to 1-15.

    15 is also the most the firmware accepts; it treats anything else as 5.
    """
    if isinstance(value, bool) or not isinstance(value, int):
        return int(NO_SPEECH_TIMEOUT)
    return max(1, min(FOLLOW_UP_MAX, value))


def tts_wait_seconds(raw, default=TTS_WAIT_DEFAULT, maximum=TTS_WAIT_MAX):
    """The reply wait in seconds, from the raw environment string.

    Read at import with whatever an operator typed into the add-on box, so
    this must never raise and must never return something that leaves the
    turn unbounded: anything that is not a positive number falls back to the
    default, and anything above the ring's dead-man is clamped to it.
    """
    if raw is None or str(raw).strip() == "":
        return default
    try:
        value = float(raw)
    except (TypeError, ValueError):
        return default
    if value <= 0:
        return default
    return min(value, maximum)


def no_speech_verdict(now, turn_start, listening_since, speech_seen,
                      no_speech_timeout=NO_SPEECH_TIMEOUT,
                      first_audio_grace=FIRST_AUDIO_GRACE):
    """Should this turn close quietly as a no-speech?

    All times are monotonic seconds from the same clock.

    `listening_since` is when the first real (post-preroll) frame arrived, or
    None if none has. `speech_seen` is whether anything above the room's noise
    floor has been heard — once true this never closes the turn, because
    end-of-turn belongs to HA's VAD from that point, or failing that to
    `ha_vad_stalled_verdict` below.

    Returns (close, reason); reason is "" when close is False.
    """
    if speech_seen:
        return False, ""

    if listening_since is not None:
        waited, limit = now - listening_since, no_speech_timeout
        why = f"No speech within {limit}s of the first audio frame"
    else:
        waited, limit = now - turn_start, first_audio_grace
        why = f"No audio at all within {limit}s of turn start"

    if waited > limit:
        return True, why
    return False, ""


def ha_vad_stalled_verdict(now, speech_seen, ha_vad_started,
                           first_speech_at, last_speech_at,
                           grace=HA_VAD_GRACE,
                           fallback_silence=FALLBACK_SILENCE):
    """Should the controller endpoint this turn itself, HA's VAD having failed?

    All times are monotonic seconds from the same clock.

    Home Assistant's endpointing can fail to engage AT ALL, and when it does
    the turn does not end late — it runs to HA's own hardcoded 15s cap and
    reports that as an ordinary end of speech. The satellite cannot see the
    difference: `VoiceCommandSegmenter` sets `timed_out` and nothing in the
    whole of home-assistant/core ever reads it, so a timeout and a real
    endpoint arrive as the same `STT_VAD_END`.

    The failure is structural rather than flaky. The segmenter needs 0.3s of
    audio scored above its speech threshold before it will declare a command
    started, and a command that does not clear that bar can never fire
    STT_VAD_START however long it waits. Measured on this fleet: 3.2% of wake
    turns (27 of 845) ended in a 250ms bin at 15.25s, against 0-3 turns in
    every neighbouring bin, each with exactly 15,120ms of audio. Half of them
    returned nothing at all.

    So the discriminator is the ABSENCE of STT_VAD_START, not a timer — the
    same shape as the RUN_END-with-no-RUN_START rule in em_esphome, and for
    the same reason: the protocol's structure says what a timeout cannot.
    While HA's VAD is engaged this never fires and HA keeps end-of-turn, which
    is where it belongs; its endpointing is model-driven and pause-tolerant
    and ours is a threshold.

    `first_speech_at` / `last_speech_at` are when speech was first and most
    recently heard by the controller's own SNR-relative check. Silence is
    measured from the LAST speech frame rather than tracked as a run, so a
    turn whose frames stop arriving mid-utterance still ends: an empty queue
    and a quiet room are the same thing to a user waiting for an answer.

    Returns (end, reason); reason is "" when end is False.
    """
    if not speech_seen or ha_vad_started:
        return False, ""

    if first_speech_at is None or last_speech_at is None:
        return False, ""

    if now - first_speech_at < grace:
        return False, ""

    quiet = now - last_speech_at
    if quiet < fallback_silence:
        return False, ""

    return True, (
        f"HA VAD never engaged and {quiet:.1f}s quiet since speech "
        f"(controller-side endpoint)"
    )
