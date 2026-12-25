"""
#263: the device lights the listening ring locally at its own wake crossing.

The crossing used to travel to the controller and wait for leds_listening
to come back — measured at +522ms before the ring moved, on a link whose
control-plane tail reaches 2s (#139). The fix has two halves that must both
exist: the controller hands the device its current listening animation in
the config push, and the device draws it before reporting the crossing.
"""

import re
from pathlib import Path

import _sources

CONTROLLER = Path(__file__).resolve().parents[1]
ROOT = CONTROLLER.parent


def test_the_controller_pushes_the_listening_anim_at_registration():
    src = (CONTROLLER / "em_controller.py").read_text()
    block = src[src.index("device.led_scene     = em_scenes.resolve(config)"):]
    assert "em_leds.ring_on_connect(device)" in block[:200], \
        "registration must hand the ring over right after resolving the scene"
    body = _sources.def_source("ring_on_connect")
    assert '"listeningAnim"' in body, \
        "registration must hand the device its listening animation"
    assert "led_anim_capable" in body, \
        "firmware without local animation must keep the old behaviour"


def test_the_controller_updates_it_on_a_live_scene_change():
    """
    Without this, a scene changed on the dashboard lights the ring locally
    in the OLD colours until the device happens to reconnect — the same
    'mirrored at registration but not live' shape test_config_mirrors
    exists for.
    """
    src = _sources.def_source("apply_live_config")
    body = src[src.index("live.led_scene = em_scenes.resolve(effective)"):]
    body = body[:1200]
    assert '"listeningAnim"' in body, \
        "a live scene change must refresh the device's cached animation"


def test_the_device_draws_locally_before_reporting_the_crossing():
    src = (ROOT / "device" / "cmd" / "server.go").read_text()
    fn = src[src.index("func onWakeCrossing"):]
    fn = fn[:fn.index("\nfunc ", 1)]
    draw = fn.index("srv.StartProvisional(spec)")
    send = fn.index("cc.SendOwwWake(")
    assert draw < send, \
        "the local draw must precede the report - drawing after is the bug"
    # Only devices that actually trigger locally may do this; shadow mode
    # and muted crossings keep their existing paths.
    assert fn.index("OnDeviceOn") < draw, \
        "shadow-mode crossings must not light the turn ring"
    assert "IsMuted()" in fn[:fn.index("srv.StartProvisional(spec)")], \
        "a muted crossing is suppressed, not announced"


def test_a_session_the_echo_ends_itself_puts_its_ring_out():
    """A wake nobody answered closed the mic after 3s and stayed green for the
    ring's 30s TTL (VVV, 2026-12-24)."""
    src = (ROOT / "device" / "cmd" / "server.go").read_text()
    cb = src[src.index("dataClient.OnListenEnd("):]
    assert "s.ClearProvisional()" in cb[:cb.index("\n\t})")]


def test_the_go_config_message_carries_the_field():
    src = (ROOT / "device" / "internal" / "config" / "config.go").read_text()
    assert re.search(r'ListeningAnim\s+json\.RawMessage\s+`json:"listeningAnim,omitempty"`', src), \
        "the wire field must exist with the exact tag the controller sends"


def test_the_arbitration_loser_gets_its_ring_turned_off():
    """
    #326: the flip side of drawing locally. The device lights the ring at
    its own crossing, before arbitration has happened, so a device that
    loses is lit with nothing on its path to darken it — leds_off and
    _leds_turn_end are both on the turn path a ceding device never reaches.
    It used to burn until listening_anim's 30s TTL expired.

    The branch now has TWO exits — a device standing down because it has no
    Home Assistant behind it, and a device that lost arbitration — and they
    end differently on purpose: the first plays the no_ha cue, the second
    goes plain dark. Slice to the ceding one specifically, or this passes on
    the wrong path's code.
    """
    src = _sources.def_source("_stream_listen")
    branch = src[src.index("if not serves or won_by != device.device_id:"):]
    # The no-HA sub-branch ends at its own `continue`; ceding is what follows.
    stand = branch.index("if not serves:")
    cede  = branch[branch.index("continue", stand) + len("continue"):]
    cede  = cede[:cede.index("continue")]
    # Comments on this path necessarily discuss the call they exclude.
    code = "\n".join(
        line for line in cede.splitlines() if not line.lstrip().startswith("#")
    )
    assert "leds_off(device)" in code, \
        "a ceding device must be told to darken its ring"
    assert "leds_turn_end" not in code, \
        "the loser had no turn, so it gets plain off, not an outcome cue"

    # And the two exits must stay distinguishable: the stand-down path is the
    # one that cues, and reading it as a cede would take the cue away exactly
    # on a multi-device fleet, which is how this was reported.
    standdown = branch[stand:branch.index("continue", stand)]
    assert "em_leds.leds_turn_end(device)" in standdown, \
        "a device with no HA cues its state whether or not another Echo won"


def test_the_private_path_darkens_a_loser_and_cues_a_device_with_no_ha():
    """The same two exits on the private-listening path (docs/listening.md),
    which returns where the stream path continues. Both must also close the
    session, or the Echo keeps sending until its own ack timeout."""
    body = _sources.def_source("_private_wake_turn")
    branch = body[body.index("if not serves or won_by != device.device_id:"):]
    branch = branch[:branch.index("await device.listen_ack(session)")]
    code = "\n".join(l for l in branch.splitlines() if not l.lstrip().startswith("#"))
    assert "listen_close(session" in code
    standdown = code[code.index("if not serves:"):code.index("else:")]
    cede = code[code.index("else:"):]
    assert "em_leds.leds_turn_end(device)" in standdown
    assert "leds_off(device)" in cede and "leds_turn_end" not in cede
