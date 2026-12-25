"""
The fake Echo behind the provisioning wizard: two root filesystems and the
bridge the page's fake WebUSB and Web Serial talk to.

The wizard's steps are shell scripts sent over ADB (TWRP) and over the emOS
serial console. Rather than recognising each script and answering it, they
RUN: in a real busybox sh, chrooted into a directory shaped like an Echo Dot
2nd gen in TWRP (amonet 2, FireOS 6 in both slots) or like emOS after its first
boot. Partitions are regular files, so a dd that writes the boot partition
really writes it and the read-back really reads it; a script the wizard changes
keeps working as long as it asks the device things a real one would answer.

What is faked, and only this:
  - Commands Android/TWRP has and busybox does not, or that would touch the
    host kernel: getprop, mount, umount, twrp, reboot, bcbtool (TWRP); uname,
    stty, ip, wpa_cli (emOS). Shell scripts in /sbin, written below.
  - `[ -b FILE ]` reads as `[ -f FILE ]` (BLOCK_TEST): a partition here is a
    regular file, and making real block devices needs privileges.
  - The sandbox: one container (`alpine`, --network none, four capabilities,
    no mknod) that only ever runs `chroot <root> /sbin/sh -c <cmd>`, the
    command passed as an argument and never through a host shell. `reboot`
    and `mount` are shims, so nothing reaches the host kernel.

Everything is deterministic (fixed seeds), so md5s in the wizard transcript
are the same on every run and a regenerated screenshot only changes when the
dashboard does. No real serials, MACs, SSIDs or addresses: serials are
G090XXXXDEMO000n, BSSIDs locally administered (02:00:5e:...), addresses
RFC 5737.
"""

from __future__ import annotations

import asyncio
import base64
import gzip
import hashlib
import json
import os
import random
import re
import shutil
import struct
import subprocess
from pathlib import Path

from aiohttp import web

SANDBOX_IMAGE = "alpine:3.21"

# A partition is a file here. Every other test in the wizard's scripts works
# unchanged on a regular file; this one cannot.
BLOCK_TEST = re.compile(r"\[ (! )?-b ")

PARTITIONS = {          # pN -> GPT name, shaped like biscuit under amonet 2's TWRP
    1: "tee1", 2: "tee2", 3: "misc", 4: "expdb", 5: "lk_a", 6: "lk_b",
    10: "boot_a", 11: "boot_b", 12: "cache", 13: "system_a", 14: "system_b",
    15: "userdata",
}
BOOT_PART_BYTES = 16 * 1024 * 1024
LK_AMONET2 = bytes.fromhex("88168858407b0500")      # dashboard _amonetLk -> 2

# Applets the shims replace, so busybox's own (which would ask the host
# kernel) are never linked.
# `su` too: TWRP has none, and the wizard installs its own shim when it
# finds none (busybox su would answer "unknown user root" instead).
SHIMMED = {"mount", "umount", "reboot", "poweroff", "halt", "uname", "stty", "ip", "su"}

SCAN = [  # bssid, MHz, dBm, flags, ssid — all invented (docs/screens/quickstart-shots.md)
    ("02:00:5e:10:00:01", 5180, -48, "[WPA2-PSK-CCMP][ESS]", "HomeNet"),
    ("02:00:5e:10:00:02", 2437, -52, "[WPA2-PSK-CCMP][ESS]", "HomeNet"),
    ("02:00:5e:10:00:03", 2462, -61, "[WPA2-PSK-CCMP][ESS]", "HomeNet-IoT"),
    ("02:00:5e:10:00:04", 5955, -77, "[WPA2-SAE-CCMP][ESS]", "Neighbour-6E"),
]


def _w(path: Path, text: str | bytes, mode: int | None = None) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.is_symlink():       # an applet link: replace it, never write through it
        path.unlink()
    if isinstance(text, str):
        text = text.encode()
    path.write_bytes(text)
    if mode is not None:
        path.chmod(mode)


_BUSYBOX: tuple[bytes, bytes, list[str]] | None = None


def _alpine_busybox() -> tuple[bytes, bytes, list[str]]:
    """The sandbox image's own busybox and the musl loader it needs: the same
    binary on every host (a distro's static busybox varies by build; Ubuntu's
    has no base64, which the wizard requires of a recovery)."""
    global _BUSYBOX
    if _BUSYBOX is None:
        get = lambda *c: subprocess.run(["docker", "run", "--rm", "--network", "none",  # noqa: E731
                                         SANDBOX_IMAGE, *c], capture_output=True, check=True).stdout
        _BUSYBOX = (get("cat", "/bin/busybox"), get("cat", "/lib/ld-musl-x86_64.so.1"),
                    get("busybox", "--list").decode().split())
    return _BUSYBOX


def _busybox_into(root: Path) -> None:
    bb, ld, applets = _alpine_busybox()
    sbin = root / "sbin"
    _w(sbin / "busybox", bb, 0o755)
    _w(root / "lib/ld-musl-x86_64.so.1", ld, 0o755)
    (root / "lib/libc.musl-x86_64.so.1").symlink_to("ld-musl-x86_64.so.1")
    for a in applets:
        if a not in SHIMMED and a != "busybox" and not (sbin / a).exists():
            (sbin / a).symlink_to("busybox")
    for d in ("dev", "tmp", "proc/sys/vm", "run"):
        (root / d).mkdir(parents=True, exist_ok=True)
    for n in ("null", "zero", "urandom"):
        (root / "dev" / n).touch()          # bind-mount points for the sandbox


# ── Boot images ──────────────────────────────────────────────────────────────

def _mtk(name: str, body: bytes) -> bytes:
    """MediaTek's 512-byte wrapper, as biscuit's kernel and ramdisk carry it."""
    head = struct.pack("<II32s", 0x58881688, len(body), name.encode())
    return head + b"\xff" * (512 - len(head)) + body


def _pad(b: bytes, page: int) -> bytes:
    return b + bytes(-len(b) % page)


def boot_image(cmdline: str, seed: int, ramdisk_note: bytes, page: int = 2048) -> bytes:
    """An Android v0 boot image whose kernel the wizard reads as 32-bit ARM
    (zImage magic at +0x24, dashboard _kernelArchOf). Contents are noise."""
    rnd = random.Random(seed)
    zimage = bytearray(rnd.randbytes(3 * 1024 * 1024 + 4321))
    struct.pack_into("<III", zimage, 0x24, 0x016F2818, 0, len(zimage))
    kernel = _mtk("KERNEL", bytes(zimage))
    ramdisk = _mtk("ROOTFS", gzip.compress(ramdisk_note + rnd.randbytes(200_000), mtime=0))
    # mkbootimg's id: the wizard's bootImageIntact refuses a slot without it.
    sha = hashlib.sha1()
    for part in (kernel, ramdisk, b""):
        sha.update(part + struct.pack("<I", len(part)))
    hdr = struct.pack("<8s10I16s512s32s1024s", b"ANDROID!",
                      len(kernel), 0x40008000, len(ramdisk), 0x45000000, 0, 0x40F00000,
                      0x4E000000, page, 0, 0, b"", cmdline.encode(), sha.digest(), b"")
    return _pad(hdr, page) + _pad(kernel, page) + _pad(ramdisk, page)


STOCK_CMDLINE = "bootopt=64S3,32N2,32N2 buildvariant=user"
EMOS_CMDLINE = STOCK_CMDLINE + " emos.system=/dev/block/mmcblk0p13 ramoops.mem_address=0x44400000"


def emos_build(out: Path) -> dict:
    """What the controller's /api/provision/emos_image would hand back: the
    page is served this (shoot.mjs routes that one request), since a real
    build needs the emOS init from GitHub. Returns the response headers."""
    img = boot_image(EMOS_CMDLINE, seed=2, ramdisk_note=b"emos init")
    _w(out, img)
    hdr = struct.unpack_from("<8s10I", img)
    return {
        "md5": hashlib.md5(img).hexdigest(),
        "info": {"zimage_size": hdr[1] - 512, "dtb_size": 98304, "kernel_patched": False,
                 "ramdisk_size": hdr[3], "cmdline": EMOS_CMDLINE},
    }


def server_binary(out: Path, version: str) -> None:
    """Passes the wizard's _serverBinaryVerdict: a 32-bit ARM ELF carrying
    our module path. Not a program."""
    rnd = random.Random(3)
    elf = bytearray(rnd.randbytes(2 * 1024 * 1024))
    elf[0:20] = b"\x7fELF\x01\x01\x01" + bytes(9) + b"\x02\x00\x28\x00"
    tag = f"github.com/wilbowes/EchoMuse/ {version} demo build".encode()
    elf[4096:4096 + len(tag)] = tag
    _w(out, bytes(elf))


# ── TWRP ─────────────────────────────────────────────────────────────────────

TWRP_SHIMS = {
    "getprop": r"""#!/sbin/sh
P=/.em/props
if [ -z "$1" ]; then sed 's/^\([^=]*\)=\(.*\)$/[\1]: [\2]/' $P; exit 0; fi
grep -m1 "^$1=" $P | cut -d= -f2-
""",
    # mount: no args lists /proc/mounts as busybox does; SRC DIR "mounts" a
    # partition by linking DIR to its tree under /.em/fs.
    "mount": r"""#!/sbin/sh
M=/proc/mounts
if [ $# -eq 0 ]; then
  while read s d t o r; do echo "$s on $d type $t ($o)"; done < $M; exit 0; fi
o=rw; t=ext4; a=""
while [ $# -gt 0 ]; do case "$1" in
  -o) o=$2; shift 2;; -t) t=$2; shift 2;; *) a="$a $1"; shift;; esac; done
set -- $a
if [ $# -eq 1 ]; then grep -q " $1 " $M && exit 0
  echo "mount: can't find $1 in /etc/fstab" >&2; exit 255; fi
b=${1##*/}
[ -d "/.em/fs/$b" ] || { echo "mount: mounting $1 on $2 failed: Invalid argument" >&2; exit 255; }
rmdir "$2" 2>/dev/null; ln -s "/.em/fs/$b" "$2"
echo "$1 $2 $t $o 0 0" >> $M
""",
    "umount": r"""#!/sbin/sh
[ -L "$1" ] && { rm "$1"; mkdir "$1"; }
grep -v " $1 " /proc/mounts > /tmp/.em_m; cat /tmp/.em_m > /proc/mounts; rm -f /tmp/.em_m
""",
    "twrp": r"""#!/sbin/sh
case "$1" in mount) exit 0;; wipe) echo "Formatting $2..."; exit 0;; esac
echo "TWRP command: $*"
""",
    "reboot": "#!/sbin/sh\ntouch /.em/rebooted\n",
    "bcbtool": r"""#!/sbin/sh
case "$1" in get_active) cat /.em/bcb;; set_active) echo "$2" > /.em/bcb;;
*) echo "usage: bcbtool get_active|set_active <a|b>" >&2; exit 1;; esac
""",
}


# Faults, for the failure-panel screenshots. Each makes the fake fail the way
# real hardware has: `shims` replace a command, `empty` truncates a partition.
FAULTS = {
    # lk_a reads back empty, so Escrow Boot Image cannot tell amonet 1 from 2
    # and refuses before anything is written (donorVerdict, "unreadable").
    # Escrow is not an input step, so its failure panel offers Retry.
    "escrow_lk_unreadable": {"empty": ["dev/block/mmcblk0p5"]},
    # /data fills during Install EchoMuse: the copy of the server binary stops
    # half way, and the wizard's size check refuses it.
    "install_em_disk_full": {"shims": {"cp": r"""#!/sbin/sh
for last; do :; done
case "$last" in
  */server_a) head -c 1048576 "$1" > "$last"
              echo "cp: write error: No space left on device" >&2; exit 1;;
esac
exec /sbin/busybox cp "$@"
"""}},
}


def build_twrp(root: Path, serial: str, fail: str | None = None) -> None:
    if root.exists():
        shutil.rmtree(root)
    _busybox_into(root)
    for name, body in TWRP_SHIMS.items():
        _w(root / "sbin" / name, body, 0o755)
    _w(root / ".em/props", "\n".join([
        "ro.product.model=Echo Dot 2nd Gen", "ro.product.name=omni_biscuit",
        "ro.build.version.release=7.1.2", "ro.build.version.incremental=eng.twrp",
        "ro.build.version.name=", f"ro.serialno={serial}", f"ro.boot.serialno={serial}",
        "ro.twrp.version=3.7.0_9-0", "ro.boot.slot_suffix=_a", ""]))
    _w(root / ".em/bcb", "a\n")
    _w(root / "tmp/recovery.log", "Starting TWRP 3.7.0_9-0 on Thu Jan  1 00:00:00 1970\n")
    _w(root / "proc/mounts", "rootfs / rootfs rw 0 0\ntmpfs /tmp tmpfs rw 0 0\n"
                             "/dev/block/mmcblk0p15 /data ext4 rw 0 0\n")
    _w(root / "etc/recovery.fstab", "/data ext4 /dev/block/by-name/userdata\n")
    blk = root / "dev/block"
    byname = blk / "by-name"
    byname.mkdir(parents=True)
    for n, name in PARTITIONS.items():
        node = blk / f"mmcblk0p{n}"
        node.touch()
        (byname / name).symlink_to(f"/dev/block/mmcblk0p{n}")
        _w(root / f"sys/block/mmcblk0/mmcblk0p{n}/uevent",
           f"MAJOR=179\nMINOR={n}\nDEVNAME=mmcblk0p{n}\nDEVTYPE=partition\n"
           f"PARTN={n}\nPARTNAME={name}\n")
    _w(blk / "mmcblk0p5", LK_AMONET2 + random.Random(5).randbytes(4088))
    _w(blk / "mmcblk0p3", bytes(4096))
    stock = boot_image(STOCK_CMDLINE, seed=1, ramdisk_note=b"stock init")
    for p in (10, 11):
        _w(blk / f"mmcblk0p{p}", stock + bytes(BOOT_PART_BYTES - len(stock)))
    # FireOS 6 in both system slots: nested layout, every file emOS uses.
    for p in (13, 14):
        s = root / f".em/fs/mmcblk0p{p}/system"
        _w(s / "build.prop", "ro.build.version.release=7.1.2\n"
                             "ro.build.version.name=Fire OS 6.5.7.4\n"
                             "ro.build.version.incremental=0001234567\n"
                             "ro.product.model=AEOBC\nro.product.name=biscuit\n")
        for f in ("bin/sh", "bin/linker", "bin/e2fsck", "vendor/bin/wmt_loader",
                  "vendor/bin/wmt_launcher", "vendor/firmware/WIFI_RAM_CODE_8163",
                  "vendor/firmware/WMT_SOC.cfg"):
            _w(s / f, b"placeholder\n")
    # A /data that has run FireOS: its WiFi NVRAM record exists and is kept.
    _w(root / "data/nvram/APCFG/APRDEB/WIFI", bytes(512 + 12))
    if fail:
        for name, body in FAULTS[fail].get("shims", {}).items():
            _w(root / "sbin" / name, body, 0o755)
        for rel in FAULTS[fail].get("empty", []):
            _w(root / rel, b"")


# ── emOS ─────────────────────────────────────────────────────────────────────

EMOS_SHIMS = {
    "uname": "#!/sbin/sh\necho 'Linux emos 3.18.19 #1 SMP PREEMPT armv7l GNU/Linux'\n",
    "stty": "#!/sbin/sh\nexit 0\n",
    "ip": r"""#!/sbin/sh
[ -f /run/wpa/enabled ] || { echo "3: wlan0: <BROADCAST,MULTICAST,UP> mtu 1500"; exit 0; }
echo "3: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500"
echo "    inet 192.0.2.23/24 brd 192.0.2.255 scope global wlan0"
""",
    "wpa_cli": r"""#!/sbin/sh
S=/run/wpa; mkdir -p $S
while [ "${1#-}" != "$1" ]; do shift 2; done
case "$1" in
  ping) echo PONG;;
  scan) echo OK;;
  scan_results) echo "bssid / frequency / signal level / flags / ssid"; cat /etc/em-scan;;
  add_network) echo 0;;
  set_network) [ "$3" = ssid ] && echo "$4" > $S/ssid; echo OK;;
  enable_network) touch $S/enabled; echo OK;;
  save_config|remove_network|select_network) echo OK;;
  list_networks) echo "network id / ssid / bssid / flags";;
  status)
    if [ -f $S/enabled ]; then
      echo "bssid=02:00:5e:10:00:01"; echo "freq=5180"
      printf 'ssid=%b\n' "$(sed 's/../\\x&/g' $S/ssid)"
      echo "id=0"; echo "mode=station"; echo "key_mgmt=WPA2-PSK"
      echo "wpa_state=COMPLETED"; echo "ip_address=192.0.2.23"
    else echo "wpa_state=SCANNING"; fi;;
  *) echo FAIL;;
esac
""",
}


def build_emos(root: Path) -> None:
    if root.exists():
        shutil.rmtree(root)
    _busybox_into(root)
    for name, body in EMOS_SHIMS.items():
        _w(root / "sbin" / name, body, 0o755)
    _w(root / "etc/os-release", "NAME=emOS\nID=emos\nVERSION_ID=demo\n")
    _w(root / "etc/em-scan", "".join(f"{b}\t{f}\t{s}\t{fl}\t{n}\n" for b, f, s, fl, n in SCAN))
    _w(root / "run/net.log", "udhcpc: lease of 192.0.2.23 obtained\n")


# ── The sandbox and the bridge ───────────────────────────────────────────────

class Bridge:
    """HTTP on 127.0.0.1 for the page's fakes: POST /adb runs a command in
    TWRP (stdin base64), POST /serial one console line in emOS. Every command
    is logged to <work>/fake-echo.log, which is what to read when a wizard
    step fails here."""

    def __init__(self, work: Path, serial: str, on_wifi_joined=None):
        self.work = work
        self.serial = serial
        self.on_wifi_joined = on_wifi_joined
        self.roots = work / "echo"
        self.name = f"em-screens-echo-{os.getpid()}"
        self.log = open(work / "fake-echo.log", "a")
        self._joined = False
        self._lock = asyncio.Lock()

    def build(self, fail: str | None = None) -> None:
        build_twrp(self.roots / "twrp", self.serial, fail)
        build_emos(self.roots / "emos")
        self._joined = False

    def start_sandbox(self) -> None:
        subprocess.run(["docker", "rm", "-f", self.name], capture_output=True)
        binds = []
        for r in ("twrp", "emos"):
            for n in ("null", "zero", "urandom"):
                binds += ["-v", f"/dev/{n}:/echo/{r}/dev/{n}"]
        subprocess.run(
            ["docker", "run", "-d", "--rm", "--name", self.name, "--network", "none",
             "--cap-drop", "ALL", "--cap-add", "SYS_CHROOT", "--cap-add", "CHOWN",
             "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER",
             "--pids-limit", "256", "--memory", "512m",
             "-v", f"{self.roots}:/echo", *binds, SANDBOX_IMAGE, "sleep", "infinity"],
            check=True, capture_output=True)

    def stop_sandbox(self) -> None:
        subprocess.run(["docker", "rm", "-f", self.name], capture_output=True)

    async def _run(self, persona: str, cmd: str, stdin: bytes) -> tuple[bytes, int]:
        cmd = BLOCK_TEST.sub(lambda m: f"[ {m.group(1) or ''}-f ", cmd)
        proc = await asyncio.create_subprocess_exec(
            "docker", "exec", "-i", self.name, "/usr/sbin/chroot", f"/echo/{persona}",
            "/sbin/sh", "-c", f"export PATH=/sbin; cd /; {cmd}",
            stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT)
        out, _ = await asyncio.wait_for(proc.communicate(stdin), 120)
        # A partition write that took no time prints a "went to cache" warning
        # in the transcript; eMMC speed keeps the transcript a real one.
        if re.search(r"\bof=/dev/block/", cmd):
            await asyncio.sleep(0.6)
        self.log.write(f"[{persona}] $ {cmd[:400]}\n  -> rc={proc.returncode} "
                       f"{len(out)} bytes: {out[:300]!r}\n")
        self.log.flush()
        return out, proc.returncode

    async def _adb(self, request: web.Request) -> web.Response:
        body = await request.json()
        stdin = base64.b64decode(body.get("stdin") or "")
        async with self._lock:
            out, rc = await self._run("twrp", body["cmd"], stdin)
        return self._json({"out": base64.b64encode(out).decode(), "rc": rc})

    async def _serial(self, request: web.Request) -> web.Response:
        body = await request.json()
        async with self._lock:
            out, rc = await self._run("emos", body["line"], b"")
        if not self._joined and (self.roots / "emos/run/wpa/enabled").exists():
            self._joined = True
            if self.on_wifi_joined:
                asyncio.get_running_loop().create_task(self.on_wifi_joined())
        # A console line ends in a newline, as the tty sends it.
        return self._json({"out": base64.b64encode(out).decode(), "rc": rc})

    async def _options(self, request: web.Request) -> web.Response:
        return self._json({})

    @staticmethod
    def _json(obj) -> web.Response:
        return web.Response(text=json.dumps(obj), content_type="application/json",
                            headers={"Access-Control-Allow-Origin": "*",
                                     "Access-Control-Allow-Headers": "Content-Type",
                                     "Access-Control-Allow-Methods": "POST, OPTIONS"})

    async def serve(self, port: int) -> None:
        app = web.Application(client_max_size=64 * 1024 * 1024)
        app.router.add_post("/adb", self._adb)
        app.router.add_post("/serial", self._serial)
        app.router.add_route("OPTIONS", "/{tail:.*}", self._options)
        self._runner = web.AppRunner(app, access_log=None)
        await self._runner.setup()
        await web.TCPSite(self._runner, "127.0.0.1", port).start()
        self.port = port

    async def close(self) -> None:
        if getattr(self, "_runner", None):
            await self._runner.cleanup()
        self.stop_sandbox()
        self.log.close()
