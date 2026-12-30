"""
Every frame code an Echo sends on /data means one thing.

Two branches written apart both took 0x09, for wake clips and for Opus turn
audio, and merged without a conflict in the table that documents them: the
controller unpacks Opus first, so it would have taken every wake clip for
speech (2026-12-29). The firmware, the controller and the interface document are
compared here, so a code is claimed in all three or not at all.
"""
import re
from pathlib import Path

import em_ble_gatt
import em_listen
import em_opus
import em_wake_clip
import em_wire

ROOT = Path(__file__).resolve().parents[2]

# firmware constant -> the controller's code for the same frame
UPSTREAM = {
    "frameTypeMic": em_wire.MIC_FRAME_TYPE,
    "frameTypeVADEnd": em_wire.VAD_END_TYPE,
    "frameTypeNoSpeechTimeout": em_wire.VAD_NO_SPEECH_TIMEOUT_TYPE,
    "frameTypeBleAdverts": em_wire.BLE_ADVERTS_TYPE,
    "frameTypeListen": em_listen.FRAME_TYPE,
    "frameTypeBleGatt": em_ble_gatt.FRAME_BLE_GATT,
    "frameTypeOpus": em_opus.FRAME_TYPE,
    "frameTypeWakeClip": em_wake_clip.FRAME_TYPE,
}
# Sent to the Echo only, where the numbers are a separate set.
DOWNSTREAM = {"frameTypeSpeaker", "frameTypeEOS", "frameTypeMusic",
              "frameTypeMusicEOS", "frameTypeVoiceOpus", "frameTypeMusicOpus"}


def _firmware():
    src = (ROOT / "device/internal/client/data.go").read_text()
    return {n: int(v, 16) for n, v in
            re.findall(r"^\s*(frameType\w+)\s*=\s*byte\((0x[0-9A-Fa-f]+)\)", src, re.M)}


def test_every_firmware_code_is_listed_here():
    assert set(_firmware()) == set(UPSTREAM) | DOWNSTREAM


def test_no_code_from_the_echo_means_two_things():
    codes = sorted(UPSTREAM.values())
    assert codes == sorted(set(codes))


def test_both_sides_use_the_same_code():
    fw = _firmware()
    assert {n: fw[n] for n in UPSTREAM} == UPSTREAM


def test_the_interface_document_lists_the_same_codes():
    doc = (ROOT / "docs/device-controller-interface.md").read_text()
    up = doc[doc.index("| `0x01` | mic |"):]
    up = up[:up.index("\n\n")]
    rows = [int(c, 16) for c in re.findall(r"^\| `(0x[0-9A-Fa-f]+)`", up, re.M)]
    assert sorted(rows) == sorted(UPSTREAM.values())


def test_the_interface_document_lists_every_controller_feature():
    doc = (ROOT / "docs/device-controller-interface.md").read_text()
    ack = next(line for line in doc.splitlines() if line.startswith("| `ack` |"))
    listed = ack[ack.index("Current: "):]
    assert set(re.findall(r"`(\w+)`", listed)) == set(em_wire.CONTROLLER_FEATURES)
