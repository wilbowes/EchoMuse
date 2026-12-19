"""
#512: a new OWWModel was built on every device reconnect and never freed.

A fresh Device object is created per connection, so a model cached on the
Device is discarded and rebuilt each reconnect — three ONNX sessions, tens of
MB, per reconnect, none freed. On a flaky link that leaked ~1 GB in 2.8 days
(34 reconnects → 34 models). The fix caches models module-side, keyed by
device_id, reused across reconnects.

The wake cache tests use a fake constructor so they need no trained models.
"""

import collections
import os
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch
from pathlib import Path

import _sources
import em_state
import em_oww_models
import em_wake_model
import em_listen

CONTROLLER = Path(__file__).resolve().parents[1]


def _controller_src() -> str:
    return _sources.all_source()


def _listener_src() -> str:
    return _sources.def_source("_stream_listen")


def test_wake_and_barge_have_separate_module_caches():
    assert isinstance(em_state.oww_models, dict)
    assert em_state.oww_models is not em_state.oww_barge_models, \
        "wake and barge models need separate module-level caches"


def test_forget_drops_both_slots_and_only_that_device():
    em_state.oww_models.update(a=("m", False, object()), b=("m", False, object()))
    em_state.oww_barge_models.update(a=("m", object()), b=("m", object()))
    try:
        assert em_state.forget_oww_models("a") is True
        assert "a" not in em_state.oww_models
        assert "a" not in em_state.oww_barge_models
        assert "b" in em_state.oww_models and "b" in em_state.oww_barge_models
        assert em_state.forget_oww_models("never-seen") is False   # nothing to free
    finally:
        em_state.oww_models.clear()
        em_state.oww_barge_models.clear()


def test_caches_are_keyed_by_device_id_alone():
    # Keying by (device_id, model_name[, speex]) would leave a renamed wake
    # word's old model cached for the process's life — a smaller version of
    # the leak this fixes. The store/lookup must use device_id alone.
    src = _controller_src()
    for store in ("em_state.oww_models[device.device_id] =",
                  "em_state.oww_barge_models[device.device_id] ="):
        assert store in src, f"expected a device_id-keyed write: {store}"


def test_wake_listener_acquires_from_cache_not_a_bare_constructor():
    # The whole bug was `OWWModel(...)` inline in the listener. Both the initial
    # load and the reload path must go through the cache helper instead.
    listener = _listener_src()
    assert "em_wake_model.acquire_wake_model(" in listener, \
        "the listener must acquire its model from the cache"
    for ctor in ("OWWModel(", "em_oww_models.model_class()("):
        assert ctor not in listener, \
            "the listener must not construct a model directly — that is the leak"


def test_reused_model_is_reset_but_a_fresh_one_is_not():
    # openwakeword's reset() re-seeds the feature buffer with random-noise
    # embeddings exactly as the constructor does, so a reused model must be
    # reset to equal a fresh build — but a freshly built one must NOT be, or
    # the un-warmed WarmupGate beside it would be wrong.
    src = _controller_src()
    acq = src.index("async def acquire_wake_model")
    body = src[acq:src.index("async def ", acq + 1)]
    hit = body.index("reset_model(model)")
    build = body.index("em_oww_models.model_class()(")
    assert hit < build, \
        "the cache hit must reset() before the miss path builds a new model"


def test_reset_never_runs_on_the_event_loop():
    # reset() embeds 4s of noise: ~400ms on the HA host, which stalled every
    # Echo's audio and control plane on each controller-scored wake. Every
    # reset goes through the executor helper.
    src = _controller_src()
    assert src.count("run_in_executor(None, model.reset)") == 1
    assert ".reset()\n" not in "".join(
        line + "\n" for line in src.splitlines()
        if "model" in line and not line.lstrip().startswith("#")
        and "warmup" not in line)


def test_wake_routing_is_not_held_behind_the_reset():
    # Frames that arrive while the reset runs must already route to the turn;
    # awaiting it before oww_paused.set() drains the start of the command.
    listener = _listener_src()
    start = listener.index("model_reset = em_wake_model.reset_model(model)")
    route = listener.index("device.oww_paused.set()", start)
    assert "await model_reset" not in listener[start:route]


def test_superseded_listener_stands_down_before_scoring():
    # The model is shared via the cache, so on a reconnect the old listener
    # must not score into it alongside the new one. Only the listener still in
    # em_state.devices may run; a superseded one returns at the top of the loop, before
    # the frame fetch and predict below it.
    listener = _listener_src()
    guard = listener.index("if em_state.devices.get(device.device_id) is not device:")
    predict = listener.index("model.predict")
    assert guard < predict, \
        "the staleness guard must sit above the predict call"
    # It must actually stop the loop, not just log.
    after = listener[guard:predict]
    assert "return" in after.split("\n", 3)[1], \
        "a superseded listener must return, not fall through to scoring"


def test_delete_device_evicts_the_cached_models():
    # A deleted device must not keep its models for the life of the process.
    body = _sources.def_source("_delete_device")
    assert "em_state.forget_oww_models(" in body, \
        "_delete_device must evict the device's cached OWW models"


def test_barge_watcher_uses_the_cache():
    watcher = _sources.def_source("barge_watcher")
    assert "em_wake_model.acquire_barge_model(" in watcher, \
        "the barge watcher must acquire its model from the cache"
    assert "OWWModel(" not in watcher, \
        "the barge watcher must not construct OWWModel directly"


def test_a_device_that_goes_private_releases_its_models():
    """Nothing on the controller scores an Echo that listens privately, so
    holding its models is tens of MB for nothing; on a Pi with every Echo on
    its own wake word that is most of the controller's memory. They were kept
    until the device was deleted."""
    import asyncio
    import types

    import em_private_listen
    import em_wake_listen

    dev = types.SimpleNamespace(device_id="d1", private_listening=True, mic_capable=True,
                                listen_view=em_listen.ListenView(em_listen.STATE_LOCAL, False))
    seen = {}

    async def fake_private(d):
        seen["wake"] = "d1" in em_state.oww_models
        seen["barge"] = "d1" in em_state.oww_barge_models
        em_state.devices.pop("d1", None)        # ends the listener's loop

    em_state.devices["d1"] = dev
    em_state.oww_models["d1"] = ("m", False, object())
    em_state.oww_barge_models["d1"] = ("m", object())
    real = em_private_listen.private_listen
    em_private_listen.private_listen = fake_private
    try:
        asyncio.run(em_wake_listen.wake_word_listener(dev))
    finally:
        em_private_listen.private_listen = real
        em_state.devices.pop("d1", None)
        em_state.oww_models.clear()
        em_state.oww_barge_models.clear()
    assert seen == {"wake": False, "barge": False}


def test_the_live_count_holds_nothing_alive():
    """live_oww_models is how a release says whether anything outlived it;
    being weak, it must not itself keep a model alive."""
    import gc

    class FakeModel:
        pass

    m = FakeModel()
    em_state.live_oww_models.add(m)
    before = len(em_state.live_oww_models)
    del m
    gc.collect()
    assert len(em_state.live_oww_models) == before - 1


class WakeVerifierTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        directory = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.dict(os.environ, DB_PATH=str(directory / 'db')))
        os.environ.pop('OWW_VERIFIER_THRESHOLD', None)
        self.enterContext(patch.object(em_state, 'oww_models', {}))
        self.device = SimpleNamespace(device_id='echo')
        model = em_oww_models.models_dir() / 'hey.clara.onnx'
        model.parent.mkdir()
        model.touch()
        self.name = str(model)
        self.sidecar = model.with_suffix('.verifier.pkl')
        self.calls = []
        calls = self.calls

        class FakeModel:
            def __init__(self, **kwargs):
                calls.append(kwargs)
                for path in kwargs.get('custom_verifier_models', {}).values():
                    if Path(path).read_bytes() == b'bad':
                        raise ValueError('broken verifier')
                self.resets = 0
                self.preprocessor = SimpleNamespace(raw_data_buffer=collections.deque())

            def reset(self):
                self.resets += 1
                self.preprocessor.raw_data_buffer = collections.deque()

        self.enterContext(patch.object(em_oww_models, 'model_class', return_value=FakeModel))

    async def acquire(self):
        return await em_wake_model.acquire_wake_model(self.device, self.name, True)

    async def test_install_replace_remove(self):
        for name in ('hey_jarvis', self.name):
            plain = await em_wake_model.acquire_wake_model(self.device, name, True)
            base = dict(wakeword_models=[name], enable_speex_noise_suppression=True)
            assert self.calls[-1] == base
        self.sidecar.touch()
        verified = await self.acquire()
        assert verified is not plain and verified.resets == 0
        assert verified in em_state.live_oww_models
        assert self.calls[-1] == dict(base, custom_verifier_models={'hey.clara': str(self.sidecar)},
                                      custom_verifier_threshold=0.3)
        assert await self.acquire() is verified and verified.resets == 1
        assert verified.preprocessor.raw_data_buffer.maxlen == em_wake_model._OWW_RAW_BUFFER_KEEP
        replacement = self.sidecar.with_suffix('.new')
        replacement.touch()
        stamp = self.sidecar.stat().st_mtime_ns
        os.utime(replacement, ns=(stamp, stamp))
        replacement.replace(self.sidecar)
        updated = await self.acquire()
        assert updated is not verified
        self.sidecar.unlink()
        assert await self.acquire() is not updated
        assert self.calls[-1] == base
        assert list(em_state.oww_models) == ['echo']

    async def test_threshold_changes(self):
        self.sidecar.touch()
        for value in ('0', '0.65', '1'):
            os.environ['OWW_VERIFIER_THRESHOLD'] = value
            await self.acquire()
            assert self.calls[-1]['custom_verifier_threshold'] == float(value)
        for invalid in ('nan', 'inf', '-0.1', '1.1', 'invalid'):
            os.environ['OWW_VERIFIER_THRESHOLD'] = invalid
            with self.assertLogs('echomuse', 'WARNING'):
                await self.acquire()
            assert self.calls[-1]['custom_verifier_threshold'] == 0.3
        assert len(self.calls) == 4

    async def test_failed_verifier_cached_until_replaced(self):
        self.sidecar.write_bytes(b'bad')
        with self.assertLogs('echomuse', 'WARNING') as logs:
            fallback = await self.acquire()
        assert str(self.sidecar) in logs.output[0]
        assert self.calls[-1] == dict(wakeword_models=[self.name], enable_speex_noise_suppression=True)
        assert await self.acquire() is fallback and len(self.calls) == 2
        self.sidecar.write_bytes(b'fixed')
        assert await self.acquire() is not fallback
        assert 'custom_verifier_models' in self.calls[-1]

    async def test_base_failure_propagates(self):
        self.sidecar.touch()
        with patch.object(em_oww_models, 'model_class') as factory:
            factory.return_value.side_effect = ValueError('broken wake model')
            with self.assertLogs('echomuse', 'WARNING'), self.assertRaisesRegex(ValueError, 'broken wake model'):
                await self.acquire()
            assert factory.return_value.call_count == 2
            assert not em_state.oww_models
