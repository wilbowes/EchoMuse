"""Retrain uses what changed since the features were built (#1286).

train.py skips its augment step whenever positive_features_train.npy exists,
so Retrain trained again on the old features: recordings added after the
first build, and a raised n_samples, never reached the model. These drive the
real cmd_build with train.py's own skip rule in its place.
"""
import json
import os
import subprocess
import sys
import types
from pathlib import Path

import pytest
import yaml

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import forge  # noqa: E402

NAME = "hello_marlow"
DIRS = ("positive_train", "positive_test", "negative_train", "negative_test")
OLD = 1_700_000_000  # well before any file the test writes "now"


class Trainer:
    """train.py, as far as cmd_build can tell. `used` is the clips behind
    each feature set it built."""

    def __init__(self, work):
        self.work, self.used, self.steps = work, [], []
        self.on_generate = self.on_augment = lambda: None

    def run(self, cmd, check):
        step = cmd[4]  # python, train.py, --training_config, <path>, <stage>
        self.steps.append(step)
        first = self.work / forge.FEATURE_FILES[0]
        if step == "--generate_clips":
            self.on_generate()
        elif step == "--augment_clips" and (not first.exists() or "--overwrite" in cmd):
            self.used.append({p.name for d in DIRS for p in (self.work / d).glob("*.wav")})
            for f in forge.FEATURE_FILES:
                (self.work / f).write_bytes(b"features")
            self.on_augment()
        elif step == "--train_model":
            (self.work.parent / f"{NAME}.onnx").write_bytes(b"onnx")


@pytest.fixture
def word(tmp_path, monkeypatch):
    home = tmp_path / "wakewords" / NAME
    work = home / NAME
    for d in DIRS:
        (work / d).mkdir(parents=True)
        (work / d / "0.wav").write_bytes(b"clip")
    cfg = {"model_name": NAME, "output_dir": str(home), "n_samples": 10, "augmentation_rounds": 1,
           "rir_paths": ["/rirs"], "background_paths": ["/bg"], "steps": 10}
    (home / "config.yml").write_text(yaml.safe_dump(cfg))
    monkeypatch.setattr(forge, "WAKEWORDS", tmp_path / "wakewords")
    monkeypatch.setattr(forge, "MODELS", tmp_path / "models")
    monkeypatch.setattr(forge, "missing_assets", lambda: [])
    torch = types.SimpleNamespace(__version__="0", cuda=types.SimpleNamespace(is_available=lambda: False))
    monkeypatch.setitem(sys.modules, "torch", torch)
    meta = types.SimpleNamespace(publish_model=lambda s, d, c, extra=None: d.write_bytes(s.read_bytes()),
                                 training_metadata=lambda c: None)
    monkeypatch.setitem(sys.modules, "model_metadata", meta)
    t = Trainer(work)
    monkeypatch.setattr(subprocess, "run", t.run)
    t.home = home
    return t


def build(**kw):
    args = dict(name=NAME, from_step="generate", only_step=None, overwrite=False)
    forge.cmd_build(types.SimpleNamespace(**{**args, **kw}))


def edit(word, **changes):
    p = word.home / "config.yml"
    p.write_text(yaml.safe_dump({**yaml.safe_load(p.read_text()), **changes}))


def as_built_by_an_older_forge(word):
    """Features with no stamp, newer than every clip and clip folder."""
    for d in DIRS:
        for p in (*(word.work / d).glob("*.wav"), word.work / d):
            os.utime(p, (OLD, OLD))
    for f in forge.FEATURE_FILES:
        (word.work / f).write_bytes(b"features")
        os.utime(word.work / f, (OLD + 60, OLD + 60))


def test_retrain_uses_a_recording_added_since(word):
    build()
    (word.work / "positive_train" / "real_1_0.wav").write_bytes(b"me")
    build()
    assert len(word.used) == 2 and "real_1_0.wav" in word.used[1]


def test_retrain_uses_clips_this_build_generated(word):
    # n_samples raised: the clips appear during the generate step, so the
    # check has to come after it.
    build()
    word.on_generate = lambda: (word.work / "positive_train" / "new.wav").write_bytes(b"x")
    build()
    assert len(word.used) == 2 and "new.wav" in word.used[1]


def test_nothing_changed_keeps_the_features(word):
    build()
    build()
    assert len(word.used) == 1
    assert word.steps.count("--train_model") == 2


@pytest.mark.parametrize("changes", [
    {"augmentation_rounds": 2}, {"rir_paths": ["/other"]}, {"background_paths": ["/other"]},
    {"background_paths_duplication_rate": [2]}])
def test_a_mixing_setting_recomputes(word, changes):
    build()
    edit(word, **changes)
    build()
    assert len(word.used) == 2


def test_a_training_setting_keeps_the_features(word):
    build()
    edit(word, steps=99, augmentation_batch_size=8)
    build()
    assert len(word.used) == 1


@pytest.mark.parametrize("change", ["removed", "replaced"])
def test_a_clip_removed_or_replaced_recomputes(word, change):
    build()
    clip = word.work / "positive_test" / "0.wav"
    if change == "removed":
        clip.unlink()
    else:
        before = clip.stat()
        clip.write_bytes(b"CLIP")  # same length
        os.utime(clip, ns=(before.st_atime_ns, before.st_mtime_ns + 1))
    build()
    assert len(word.used) == 2


def test_a_recording_added_during_the_mix_waits_for_the_next_build(word):
    def upload():
        (word.work / "positive_train" / "real_2_0.wav").write_bytes(b"late")
        word.on_augment = lambda: None
    word.on_augment = upload
    build()
    build()
    assert len(word.used) == 2 and "real_2_0.wav" in word.used[1]


def test_a_mix_that_died_with_all_four_files_there_is_redone(word):
    # Each file exists from the moment train.py opens it, so four files do
    # not mean a finished set.
    def die():
        word.on_augment = lambda: None
        raise subprocess.CalledProcessError(1, "train.py")
    word.on_augment = die
    with pytest.raises(subprocess.CalledProcessError):
        build()
    build()
    assert len(word.used) == 2


def test_a_partial_set_is_redone(word):
    build()
    (word.work / forge.FEATURE_FILES[2]).unlink()
    build()
    assert len(word.used) == 2


def test_an_older_forges_features_are_kept_when_nothing_is_newer(word):
    as_built_by_an_older_forge(word)
    build()
    assert word.used == []


def test_an_older_forges_features_are_redone_for_a_newer_clip(word):
    # The #1286 install: features, then recordings, and no stamp.
    as_built_by_an_older_forge(word)
    (word.work / "positive_train" / "real_1_0.wav").write_bytes(b"me")
    build()
    assert len(word.used) == 1 and "real_1_0.wav" in word.used[0]


def test_an_older_forges_features_are_redone_for_a_clip_with_an_old_date(word):
    # `cp -p` keeps the file's own date; only the folder's moves.
    as_built_by_an_older_forge(word)
    p = word.work / "positive_train" / "real_1_0.wav"
    p.write_bytes(b"me")
    os.utime(p, (OLD, OLD))
    build()
    assert len(word.used) == 1


def test_an_older_forges_features_are_redone_for_a_clip_rewritten_in_place(word):
    # Rewriting a file moves its date and not its folder's.
    as_built_by_an_older_forge(word)
    folder = word.work / "positive_train"
    (folder / "0.wav").write_bytes(b"new take")
    assert folder.stat().st_mtime == OLD
    build()
    assert len(word.used) == 1


def test_overwrite_still_recomputes(word):
    build()
    build(overwrite=True)
    assert len(word.used) == 2


def test_train_alone_warns_that_it_is_using_old_features(word, capsys):
    build()
    (word.work / "positive_train" / "real_1_0.wav").write_bytes(b"me")
    capsys.readouterr()
    build(from_step="train")
    assert len(word.used) == 1
    assert "--from-step augment" in capsys.readouterr().out


def test_a_damaged_stamp_is_redone(word):
    build()
    (word.work / forge.FEATURES_STAMP).write_text("{")
    build()
    assert len(word.used) == 2
    assert json.loads((word.work / forge.FEATURES_STAMP).read_text())["inputs"]
