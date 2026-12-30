"""tools/uat/flash_idle.py: an idle Echo hardly writes to its flash. The
readings are real ones from 2026-12-29."""
import importlib.util
from pathlib import Path

import pytest

_PATH = Path(__file__).resolve().parents[2] / "tools" / "uat" / "flash_idle.py"
_spec = importlib.util.spec_from_file_location("uat_flash_idle", _PATH)
fi = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fi)


def reading(up, stat, boot="b1"):
    # The serial console echoes the command and wraps the answer in prompts.
    return f"root@emos:/ # {fi.READ}\nFLASH {boot} {up} {stat}\nroot@emos:/ # "


# The Echo with the fault: 96 writes in 11 min 48 s.
BAD = ("557 6 70194 460 60189 96175 1251216 200 0 560 650",
       "557 6 70194 460 60285 96327 1253200 200 0 560 650")
GOOD = "667 164 78964 484 223 336 2442 144 0 504 624"


def test_the_kernel_fields_are_read_from_the_answer_not_the_echoed_command():
    assert fi.parse(reading(457811, GOOD)) == {"boot": "b1", "up": 457811, "writes": 223, "kb": 1221}


def test_no_answer_is_an_error_not_a_zero():
    with pytest.raises(ValueError):
        fi.parse("sh: cat: /sys/block/mmcblk0/stat: No such file or directory")


def test_the_fault_this_was_written_for_fails():
    r = fi.verdict(fi.parse(reading(1000, BAD[0])), fi.parse(reading(1708, BAD[1])), "emos")
    assert (r["result"], r["writes"], r["kb"]) == ("FAIL", 96, 992)
    assert 480 < r["per_hour"] < 495


def v(writes, minutes, base="emos", boot="b1"):
    a = {"boot": "b1", "up": 0, "writes": 0, "kb": 0}
    return fi.verdict(a, {"boot": boot, "up": minutes * 60, "writes": writes, "kb": 0}, base)["result"]


def test_the_limit():
    assert v(0, 30) == "pass"
    assert v(10, 30) == "pass"      # exactly 20 an hour
    assert v(11, 30) == "FAIL"


def test_a_short_or_interrupted_run_never_passes():
    assert v(0, 5) == "inconclusive"
    assert v(0, 30, boot="b2") == "inconclusive"
    assert v(100, 5) == "FAIL"      # but a plain fault need not wait


def test_fireos_is_measured_and_never_passes():
    assert v(0, 30, base="fireos") == "measured"


class FakeEcho:
    base = "emos"

    def __init__(self, *stats):
        self.stats, self.up = list(stats), 0

    def run(self, cmd, timeout=20):
        if cmd == fi.READ:
            self.up += 1800
            return reading(self.up, self.stats.pop(0))
        assert not self.stats, "looked for changed files before the last reading"
        return "/data/misc/wifi/sockets\nroot@emos:/ #"


def test_a_failure_names_the_folder_and_a_pass_does_not_look():
    got = fi.check({"SERIALAAAA": FakeEcho(*BAD), "SERIALBBBB": FakeEcho(GOOD, GOOD)},
                   30, sleep=lambda s: None, say=lambda s: None)
    assert got["SERIALAAAA"]["changed"] == ["/data/misc/wifi/sockets"]
    assert got["SERIALBBBB"]["result"] == "pass" and "changed" not in got["SERIALBBBB"]
    text = fi.line("SERIALAAAA", got["SERIALAAAA"])
    assert "FAIL" in text and "sockets" in text and "SERIAL" not in text


def test_the_report_carries_it_and_a_failure_is_not_a_pass(monkeypatch):
    monkeypatch.syspath_prepend(str(_PATH.parent))
    import report
    controls = {"controls": [], "serial": "SERIALAAAA"}
    bad = {"SERIALAAAA": {"base": "emos", **fi.verdict(
        fi.parse(reading(0, BAD[0])), fi.parse(reading(1800, BAD[1])), "emos")}}
    good = {"SERIALAAAA": {"base": "emos", **fi.verdict(
        fi.parse(reading(0, GOOD)), fi.parse(reading(1800, GOOD)), "emos")}}
    assert "**ISSUES.**" in report.build("9.9.9", controls, {"views": {}}, None, bad)
    text = report.build("9.9.9", controls, {"views": {}}, None, good)
    assert "**PASS.**" in text and "## Flash writes while idle" in text and "SERIALAAAA" not in text
