"""
VoiceAssistantAnnounceFinished is HA's completion signal, and HA BLOCKS on it.

`assist_satellite.entity.async_internal_announce` documents `async_announce`
as "should block until the announcement is done playing", holds
`_is_announcing` and the RESPONDING state for its duration, and raises
`SatelliteBusyError` if another announcement arrives meanwhile. The esphome
integration implements that by awaiting our reply
(`send_voice_assistant_announcement_await_response`).

We used to answer it synchronously in the message handler, before a byte had
played. So the `assist_satellite.announce` service returned early, the entity
left RESPONDING early, and two chained announcements overlapped on the device
instead of queueing behind HA's own guard.

The justification in the code was that the setup wizard would otherwise time
out. It would not: `_ANNOUNCEMENT_TIMEOUT_SEC` is 5 minutes, and the wizard's
connection test does not wait on this message at all — it fires when the device
fetches the `CONNECTION_TEST_URL_BASE` media id.

Both directions are pinned here, because they pull against each other and the
code reads fine either way: the reply must not come early, and it must always
come.

The sequencing lives in `em_announce` rather than `em_esphome` so this suite can
reach it — the suite does not import `em_esphome` (zeroconf, aiohttp, the
database). Async tests run through `asyncio.run()`, the idiom the rest of the
suite uses; pytest-asyncio is not in the test environment and this is not worth
adding it for.
"""

import asyncio
import re
from pathlib import Path

import em_announce

CONTROLLER = Path(__file__).resolve().parents[1]
ESPHOME_SRC = (CONTROLLER / "em_esphome.py").read_text()


def fetch_returning(pcm):
    async def _fetch(url):
        return pcm

    return _fetch


def fetch_raising(exc):
    async def _fetch(url):
        raise exc

    return _fetch


async def play_nothing(pcm):
    return None


class Replies:
    """Records what was reported to HA, and when."""

    def __init__(self):
        self.calls = []

    def __call__(self, ok):
        self.calls.append(ok)


# ── The reply lands after playback, not before ───────────────────────────────


def test_the_reply_waits_for_playback_to_finish():
    """
    The whole point. While the audio is playing HA must still be blocked, so a
    second announcement queues rather than talking over the first.
    """
    replies = Replies()
    playing = asyncio.Event()
    release = asyncio.Event()

    async def slow_play(pcm):
        playing.set()
        await release.wait()

    async def main():
        task = asyncio.create_task(
            em_announce.run(
                "http://ha/x.flac",
                fetch=fetch_returning(b"\x00\x00" * 100),
                play=slow_play,
                on_finished=replies,
            )
        )
        await playing.wait()
        during = list(replies.calls)
        release.set()
        await task
        return during

    during = asyncio.run(main())
    assert during == [], "reported finished while the audio was still playing"
    assert replies.calls == [True]


def test_success_is_reported_when_the_audio_reached_the_speaker():
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=play_nothing,
            on_finished=replies,
        )
    )
    assert replies.calls == [True]


# ── The reply always comes ───────────────────────────────────────────────────


def test_a_fetch_failure_still_replies():
    """
    Not replying parks HA for five minutes holding _is_announcing, after which
    every announcement fails SatelliteBusyError. success=False is strictly
    better than silence.
    """
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_raising(RuntimeError("ha unreachable")),
            play=play_nothing,
            on_finished=replies,
        )
    )
    assert replies.calls == [False]


def test_a_failing_playback_still_replies():
    replies = Replies()

    async def boom(pcm):
        raise RuntimeError("device gone")

    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=boom,
            on_finished=replies,
        )
    )
    assert replies.calls == [False]


def test_an_empty_media_id_still_replies():
    replies = Replies()
    asyncio.run(
        em_announce.run("", fetch=fetch_returning(b""), play=play_nothing, on_finished=replies)
    )
    assert replies.calls == [False]


def test_no_playback_callback_is_not_a_success():
    """
    Audio fetched but nothing to play it on — the physical device is not
    connected. HA should not be told the announcement happened.
    """
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=None,
            on_finished=replies,
        )
    )
    assert replies.calls == [False]


def test_empty_audio_is_not_a_success():
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b""),
            play=play_nothing,
            on_finished=replies,
        )
    )
    assert replies.calls == [False]


def test_a_wedged_playback_gives_up_and_replies():
    """
    Our cap has to fire before HA's, or HA is the one left holding the
    announcement. The layer below is already bounded; this is the guard for
    when it isn't.
    """
    replies = Replies()

    async def wedged(pcm):
        await asyncio.sleep(30)

    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=wedged,
            on_finished=replies,
            limit=0.05,
        )
    )
    assert replies.calls == [False]


def test_a_long_clip_is_played_to_its_end():
    """
    Playback is paced, so it takes as long as the clip: the fetch's timeout
    must not cut it (#1453 cut a 150s announcement at 124s).
    """
    replies, finished = Replies(), []

    async def long_clip(pcm):
        await asyncio.sleep(0.2)
        finished.append(True)

    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=long_clip,
            on_finished=replies,
            timeout=0.05,
            preannounce_media_id="http://ha/chime.flac",
        )
    )
    assert finished == [True] and replies.calls == [True]


def test_a_message_that_hangs_after_the_chime_still_times_out():
    """Having the chime must not leave the message's fetch without its cap."""
    replies = Replies()

    async def fetch(url):
        if "chime" not in url:
            await asyncio.sleep(30)
        return b"\x00\x00" * 100

    async def go():
        await asyncio.wait_for(em_announce.run(
            "http://ha/x.flac", fetch=fetch, play=play_nothing,
            on_finished=replies, timeout=0.05,
            preannounce_media_id="http://ha/chime.flac"), 2)

    asyncio.run(go())
    assert replies.calls == [False]


def test_exactly_one_reply_per_announcement():
    """
    A second AnnounceFinished has no run to belong to — HA pairs it with
    whatever it is waiting for next.
    """
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=play_nothing,
            on_finished=replies,
        )
    )
    assert len(replies.calls) == 1


def test_a_play_callback_reporting_failure_is_not_a_success():
    """
    The device can cancel mid-playback — a mute, a button press — and then the
    user did not hear the announcement. Reporting success for it is untrue, and
    success is the one fact this reply carries.
    """
    replies = Replies()

    async def cancelled(pcm):
        return False

    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=cancelled,
            on_finished=replies,
        )
    )
    assert replies.calls == [False]


def test_a_play_callback_with_no_opinion_counts_as_played():
    """
    Most callbacks return None. Treating that as failure would report every
    ordinary announcement as failed.
    """
    replies = Replies()
    asyncio.run(
        em_announce.run(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=play_nothing,
            on_finished=replies,
        )
    )
    assert replies.calls == [True]


# ── the other way HA announces ───────────────────────────────────────────────


def test_play_media_announce_plays_without_replying():
    """
    HA has TWO announce paths and only one waits for a completion message.
    `play_media` with announce=true is an ordinary media_player command;
    sending AnnounceFinished for it answers a question nobody asked.
    """
    played = []

    async def play(pcm):
        played.append(len(pcm))

    ok = asyncio.run(
        em_announce.play_media(
            "http://ha/x.flac",
            fetch=fetch_returning(b"\x00\x00" * 100),
            play=play,
        )
    )
    assert ok is True
    assert played == [200]


def test_our_cap_sits_under_has():
    """
    HA's _ANNOUNCEMENT_TIMEOUT_SEC is 5 minutes. Ours must be comfortably
    below it — the point of a cap here is to be the side that gives up first.
    """
    assert em_announce.ANNOUNCE_TIMEOUT_S < em_announce.ANNOUNCE_LIMIT_S < 300


# ── The wiring, pinned against the source ────────────────────────────────────


def test_the_handler_does_not_answer_the_announce_itself():
    """
    The bug, in the shape it took: AnnounceFinished constructed in the
    message handler, so HA was answered before the background task had
    fetched anything. Everything else here would still pass with that
    restored.
    """
    handler = ESPHOME_SRC[ESPHOME_SRC.index("def handle_message"):]
    handler = handler[: handler.index("\n    def ", 10)]
    assert "VoiceAssistantAnnounceFinished" not in handler, (
        "the announce is answered in the message handler again — HA is told "
        "the announcement finished before any audio has played"
    )


def test_announcing_state_is_still_sent_synchronously():
    """
    ANNOUNCING describes the state we are ENTERING, unlike the completion
    reply, so it belongs in the handler. Moving it out would leave the entity
    idle for the length of the announcement.
    """
    handler = ESPHOME_SRC[ESPHOME_SRC.index("def handle_message"):]
    handler = handler[: handler.index("\n    def ", 10)]
    assert "MediaPlayerState.ANNOUNCING" in handler


def test_both_announce_paths_resolve_the_callback_the_same_way():
    """
    Renaming the shared helper broke the play_media path and not the other,
    because only one call site was checked — every play_media announce raised
    AttributeError on a released build (2026-08-17). One resolver, used by
    both, so there is nothing to miss next time.
    """
    src = ESPHOME_SRC
    assert src.count("_announce_play_cb()") >= 2, (
        "the two announce paths must share one callback resolver"
    )
    assert "_fetch_and_play_announce" not in src, (
        "a caller still references the removed helper"
    )


def test_no_handler_dispatches_to_a_method_that_does_not_exist():
    """
    handle_message catches nothing: a missing attribute surfaces only as
    'handle_message raised for MediaPlayerCommandRequest' in the log, at
    runtime, on a device someone is using. Cheap to check statically.
    """
    src = ESPHOME_SRC
    base = (CONTROLLER / "esphome" / "satellite_server.py").read_text()
    defined = set(re.findall(r"^    (?:async )?def (_[a-z_]+)", src + base, re.M))
    # Callables held as attributes rather than defined as methods — the
    # turn-scoped callbacks. Assigned with aligned "=" so the spacing varies.
    held = set(re.findall(r"self\.(_[a-z_]+)\s*[:=]", src))
    called = set(re.findall(r"self\.(_[a-z_]+)\(", src))
    missing = called - defined - held
    assert not missing, f"dispatched to methods that do not exist: {sorted(missing)}"


# ── The quiet at the end of a message the Echo listens after ────────────────
#
# How long the Echo pauses before it listens is ours to set, not the
# text-to-speech engine's. Engines pad their clips by different amounts.

import numpy as np

RATE = 48000


def _tone(seconds: float, amp: float = 0.3) -> np.ndarray:
    t = np.arange(int(RATE * seconds)) / RATE
    return (np.sin(2 * np.pi * 440 * t) * amp * 32767).astype("<i2")


def _quiet(seconds: float, noise: float = 0.0) -> np.ndarray:
    n = int(RATE * seconds)
    if not noise:
        return np.zeros(n, dtype="<i2")
    rng = np.random.default_rng(1)
    return (rng.standard_normal(n) * noise * 32767).astype("<i2")


def _secs(pcm: bytes) -> float:
    return len(pcm) / 2 / RATE


def test_every_clip_ends_on_the_same_tail_whatever_the_engine_added():
    for pad in (0.0, 0.05, 0.19, 0.2, 0.44, 1.0, 3.0):
        clip = np.concatenate([_tone(1.0), _quiet(pad)]).tobytes()
        out = em_announce.set_trailing_quiet(clip, RATE)
        assert abs(_secs(out) - 1.2) < 0.011, pad
        # The sound itself is untouched.
        assert out[:RATE * 2] == clip[:RATE * 2]


def test_a_short_tail_is_filled_out_with_silence_after_what_was_there():
    """The clip's own decay stays; silence is added behind it."""
    clip = np.concatenate([_tone(1.0), _quiet(0.05, noise=0.0005)]).tobytes()
    out = em_announce.set_trailing_quiet(clip, RATE)
    assert out[:len(clip)] == clip
    assert set(out[len(clip):]) == {0}


def test_quiet_before_and_inside_the_message_is_kept():
    clip = np.concatenate([_quiet(0.5), _tone(0.5), _quiet(0.8), _tone(0.5),
                           _quiet(1.0)]).tobytes()
    out = em_announce.set_trailing_quiet(clip, RATE)
    assert abs(_secs(out) - 2.5) < 0.011


def test_a_noisy_pad_is_still_found():
    """A pad is not always digital silence."""
    clip = np.concatenate([_tone(1.0), _quiet(1.0, noise=0.0005)]).tobytes()
    assert abs(_secs(em_announce.set_trailing_quiet(clip, RATE)) - 1.2) < 0.011


def test_a_quiet_voice_is_not_taken_for_silence():
    """The bar is relative to the clip's own loudest moment."""
    clip = np.concatenate([_tone(1.0, amp=0.004), _quiet(1.0)]).tobytes()
    assert abs(_secs(em_announce.set_trailing_quiet(clip, RATE)) - 1.2) < 0.011


def test_clips_with_nothing_to_measure_come_back_untouched():
    silence = _quiet(2.0).tobytes()
    assert em_announce.set_trailing_quiet(silence, RATE) == silence
    assert em_announce.set_trailing_quiet(b"", RATE) == b""
    assert em_announce.set_trailing_quiet(b"\x01\x02", RATE) == b"\x01\x02"


def test_an_odd_byte_never_splits_a_sample():
    clip = np.concatenate([_tone(1.0), _quiet(1.0)]).tobytes() + b"\x7f"
    assert len(em_announce.set_trailing_quiet(clip, RATE)) % 2 == 0


def test_the_message_gets_the_tail_and_the_chime_does_not():
    played = []

    async def fetch(media_id):
        return {"chime": b"CHIME---", "msg": b"MESSAGE-"}[media_id]

    async def play(pcm):
        played.append(pcm)

    asyncio.run(em_announce.run(
        "msg", fetch=fetch, play=play, on_finished=lambda ok: None,
        preannounce_media_id="chime", tail=lambda pcm: pcm[:3]))
    assert played == [b"CHIME---MES"], "one clip: a timer rang between two (15LE, 2026-12-31)"


def test_only_a_message_the_echo_listens_after_is_trimmed():
    call = ESPHOME_SRC.split("await em_announce.run(")[1].split("\n        )")[0]
    assert "set_trailing_quiet" in call
    assert "if start_conversation else None" in call


# ── A wake the Echo acted on over an announcement takes the turn ─────────────
# The Echo flushes its own speaker at a barge crossing (listen.CutReplyOnBarge),
# announcements included. The controller used to decline every wake over an
# announcement no turn owned, so the announcement died and nothing listened
# (41C8, 2026-11-20: three wakes, three dead announcements, no turn).

class FakeDevice:
    def __init__(self, speaking=True):
        self.device_id = "dev"
        self.speaking = speaking
        self.cancel_event = asyncio.Event()


def test_a_turn_only_when_the_echo_cut_the_announcement():
    take = em_announce.wake_takes_turn
    assert take({"barge": True}, True)
    # Barge-in off: the Echo does not cut, the announcement plays on.
    assert not take({"barge": True}, False)
    # Not heard over playback: the Echo did not cut either.
    assert not take({"barge": False}, True)
    assert not take({}, True)
    assert not take({"barge": None}, True)


def test_the_turn_starts_after_the_announcement_has_unwound():
    dev = FakeDevice()
    seen = []

    async def turn(d, ev):
        # The turn clears cancel_event; the playback must have seen it first.
        seen.append((d.speaking, d.cancel_event.is_set(), ev))

    async def main():
        async def playback_unwinds():
            await dev.cancel_event.wait()
            await asyncio.sleep(0.05)
            dev.speaking = False
        unwind = asyncio.create_task(playback_unwinds())
        await em_announce.stop_then_turn(dev, {"session": 7}, turn, timeout=0.3, poll=0.005)
        unwind.cancel()

    asyncio.run(main())
    assert seen == [(False, True, {"session": 7})]


def test_the_turn_still_runs_when_the_announcement_will_not_stop(caplog):
    dev = FakeDevice()
    seen = []

    async def turn(d, ev):
        seen.append(ev)

    asyncio.run(em_announce.stop_then_turn(dev, {"session": 8}, turn, timeout=0.03, poll=0.005))
    assert seen == [{"session": 8}]
    assert dev.cancel_event.is_set()
    assert "starting the turn anyway" in caplog.text


def test_nothing_waits_when_the_announcement_already_ended():
    dev = FakeDevice(speaking=False)
    seen = []

    async def turn(d, ev):
        seen.append(ev)

    async def main():
        t0 = asyncio.get_event_loop().time()
        await em_announce.stop_then_turn(dev, {"session": 9}, turn, timeout=5.0)
        return asyncio.get_event_loop().time() - t0

    assert asyncio.run(main()) < 0.5
    assert seen == [{"session": 9}]


def test_the_private_listener_uses_the_rule():
    import _sources
    body = _sources.code_only(_sources.def_source("private_listen"))
    assert "em_announce.wake_takes_turn(ev, device.barge_in_enabled)" in body
    assert "em_announce.stop_then_turn(device, ev, _private_wake_turn)" in body
    # Still declined when the rule says no.
    assert "listen_close(ev['session'], 'speaking')" in body
