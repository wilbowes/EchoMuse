"""The forge's wake-end templates: the same bytes as the device reference, and
stamped where the Echo and the controller read them."""
import base64
import importlib.util
from pathlib import Path
import sys
import wave

import numpy as np
import onnx

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT / "oww_forge"), str(ROOT / "controller")]
import wakeend_templates as W
from model_metadata import publish_model
import em_wakeend


def _ref():
    spec = importlib.util.spec_from_file_location(
        "wakeend_ref", ROOT / "device/internal/wakeend/testdata/wakeend_ref.py")
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


def fake_mel(au):
    """Deterministic 32-bin frames from the audio (openWakeWord is not in this job)."""
    n = (len(au) - 512) // 160 + 1
    i = np.arange(n)[:, None] * 160 + np.arange(32)[None, :] * 7
    return np.log1p(np.abs(au[i]))


def _wav(p: Path, seed: int):
    rng = np.random.default_rng(seed)
    x = np.concatenate([np.zeros(1600), rng.normal(0, 3000, 9000 + seed * 400), np.zeros(1600)])
    with wave.open(str(p), "wb") as f:
        f.setnchannels(1); f.setsampwidth(2); f.setframerate(16000)
        f.writeframes(x.astype(np.int16).tobytes())


def test_same_bytes_as_the_device_reference(tmp_path, monkeypatch):
    wavs = []
    for k in range(5):
        _wav(tmp_path / f"{k}.wav", k)
        wavs.append(tmp_path / f"{k}.wav")
    ref = _ref()
    monkeypatch.setattr(ref, "mel", fake_mel)
    out = tmp_path / "ref.wakeend"
    rng = np.random.default_rng(7)
    ref.write(out, [ref.template(ref.load(str(p)), rng) for p in wavs])
    assert W.build(wavs, mel=fake_mel) == out.read_bytes()


def test_only_generated_clips_never_real_recordings(tmp_path):
    for sub, names in (("positive_test", ["0.wav", "real_1_0.wav"]), ("positive_train", ["google_a.wav", "1.wav"])):
        (tmp_path / sub).mkdir()
        for n in names:
            (tmp_path / sub / n).write_bytes(b"")
    got = [p.name for p in W.generated_clips(tmp_path)]
    assert got == ["0.wav", "1.wav", "google_a.wav"]


def test_published_model_carries_templates_the_controller_reads(tmp_path):
    wavs = []
    for k in range(3):
        _wav(tmp_path / f"{k}.wav", k)
        wavs.append(tmp_path / f"{k}.wav")
    t = W.build(wavs, mel=fake_mel)
    graph = onnx.helper.make_graph([onnx.helper.make_node("Identity", ["x"], ["y"])], "test",
        [onnx.helper.make_tensor_value_info("x", onnx.TensorProto.FLOAT, [1])],
        [onnx.helper.make_tensor_value_info("y", onnx.TensorProto.FLOAT, [1])])
    model = onnx.helper.make_model(graph, opset_imports=[onnx.helper.make_opsetid("", 17)], ir_version=9)
    onnx.save(model, tmp_path / "src.onnx")
    publish_model(tmp_path / "src.onnx", tmp_path / "out.onnx", {"target_phrase": ["hey x"]},
                  {W.KEY: base64.b64encode(t).decode()})
    assert em_wakeend.templates_in((tmp_path / "out.onnx").read_bytes()) == t
    assert W.KEY == em_wakeend.KEY.decode()
