"""
Wake-end templates inside wake word classifiers (em_wakeend).

The stamp must leave a model every ONNX reader still loads and scores
identically, the Echo's reader (device internal/wakeend/onnx.go) must find
the same bytes, and a stock classifier must reach an Echo stamped while a
forge model, or one with no templates, goes as it is.
"""

import base64
import os
from pathlib import Path

import pytest

import em_oww_assets as A
import em_wakeend as W

try:
    import numpy as np
    import onnx  # noqa: F401
    import onnxruntime as ort
    from onnx import TensorProto as T, helper
    HAVE_ORT = True
except ImportError:
    if os.environ.get("CI"):
        raise RuntimeError("onnx and onnxruntime are required under CI")
    HAVE_ORT = False
needs_ort = pytest.mark.skipif(not HAVE_ORT, reason="needs onnx and onnxruntime")

REPO = Path(__file__).resolve().parents[2]
FIXTURE = REPO / "device/internal/wakeend/testdata"


def _model() -> bytes:
    g = helper.make_graph([helper.make_node("ReduceMean", ["x"], ["y"], axes=[1, 2], keepdims=0)], "c",
                          [helper.make_tensor_value_info("x", T.FLOAT, [1, 16, 96])],
                          [helper.make_tensor_value_info("y", T.FLOAT, [1])])
    m = helper.make_model(g, opset_imports=[helper.make_opsetid("", 13)], ir_version=8)
    return m.SerializeToString()


def _tpl() -> bytes:
    return (FIXTURE / "fixture.wakeend").read_bytes()


@needs_ort
def test_a_stamped_model_loads_and_scores_unchanged():
    plain = _model()
    stamped = W.stamp(plain, _tpl())
    assert stamped.startswith(plain), "the stamp appends; the model's own bytes stay as they were"
    s = ort.InferenceSession(stamped)
    assert W.KEY.decode() in s.get_modelmeta().custom_metadata_map
    x = np.random.default_rng(0).normal(size=(1, 16, 96)).astype(np.float32)
    assert np.array_equal(s.run(None, {"x": x})[0], ort.InferenceSession(plain).run(None, {"x": x})[0])
    onnx.checker.check_model(onnx.load_from_string(stamped))
    meta = {p.key: p.value for p in onnx.load_from_string(stamped).metadata_props}
    assert base64.b64decode(meta[W.KEY.decode()]) == _tpl()


def test_reads_back_what_the_device_fixture_carries():
    """fixture.onnx is the file the Go reader is tested on: both ends agree."""
    assert W.templates_in((FIXTURE / "fixture.onnx").read_bytes()) == _tpl()


@needs_ort
def test_a_model_is_never_stamped_twice_and_junk_is_refused():
    stamped = W.stamp(_model(), _tpl())
    with pytest.raises(ValueError):
        W.stamp(stamped, _tpl())
    with pytest.raises(ValueError):
        W.stamp(_model(), b"not templates")
    assert W.templates_in(_model()) is None
    with pytest.raises(ValueError):
        W.templates_in(stamped[:-5])


def test_every_stock_model_has_templates():
    """A stock word without templates silently keeps the fixed lead."""
    for m in A.STOCK_MODELS:
        t = W.templates_for(m)
        assert t and t.startswith(b"EMWE"), m


@needs_ort
def test_stamped_source_caches_by_content(tmp_path):
    src = tmp_path / "hey_x.onnx"
    src.write_bytes(_model())
    tdir = tmp_path / "t"
    tdir.mkdir()
    (tdir / "hey_x.wakeend").write_bytes(_tpl())
    cache = tmp_path / "cache"
    a = W.stamped_source(src, "hey_x", cache, tdir)
    assert a.parent == cache and W.templates_in(a.read_bytes()) == _tpl()
    assert W.stamped_source(src, "hey_x", cache, tdir) == a, "same inputs, same file"
    # New templates: a new file, the old one gone, so the md5 moves and the sync re-pushes.
    (tdir / "hey_x.wakeend").write_bytes(_tpl()[:-1] + b"\x01")
    b = W.stamped_source(src, "hey_x", cache, tdir)
    assert b != a and not a.exists()
    # Already stamped (a forge model), or no templates: sent as it is.
    forge = tmp_path / "forge.onnx"
    forge.write_bytes(W.stamp(_model(), _tpl()))
    assert W.stamped_source(forge, "hey_x", cache, tdir) == forge
    assert W.stamped_source(src, "hey_y", cache, tdir) == src
    assert W.stamped_source(src, "hey_x", None, tdir) == src


def test_stamped_source_degrades_to_the_plain_model(tmp_path):
    src = tmp_path / "hey_x.onnx"
    src.write_bytes(b"\x0b")  # a group: not a model the walker accepts
    tdir = tmp_path / "t"
    tdir.mkdir()
    (tdir / "hey_x.wakeend").write_bytes(_tpl())
    assert W.stamped_source(src, "hey_x", tmp_path / "c", tdir) == src


def test_stock_classifiers_reach_the_echo_stamped(tmp_path, monkeypatch):
    res = A.openwakeword_resources()
    if res is None:
        pytest.skip("openwakeword not installed in this environment")
    monkeypatch.setenv("DB_PATH", str(tmp_path / "echomuse.db"))
    assets, _ = A.desired_assets(["hey_jarvis_v0.1"], resources=res)
    cls = {a.name: a for a in assets if a.kind == "classifier"}
    for m in A.STOCK_MODELS:
        a = cls[f"{m}.onnx"]
        assert a.source.parent == tmp_path / W.STAMPED_SUBDIR, m
        assert W.templates_in(a.source.read_bytes()) == W.templates_for(m), m
        assert a.md5 == A.md5_file(a.source)
