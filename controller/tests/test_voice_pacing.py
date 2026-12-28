"""
Pacing the voice stream, and why it has to exist at all.

The voice path sent every period as fast as the socket would take it. That
cut long responses off mid-sentence, by a chain that is mechanical rather
than probabilistic:

  the device's WS read goroutine calls PumpPeriod INLINE per audio frame →
  pump() ends in a BLOCKING send on a channel 128 periods (~5.5s) deep →
  once full the read goroutine stops calling ReadMessage → gorilla fires the
  pong handler only inside ReadMessage → the device cannot answer a ping →
  we close after 10s without one → 1011 mid-response.

Measured on Test Echo 1, 2026-08-30: 35.4s of audio sent in 21.3s, 9.8s of
it blocked in socket writes, connection closed five seconds later. Short
responses never reproduce it because they never fill 5.5s.

em_controller cannot be imported here (websockets, aiohttp), so the rule is
tested through em_pacing and the wiring is asserted against the source.
"""

import asyncio
import re
from pathlib import Path

import pytest

import _sources
import em_pacing

CONTROLLER = Path(__file__).resolve().parents[1]
DEVICE = CONTROLLER.parent / "device"


def test_no_delay_while_under_the_lead():
    assert em_pacing.lead_delay(sent_seconds=2.0, elapsed_seconds=0.0,
                                lead_seconds=4.0) == 0.0


def test_the_delay_is_exactly_the_excess():
    assert em_pacing.lead_delay(10.0, 3.0, 4.0) == 3.0


def test_a_stream_behind_realtime_is_never_told_to_wait():
    """
    A slow producer or a link stall leaves the stream behind realtime.
    Returning a negative here would be handed to asyncio.wait_for, which
    treats a negative timeout as an immediate timeout rather than an error —
    so the bug would not raise, it would just quietly stop pacing.
    """
    assert em_pacing.lead_delay(1.0, 9.0, 4.0) == 0.0
    assert em_pacing.lead_delay(0.0, 0.0, 4.0) == 0.0


def test_a_fast_producer_settles_at_the_lead_and_never_exceeds_it():
    """
    The property that actually matters: however fast audio is produced, the
    queue ahead of the device converges to the lead and stays there.
    """
    lead, period = 4.0, 0.0427
    now, sent, worst = 0.0, 0.0, 0.0
    for _ in range(2000):                     # ~85s of audio
        now += em_pacing.lead_delay(sent, now, lead)
        sent += period
        worst = max(worst, sent - now)
    assert worst <= lead + period + 1e-9, f"queued {worst:.2f}s ahead"
    assert sent - now > lead - period, "should hold the lead, not collapse to realtime"


def test_the_lead_stays_under_the_device_buffer():
    """
    Cross-language guard. VOICE_LEAD_S must stay below the device's own
    channel depth or the fix is void — the point is that the device's
    channel never fills, and a lead at or above it fills it by design.

    Read from the Go source rather than restated, so raising audioChanDepth
    on one side and not the other is caught here instead of on hardware.
    """
    import em_wire
    lead, rate, period = em_wire.VOICE_LEAD_S, em_wire.SPEAKER_RATE, em_wire.SPEAKER_PERIOD

    go = (DEVICE / "internal/bindings/speaker/pcm_speaker.go").read_text()
    depth = int(re.search(r"audioChanDepth\s*=\s*(\d+)", go).group(1))

    device_seconds = depth * period / rate
    assert lead < device_seconds, (
        f"VOICE_LEAD_S={lead}s is not under the device's {device_seconds:.1f}s "
        f"channel ({depth} periods) — the queue would fill it and block the "
        f"read goroutine, which is the bug being fixed"
    )
    # Headroom, not a hairline pass: em_player.LEAD_S keeps ~1.4s for the
    # same reason on the music plane.
    assert device_seconds - lead >= 1.0, "less than 1s of headroom under the device buffer"


# ── The wiring ───────────────────────────────────────────────────────────────

def test_the_first_period_is_never_paced():
    """
    Nothing may delay the start of playback; the lead builds at full speed
    until it is reached. Expressed as the pacer living in the `else` of the
    first-period branch.
    """
    block = _sources.def_source("send_period")
    block = block[:block.index("sent_seconds += framer.seconds")]
    first = block.index("First streamed PCM period")
    assert block.index("self._hold_voice_lead(") > first, \
        "pacing must come after the first-period branch, never before it"


# ── Both ways out, driven ────────────────────────────────────────────────────
#
# Until 2026-12-27 only the streamed path was paced, and the tests here read
# its source. A whole clip (an announcement, a reply fetched complete) sent
# 63 s of audio in 3.9 s and we closed the link on a healthy Echo. So these
# drive each path against a socket that takes everything at once.

LEAD_S = 0.2
CLIP_PERIODS = 24                   # ~1.0 s


class _Socket:
    """Takes every frame at once, and remembers when."""

    def __init__(self):
        self.audio, self.eos, self.order = [], 0, []

    async def send(self, data):
        import em_wire
        if data[0] in (em_wire.SPEAKER_FRAME_TYPE, em_wire.VOICE_OPUS_TYPE):
            self.audio.append(asyncio.get_event_loop().time())
            self.order.append(data[1])
        elif data[0] == em_wire.SPEAKER_EOS_TYPE:
            self.eos += 1
            self.order.append("eos")


@pytest.fixture
def device(monkeypatch):
    import _oww_stub
    _oww_stub.install()
    import em_device
    import em_wire

    async def _no_push(_device):
        pass

    monkeypatch.setattr(em_device, "push_device_state", _no_push)
    monkeypatch.setattr(em_wire, "VOICE_LEAD_S", LEAD_S)
    d = em_device.Device("dev1", "10.0.0.1", [], None)
    d.data_ws = _Socket()
    yield d
    _oww_stub.uninstall()


async def _whole(device):
    import em_wire
    await device.stream_speaker(bytes(CLIP_PERIODS * em_wire.SPEAKER_BYTES))


async def _streamed(device):
    import em_wire

    class _NoEq:
        def process(self, pcm):
            return pcm

        def flush(self):
            return b""

    async def chunks():
        yield bytes(CLIP_PERIODS * em_wire.SPEAKER_BYTES)

    await device.stream_speaker_chunks(chunks(), _NoEq())


@pytest.mark.parametrize("play", [_whole, _streamed])
def test_the_socket_never_holds_more_than_the_lead(device, play):
    import em_wire
    asyncio.run(play(device))
    sent = device.data_ws.audio
    assert len(sent) == CLIP_PERIODS and device.data_ws.eos == 1
    period = em_wire.SPEAKER_PERIOD_SECONDS
    ahead = max((n + 1) * period - (t - sent[0]) for n, t in enumerate(sent))
    assert ahead <= LEAD_S + 2 * period, f"{ahead:.2f}s queued ahead of the device"


@pytest.mark.parametrize("play", [_whole, _streamed])
def test_a_cancel_lands_inside_the_pacing_gap(device, play, monkeypatch):
    """
    A barge-in or mute must not wait out the gap, and the device still gets
    its end of stream: without one its flush swallows the next reply.
    """
    import em_pacing
    monkeypatch.setattr(em_pacing, "lead_delay",
                        lambda sent, elapsed, lead: 30.0 if sent > 0.1 else 0.0)

    async def run():
        task = asyncio.create_task(play(device))
        await asyncio.sleep(0.05)
        device.cancel_event.set()
        await asyncio.wait_for(task, timeout=2)

    asyncio.run(run())
    assert len(device.data_ws.audio) < CLIP_PERIODS, "audio went on after the cancel"
    assert device.data_ws.eos == 1


# ── One voice stream at a time ───────────────────────────────────────────────

async def _marked(device, play, mark):
    """`play`, with every sample byte set to `mark`."""
    import em_wire
    pcm = bytes([mark]) * (CLIP_PERIODS * em_wire.SPEAKER_BYTES)
    if play is _whole:
        await device.stream_speaker(pcm)
        return

    class _NoEq:
        def process(self, chunk):
            return chunk

        def flush(self):
            return b""

    async def chunks():
        yield pcm

    await device.stream_speaker_chunks(chunks(), _NoEq())


@pytest.mark.parametrize("first", [_whole, _streamed])
@pytest.mark.parametrize("second", [_whole, _streamed])
def test_overlapping_clips_go_out_one_after_the_other(device, first, second):
    """
    A second tts.speak, or a reply over an announcement. The Echo has no
    stream id, so periods of two clips on the plane are played shuffled.
    """
    async def run():
        a = asyncio.create_task(_marked(device, first, 1))
        await asyncio.sleep(0.1)
        await asyncio.gather(a, _marked(device, second, 2))

    asyncio.run(run())
    assert device.data_ws.order == (
        [1] * CLIP_PERIODS + ["eos"] + [2] * CLIP_PERIODS + ["eos"])


def test_a_clip_cancelled_while_it_waits_sends_nothing(device):
    """Its end of stream would land inside the clip that is playing."""
    async def run():
        a = asyncio.create_task(_marked(device, _whole, 1))
        await asyncio.sleep(0.05)
        b = asyncio.create_task(_marked(device, _whole, 2))
        await asyncio.sleep(0.05)
        b.cancel()
        await a

    asyncio.run(run())
    assert device.data_ws.order == [1] * CLIP_PERIODS + ["eos"]


# ── The same, as Opus ───────────────────────────────────────────────────────

@pytest.fixture
def opus_device(device):
    import em_opus_reply
    device.capabilities = ["voice_opus", "output_chain"]
    fr = em_opus_reply.framer(device.voice_opus_capable)
    if fr.codec != "opus":
        import os
        assert not os.environ.get("CI"), "CI must have libopus"
        pytest.skip("no libopus")
    return device, fr


@pytest.mark.parametrize("play", [_whole, _streamed])
def test_opus_is_paced_too(opus_device, play):
    """Unpaced it is the fault #1460 fixed, in a twelfth of the data."""
    import em_wire
    device, fr = opus_device
    asyncio.run(play(device))
    sent = device.data_ws.audio
    pcm = CLIP_PERIODS * em_wire.SPEAKER_BYTES + fr.tail
    assert len(sent) == -(-pcm // fr.unit) and device.data_ws.eos == 1
    ahead = max((n + 1) * fr.seconds - (t - sent[0]) for n, t in enumerate(sent))
    assert ahead <= LEAD_S + 2 * fr.seconds, f"{ahead:.2f}s queued ahead of the device"


@pytest.mark.parametrize("play", [_whole, _streamed])
def test_a_cancel_lands_inside_the_opus_gap(opus_device, play, monkeypatch):
    test_a_cancel_lands_inside_the_pacing_gap(opus_device[0], play, monkeypatch)
