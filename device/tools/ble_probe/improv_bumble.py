"""Provision `ble_probe -improv` from Google's Bumble stack over a virtual radio.

Bumble supplies both the controller ble_probe talks to and the phone, so the
advertisement, the attribute server and the Improv frames are judged by an
implementation that is not ours. No Bluetooth hardware is used.

    pip install bumble
    CGO_ENABLED=0 go build -o /tmp/ble_probe ./tools/ble_probe
    python improv_bumble.py /tmp/ble_probe      # and again with 2: encryption required
"""
import asyncio
import sys

from bumble import hci
from bumble.controller import Controller
from bumble.core import AdvertisingData, UUID
from bumble.device import Device, Peer
from bumble.link import LocalLink
from bumble.transport import open_transport

PORT = 17654
SVC = UUID("00467768-6228-2272-4663-277478268000")


def char(n):
    return UUID(f"00467768-6228-2272-4663-2774782680{n:02d}")


def frame(cmd, data=b""):
    f = bytes([cmd, len(data)]) + data
    return f + bytes([sum(f) & 0xFF])


def wifi(ssid, pw):
    return frame(1, bytes([len(ssid)]) + ssid + bytes([len(pw)]) + pw)


async def until(what, check, timeout=10):
    for _ in range(int(timeout / 0.05)):
        if check():
            return print("ok  ", what)
        await asyncio.sleep(0.05)
    sys.exit(f"FAIL {what}")


def expect(what, got, want):
    if got != want:
        sys.exit(f"FAIL {what}: got {got!r}, want {want!r}")
    print("ok  ", what)


async def session(phone, mtu, body):
    seen = asyncio.get_running_loop().create_future()

    def on_adv(adv):
        if SVC in (adv.data.get(AdvertisingData.COMPLETE_LIST_OF_128_BIT_SERVICE_CLASS_UUIDS) or []):
            if not seen.done():
                seen.set_result(adv)

    phone.on("advertisement", on_adv)
    await phone.start_scanning(active=False)
    adv = await asyncio.wait_for(seen, 10)
    await phone.stop_scanning()
    phone.remove_listener("advertisement", on_adv)
    data = adv.data.get(AdvertisingData.SERVICE_DATA_16_BIT_UUID)
    uuid, payload = data if isinstance(data, tuple) else data[0]
    expect("advert has the service and its data together", (uuid, payload),
           (UUID.from_16_bits(0x4677), bytes([1, 3, 0, 0, 0, 0])))
    conn = await phone.connect(adv.address)
    peer = Peer(conn)
    if mtu:
        await peer.request_mtu(mtu)
    services = await peer.discover_service(SVC)
    expect("service found by its UUID", len(services), 1)
    await services[0].discover_characteristics()
    c = {ch.uuid: ch for ch in services[0].characteristics}
    expect("five characteristics", len(c), 5)
    states, errors, results = [], [], []
    for n, log in ((1, states), (2, errors), (4, results)):
        await c[char(n)].discover_descriptors()
        await c[char(n)].subscribe(lambda v, log=log: log.append(bytes(v)))
    write = lambda b: c[char(3)].write_value(b, with_response=True)
    await body(peer, conn, c, write, states, errors, results)


async def long_write(peer, handle, value, step):
    """Prepare and Execute Write, as a phone does with a value over the MTU."""
    from bumble import att
    for off in range(0, len(value), step):
        part = value[off:off + step]
        await peer.gatt_client.send_request(att.ATT_Prepare_Write_Request(
            attribute_handle=handle, value_offset=off, part_attribute_value=part))
    await peer.gatt_client.send_request(att.ATT_Execute_Write_Request(flags=1))


async def main(probe, mode):
    link = LocalLink()
    async with await open_transport(f"tcp-server:127.0.0.1:{PORT}") as wire:
        Controller("echo", host_source=wire.source, host_sink=wire.sink, link=link)
        proc = await asyncio.create_subprocess_exec(
            probe, "-improv", "50", "-improv-press", "1", "-improv-encrypt", str(mode), "-hci", f"127.0.0.1:{PORT}")
        phone_ctl = Controller("phone", link=link)
        phone = Device.with_hci("phone", hci.Address("F0:F1:F2:F3:F4:F5"), phone_ctl, phone_ctl)
        phone_ctl.host = phone.host
        await phone.power_on()

        async def first(peer, conn, c, write, states, errors, results):
            expect("capabilities", bytes(await c[char(5)].read_value()), b"\x03")
            await write(frame(3))
            await until("device info notified", lambda: results)
            whole = bytes(await c[char(4)].read_value())
            expect("device info read whole", whole[0:1] + whole[2:11], b"\x03\x08EchoMuse")
            expect("device info checksum", whole[-1], sum(whole[:-1]) & 0xFF)
            await write(frame(2))
            await write(wifi(b"home", b"password"))
            await until("refused before the press", lambda: errors[-1:] == [b"\x04"])
            await until("the press reaches the phone", lambda: states[-1:] == [b"\x02"])
            await asyncio.wait_for(conn.pair(), 5)
            await until("a client that pairs is encrypted", lambda: conn.is_encrypted)
            await long_write(peer, c[char(3)].handle, wifi(b"fail", b"password" * 4), 18)
            await until("joining, from a long write", lambda: states[-1:] == [b"\x03"])
            await until("failure reported", lambda: errors[-1:] == [b"\x03"])
            expect("still authorized", states[-1], b"\x02")
            await conn.disconnect()

        async def second(peer, conn, c, write, states, errors, results):
            expect("press did not carry over", bytes(await c[char(1)].read_value()), b"\x01")
            await until("press again", lambda: states[-1:] == [b"\x02"])
            await write(wifi("Café 📶".encode(), b"p" * 63))
            await until("joined", lambda: states[-1:] == [b"\x04"])
            await until("empty result", lambda: results[-1:] == [b"\x01\x00\x01"])
            await conn.disconnect()

        async def required(peer, conn, c, write, states, errors, results):
            from bumble.core import ProtocolError
            await until("the press reaches the phone", lambda: states[-1:] == [b"\x02"])
            try:
                await write(wifi(b"home", b"password"))
                sys.exit("FAIL took a passphrase in the clear")
            except ProtocolError as e:
                expect("refused in the clear, asking to pair", e.error_code, 5)
            await asyncio.wait_for(conn.pair(), 5)
            await until("encrypted", lambda: conn.is_encrypted)
            await write(wifi(b"home", b"password"))
            await until("joined over it", lambda: states[-1:] == [b"\x04"])
            await conn.disconnect()

        if mode == 2:
            print("-- encryption required"); await session(phone, None, required)
            return expect("probe exits cleanly", await asyncio.wait_for(proc.wait(), 10), 0)
        print("-- default MTU"); await session(phone, None, first)
        print("-- MTU 517"); await session(phone, 517, second)
        expect("probe exits cleanly", await asyncio.wait_for(proc.wait(), 10), 0)


MODE = int(sys.argv[2]) if len(sys.argv) > 2 else 0  # -improv-encrypt
PORT += MODE
asyncio.run(asyncio.wait_for(main(sys.argv[1], MODE), 55))
print("PASS")
