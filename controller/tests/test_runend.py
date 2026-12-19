"""
em_runend.decide over every RUN_END sequence HA 2026.12 can send.

HA emits RUN_END only when a run ends (assist_pipeline/run.py `end()`, in the
run's `finally`) or on wake-word interception, which sends no RUN_START
(assist_satellite/entity.py). Every row ends the turn's wait; the verdict only
decides how the turn is recorded.
"""

import itertools

import pytest

import em_runend as r

F = dict(run_started=True, intent_ended=False, turn_cancelled=False,
         answer_only=False, stt_ended=False, pipeline_error=False)


@pytest.mark.parametrize("name, state, want", [
    ("interception: RUN_END with no RUN_START", {"run_started": False}, r.NEVER_STARTED),
    ("cancel before STT_START (announce right after the wake)", {}, r.ENDED_EARLY),
    ("cancel during STT (#1390)", {}, r.ENDED_EARLY),
    ("cancel after STT_END, before intent (#506)", {"stt_ended": True}, r.ENDED_EARLY),
    ("ordinary turn", {"stt_ended": True, "intent_ended": True}, r.FINISHED),
    ("silent reply: INTENT_END then RUN_END", {"stt_ended": True, "intent_ended": True}, r.FINISHED),
    ("ask_question: ends at STT_END", {"answer_only": True, "stt_ended": True}, r.FINISHED),
    ("ask_question cancelled before STT_END", {"answer_only": True}, r.ENDED_EARLY),
    ("intent ERROR then RUN_END", {"stt_ended": True, "pipeline_error": True}, r.FINISHED),
    ("STT ERROR then RUN_END", {"pipeline_error": True}, r.FINISHED),
    ("duplicate wake ERROR right after RUN_START", {"pipeline_error": True}, r.FINISHED),
    ("our own cancel, then HA's RUN_END", {"turn_cancelled": True}, r.FINISHED),
])
def test_sequences(name, state, want):
    assert r.decide(**{**F, **state}) == want, name


def test_no_run_start_wins_over_everything():
    for bits in itertools.product([False, True], repeat=5):
        state = dict(zip(["intent_ended", "turn_cancelled", "answer_only",
                          "stt_ended", "pipeline_error"], bits))
        assert r.decide(run_started=False, **state) == r.NEVER_STARTED


def test_every_state_has_a_verdict():
    for bits in itertools.product([False, True], repeat=6):
        state = dict(zip(F, bits))
        assert r.decide(**state) in (r.NEVER_STARTED, r.FINISHED, r.ENDED_EARLY)
