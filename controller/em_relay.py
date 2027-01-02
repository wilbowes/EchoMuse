"""
The controller's end of the relay: how an Echo away from home reaches it.

docs/relay-security.md is the threat model and the protocol; rule numbers here
refer to it. The relay is untrusted. This module carries opaque bytes between
it and a private listener, where the ordinary device link runs: TLS to the
Echo's pinned CA, then its token, under em_linkauth.decide_relayed.
"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import hashlib
import hmac
import json
import logging
import os
import random
import re
import socket
import ssl
from collections.abc import Awaitable, Callable

import websockets
from websockets.asyncio.client import connect as ws_connect

import em_endpoints
import em_tasks
import em_tcp

log = logging.getLogger("echomuse.relay")

PROTO_LABEL = "echomuse-relay/1"
# The relay this controller was tested with: relay/main.go's version.
RELAY_VERSION = "1.1.0"
MAX_FRAME = 65536
READ_CHUNK = 32768
HANDSHAKE_S = 10.0
# Across the fleet. The relay cannot be trusted to keep to its own limits.
MAX_STREAMS = 128
STREAMS_PER_ECHO = 8   # relay/hub.go maxStreamsPerEcho: fewer here reads as abuse
# Telling the relay who may connect, and what one that reads slowly may leave
# queued here. Its pings are answered past the queue limit websockets keeps.
PUSH_S = 5.0
MAX_QUEUED = 1024 * 1024
# Streams asked for and refused in one minute before the session is dropped. A
# few are a removal crossing an open in flight, or an Echo on bad WiFi.
MAX_BAD_OPENS = 20
BACKOFF_S = (1, 2, 5, 10, 30, 60)

_VERSION = re.compile(r"^[A-Za-z0-9._-]{1,40}\Z")
_KEY = re.compile(r"^[A-Za-z0-9+/]{43}=$")
# Sent back as a header, so nothing else may be in it.
_STREAM_ID = re.compile(r"[A-Za-z0-9+/=]{1,64}")
STREAM_HEADER = "X-Relay-Stream"   # streamHeader in relay/server.go


class Refused(Exception):
    """The relay sent something this protocol does not allow."""


def outdated(version: str | None) -> bool:
    """Whether a relay is older than the one we ship. One that sends no
    version, or not one of ours, is told to update too."""
    try:
        got = tuple(int(n) for n in (version or "").split("."))
    except ValueError:
        return True
    return got < tuple(int(n) for n in RELAY_VERSION.split("."))


def valid_key(key) -> bool:
    """Whether `key` is a base64 32-byte public key, in its one spelling."""
    if not isinstance(key, str) or not _KEY.match(key):
        return False
    return base64.b64encode(base64.b64decode(key)).decode() == key


def host_problem(host: str) -> str | None:
    """Why `host` cannot name a relay, or None. A name, never an address: its
    certificate is checked, and a relay has to be able to move."""
    if why := em_endpoints.host_problem(host):
        return why
    if "." not in host or ":" in host or host.rsplit(".", 1)[-1].isdigit():
        return "must be a full host name, not an address"
    return None


def signed_text(role: str, host: str, subject: str, nonce: str) -> bytes:
    return "\n".join((PROTO_LABEL, role, host, subject, nonce)).encode()


def load_home_key(tls_dir: str):
    """This controller's relay identity, made on first use and kept."""
    from cryptography.hazmat.primitives import serialization
    from cryptography.hazmat.primitives.asymmetric import ed25519

    path = os.path.join(tls_dir, "relay.key")
    try:
        with open(path, "rb") as f:
            key = serialization.load_pem_private_key(f.read(), password=None)
        if not isinstance(key, ed25519.Ed25519PrivateKey):
            raise ValueError(f"{path} is not an Ed25519 key")
        return key
    except FileNotFoundError:
        pass
    key = ed25519.Ed25519PrivateKey.generate()
    pem = key.private_bytes(serialization.Encoding.PEM,
                            serialization.PrivateFormat.PKCS8,
                            serialization.NoEncryption())
    # Whole or absent: a torn key file would change every Echo's home id.
    tmp = path + ".tmp"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "wb") as f:
        f.write(pem)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)
    return key


def public_key(key) -> str:
    return base64.b64encode(key.public_key().public_bytes_raw()).decode()


def home_id(key) -> str:
    return hashlib.sha256(key.public_key().public_bytes_raw()).hexdigest()


def answer(key, role: str, host: str, subject: str, code: str, raw) -> str:
    """The reply to the relay's challenge `raw`."""
    try:
        msg = json.loads(raw)
        nonce = msg["nonce"]
        ok = (msg["v"] == 1 and isinstance(nonce, str)
              and len(base64.b64decode(nonce, validate=True)) == 32)
    except (ValueError, KeyError, TypeError) as e:
        raise Refused("bad challenge") from e
    if not ok:
        raise Refused("bad challenge")
    text = signed_text(role, host, subject, nonce)
    out = {"v": 1, "key": public_key(key),
           "sig": base64.b64encode(key.sign(text)).decode()}
    if role == "accept":
        out["id"] = subject
    if role == "home" and code:
        out["code"] = base64.b64encode(
            hmac.new(code.encode(), text, hashlib.sha256).digest()).decode()
    return json.dumps(out)


def explain(e: Exception) -> str:
    """A failed connection in the owner's words, by type and never by the
    text of the message, which differs between systems."""
    if isinstance(e, socket.gaierror):
        return "No server has that address."
    if isinstance(e, ssl.SSLCertVerificationError):
        return "Its certificate is not valid for that address."
    if isinstance(e, websockets.exceptions.ConnectionClosed):
        return "It closed the connection. Check that the relay has this access code."
    if isinstance(e, (TimeoutError, OSError)):
        return "It did not answer."
    return "It answered, but not as an EchoMuse relay."


class _Dial(ws_connect):
    """connect(), without following redirects: they would let the relay send
    this controller to any address on its own network."""

    def process_redirect(self, exc: Exception) -> Exception:
        return exc


async def watch_queue(ws) -> None:
    """Drop a connection whose far end has us holding too much. For BOTH ends of
    a stream: the relay can flood either with pings and leave the answers here."""
    while True:
        await asyncio.sleep(0.25)
        if ws.transport.get_write_buffer_size() > MAX_QUEUED:
            log.warning("a relayed connection is not being read - dropping it")
            ws.transport.abort()
            return


@contextlib.asynccontextmanager
async def watched(ws):
    """watch_queue for the whole of a dial, the greeting and the close
    included: a relay can flood before it says ready."""
    watch = asyncio.create_task(watch_queue(ws))
    try:
        yield
    finally:
        try:
            await ws.close()
        finally:
            watch.cancel()


class Relay:
    """One controller's standing connection to one relay."""

    def __init__(self, host: str, key, local_path: str,
                 allowed: Callable[[], Awaitable[list[str]]],
                 code: str = "", base_url: str | None = None):
        self.host = host.lower().rstrip(".")
        self.key = key
        self.local_path = local_path
        self.code = code
        self._allowed_fn = allowed
        # Only tests pass base_url. Outside them the relay is always wss.
        self._base = base_url or f"wss://{self.host}"
        self._ssl = ssl.create_default_context() if self._base.startswith("wss://") else None
        self._ws = None
        self._allow: set[str] = set()
        self._streams: set[asyncio.Task] = set()
        self._push_lock = asyncio.Lock()
        self._bad_opens, self._bad_since = 0, float("-inf")
        self.connected = False
        self.last_error: str | None = None
        self.version: str | None = None

    def _dial(self, role: str, stream_id: str | None = None):
        # The id tells the relay this dial was asked for, so that a neighbour on
        # the same public address cannot use up our allowance (STREAM_HEADER).
        return _Dial(f"{self._base}/v1/{role}", ssl=self._ssl,
                          max_size=MAX_FRAME, compression=None, proxy=None,
                          open_timeout=HANDSHAKE_S, close_timeout=2,
                          ping_interval=20, ping_timeout=30,
                          additional_headers={STREAM_HEADER: stream_id} if stream_id else None)

    async def _greet(self, ws, role: str, subject: str = "") -> dict:
        em_tcp.tune(ws.transport.get_extra_info("socket"))
        async with asyncio.timeout(HANDSHAKE_S):
            await ws.send(answer(self.key, role, self.host, subject,
                                 self.code, await ws.recv()))
            ready = json.loads(await ws.recv())
            if ready.get("type") != "ready":
                raise Refused("no ready")
            return ready

    async def push_allowed(self) -> None:
        """Send the current list. Call after any change: the relay closes the
        streams of an Echo that is no longer on it (rule 6)."""
        async with self._push_lock:
            echoes = sorted(k for k in await self._allowed_fn() if valid_key(k))
            self._allow = set(echoes)
            ws = self._ws
            if ws is None:
                return
            try:
                async with asyncio.timeout(PUSH_S):
                    await ws.send(json.dumps({"type": "allow", "echoes": echoes}))
            except TimeoutError:
                ws.transport.abort()   # its streams go with it (rule 7)
                raise

    async def run(self) -> None:
        tries = 0
        loop = asyncio.get_running_loop()
        while True:
            began = loop.time()
            try:
                await self._session()
            except asyncio.CancelledError:
                raise
            except Exception as e:  # noqa: BLE001  every cause ends in a redial
                self.last_error = explain(e)
                log.warning(f"relay connection lost: {type(e).__name__}")   # never its text: the relay writes that
            if loop.time() - began > 60:
                tries = 0
            wait = BACKOFF_S[min(tries, len(BACKOFF_S) - 1)]
            tries += 1
            # Spread out, so a relay restart is not met by every home at once.
            await asyncio.sleep(wait * random.uniform(0.5, 1.5))

    async def _session(self) -> None:
        async with self._dial("home") as ws, watched(ws):
            ready = await self._greet(ws, "home")
            v = ready.get("version")
            self.version = v if isinstance(v, str) and _VERSION.match(v) else None
            self._ws = ws
            self._bad_opens = 0
            try:
                await self.push_allowed()
                self.connected, self.last_error = True, None
                log.info("connected to the relay")
                async for raw in ws:
                    msg = json.loads(raw)
                    if msg.get("type") == "open":
                        self._open(msg)
            finally:
                self._ws, self.connected = None, False
                # Not a polite close: that waits for a relay that reads slowly
                # to take everything queued, and stopping waits with it.
                ws.transport.abort()
                for t in list(self._streams):
                    t.cancel()

    def _open(self, msg: dict) -> None:
        stream_id = msg.get("id")
        if (msg.get("echo") not in self._allow or not isinstance(stream_id, str)
                or not _STREAM_ID.fullmatch(stream_id)
                or len(self._streams) >= min(MAX_STREAMS, STREAMS_PER_ECHO * len(self._allow))):
            now = asyncio.get_running_loop().time()
            if now - self._bad_since > 60:
                self._bad_since, self._bad_opens = now, 0
            self._bad_opens += 1
            if self._bad_opens == 1:
                log.warning("relay asked for a stream this controller does not allow")
            if self._bad_opens > MAX_BAD_OPENS:
                raise Refused("asked for too many streams it may not have")
            return
        t = em_tasks.spawn(self._stream(stream_id))
        self._streams.add(t)
        t.add_done_callback(self._streams.discard)

    async def _stream(self, stream_id: str) -> None:
        """Carry one Echo connection to the private listener."""
        writer = None
        try:
            async with self._dial("accept", stream_id) as ws, watched(ws):
                await self._greet(ws, "accept", stream_id)
                async with asyncio.timeout(HANDSHAKE_S):
                    reader, writer = await asyncio.open_unix_connection(self.local_path)
                copies = [asyncio.create_task(_to_listener(ws, writer)),
                          asyncio.create_task(_to_relay(reader, ws))]
                try:
                    await asyncio.wait(copies, return_when=asyncio.FIRST_COMPLETED)
                finally:
                    for c in copies:
                        c.cancel()
                    await asyncio.gather(*copies, return_exceptions=True)
        except (OSError, TimeoutError, ValueError, Refused,
                websockets.exceptions.WebSocketException) as e:
            log.info(f"relayed connection ended: {type(e).__name__}")
        finally:
            if writer is not None:
                writer.close()
                with contextlib.suppress(OSError):
                    await writer.wait_closed()


async def _to_listener(ws, writer) -> None:
    async for data in ws:
        if not isinstance(data, bytes):
            return
        writer.write(data)
        await writer.drain()


async def _to_relay(reader, ws) -> None:
    while data := await reader.read(READ_CHUNK):
        await ws.send(data)
