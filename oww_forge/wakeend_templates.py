"""Wake-end templates for a trained model (EchoMuse device internal/wakeend, #1173).

An Echo finds where its wake word ended by DTW against marked takes of the
word. The forge has those takes already: its generated positive clips. This
builds a .wakeend file from them; publish_model stamps it into the model's
metadata under KEY, so the one .onnx carries the word and its templates.

A copy of device/internal/wakeend/testdata/wakeend_ref.py's template steps,
because the forge image is built from this directory alone; the bytes are held
equal to the reference's by tests/test_wakeend_templates.py.

Only generated clips are used, never real_* recordings: a template is a
household's voice in mel form, and models get shared.
"""
import struct
import wave
from pathlib import Path

import numpy as np

KEY = "echomuse.wakeend.v1"
COUNT = 32
HOP, OFF, BINS = 160, 400, 32


def _load(p: Path) -> np.ndarray:
    with wave.open(str(p)) as f:
        if f.getframerate() != 16000 or f.getnchannels() != 1 or f.getsampwidth() != 2:
            raise ValueError(f"{p.name}: not 16 kHz mono 16-bit")
        return np.frombuffer(f.readframes(f.getnframes()), np.int16).astype(np.float64)


def _mel(au: np.ndarray) -> np.ndarray:
    from openwakeword.utils import AudioFeatures
    if not hasattr(_mel, "af"):
        _mel.af = AudioFeatures(inference_framework="onnx")
    return _mel.af._get_melspectrogram(np.clip(au, -32768, 32767).astype(np.int16))


def _feats(m: np.ndarray) -> np.ndarray:
    z = m - m.mean(0)
    return z / (np.linalg.norm(z, axis=1, keepdims=True) + 1e-6)


def _trim(x: np.ndarray, db: float = 35) -> np.ndarray:
    n = len(x) // HOP
    r = np.sqrt((x[:n * HOP].reshape(n, HOP) ** 2).mean(1)) + 1e-9
    on = np.where(20 * np.log10(r / r.max()) > -db)[0]
    return x[on[0] * HOP:(on[-1] + 1) * HOP]


def _template(x: np.ndarray, rng, mel) -> np.ndarray:
    x = _trim(x)
    pad = 8000
    au = np.concatenate([np.zeros(pad), x, np.zeros(pad)]) + rng.normal(0, 30, len(x) + 2 * pad)
    fr = lambda s: int(round((s - OFF) / HOP))
    return _feats(mel(au))[max(fr(pad) - 5, 0):fr(pad + len(x)) + 1]


def encode(templates) -> bytes:
    out = b"EMWE" + struct.pack("<HHH", 1, BINS, len(templates))
    for t in templates:
        out += struct.pack("<H", len(t)) + np.clip(np.round(t * 127), -127, 127).astype(np.int8).tobytes()
    return out


def generated_clips(work: Path) -> list[Path]:
    """Generated positive clips, test split first (never trained on), real_* excluded."""
    clips = []
    for sub in ("positive_test", "positive_train"):
        d = work / sub
        if d.is_dir():
            clips += [p for p in sorted(d.glob("*.wav")) if not p.name.startswith("real_")]
    return clips


def build(wavs, mel=None, count: int = COUNT) -> bytes:
    """A .wakeend from the first `count` usable clips."""
    mel = mel or _mel
    rng = np.random.default_rng(7)
    ts = []
    for p in wavs:
        if len(ts) == count:
            break
        try:
            t = _template(_load(p), rng, mel)
        except ValueError:
            continue
        if len(t) >= 2:
            ts.append(t)
    if not ts:
        raise ValueError("no usable positive clips for wake-end templates")
    return encode(ts)
