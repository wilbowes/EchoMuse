"""
General-purpose WLED-style LED-ring effects engine for any led_anim_capable
EchoMuse device.

Unlike em_scenes.py's firmware-native "pattern" system (solid/pulse/spin,
declared once via device.send_led_anim and animated on-device) this module
pushes raw per-frame RGB arrays from the controller via device.set_leds(),
which is what lets it cover dozens of classic WLED effect *shapes*
(confetti, twinkle, running light waves, fire flicker, etc.) that the
firmware's own pattern system has no equivalent for.

Each effect is a plain function `(t, speed, intensity, colors, state) ->
(pixels, sleep_s)`: t is seconds since this effect started, speed/intensity
are 0-255 (WLED's own sx/ix convention), colors is a list of (r,g,b) tuples
(effect-specific meaning -- usually [primary] or [primary, secondary]),
state is a per-run dict an effect may use to carry pixel buffers across
frames (confetti/twinkle/fire). One shared runner (_run) drives whichever
effect is selected, as a single cancellable task per device -- the same
single-task-per-device shape em_identify.py uses (task registry, a safety-
cap duration, leds_off() on the way out).

Ring size (NUM_LEDS) is the same module-level constant em_scenes.py already
uses -- this doesn't yet vary per device/model; see em_scenes.NUM_LEDS for
the existing precedent and the same limitation there.

Triggered from:
  - em_esphome.py's WLED_NEXT_KEY / WLED_STOP_KEY buttons (native HA/ESPHome
    button entities, gated on the device's "led_anim" capability).
  - em_routes_devices.py's /api/devices/{id}/wled_effect admin route, so a
    *specific* effect by name (plus custom speed/intensity/colors) can be
    started directly rather than only cycling through them.
"""
import asyncio
import colorsys
import logging
import math
import random

import em_leds

log = logging.getLogger("echomuse")

NUM_LEDS = 12

# A background visual, not a timer or an alert -- long enough to leave
# running through a session, short enough that a forgotten "stop" (or a
# missed next_effect wrap) doesn't strobe the ring all night.
MAX_EFFECT_S = 1800.0

DEFAULT_COLOR = (255, 90, 0)    # warm amber -- distinct from every other
DEFAULT_COLOR2 = (0, 160, 255)  # reserved ring colour (mute/timer/link/etc.)


def _frame(pixels):
    return [
        {"id": i, "r": int(max(0, min(255, r))), "g": int(max(0, min(255, g))),
         "b": int(max(0, min(255, b)))}
        for i, (r, g, b) in enumerate(pixels)
    ]


def _speed_step(speed):
    s = max(0, min(255, speed)) / 255.0
    return max(0.015, 0.6 - s * 0.585)


def _hsv(h, s=1.0, v=1.0):
    r, g, b = colorsys.hsv_to_rgb(h % 1.0, s, v)
    return (int(r * 255), int(g * 255), int(b * 255))


def _dim(color, f):
    return tuple(int(c * f) for c in color)


# -- effects ----------------------------------------------------------------
# Signature: (t, speed, intensity, colors, state) -> (pixels, sleep_s)

def eff_solid(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    return [c] * NUM_LEDS, 0.3


def eff_blink(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    step = _speed_step(speed)
    on = int(t / step) % 2 == 0
    return ([c] * NUM_LEDS if on else [(0, 0, 0)] * NUM_LEDS), step


def eff_breathe(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR2
    rate = 0.4 + (speed / 255.0) * 1.6
    level = (math.sin(t * rate * 2 * math.pi) + 1) / 2
    level = 0.04 + level * 0.96
    return [_dim(c, level)] * NUM_LEDS, 0.03


def eff_wipe(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    step = _speed_step(speed)
    total = NUM_LEDS * 2
    pos = int(t / step) % total
    n_lit = pos if pos <= NUM_LEDS else total - pos
    return [c if i < n_lit else (0, 0, 0) for i in range(NUM_LEDS)], step


def eff_colorloop(t, speed, intensity, colors, state):
    rate = 0.03 + (speed / 255.0) * 0.4
    c = _hsv(t * rate)
    return [c] * NUM_LEDS, 0.03


def eff_scan(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    step = _speed_step(speed)
    tail = 1 + int((intensity / 255.0) * 4)
    span = (NUM_LEDS - 1) * 2
    pos = int(t / step) % span
    head = pos if pos < NUM_LEDS else span - pos
    pixels = [(0, 0, 0)] * NUM_LEDS
    for k in range(tail + 1):
        idx = head - k if pos < NUM_LEDS else head + k
        if 0 <= idx < NUM_LEDS:
            fade = max(0.0, 1 - k / (tail + 1))
            pixels[idx] = _dim(c, fade)
    return pixels, step


def eff_scan_dual(t, speed, intensity, colors, state):
    head_c = colors[0] if colors else DEFAULT_COLOR
    trail_c = colors[1] if len(colors) > 1 else DEFAULT_COLOR2
    step = _speed_step(speed)
    tail = 1 + int((intensity / 255.0) * 3)
    pos = int(t / step)
    direction = 1 if (pos // NUM_LEDS) % 2 == 0 else -1
    p = pos % NUM_LEDS
    mirror = (NUM_LEDS - 1 - p) % NUM_LEDS
    pixels = [(0, 0, 0)] * NUM_LEDS
    pixels[p] = head_c
    pixels[mirror] = trail_c
    for k in range(1, tail + 1):
        ia = (p - k * direction) % NUM_LEDS
        ib = (mirror + k * direction) % NUM_LEDS
        fade = max(0.0, 1 - k / (tail + 1))
        if pixels[ia] == (0, 0, 0):
            pixels[ia] = _dim(head_c, fade)
        if pixels[ib] == (0, 0, 0):
            pixels[ib] = _dim(trail_c, fade)
    return pixels, step


def eff_chase_flash(t, speed, intensity, colors, state):
    base_c = colors[0] if colors else DEFAULT_COLOR
    chase_c = colors[1] if len(colors) > 1 else DEFAULT_COLOR2
    step = _speed_step(speed) * 1.8
    dim = 0.06 + (1 - intensity / 255.0) * 0.2
    idx = int(t / step) % NUM_LEDS
    phase = (t % step) / step
    pixels = [_dim(base_c, dim)] * NUM_LEDS
    pixels[idx] = chase_c if phase < 0.6 else _dim(base_c, dim)
    return pixels, step / 3


def eff_theater_chase(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    step = _speed_step(speed)
    phase = int(t / step) % 3
    return [c if i % 3 == phase else (0, 0, 0) for i in range(NUM_LEDS)], step


def eff_theater_chase_rainbow(t, speed, intensity, colors, state):
    step = _speed_step(speed)
    phase = int(t / step) % 3
    hue_rate = 0.05 + (speed / 255.0) * 0.2
    return [_hsv(t * hue_rate + i / NUM_LEDS) if i % 3 == phase else (0, 0, 0)
            for i in range(NUM_LEDS)], step


def eff_running_lights(t, speed, intensity, colors, state):
    c = colors[0] if colors else DEFAULT_COLOR
    rate = 0.3 + (speed / 255.0) * 2.0
    pixels = []
    for i in range(NUM_LEDS):
        level = (math.sin((t * rate) - i * (2 * math.pi / NUM_LEDS)) + 1) / 2
        pixels.append(_dim(c, 0.05 + level * 0.95))
    return pixels, 0.03


def eff_twinkle(t, speed, intensity, colors, state):
    px = state.get("px") or [(0, 0, 0)] * NUM_LEDS
    px = [_dim(p, 0.80) for p in px]
    chance = 0.08 + (intensity / 255.0) * 0.3
    if random.random() < chance:
        i = random.randrange(NUM_LEDS)
        px[i] = random.choice(colors) if colors else _hsv(random.random())
    state["px"] = px
    return list(px), _speed_step(speed)


def eff_sparkle(t, speed, intensity, colors, state):
    base = colors[0] if colors else (0, 0, 0)
    base_dim = _dim(base, 0.06)
    pixels = [base_dim] * NUM_LEDS
    chance = 0.15 + (intensity / 255.0) * 0.5
    if random.random() < chance:
        i = random.randrange(NUM_LEDS)
        pixels[i] = colors[1] if len(colors) > 1 else (255, 255, 255)
    return pixels, _speed_step(speed) * 0.5


def eff_fire_flicker(t, speed, intensity, colors, state):
    base = colors[0] if colors else (255, 60, 0)
    spread = 0.3 + (intensity / 255.0) * 0.6
    pixels = []
    for i in range(NUM_LEDS):
        flick = 1.0 - random.random() * spread
        pixels.append(_dim(base, max(0.15, flick)))
    return pixels, _speed_step(speed) * 0.4 + 0.02


def eff_confetti(t, speed, intensity, colors, state):
    px = state.get("px") or [(0, 0, 0)] * NUM_LEDS
    px = [_dim(p, 0.75) for p in px]
    chance = 0.2 + (intensity / 255.0) * 0.5
    if random.random() < chance:
        i = random.randrange(NUM_LEDS)
        px[i] = random.choice(colors) if colors else _hsv(random.random())
    state["px"] = px
    return list(px), _speed_step(speed)


def eff_rainbow_cycle(t, speed, intensity, colors, state):
    rate = 0.02 + (speed / 255.0) * 0.3
    return [_hsv((i / NUM_LEDS) + t * rate) for i in range(NUM_LEDS)], 0.03


def eff_bpm(t, speed, intensity, colors, state):
    bpm = 40 + (speed / 255.0) * 140
    beat = (math.sin(t * (bpm / 60.0) * 2 * math.pi) + 1) / 2
    pixels = []
    for i in range(NUM_LEDS):
        hue = (i / NUM_LEDS + t * 0.05) % 1.0
        pixels.append(_hsv(hue, 1.0, 0.25 + beat * 0.75))
    return pixels, 0.03


def eff_colorwaves(t, speed, intensity, colors, state):
    rate = 0.05 + (speed / 255.0) * 0.4
    spread = 1.0 + (intensity / 255.0) * 2.0
    return [_hsv((i / NUM_LEDS) * spread + t * rate) for i in range(NUM_LEDS)], 0.03


EFFECTS = {
    "solid": eff_solid,
    "blink": eff_blink,
    "breathe": eff_breathe,
    "wipe": eff_wipe,
    "colorloop": eff_colorloop,
    "scan": eff_scan,
    "scan_dual": eff_scan_dual,
    "chase_flash": eff_chase_flash,
    "theater_chase": eff_theater_chase,
    "theater_chase_rainbow": eff_theater_chase_rainbow,
    "running_lights": eff_running_lights,
    "twinkle": eff_twinkle,
    "sparkle": eff_sparkle,
    "fire_flicker": eff_fire_flicker,
    "confetti": eff_confetti,
    "rainbow_cycle": eff_rainbow_cycle,
    "bpm": eff_bpm,
    "colorwaves": eff_colorwaves,
}

EFFECT_NAMES = list(EFFECTS.keys())

_tasks = {}
_cycle_idx = {}


async def start(device, effect_name, speed=160, intensity=140, colors=None):
    """
    Start a named WLED-style effect on this Echo's ring, as a cancellable
    looping task (same shape as em_security_alert). Returns False if the
    effect name is unknown. A second start() call while one is already
    running cancels the old effect first -- switching effects is just
    calling start() again with a different name.
    """
    fn = EFFECTS.get(effect_name)
    if fn is None:
        return False
    await stop(device)
    task = asyncio.create_task(
        _run(device, effect_name, fn, speed, intensity, colors or []))
    _tasks[device.device_id] = task

    def _done(t):
        if t.cancelled():
            return
        exc = t.exception()
        if exc is not None:
            log.error(f"[{device.device_id}] WLED effect '{effect_name}' failed: {exc!r}",
                      exc_info=exc)

    task.add_done_callback(_done)
    return True


async def stop(device):
    """Stop whatever effect is running. Returns whether one actually was."""
    task = _tasks.pop(device.device_id, None)
    if task is None or task.done():
        return False
    task.cancel()
    try:
        await task
    except asyncio.CancelledError:
        pass
    await em_leds.leds_off(device)
    return True


async def next_effect(device, speed=160, intensity=140, colors=None):
    """Advance to the next effect in EFFECT_NAMES (wrapping) and start it."""
    idx = (_cycle_idx.get(device.device_id, -1) + 1) % len(EFFECT_NAMES)
    _cycle_idx[device.device_id] = idx
    name = EFFECT_NAMES[idx]
    await start(device, name, speed=speed, intensity=intensity, colors=colors)
    return name


async def _run(device, effect_name, fn, speed, intensity, colors):
    log.info(f"[{device.device_id}] WLED effect '{effect_name}' starting "
             f"(speed={speed} intensity={intensity})")
    loop = asyncio.get_event_loop()
    t0 = loop.time()
    state = {}
    try:
        while loop.time() - t0 < MAX_EFFECT_S:
            t = loop.time() - t0
            pixels, sleep_s = fn(t, speed, intensity, colors, state)
            await device.set_leds(_frame(pixels))
            await asyncio.sleep(sleep_s)
        else:
            log.warning(f"[{device.device_id}] WLED effect '{effect_name}' "
                        f"auto-stopped after {MAX_EFFECT_S:.0f}s")
    except asyncio.CancelledError:
        raise
    finally:
        _tasks.pop(device.device_id, None)
        await em_leds.leds_off(device)
