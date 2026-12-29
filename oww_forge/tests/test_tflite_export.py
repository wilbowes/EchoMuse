"""TFLite copy of a forge model (#1298).

The .json is Linux Voice Assistant's model description, written from its
parser (linux_voice_assistant/wake_word/wake_word.py): `type` must be the
enum value "openWakeWord", `wake_word` and `model` are required, `model` is
resolved beside the .json, and the cutoff is read from the object named
after the type, default 0.7. The forge side: export is best effort (the ONNX
model is what EchoMuse uses), a stale pair never outlives a new model, and
the pair follows the model through rename and delete.

The conversion itself needs TensorFlow, which only the image's /opt/tflite
venv has; that test skips anywhere else.
"""
import json
import re
import subprocess
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

FORGE_DIR = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(FORGE_DIR))
import forge  # noqa: E402
import tflite_export  # noqa: E402

CONFIG = {"target_phrase": ["hey verona", "hey veronah"], "language": "de-DE"}


# ---------------------------------------------------------------- the .json

def test_description_has_what_lva_requires():
    d = tflite_export.lva_description("Hey Verona", " hey verona ", "en", None)
    assert d == {"type": "openWakeWord", "wake_word": "hey verona",
                 "model": "Hey Verona.tflite", "trained_languages": ["en"]}
    # No cutoff key at all without a recommended threshold: the app's own
    # default (0.7) applies, rather than one we made up.
    assert "openWakeWord" not in d


def test_cutoff_is_nested_under_the_type_name():
    d = tflite_export.lva_description("x", "x", "en", 0.35)
    assert d["openWakeWord"] == {"probability_cutoff": 0.35}


def test_language_is_the_primary_subtag():
    assert tflite_export.lva_description("x", "x", "de-DE", None)["trained_languages"] == ["de"]


@pytest.mark.parametrize("bad", [0, 1, -0.1, 1.5, float("nan"), float("inf"), True])
def test_cutoff_out_of_range_is_refused(bad):
    with pytest.raises(ValueError):
        tflite_export.lva_description("x", "x", "en", bad)


def test_empty_wake_word_is_refused():
    with pytest.raises(ValueError):
        tflite_export.lva_description("x", "  ", "en", None)


# ---------------------------------------------------------------- op list

def _graph(*ops):
    onnx = pytest.importorskip("onnx")
    h = onnx.helper
    nodes = [h.make_node(op, ["x"], [f"y{i}"]) for i, op in enumerate(ops)]
    return h.make_graph(nodes, "g", [h.make_tensor_value_info("x", onnx.TensorProto.FLOAT, [1, 16, 96])],
                        [h.make_tensor_value_info(f"y{len(ops) - 1}", onnx.TensorProto.FLOAT, [1, 1])])


def test_forge_classifier_ops_are_all_handled():
    assert tflite_export.unsupported_ops(_graph("Flatten", "Gemm", "ReduceMean", "Relu", "Sigmoid")) == []


def test_an_unknown_op_is_named_not_guessed():
    assert tflite_export.unsupported_ops(_graph("Flatten", "Conv", "LSTM")) == ["Conv", "LSTM"]


def test_conversion_matches_onnx_on_a_real_model(tmp_path):
    pytest.importorskip("tensorflow")
    pytest.importorskip("onnxruntime")
    models = sorted((FORGE_DIR / "data" / "models").glob("*.onnx"))
    if not models:
        pytest.skip("no trained forge model on this machine")
    src = tmp_path / models[0].name
    src.write_bytes(models[0].read_bytes())
    out = tflite_export.export(src, "hey test", "en", 0.5)
    assert out.read_bytes()[4:8] == b"TFL3"  # flatbuffer file identifier
    assert json.loads(src.with_suffix(".json").read_text())["model"] == out.name


# ---------------------------------------------------------------- forge side

@pytest.fixture
def models(tmp_path, monkeypatch):
    m = tmp_path / "models"
    m.mkdir()
    monkeypatch.setattr(forge, "MODELS", m)
    (m / "hey_verona.onnx").write_bytes(b"onnx")
    return m


def test_no_tensorflow_venv_leaves_the_onnx_and_clears_a_stale_pair(models, monkeypatch):
    monkeypatch.setattr(forge, "TFLITE_PYTHON", str(models / "nope" / "python"))
    (models / "hey_verona.tflite").write_bytes(b"old")
    (models / "hey_verona.json").write_text("{}")
    assert forge.export_tflite("hey_verona", CONFIG) is False
    assert (models / "hey_verona.onnx").read_bytes() == b"onnx"
    assert not (models / "hey_verona.tflite").exists()
    assert not (models / "hey_verona.json").exists()


def test_export_runs_the_converter_in_its_own_venv(models, monkeypatch):
    calls = []
    monkeypatch.setattr(forge, "TFLITE_PYTHON", sys.executable)
    monkeypatch.setattr(subprocess, "run", lambda cmd, **kw: calls.append(cmd) or SimpleNamespace(
        returncode=0, stdout="tflite ready: x (206 kB)\n", stderr=""))
    assert forge.export_tflite("hey_verona", {**CONFIG, "recommended_threshold": 0.4}) is True
    cmd = calls[0]
    assert cmd[:2] == [sys.executable, "-I"] and cmd[2].endswith("tflite_export.py")
    assert cmd[3] == str(models / "hey_verona.onnx")
    assert cmd[cmd.index("--wake-word") + 1] == "hey verona"
    assert cmd[cmd.index("--language") + 1] == "de-DE"
    assert cmd[cmd.index("--cutoff") + 1] == "0.4"


def test_no_cutoff_flag_without_a_recommended_threshold(models, monkeypatch):
    calls = []
    monkeypatch.setattr(forge, "TFLITE_PYTHON", sys.executable)
    monkeypatch.setattr(subprocess, "run", lambda cmd, **kw: calls.append(cmd) or SimpleNamespace(
        returncode=0, stdout="", stderr=""))
    forge.export_tflite("hey_verona", CONFIG)
    assert "--cutoff" not in calls[0]


def test_a_failed_conversion_is_a_warning_not_a_failed_build(models, monkeypatch, capsys):
    monkeypatch.setattr(forge, "TFLITE_PYTHON", sys.executable)
    monkeypatch.setattr(subprocess, "run", lambda cmd, **kw: SimpleNamespace(
        returncode=1, stdout="", stderr="tflite export failed: ops this converter does not handle: Conv"))
    assert forge.export_tflite("hey_verona", CONFIG) is False
    out = capsys.readouterr()
    assert "Conv" in out.out + out.err
    assert (models / "hey_verona.onnx").exists()


def test_rename_moves_the_pair_and_rewrites_the_model_field(models):
    (models / "hey_verona.tflite").write_bytes(b"tfl")
    (models / "hey_verona.json").write_text(json.dumps(
        {"type": "openWakeWord", "wake_word": "hey verona", "model": "hey_verona.tflite"}))
    forge.rename_tflite("hey_verona", "Verona")
    assert not (models / "hey_verona.tflite").exists() and not (models / "hey_verona.json").exists()
    assert (models / "Verona.tflite").read_bytes() == b"tfl"
    d = json.loads((models / "Verona.json").read_text())
    assert d["model"] == "Verona.tflite" and d["wake_word"] == "hey verona"


def test_the_image_ships_the_converter_and_its_venv():
    # Run as a subprocess, so the import-following check in
    # test_image_contents cannot see it.
    text = (FORGE_DIR / "Dockerfile").read_text()
    copied = {n for line in re.findall(r"^COPY (.+) /opt/forge/\s*$", text, re.M) for n in line.split()}
    assert "tflite_export.py" in copied
    assert "python -m venv /opt/tflite" in text
    assert forge.TFLITE_PYTHON == "/opt/tflite/bin/python" or "FORGE_TFLITE_PYTHON" in forge.os.environ


@pytest.mark.parametrize("bad", ["../x", "../../etc/passwd", "a/b", "/abs"])
def test_model_path_refuses_anything_outside_models(models, bad):
    # aiohttp decodes %2F after routing, so a URL {name} can carry these.
    with pytest.raises(ValueError):
        forge.model_path(bad, ".tflite")


def test_model_path_is_the_file_in_models(models):
    assert forge.model_path("Hey Verona", ".json") == models / "Hey Verona.json"


def test_rename_refuses_a_traversing_old_name_before_moving_anything(models, tmp_path, monkeypatch):
    ww = tmp_path / "wakewords"
    (ww / "w").mkdir(parents=True)
    (ww / "w" / "config.yml").write_text("model_name: \"w\"\n")
    monkeypatch.setattr(forge, "WAKEWORDS", ww / "sub")
    with pytest.raises(ValueError):
        forge.rename_wakeword("../w", "moved")
    assert (ww / "w" / "config.yml").exists()


def test_web_refuses_an_encoded_slash_in_a_name_on_every_route(models, monkeypatch):
    aiohttp_test = pytest.importorskip("aiohttp.test_utils")
    import asyncio
    import forge_web
    outside = models.parent / "secret.json"
    outside.write_text("{}")

    async def run():
        client = aiohttp_test.TestClient(aiohttp_test.TestServer(forge_web.make_app()))
        await client.start_server()
        try:
            return {f"{m} {p}": (await client.request(m, p)).status
                    for m, p in ROUTES}
        finally:
            await client.close()

    ROUTES = [("GET", f"/api/models/..%2Fsecret{e}") for e in (".onnx", ".tflite", ".json")] + [
        ("DELETE", "/api/wakewords/..%2Fx"), ("PATCH", "/api/wakewords/..%2Fx")] + [
        ("POST", f"/api/wakewords/..%2Fx/{a}")
        for a in ("build", "google-tts", "piper-voices", "test", "samples", "rename")]
    got = asyncio.run(run())
    assert {r: s for r, s in got.items() if s != 400} == {} and outside.exists()
