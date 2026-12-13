"""
A telephone call on one Echo, carried by a PBX (docs/calls.md).

The controller is no SIP endpoint and does not become one. Asterisk's
chan_websocket already turns a call leg into a WebSocket that carries raw
audio and a few JSON control messages, so a dialplan can dial an Echo like
any other channel, `WebSocket/<connection>/c(slin16)f(json)…`, and
Asterisk's websocket client connects here, on the device-link listener:

    ws[s]://<controller>:<port>/call/<device_id>?dir=in|out

authenticated with HTTP Basic (EM_CALL_USERNAME / EM_CALL_PASSWORD). With
either one empty, which is the default, every call leg is refused.

Wire format (chan_websocket, control messages as JSON):
  PBX → us  TEXT   {"event": "MEDIA_START" | "MEDIA_XOFF" | "MEDIA_XON" | "DTMF_END" | …}
  PBX → us  BINARY slin16 (16 kHz mono S16_LE), one frame per ptime
  us → PBX  BINARY slin16, any size (Asterisk re-frames and paces it)
  us → PBX  TEXT   {"command": "ANSWER" | "HANGUP"}

dir=in   a call TO the Echo. It rings until the action button is tapped
         (ANSWER) or held (HANGUP, a decline). The dialplan dials with `n`
         so Asterisk waits for our ANSWER. DTMF `A` sent to the ringing
         channel counts as a tap, which is how something other than the
         button answers; DTMF is ignored in every other state, so a
         connected far end cannot steer the Echo.
dir=out  a call FROM the Echo, originated on the PBX: Asterisk answers this
         leg itself and plays ringback through it while the far end rings.

For as long as the leg is up the call owns the Echo's audio: it holds the
device's voice_lock (no turn can start), pauses wake handling, takes the
speaker from music, and the action button answers or hangs up instead of
starting a turn. No microphone audio is sent to the PBX before the call is
connected. From then on the Echo streams continuously (`owwOnDevice` off
for the length of the call), which is a third thing that opens the
microphone without a local wake (docs/listening.md). The Echo's own mode is
put back when the websocket closes, on every exit path.

Speaker latency: the firmware holds a new stream until about 1s is queued
unless that stream's EOS is already in. Each period is therefore sent with
its own EOS, after a lead of LEAD_PERIODS, so playback starts at once and a
WiFi drain never re-arms the prime.

Echo: the device's own canceller (speex, 80ms hardware-reference tail) leaves
12-22 dB of echo return loss on a Dot 2, whose speaker distorts, and a
full-duplex call wants 35-40 dB. EchoStage runs WebRTC's AEC3 (linear filter
plus residual echo suppressor) on the device's already-cancelled mic, against
the 16 kHz audio sent to the speaker. AEC3 finds delays of roughly 60-400ms by
itself; the controller-to-speaker-to-mic path is longer than that, so the
reference is first delayed by `delay_ms`, which a GCC-PHAT estimate keeps in
AEC3's window. EM_CALL_ECHO_FILTER=false turns the stage off.
"""

from __future__ import annotations

import asyncio
import base64
import binascii
import hmac
import json
import logging
import os
import re
from urllib.parse import parse_qs, urlsplit

import numpy as np
import websockets

import em_db as db
import em_device_config
import em_esphome as esphome
import em_player
import em_shadow
import em_state
import em_tasks
import em_wire

log = logging.getLogger("echomuse.call")

USERNAME = os.environ.get("EM_CALL_USERNAME", "")
PASSWORD = os.environ.get("EM_CALL_PASSWORD", "")


def _on(value: str) -> bool:
    """An on-by-default switch: em_start writes a false add-on option as "0",
    and a container user's .env may say it in words."""
    return value.strip().lower() not in {"0", "false", "no", "off"}


ECHO_FILTER = _on(os.environ.get("EM_CALL_ECHO_FILTER", "1"))

PATH_PREFIX = "/call/"
ANSWER_DIGIT = "A"                   # DTMF that answers a ringing Echo
LEAD_PERIODS = 3                     # ~128ms of jitter lead before playback starts
MIC_QUEUE_MAX = 25                   # 2s of 80ms frames
HANGUP_GRACE_S = 3.0                 # close the leg ourselves if the PBX does not
DEVICE_CHECK_S = 1.0                 # how often a call checks its Echo is still there
MEDIA_FORMAT = "slin16"              # the one format this end speaks
MAX_FRAME_BYTES = 32000              # 1s of it; chan_websocket sends one ptime (640)
RESTORE_RETRY_S = 2.0                # the Echo's own mode not confirmed by then: push it again
TAIL_QUIET_S = 0.25                  # no late call frame for this long: the data plane is clear
SPEAKER_WAIT_S = 5.0                 # how long a new call lets what is playing finish

# EchoStage: AEC3 cancels a residual delay of about 60-400ms; aim the
# pre-alignment at TARGET and move it only when a measurement leaves WINDOW.
ECHO_INITIAL_DELAY_MS = 300
ECHO_TARGET_MS = 150
ECHO_WINDOW_MS = (80, 350)
ECHO_HISTORY_S = 6                   # analysis window for the delay estimate
ECHO_CHECK_S = 4                     # how often to re-estimate
ECHO_BACKLOG_S = 1.0                 # far-end audio with no microphone frame: the mic is away
ECHO_FAR_MIN_RMS = 200.0             # skip estimates while the far end is silent
ECHO_PEAK_RATIO = 8.0                # GCC-PHAT peak over the median to trust it
# The echo path (controller → Echo speaker → mic → controller) measures
# 300-350ms on a Dot 2. A correlation peak implying a path outside PATH_MS is
# something else (the far-end talker heard directly, or a loop through a phone
# in the same room) and is ignored.
ECHO_PATH_MS = (150, 700)
ECHO_BAND_HZ = (200, 3400)           # narrowband far ends (G.711) have nothing above

SETUP, DIALING, RINGING, CONNECTED, ENDED = (
    "setup", "dialing", "ringing", "connected", "ended")

_DEVICE_ID = re.compile(r"^[A-Za-z0-9_-]{1,64}$")

# The ttlSec dead-man ends each one on the Echo if this controller stops
# renewing it, so a call that died here cannot leave the ring lit.
LED_RINGING = {"pattern": "pulse", "colors": [[0, 200, 60]], "periodMs": 700, "ttlSec": 40}
LED_CONNECTED = {"pattern": "solid", "colors": [[0, 120, 40]], "ttlSec": 120}
LED_OFF = {"pattern": "off"}
LED_RENEW_S = 60

# The call in progress per Echo. An Echo that reconnects is a new Device, and
# the old one's call ends within DEVICE_CHECK_S; until then the id stays
# busy, so `active` answers for the Device the call was set up on only.
_calls: dict[str, "CallSession"] = {}


def enabled() -> bool:
    return bool(USERNAME and PASSWORD)


def active(device) -> "CallSession | None":
    """The call that owns this Device's microphone and button, if any."""
    call = _calls.get(device.device_id)
    return call if call is not None and call.device is device else None


async def wait_over(device) -> None:
    """Return once no call owns this Device (the wake listener waits here)."""
    while active(device) is not None:
        await asyncio.sleep(0.25)


# ─── pure helpers ────────────────────────────────────────────────────────────

def parse_path(path: str) -> tuple[str, str] | None:
    """`/call/<device_id>[?dir=in|out]` → (device_id, direction), else None."""
    parts = urlsplit(path)
    if not parts.path.startswith(PATH_PREFIX):
        return None
    device_id = parts.path[len(PATH_PREFIX):]
    if not _DEVICE_ID.match(device_id):
        return None
    direction = parse_qs(parts.query).get("dir", ["in"])[0]
    if direction not in ("in", "out"):
        return None
    return device_id, direction


def basic_auth_ok(header: str | None, user: str, password: str) -> bool:
    """RFC 7617 credentials against ours. Unset credentials match nobody."""
    if not user or not password or not header:
        return False
    scheme, _, value = header.partition(" ")
    if scheme.lower() != "basic":
        return False
    try:
        decoded = base64.b64decode(value.strip(), validate=True).decode("utf-8")
    except (binascii.Error, UnicodeDecodeError, ValueError):
        return False
    got_user, sep, got_pw = decoded.partition(":")
    if not sep:
        return False
    # Both compared, in constant time, whichever is wrong.
    return (hmac.compare_digest(got_user.encode(), user.encode())
            & hmac.compare_digest(got_pw.encode(), password.encode()))


def button_action(state: str, held_ms: int, hold_ms: int) -> str | None:
    """What the action button means to a call in `state`; None = not ours."""
    if state == RINGING:
        return "decline" if held_ms >= hold_ms else "answer"
    if state in (CONNECTED, DIALING, SETUP):
        return "hangup"
    return None


class Upsampler3:
    """Stateful 16 kHz → 48 kHz S16_LE upsampler (zero-stuff, then FIR)."""

    def __init__(self, taps: int = 63):
        from scipy.signal import firwin, lfilter   # heavy import: keep lazy
        self._lfilter = lfilter
        self._h = firwin(taps, 7600, fs=em_wire.SPEAKER_RATE) * 3.0
        self._zi = np.zeros(taps - 1)

    def process(self, pcm: bytes) -> bytes:
        x = np.frombuffer(pcm, dtype="<i2").astype(np.float64)
        up = np.zeros(len(x) * 3)
        up[::3] = x
        y, self._zi = self._lfilter(self._h, 1.0, up, zi=self._zi)
        return np.clip(np.rint(y), -32768, 32767).astype("<i2").tobytes()


class PeriodPacker:
    """Cuts a byte stream into whole speaker periods, keeping the remainder."""

    def __init__(self, size: int = em_wire.SPEAKER_BYTES):
        self.size = size
        self._buf = bytearray()

    @property
    def pending(self) -> int:
        return len(self._buf)

    def feed(self, data: bytes) -> list[bytes]:
        self._buf.extend(data)
        out = []
        while len(self._buf) >= self.size:
            out.append(bytes(self._buf[:self.size]))
            del self._buf[:self.size]
        return out


def ring_pcm() -> bytes:
    """One ring cadence at 48 kHz: 0.4s on, 0.2s off, 0.4s on, 1.4s off."""
    sr = em_wire.SPEAKER_RATE

    def tone(sec):
        t = np.arange(int(sr * sec)) / sr
        env = np.minimum(1.0, np.minimum(t, sec - t) / 0.01)   # 10ms ramps
        return (np.sin(2 * np.pi * 440 * t) + np.sin(2 * np.pi * 480 * t)) * 5000 * env

    sig = np.concatenate([tone(0.4), np.zeros(int(sr * 0.2)), tone(0.4),
                          np.zeros(int(sr * 1.4))])
    pad = (-len(sig)) % em_wire.SPEAKER_PERIOD
    sig = np.concatenate([sig, np.zeros(pad)])
    return np.clip(sig, -32768, 32767).astype("<i2").tobytes()


# ─── second-stage echo cancellation ─────────────────────────────────────────

def estimate_lag(near, far, sr: int, min_s: float = -0.5, max_s: float = 1.0):
    """GCC-PHAT delay of `near` behind `far`, in samples, or None if no clear peak.

    Negative means near leads far: the reference is delayed too much."""
    n = min(len(near), len(far))
    if n < sr:
        return None
    size = 1 << int(np.ceil(np.log2(2 * n)))
    cross = np.fft.rfft(near[:n], size) * np.conj(np.fft.rfft(far[:n], size))
    phat = cross / (np.abs(cross) + 1e-9)
    freqs = np.fft.rfftfreq(size, 1 / sr)
    phat[(freqs < ECHO_BAND_HZ[0]) | (freqs > ECHO_BAND_HZ[1])] = 0   # speech band only
    cc = np.fft.irfft(phat, size)
    lo, hi = int(min_s * sr), int(max_s * sr)
    lags = np.arange(lo, hi)
    window = np.abs(cc[lags % size])
    best = int(np.argmax(window))
    if window[best] < ECHO_PEAK_RATIO * (np.median(window) + 1e-12):
        return None
    return int(lags[best])


class EchoStage:
    """Second-stage echo canceller for the call's mic path (see module doc).

    Timeline: every mic chunk pulls the same number of reference samples from
    a FIFO the downlink feeds, so the reference runs on the device's mic
    clock; `delay_ms` of silence at the FIFO head is the pre-alignment.
    Microphone audio ahead of the first reference leaves that silence alone,
    and a microphone that stops (a muted Echo) does not let the FIFO grow:
    either would move the alignment away from `delay_ms`."""

    def __init__(self, aec, sr: int = 16000, delay_ms: int = 0):
        self.aec = aec
        self.sr = sr
        self.delay_ms = 0
        self._far = bytearray()
        self._far_seen = False
        self._unheard = 0                # far-end bytes since the last microphone frame
        self._hist_near: list = []
        self._hist_far: list = []
        self._hist_len = 0
        self._since_check = 0
        self.realigns = 0
        self.shift(delay_ms)

    def push_far(self, pcm: bytes) -> None:
        self._far_seen = True
        self._far.extend(pcm)
        self._unheard += len(pcm)
        backlog = int(ECHO_BACKLOG_S * self.sr) * 2
        keep = int(self.delay_ms * self.sr / 1000) * 2
        if self._unheard > backlog or len(self._far) > keep + backlog:
            # No microphone audio for that long (a muted Echo), so nothing
            # takes the reference out; or microphone frames went missing on
            # the way and it has fallen that far behind. Keep the newest
            # `delay_ms`, which is what the next microphone frame is the echo
            # of, and not an hour of what the far end said.
            del self._far[:max(0, len(self._far) - keep)]

    def shift(self, delta_ms: int) -> None:
        """Delay the reference by delta_ms more (negative: less)."""
        delta_ms = max(delta_ms, -self.delay_ms)
        nbytes = int(abs(delta_ms) * self.sr / 1000) * 2
        if delta_ms > 0:
            self._far[:0] = bytes(nbytes)
        else:
            del self._far[:nbytes]
        self.delay_ms += delta_ms
        self._hist_near, self._hist_far, self._hist_len = [], [], 0

    def process(self, pcm: bytes) -> bytes:
        near = np.frombuffer(pcm, dtype="<i2")
        self._unheard = 0
        need = len(pcm) if self._far_seen else 0     # nothing played yet: keep the pre-delay
        chunk = bytes(self._far[:need])
        del self._far[:need]
        need = len(pcm)
        far = np.frombuffer(chunk + bytes(need - len(chunk)), dtype="<i2")
        self._hist_near.append(near)
        self._hist_far.append(far)
        self._hist_len += len(near)
        self._since_check += len(near)
        while self._hist_len - len(self._hist_near[0]) >= ECHO_HISTORY_S * self.sr:
            self._hist_len -= len(self._hist_near.pop(0))
            self._hist_far.pop(0)
        out = self.aec.process(near, far)
        return np.asarray(out, dtype="<i2").tobytes()

    def due(self) -> bool:
        """Time for a delay check: enough history, and the far end talked."""
        if self._since_check < ECHO_CHECK_S * self.sr or self._hist_len < ECHO_HISTORY_S * self.sr // 2:
            return False
        self._since_check = 0
        far = np.concatenate(self._hist_far).astype(np.float64)
        return float(np.sqrt(np.mean(far ** 2))) > ECHO_FAR_MIN_RMS

    def snapshot(self):
        return (np.concatenate(self._hist_near).astype(np.float64),
                np.concatenate(self._hist_far).astype(np.float64))

    def realign(self, lag) -> bool:
        """Apply a measured residual lag (samples); True if the delay moved."""
        if lag is None:
            return False
        lag_ms = lag * 1000 // self.sr
        if ECHO_WINDOW_MS[0] <= lag_ms <= ECHO_WINDOW_MS[1]:
            return False
        path_ms = self.delay_ms + lag_ms
        if not ECHO_PATH_MS[0] <= path_ms <= ECHO_PATH_MS[1]:
            log.info(f"call echo: ignoring a {path_ms}ms path (not the echo)")
            return False
        self.shift(lag_ms - ECHO_TARGET_MS)
        self.realigns += 1
        return True


def make_echo_stage(sr: int = 16000):
    """An EchoStage, or None if switched off or AEC3 is not installed."""
    if not ECHO_FILTER:
        return None
    try:
        from pywebrtc_audio import EchoCanceller
    except ImportError:
        log.warning("call echo filter unavailable: pywebrtc-audio is not installed")
        return None
    return EchoStage(EchoCanceller(sample_rate=sr), sr=sr, delay_ms=ECHO_INITIAL_DELAY_MS)


# ─── what a call borrows from the rest of the controller ────────────────────

async def _restore(device) -> None:
    """Put the Echo's own configuration back: the call set owwOnDevice off."""
    effective = await asyncio.get_running_loop().run_in_executor(
        None, db.get_effective_device_config, device.device_id)
    await em_device_config.apply_live_config(device.device_id, device, effective)
    if em_shadow.normalise_mode(device.oww_on_device) == em_shadow.MODE_OFF and not device.muted:
        await device.mic_start()


class Hooks:
    """The speaker and the configuration, as the call takes and returns them."""
    interrupt = staticmethod(em_player.interrupt)
    resume = staticmethod(em_player.resume_interrupted)
    restore = staticmethod(_restore)


# ─── the call ────────────────────────────────────────────────────────────────

class CallSession:
    def __init__(self, device, ws, direction: str, hooks=None,
                 lead_periods: int = LEAD_PERIODS,
                 hold_ms: int = esphome.BUTTON_HOLD_MS,
                 is_current=lambda: True):
        self.device = device
        # False once the Echo's control connection is gone (it disconnected, or
        # a new connection replaced this Device): the call cannot go on.
        self.is_current = is_current
        self.ws = ws
        self.direction = direction
        self.hooks = hooks if hooks is not None else Hooks
        self.hold_ms = hold_ms
        self.lead_periods = max(0, lead_periods)
        self.state = SETUP
        self._mic_q: asyncio.Queue = asyncio.Queue(maxsize=MIC_QUEUE_MAX)
        self._xoff = False
        self._tasks: list[asyncio.Task] = []
        self._ring_task: asyncio.Task | None = None
        self._upsampler: Upsampler3 | None = None
        self._packer = PeriodPacker()
        self._held: list[bytes] = []
        self._playing = False
        self._hangup_sent = False
        self._answered = False
        self._owns_speaker = False
        self._claimed_speaker = False
        self._streams_when_private = False
        self._opened_mic = False
        self._stream_seen = False        # `stream` reported since the microphone was last opened
        self._pings = 0
        self._ponged = False
        self._last_frame = 0.0
        self._bad_audio_logged = False
        # _connect and _cleanup, one at a time: the button answers from
        # another task, and the microphone must be given back last.
        self._op = asyncio.Lock()
        self._echo: EchoStage | None = None
        self._echo_busy = False

    def feed_mic(self, pcm: bytes) -> None:
        """One 80ms mic frame, from the data plane. Dropped unless connected."""
        self._last_frame = asyncio.get_running_loop().time()
        if self.state != CONNECTED:
            return
        if self._echo is not None:
            # Every frame that arrives, before flow control or a full queue
            # drops any: each frame the stage did not see would leave its
            # reference one frame further behind the microphone.
            pcm = self._cancel_echo(pcm)
        if self._xoff:
            return
        try:
            self._mic_q.put_nowait(pcm)
        except asyncio.QueueFull:
            # Drop the oldest, as the wake stream does: the tail stays live.
            try:
                self._mic_q.get_nowait()
                self._mic_q.put_nowait(pcm)
            except (asyncio.QueueEmpty, asyncio.QueueFull):
                pass

    def on_listen_report(self) -> None:
        """The Echo reported its listening state (em_control_handlers.on_listen_state).

        Anything that pushes the stored configuration in mid-call (saving it
        in the dashboard does) puts a private Echo back to its own mode, and
        the far end hears nothing more. The call opens the stream again, once
        for each time the Echo had been streaming, so an Echo that will not
        stream is not pushed for ever; and not while it is muted."""
        dev = self.device
        if dev.listen_reported == "stream":
            self._stream_seen = True
        elif self.state == CONNECTED and self._stream_seen and not dev.muted:
            self._stream_seen = False
            log.info(f"[{dev.device_id}] call: the Echo stopped streaming in mid-call "
                     f"— opening its microphone again")
            self._tasks.append(asyncio.create_task(self._open_mic()))

    def on_pong(self, ping_id) -> None:
        """The Echo answered a ping on /control (em_control_handlers.on_pong)."""
        if isinstance(ping_id, str) and ping_id.startswith(f"call-{id(self)}-"):
            self._ponged = True

    async def _ping_answered(self, timeout: float) -> bool:
        """Ping the Echo on /control and wait for its answer.

        The Echo reads /control one message at a time, and reports a change of
        listening state while it applies a configuration push, before it reads
        on (device: control.go, syncListenState). The controller handles what
        the Echo sends in order as well. So when the answer to a ping is
        handled, the Echo has applied every push sent before that ping and
        every report those pushes caused has been handled: listen_reported is
        then no older than the push. Any ping of this call's will do, since
        each is sent after a push of the Echo's own mode."""
        self._pings += 1
        await self.device.send_control(
            {"type": "ping", "id": f"call-{id(self)}-{self._pings}"})
        deadline = asyncio.get_running_loop().time() + timeout
        while (not self._ponged and self.is_current()
               and asyncio.get_running_loop().time() < deadline):
            await asyncio.sleep(0.02)
        return self._ponged

    async def on_button(self, held_ms: int) -> bool:
        """The action button, while this call exists. True if it was consumed."""
        if self.state == ENDED:
            return True          # the call is handing the Echo back: no turn yet
        action = button_action(self.state, held_ms, self.hold_ms)
        if action is None:
            return False
        log.info(f"[{self.device.device_id}] call button ({held_ms}ms) in {self.state} → {action}")
        if action == "answer":
            await self._answer()
        else:
            await self._hangup()
        return True

    async def run(self) -> None:
        dev = self.device
        # oww_paused: a button turn or a question from Home Assistant is being
        # set up. Both set it before they hold voice_lock. private_turn_task:
        # a wake from a privately listening Echo holds neither while it is
        # arbitrated, and would carry on behind the call.
        turn = dev.private_turn_task
        if (dev.device_id in _calls or dev.voice_lock.locked() or dev.oww_paused.is_set()
                or (turn is not None and not turn.done())):
            log.info(f"[{dev.device_id}] call refused — the Echo is busy")
            self.state = ENDED
            await self._close()
            return
        await dev.voice_lock.acquire()
        _calls[dev.device_id] = self
        dev.oww_paused.set()
        dev.oww_paused_since = asyncio.get_running_loop().time()
        # Streaming may be how this Echo listens; then `stream` after the call
        # is its own mode and nothing to wait out (_give_mic_back).
        # An Echo that streams although its mode is the private one (firmware
        # or a controller without listening sessions) has no other state to
        # confirm at the end. One that streams because that is its mode can be
        # set to private in mid-call, so it is judged by the mode restored.
        self._streams_when_private = (
            dev.listen_reported == "stream"
            and em_shadow.normalise_mode(dev.oww_on_device) == em_shadow.MODE_ON)
        log.info(f"[{dev.device_id}] call leg up (dir={self.direction})")
        try:
            await self.hooks.interrupt(dev.device_id)
            self._owns_speaker = True
            await self._claim_speaker()
            self._upsampler = await asyncio.to_thread(Upsampler3)
            self.state = DIALING if self.direction == "out" else SETUP
            self._tasks.append(asyncio.create_task(self._mic_sender()))
            self._tasks.append(asyncio.create_task(self._watch_device()))
            async for msg in self.ws:
                if isinstance(msg, (bytes, bytearray)):
                    if self.state == CONNECTED and self._audio_ok(msg):
                        await self._downlink(bytes(msg))
                else:
                    await self._on_text(msg)
        except websockets.ConnectionClosed:
            pass
        except Exception:
            log.exception(f"[{dev.device_id}] call leg failed")
        finally:
            # Its own task, shielded: a leg cancelled here (the listener
            # closing) still hands the microphone, speaker and lock back.
            await asyncio.shield(em_tasks.spawn(self._cleanup()))

    # ── internals ──

    async def _claim_speaker(self) -> None:
        """Count the call as a speaker owner (Device.speaker_busy), so a timer
        that is ringing waits between bursts as it does for a reply. A burst
        or an announcement already playing is let finish first, for a while."""
        dev = self.device
        loop = asyncio.get_running_loop()
        deadline = loop.time() + SPEAKER_WAIT_S
        while dev.speaker_busy and loop.time() < deadline:
            await asyncio.sleep(0.05)
        dev.speaker_busy += 1
        self._claimed_speaker = True

    def _audio_ok(self, msg) -> bool:
        """Whole samples, and no more than a second of them: the upsampler
        runs on the event loop, and the listener accepts messages of 10 MiB."""
        if len(msg) % 2 == 0 and len(msg) <= MAX_FRAME_BYTES:
            return True
        if not self._bad_audio_logged:
            self._bad_audio_logged = True
            log.warning(f"[{self.device.device_id}] call: dropping audio of {len(msg)} bytes "
                        f"(not whole {MEDIA_FORMAT} samples, or over {MAX_FRAME_BYTES})")
        return False

    async def _on_text(self, raw: str) -> None:
        dev_id = self.device.device_id
        try:
            msg = json.loads(raw)
        except ValueError:
            log.warning(f"[{dev_id}] call: non-JSON control message {raw[:80]!r}")
            return
        if not isinstance(msg, dict):
            return
        event = msg.get("event") or msg.get("type")
        if event == "MEDIA_START":
            log.info(f"[{dev_id}] call media: format={msg.get('format')} "
                     f"frame={msg.get('optimal_frame_size')} ptime={msg.get('ptime')}")
            if msg.get("format") not in (None, MEDIA_FORMAT):
                # Before anything rings or opens: its audio would play as noise.
                log.warning(f"[{dev_id}] call refused: this end speaks {MEDIA_FORMAT} only "
                            f"(dial with c({MEDIA_FORMAT}))")
                await self._hangup()
            elif self.direction == "out":
                await self._connect()
            elif self.state == SETUP:
                self.state = RINGING
                await self._led(LED_RINGING)
                self._ring_task = asyncio.create_task(self._ring())
        elif event == "DTMF_END":
            if self.state == RINGING and msg.get("digit") == ANSWER_DIGIT:
                log.info(f"[{dev_id}] call answered remotely (DTMF)")
                await self._answer()
        elif event == "MEDIA_XOFF":
            self._xoff = True
            while not self._mic_q.empty():       # what is queued would overrun it too
                self._mic_q.get_nowait()
        elif event == "MEDIA_XON":
            self._xoff = False
        elif event == "ERROR":
            log.warning(f"[{dev_id}] call: PBX error {msg}")
        else:
            log.debug(f"[{dev_id}] call event {msg}")

    async def _answer(self) -> None:
        if self._answered:       # a tap and a remote answer can cross
            return
        self._answered = True
        await self._command("ANSWER")
        await self._connect()

    async def _connect(self) -> None:
        # Under _op, and never from ENDED: a tap whose ANSWER was still being
        # written when the PBX hung up resumes after the call has given the
        # Echo back, and must not open its microphone again.
        async with self._op:
            if self.state in (CONNECTED, ENDED):
                return
            self.state = CONNECTED
            dev = self.device
            ring, self._ring_task = self._ring_task, None
            if ring is not None:
                ring.cancel()
                await asyncio.gather(ring, return_exceptions=True)
                await dev.send_control({"type": "speaker_flush"})
            self._echo = await asyncio.to_thread(make_echo_stage)
            if self.state == ENDED:      # the leg closed meanwhile
                return
            await self._open_mic()
            await self._led(LED_CONNECTED)
            self._tasks.append(asyncio.create_task(self._led_keepalive()))
            log.info(f"[{dev.device_id}] call connected"
                     f"{' — the Echo is muted, so the far end hears nothing' if dev.muted else ''}")

    async def _open_mic(self) -> None:
        # Continuous and ungated, for the length of the call; _restore undoes
        # it. Sent directly: Device.mic_start is the WAKE stream's gate and
        # would skip an Echo whose wake word is off. A muted Echo rejects
        # this itself, and the far end then hears nothing, which is what mute
        # means.
        self._opened_mic, self._stream_seen = True, False
        await self.device.push_config(owwOnDevice=em_shadow.MODE_OFF)
        await self.device.send_control({"type": "mic_start"})

    async def _downlink(self, pcm16: bytes) -> None:
        if self._echo is not None:
            self._echo.push_far(pcm16)
        periods = self._packer.feed(self._upsampler.process(pcm16))
        if not self._playing:
            self._held.extend(periods)
            if len(self._held) < max(1, self.lead_periods):
                return
            periods, self._held, self._playing = self._held, [], True
        for p in periods:
            await self.device.send_data(bytes([em_wire.SPEAKER_FRAME_TYPE]) + p)
            await self.device.send_data(bytes([em_wire.SPEAKER_EOS_TYPE]))

    async def _mic_sender(self) -> None:
        while True:
            pcm = await self._mic_q.get()
            try:
                await self.ws.send(pcm)
            except Exception:
                return

    def _cancel_echo(self, pcm: bytes) -> bytes:
        echo = self._echo
        try:
            out = echo.process(pcm)
        except Exception:
            log.exception(f"[{self.device.device_id}] call echo filter failed — off for this call")
            self._echo = None
            return pcm
        if not self._echo_busy and echo.due():
            self._echo_busy = True
            self._tasks = [t for t in self._tasks if not t.done()]
            self._tasks.append(asyncio.create_task(self._realign(echo, *echo.snapshot())))
        return out

    async def _realign(self, echo: EchoStage, near, far) -> None:
        try:
            lag = await asyncio.to_thread(estimate_lag, near, far, echo.sr)
            if echo is self._echo and echo.realign(lag):
                log.info(f"[{self.device.device_id}] call echo: measured {lag * 1000 // echo.sr}ms "
                         f"→ reference delay {echo.delay_ms}ms")
        finally:
            self._echo_busy = False

    async def _ring(self) -> None:
        pcm = ring_pcm()
        while self.state == RINGING:
            try:
                for i in range(0, len(pcm), em_wire.SPEAKER_BYTES):
                    await self.device.send_data(
                        bytes([em_wire.SPEAKER_FRAME_TYPE]) + pcm[i:i + em_wire.SPEAKER_BYTES])
            finally:
                # On every exit, as Device.stream_speaker does: the
                # speaker_flush that follows a cancelled ring makes the Echo
                # discard speaker audio until the EOS of the stream it cut,
                # and without one the next reply would be discarded.
                try:
                    await asyncio.shield(self.device.send_data(bytes([em_wire.SPEAKER_EOS_TYPE])))
                except Exception:
                    pass             # the link is gone; a reconnect resets the Echo
            await asyncio.sleep(len(pcm) / (em_wire.SPEAKER_RATE * 2))

    async def _led_keepalive(self) -> None:
        while self.state == CONNECTED:
            await asyncio.sleep(LED_RENEW_S)
            await self._led(LED_CONNECTED)

    async def _led(self, anim: dict) -> None:
        if self.device.led_anim_capable:
            await self.device.send_led_anim(anim)

    async def _command(self, name: str) -> None:
        try:
            await self.ws.send(json.dumps({"command": name}))
        except Exception as e:
            log.warning(f"[{self.device.device_id}] call: {name} not sent: {e}")

    async def _watch_device(self) -> None:
        """End the call when the Echo drops off. Without this a call to an Echo
        that froze stayed up on the PBX until the far end hung up."""
        dev = self.device
        while self.state != ENDED:
            await asyncio.sleep(DEVICE_CHECK_S)
            if not self.is_current():
                log.warning(f"[{dev.device_id}] call: Echo disconnected — hanging up")
                self._hangup_sent = True
                try:
                    await self._command("HANGUP")
                finally:
                    await self._close()
                return

    async def _hangup(self) -> None:
        if self._hangup_sent or self.state == ENDED:
            return
        self._hangup_sent = True
        await self._command("HANGUP")

        async def fallback():
            await asyncio.sleep(HANGUP_GRACE_S)
            await self._close()
        self._tasks.append(asyncio.create_task(fallback()))

    async def _close(self) -> None:
        try:
            await self.ws.close()
        except Exception:
            pass

    async def _give_mic_back(self) -> None:
        """Put the Echo's own mode back, and keep the call's audio the call's
        until the Echo has confirmed it.

        The call stays registered throughout, so frames still arriving are
        dropped as the call's and reach no scorer or wake clip
        (em_planes.handle_data). The confirmation is the Echo's: its answer to
        a ping sent after the push (_ping_answered), and a listening state that is
        not `stream` once that answer is in. Never the push itself
        (Device.send_control logs a failed send and returns), and never the
        state on record when the call ended, which can be older than the
        call's own stream however long it stands. Until then the mode is
        pushed again every RESTORE_RETRY_S, doubling to a minute, and the
        Echo is not let go; one that has stopped answering is dropped by the
        link's own keepalive, and reconnects with its stored configuration.

        Only for an Echo whose own mode, as restored, is private. One whose
        stored mode is a streaming one by now is in its own mode with the
        push, as is one that streamed in the private mode before the call,
        and one that reports nothing cannot confirm."""
        dev = self.device
        loop = asyncio.get_running_loop()
        wait = RESTORE_RETRY_S
        while True:
            try:
                await self.hooks.restore(dev)
            except Exception:
                # Nothing falls back to streaming (docs/listening.md): if the
                # stored mode cannot be put back, the call's stream is stopped.
                log.exception(f"[{dev.device_id}] call: the Echo's own mode was not put back "
                              f"— stopping the microphone stream")
                await dev.send_control({"type": "mic_stop"})
            if (not self._opened_mic or self._streams_when_private or dev.listen_reported is None
                    or em_shadow.normalise_mode(dev.oww_on_device) != em_shadow.MODE_ON):
                return
            answered = await self._ping_answered(wait)
            # A report that comes after the answer is newer still.
            deadline = loop.time() + wait
            while (answered and dev.listen_reported == "stream" and self.is_current()
                   and loop.time() < deadline):
                await asyncio.sleep(0.02)
            if not self.is_current():
                return               # it reconnects as a new Device, with its configuration
            if answered and dev.listen_reported != "stream":
                break
            log.warning(f"[{dev.device_id}] call: the Echo "
                        f"{'still reports streaming' if answered else 'has not answered'} "
                        f"{wait:.0f}s after its own mode was pushed — pushing it again")
            wait = min(wait * 2, 60.0)
        # It has stopped. What it sent before that can still be on its way on
        # /data, a different socket from the report: a ping there comes back
        # behind every frame written before it, and then the frames already
        # received are given TAIL_QUIET_S to pass through handle_data.
        try:
            if dev.data_ws is not None:
                pong = await dev.data_ws.ping()
                while not pong.done() and self.is_current():
                    await asyncio.sleep(0.02)
        except Exception:
            pass                     # the data plane closed: nothing more arrives on it
        while self.is_current() and loop.time() - self._last_frame < TAIL_QUIET_S:
            await asyncio.sleep(0.02)

    async def _cleanup(self) -> None:
        dev = self.device
        was, self.state = self.state, ENDED
        try:
            async with self._op:         # after a _connect in flight: the restore is last
                tasks = self._tasks + ([self._ring_task] if self._ring_task else [])
                self._tasks, self._ring_task = [], None
                for t in tasks:
                    t.cancel()
                await asyncio.gather(*tasks, return_exceptions=True)
                # Each step on its own: a failed one must not keep the Echo's
                # microphone, speaker or lock from being given back.
                steps = [
                    ("speaker_flush", lambda: dev.send_control({"type": "speaker_flush"})),
                    ("led", lambda: self._led(LED_OFF)),
                    ("microphone", self._give_mic_back),
                ]
                if self._owns_speaker:
                    # Counted (em_player): released only if it was taken.
                    steps.append(("resume", lambda: self.hooks.resume(dev.device_id)))
                for name, step in steps:
                    try:
                        await step()
                    except Exception:
                        log.exception(f"[{dev.device_id}] call cleanup step {name} failed")
        finally:
            # Nothing awaited from here, so nothing can skip it.
            if _calls.get(dev.device_id) is self:
                del _calls[dev.device_id]
            dev.oww_paused.clear()
            dev.oww_paused_since = None
            if self._claimed_speaker:
                dev.speaker_busy -= 1
            if dev.voice_lock.locked():
                dev.voice_lock.release()
            echo = ("off" if self._echo is None
                    else f"delay {self._echo.delay_ms}ms, {self._echo.realigns} realign(s)")
            log.info(f"[{dev.device_id}] call ended (was {was}; echo filter {echo})")


# ─── the route ───────────────────────────────────────────────────────────────

async def handle(ws, path: str) -> None:
    """Route target for /call/<device_id>, on either device-link port."""
    remote = getattr(ws, "remote_address", None)
    headers = getattr(getattr(ws, "request", None), "headers", None) or {}
    if not enabled():
        log.warning(f"[call] refused from {remote}: call credentials are not set")
        await ws.close()
        return
    parsed = parse_path(path)
    if parsed is None or not basic_auth_ok(headers.get("Authorization"), USERNAME, PASSWORD):
        log.warning(f"[call] refused from {remote}: bad path or credentials")
        await ws.close()
        return
    device_id, direction = parsed
    device = em_state.devices.get(device_id)
    if device is None:
        log.warning(f"[call] refused: {device_id} is not connected")
        await ws.close()
        return
    if not device.mic_capable:
        log.warning(f"[{device_id}] call refused: no microphone it can read")
        await ws.close()
        return
    await CallSession(device, ws, direction,
                      is_current=lambda: em_state.devices.get(device_id) is device).run()
