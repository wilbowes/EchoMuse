"""The Christmas idle ring (ledChristmas): the ring's resting look."""
import asyncio
from types import SimpleNamespace

import em_db
import em_leds
import em_scenes


def _device(christmas, anim=True, busy=False, outcome=None):
    sent, frames = [], []

    async def send_led_anim(spec):
        sent.append(spec)

    async def set_leds(leds, listening=False):
        frames.append(leds)
    return SimpleNamespace(
        device_id="dev", led_anim_capable=anim, barge_detected=False,
        last_turn_outcome=outcome, is_busy=lambda: busy,
        led_scene=em_scenes.resolve({"ledChristmas": christmas}),
        send_led_anim=send_led_anim, set_leds=set_leds), sent, frames


def test_off_by_default():
    assert em_db.DEFAULT_DEVICE_CONFIG["ledChristmas"] is False
    assert em_scenes.resolve({})["idle_anim"] is None
    # Only a real true turns it on; a stray string must not.
    assert em_scenes.resolve({"ledChristmas": "true"})["idle_anim"] is None


def test_christmas_is_a_dim_slow_red_green_chase_with_no_dead_man():
    spec = em_scenes.resolve({"ledChristmas": True})["idle_anim"]
    assert spec["pattern"] == "rotate" and spec["ttlSec"] == 0
    assert spec["periodMs"] >= 1000
    colors = [tuple(c) for c in spec["colors"]]
    assert len(colors) == em_scenes.NUM_LEDS
    assert colors[0::2] == [(48, 0, 0)] * 6 and colors[1::2] == [(0, 48, 0)] * 6
    # Dim: never near the full-brightness mute red or listening green.
    assert max(max(c) for c in colors) <= 64


def test_rest_is_dark_without_it():
    dev, sent, frames = _device(False)
    asyncio.run(em_leds.leds_off(dev))
    assert sent == [{"pattern": "off"}]
    dev, sent, frames = _device(False, anim=False)
    asyncio.run(em_leds.leds_off(dev))
    assert all((l["r"], l["g"], l["b"]) == (0, 0, 0) for l in frames[0])


def test_rest_is_the_chase_with_it():
    dev, sent, _ = _device(True)
    asyncio.run(em_leds.leds_off(dev))
    assert sent == [dev.led_scene["idle_anim"]]
    # Firmware without led_anim gets the same colours, standing still.
    dev, _, frames = _device(True, anim=False)
    asyncio.run(em_leds.leds_off(dev))
    assert [(l["r"], l["g"], l["b"]) for l in frames[0]] == em_scenes.CHRISTMAS_COLORS


def test_a_turn_end_cue_hands_back_to_the_chase(monkeypatch):
    # The cue self-clears to DARK on the device after its TTL; the
    # controller repaints the chase once it has.
    monkeypatch.setattr(em_leds, "IDLE_REPAINT_PAD_S", 0)
    for anim in dev_cue_keys():
        dev, sent, _ = _device(True, outcome=anim)
        dev.led_scene[em_leds._OUTCOME_ANIM[anim]]["ttlSec"] = 0

        async def run():
            await em_leds.leds_turn_end(dev)
            await asyncio.sleep(0.05)
        asyncio.run(run())
        assert sent[-1] == dev.led_scene["idle_anim"], anim


def test_no_repaint_over_a_new_turn(monkeypatch):
    monkeypatch.setattr(em_leds, "IDLE_REPAINT_PAD_S", 0)
    dev, sent, _ = _device(True, outcome="no_speech", busy=True)
    dev.led_scene["nospeech_anim"]["ttlSec"] = 0

    async def run():
        await em_leds.leds_turn_end(dev)
        await asyncio.sleep(0.05)
    asyncio.run(run())
    assert sent == [dev.led_scene["nospeech_anim"]]


def test_switching_it_on_paints_now_and_off_clears():
    import em_device_config
    dev, sent, _ = _device(False)

    async def send_control(msg):
        pass
    dev.send_control = send_control
    asyncio.run(em_device_config.apply_live_config("dev", dev, {"ledChristmas": True}))
    assert sent[-1] == em_scenes.CHRISTMAS_ANIM
    asyncio.run(em_device_config.apply_live_config("dev", dev, {"ledChristmas": False}))
    assert sent[-1] == {"pattern": "off"}


def dev_cue_keys():
    return ["no_speech", "tts_error", "silent_reply"]
