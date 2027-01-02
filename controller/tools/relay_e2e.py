"""
An Echo finding its way home, end to end: the firmware's own link client, the
real relay, and this controller's relay client and gate.

Run in a container with no network: it writes to /data/local/etc/echomuse.
  relay_e2e.py <relay binary> <compiled internal/client test binary>
"""

import asyncio
import json
import os
import socket
import subprocess
import sys
import tempfile

import websockets

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
import em_db as db  # noqa: E402
import em_link_gate  # noqa: E402
import em_pki  # noqa: E402
import em_relay  # noqa: E402

HOST, CODE, ETC = "relay.example.com", "c" * 32, "/data/local/etc/echomuse"


async def main(relay_bin: str, echo_bin: str) -> int:
    from cryptography.hazmat.primitives import serialization as ser
    from cryptography.hazmat.primitives.asymmetric import ed25519
    import base64

    tmp = tempfile.mkdtemp()
    db.init(tmp + "/t.db")
    tls = em_pki.ensure_pki(tmp + "/t.db")
    home, echo = em_relay.load_home_key(tls), ed25519.Ed25519PrivateKey.generate()
    db.register_new_device("G0X", "192.0.2.4", "v1")
    db.approve_device("G0X", "Nan's", None)
    db.set_device_token("G0X", "tok")
    db.confirm_device_token("G0X", "tok")
    db.set_relay_key("G0X", em_relay.public_key(echo))
    db.set_relay_enabled("G0X", True)
    db.relay_listening_ok = lambda _d: True

    os.makedirs(ETC, exist_ok=True)
    seed = echo.private_bytes(ser.Encoding.Raw, ser.PrivateFormat.Raw, ser.NoEncryption())
    for name, body in (("ca.pem", em_pki.ca_pem(tls)), ("token", "tok"),
                       ("relay.key", base64.b64encode(seed).decode()),
                       ("relay.json", json.dumps({"host": HOST, "home": em_relay.home_id(home)}))):
        with open(f"{ETC}/{name}", "w") as f:
            f.write(body)

    seen: list[str] = []

    async def device(ws):
        em_link_gate.mark_relayed(ws)
        plane = ws.request.path
        first = json.loads(await ws.recv()) if not plane.startswith("/shell") else {}
        if not await em_link_gate.link_auth_ok(ws, "G0X", True, plane):
            seen.append(plane + " REFUSED")
            return
        seen.append(f"{plane} {first.get('type', '')}".strip())
        if plane == "/control":
            await ws.send(json.dumps({"type": "ack", "features": []}))
            await asyncio.sleep(1)
            if seen.count("/control register") == 1:
                await asyncio.sleep(1)
                ws.transport.abort()   # a drop: it must come back by itself
                return
            await ws.send(json.dumps({"type": "shell_open"}))
        await ws.wait_closed()

    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    env = {"PORT": str(port), "RELAY_HOST": HOST, "RELAY_ACCESS_CODE": CODE, "RELAY_BEHIND_TLS_PROXY": "1",
           "RELAY_ADDR_HEADER": "x-client-ip"}
    relay = subprocess.Popen([relay_bin], env=env)

    async def allowed():
        return db.relay_keys()
    try:
        async with websockets.unix_serve(device, tmp + "/s", ssl=em_pki.server_ssl_context(tls)):
            client = em_relay.Relay(HOST, home, tmp + "/s", allowed, code=CODE, base_url=f"ws://127.0.0.1:{port}")
            task = asyncio.create_task(client.run())
            async with asyncio.timeout(10):
                while not client.connected:
                    await asyncio.sleep(0.05)
            p = await asyncio.create_subprocess_exec(
                echo_bin, "-test.run", "TestRelayEndToEnd", "-test.v", "-test.timeout", "55s",
                env={**os.environ, "EM_RELAY_E2E": f"ws://127.0.0.1:{port}"})
            code = await p.wait()
            task.cancel()
    finally:
        relay.kill()
    print("planes:", seen)
    ok = code == 0 and seen.count("/control register") == 2 and "/data identify" in seen \
        and "/shell/G0X" in seen and not any("REFUSED" in s for s in seen)
    print("PASS" if ok else "FAIL")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(asyncio.run(main(*sys.argv[1:3])))
