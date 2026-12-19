"""
What a RUN_END from Home Assistant means for the turn in progress.

Pure, so every event sequence can be tested as a table (tests/test_runend.py)
rather than by driving the satellite.

HA 2026.12 emits RUN_END in exactly two places (read in its source): at the
end of every pipeline run, from `end()` in the run's `finally`
(assist_pipeline/run.py), and on the wake-word interception path, which never
sends RUN_START (assist_satellite/entity.py). announce, start_conversation,
ask_question and a new run all open with `_cancel_running_pipeline()`, and a
cancelled run still reaches that `finally`. So a RUN_END after this turn's
RUN_START is always this run ending; nothing more is coming for it.

The "premature RUN_END" the old handler ignored before INTENT_END dates from
the MVP (2026-07), before RUN_START was tracked; it was the previous run's
stale tail, which em_runbarrier now discards. Ignoring it hung a turn for the
20 s streaming cap plus the 30 s reply wait whenever HA cancelled before
intent finished (#506 after STT_END, #1390 after STT_START, and still before
STT_START until this module). Found by the persona review, 2026-12-19.
"""

from __future__ import annotations

NEVER_STARTED = "never_started"    # HA refused before any run: pipeline_refused
FINISHED = "finished"              # the run's own end; outcome from what it did
ENDED_EARLY = "ended_early"        # HA cancelled it for something else: superseded


def decide(*, run_started: bool, intent_ended: bool, turn_cancelled: bool,
           answer_only: bool, stt_ended: bool, pipeline_error: bool) -> str:
    """Classify a RUN_END. Every branch ends the turn's wait on HA."""
    if not run_started:
        return NEVER_STARTED
    if (intent_ended or turn_cancelled or pipeline_error
            or (answer_only and stt_ended)):
        # An ERROR is followed by RUN_END back to back (run.py): a failure,
        # never "superseded", so the turn keeps its error cue and counts.
        return FINISHED
    return ENDED_EARLY
