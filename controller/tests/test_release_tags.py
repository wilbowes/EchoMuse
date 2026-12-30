"""
Each release workflow refuses a tag that is not a release number.

Numbers are YYYY.M.P from 2027.1.0. A published number cannot be taken back:
updates are offered by order, so v2027.13.0 would outrank every real release
until 2028. The pattern is read out of the workflow and run through grep, as
the workflow runs it.
"""

import re
import subprocess
from pathlib import Path

import pytest

WORKFLOWS = Path(__file__).resolve().parents[2] / ".github" / "workflows"

GOOD = ["2027.1.0", "2027.1.1", "2027.12.0", "2027.1.10"]
BAD = ["2027.13.0", "2027.0.1", "2027.01.0", "2027.1", "2027.1.0.1", "27.1.0",
       "2072", "3.0.0", "2027.1.0b1", "2027.1.0-rc.1", "2027.1.00",
       "2027.1.0;id", "2027.1.0$(id)"]


def _accepts(workflow: str, tag: str) -> bool:
    text = (WORKFLOWS / workflow).read_text()
    patterns = re.findall(r'"\$GITHUB_REF_NAME" \| grep -Eq \'([^\']+)\'', text)
    assert len(patterns) == 1, f"{workflow}: expected one tag check"
    return subprocess.run(["grep", "-Eq", patterns[0]], input=tag + "\n",
                          text=True).returncode == 0


@pytest.mark.parametrize("workflow,ga,ea,old", [
    ("release.yml", "v", "v", ["v2.21.0", "v2.21.1", "v2.21.0-ea.4"]),
    ("emos-release.yml", "emos-v", "emos-v", ["emos-v0.12", "emos-v0.12-ea.3"]),
    ("controller-release.yml", "controller-v", "controller-ea-v",
     ["controller-v2.29.1", "controller-ea-v2.29.0-ea.5"]),
])
def test_only_release_numbers_pass(workflow, ga, ea, old):
    for n in GOOD:
        assert _accepts(workflow, ga + n), n
        assert _accepts(workflow, f"{ea}{n}-ea.1"), n
        assert _accepts(workflow, f"{ea}{n}-ea.12"), n
        assert not _accepts(workflow, f"{ea}{n}-ea.0"), n
        assert not _accepts(workflow, f"{ea}{n}-ea."), n
    for n in BAD:
        assert not _accepts(workflow, ga + n), n
        assert not _accepts(workflow, f"{ea}{n}-ea.1"), n
    for tag in old:
        assert _accepts(workflow, tag), tag


def test_an_ea_number_cannot_take_the_controller_ga_path():
    """
    controller-v* moves :latest, which every plain Docker install pulls. The
    add-on pin check refuses this too, as long as controller/config.yaml pins
    something else.
    """
    assert not _accepts("controller-release.yml", "controller-v2027.1.0-ea.1")
    assert not _accepts("controller-release.yml", "controller-ea-v2027.1.0")
