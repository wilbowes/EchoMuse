"""
TFLite copy of a finished forge model, for assistants that load openWakeWord
models as .tflite (#1298; Linux Voice Assistant / the Assist Satellite app).

Runs in its own venv (/opt/tflite in the image) because TensorFlow wants a
numpy and protobuf the training pins cannot take; forge.py calls it as a
subprocess and never imports it. Only the classifier is converted: the
melspectrogram and embedding models are openWakeWord's own and every
consumer already ships them.

The ONNX graph is rebuilt op by op in TensorFlow and converted from that
(no onnx_tf/onnx2tf: both pull far more than this needs, and the forge
classifier only uses the handful of ops below). An op outside that list is
refused rather than guessed at. The result is then scored against the ONNX
model on generated [1, 16, 96] inputs and refused unless every score agrees
within TOLERANCE, so a file that is written is a file that scores the same.

Writes, atomically, beside each other:
  <stem>.tflite  the classifier, input [1, 16, 96] float32, output [1, 1]
  <stem>.json    Linux Voice Assistant's model description: type, wake_word,
                 model, trained_languages, and openWakeWord.probability_cutoff
                 only when the training config set recommended_threshold (the
                 app's own default is 0.7)
"""
from __future__ import annotations

import argparse
import json
import math
import os
import sys
import tempfile
from pathlib import Path

INPUT_SHAPE = (1, 16, 96)
# 2026-12-02 prototype, 8 forge models x 2000 inputs: worst 3.3e-6.
TOLERANCE = 1e-4
CHECK_INPUTS = 500
OPS = {"Constant", "Flatten", "Gemm", "ReduceMean", "Sub", "Pow", "Add",
       "Div", "Mul", "Sqrt", "Relu", "Sigmoid"}


def lva_description(stem: str, wake_word: str, language: str,
                    cutoff: float | None) -> dict:
    """The .json Linux Voice Assistant reads beside an openWakeWord model
    (linux_voice_assistant/wake_word/wake_word.py: `type`, `wake_word` and
    `model` required; `trained_languages` and `openWakeWord` optional)."""
    if not wake_word.strip():
        raise ValueError("wake_word must not be empty")
    desc = {
        "type": "openWakeWord",
        "wake_word": wake_word.strip(),
        "model": f"{stem}.tflite",
        "trained_languages": [language.split("-")[0].lower()] if language else [],
    }
    if cutoff is not None:
        if isinstance(cutoff, bool) or not math.isfinite(cutoff) or not 0 < cutoff < 1:
            raise ValueError("probability cutoff must be between 0 and 1")
        desc["openWakeWord"] = {"probability_cutoff": round(float(cutoff), 4)}
    return desc


def unsupported_ops(graph) -> list[str]:
    return sorted({n.op_type for n in graph.node} - OPS)


def _convert(onnx_path: Path) -> bytes:
    import onnx
    from onnx import numpy_helper
    import tensorflow as tf

    graph = onnx.load(str(onnx_path)).graph
    bad = unsupported_ops(graph)
    if bad:
        raise ValueError(f"ops this converter does not handle: {', '.join(bad)}")
    weights = {i.name: numpy_helper.to_array(i) for i in graph.initializer}
    inputs = [i.name for i in graph.input if i.name not in weights]
    if len(inputs) != 1 or len(graph.output) != 1:
        raise ValueError("expected one input and one output")

    binary = {"Sub": tf.subtract, "Pow": tf.pow, "Add": tf.add, "Div": tf.divide,
              "Mul": tf.multiply}
    unary = {"Sqrt": tf.sqrt, "Relu": tf.nn.relu, "Sigmoid": tf.sigmoid}

    @tf.function(input_signature=[tf.TensorSpec(INPUT_SHAPE, tf.float32)])
    def model(x):
        v = {k: tf.constant(a) for k, a in weights.items()}
        v[inputs[0]] = x
        for n in graph.node:
            attr = {a.name: onnx.helper.get_attribute_value(a) for a in n.attribute}
            args = [v[k] for k in n.input]
            op = n.op_type
            if op == "Constant":
                out = tf.constant(numpy_helper.to_array(attr["value"]))
            elif op == "Flatten":
                if attr.get("axis", 1) != 1:
                    raise ValueError("Flatten with axis != 1")
                out = tf.reshape(args[0], [INPUT_SHAPE[0], -1])
            elif op == "Gemm":
                if attr.get("alpha", 1.0) != 1.0 or attr.get("beta", 1.0) != 1.0 or attr.get("transA", 0):
                    raise ValueError("Gemm with alpha/beta/transA")
                out = tf.matmul(args[0], args[1], transpose_b=bool(attr.get("transB", 0)))
                if len(args) > 2:
                    out = out + args[2]
            elif op == "ReduceMean":
                axes = attr.get("axes")
                if axes is None and len(args) > 1:  # opset 18: axes as an input
                    axes = args[1]
                out = tf.reduce_mean(args[0], axis=axes, keepdims=bool(attr.get("keepdims", 1)))
            elif op in binary:
                out = binary[op](*args)
            else:
                out = unary[op](*args)
            v[n.output[0]] = out
        return v[graph.output[0].name]

    conv = tf.lite.TFLiteConverter.from_concrete_functions([model.get_concrete_function()], model)
    return conv.convert()


def _check(onnx_path: Path, tflite: bytes) -> float:
    """Worst |onnx - tflite| over generated inputs spanning the score range."""
    import numpy as np
    import onnxruntime as ort
    import tensorflow as tf

    sess = ort.InferenceSession(str(onnx_path), providers=["CPUExecutionProvider"])
    name = sess.get_inputs()[0].name
    # Deprecated in TF 2.22 (warns, still works); a TensorFlow bump that
    # removes it moves this to ai_edge_litert's Interpreter, same calls.
    interp = tf.lite.Interpreter(model_content=tflite)
    interp.allocate_tensors()
    i, o = interp.get_input_details()[0], interp.get_output_details()[0]
    if tuple(i["shape"]) != INPUT_SHAPE:
        raise ValueError(f"tflite input is {tuple(i['shape'])}, expected {INPUT_SHAPE}")
    rng = np.random.default_rng(1298)
    worst = 0.0
    for _ in range(CHECK_INPUTS):
        x = (rng.normal(size=INPUT_SHAPE) * rng.uniform(0.1, 30) + rng.uniform(-10, 10)).astype("float32")
        want = float(sess.run(None, {name: x})[0].ravel()[0])
        interp.set_tensor(i["index"], x)
        interp.invoke()
        got = float(interp.get_tensor(o["index"]).ravel()[0])
        worst = max(worst, abs(want - got))
    return worst


def _write(path: Path, data: bytes) -> None:
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix=f".{path.name}.")
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        os.replace(tmp, path)
    except BaseException:
        Path(tmp).unlink(missing_ok=True)
        raise


def export(onnx_path: Path, wake_word: str, language: str, cutoff: float | None) -> Path:
    desc = lva_description(onnx_path.stem, wake_word, language, cutoff)  # fail before the slow part
    tflite = _convert(onnx_path)
    worst = _check(onnx_path, tflite)
    if worst > TOLERANCE:
        raise ValueError(f"tflite scores differ from the ONNX model by up to {worst:.2e}; not written")
    out = onnx_path.with_suffix(".tflite")
    _write(out, tflite)
    _write(onnx_path.with_suffix(".json"),
           (json.dumps(desc, indent=2, ensure_ascii=False) + "\n").encode())
    print(f"tflite ready: {out} ({len(tflite) / 1e3:.0f} kB, worst score difference {worst:.1e})")
    return out


def main() -> None:
    os.environ.setdefault("TF_CPP_MIN_LOG_LEVEL", "3")
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("onnx", type=Path)
    ap.add_argument("--wake-word", required=True)
    ap.add_argument("--language", default="en")
    ap.add_argument("--cutoff", type=float)
    a = ap.parse_args()
    try:
        export(a.onnx, a.wake_word, a.language, a.cutoff)
    except (ValueError, OSError) as e:
        sys.exit(f"tflite export failed: {e}")


if __name__ == "__main__":
    main()
