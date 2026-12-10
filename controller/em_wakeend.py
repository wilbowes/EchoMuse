"""
em_wakeend.py — wake-end templates carried inside wake word classifiers
=======================================================================

An Echo listening privately starts each session where its wake word ENDED,
found by DTW against marked takes of the word (device `internal/wakeend`,
#1173). Those takes ("templates") travel inside the classifier .onnx as one
ModelProto `metadata_props` entry (field 14), key `echomuse.wakeend.v1`, value
a `.wakeend` file in base64. Appending a field is a protobuf merge, so the
model is otherwise byte-identical: ONNX Runtime, openWakeWord and
onnx.checker load it unchanged, and one file carries the word and its
templates (Wil 2026-12-10: one file rather than two).

Forge-trained models arrive stamped. Stock models are openwakeword's own
files, so they are stamped HERE, from `wakeend/<stem>.wakeend` (generated from
the forge's Piper takes by device/internal/wakeend/testdata/wakeend_ref.py),
into a cache beside the custom-models directory; the stamped copy is what an
Echo receives. A model with no templates is sent as it is and the Echo keeps
its fixed lead: degrade to the old behaviour, never refuse a wake word.

Pure bytes and paths; no aiohttp, no db.
"""

from __future__ import annotations

import base64
import hashlib
import logging
import os
from pathlib import Path

log = logging.getLogger("echomuse.wakeend")

KEY = b"echomuse.wakeend.v1"
TEMPLATES_DIR = Path(__file__).resolve().parent / "wakeend"
STAMPED_SUBDIR = "oww_stamped"
_FIELD_METADATA_PROPS = 14


def _varint(n: int) -> bytes:
    out = bytearray()
    while True:
        b, n = n & 0x7F, n >> 7
        if not n:
            out.append(b)
            return bytes(out)
        out.append(b | 0x80)


def _ld(field: int, payload: bytes) -> bytes:
    return _varint(field << 3 | 2) + _varint(len(payload)) + payload


def _read_varint(b: bytes, i: int) -> tuple[int, int]:
    n = shift = 0
    while True:
        if i >= len(b) or shift > 63:
            raise ValueError("truncated varint")
        c = b[i]
        i += 1
        n |= (c & 0x7F) << shift
        if not c & 0x80:
            return n, i
        shift += 7


def _fields(b: bytes):
    """Yield (field, payload) for each length-delimited field of one message;
    skip the rest. Mirrors the device's walk (onnx.go)."""
    i = 0
    while i < len(b):
        key, i = _read_varint(b, i)
        field, wire = key >> 3, key & 7
        if wire == 0:
            _, i = _read_varint(b, i)
        elif wire in (1, 5):
            i += 8 if wire == 1 else 4
            if i > len(b):
                raise ValueError("truncated fixed field")
        elif wire == 2:
            n, i = _read_varint(b, i)
            if i + n > len(b):
                raise ValueError("truncated field")
            yield field, b[i:i + n]
            i += n
        else:
            raise ValueError(f"unsupported wire type {wire}")


def templates_in(model: bytes) -> bytes | None:
    """The .wakeend bytes stamped into a model, or None. The last entry with
    the key wins, as on the device."""
    found = None
    for field, payload in _fields(model):
        if field != _FIELD_METADATA_PROPS:
            continue
        k = v = None
        for f, p in _fields(payload):
            if f == 1:
                k = p
            elif f == 2:
                v = p
        if k == KEY and v is not None:
            found = v
    return base64.b64decode(found, validate=True) if found is not None else None


def stamp(model: bytes, templates: bytes) -> bytes:
    """Append the templates to a model that carries none."""
    if not templates.startswith(b"EMWE"):
        raise ValueError("not a .wakeend file")
    if templates_in(model) is not None:
        raise ValueError("model already carries wake-end templates")
    return model + _ld(_FIELD_METADATA_PROPS, _ld(1, KEY) + _ld(2, base64.b64encode(templates)))


def templates_for(stem: str, templates_dir: Path = TEMPLATES_DIR) -> bytes | None:
    """This controller's templates for a stock model stem, or None."""
    p = templates_dir / f"{stem}.wakeend"
    try:
        return p.read_bytes()
    except OSError:
        return None


def stamped_source(src: Path, stem: str, cache_dir: Path | None,
                   templates_dir: Path = TEMPLATES_DIR) -> Path:
    """
    The file an Echo should receive for classifier `src`: `src` itself when it
    already carries templates or none exist for `stem`, else a stamped copy in
    `cache_dir`, named by the content it was built from so a changed model or
    template set makes a new file (and a new md5, so the sync re-pushes it).
    Any failure returns `src`: the Echo then keeps its fixed lead.
    """
    if cache_dir is None:
        return src
    try:
        model = src.read_bytes()
        if templates_in(model) is not None:
            return src
        tpl = templates_for(stem, templates_dir)
        if tpl is None:
            return src
        digest = hashlib.sha256(model + b"\0" + tpl).hexdigest()[:16]
        out = cache_dir / f"{stem}.{digest}.onnx"
        if out.is_file():
            return out
        cache_dir.mkdir(parents=True, exist_ok=True)
        tmp = out.with_suffix(".part")
        tmp.write_bytes(stamp(model, tpl))
        os.replace(tmp, out)
        for old in cache_dir.glob(f"{stem}.*.onnx"):
            if old != out:
                old.unlink(missing_ok=True)
        return out
    except (OSError, ValueError) as e:
        log.warning(f"wake-end templates not added to {src.name}: {e}")
        return src
