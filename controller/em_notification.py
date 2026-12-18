"""Low-priority, renewable device-side notification lights."""
import asyncio
from functools import lru_cache
import json
import logging
import math
from pathlib import Path

LOG = logging.getLogger("echomuse.notifications.ring")
CRITICAL = "Critical red flash"
PRESETS = {
    "Yellow slow pulse": ("pulse", [[145, 75, 0]], 4000),
    "Yellow steady": ("solid", [[145, 75, 0]], 0),
    "Green pulse": ("pulse", [[0, 130, 5]], 1800),
    "Green spin": ("spin", [[0, 160, 10], [0, 55, 3]], 100),
    "Orange spin": ("spin", [[170, 45, 0], [60, 15, 0]], 100),
    "Cyan on blue": ("solid", [[0, 125, 160]] * 2 + [[0, 0, 90]] * 10, 0),
    "Blue with spinning cyan": ("rotate", [[0, 120, 160]] * 2 + [[0, 0, 90]] * 10, 110),
    "Purple pulse": ("pulse", [[95, 0, 135]], 2500),
    "White spin": ("spin", [[100]*3, [35]*3], 110),
    CRITICAL: ("flash", [[180, 0, 0]], 1000),
}


# Frequencies in Hz. The browser previews the same short note envelopes.
CHIMES = {
    "Silent": [],
    "Silver bells": [784, 1047],
    "Soft bell": [659],
    "Rising third": [523, 659],
    "Upward steps": [523, 659, 784],
    "Double knock": [440, 440],
    "Water drop": [988, 740],
    "Ripple": [784, 988, 784],
    "Twilight": [659, 523, 392],
    "Bright bells": [1047, 1319],
    "Low double": [330, 330],
}
DEFAULT_CHIMES = dict(zip(PRESETS, list(CHIMES)[1:], strict=True))


CHIMES["Gentle pulse"] = [1175]


# Independently synthesized approximations of the three AVS notification cues.
# Each voice has a start time, amplitude breakpoints (seconds, relative gain)
# and overlapping partials (frequency, relative amplitude).
CLASSIC = {
    "Echo 01 · Classic": (1.44, [
        (.099, [(0,0),(.018,1),(.19,1),(.24,.72),(.28,.81),(.36,.36),(.46,.1),(.67,0)],
         [(196,.235),(87.3,.031)]),
        (.100, [(0,0),(.01,1),(.034,.61),(.069,.045),(.145,.32),(.186,.22),(.23,0)],
         [(349.23,.33)]),
        (.102, [(0,0),(.009,1),(.03,.63),(.065,.05),(.12,.16),(.18,.34),(.24,.02),(.48,0)],
         [(784,.64),(787,.035)]),
        (.327, [(0,0),(.01,1),(.047,.56),(.11,.31),(.23,.14),(.36,.02),(.80,0)],
         [(1046.5,.68),(1059,.07),(1034,.06)]),
        (.33, [(0,0),(.027,.78),(.065,1),(.14,.93),(.23,.51),(.33,.14),(.48,.04),(.91,0)],
         [(130.81,.133),(261.63,.156)]),
        (.345, [(0,0),(.04,1),(.11,1),(.21,.29),(.32,.06),(.41,.18),(.53,.02),(.84,0)],
         [(523.25,.205)]),
    ]),
    "Echo 02 · Rising": (2.328, [
        (.15, [(0,0),(.11,.4),(.20,1),(.31,.51),(.48,0)],
         [(1568,.155),(196,.06),(784,.05),(392,.038),(3136,.01)]),
        (.35, [(0,0),(.045,.27),(.12,.52),(.23,1),(.30,.22),(.4,.05),(.7,0)],
         [(1760,.86),(146.83,.17),(880,.12),(293.66,.115),(587.33,.08)]),
        (.58, [(0,0),(.012,1),(.065,.73),(.16,.55),(.28,.14),(.38,.05),(.65,0)],
         [(2093,.94),(130.81,.26),(261.63,.09)]),
        (.585, [(0,0),(.025,1),(.16,.68),(.37,.32),(.64,.18),(.87,.04),(1.4,0)],
         [(1046.5,.37),(523.25,.142),(1047.8,.03)]),
    ]),
    "Echo 03 · Resonant": (1.776, [
        (.068, [(0,0),(.014,1),(.053,.61),(.11,.26),(.28,.19),(.38,.25),(.51,.045),(1.45,0)],
         [(349.23,.64),(174.61,.14),(698.46,.46),(1396.91,.07)]),
        (.526, [(0,0),(.008,1),(.061,.66),(.18,.32),(.31,.16),(.49,.028),(.79,0)],
         [(1864.66,.98),(698.46,.21),(174.61,.082)]),
        (.53, [(0,0),(.014,1),(.094,.62),(.29,.46),(.51,.29),(.73,.13),(1.08,0)],
         [(466.16,.38),(349.23,.065),(1398.46,.018)]),
    ]),
}
CHIMES.update({key: [] for key in CLASSIC})
DEFAULT_CHIMES["Yellow slow pulse"] = "Echo 01 · Classic"


INFO = "Yellow slow pulse"
# Internal keys stay fixed across display-name edits. The separator is
# outside the custom key alphabet, so installs can keep existing names.
CATEGORIES = {
    INFO: ("Info", 20, 0),
    "Category · Reminder": ("Reminder", 50, 0),
    "Category · Success": ("Success", 10, 10),
    "Category · Personal": ("Personal", 40, 0),
    "Category · Warning": ("Warning", 80, 0),
    CRITICAL: ("Critical", 100, 0),
    "Category · Attention": ("Attention", 60, 60),
}
PRESETS.update({
    "Category · Reminder": ("pulse", [[0, 35, 180]], 4000),
    "Category · Success": ("pulse", [[0, 130, 5]], 1800),
    "Category · Personal": ("pulse", [[95, 0, 135]], 4000),
    "Category · Warning": ("pulse", [[180, 34, 0]], 1800),
    "Category · Attention": ("pulse", [[0, 130, 155]], 1800),
})
CHIMES.update({
    "Soft double": [523, 523],
    "Warning double": [880, 659, 880, 659],
    "Attention double": [659, 988, 659, 988],
    "Alarm": [740, 988, 740, 988],
})
DEFAULT_CHIMES.update({
    "Category · Reminder": "Soft double",
    "Category · Success": "Rising third",
    "Category · Personal": "Ripple",
    "Category · Warning": "Warning double",
    "Category · Attention": "Attention double",
    CRITICAL: "Alarm",
})


# Binding uses stable keys, independent of the editable label and local rank.
PRIORITY_STYLES = {"critical": CRITICAL}
for _level, _rank, _color, _period, _chime in (
    ("High", 80, [180, 34, 0], 1600, "Warning double"),
    ("Medium", 20, [145, 75, 0], 4000, "Echo 01 · Classic"),
    ("Low", 15, [0, 35, 180], 4500, "Silent"),
    ("Minimum", 5, [0, 35, 180], 5000, "Silent"),
):
    _key = "Priority · " + _level
    PRIORITY_STYLES[_level.lower()] = _key
    CATEGORIES[_key] = (_level, _rank, 0)
    PRESETS[_key] = ("pulse", [_color], _period)
    DEFAULT_CHIMES[_key] = _chime


# Preserve saved profile references from the original four additional priorities.
def migrate_priority_key(key):
    if isinstance(key, str) and key.startswith("Supernotify · "):
        return PRIORITY_STYLES.get(key.split(" · ")[-1].lower(), key)
    return key


def upgrade_priorities(data):
    data["style"] = migrate_priority_key(data["style"])
    data["deleted"] = [migrate_priority_key(key) for key in data.get("deleted", [])]
    for name in ("phases", "sounds", "overrides", "labels"):
        data[name] = {migrate_priority_key(k): v for k, v in data.get(name, {}).items()}
    for phase in data["phases"].values():
        for part in ("arrival", "pending"):
            if part in phase:
                phase[part] = migrate_priority_key(phase[part])


class ActiveNotifications:
    """Local switch requests. Ties favor the oldest still-active request."""

    def __init__(self, path):
        self.path = path
        self.requests = {}

    def load(self, available, now):
        if self.path.exists():
            saved = json.loads(self.path.read_text())
            saved = {migrate_priority_key(k): t for k, t in saved.items()}
            self.requests = {k: t for k, t in saved.items()
                             if k in available and (not t or t > now)}

    def update(self, requests):
        if list(requests.items()) == list(self.requests.items()):
            return
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(requests))
        tmp.replace(self.path)
        self.requests = requests

    def winner(self, data, manual):
        candidates = list(self.requests)
        if manual:
            candidates.append(data["style"])
        return max(candidates, key=lambda k: data["phases"][k]["priority"], default=None)


def classic_pcm(name):
    import numpy as np
    duration, voices = CLASSIC[name]
    mix = np.zeros(round(duration * 48000))
    for start, curve, partials in voices:
        offset = round(start * 48000)
        t = np.arange(round(curve[-1][0] * 48000)) / 48000
        envelope = np.interp(t, *zip(*curve))
        wave = sum(gain * np.sin(2*np.pi*freq*t) for freq, gain in partials)
        mix[offset:offset+len(t)] += envelope * wave
    return np.rint(mix * (5600 / np.max(np.abs(mix)))).astype("<i2").tobytes()


def chime_pcm(name):
    """48 kHz mono signed PCM. Short fades avoid clicks between notes."""
    from array import array
    import sys

    if name in CLASSIC:
        return classic_pcm(name)
    samples = array("h")
    for hz in CHIMES[name]:
        for i in range(12000):
            t = i / 48000
            gain = min(1, t / .012, (.25 - t) / .22)
            if name == "Gentle pulse":
                gain = math.sin(math.pi * t / .25) ** 2
            samples.append(round(3600 * gain * math.sin(math.tau * hz * t)))
    if sys.byteorder != "little":
        samples.byteswap()
    return samples.tobytes()


CHIME_AUDIO = {name: chime_pcm(name) for name in CHIMES}


@lru_cache(maxsize=32)
def scaled_chime(name, level):
    import numpy as np
    if level == 100:
        return CHIME_AUDIO[name]
    samples = np.frombuffer(CHIME_AUDIO[name], dtype="<i2")
    return np.rint(samples * (level / 100)).astype("<i2").tobytes()


@lru_cache(maxsize=16)
def pulse_pcm(period_ms, level):
    """Render only the bright half of the LED cycle, silent at both ends."""
    import numpy as np

    count = 24 * period_ms  # half a cycle at 48 kHz
    i = np.arange(count, dtype=np.float64)
    # Firmware brightness is .15 + .85*sin(pi*phase)^2. Start at phase .25,
    # mute the dim half and smoothly fade in and out around the crest.
    envelope = np.sin(np.pi * i / (count - 1)) ** 2
    wave = np.sin(2 * np.pi * CHIMES["Gentle pulse"][0] * i / 48000)
    return np.rint(3600 * level / 100 * envelope * wave).astype("<i2").tobytes()


def pending_timing(pattern, period, profile):
    """Return visual cycle and audio interval in seconds, using whole cycles."""
    cycle_ms = 4000 if pattern == "solid" else period * (12 if pattern in ("spin", "rotate") else 1)
    minimum = 1 if pattern == "pulse" and profile["pendingSound"] == "Gentle pulse" else math.ceil(1500 / cycle_ms)
    count = profile.get("soundMultiplier", 4 if pattern == "flash" else 1)
    return cycle_ms / 1000, cycle_ms * max(minimum, count) / 1000


class Ring:
    def __init__(self, server, devices):
        self.server = server
        self.devices = devices
        self.cue_pending = False
        self.arrival_until = self.next_cue = 0
        self.delay = 1
        self.broadcast = False
        self.broadcast_style = None
        self.groups = {}
        self.private_colors = ()
        self.private_start = 0
        self.private_arrival = None
        self.private_until = 0
        self.private_cue = False
        self.enabled = False
        self.task = None
        self.wake = asyncio.Event()
        self.test_config = self.test_id = self.test_timer = None

    def set_private(self, snapshot):
        mac = self.server.mac_address.replace(":", "").lower()
        colors = tuple(dict.fromkeys([*snapshot.get("*", ()), *snapshot.get(mac, ())]))
        if colors == self.private_colors:
            return
        added = set(colors).difference(self.private_colors)
        self.private_colors = colors
        self.private_start = asyncio.get_running_loop().time()
        data = preferences.data
        self.private_arrival = None
        self.private_until = 0
        self.private_cue = False
        if colors:
            self.stop_test()
            # Repeated leases and resuming a previously hidden request are silent.
            selected = self.private_choice(self.private_start, data, self.broadcast_style or data["style"])
            if selected in added and selected[0] and data["enabled"]:
                self.private_arrival = selected
                self.private_until = self.private_start + 1.5
                self.private_cue = data["audible"]
        self.kick()

    def private_choice(self, now, data, style):
        if not self.private_colors or self.test_config:
            return None
        def rank(item):
            return data["phases"][PRIORITY_STYLES[item[0]]]["priority"]
        highest = max(map(rank, self.private_colors))
        palette = [item for item in self.private_colors if rank(item) == highest]
        if self.enabled or self.broadcast:
            public = data["phases"][style]["priority"]
            if public > highest or (public == highest and now < self.arrival_until):
                return None
            if public == highest:
                palette.append(None)
        elapsed = now - self.private_start
        self.delay = min(self.delay, 4 - elapsed % 4)
        return palette[int(elapsed // 4) % len(palette)]

    def start_test(self, style, audible, draft=None, phase="both"):
        from uuid import uuid4

        device = self.devices.get(self.server.device_id)
        if not device or not device.led_anim_capable:
            raise ValueError("Select a connected Dot with ring support.")
        if self.enabled or self.broadcast or self.private_colors or self.test_config:
            raise ValueError("This Dot already has an active notification or test.")
        if self.server.mic_muted or device.is_busy() or device.timer_alarm_ringing or device.speaker_busy:
            raise ValueError("This Dot is muted or busy. Try again when it is idle.")
        if audible and self.server.output_mute.muted:
            raise ValueError("This Dot's speaker is muted.")
        if phase not in ("both", "arrival", "pending"):
            raise ValueError("Choose arrival, pending or both.")
        if type(audible) is not bool or not isinstance(style, str):
            raise ValueError("Choose a notification and audio setting.")
        # Isolated snapshot. Never persist a test or alter the ESPHome switch.
        config = Preferences()
        config.data = config.validate(dict(draft if draft is not None else preferences.data,
                                           style=style, enabled=True, audible=audible))
        self.test_config = config
        self.test_id = uuid4().hex
        self.test_duration = 1.5 if phase == "arrival" else 15
        self.test_timer = asyncio.get_running_loop().call_later(
            self.test_duration, self.stop_test, self.test_id)
        self.arm_cue()
        if phase == "pending":
            self.arrival_until = 0
            self.cue_pending = False
        self.kick()
        return self.test_id

    def stop_test(self, token=None):
        if not self.test_config or (token is not None and token != self.test_id):
            return False
        self.test_timer.cancel()
        self.test_config = self.test_id = None
        self.cue_pending = False
        self.arrival_until = 0
        self.kick()
        return True

    def kick(self):
        self.wake.set()
        if self.task is None or self.task.done():
            self.task = asyncio.create_task(self.run())

    def arm_cue(self):
        data = (self.test_config or preferences).data
        self.arrival_until = asyncio.get_running_loop().time() + 1.5 if data["enabled"] else 0
        self.cue_pending = data["enabled"] and data["audible"]

    def set_broadcast(self, enabled, *, announce=True, style=None):
        if enabled != self.broadcast or style != self.broadcast_style:
            self.broadcast_style = style
            if enabled:
                self.stop_test()
            if enabled and announce:
                self.arm_cue()
            else:
                self.cue_pending = False
                self.arrival_until = 0
            self.broadcast = enabled
            self.configure(self.enabled)

    def configure(self, enabled):
        self.stop_test()
        if enabled and not self.enabled and not self.broadcast:
            self.arm_cue()
        if not enabled and not self.broadcast:
            self.cue_pending = False
            self.arrival_until = 0
        self.enabled = enabled
        self.kick()

    async def run(self):
        while True:
            self.wake.clear()
            started = asyncio.get_running_loop().time()
            try:
                await self.refresh()
            except Exception:
                LOG.exception("Notification ring write failed on %s", self.server.device_id)
            if not (self.enabled or self.broadcast or self.private_colors or self.test_config) and not self.wake.is_set():
                return
            try:
                await asyncio.wait_for(self.wake.wait(), max(.02, started + self.delay - asyncio.get_running_loop().time()))
            except asyncio.TimeoutError:
                pass

    async def refresh(self):
        now = asyncio.get_running_loop().time()
        self.delay = 1
        device = self.devices.get(self.server.device_id)
        if not device or not device.led_anim_capable:
            return
        owner, until = getattr(device, "notification_frame", (None, 0))
        data = (self.test_config or preferences).data
        if not (data["enabled"] and (self.enabled or self.broadcast or self.private_colors or self.test_config)) or self.server.mic_muted:
            self.arrival_until = 0
            if owner is not None:
                await self.send_frame(device, None, {"pattern": "off"}, 0)
            return
        if device.is_busy() or device.timer_alarm_ringing:
            return
        style = self.broadcast_style or data["style"]
        choice = self.private_choice(now, data, style)
        if choice:
            level, color, group_id = choice
            style = PRIORITY_STYLES[level]
            arrival = choice == self.private_arrival and now < self.private_until
        else:
            arrival = now < self.arrival_until
        profile = data["phases"][style]
        group = self.groups[group_id] if choice else {}
        if group:
            profile = dict(profile)
            for field, target in (("sound", "pendingSound"), ("frequency", "soundMultiplier"), ("volume", "level")):
                if field in group:
                    profile[target] = group[field]
        phase = "arrival" if arrival else "pending"
        ring = profile[phase] or style
        direct = profile.get(phase + "Ring")
        if direct:
            pattern, colors, period = direct["pattern"], direct["colors"], direct["periodMs"]
        else:
            pattern, colors, period = (self.test_config or preferences).animation(ring)
        if group and not arrival and ("motion" in group or "period" in group):
            motion = group.get("motion", pattern)
            if motion != pattern:
                colors = [max(colors, key=max)]
                if motion == "spin":
                    colors.append([v // 4 for v in colors[0]])
                elif motion == "rotate":
                    colors.extend([[0, 0, 0]] * 11)
                period = {"flash": 1000, "spin": 250, "rotate": 250}.get(motion, 4000)
            pattern = motion
            period = group.get("period", period)
            if pattern == "flash":
                period = min(1800, max(800, period))
            elif pattern == "solid":
                period = 0
            elif "period" in group and pattern in ("spin", "rotate"):
                period = max(50, round(period / 12))
        if choice and color and not profile["overrideRecipientColor"]:
            # Preserve dark pixels and relative trail intensity for moving rings.
            peak = max(map(max, colors)) or 1
            colors = [[round(channel * max(pixel) / peak) for channel in color] for pixel in colors]
        if choice and Preferences.steady_red({"pattern": pattern, "colors": colors}):
            pattern, period = "pulse", 4000
        if choice:
            ring = "private " + level
        brightness = profile.get(phase + "Brightness", profile["brightness"])
        if brightness != 100:
            colors = [[round(c * brightness / 100) for c in rgb] for rgb in colors]
        frame = (phase, style, ring, pattern, colors, period)
        changed = owner != frame
        cycle, interval = pending_timing(pattern, period, profile)
        synced = pattern == "pulse" and profile["pendingSound"] == "Gentle pulse"
        if pattern == "flash":
            # Run the fade on the Dot. Keep its clock running across phases
            # when the same ring is used for both arrival and pending.
            if changed:
                self.next_cue = now + min(interval, 4 * cycle)
            if changed and owner and owner[1:] == frame[1:] and now < until:
                device.notification_frame = (frame, until)
            elif changed or now >= until:
                seconds = period / 1000
                anim = dict(pattern="pulse", colors=colors, periodMs=period, ttlSec=25)
                until = now + seconds * math.ceil(12 / seconds)
                await self.send_frame(device, frame, anim, until)
            self.delay = min(1, until - now)
        elif changed or now >= until:
            anim = dict(pattern=pattern, colors=colors, periodMs=period, ttlSec=25)
            step = period / 1000 if pattern in ("spin", "rotate") else cycle
            await self.send_frame(device, frame, anim, now + step * math.ceil(12 / step))
            if changed:
                self.next_cue = now + (cycle / 4 if synced else (min(2, cycle / 2) if pattern in ("spin", "rotate") else cycle / 2 - .125))
        if arrival:
            end = self.private_until if choice else self.arrival_until
            self.delay = min(self.delay, end - now)
            cue_pending = self.private_cue if choice else self.cue_pending
            if cue_pending:
                if choice:
                    self.private_cue = False
                else:
                    self.cue_pending = False
                await self.play_chime(device, data["sounds"][style], profile["arrivalLevel"])
        else:
            self.cue_pending = False
            if now >= self.next_cue:
                self.next_cue += (1 + int((now - self.next_cue) / interval)) * interval
                late = now - (self.next_cue - interval)
                if not synced or late < cycle / 2:
                    await self.play_chime(device, profile["pendingSound"], profile["level"],
                                          period if synced else 0, late)
            self.delay = min(self.delay, self.next_cue - now)

    async def send_frame(self, device, frame, anim, until):
        old = getattr(device, "notification_frame", (None, 0))
        device.notification_frame = (frame, until)
        try:
            await device.control_ws.send(json.dumps(dict(type="led_anim", anim=anim)))
        except Exception:
            device.notification_frame = old
            raise
        if frame and frame[3] == "flash" and old[0] == frame:
            return
        LOG.info("[%s] Notification ring sent: %s", self.server.device_id,
                 f"{frame[0]} {frame[2]}" if frame else "off")

    async def play_chime(self, device, name, level, period=0, late=0):
        data = (self.test_config or preferences).data
        if not data["audible"] or name == "Silent" or level == 0:
            return
        if (not (self.enabled or self.broadcast or self.private_colors or self.test_config) or not data["enabled"]
                or not data["audible"] or self.server.mic_muted
                or self.server.output_mute.muted or device.is_busy() or device.speaker_busy
                or device.timer_alarm_ringing or self.devices.get(self.server.device_id) is not device):
            return
        if period:
            pcm = pulse_pcm(period, level)[int(late * 48000) * 2:]
            if not pcm:
                return
        else:
            pcm = scaled_chime(name, level)
        device.cancel_event.clear()
        await play_pcm(device, pcm)


async def play_pcm(device, pcm):
    import em_playback
    await em_playback.run_post_turn_playback(device, pcm)


class Preferences:
    """User styles are data, never executable animation code."""

    def __init__(self, path=Path("data/notification-settings.json")):
        self.path = path
        # Keep legacy animations available for restore and existing phase references.
        self.data = self.validate(dict(enabled=True, style=PRIORITY_STYLES["medium"], custom={},
                                       deleted=[k for k in PRESETS if k not in PRIORITY_STYLES.values()]))

    def load(self):
        if self.path.exists():
            saved = json.loads(self.path.read_text())
            upgrade_priorities(saved)
            for spec in saved.get("custom", {}).values():
                if self.steady_red(spec):
                    spec.update(pattern="flash", periodMs=1000)
            # Upgrade the original factory cues once. Respect edited sounds.
            for key in (INFO, CRITICAL):
                item = saved.get("phases", {}).get(key, {})
                if "priority" in item:
                    continue
                if key == INFO:
                    item["level"] = 1
                else:
                    if saved.get("sounds", {}).get(key) == "Low double":
                        saved["sounds"][key] = "Alarm"
                    if item.get("pendingSound") == "Gentle pulse":
                        item["pendingSound"] = "Alarm"
                        item["level"] = 40
            self.data = self.validate(saved)

    @staticmethod
    def steady_red(spec):
        return (spec.get("pattern") in ("solid", "rotate") and bool(spec.get("colors"))
                and all(r > 0 and max(g,b) <= r * .15 for r,g,b in spec["colors"]))

    @staticmethod
    def validate_ring(spec):
        if not isinstance(spec, dict) or spec.get("pattern") not in ("solid", "pulse", "spin", "rotate", "flash"):
            raise ValueError("Choose solid, pulse, spin, rotate or flash.")
        colors = spec.get("colors")
        if not isinstance(colors, list) or not 1 <= len(colors) <= 12 or any(
            not isinstance(c, list) or len(c) != 3 or
            any(type(x) is not int or not 0 <= x <= 255 for x in c) for c in colors
        ):
            raise ValueError("Use 1–12 RGB colors with channels from 0 to 255.")
        period = spec.get("periodMs")
        pattern = spec["pattern"]
        if Preferences.steady_red(spec):
            raise ValueError("Steady red is reserved for mute. Choose Flash instead.")
        if pattern == "flash" and (type(period) is not int or not 800 <= period <= 1800):
            raise ValueError("Use an 800–1800 ms flash cycle.")
        if pattern == "spin" and len(colors) != 2:
            raise ValueError("Spin needs a head and a trail color.")
        if pattern == "solid":
            period = 0
        elif type(period) is not int or not (400 if pattern == "pulse" else 50) <= period <= 10000:
            raise ValueError("Use 400–10000 ms for pulses or 50–10000 ms per rotation step.")
        return dict(pattern=pattern, colors=colors, periodMs=period)

    @staticmethod
    def validate(data):
        import re

        if not isinstance(data, dict) or type(data.get("enabled")) is not bool:
            raise ValueError("Choose whether to enable notifications.")
        custom = data.get("custom")
        if not isinstance(custom, dict) or len(custom) > 24:
            raise ValueError("Choose up to 24 custom notifications.")
        overrides = data.get("overrides", {})
        if not isinstance(overrides, dict) or not overrides.keys() <= PRESETS.keys():
            raise ValueError("Only built-in notifications can have overrides.")
        names = {name.casefold() for name in PRESETS}
        clean = {}
        for name, spec in {**custom, **overrides}.items():
            if (not isinstance(name, str) or name not in overrides and not re.fullmatch(r"[\w][\w .-]{0,39}", name)
                    or name.strip() != name or (name.casefold() in names and name not in overrides)):
                raise ValueError("Use a unique notification name of 1–40 characters.")
            names.add(name.casefold())
            clean[name] = Preferences.validate_ring(spec)
        if custom.keys() & PRESETS.keys():
            raise ValueError("Use a unique custom notification name.")
        overrides = {name: clean.pop(name) for name in overrides}
        deleted = data.get("deleted", [])
        if not isinstance(deleted, list) or any(not isinstance(k, str) or k not in PRESETS for k in deleted):
            raise ValueError("Invalid deleted notifications.")
        deleted = list(dict.fromkeys(deleted))
        style = data.get("style")
        if style == "Red steady":
            style = CRITICAL
        if not isinstance(style, str) or style in deleted or (style not in PRESETS and style not in clean):
            raise ValueError("Select a valid notification.")
        audible = data.get("audible", False)
        sounds = data.get("sounds", {})
        if type(audible) is not bool or not isinstance(sounds, dict):
            raise ValueError("Invalid audio settings.")
        choices = {}
        for key in [*PRESETS, *clean]:
            legacy = "Red steady" if key == CRITICAL else key
            cue = sounds.get(key, sounds.get(legacy, DEFAULT_CHIMES.get(key, "Soft bell")))
            if not isinstance(cue, str) or cue not in CHIMES:
                raise ValueError("Choose a supported chime.")
            choices[key] = cue
        labels = data.get("labels", {})
        if not isinstance(labels, dict):
            raise ValueError("Invalid notification names.")
        display = {}
        reserved = {key.casefold(): key for key in choices}
        for key in choices:
            preferred = CATEGORIES.get(key, (key,))[0]
            if any(isinstance(v, str) and v.casefold() == preferred.casefold()
                   for k, v in labels.items() if k != key) or preferred.casefold() in reserved and reserved[preferred.casefold()] != key:
                preferred = key
            label = labels.get(key, preferred)
            if (not isinstance(label, str) or not 1 <= len(label.strip()) <= 40
                    or not label.isprintable() or label != label.strip()
                    or reserved.get(label.casefold(), key) != key
                    or label.casefold() == "red steady"):
                raise ValueError("Use a unique notification name of 1–40 characters.")
            reserved[label.casefold()] = key
            display[key] = label
        phases = data.get("phases", {})
        if not isinstance(phases, dict):
            raise ValueError("Invalid notification phases.")
        profiles = {}
        for key in choices:
            item = phases.get(key, phases.get("Red steady", {}) if key == CRITICAL else {})
            if not isinstance(item, dict):
                raise ValueError("Invalid phase settings.")
            arrival = item.get("arrival", "Yellow steady" if key == "Yellow slow pulse" else "")
            pending = item.get("pending", "")
            if arrival == "Red steady":
                arrival = CRITICAL
            if pending == "Red steady":
                pending = CRITICAL
            _, priority, timeout = CATEGORIES.get(key, (key, 20, 0))
            priority = item.get("priority", priority)
            timeout = item.get("autoClear", timeout)
            if type(priority) is not int or not 0 <= priority <= 100:
                raise ValueError("Choose a priority from 0 to 100.")
            if type(timeout) is not int or not 0 <= timeout <= 86400:
                raise ValueError("Choose 0 to 86400 seconds for auto-clear.")
            default_sound = "Alarm" if key == CRITICAL else (
                "Silent" if key in CATEGORIES and key != INFO else "Gentle pulse")
            sound = item.get("pendingSound", default_sound)
            level = item.get("level", 1 if key == INFO else 40 if key == CRITICAL else 10)
            arrival_level = item.get("arrivalLevel", 100)
            brightness = item.get("brightness", 30 if key == PRIORITY_STYLES["minimum"] else 100)
            if key in PRIORITY_STYLES.values() and type(item.get("overrideRecipientColor", False)) is not bool:
                raise ValueError("Invalid recipient color override.")
            if any(type(v) is not int or not 0 <= v <= 100 for v in (level, arrival_level)):
                raise ValueError("Choose volumes from 0 to 100%.")
            if type(brightness) is not int or not 1 <= brightness <= 100:
                raise ValueError("Choose brightness from 1 to 100%.")
            if not isinstance(sound, str) or sound not in CHIMES:
                raise ValueError("Choose a supported pending sound.")
            if any(not isinstance(v, str) or (v and v not in choices) for v in (arrival, pending)):
                raise ValueError("Choose existing rings for both phases.")
            profiles[key] = dict(arrival=arrival, pending=pending, pendingSound=sound, level=level,
                                 arrivalLevel=arrival_level, brightness=brightness,
                                 priority=priority, autoClear=timeout)
            if "soundMultiplier" in item:
                multiplier = item["soundMultiplier"]
                if type(multiplier) is not int or not 1 <= multiplier <= 12:
                    raise ValueError("Choose a sound frequency from 1/12× to 1×.")
                profiles[key]["soundMultiplier"] = multiplier
            if key in PRIORITY_STYLES.values():
                profiles[key]["overrideRecipientColor"] = item.get("overrideRecipientColor", False)
            for phase in ("arrival", "pending"):
                field = phase + "Ring"
                if field in item:
                    profiles[key][field] = Preferences.validate_ring(item[field])
                    profiles[key][phase] = ""
                field = phase + "Brightness"
                if field in item:
                    value = item[field]
                    if type(value) is not int or not 1 <= value <= 100:
                        raise ValueError("Choose brightness from 1 to 100%.")
                    profiles[key][field] = value
        return dict(enabled=data["enabled"], style=style, custom=clean, phases=profiles, deleted=deleted,
                    audible=audible, sounds=choices, overrides=overrides, labels=display)

    def remove_pattern(self, key, replacement):
        """Build a validated replacement without changing the live settings."""
        from copy import deepcopy

        data = deepcopy(self.data)
        active = self.available()
        if not isinstance(key, str) or key not in active:
            raise ValueError("This notification is no longer available.")
        if len(active) == 1:
            raise ValueError("Create another notification before deleting the last one.")
        if not isinstance(replacement, str) or replacement == key or replacement not in active:
            raise ValueError("Select an available replacement notification.")
        # Older profiles can still reference another pattern's animation.
        pattern, colors, period = self.animation(key)
        for profile in data["phases"].values():
            for phase in ("arrival", "pending"):
                if profile[phase] == key:
                    profile[phase] = ""
                    profile[phase + "Ring"] = dict(pattern=pattern, colors=colors, periodMs=period)
        if data["style"] == key:
            data["style"] = replacement
        if key in PRESETS:
            data["deleted"].append(key)
        for field in ("custom", "overrides", "labels", "phases", "sounds"):
            data[field].pop(key, None)
        return self.validate(data)

    def restore_pattern(self, key):
        if not isinstance(key, str) or key not in self.data["deleted"]:
            raise ValueError("Select a removed built-in notification.")
        return self.validate(dict(self.data, deleted=[k for k in self.data["deleted"] if k != key]))

    def available(self):
        return [k for k in self.data["labels"] if k not in self.data["deleted"]]

    def save(self, data):
        clean = self.validate(data)
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(clean))
        tmp.replace(self.path)
        self.data = clean

    def label(self, key):
        return self.data["labels"].get(key, key)

    def options(self, builtins_only=False):
        return [self.label(k) for k in self.available() if not builtins_only or k in PRESETS]

    def resolve(self, label):
        return next((k for k in self.available() if self.label(k) == label), None)

    def animation(self, style=None):
        style = style or self.data["style"]
        spec = self.data["overrides"].get(style) or self.data["custom"].get(style)
        if spec is None:
            return PRESETS[style]
        return spec["pattern"], spec["colors"], spec["periodMs"]


preferences = Preferences()
