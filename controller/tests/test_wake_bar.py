"""em_wake_bar: which threshold an Echo is sent for its wake model (#112)."""
import pytest

import em_db
import em_oww_metadata as metadata
import em_wake_bar as bar

SEED = em_db.DEFAULT_DEVICE_CONFIG["owwThreshold"]


@pytest.fixture
def recommends(monkeypatch):
    """Make a model name resolve with the given recommended bar."""
    table = {}
    monkeypatch.setattr(metadata, "resolve",
                        lambda name: metadata.WakeWord("w", ("en",), table.get(name)))
    return table


def test_seed_is_half():
    # The "never set" reading below depends on it; a new seed needs a migration story.
    assert SEED == 0.5


def test_model_recommendation_replaces_the_seed(recommends):
    recommends["/m/lk.onnx"] = 0.7
    assert bar.effective({"owwModel": "/m/lk.onnx", "owwThreshold": SEED}) == (0.7, bar.MODEL)
    assert bar.effective({"owwModel": "/m/lk.onnx"}) == (0.7, bar.MODEL)


def test_a_set_bar_beats_the_model(recommends):
    # 41C8's 0.3, per Echo or fleet: scoping has already resolved it into config.
    recommends["/m/lk.onnx"] = 0.7
    assert bar.effective({"owwModel": "/m/lk.onnx", "owwThreshold": 0.3}) == (0.3, bar.SET)


def test_no_recommendation_keeps_the_stored_bar(recommends):
    assert bar.effective({"owwModel": "/m/forge.onnx", "owwThreshold": SEED}) == (SEED, bar.DEFAULT)
    assert bar.effective({"owwModel": "hey_jarvis_v0.1"}) == (SEED, bar.DEFAULT)
    assert bar.effective({}) == (SEED, bar.DEFAULT)


def test_recommendation_is_capped(recommends):
    recommends["/m/x.onnx"] = 0.99
    assert bar.effective({"owwModel": "/m/x.onnx"}) == (em_db.OWW_THRESHOLD_MAX, bar.MODEL)


def test_wrong_typed_stored_bar_reads_as_unset(recommends):
    recommends["/m/lk.onnx"] = 0.7
    assert bar.effective({"owwModel": "/m/lk.onnx", "owwThreshold": "high"}) == (0.7, bar.MODEL)


def test_apply_rewrites_only_the_bar(recommends):
    recommends["/m/lk.onnx"] = 0.7
    cfg = {"owwModel": "/m/lk.onnx", "owwThreshold": SEED, "micGainDb": 24}
    assert bar.apply(cfg) == {**cfg, "owwThreshold": 0.7}
    assert cfg["owwThreshold"] == SEED  # not mutated: the stored config stays as saved
    assert bar.apply({"micGainDb": 24}) == {"micGainDb": 24}  # partial pushes untouched


@pytest.mark.parametrize("value,expected", [
    ("0.7", 0.7), (0.65, 0.65), ("0", None), ("1", None), ("1.5", None),
    ("-0.2", None), ("nan", None), ("inf", None), ("", None), (None, None), ([], None),
])
def test_recommended_threshold_parsing(value, expected):
    got = metadata.from_metadata("/m/x.onnx", {"recommended_threshold": value})
    assert got.recommended_threshold == expected


def test_forge_writes_what_the_controller_reads(tmp_path):
    # The forge's own writer, through a real ONNX file, to the controller's reader.
    onnx = pytest.importorskip("onnx")
    import sys
    from pathlib import Path
    sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "oww_forge"))
    try:
        import model_metadata
    finally:
        sys.path.pop(0)
    from onnx import TensorProto, helper
    graph = helper.make_graph(
        [helper.make_node("Identity", ["x"], ["y"])], "g",
        [helper.make_tensor_value_info("x", TensorProto.FLOAT, [1, 16, 96])],
        [helper.make_tensor_value_info("y", TensorProto.FLOAT, [1, 16, 96])])
    model = helper.make_model(graph, opset_imports=[helper.make_opsetid("", 13)])
    model.ir_version = 8
    meta = model_metadata.training_metadata(
        {"target_phrase": ["hey robot"], "recommended_threshold": 0.7})
    for k, v in meta.items():
        model.metadata_props.add(key=k, value=v)
    path = tmp_path / "hey_robot.onnx"
    onnx.save(model, str(path))
    pytest.importorskip("onnxruntime")
    assert metadata.resolve(str(path)).recommended_threshold == 0.7
    assert bar.effective({"owwModel": str(path)}) == (0.7, bar.MODEL)


def test_every_full_config_send_resolves_the_bar():
    # A full-config send that skips em_wake_bar ships the seed 0.5 to a model
    # that wants 0.7: the Echo goes deaf or trigger-happy and nothing says so.
    # Found by AST: a {"type": "config", **x} literal whose x does not call
    # em_wake_bar. The allowed three resolve the bar on the line before.
    import ast
    import _sources
    offenders = set()
    for path in _sources.MODULES:
        for node in ast.walk(_sources.tree(path)):
            if not isinstance(node, ast.Dict):
                continue
            keyed = {k.value: v for k, v in zip(node.keys, node.values)
                     if isinstance(k, ast.Constant)}
            if getattr(keyed.get("type"), "value", None) != "config":
                continue
            for k, v in zip(node.keys, node.values):
                if k is None and "em_wake_bar" not in ast.unparse(v):
                    offenders.add((path.stem, ast.unparse(v)))
    allowed = {("em_controller", "config"), ("em_device_config", "effective"),
               ("em_device", "kwargs")}
    assert offenders <= allowed, offenders


def test_a_dashboard_save_sends_the_models_bar(recommends, monkeypatch):
    # Through the real save path: the Echo gets 0.7 and the controller-side
    # wake path mirrors the same bar.
    import asyncio
    from types import SimpleNamespace
    import em_device_config
    recommends["/m/lk.onnx"] = 0.7
    sent = []

    async def send(msg):
        sent.append(msg)

    async def noop(*a, **k):
        return None
    monkeypatch.setattr(em_device_config.em_esphome, "update_oww_model", noop)
    live = SimpleNamespace(send_control=send, oww_model="/m/lk.onnx", oww_on_device="on",
                           oww_shadow_capable=True, oww_threshold=None,
                           led_anim_capable=False, led_scene={})
    asyncio.run(em_device_config.apply_live_config(
        "dev", live, {"owwModel": "/m/lk.onnx", "owwThreshold": SEED}))
    assert sent[-1]["owwThreshold"] == 0.7
    assert live.oww_threshold == 0.7


def test_dashboard_mirror_agrees(recommends):
    # The form shows wakeBar(); the Echo gets em_wake_bar. They must agree, or
    # the slider shows one bar while the Echo applies another.
    import json
    import re
    import shutil
    import subprocess
    from pathlib import Path
    node = shutil.which("node")
    if not node:
        pytest.skip("node not installed")
    jsx = (Path(__file__).resolve().parents[1] / "static" / "dashboard.jsx").read_text()
    m = re.search(r"^const WAKE_SEED.*?^function wakeBar\(.*?^}\n", jsx, re.S | re.M)
    assert m, "wakeBar not found in dashboard.jsx"
    recommends["/m/lk.onnx"] = 0.7
    recommends["/m/hi.onnx"] = 0.99
    models = [{"path": "/m/lk.onnx", "recommended_threshold": 0.7},
              {"path": "/m/hi.onnx", "recommended_threshold": 0.99},
              {"path": "/m/forge.onnx", "recommended_threshold": None}]
    cases = [({"owwModel": mod, **({} if t is None else {"owwThreshold": t})}, 0)
             for mod in ("/m/lk.onnx", "/m/hi.onnx", "/m/forge.onnx", "hey_jarvis_v0.1")
             for t in (None, SEED, 0.3, 0.7)]
    # The second word (#112) resolves its own keys; word 1's are set against it.
    cases += [({"owwModel": "/m/forge.onnx", "owwThreshold": 0.3, "owwModel2": mod,
                **({} if t is None else {"owwThreshold2": t})}, 1)
              for mod in ("/m/lk.onnx", "/m/forge.onnx", "") for t in (None, SEED, 0.6)]
    script = m.group(0) + f"""
const models = {json.dumps(models)};
console.log(JSON.stringify({json.dumps(cases)}.map(([c, w]) => {{ const b = wakeBar(c, models, w); return [b.value, b.source]; }})));
"""
    out = subprocess.run([node, "-e", script], capture_output=True, text=True, check=True).stdout
    assert json.loads(out) == [list(bar.effective(c, w)) for c, w in cases]


def test_model_list_carries_each_models_bar(tmp_path, monkeypatch, recommends):
    import asyncio
    import json
    import em_oww_models
    import em_routes_oww
    from aiohttp.test_utils import make_mocked_request
    (tmp_path / "lk.onnx").write_bytes(b"x")
    (tmp_path / "forge.onnx").write_bytes(b"x")
    monkeypatch.setattr(em_oww_models, "models_dir", lambda: tmp_path)
    recommends[str((tmp_path / "lk.onnx").resolve())] = 0.7
    handler = getattr(em_routes_oww._get_oww_models, "__wrapped__", em_routes_oww._get_oww_models)
    resp = asyncio.run(handler(make_mocked_request("GET", "/api/oww_models")))
    got = {m["file"]: m["recommended_threshold"] for m in json.loads(resp.text)["models"]}
    assert got == {"lk.onnx": 0.7, "forge.onnx": None}
