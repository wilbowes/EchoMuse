"""
Every file the controller image downloads at build time is checked by sha256.

A CDN can answer 200 with an error page, and `curl -f` only stops on an error
status. openwakeword's download_models() checks nothing at all: the arm64
image of 2.28.0-ea.4 shipped a 431-byte Varnish "jwt:expired" page as
alexa_v0.1.onnx, so every Echo on the Alexa wake word went deaf, and the
controller sent the page to Echoes as their classifier (#1325). Nothing failed
until a user's Echo stopped answering.

So a download is allowed in one of two forms:

- pinned in the same RUN (`echo "<sha256>  <file>" | sha256sum -c -`), as the
  ORT AAR, the silero/embedding inputs and esbuild are; or
- listed in controller/build-downloads.sha256, which one RUN checks after the
  last download, together with "nothing unlisted in those directories" (so a
  newer openwakeword fetching an extra model fails the build instead of
  shipping it unchecked).
"""
from __future__ import annotations

import re
from pathlib import Path

CONTROLLER = Path(__file__).resolve().parents[1]
DOCKERFILE = CONTROLLER / "Dockerfile"
MANIFEST = CONTROLLER / "build-downloads.sha256"
OWW_DIR = "/site-packages/openwakeword/resources/models/"


def instructions(text: str) -> list[str]:
    """Dockerfile instructions with continuation lines joined; comments dropped."""
    out, cur = [], ""
    for line in text.splitlines():
        if not cur and (not line.strip() or line.lstrip().startswith("#")):
            continue
        if line.rstrip().endswith("\\"):
            cur += line.rstrip()[:-1] + " "
            continue
        out.append(cur + line)
        cur = ""
    return out


def manifest(text: str) -> dict[str, str]:
    entries = {}
    for line in text.splitlines():
        if not line.strip() or line.startswith("#"):
            continue
        m = re.fullmatch(r"([0-9a-f]{64})  (/\S+)", line)
        assert m, f"build-downloads.sha256: not '<sha256>  <absolute path>': {line!r}"
        assert m.group(2) not in entries, f"listed twice: {m.group(2)}"
        entries[m.group(2)] = m.group(1)
    return entries


def downloads(run: str) -> list[str]:
    """Output paths of the curl -o / urlretrieve calls in one RUN."""
    out = re.findall(r"curl\b[^&;|]*?-o\s+(\S+)", run)
    out += re.findall(r"urlretrieve\(\s*'[^']+'\s*,\s*'([^']+)'", run)
    return out


def problems(dockerfile: str, manifest_text: str) -> list[str]:
    """Every way the Dockerfile lets a download through unchecked."""
    found = []
    runs = [i for i in instructions(dockerfile) if i.startswith("RUN ")]
    listed = manifest(manifest_text)
    check = [i for i, r in enumerate(runs) if "build-downloads.sha256" in r and "sha256sum -c" in r]
    if not check:
        found.append("no RUN checks build-downloads.sha256 with sha256sum -c")
    for i, run in enumerate(runs):
        for path in downloads(run):
            if "sha256sum -c" in run:
                continue          # pinned in its own RUN
            if path not in listed:
                found.append(f"{path}: downloaded with no sha256 (not in build-downloads.sha256)")
            elif check and i > check[-1]:
                found.append(f"{path}: downloaded after the build-downloads.sha256 check")
        if "download_models(" in run:
            if not any(OWW_DIR in p for p in listed):
                found.append("openwakeword download_models(): its models are not in build-downloads.sha256")
            if check and i > check[-1]:
                found.append("openwakeword download_models(): runs after the build-downloads.sha256 check")
            if check and not re.search(r"find\b.*resources.*models.*\bdiff\b", runs[check[-1]]):
                found.append("the check does not refuse files missing from build-downloads.sha256")
    return found


def test_every_build_download_is_sha256_checked():
    assert problems(DOCKERFILE.read_text(), MANIFEST.read_text()) == []


def test_the_check_runs_before_static_is_copied():
    """After COPY static/, a local build's untracked static/vendor/ would be
    what the check reads, not the downloaded files."""
    ins = instructions(DOCKERFILE.read_text())
    check = max(n for n, i in enumerate(ins) if i.startswith("RUN ") and "build-downloads.sha256" in i)
    static = next(n for n, i in enumerate(ins) if i.startswith("COPY static/"))
    assert check < static


def test_the_ea4_dockerfile_fails():
    """The Dockerfile that shipped #1325, in miniature: download_models() and
    a curl with no check at all."""
    old = ("RUN pip install --no-deps openwakeword==0.6.0 && \\\n"
           "    python3 -c \"import openwakeword; openwakeword.utils.download_models()\"\n"
           "RUN curl -sfL -o /app/models/dtln/model_1.onnx https://example.invalid/m1\n")
    got = problems(old, "")
    assert "no RUN checks build-downloads.sha256 with sha256sum -c" in got
    assert any("download_models" in p for p in got)
    assert any("/app/models/dtln/model_1.onnx" in p for p in got)


def test_an_unlisted_curl_fails():
    ok = MANIFEST.read_text()
    df = DOCKERFILE.read_text().replace(
        "COPY build-downloads.sha256 /tmp/",
        "RUN curl -sfL -o /app/static/vendor/new.js https://example.invalid/new.js\n"
        "COPY build-downloads.sha256 /tmp/")
    assert any("/app/static/vendor/new.js" in p for p in problems(df, ok))


def test_the_manifest_covers_every_stock_model():
    """Each wake word the firmware and dashboard know (em_oww_assets) has its
    pinned .onnx: a stock model the controller distributes is never unchecked."""
    import sys
    sys.path.insert(0, str(CONTROLLER))
    import em_oww_assets
    listed = {Path(p).name for p in manifest(MANIFEST.read_text()) if OWW_DIR in p}
    for model in em_oww_assets.STOCK_MODELS:
        assert f"{model}.onnx" in listed, model


def test_every_curl_retries():
    """One failed download fails the whole image build, and a release waits on
    it: raw.githubusercontent.com did that twice on 2026-12-28."""
    code = "\n".join(line for line in DOCKERFILE.read_text().splitlines()
                     if not line.lstrip().startswith("#"))
    calls = re.findall(r"\bcurl -[^\n]*", code)
    assert len(calls) >= 12, "the Dockerfile's curl calls were not found"
    bare = [c for c in calls if "--retry 5 --retry-all-errors" not in c]
    assert not bare, bare
