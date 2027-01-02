"""mic_start waits until a private Echo has said how it listens.

An announcement, a ring or a button turn ending all restart the wake stream
through Device.mic_start. Landing before the Echo's first report, on firmware
that boots in the streaming state, that streamed an Echo set to listen
privately (docs/listening.md, "Nor does `unknown`").
"""
import asyncio

import pytest

import em_device
import em_listen

PRIVATE = ["mic", "oww_shadow", "oww_trigger", em_listen.CAPABILITY]


@pytest.mark.parametrize("configured, reported, sent", [
    ("on", None, False),
    ("on", "stream", False),
    ("on", "waiting", False),
    ("off", "waiting", False),
    ("on", "local", True),
    ("on", "degraded", True),
    ("off", None, True),
    ("off", "stream", True),
])
def test_mic_start_only_once_the_echo_has_reported(configured, reported, sent):
    d = em_device.Device("dev1", "192.0.2.1", PRIVATE, None)
    d.oww_on_device = configured
    d.listen_reported = reported
    out = []

    async def send(msg):
        out.append(msg)
    d.send_control = send
    asyncio.run(d.mic_start())
    assert bool(out) is sent, (d.listen_view, out)
