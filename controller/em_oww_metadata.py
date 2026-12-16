"""Read optional ONNX identity metadata without changing scoring model IDs.

Runtime imports stay lazy: filename fallback and metadata validation can run
in the minimal controller test environment.
"""
from dataclasses import dataclass
from functools import lru_cache
import logging
from pathlib import Path
import re

import em_oww_models

log = logging.getLogger("echomuse.owwmetadata")  # not __name__ (#378)
_LANGUAGE = re.compile(r"^[A-Za-z]{2,3}(?:[-_][A-Za-z0-9]{2,8})*$")


@dataclass(frozen=True)
class WakeWord:
    name: str
    languages: tuple[str, ...] = ("en",)
    # The bar the model's trainer recommends (oww_forge `recommended_threshold`),
    # or None: models from different heads score on different scales, so one
    # fleet-wide 0.5 is wrong for some of them (#112, livekit ~0.70).
    recommended_threshold: float | None = None


def from_metadata(model_name: str, metadata: dict) -> WakeWord:
    """Invalid or missing optional fields retain the stock naming convention."""
    name = metadata.get("wake_word")
    if not isinstance(name, str) or not name.strip():
        name = em_oww_models.display_name(model_name)
    language = metadata.get("language")
    languages = (language.replace("_", "-"),) if (
        isinstance(language, str) and _LANGUAGE.fullmatch(language)
    ) else ("en",)
    return WakeWord(name.strip(), languages, _threshold(metadata.get("recommended_threshold")))


def _threshold(value) -> float | None:
    """A usable recommended bar, or None. The forge writes it as a string;
    anything that is not a finite number in (0, 1) is ignored, as an absent
    one is: a bar of 0 fires on silence, and 1 never fires."""
    try:
        bar = float(value)
    except (TypeError, ValueError):
        return None
    return bar if 0.0 < bar < 1.0 else None


@lru_cache(maxsize=32)
def _read(path: str, mtime_ns: int, size: int, inode: int) -> dict:
    # Loading is bounded to one small classifier and one runtime thread. The
    # file identity invalidates the cache when an upload replaces the model.
    import onnxruntime as ort
    options = ort.SessionOptions()
    options.intra_op_num_threads = 1
    options.inter_op_num_threads = 1
    session = ort.InferenceSession(path, sess_options=options,
                                   providers=["CPUExecutionProvider"])
    return session.get_modelmeta().custom_metadata_map


def resolve(model_name: str) -> WakeWord:
    if not model_name.endswith(".onnx"):
        return from_metadata(model_name, {})
    try:
        path = Path(model_name).resolve()
        stat = path.stat()
        metadata = _read(str(path), stat.st_mtime_ns, stat.st_size, stat.st_ino)
    except Exception as exc:
        # Metadata must never make an otherwise supported model unusable.
        log.warning("Cannot read wake-word metadata for %s: %s", model_name, exc)
        metadata = {}
    return from_metadata(model_name, metadata)


def fired_phrase(wake_info: dict | None, device, first_name: str) -> str:
    """The phrase of the wake word that fired (#112): HA routes the pipeline
    by it. The second word's when the wake's model key is the second model's,
    else the first's (`first_name`, already resolved)."""
    model2 = getattr(device, "oww_model2", "")
    key = (wake_info or {}).get("model")
    if (model2 and key == em_oww_models.prediction_key(model2)
            and key != em_oww_models.prediction_key(device.oww_model)):
        return resolve(model2).name
    return first_name
