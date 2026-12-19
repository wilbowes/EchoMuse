"""
Media URLs reach ffmpeg, so only http(s) may, and ffmpeg itself is told so
with a protocol whitelist (2026-12-19).
"""

import asyncio
import http.server
import io
import shutil
import socket
import subprocess
import threading
import wave

import pytest

import em_player


@pytest.mark.parametrize("url, ok", [
    ("http://ha.local:8123/api/tts_proxy/x.mp3", True),
    ("HTTPS://music.example/stream", True),
    ("gopher://127.0.0.1:6379/_x", False),
    ("file:///data/recordings/a.wav", False),
    ("/media/song.mp3", False),
    ("concat:http://a|http://b", False),
    ("unix:/run/docker.sock", False),
    ("http:///nohost", False),
    ("", False),
    (None, False),
])
def test_media_url_problem(url, ok):
    assert (em_player.media_url_problem(url) is None) == ok


def test_a_refused_url_never_starts_a_session(monkeypatch):
    made = []
    monkeypatch.setattr(em_player, "_session", lambda d: made.append(d))
    asyncio.run(em_player.play("G090XXXXXXXX0001", "gopher://127.0.0.1:1/_x"))
    assert made == []


def _decoder_args(url):
    captured = {}

    async def fake_exec(*args, **kw):
        captured["args"] = list(args)
        raise RuntimeError("captured")

    s = em_player.MediaSession("G090XXXXXXXX0001")
    orig = asyncio.create_subprocess_exec
    asyncio.create_subprocess_exec = fake_exec
    try:
        with pytest.raises(RuntimeError):
            asyncio.run(s._spawn_decoder(url, 0.0))
    finally:
        asyncio.create_subprocess_exec = orig
    return captured["args"]


def test_the_whitelist_comes_before_the_input():
    args = _decoder_args("http://example/a.mp3")
    w, i = args.index("-protocol_whitelist"), args.index("-i")
    assert w < i and args[w + 1] == em_player.FFMPEG_PROTOCOLS


@pytest.mark.skipif(not shutil.which("ffmpeg"), reason="needs ffmpeg")
def test_real_ffmpeg_plays_http_and_refuses_gopher():
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(1); w.setsampwidth(2); w.setframerate(48000)
        w.writeframes(b"\0\0" * 4800)
    body = buf.getvalue()

    class H(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("Content-Type", "audio/wav")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        def log_message(self, *a):
            pass

    srv = http.server.HTTPServer(("127.0.0.1", 0), H)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    got = []
    lst = socket.socket(); lst.bind(("127.0.0.1", 0)); lst.listen(1); lst.settimeout(3)

    def accept():
        try:
            c, _ = lst.accept(); got.append(c.recv(200)); c.close()
        except OSError:
            pass
    threading.Thread(target=accept, daemon=True).start()
    try:
        ok_url = f"http://127.0.0.1:{srv.server_port}/a.wav"
        r = subprocess.run(_decoder_args(ok_url), capture_output=True, timeout=20)
        assert r.returncode == 0 and len(r.stdout) > 0, r.stderr[-300:]

        bad = f"gopher://127.0.0.1:{lst.getsockname()[1]}/_PING%0d%0a"
        r = subprocess.run(_decoder_args(bad), capture_output=True, timeout=20)
        assert r.returncode != 0
        assert got == [], "ffmpeg connected to the gopher target"
    finally:
        srv.shutdown(); lst.close()
