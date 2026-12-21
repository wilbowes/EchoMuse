"""The second wake word (#112), controller side: keys, bar, install, naming."""
from types import SimpleNamespace

import em_db
import em_device
import em_listen
import em_oww_metadata as metadata
import em_oww_models
import em_oww_sync
import em_shadow
import em_wake_bar as bar

SEED = em_db.DEFAULT_DEVICE_CONFIG["owwThreshold"]


def _device(model="hey_jarvis_v0.1", model2=""):
    d = em_device.Device.__new__(em_device.Device)
    d.oww_model, d.oww_model2 = model, model2
    return d


def test_defaults_are_one_word():
    assert em_db.DEFAULT_DEVICE_CONFIG["owwModel2"] == ""
    assert em_db.DEFAULT_DEVICE_CONFIG["owwThreshold2"] == SEED


def test_second_bar_resolves_like_the_first(monkeypatch):
    rec = {"/m/lk.onnx": 0.7}
    monkeypatch.setattr(metadata, "resolve",
                        lambda name: metadata.WakeWord("w", ("en",), rec.get(name)))
    cfg = {"owwModel": "hey_jarvis_v0.1", "owwThreshold": 0.3,
           "owwModel2": "/m/lk.onnx", "owwThreshold2": SEED}
    assert bar.effective(cfg, 1) == (0.7, bar.MODEL)
    assert bar.effective(cfg, 0) == (0.3, bar.SET)  # word 0's set bar is not word 1's
    out = bar.apply(cfg)
    assert (out["owwThreshold"], out["owwThreshold2"]) == (0.3, 0.7)
    assert bar.effective({**cfg, "owwThreshold2": 0.6}, 1) == (0.6, bar.SET)


def test_second_threshold_clamped_on_write():
    out = em_db._clamp_wake_threshold({"owwThreshold": 0.5, "owwThreshold2": 1.0}, "test")
    assert out == {"owwThreshold": 0.5, "owwThreshold2": em_db.OWW_THRESHOLD_MAX}


def test_second_model_is_wanted_on_the_echo(monkeypatch):
    cfgs = {"a": {"owwModel": "m1", "owwModel2": "m2"},
            "b": {"owwModel": "m1", "owwModel2": ""},
            "c": {"owwModel": "m1", "owwModel2": "m1"}}
    monkeypatch.setattr(em_oww_sync.db, "get_effective_device_config", lambda d: cfgs[d])
    assert em_oww_sync.wanted_models("a") == ["m1", "m2"]
    assert em_oww_sync.wanted_models("b") == ["m1"]
    assert em_oww_sync.wanted_models("c") == ["m1"]


def _live(model2="", mode="on"):
    return SimpleNamespace(oww_model="m1", oww_model2=model2, oww_shadow_capable=True,
                           oww_on_device=mode)


def test_new_second_word_held_until_installed():
    held, pending = em_oww_sync.hold_back_model(
        _live(), {"owwModel": "m1", "owwModel2": "m2"}, "owwModel2")
    assert held["owwModel2"] == "" and pending == "m2"
    # The first word is not touched by the second's hold.
    assert held["owwModel"] == "m1"


def test_clearing_the_second_word_goes_straight_through():
    cfg = {"owwModel": "m1", "owwModel2": ""}
    assert em_oww_sync.hold_back_model(_live("m2"), cfg, "owwModel2") == (cfg, None)


def test_second_word_not_held_when_scored_on_the_controller():
    cfg = {"owwModel": "m1", "owwModel2": "m2", "owwOnDevice": "off"}
    assert em_oww_sync.hold_back_model(_live(mode="off"), cfg, "owwModel2") == (cfg, None)


def test_wake_names_its_model():
    d = _device("m1", "/m/hey_robot.onnx")
    assert d.wake_model("/m/hey_robot.onnx") == "/m/hey_robot.onnx"
    assert d.wake_model("m1") == "m1"
    assert d.wake_model("") == "m1"          # older firmware names none
    assert d.wake_model("/m/other.onnx") == "m1"
    assert _device("m1", "").wake_model("") == "m1"


def test_parse_wake_carries_the_model():
    msg = {"type": "oww_wake", "score": 0.9, "threshold": 0.5, "ageMs": 80,
           "session": 3, "model": "/m/hey_robot.onnx"}
    assert em_listen.parse_wake(msg, 1.0)["model"] == "/m/hey_robot.onnx"


def test_pending_wake_carries_the_model():
    p = em_shadow.PendingWake()
    assert p.offer(0.9, 0.5, 80, model="/m/hey_robot.onnx")
    wake, _ = p.take()
    assert wake["model"] == "/m/hey_robot.onnx"


def test_phrase_is_the_word_that_fired(monkeypatch):
    monkeypatch.setattr(metadata, "resolve", lambda name: metadata.WakeWord("Hey Robot"))
    d = _device("hey_jarvis_v0.1", "/m/hey_robot.onnx")
    key2 = em_oww_models.prediction_key("/m/hey_robot.onnx")
    key1 = em_oww_models.prediction_key("hey_jarvis_v0.1")
    assert metadata.fired_phrase({"model": key2}, d, "Hey Jarvis") == "Hey Robot"
    assert metadata.fired_phrase({"model": key1}, d, "Hey Jarvis") == "Hey Jarvis"
    assert metadata.fired_phrase(None, d, "Hey Jarvis") == "Hey Jarvis"
    assert metadata.fired_phrase({"model": key2}, _device("hey_jarvis_v0.1"), "Hey Jarvis") == "Hey Jarvis"



def test_installing_the_second_word_says_so_and_leaves_ha_alone(monkeypatch):
    # The dashboard log names the word; only word 1 bounces HA (HA is told
    # about word 1 alone); the live mirror is the second word's.
    import asyncio
    logs, sent, bounced = [], [], []

    async def send(msg):
        sent.append(msg)

    async def push_log(dev, level, src, text):
        logs.append(text)

    async def ok(live, dev):
        return {"ok": True}

    async def bounce(*a):
        bounced.append(a)
    live = SimpleNamespace(send_control=send, oww_model="m1", oww_model2="")
    monkeypatch.setitem(em_oww_sync.em_state.devices, "dev", live)
    monkeypatch.setattr(em_oww_sync, "sync", ok)
    monkeypatch.setattr(em_oww_sync.em_events, "push_log", push_log)
    monkeypatch.setattr(em_oww_sync.em_esphome, "update_oww_model", bounce)
    monkeypatch.setattr(em_oww_sync.db, "get_effective_device_config",
                        lambda d: {"owwModel": "m1", "owwModel2": "m2"})
    asyncio.run(em_oww_sync.install_then_switch("dev", "m2", "owwModel2"))
    assert all("second wake word" in m.lower() for m in logs) and len(logs) == 2
    assert live.oww_model2 == "m2" and live.oww_model == "m1"
    assert sent[-1]["owwModel2"] == "m2" and not bounced

# ─── Controller-scored Echoes (owwOnDevice=off) ─────────────────────────────

def test_pick_word():
    import em_wake_model as wm
    p = {"one": 0.55, "two": 0.9}
    assert wm.pick_word(p, "one", "", 0.55, 0.5, 0.7) == (0.55, 0.5, "one")
    assert wm.pick_word(p, "one", "two", 0.55, 0.5, 0.7) == (0.9, 0.7, "two")   # further over
    assert wm.pick_word({"two": 0.6}, "one", "two", 0.1, 0.5, 0.7) == (0.1, 0.5, "one")  # under its bar
    assert wm.pick_word({"two": 0.75}, "one", "two", 0.9, 0.5, 0.7) == (0.9, 0.5, "one")
    assert wm.pick_word(p, "one", "one", 0.55, 0.5, 0.7) == (0.55, 0.5, "one")


def test_both_bars_lower_while_our_speaker_plays(monkeypatch):
    import em_wake_listen
    monkeypatch.setattr(em_wake_listen.em_player, "is_playing", lambda d: False)
    d = SimpleNamespace(device_id="x", barge_in_enabled=True, barge_threshold=0.25,
                        oww_threshold=0.5, oww_threshold2=0.7)
    assert em_wake_listen._bars(d, False) == (0.5, 0.7)
    assert em_wake_listen._bars(d, True) == (0.25, 0.25)
    monkeypatch.setattr(em_wake_listen.em_player, "is_playing", lambda d: True)
    assert em_wake_listen._bars(d, False) == (0.25, 0.25)
    d.barge_in_enabled = False
    assert em_wake_listen._bars(d, False) == (0.5, 0.7)


# ── the pair itself (#112): never one model twice, never one phrase twice ──

import _sources
import em_device_config as dc

_V = "/nonexistent/oww_models/Hey_Verona.onnx"      # no file: resolve() falls
_V7 = "/nonexistent/oww_models/Hey_Verona_v7.onnx"  # back to the stem's name


def test_one_model_in_both_slots_is_refused():
    assert "same model" in dc.validate_wake_words(
        {"owwModel": "hey_mycroft_v0.1", "owwModel2": "hey_mycroft_v0.1"}, {})


def test_two_models_saying_one_phrase_are_refused():
    err = dc.validate_wake_words({"owwModel": _V, "owwModel2": _V7}, {})
    assert err and "Hey Verona" in err


def test_word_one_moved_onto_word_two_is_refused():
    stored = {"owwModel": _V, "owwModel2": "hey_mycroft_v0.1"}
    assert dc.validate_wake_words({"owwModel": "hey_mycroft_v0.1"}, stored)


def test_a_different_phrase_or_no_second_word_is_fine():
    assert dc.validate_wake_words({"owwModel": _V, "owwModel2": "hey_mycroft_v0.1"}, {}) is None
    assert dc.validate_wake_words({"owwModel": _V, "owwModel2": ""}, {}) is None
    assert dc.validate_wake_words({"owwThreshold": 0.4}, {"owwModel": _V}) is None


def test_a_stored_pair_the_write_leaves_alone_is_not_judged():
    stored = {"owwModel": _V, "owwModel2": _V7}
    assert dc.validate_wake_words({**stored, "owwThreshold": 0.4}, stored) is None


def test_both_write_paths_check_the_pair():
    for handler in ("_post_global_config", "_post_device_config"):
        body = _sources.code_only(_sources.def_source(handler))
        assert "validate_wake_words(" in body, handler
