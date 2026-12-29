#!/usr/bin/env python3
"""oww_forge — train custom openWakeWord models for EchoMuse.

Runs inside the oww-forge container (see Dockerfile / docker-compose.yml).
Everything persistent lives on the /data volume:

    /data/assets/       shared training assets (downloaded once, ~25GB)
    /data/wakewords/    one directory per wake word (config + clips + features)
    /data/models/       finished .onnx models, ready to install

Typical flow:

    forge.py assets                    # one-time, ~25GB of downloads
    forge.py new "hey biscuit"         # writes wakewords/hey_biscuit/config.yml
    forge.py google-tts hey_biscuit    # OPTIONAL extra positives via Google TTS
    forge.py build hey_biscuit         # generate → augment → train → models/hey_biscuit.onnx
    forge.py test hey_biscuit --wav some_recording.wav
"""

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
import urllib.request
from pathlib import Path

DATA = Path(os.environ.get("FORGE_DATA", "/data"))
ASSETS = DATA / "assets"
WAKEWORDS = DATA / "wakewords"
MODELS = DATA / "models"
FORGE_DIR = Path(__file__).parent
TRAIN_PY = "/opt/openwakeword/openwakeword/train.py"
# TensorFlow's own venv (Dockerfile): tflite_export.py runs there, never here.
TFLITE_PYTHON = os.environ.get("FORGE_TFLITE_PYTHON", "/opt/tflite/bin/python")
# What a model carries beside its .onnx; renamed and deleted with it.
MODEL_SIDECARS = (".tflite", ".json")

PIPER_CKPT = ASSETS / "piper" / "en_US-libritts_r-medium.pt"
PIPER_CKPT_URL = (
    "https://github.com/rhasspy/piper-sample-generator/releases/download/"
    "v2.0.0/en_US-libritts_r-medium.pt"
)
# voice config expected at <ckpt>.json; lives in the repo (which the
# Dockerfile replaces with the /data symlink), not in the release assets
PIPER_CKPT_JSON_URL = (
    "https://raw.githubusercontent.com/rhasspy/piper-sample-generator/"
    "195e3bd967d54589c2137c9de2b22ad526ba6b6f/models/en_US-libritts_r-medium.pt.json"
)
FEATURES_DIR = ASSETS / "features"
HF_FEATURES_REPO = "davidscripka/openwakeword_features"
NEGATIVE_FEATURES = "openwakeword_features_ACAV100M_2000_hrs_16bit.npy"
VALIDATION_FEATURES = "validation_set_features.npy"
RIR_DIR = ASSETS / "mit_rirs"
AUDIOSET_DIR = ASSETS / "audioset_16k"
# agkphysics/AudioSet stores bal_train as ~40 parquet shards (the old
# bal_trainNN.tar files the openWakeWord notebook used are gone). A handful
# of shards yields the ~2k clips the notebook worked with.
AUDIOSET_PARQUET_URLS = [
    f"https://huggingface.co/datasets/agkphysics/AudioSet/resolve/main/data/bal_train/{i:02d}.parquet"
    for i in range(0, 4)
]
FMA_DIR = ASSETS / "fma_16k"

ASSET_PARTS = ["piper", "features", "rirs", "audioset", "fma"]


def log(msg: str) -> None:
    print(f"[forge] {msg}", flush=True)


def slugify(phrase: str) -> str:
    return re.sub(r"[^a-z0-9]+", "_", phrase.lower()).strip("_")


def default_name(phrase: str) -> str:
    """The name `new` gives a phrase with no --name: its FIRST spelling.
    The web UI asks this rather than slugifying the whole field, which
    included every comma-separated spelling and so named a word that did
    not exist (the page then fell back to the top of the list)."""
    first = next((p.strip() for p in phrase.split(",") if p.strip()), "")
    return slugify(first)


NAME_MAX = 64


def check_name(name: str) -> str:
    """A wake word's name is a directory, a clips directory and the .onnx
    file's stem (openWakeWord keys predictions by that stem), so it has to be
    a safe single path component. Spaces and punctuation are fine; a path
    separator, a leading dot or a control character is not."""
    name = (name or "").strip()
    if not name:
        raise ValueError("the name is empty")
    if len(name) > NAME_MAX:
        raise ValueError(f"the name is longer than {NAME_MAX} characters")
    if "/" in name or "\\" in name or name.startswith("."):
        raise ValueError("the name can't contain / or \\ or start with a dot")
    if any(ord(c) < 32 or ord(c) == 127 for c in name):
        raise ValueError("the name can't contain control characters")
    return name


def rename_wakeword(old: str, new: str) -> None:
    """Move every file that carries the name, and the two config lines that
    record it. Callers make sure no job is using the word."""
    new = check_name(new)
    model_path(old, ".onnx")  # refuse a "../" old name before anything moves
    src, dest = WAKEWORDS / old, WAKEWORDS / new
    if not (src / "config.yml").exists():
        raise FileNotFoundError(f"no such wake word: {old}")
    if new == old:
        return
    if dest.exists() or (MODELS / f"{new}.onnx").exists():
        raise FileExistsError(f"a wake word called {new} already exists")
    # Inside first, while the directory still has its old name: the clips
    # and features (<dir>/<name>/) and train.py's own copy of the model.
    if (src / old).is_dir():
        (src / old).rename(src / new)
    if (src / f"{old}.onnx").exists():
        (src / f"{old}.onnx").rename(src / f"{new}.onnx")
    # Edit the two lines in place, as the settings PATCH does, so the
    # template's comments survive.
    cfg = src / "config.yml"
    lines = cfg.read_text().splitlines(keepends=True)
    for i, line in enumerate(lines):
        if line.startswith("model_name:"):
            lines[i] = f'model_name: "{new}"\n'
        elif line.startswith("output_dir:"):
            lines[i] = f'output_dir: "{dest}"\n'
    cfg.write_text("".join(lines))
    src.rename(dest)
    if (MODELS / f"{old}.onnx").exists():
        (MODELS / f"{old}.onnx").rename(MODELS / f"{new}.onnx")
    rename_tflite(old, new)


def model_path(name: str, ext: str) -> Path:
    """MODELS/<name><ext>, refused unless that is directly inside MODELS.
    A web route's {name} can carry "../": aiohttp decodes %2F after routing
    (aiohttp 3.14: /api/models/..%2F..%2Fx.tflite gives name "../../x")."""
    base = os.path.normpath(os.path.abspath(MODELS))
    path = os.path.normpath(os.path.join(base, f"{name}{ext}"))
    if not path.startswith(base + os.sep) or os.path.dirname(path) != base:
        raise ValueError(f"not a model name: {name!r}")
    return Path(path)


def rename_tflite(old: str, new: str) -> None:
    """The .tflite moves with its model; the .json names that file inside, so
    it is rewritten rather than renamed (Linux Voice Assistant resolves
    `model` beside the .json)."""
    tfl, desc = model_path(old, ".tflite"), model_path(old, ".json")
    if tfl.exists():
        tfl.rename(model_path(new, ".tflite"))
    if desc.exists():
        try:
            d = json.loads(desc.read_text())
            d["model"] = f"{new}.tflite"
            model_path(new, ".json").write_text(json.dumps(d, indent=2, ensure_ascii=False) + "\n")
        finally:
            desc.unlink()


def export_tflite(name: str, config: dict) -> bool:
    """Write <name>.tflite + <name>.json beside the model (#1298). Best effort:
    the ONNX model is what EchoMuse uses, so a failure here is reported and
    the build still succeeds. Returns whether the files were written."""
    from model_metadata import training_metadata

    model = MODELS / f"{name}.onnx"
    if not model.exists():
        log(f"no model to convert: {model} (run forge.py build first)")
        return False
    try:
        meta = training_metadata(config)
    except ValueError as e:
        log(f"WARNING: TFLite export skipped: {e}")
        return False
    # A pair from an earlier model must never sit beside a newer one.
    for ext in MODEL_SIDECARS:
        model_path(name, ext).unlink(missing_ok=True)
    if not Path(TFLITE_PYTHON).exists():
        log("TFLite export is not in this install (no TensorFlow venv); the ONNX model is unaffected")
        return False
    cmd = [TFLITE_PYTHON, "-I", str(FORGE_DIR / "tflite_export.py"), str(model),
           "--wake-word", meta["wake_word"], "--language", meta["language"]]
    if config.get("recommended_threshold") is not None:
        cmd += ["--cutoff", str(config["recommended_threshold"])]
    r = subprocess.run(cmd, capture_output=True, text=True)
    if r.returncode:
        tail = "\n".join((r.stdout + r.stderr).strip().splitlines()[-8:])
        log(f"WARNING: TFLite export failed; the ONNX model is unaffected\n{tail}")
        return False
    ready = [line for line in r.stdout.splitlines() if line.startswith("tflite ready")]
    log(ready[-1] if ready else f"tflite ready: {MODELS / name}.tflite")
    return True


def download(url: str, dest: Path) -> None:
    """Plain HTTP download with a .part temp file so interrupts don't leave
    a truncated file that idempotency checks would then treat as complete."""
    dest.parent.mkdir(parents=True, exist_ok=True)
    part = dest.with_suffix(dest.suffix + ".part")
    log(f"downloading {url}")

    def hook(blocks, block_size, total):
        done = blocks * block_size
        if total > 0 and blocks % 2000 == 0:
            log(f"  …{done / 1e6:.0f} / {total / 1e6:.0f} MB")

    urllib.request.urlretrieve(url, part, reporthook=hook)
    part.rename(dest)
    log(f"  → {dest} ({dest.stat().st_size / 1e6:.0f} MB)")


def write_wav_16k(dest: Path, audio, sr: int) -> None:
    import librosa
    import numpy as np
    import soundfile as sf

    audio = np.asarray(audio, dtype="float32")
    if audio.ndim > 1:  # stereo → mono
        audio = audio.mean(axis=1)
    if sr != 16000:
        audio = librosa.resample(audio, orig_sr=sr, target_sr=16000)
    sf.write(dest, audio, 16000, subtype="PCM_16")


def dir_has_files(path: Path, pattern: str = "*") -> bool:
    return path.is_dir() and next(path.glob(pattern), None) is not None


def real_recordings(work: Path) -> list:
    """The clips someone uploaded, from both positive sets: the training set
    first, then the held-out tenth the uploader puts there, each in name order.

    The `real_` prefix is the only thing separating an upload from the
    synthetic sets sharing those two directories: piper writes piper_gb_*,
    google_tts writes google_*, openWakeWord's --generate_clips writes bare
    numbers, and only the uploader writes real_<epoch>_<i>.wav. No manifest —
    the directory listing is the record, and a hand-dropped wav shows up here
    the same as one that came through the browser.
    """
    found = []
    for sub in ("positive_train", "positive_test"):
        d = work / sub
        if d.is_dir():
            found += sorted(d.glob("real_*.wav"))
    return found


# ---------------------------------------------------------------- assets

def fetch_piper() -> None:
    if PIPER_CKPT.exists():
        log(f"piper checkpoint present: {PIPER_CKPT}")
    else:
        download(PIPER_CKPT_URL, PIPER_CKPT)
    ckpt_json = PIPER_CKPT.with_suffix(".pt.json")
    if not ckpt_json.exists():
        download(PIPER_CKPT_JSON_URL, ckpt_json)


def fetch_features() -> None:
    from huggingface_hub import hf_hub_download

    FEATURES_DIR.mkdir(parents=True, exist_ok=True)
    for fname in (NEGATIVE_FEATURES, VALIDATION_FEATURES):
        if (FEATURES_DIR / fname).exists():
            log(f"features present: {fname}")
            continue
        log(f"downloading {fname} (resumable — rerun on interrupt; the negative set is ~17GB)")
        hf_hub_download(
            repo_id=HF_FEATURES_REPO,
            filename=fname,
            repo_type="dataset",
            local_dir=FEATURES_DIR,
        )
        log(f"  → {FEATURES_DIR / fname}")


def fetch_rirs() -> None:
    if dir_has_files(RIR_DIR, "*.wav"):
        log(f"RIRs present: {RIR_DIR}")
        return
    import datasets

    log("downloading MIT environmental impulse responses (~270 clips)")
    RIR_DIR.mkdir(parents=True, exist_ok=True)
    ds = datasets.load_dataset(
        "davidscripka/MIT_environmental_impulse_responses",
        split="train",
        streaming=True,
    )
    n = 0
    for row in ds:
        audio = row["audio"]
        name = Path(audio.get("path") or f"rir_{n}.wav").name
        write_wav_16k(RIR_DIR / name, audio["array"], audio["sampling_rate"])
        n += 1
    log(f"  → {n} RIR wavs in {RIR_DIR}")


def fetch_audioset(max_clips: int) -> None:
    if dir_has_files(AUDIOSET_DIR, "*.wav"):
        log(f"AudioSet clips present: {AUDIOSET_DIR}")
        return
    # Read the parquet shards with pyarrow directly: the shards carry
    # huggingface feature metadata written by a newer `datasets` than our
    # pinned 2.14 can parse, so load_dataset() chokes on them.
    import io

    import pyarrow.parquet as pq
    import soundfile as sf

    log(f"downloading AudioSet background clips (up to {max_clips})")
    AUDIOSET_DIR.mkdir(parents=True, exist_ok=True)
    n = 0
    for url in AUDIOSET_PARQUET_URLS:
        shard = ASSETS / "audioset_shard.parquet"
        download(url, shard)
        try:
            pf = pq.ParquetFile(shard)
            for batch in pf.iter_batches(columns=["audio"], batch_size=32):
                for rec in batch.column(0):
                    try:
                        data, sr = sf.read(io.BytesIO(rec["bytes"].as_py()))
                        write_wav_16k(AUDIOSET_DIR / f"audioset_{n:05d}.wav", data, sr)
                        n += 1
                    except Exception as e:
                        log(f"  skipping clip {n}: {e}")
                    if n % 250 == 0:
                        log(f"  …{n}/{max_clips}")
                    if n >= max_clips:
                        break
                if n >= max_clips:
                    break
        finally:
            shard.unlink(missing_ok=True)
        if n >= max_clips:
            break
    log(f"  → {n} background clips in {AUDIOSET_DIR}")


def fetch_fma(max_clips: int) -> None:
    if dir_has_files(FMA_DIR, "*.wav"):
        log(f"FMA clips present: {FMA_DIR}")
        return
    import datasets

    log(f"downloading FMA music clips (streaming, {max_clips} × 30s)")
    FMA_DIR.mkdir(parents=True, exist_ok=True)
    ds = datasets.load_dataset("rudraml/fma", name="small", split="train", streaming=True)
    n = 0
    for row in ds:
        audio = row["audio"]
        write_wav_16k(FMA_DIR / f"fma_{n:05d}.wav", audio["array"], audio["sampling_rate"])
        n += 1
        if n % 100 == 0:
            log(f"  …{n}/{max_clips}")
        if n >= max_clips:
            break
    log(f"  → {n} music clips in {FMA_DIR}")


def cmd_assets(args) -> None:
    parts = args.only.split(",") if args.only else ASSET_PARTS
    unknown = set(parts) - set(ASSET_PARTS)
    if unknown:
        sys.exit(f"unknown asset part(s): {', '.join(unknown)} (valid: {', '.join(ASSET_PARTS)})")
    if "piper" in parts:
        fetch_piper()
    if "features" in parts:
        fetch_features()
    if "rirs" in parts:
        fetch_rirs()
    if "audioset" in parts:
        fetch_audioset(args.audioset_clips)
    if "fma" in parts:
        fetch_fma(args.fma_clips)
    log("assets done")


def missing_assets() -> list:
    missing = []
    if not (PIPER_CKPT.exists() and PIPER_CKPT.with_suffix(".pt.json").exists()):
        missing.append("piper checkpoint + voice config (forge.py assets --only piper)")
    for fname in (NEGATIVE_FEATURES, VALIDATION_FEATURES):
        if not (FEATURES_DIR / fname).exists():
            missing.append(f"{fname} (forge.py assets --only features)")
    if not dir_has_files(RIR_DIR, "*.wav"):
        missing.append("MIT RIRs (forge.py assets --only rirs)")
    if not (dir_has_files(AUDIOSET_DIR, "*.wav") or dir_has_files(FMA_DIR, "*.wav")):
        missing.append("background noise (forge.py assets --only audioset,fma)")
    return missing


# ---------------------------------------------------------------- new

def cmd_new(args) -> None:
    # comma-separated variants train ONE model that fires on any of them —
    # the lever for pronunciation/accent coverage
    phrases = [p.strip().lower() for p in args.phrase.split(",") if p.strip()]
    if not phrases:
        sys.exit("empty phrase")
    try:
        name = check_name(args.name or slugify(phrases[0]))
    except ValueError as e:
        sys.exit(str(e))
    ww_dir = WAKEWORDS / name
    cfg_path = ww_dir / "config.yml"
    if cfg_path.exists() and not args.force:
        sys.exit(f"{cfg_path} already exists (use --force to overwrite the config)")
    ww_dir.mkdir(parents=True, exist_ok=True)
    template = (FORGE_DIR / "training.template.yml").read_text()
    cfg = (
        template.replace("@NAME@", name)
        .replace("@PHRASES@", "\n".join(f'  - "{p}"' for p in phrases))
        .replace("@N_SAMPLES@", str(args.samples))
        .replace("@N_SAMPLES_VAL@", str(args.samples_val))
        .replace("@STEPS@", str(args.steps))
        .replace("@OUTPUT_DIR@", str(ww_dir))
    )
    cfg_path.write_text(cfg)
    log(f"created {cfg_path}")
    log(f"phrases: {phrases}  positives: {args.samples}  steps: {args.steps}")
    log(f"next: forge.py build {name}   (optionally forge.py google-tts {name} first)")


# ---------------------------------------------------------------- build

BUILD_STEPS = ["generate", "augment", "train"]
STEP_FLAGS = {"generate": "--generate_clips", "augment": "--augment_clips", "train": "--train_model"}
# What augment writes to <output_dir>/<name>/, in the order train.py computes them.
FEATURE_FILES = ("positive_features_train.npy", "negative_features_train.npy",
                 "positive_features_test.npy", "negative_features_test.npy")
# Written beside them: what they were built from. See features_stale.
FEATURES_STAMP = "features_stamp.json"
CLIP_DIRS = ("positive_train", "positive_test", "negative_train", "negative_test")
# The config that changes what augment computes. Not the batch size, which
# people lower to fit their GPU: hours of recomputing for the same clips.
AUGMENT_KEYS = ("augmentation_rounds", "rir_paths", "background_paths",
                "background_paths_duplication_rate")


def features_inputs(work: Path, config: dict) -> str:
    """A fingerprint of every clip (name, size, date) and the augment settings."""
    h = hashlib.sha256(json.dumps([config.get(k) for k in AUGMENT_KEYS]).encode())
    for sub in CLIP_DIRS:
        for clip in sorted((work / sub).glob("*.wav")):
            st = clip.stat()
            h.update(f"{sub}/{clip.name}\0{st.st_size}\0{st.st_mtime_ns}\n".encode())
    return h.hexdigest()


def features_stale(work: Path, config: dict) -> str:
    """Why the features on disk must be recomputed, or "" if they are current
    or there are none yet.

    train.py skips augment whenever the first feature file exists, so Retrain
    trained again on the old features, without the recordings and clips added
    since (#1286).
    """
    have = [work / f for f in FEATURE_FILES if (work / f).exists()]
    if not have:
        return ""
    if len(have) < len(FEATURE_FILES):
        return f"found {len(have)}/{len(FEATURE_FILES)} feature files from an interrupted augment"
    try:
        stamp = json.loads((work / FEATURES_STAMP).read_text())
        built_from = stamp["inputs"]
    except FileNotFoundError:
        # Built by a forge that wrote no stamp. The folders' dates count too:
        # they catch a removed clip, and one copied in with its old date.
        oldest = min(f.stat().st_mtime_ns for f in have)
        dirs = [work / sub for sub in CLIP_DIRS if (work / sub).is_dir()]
        if any(p.stat().st_mtime_ns > oldest for d in dirs for p in (d, *d.glob("*.wav"))):
            return "clips changed after the features were built"
        return ""
    except (ValueError, KeyError, TypeError):
        return "the record of what the features were built from is damaged"
    if built_from is None:
        return "the last augment did not finish"
    if built_from != features_inputs(work, config):
        return "the clips or augment settings changed"
    return ""


def write_features_stamp(work: Path, inputs) -> None:
    """Record what the features were built from; None while they are being built."""
    tmp = work / (FEATURES_STAMP + ".tmp")
    tmp.write_text(json.dumps({"inputs": inputs}))
    tmp.replace(work / FEATURES_STAMP)


def wakeend_metadata(work: Path) -> dict[str, str]:
    """The wake-end templates entry for the published model, or nothing: a model
    without them still works, and the Echo keeps its fixed lead."""
    import base64
    import wakeend_templates
    try:
        t = wakeend_templates.build(wakeend_templates.generated_clips(work))
    except Exception as e:  # never cost a finished training run
        log(f"WARNING: no wake-end templates in the model: {e}")
        return {}
    log(f"wake-end templates: {t[8] | t[9] << 8} takes, {len(t) / 1e3:.0f} kB")
    return {wakeend_templates.KEY: base64.b64encode(t).decode()}


def cmd_build(args) -> None:
    name = args.name
    cfg_path = WAKEWORDS / name / "config.yml"
    if not cfg_path.exists():
        sys.exit(f"no such wake word: {cfg_path} missing (run forge.py new first)")
    import yaml
    from model_metadata import publish_model, training_metadata
    config_text = cfg_path.read_text()
    config = yaml.safe_load(config_text)
    training_metadata(config)  # reject invalid identity before expensive training
    missing = missing_assets()
    if missing:
        sys.exit("missing training assets:\n  - " + "\n  - ".join(missing))

    import torch

    if torch.cuda.is_available():  # ROCm torch answers here too
        stack = f"ROCm {torch.version.hip}" if torch.version.hip else "CUDA"
        log(f"torch {torch.__version__} — {stack}: {torch.cuda.get_device_name(0)}")
    elif hasattr(torch, "xpu") and torch.xpu.is_available():
        log(f"torch {torch.__version__} — XPU: {torch.xpu.get_device_name(0)}")
    else:
        log(f"torch {torch.__version__} — no GPU visible, falling back to CPU "
            "(generation and training will be slow)")

    steps = BUILD_STEPS[BUILD_STEPS.index(args.from_step):]
    if args.only_step:
        steps = [args.only_step]

    work = WAKEWORDS / name / name
    if "augment" not in steps and "train" in steps:
        stale = features_stale(work, config)
        if stale:
            log(f"WARNING: training on old features ({stale}); "
                "build with --from-step augment to use what changed")

    for step in steps:
        log(f"=== step: {step} ===")
        cmd = [sys.executable, TRAIN_PY, "--training_config", str(cfg_path), STEP_FLAGS[step]]
        if step != "augment":
            subprocess.run(cmd, check=True)
            continue
        # Checked here, after generate has added any clips it was going to.
        stale = "--overwrite" if args.overwrite else features_stale(work, config)
        if stale:
            log(f"{stale}: recomputing the features")
            for f in FEATURE_FILES:
                (work / f).unlink(missing_ok=True)
        if all((work / f).exists() for f in FEATURE_FILES):
            subprocess.run(cmd, check=True)  # current; train.py skips it
            continue
        # Fingerprinted before augment lists the clips, so a recording added
        # while it runs is picked up by the next build. The stamp says
        # "unfinished" until it ends: each file exists as soon as it is opened.
        inputs = features_inputs(work, config)
        work.mkdir(parents=True, exist_ok=True)
        write_features_stamp(work, None)
        subprocess.run(cmd, check=True)
        write_features_stamp(work, inputs)

    if "train" in steps:
        src = WAKEWORDS / name / f"{name}.onnx"
        if not src.exists():
            sys.exit(f"training finished but {src} was not produced — check the logs above")
        MODELS.mkdir(parents=True, exist_ok=True)
        dest = MODELS / f"{name}.onnx"
        if cfg_path.read_text() != config_text:
            sys.exit("training config changed during the build; refusing to publish mismatched metadata")
        publish_model(src, dest, config, wakeend_metadata(work))
        log(f"model ready: {dest} ({dest.stat().st_size / 1e3:.0f} kB)")
        export_tflite(name, config)
        log("install into EchoMuse: see oww_forge/README.md §Installing")


# ---------------------------------------------------------------- google-tts

def cmd_google_tts(args) -> None:
    import yaml

    cfg_path = WAKEWORDS / args.name / "config.yml"
    if not cfg_path.exists():
        sys.exit(f"no such wake word: {cfg_path} missing (run forge.py new first)")
    cfg = yaml.safe_load(cfg_path.read_text())
    out_base = Path(cfg["output_dir"]) / cfg["model_name"]

    import google_tts

    google_tts.synthesize(
        phrases=cfg["target_phrase"],
        n_samples=args.samples,
        train_dir=out_base / "positive_train",
        test_dir=out_base / "positive_test",
        languages=args.languages.split(","),
        include_standard=args.include_standard,
        assume_yes=args.yes,
    )


# ---------------------------------------------------------------- piper voices

def cmd_voices(args) -> None:
    """List what Piper publishes, so --language/--voices can be chosen."""
    import piper_voices

    if args.language:
        rows = [v for v in piper_voices.catalogue(ASSETS)
                if v["language"] == args.language]
        if not rows:
            sys.exit(f"no voices for {args.language} — run without --language to list them")
        print(f"{'voice':<40}{'speakers':>9}  quality")
        for v in rows:
            print(f"{v['name']:<40}{v['speakers']:>9}  {v['quality']}")
    else:
        print(f"{'language':<10}{'voices':>7}{'best speakers':>15}  name")
        for l in piper_voices.languages(ASSETS):
            print(f"{l['language']:<10}{l['voices']:>7}{l['max_speakers']:>15}  {l['label']}")


def cmd_piper_voices(args) -> None:
    import yaml

    cfg_path = WAKEWORDS / args.name / "config.yml"
    if not cfg_path.exists():
        sys.exit(f"no such wake word: {cfg_path} missing (run forge.py new first)")
    cfg = yaml.safe_load(cfg_path.read_text())
    out_base = Path(cfg["output_dir"]) / cfg["model_name"]

    import piper_voices

    piper_voices.synthesize(
        phrases=cfg["target_phrase"],
        n_samples=args.samples,
        train_dir=out_base / "positive_train",
        test_dir=out_base / "positive_test",
        assets=ASSETS,
        voices=args.voices.split(",") if args.voices else None,
        language=args.language,
    )


# ---------------------------------------------------------------- test

def cmd_test(args) -> None:
    import numpy as np
    import soundfile as sf
    from openwakeword.model import Model

    model_path = MODELS / f"{args.name}.onnx"
    if not model_path.exists():
        sys.exit(f"{model_path} not found (run forge.py build first)")
    oww = Model(wakeword_models=[str(model_path)], inference_framework="onnx")

    wavs = []
    for p in args.wav:
        p = Path(p)
        wavs.extend(sorted(p.glob("*.wav")) if p.is_dir() else [p])
    if not wavs:
        sys.exit("no wav files found")

    for wav in wavs:
        audio, sr = sf.read(wav, dtype="int16")
        if sr != 16000:
            f = audio.astype("float32") / 32768.0
            import librosa

            f = librosa.resample(f.T if f.ndim > 1 else f, orig_sr=sr, target_sr=16000)
            audio = (np.clip(f if f.ndim == 1 else f.mean(axis=0), -1, 1) * 32767).astype("int16")
        if audio.ndim > 1:
            audio = audio.mean(axis=1).astype("int16")
        oww.reset()
        peak = 0.0
        for i in range(0, len(audio) - 1280, 1280):
            scores = oww.predict(audio[i : i + 1280])
            peak = max(peak, max(scores.values()))
        print(f"{wav}: peak score {peak:.3f}")


def cmd_tflite(args) -> None:
    import yaml

    cfg_path = WAKEWORDS / args.name / "config.yml"
    if not cfg_path.exists():
        sys.exit(f"no such wake word: {cfg_path} missing")
    if not export_tflite(args.name, yaml.safe_load(cfg_path.read_text())):
        sys.exit(1)


# ---------------------------------------------------------------- ui

def cmd_ui(args) -> None:
    import forge_web

    forge_web.run(host=args.host, port=args.port)


# ---------------------------------------------------------------- main

def main() -> None:
    ap = argparse.ArgumentParser(prog="forge.py", description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)

    p = sub.add_parser("assets", help="download shared training assets (~25GB total)")
    p.add_argument("--only", help=f"comma-separated subset of: {','.join(ASSET_PARTS)}")
    p.add_argument("--fma-clips", type=int, default=1000,
                   help="number of 30s FMA music clips to fetch (default 1000 ≈ 1GB)")
    p.add_argument("--audioset-clips", type=int, default=2000,
                   help="number of 10s AudioSet noise clips to fetch (default 2000)")
    p.set_defaults(func=cmd_assets)

    p = sub.add_parser("new", help="create a wake-word training config")
    p.add_argument("phrase", help='wake phrase; comma-separate pronunciation variants '
                                  '(e.g. "hey clara, hey clarra") — one model fires on any')
    p.add_argument("--name", help="model name (default: slug of the phrase)")
    p.add_argument("--samples", type=int, default=30000, help="synthetic positives (default 30000)")
    p.add_argument("--samples-val", type=int, default=2000)
    p.add_argument("--steps", type=int, default=50000, help="max training steps (default 50000)")
    p.add_argument("--force", action="store_true", help="overwrite an existing config.yml")
    p.set_defaults(func=cmd_new)

    p = sub.add_parser("build", help="run the training pipeline (generate → augment → train)")
    p.add_argument("name")
    p.add_argument("--from-step", choices=BUILD_STEPS, default="generate",
                   help="resume from this step (clip generation is itself resumable)")
    p.add_argument("--only-step", choices=BUILD_STEPS, help="run a single step")
    p.add_argument("--overwrite", action="store_true",
                   help="recompute augmented features even if they exist")
    p.set_defaults(func=cmd_build)

    p = sub.add_parser("google-tts",
                       help="add extra positive samples via Google Cloud TTS (run before build; "
                            "needs GOOGLE_APPLICATION_CREDENTIALS)")
    p.add_argument("name")
    p.add_argument("--samples", type=int, default=2000, help="clips to synthesize (default 2000)")
    p.add_argument("--languages", default="en-US,en-GB,en-AU",
                   help="comma-separated language codes to draw voices from")
    p.add_argument("--include-standard", action="store_true",
                   help="also use lower-quality Standard voices")
    p.add_argument("--yes", action="store_true", help="skip the cost-estimate confirmation")
    p.set_defaults(func=cmd_google_tts)

    p = sub.add_parser("voices",
                       help="list the Piper voices available, by language")
    p.add_argument("--language", help="e.g. en_GB, de_DE — omit to list languages")
    p.set_defaults(func=cmd_voices)

    p = sub.add_parser("piper-voices",
                       help="add positives in another accent or language, generated "
                            "locally from Piper's published voices (no account, no cost)")
    p.add_argument("name")
    p.add_argument("--samples", type=int, default=4000,
                   help="clips to synthesize (default 4000)")
    p.add_argument("--language", default="en_GB",
                   help="language code to draw voices from (default en_GB); "
                        "see `forge.py voices`")
    p.add_argument("--voices",
                   help="comma-separated voice names, overriding --language")
    p.set_defaults(func=cmd_piper_voices)

    p = sub.add_parser("ui", help="serve the web frontend")
    p.add_argument("--host", default="0.0.0.0")
    p.add_argument("--port", type=int, default=8769)
    p.set_defaults(func=cmd_ui)

    p = sub.add_parser("test", help="score wav file(s) against a trained model")
    p.add_argument("name")
    p.add_argument("--wav", nargs="+", required=True, help="wav file(s) or directorie(s)")
    p.set_defaults(func=cmd_test)

    p = sub.add_parser("tflite", help="write a .tflite + .json copy of a built model (openWakeWord TFLite users)")
    p.add_argument("name")
    p.set_defaults(func=cmd_tflite)

    args = ap.parse_args()
    args.func(args)


if __name__ == "__main__":
    sys.path.insert(0, str(FORGE_DIR))
    main()
