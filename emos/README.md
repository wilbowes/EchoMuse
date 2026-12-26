# emOS

A Linux distribution for the Amazon Echo Dot Gen 2 ("biscuit") and the Echo
Gen 2 ("radar") that runs
EchoMuse with **no Amazon userspace at all** — no Android init, no
`system_server`, no `mediaserver`, no audio HAL.

It is a distribution in the ordinary sense: it does not include a kernel of its
own. It pairs the device's existing MediaTek 3.18 kernel with our own PID 1 and
our own busybox, with bionic and tinyalsa mounted read-only from the device's
`/system`.

emOS runs on both of the Echo Dot 2's kernels: FireOS 5's 64-bit one
(amonet-biscuit v1.1.0) and FireOS 6's 32-bit one (v2.0.0). The Echo Gen 2
runs it on FireOS 6 (since 0.11). The wizard picks the matching init by
reading your own boot image.

**Status: 0.11.** The wizard's default, and updated over the network since
0.10. A complete voice turn has run on it — wake word
scored on-device, Home Assistant pipeline, spoken answer — along with WiFi, the
9-channel mic array, hardware AEC, the BLE proxy, buttons, ambient light, jack
detect and the LED ring. The known gaps are listed at the bottom and none of
them is a research problem.

Three things worth knowing before you try it:

- **The provisioning wizard has now run end to end**, on a device restored to
  genuine stock. It failed at four different steps first, and every one of
  those failures was in a *check* rather than in the operation being checked.
- **emOS updates in place, over the network, from the dashboard** (0.10,
  #573). The controller rebuilds the Echo's own image around the new release
  and the Echo puts the previous image back by itself if the new one does not
  reach the controller — see Rollback below. Run on both kernels and both
  amonet versions, 2026-10-02, including a forced rollback. It was first done
  by hand, 0.1 → 0.3, on 2026-09-06.
- **emOS is no longer a one-way door.** `/init recovery` reboots the device
  into TWRP from its own console, and the wizard's first step already accepts
  a device that is in TWRP — so emOS → recovery → re-provision is a path that
  works, without powering the device off and holding a button in the dark.
  New in 0.4, confirmed on hardware 2026-09-10.

Each `emos-v*` tag is published so the controller can fetch the init, which is
the only part of an image that can be distributed. **A tag is not a claim that
this is finished.** Try it on a spare Echo, and read the Known gaps first.

## Why

EchoMuse's stated direction is to not depend on Amazon's software. The
Android-specific surface in the firmware is about twenty call sites, and the
assumption was always that the remaining dependency was thin. It was thinner
than that in one sense and much thicker in another:

- SETUP.md claimed Amazon's audio HAL was what started the I2S clock and that
  playback would hang without it. **That was reasoning, not measurement, and it
  is false.** Both directions clock with no HAL, no mediaserver and no
  framework. (SETUP.md now carries the correction rather than the claim.)
- But the HAL *was* silently configuring the codec for us. Nothing in the
  firmware ever closed the codec's DAPM routes, because the HAL always got
  there first. On a device with no Android, both the microphones and the
  speaker are powered down. See `device/internal/bindings/codec`.

That second finding is the argument for keeping a device on emOS permanently
even while the fleet runs FireOS: it is the only instrument that makes this
class of dependency visible. No log, test or dashboard could show it.

## Build and install

```sh
# 1. Pull the device's own boot partition. KEEP THIS FILE — it is both the
#    build input and the recovery image.
adb shell su -c 'dd if=/dev/block/mmcblk0p10' > boot_a_x.img

# 2. Build. Reuses the kernel and DTBs out of your own image, and builds the
#    init for that kernel's architecture: 64-bit for FireOS 5, 32-bit ARM for
#    FireOS 6.
./build.sh boot_a_x.img emos-boot.img

# 3. Flash (TWRP, or over the network from a running emOS — see below).
dd if=emos-boot.img of=/dev/block/mmcblk0p10
```

**Recovery is a `dd` of the file from step 1 and takes about ten seconds.**
Prove recovery works before the first flash, not after. Doing that first is
what made a day of failed boots cheap rather than frightening.

Or use the **provisioning wizard**, which does all three from TWRP and never
boots Android: it escrows your boot partition (and hands you the file), sends
it to the controller to be repacked, flashes it and reads it back to check.
The wizard defaults to emOS and offers FireOS beside it on the first step;
`?flow=fireos` still selects the old thirteen-step FireOS install directly.

### Releasing emOS

emOS has its **own tag namespace**, `emos-v*`. `build.sh` stamps the image
with `git describe --match 'emos-v*'`, so without those tags it stamps
whatever tag is nearest — a controller release number, which is worse than
"unknown" because it looks plausible. The namespace also keeps emOS out of the
firmware OTA's way: `em_releases.fetch_firmware` selects a tag starting `v`
with a `server` asset, and `emos-v0.4` matches neither.

```sh
git tag -a --cleanup=verbatim emos-v0.4 -m "..."   # -a always; the annotation IS the notes
git push origin emos-v0.4
```

`emos-release.yml` compiles two inits with the pinned NDK: `init` (aarch64,
for FireOS 5's kernel) and `init32` (armv7a, for FireOS 6's). It asserts each
one's architecture, that both are static and that they are not the same file,
and runs the off-target checks against the source being published. `init` is
attached as its own asset; `init32` goes in `emos-payload.zip` with the rest
of our userspace (busybox, the WiFi tools and `em-wifi`). busybox's source and
licence are attached beside it.

**No bootable image is published, and it cannot be otherwise.** A bootable
image contains the device's own kernel and device trees, so shipping one would
mean redistributing Amazon's code. The init and userspace are ours; the image
is assembled from the boot partition each user reads off their own device.

Once emOS is running and on the network, flashing no longer needs TWRP:
`curl` the image onto the device and `dd` it, about thirty seconds a cycle.

## What the boot actually does

`init/init.c` is PID 1, ~4,500 lines, built as a static binary for each
kernel (aarch64 `init`, armv7a `init32`). In order: mount
`proc`/`sys`/`devpts`; create every device node from sysfs; mount `/system`
read-only and `/data` read-write; build the `/etc` symlink farm; preserve the
previous boot's kernel log; link busybox's applets; bring up the USB serial
console; then supervise the service table below. `/data` is checked with
`e2fsck -p` before it is mounted.

Five things in there each failed *silently* before they were understood, and
every one of them is a comment in the source rather than folklore:

1. **The init must be a static C binary.** Three boots with a busybox shell
   init produced no output at all — no marker, nothing — which is
   indistinguishable from a kernel that never started, and cost most of a day.
   A static binary removes the interpreter, `PATH` and dynamic loader from
   between the kernel and the evidence. **The instrument was the bug**, and a
   broken instrument reads exactly like a broken subject.
2. **There is no devtmpfs.** Android's `/dev` is a tmpfs populated by `ueventd`
   from uevents, and we do not run `ueventd`, so nothing appears on its own.
   init reads what `ueventd` would — `/sys/dev/{char,block}/*/uevent`, with
   its `DEVNAME` and `DEVMODE` — and makes each node from that. It was a table
   of numbers read off a biscuit until the Echo Dot 3, where those numbers are
   other devices: its `ttyGS0` is 246:0 and 247:0 is the jack detector, so the
   console sat silent (2026-10-24). `devcheck.c` pins the parser.
3. **MUSB must be put in device mode** — write `1` to
   `/sys/devices/platform/mt_usb/cmode`. `cmode 2` is charging-only, and the
   gadget above it reports `DISCONNECTED` forever no matter how correctly it is
   configured.
4. **`f_acm`, not adbd.** adbd needs functionfs descriptors and Android's
   property service. `f_acm` needs no daemon: the kernel exposes `/dev/ttyGS0`
   and init puts a shell on it.
5. **`/etc` must resolve to `/system/etc`.** The kernel firmware loader
   searches `/etc/firmware` for the WiFi blob, so without it the combo chip
   powers on, reports success, and no `wlan0` is ever created. Nothing in the
   failure mentions `/etc`. It is a real DIRECTORY of symlinks rather than a
   symlink to `/system/etc`, because `/system` is read-only and a symlink
   would mean the device could never have a writable `resolv.conf`.

### WiFi

**On FireOS 6 none of Amazon's networking binaries can be used, so emOS does
it itself.** `wmt_loader` exits 255 there where FireOS 5's exits 0,
`wmt_launcher` runs and sits silent, and both `wpa_supplicant` and `dhcpcd`
abort before `main()` — traced to `open /dev/binder -> -1`; they are linked
against Android IPC that emOS deliberately does not provide. The answer was
not to give emOS a property service and a binder node so that Amazon's tools
are happy, which would make their userspace *more* load-bearing, but to
replace them:

- **The combo chip is brought up by init**, from MediaTek's GPL source:
  `SET_PATCH_NAME` and `SET_STP_MODE` on `/dev/stpwmt` configure the HIF
  (`(fm << 4) | stp`; biscuit is BTIF, `0x23`), then a daemon loop answers the
  driver's `srh_patch` requests with `SET_PATCH_NUM` and `SET_PATCH_INFO`.
  The patch download order runs **backwards** through the sorted names —
  `ROMv2_lm_patch_1_0` is sequence 2 — and the address is
  `{0, 0, hdr[0x1A], hdr[0x1B]}`; offset 0x18 is the tail of `ucPLat` in the
  28-byte header. Both were read off Amazon's own launcher under an
  `LD_PRELOAD` ioctl shim rather than guessed. This drops `wmt_loader` and
  `wmt_launcher` on **both** kernels.
- **emOS ships its own `wpa_supplicant`** — hostap 2.10, static ARM32,
  nl80211, internal crypto, ~1MB — built by `tools/build-wpa-supplicant.sh`.
  Four things in that script are load-bearing and each cost a build: full
  libnl will not cross-compile against bionic (use OpenWrt's libnl-tiny,
  patched to defer to `<linux/netlink.h>`), hostap's `priv_netlink.h` needs
  the same and its system includes must precede its `#ifndef IFLA_*`
  fallbacks, bionic ships no `librt`, and **WEXT is not an option on this
  driver** — it scans but association never completes.
- **DHCP on FireOS 6 is busybox `udhcpc`**, which needs a script to apply a
  lease it has already obtained; without one it gets an address and discards
  it, which reads as a DHCP failure and is not. Each `udhcpc` start that ends
  without a lease flips between asking for broadcast replies (`-B`) and
  unicast ones, because some networks deliver only one kind (#1235,
  `dhcp_broadcast()`); a start after a lease begins from the mode that got
  it.
- **emOS mounts the `/system` its image was BUILT beside**, named by
  `emos.system=/dev/block/mmcblk0pN` on its own cmdline and parsed by
  `cmdline_system_part()`. It used to hardcode p13, which is right only while
  the reference comes from slot A — and since the wizard now leaves stock FireOS
  in its own slot and puts emOS in the other, the boot slot and the system slot
  are deliberately different values. Absent, it falls back to p13, so images
  built before this keep booting exactly as they did.

  An emOS image is Amazon's kernel plus our ramdisk and nothing else; bionic,
  the linker, tinyalsa, `/system/bin/sh` and the WiFi firmware all come from
  `/system` at runtime. So an image is a PAIR — a kernel and the userspace it
  was taken beside — and the pairing travels with the image rather than being
  guessed at each boot. Read it with `od` on the image or from `/proc/cmdline`
  on a running device; `cmdlinecheck.c` pins the parser.
- **emOS ships its own busybox** — 1.38.0, static ARM32, built by
  `tools/build-busybox.sh`. A FireOS 6 `/system` has toybox and **no busybox at
  all**, so without ours there is no `udhcpc` (hence no address), no `ntpd`, no
  `syslogd`/`klogd`, and no `awk` for `em-wifi` to read a scan with. It was
  working on the first FireOS 6 device only because amonet v2's OPTIONAL root
  component had left one at `/data/local/bin/busybox` — which is the rule that
  cost: **emOS must not depend on anything that is optional for the unlock.**

  It is built on **Alpine, not the NDK**, and that is the one deliberate
  exception to the pinned-toolchain rule. The binary is static, so it needs
  only the kernel's syscall ABI — bionic is a free choice and the wrong one.
  `defconfig` against the NDK needs eight source patches and twenty applets
  disabled, and clang 9 segfaults compiling `hush.c`; against musl the same
  `defconfig` builds with none of that. The only thing trimmed is the eleven
  listening daemons (`telnetd`, `httpd`, `inetd`, …), which is a posture
  choice, not a build one.

  `busybox_path()` takes `/sbin/busybox` (ours) first, but only FireOS 6
  images carry it (`em_emos_ota.SBIN_ASSETS`), so the FireOS 5 fleet keeps
  running on Amazon's copy and only FireOS 6 — where none of this ever
  worked — gets ours.

FireOS 5 keeps Amazon's supplicant and `dhcpcd` unless an image carries ours,
because that path works on the fleet today and should not be swapped for
something untested by a build-time default.

The FireOS 5 sequence below is Amazon's own, read off a running device rather
than reconstructed — but two steps appear in no `.rc` file on the device and
were each found the hard way. `wmt_loader` must run **first** (it registers the
stp/wmt/BT character devices; without it `6620_launcher` idles forever with
nothing to open), and `wpa_supplicant` does not associate on its own here — it
needs a `wpa_cli reassociate` nudge, which the supervisor issues until carrier
appears. `dhcpcd` is started only after association, because it is given `-K`
to match stock and so never retries a lease it failed to get before the link
was up.

Cold boot to on-the-network is about 32 seconds.

## Diagnostics

There is no UART without opening the case. Three channels exist instead — and
the LED ring is the first of them, since init takes it off the kernel's own
`is31fl3236` boot animation and drives it as a progress bar (below):

- **The progress trail.** init writes it line by line, flushed after every
  step, to two places. The first 1024 bytes of the cache partition hold the
  start of it, up to and including mounting `/data`: that is the padding before
  ext4's superblock, which ext4 never touches, so the cache stays a valid
  filesystem for FireOS (from 1024 on, the old trail destroyed the superblock
  every boot, and the Dot 3's cache has no backup to recover from). Read it
  with `dd if=/dev/block/mmcblk0p15 bs=1024 count=1 | strings`. Once `/data`
  is mounted the whole trail, including the kernel version, is in
  `/data/emos/trail`, a fixed 3 KB padded with NULs so that each line costs
  one block and no journal commit (`strings` it). It is what turned "nothing happened" into
  "`ttyGS0` open failed errno=2" and then into a shell, in three boots.
- **`/proc/last_kmsg`.** There is no pstore on this kernel, but MediaTek's
  ram_console publishes the *previous* boot's kernel log here across a warm
  reset. It is how a spontaneous reboot was root-caused to a kernel crash in
  the audio IRQ handler. **Read it first after any unexplained reboot** — the
  next reboot destroys it.


### Talking to the console: turn ECHO OFF

**A serial port opened with default termios has `ECHO` on, so everything the
device sends is echoed straight back into its own input.** The shell then
executes its own prompt —

```
/system/bin/sh: root@androi: not found
/system/bin/sh: 127: not found
```

— and every command returns 127. The console looks alive, echoes what you
type, and runs nothing.

This cost most of an evening on 2026-09-04 and produced a confident wrong
diagnosis (two shells fighting over one tty; there was one, and the second
`/system/bin/sh` was `start_server.sh`) plus a commit that had to be reverted.
`tty.setraw(fd)` or `stty raw -echo` fixes it instantly. Anything driving this
console — a script here, or the provisioning wizard over WebSerial, which has
no `stty` to remind you — must do it explicitly.

### Getting to TWRP: `/init recovery`

**`/system/bin/reboot` cannot reboot an emOS device at all**, and the way it
fails is misleading. It reaches Android's property service over
`/dev/socket/property_service`, which nothing here runs, so `connect()` returns
ENOENT and it prints `reboot: No such file or directory` — naming a missing
file, where the file it means is a socket that was never going to exist. It
fails identically with **no argument**, which is the tell: this is not the
recovery path being unavailable, it is Amazon's userspace talking to an Android
that is not there.

What `adb reboot recovery` actually does is one syscall — `RESTART2` carrying a
mode string, which MediaTek's restart handler turns into the value LK reads on
the next boot. No property service, no ueventd, no by-name symlinks, no BCB
write into `misc`. The init owns that syscall and runs as a tool when it is not
PID 1, so from the console:

```
/init recovery
```

Confirmed on hardware 2026-09-10: the kernel accepts the string and LK acts on
it, landing in TWRP.

**The multi-call discriminator is `getpid()`, not `argc`.** The kernel can pass
arguments to init from the boot cmdline, so a device whose bootloader appended
one would take the tool path and never boot — a brick produced by an argument
nobody typed.

This matters beyond convenience: a device on emOS has no adb, so "get a binary
onto it" is a real problem rather than a step, and reaching TWRP used to mean a
power-off and a held mute button. Re-provisioning an emOS device is now a
command from the console you are already connected to.

### The console password

The console is an unauthenticated root shell — anyone with a cable gets one,
and the WiFi PSK is in `/data/misc/wifi/wpa_supplicant.conf`. Stock FireOS is
better than us here, since adbd honours `ro.adb.secure`.

Set it fleet-wide from the dashboard (Config → Advanced → USB console). The
controller hashes it, pushes the record, and the firmware writes
`/data/local/etc/echomuse/console.pw`; **init reads that file and prompts before
handing over the shell**. Only the shell is gated — the boot trail and
everything else the device prints stay readable, so a dead device is still
diagnosable.

**It is a nod to security, not Fort Knox.** The record is on `/data`: delete the
file from TWRP and you are back in. It is an inconvenience for a casual
opportunist and nothing more, and it should not be hardened later into
something more complicated.

Hashing is still worth it, for a different asset: it does not protect the
DEVICE, it protects the PASSWORD, which the owner has probably reused somewhere
that matters. Salted SHA-256, iterated, written out by hand in `init.c` because
this is a static binary with no crypto library. `init/pwcheck.c` includes
`init.c` whole and prints a record for each of its vectors, leading with the
password that produced it, so the two implementations are compared rather than
assumed:

```sh
cd init && cc -O2 -o /tmp/pwcheck pwcheck.c && /tmp/pwcheck
```

CI runs that and recomputes every record with `hashlib`, so a drift between the
C and the Python fails a check rather than a login over USB. The password is in
the output for exactly that reason: the checker derives the expected hash from
`pwcheck`'s own inputs and needs no second copy of the table.

Two behaviours chosen so a mistake fails open rather than shut: a record that
cannot be parsed means NO password, and wrong answers slow down but never lock
out. Any lockout a power cycle clears is theatre, and one that survived a reboot
would only ever trap the owner.

### What the kernel cmdline actually contains

`/proc/cmdline` is not the boot image's cmdline: **LK appends its own
parameters after ours, including a DUPLICATE `androidboot.selinux=enforce`.**
It does NOT supersede the `permissive` token the wizard patches in — the
FIRST occurrence wins, for the reason set out under "What the slots actually
contain" below. LK also supplies `androidboot.hardware`,
`androidboot.slot_suffix` and `androidboot.serialno` — the last being where
the firmware's serial fallback gets it on a system with no property service.

Nothing under emOS reads any of them: there is no `/sys/fs/selinux` and no
SELinux line in `dmesg`. So the wizard's permissive patch is inert here, which
is why an emOS install does not need the boot patch at all.

### WiFi comes from /data — but emOS keeps its OWN file

**emOS reads `/data/emos/wpa.conf`, not Android's `wpa_supplicant.conf`**, and
falls back to Android's only when it has none of its own. `/data` survives a
boot-partition write and is shared with whatever else the device can boot: a
user who boots FireOS 6 from the other slot has Amazon's supplicant rewrite
`/data/misc/wifi/wpa_supplicant.conf` with fields ours rejects, and **one
unusable field discarded the whole network block** — leaving a device that
boots, throbs at stage 11 for ever and is invisible on the network, so
recovery needs a cable. Same lesson as `console.pw`: anything on `/data`
belongs to whoever wrote it last.

Two more defences, because each covers the other's blind spot. Our supplicant
is patched to **warn and carry on** for a line it cannot use rather than
discarding the network — and both the network *and* the global parse sites
need it, since `p2p_no_group_iface` is a global and kills the file before the
network block is read. (Upstream already does exactly this for unsupported
WEP parameters.) And **no conf at all is a wait, not a failure**: the wizard
writes WiFi over the console *after* emOS is running, so init holds at stage
11, starts no supplicant, and picks the file up the moment it appears. A conf
that is present and not working turns the ring red after two minutes.

**A WiFi change that never gets a network is undone by init.** When the
firmware changes the network it leaves a marker and a backup of the old conf;
if a boot then has no network for three minutes with that marker still
there, init puts the old conf back and restarts the supplicant on it, once
per boot (`wifi_undo()`, #1235). The firmware, once up, finishes the undo
and reports the failed change.

**`em-wifi` sets the network from the console** — scan, pick a number (or `h`
and type a hidden network's name), type a password, and it waits to see an
address before claiming success. WPA3 and WEP
networks are listed and refused with the reason rather than offered and then
failing at association. That is the way back for a device that has moved house
or come back from FireOS, without a full re-provision.

`entropy.bin` lives in `/data/misc/wifi` alongside Android's conf. **`entropy.bin` is
created if absent**: deleted on EFF, the device rebooted and was back on WiFi
in 25 seconds with the file recreated. A device that never completed Alexa
setup is not stranded.

**A device that has never had WiFi has no conf, and then nothing works.**
wpa_supplicant is started with `-c/data/misc/wifi/wpa_supplicant.conf` and its
control socket comes from `ctrl_interface` INSIDE that file — so with no file
it exits immediately, creates no socket, and every `wpa_cli` fails with
"Failed to connect to non-global ctrl_ifname". That includes init's own
`reassociate` nudge, which is what association depends on here, so the device
sits at boot stage 11 for ever with the ring throbbing at position 12.
Measured on …11NF, 2026-09-06: no conf, `sockets/` empty, `wpa_supplicant`
and `wpa_cli` both zombies, the nudge failing every five seconds.

It stayed hidden because the first emOS device had crossed from FireOS
carrying a good conf on `/data`, which is the path this section describes. A
device provisioned straight to emOS has never had one, so the wizard now
writes a skeleton (`ctrl_interface` + `update_config=1`) while `/data` is
writable and before the flash. Recovering by hand needs only those two lines
and a reboot.

### The console banner

A shell on `/dev/ttyGS0` opens with the device's name, serial, address, the
controller it is connected to, and where the logs are. Somebody on this console
is usually there because something is wrong, over a USB cable, with no
dashboard — these are the facts they would otherwise spend five minutes
gathering.

**The controller address is read from `/proc/net/tcp`, not from a stored
value**, because there is not one: the firmware keeps its last-known server in
memory only. An ESTABLISHED connection to 8767 or 8770 IS the controller, so
the banner names who the device is talking to NOW, and says "not connected"
when there is nobody.

The version is read from `/etc/os-release` rather than compiled in, so it
cannot disagree with the file `build.sh` stamps. It prints AFTER
`console_gate()`, so it is not a free hint to somebody who has not answered the
password prompt.

**It also constrains the wizard.** Step 8 decides a device is emOS by reading
`/etc/os-release` over this console, and the banner now says "emOS" and the
version too — so that check is anchored to `^ID=emos$` rather than matching the
substring anywhere in the reply. A loose match could otherwise be satisfied by
the banner rather than the file, which is a false positive on the one test that
gates continuing after a partition write.

**The eMMC reports its own wear, and debugfs is how you read it.** The flash
carries `PRE_EOL_INFO` and two life-time estimates in its Extended CSD, and on
this kernel the only route to them is
`/sys/kernel/debug/mmc0/mmc0:0001/ext_csd` — the generic sysfs `life_time` and
`pre_eol_info` attributes are a Linux 4.9 addition and 3.18 has neither, and
Samsung's vendor `samsung_smart` answers `version 0, error mode: Invalid`. init
mounts debugfs for this; without it the directory is empty and the health of
the part we write to is unreadable on the OS doing the writing.

Byte 192 is `EXT_CSD_REV` (7 or above means the health fields are defined at
all), 267 is `PRE_EOL_INFO` (1 normal, 2 at 80% of reserved blocks consumed, 3
urgent), 268 and 269 are the SLC and MLC life-time estimates in 10% steps from
1 to 11. Both devices measured 2026-09-06 carry the same part — Samsung
`FJ25AB`, 08/2017 — and read `PRE_EOL_INFO` normal with life-time 0x01 and
0x02, so they differ by one bucket for reasons nobody recorded. That is the
argument for reporting it: at 10% granularity a baseline taken before there is
a problem is the only thing that makes a later difference answerable.

**Nothing routine writes to the eMMC.** `/run/net.log` (128KB, one rotation)
takes netlog's own lines AND every spawned child's stdout and stderr —
wmt_loader, wpa_supplicant, dhcpcd, ntpd and the wpa_cli nudge — and syslogd
writes `/run/messages` at 256KB x 2. Both are tmpfs.

That log lived on `/data` and was appended with no bound until 2026-09-06, so a
device that could not join its network wrote to flash every five seconds for
ever, in exactly the failure state nobody is watching. The trade is that it
does not survive a reboot, which is right: it answers "why is the network not
up NOW", read over the console while the device is running, and a crash that
spans a reboot is what the `last_kmsg` copies are for.

The persistent writers are all bounded and all write on CHANGE rather than on a
timer: `boot.state` once per boot, `last_kmsg.{prev,1,2}` rotated three deep,
`console.pw` and `wpa_supplicant.conf` when they change, and `boot-good.img`
only when the boot header's SHA1 image id differs from the stored one — a size
check would never promote a new image, since every emOS build so far is the
same length. The firmware's `supervisor.log` is trimmed back to 32KB once it
passes 64KB; its `server.log` is on tmpfs and trimmed (it reached 45MB once, in
2026-07).

**`reboot` does nothing; use `busybox reboot`.** Plain `reboot` signals init,
and emOS's init does not handle that signal, so it exits silently having done
nothing. `busybox reboot` goes to the syscall. Worth knowing before concluding
a device is wedged.

`wpa_cli -p /data/misc/wifi/sockets -i wlan0` works for `scan`,
`scan_results` (bssid, frequency, signal, flags), `get_capability key_mgmt`
and `save_config`. Note `get_capability key_mgmt` returns
`NONE IEEE8021X WPA-EAP WPA-PSK` — **no SAE, so this radio cannot join WPA3**,
and `save_config` needs `update_config=1` in the conf or it silently keeps
nothing.

## Licensing

Three layers, three different answers, and the design follows from them:

- **Amazon's kernel** — a boot image contains it, so redistributing one carries
  GPL-2.0 obligations. **We therefore distribute a builder, not an image.**
  `build.sh` takes the user's own boot partition as its reference and reuses
  that kernel and those DTBs, so the artifact is reconstructed on their side
  and emOS ships no Amazon code.
- **Amazon's `/system`** — bionic, the linker, tinyalsa, wpa_supplicant. No
  licence to redistribute. Mounting it at runtime on a device that already has
  it is a different act from shipping it.
- **Our code** — MIT, like the rest of the repo.
- **e2fsck** — GPL-2.0, ours since the release after `emos-v0.11`: e2fsprogs
  1.47.4 built by `tools/build-e2fsck.sh`, published with its upstream tarball
  and NOTICE, the same obligation as busybox. The Dot 3's FireOS 6 has no ext4
  checker at all, so without ours /data is never checked there.
- **busybox** — GPL-2.0, and since `emos-v0.6` it is OURS: we build it and the
  release publishes the binary. That is the only licence here that obliges us
  to offer SOURCE, so the release notes carry the pinned upstream URL and point
  at `tools/build-busybox.sh`, which is the complete recipe. Keep that in the
  notes. On FireOS 5 the copy in use is still the device's own.

Leaning on `/system` is legally clean but pins emOS to one FireOS build. A
self-contained ramdisk would need our own userspace — a static Go binary, and
the busybox and supplicant we now ship, with no bionic. Not legal advice; and
never ship Amazon marks or branding.

## How it boots, and what the ring tells you

The ring passes through three owners on the way up, and only the last is ours.
Knowing which one you are looking at is most of the diagnosis:

| what you see | who is driving it | what it means |
|---|---|---|
| solid dark blue | the bootloader | powered, before Linux. We have not confirmed whether this is the preloader or LK |
| full blue ring, one cyan segment orbiting | the **kernel**, via the `is31fl3236` driver's `boot_animation` | the kernel is up and **our init has not run**. It orbits until userspace claims the ring, so an orbit that never becomes a progress head means PID 1 never started, or died before its first instruction |
| the ring fading out, one cyan LED left at position 1 | emOS init | the handover: we have just taken the ring |
| blue arc growing behind a cyan head | emOS init | booting, and the head's position is how far |
| positions 12 and 1 lit and throbbing | emOS init | every stage done, waiting on the network — most of the boot |
| both sides filling to the top, then white, then fading | emOS init | up, on the network, ring handed back |
| red, stopped | emOS init | a stage failed, at the point it reached |
| solid amber | emOS init | rolling back to the known-good image |

### Positions

The ring is twelve LEDs at 30°, numbered here the way it physically sits:
**1 just left of 6 o'clock**, up the left side to **6 just left of 12
o'clock**, then **7 just right of 12 o'clock**, down to **12 just right of 6
o'clock**. So there is a GAP at dead bottom and dead top rather than an LED,
which is why the balanced pairs are the ones either side of each gap. The
kernel starts its orbit on physical index 0, which is position **2** — the
mapping constant is `LED_BOTTOM`, and getting it wrong rotates the whole
display by one LED including where the closing sweep meets.

### The handover

Ours is a continuation of the kernel's orbit rather than a different display,
and the palette is measured off the driver rather than eyeballed — `frame` is a
read/write attribute, so writing 1 to `boot_animation` on a running device
replays the orbit and each frame reads back exactly as displayed. Measured on
EFF, 2026-09-05: ground `0000ff` on **all twelve** LEDs, head `00ffff` cyan,
rising physical index, 109ms per step (min 100, max 120, n=13), 1.31s per
revolution. Sampling at 100ms first suggested exactly one step per sample,
which is aliasing rather than a measurement — the figures come from a second
pass at full speed against `/proc/uptime`.

The animation runs until userspace stops it, so WHEN we stop it is ours to
choose: `anim_claim` polls the position and takes the ring the instant the
orbit's head reaches **position 12**. Our next act is lighting position 1 —
the step the orbit would have taken anyway — so the motion carries straight on.
The blue ring then fades out from under that head, which is what buys the
contrast: against a lit ring the progress arc was two shades of blue from the
ground and did not read at all, so the ring is cleared and the tail **repaints**
the orbit's own blue as the head travels.

### The head

**It moves continuously, not in twelve jumps**, and that is the point of it
rather than a flourish. It eases towards the next stage and decelerates as it
approaches, never arriving until that stage actually completes; completing one
gives it a visible kick. It never claims progress that has not happened.

It is **steady while travelling and throbs only once it stops**, because those
say opposite things — movement is progress, the throb is waiting. "Stopped"
means visually stationary, not arithmetically: the ease decelerates to 1/256 of
a segment per tick, which changes no pixel.

The head is never a plain cross-fade across the two segments it straddles. That
halves its brightness at the midpoint, and at the bottom of a breath each half
falls *below* the tail — so the leading edge stops being the brightest thing on
the ring. The nearer LED takes the head at full and the further one a
proportional glow.

### The stages

| # | reached when | measured |
|---|---|---|
| 1 | `proc`/`sys`/`devpts` mounted, every device node created | 2210ms |
| 2 | `/system` mounted read-only | 2218ms |
| 3 | `e2fsck -p` on `/data` finished | 2254ms |
| 4 | `/data` mounted read-write | 2261ms |
| 5 | the `/etc` symlink farm is built | 2265ms |
| 6 | the previous boot's kernel log is preserved | 2277ms |
| 7 | busybox applets linked | 2849ms |
| 8 | the USB gadget is up | 2886ms |
| 9 | `/dev/ttyGS0` exists — the console is open | 3888ms |
| 10 | `wlan0` exists | 7738ms |
| 11 | associating | 7738ms |
| 12 | carrier and an address — the boot is confirmed | ~35366ms |

Those are real, off EFF on 2026-09-05 (`note()` and `netlog()` timestamp every
line from `CLOCK_MONOTONIC`). They are worth reading before changing anything
here, because the shape is not what anyone assumes: **`fsck` is 36ms**, stages
1-8 all land inside 676ms, and **association plus DHCP is 27.6 seconds — four
fifths of the whole boot**. The head therefore arrives at position 12 at 7.7s
and waits there for the rest, which is what the throbbing pair at 12 and 1 is
for. Pacing the ring by elapsed time instead was considered and is not needed
for that reason; it would also mean predicting durations, which this does not.

Stage 10 did not exist until 2026-09-05: the wlan0 and associating steps pinned
the same number, so one LED never lit. Note they still fire in the same
millisecond, so 10 is lit and superseded immediately.

### When a stage fails

**Two things turn the head red** — `led_fail()` has two callers: mounting
`/system` (2) and mounting `/data` (4). The head turns red at the point it
reached and **the ring stops**, including the throb: a device that is stuck
should look stuck.

**No network is not a failed stage.** An Echo whose conf names no network is
still being set up, and waits at stage 11 for as long as that takes. One that
has a network and cannot join it stops waiting: after two minutes the boot
ring goes out and the firmware starts anyway, showing its own orange pulse,
while the network loop keeps trying. Up to emos-v0.12 the head turned red
there and the firmware never started, so an Echo moved to another house could
not be given a new network.

Everything else fails by *hanging* rather than by reporting, and that looks
different: the head simply stays where it is. A hang before `/data` is mounted
is the one to know about, because the rollback counter lives in
`/data/emos/boot.state` and cannot be incremented until then — so a boot that
dies earlier than that is never counted, never rolls back, and needs recovery
over USB.

**Amber means a rollback is in progress** (see below). Cold boot to a working
voice assistant is about 35 seconds.

### Judging it without a device

`init/ringsim.c` includes `init.c` whole and drives the real animation
functions against a simulated clock, so the ring can be watched as text and its
invariants checked without flashing anything:

```sh
cd init && cc -O2 -o /tmp/ringsim ringsim.c -lm
/tmp/ringsim            # every frame, as a brightness ramp
/tmp/ringsim --check    # the invariants
/tmp/ringsim x 3        # what a failure at stage 3 looks like
```

Nothing is reimplemented there, so it cannot drift from what the device runs.
It checks that the ring is never still for 400ms, that the head never travels
backwards, that nothing lights ahead of it, and that the ring is handed back
dark. CI runs `--check` on every PR, so those invariants hold without anyone
remembering to look. Only the clean boot is asserted: the failure display ends
with the ring lit on purpose, so it fails the handed-back-dark check by design
and needs its own invariants before it can be asserted too. Note the display is gamma-corrected: rendered linearly the dark blue
trail reads as blank, which is a property of the ramp and not of the ring.

**Three constants in `init.c` are still guesses** and are gathered under "Four
numbers nobody has measured yet": the two blues, and which way round the index
runs. `ORBIT_PROBE` reads the kernel's own frames back out of `frame` — it is a
read/write attribute, so the driver hands back exactly what it is displaying —
and writes them to the boot trail, which gives the palette exactly rather than
by eye, plus the orbit's direction and period. One boot answers all three. The
bottom LED is settled: position 0 is the one just left of bottom centre, where
the ring's fill has always started.

## Services

PID 1 keeps a table and one supervisor loop that reaps every child (orphans
reparent to init and nobody else collects them), respawns with backoff, and on
`SIGTERM` stops services, syncs and remounts `/data` read-only before resetting.
**`kill -TERM 1` is the clean reboot.**

- A run shorter than `FAST_EXIT` counts as a failure and backs off 2→60s; a
  longer one resets the count. It never gives up permanently — the causes here
  are usually transient, and a device that has silently stopped trying is worse
  than one still retrying slowly.
- `req` means "must exist or give up, reported once"; `after` means "wait for
  this and keep waiting". EchoMuse uses both: it is absent on a device where it
  is not installed, and it waits on `/run/boot-done` so the boot ring has
  finished before the firmware claims the same twelve LEDs. That comes with the
  network, or after two minutes without one (`net_wait`): an Echo plugged in
  where its network is not has to run the firmware to be given another.
- EchoMuse is started through `start_server.sh`, not directly, because that
  script owns the A/B slot symlink and fast-exit backoff the OTA system depends
  on. Starting the binary would silently bypass firmware rollback.

## Logs, crashes and storage

The device runs for years on eMMC that cannot be replaced, so **routine logging
never touches flash**:

| what | where | flash cost |
|---|---|---|
| live syslog + kernel log | `/run` tmpfs | none |
| log at shutdown | `/data/emos/messages.last` | one bounded write |
| previous boot's kernel log | `/data/emos/last_kmsg.prev`, `.1`, `.2` | one per boot |

`last_kmsg` is **rotated three deep** on purpose: keeping one copy meant a
device that reboot-loops overwrote the crash that started it with the boring
ones that followed — the exact case it exists for.

Note busybox's own `-C` RAM ring does NOT work here: it needs System V shared
memory this kernel lacks, and the failure is silent (`logread` reports
"can't find syslogd buffer"), leaving no logging at all. tmpfs gives the same
property and does work.

## Rollback

init keeps the running image at `/data/emos/boot-good.img` and counts boots
that were never confirmed. **A boot is confirmed when the network comes up** —
reachability is the property that makes a device fixable without hands on it.
After three unconfirmed boots init restores the known-good image (unless it is
the one already running, as on an Echo that only lacks its network), shows an
amber ring and reboots.

**An image installed over the network is on trial, and network-up does not
confirm it.** The controller writes `/data/emos/update.pending` before it
flashes, naming the new image by its header id, and removes it once the Echo
has re-registered on that image. While the mark names the running image, init
reboots at 180 seconds unconfirmed, and three of those restore the known-good
image as above. That closes the two gaps the plain rule leaves with nobody at
the device: an image whose WiFi is broken never reboots to be counted, and one
that gets an address but cannot run the firmware would be promoted. A mark
naming any other image is removed at boot. `trialcheck.c` drives the real
parser; the controller's half is `controller/em_emos_update.py`. To confirm an
image by hand from the console, `rm /data/emos/update.pending`.

**A restore leaves a record**, `/data/emos/rollback.last`: the header ids of
the image that failed and the one restored, and the number of unconfirmed
boots. The controller reads it on the next connect, reports it in the Echo's
log and removes it. Equal ids mean the same image was written back, which is
three unconfirmed boots with no update involved.

This is deliberately NOT the bootloader's A/B. biscuit has a real second slot
and LK chooses between them; we have not reverse engineered how, and the
standing guess — three tries per slot and then a soft brick — remains
**untested**. Building on that guess risks a device booting something we did
not choose.

### What the slots actually contain

Measured on …11NF in TWRP, 2026-09-06, all reads. Recorded because
the paragraph above was written from the partition table alone and three of
these were unknown.

**Slot B is a full peer, and it is populated.** `boot_a_x` (`p10`) and
`boot_b_x` (`p11`) are both 32768 sectors — 16MB each. p11 carries a complete
`ANDROID!` boot image with the untouched stock FireOS cmdline
(`… rootwait ro init=/init buildvariant=user veritykeyid=…`) and a larger
ramdisk than A. So a provisioned device carries a **second stock image we did
not put there**, which is a usable last resort if an operator loses the escrow
downloaded at the wizard's escrow step. It is not a substitute for that file:
nothing guarantees B stays pristine, and it boots FireOS without our permissive
cmdline or the `service echomuse` init entry, so EchoMuse does not start. It
boots, which is what recovery is for.

**On amonet v2 that last resort does not boot from where it is.** v2's
bootloader only ever starts `boot_a` (#544); the BCB changes
`androidboot.slot_suffix` and nothing else. A stock image kept in B is a copy
to restore INTO A, not a slot to switch to. The wizard therefore always writes
emOS to A and keeps stock in B, copying it there first when A held the only
one.

**The cmdline patch preserves the original arguments.** `runPatchBoot` appends
`androidboot.selinux=permissive` to the existing NUL-terminated field if absent.
It does not replace FireOS's `bootopt`, `rootwait`, `init`, build-variant or
verity arguments, and it refuses to patch if the combined value cannot fit
while retaining a terminator. It replaces each existing
`androidboot.selinux=enforce` token in place with
`androidboot.selinux=permissive`, preserving all other argument bytes and
whitespace. Other unknown SELinux values are refused. Appending a duplicate
cannot safely override the first value. The wizard validates the actual field
even when the unpack log contains `permissive`; it skips rewriting the cmdline
only when the bounded transformation leaves the image unchanged.
Earlier wizard versions zeroed bytes 64-576 and wrote only 51 bytes; the device
happened to boot because LK supplied `root=`,
`androidboot.hardware` and the rest, and the kernel defaults covered what was
left. Slot B was the only reason the loss was visible.

**The patch itself is NOT inert, and the ordering is why.** LK splices the
image's cmdline into the middle of its own and then appends
`androidboot.selinux=enforce`, so both values are present with ours first.
`androidboot.*` becomes `ro.boot.*` through init's property service and
read-only properties are write-once, so the second set is refused and the
FIRST occurrence wins. Measured on 0C95 and …1VVV, 2026-09-06: `getenforce`
Permissive, `ro.boot.selinux` permissive. The FireOS flow depends on this
working - do not remove it.

The intuition to resist is that a later cmdline token overrides an earlier
one. That holds for parameters the KERNEL parses, and `androidboot.selinux`
is not one of them - the kernel's own switches are `selinux=` and
`enforcing=`, which nothing here sets. `androidboot.*` is read by Android's
init, and a write-once property gives the opposite precedence to the one a
kernel parameter would. Both tokens on the cmdline with the device reading
permissive IS the measurement that settles it.

When the image has no SELinux argument, appending preserves that ordering: the
image's permissive value still lands ahead of LK's `enforce`. When the image
already carries `androidboot.selinux=enforce`, replacing that token in place
sets the first image-owned value correctly without discarding any other
argument. The observed 215-byte field plus the appended argument fits within
512 bytes. The byte-level behavior is covered by a Node regression test, but
the revised image still needs a hardware boot test, since an argument that is
currently absent and unmissed may matter on another device. Do NOT copy slot
B's cmdline as a template: its `bootopt` third field is `32N2` against slot A's
`64N2`, so it is a different build.

**`misc` (`p8`) holds a boot-control block, and it is empty.** 4KB of zeros
with one record at offset **0x360**:

```
00000360  00 41 42 42 01 8f 00 00   |.ABB....|
```

The first four bytes are little-endian `0x42424100`, which is AOSP's
`BOOT_CTRL_MAGIC`. Two things do not fit the standard struct: the offset is not
one AOSP uses, so this is an MTK/Amazon variant; and everything past
`version=1` and a single flags byte is zero, so the `slot_info[]` array — where
per-slot priority and `tries_remaining` live — carries nothing.

An empty control block should mean no slot is bootable. The device boots A.
**So on the evidence LK is not taking its decision from this block**, or it
ignores it and defaults to A. That is the answer to "could we just select slot
B and leave FireOS alone": the metadata that would let us choose is present in
shape, empty in content, and visibly disregarded by the bootloader. Writing a
priority into it would be acting on a struct we have watched LK ignore, against
a documented downside — both slots running out of attempts — whose recovery
means opening the case. The decision lives in `lk_a_real` (`p3`), which we can
dump freely and have not analysed.

Note the escrow is therefore **not a stock image** on a device that has been
through the FireOS flow — it is whatever was on the partition, patch included.
That is the correct thing to restore, and it is why the wizard's restore
control says "the image escrowed at step 3" rather than "stock".

**The limit, plainly: an image that fails before init runs executes none of
this and still needs recovery over USB.** The byte-exact packer and the
flash verification below exist to make that rare.

## Security posture

**Nothing listens.** Zero TCP and zero UDP listening sockets — that is the
primary control, and it is the property to re-check whenever a daemon is added.
Stock FireOS is also zero, so this is parity to preserve rather than a win.

The packet filter is the second layer: outbound-only, `INPUT`/`FORWARD` DROP on
both IPv4 and IPv6, applied before the interface comes up and with every ACCEPT
installed before the policy flips. Four exceptions, each verified on hardware —
loopback, `ESTABLISHED,RELATED`, DHCP offers (broadcast, so conntrack cannot
help), and **mDNS responses, without which the device boots perfectly and never
finds its controller**. ICMP is allowed deliberately: not meaningful attack
surface, and ping is the cheapest liveness check there is.

**No SELinux policy and no unprivileged service user, deliberately.** The server
needs root for what it does — codec mixer controls, `/dev/snd`, raw HCI on
`/dev/stpbt`, i2c LED sysfs, GPIO, evdev, CPU governor, and reflashing itself
for OTA — so dropping privileges would mean granting almost all of it back
through another mechanism. A policy for a single-purpose device running one
process would mostly encode "our process may do everything" at permanent
maintenance cost, and helps against neither realistic threat: a compromised
controller already has a root shell by design, and physical access means
reflashing.

Remote shell is the controller's outbound-dialled `/shell/{device_id}` plane.
SSH is a per-Echo opt-in, off by default: tinysshd (key-only Ed25519, no
password code), accepted by init itself (`ssh_main`) so it works when the
EchoMuse server does not. Port 22 is opened in the filter only while it
listens; turning it off closes the port and ends live sessions within 2 s.
The owner sets it on one Echo from the dashboard; the firmware writes
`/data/local/etc/echomuse/ssh/{enabled,authorized_keys}` and reports what is
listening. The host key is made on first use and kept on `/data`.

## Flashing safely

**A `dd` to the boot partition can complete at page-cache speed and be lost on
the next reboot.** One flash reported 222MB/s; real writes to this eMMC run
2.5–9MB/s. Verifying by reading back *from the same cache* passes and proves
nothing — the device then boots the old image. So:

```sh
busybox dd if=new.img of=/dev/block/mmcblk0p10 bs=2048 conv=fsync
sync; echo 3 > /proc/sys/vm/drop_caches       # BEFORE reading back
busybox dd if=/dev/block/mmcblk0p10 bs=2048 count=<blocks> | busybox md5sum
```

Toolbox `dd` rejects `conv=fsync`; use busybox. And "the device is reachable"
is not proof it rebooted — compare uptime or a build fingerprint.

## Known gaps

- ~~The clock is wrong (reads 2010).~~ **Fixed:** the controller tells the
  Echo the time when it connects (`time_ms` on the `ack`), which is the
  direction this entry ends on. What follows is why NTP alone could not do it.
  `ntpd` cannot use a hostname because **bionic resolves through Android's
  property service, not `/etc/resolv.conf`** — no bionic-linked binary has DNS
  here, though Go binaries are fine since Go carries its own resolver. Pointed
  at the gateway, which does not serve NTP on the network tested. **The agreed
  direction is for the controller to tell the device the time**, over the
  authenticated outbound link it already trusts: no DNS, no listener, no
  external dependency.
- ~~Line out plays the left channel only.~~ **Fixed 2026-09-04.** A plug-out
  and plug-in cycle now moves audio between the external speaker and the
  internal driver in both directions with no interruption, verified against
  the controller rather than by ear: no `no mic frames` warning, no defensive
  `mic_start`, no escalation and no connection close — which together were the
  whole of #117's signature, and which FireOS produced within seconds of every
  unplug.
- The speaker amp idles on and hisses. Gating it on idle is **not** the fix —
  toggling it clicks audibly, which is why the injected silence stream exists.
- ~~Hardware is resolved by fixed major/minor numbers.~~ **Fixed in 0.11:**
  device nodes are made from sysfs uevents (`devcheck.c`), and `/system` comes
  from `emos.system=` on the cmdline (p13 when absent). `/data` is still
  hardcoded to p16; that was checked on a FireOS 6 device under amonet v2 and
  is still correct there, but nothing enforces it.
- **An update interrupted by a power cut during the boot partition write
  cannot be undone by the Echo.** The write takes about a second; an image
  that fails before init runs needs TWRP and a cable. Everything after the
  write is covered by the trial and the rollback.
- **The rollback record has not run on a device.** It was added after the
  hardware run that exercised the rollback, and is covered by `trialcheck.c`.
- ~~The provisioning wizard cannot install a FireOS 6 image yet.~~ **Fixed
  in 0.8:** the release carries `init32` and emOS's own WiFi tools in
  `emos-payload.zip`, and the controller builds from it.
- **WPA3 is one layer away, not three.** Asked of the driver rather than
  inferred from kernel strings: userspace is solved, since emOS now ships a
  supplicant with SAE; **PMF is not blocked** — the driver advertises
  BIP-CMAC-128, which corrects a previously recorded belief that the closed
  firmware prevented it; but the driver does not do SAE and
  `NL80211_CMD_EXTERNAL_AUTH`, which would let the supplicant do it instead,
  is a Linux 4.17 addition on a 3.18 kernel. Both cfg80211 and the wlan
  driver are built in, so there is no module to replace — it is a kernel
  build, which puts it on the same fork as the arm64 kernel work.
- **A device on emOS cannot start the wizard directly, and nothing in the
  wizard says so** — but since 0.4 there is a one-command way round it, so
  this is an unhelpful error rather than the dead end it was.

  Step 0 needs adbd, which emOS does not have and will not — `f_acm` is the
  whole point of not needing a daemon. So the USB picker offers nothing and
  the step fails with an error about the wrong device, which does not name the
  actual reason.

  **`/init recovery` from the console is the way through.** The wizard's first
  step already accepts a device that is in TWRP (it reads the FireOS build off
  `/system`, since every property in recovery belongs to the ramdisk), so
  reaching recovery is the whole of what was missing. What remains is that
  nothing tells you that, and the duplicate-serial guard still refuses a
  device that is already registered — it offers to delete it, which is the
  right answer but has to be found.

  Noticed by Wil on 2026-09-05, after the flow was built. The design's open
  questions covered FireOS → emOS and deferred it; **nobody asked the
  reverse**, which is how it got this far.

  The other three paths remain, and none of them is in the wizard either:

  - **Return to stock, by hand.** Boot into TWRP — unplug the power, hold
    **mute** or **+** (volume up) down, and apply power with it still held,
    until the ring changes (which button depends on the amonet version) —
    then wipe
    cache, wipe data, sideload the FireOS 5 image, **and then flash
    `f1r30s.zip`**. That last step is not optional: a stock flash restores
    dm-verity against a partition table the unlock modified, so **the OS will
    not boot without it** (`docs/rooting.md`). It is also the same four steps
    that prepare a device for EchoMuse in the first place, on FireOS or emOS,
    so this returns the device to the state an install starts from rather than
    to a factory one.

    Note it WIPES `/data`, so EchoMuse and its config go with it. That is the
    difference between this and restoring the escrowed boot image, which
    leaves `/data` alone but also leaves the device on FireOS with emOS's
    install still sitting there.
  - **Flash over the network from the running emOS**, which is how development
    images are already moved (~30s a cycle). The device has a root shell and
    the controller can reach it, so this is the natural home for a real
    re-provision and needs no USB at all.
  - **The console**, for a device that is on emOS but not on the network.

  The middle one is still the fix worth building, and it is the same self-flash
  the design deferred for FireOS → emOS — it needs no USB and no recovery at
  all. It is no longer urgent, though: `/init recovery` plus the wizard's
  existing TWRP entry covers the case that mattered. Keep the escrowed boot
  image regardless; it is the ten-second undo for a device that will not boot,
  which is the one situation none of these paths help with.

## What emOS is worth beyond the stunt

It is a known-good userspace that boots on this hardware, so any future
kernel can be tested with this exact initramfs and debugged interactively
rather than one bit per ten-minute cycle. It also removes the reasons for
several Android call sites in the firmware: the `stop <service>` sites exist
only to fight mediaserver for the audio path, and the jack drift reconciler
exists only because the HAL rewrites our mixer settings. Neither has anything
to fight here.
