"""
A CI step that installs a package stops when the install fails, and only then
(tools/ci/apt_install.sh). On 2026-12-21 a 403 from Microsoft's repository
failed `apt-get update`, the scenario job carried on without ffmpeg, and a
timer test failed in its place.
"""

import os
import subprocess
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "tools" / "ci" / "apt_install.sh"
WORKFLOWS = sorted((ROOT / ".github" / "workflows").glob("*.yml"))


def _run(tmp_path, update, install, *packages):
    # A sudo that records its arguments and exits as told, so no apt runs.
    log = tmp_path / "calls"
    log.touch()
    sudo = tmp_path / "sudo"
    sudo.write_text(
        "#!/bin/sh\n"
        f'echo "$*" >> "{log}"\n'
        f'case "$2" in update) exit {update};; install) exit {install};; esac\n'
        "exit 99\n"
    )
    sudo.chmod(0o755)
    env = {**os.environ, "PATH": f"{tmp_path}:{os.environ['PATH']}"}
    result = subprocess.run([str(SCRIPT), *packages], env=env, capture_output=True, text=True)
    return result, log.read_text().splitlines()


@pytest.mark.parametrize("update", [0, 100])
def test_the_install_decides_the_result(tmp_path, update):
    result, calls = _run(tmp_path, update, 0, "ffmpeg", "busybox")
    assert result.returncode == 0
    assert calls[-1].startswith("apt-get install ") and calls[-1].endswith(" ffmpeg busybox")
    assert ("::warning::" in result.stdout) == (update != 0)
    assert "::error::" not in result.stdout


@pytest.mark.parametrize("update", [0, 100])
def test_a_failed_install_stops_the_step_and_names_the_package(tmp_path, update):
    result, _ = _run(tmp_path, update, 100, "ffmpeg")
    assert result.returncode == 1
    assert "::error::could not install ffmpeg" in result.stdout


def test_no_packages_is_an_error(tmp_path):
    result, calls = _run(tmp_path, 0, 0)
    assert result.returncode == 2
    assert not calls


def test_workflows_refresh_apt_only_through_the_script():
    assert WORKFLOWS, "no workflows found; the guard below would pass vacuously"
    direct = [
        f"{wf.name}:{n}"
        for wf in WORKFLOWS
        for n, line in enumerate(wf.read_text().splitlines(), 1)
        if "apt-get update" in line and not line.lstrip().startswith("#")
    ]
    assert not direct, f"use tools/ci/apt_install.sh, not apt-get update: {direct}"
