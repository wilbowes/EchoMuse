# Boards: how the firmware finds its hardware

The firmware is one binary. At start-up it works out which board it is on,
looks up where that board's parts are **by name**, and opens what it found.
Adding a board means describing it in one file; the drivers stay as they are.

Four boards are described: the Echo Dot 2nd gen (`biscuit`), the Echo 2nd
gen (`radar`), the Echo Dot 3rd gen (`donut`) and the Echo Spot 1st gen
(`rook`). This page is for anyone trying the firmware on something else.

Related reading: [`porting/README.md`](../porting/README.md) for the scripts
that profile an unsupported Echo, and
[device-controller-interface.md](device-controller-interface.md) for the wire
protocol a board has to speak.

## Board facts

What each supported Echo is made of. **Look here first**: a fact in this table
is settled. Angles are clockwise from 12 o'clock, seen from above, with the
volume up button at 12.

| | Dot 2 (`biscuit`) | Echo 2 (`radar`) | Dot 3 (`donut`) |
|---|---|---|---|
| In short | the reference board | **a Dot 2 on a bigger speaker**: same ring, microphones and buttons | its own layout |
| Chip | MT8163 | MT8163 | MT8167B |
| Volume up, action, volume down, mute | 0°, 90°, 180°, 270° | 0°, 90°, 180°, 270° | 0°, 90°, 180°, 270° |
| Ring LEDs | 12, clockwise | 12, clockwise | 12, clockwise |
| LED 0 | 225° | 225° | 195° |
| LEDs beside the action button | 7 and 8 | 7 and 8 | 8 and 9 |
| Edge microphones | ch0 330°, ch1 30°, ch2 90°, ch3 150°, ch4 210°, ch5 270° | ch0 330°, ch1 30°, ch2 90°, ch3 150°, ch4 210°, ch5 270° | ch0 0°, ch1 90°, ch2 180°, ch3 270° |
| Centre microphone | ch6 | ch6 | none |
| Centre to edge microphones | 36 mm | 36 mm | 32.5 mm |
| Microphone stream | `TLV320AIC3101 Capture` | `TLV320AIC3101 Capture` | `TDM_Capture` |
| Playback stream | `TLV320AIC3204 Playback` | `TLV320AIC3204 Playback` | `DL1_Playback` |
| Playback loopback | ch7 left, ch8 right | ch7 left, ch8 right | its own stream, `DL1_AWB_Record` |
| Bass guard | 115 Hz | 70 Hz | 70 Hz |

No LED sits on an hour on any of them: 12, 3, 6 and 9 o'clock each fall between
two.

The firmware's copy is `device/pkg/board/hardware.go`, with how each value was
found. `TestTheBoardFactsMatchTheCode` compares the two, so change them
together.

## The aim

- **One binary for every board**, on FireOS and on emOS. emOS is where every
  board is meant to end up, so a board description must not depend on
  Android's audio HAL or services to work.
- **Nothing is opened by number.** `/dev/input/event2` is the volume keys on
  a Dot 2 and a touchscreen on an Echo Show 5. Opening the wrong one succeeds
  and reads nothing, so the failure is silent.
- **A board that is not described is not guessed at.** A part the board does
  not state is not opened.

## How it works

1. **Detect.** `board.Detect` reads Amazon's product id from
   `/proc/idme/device_type_id` and matches it exactly against the known
   boards. The device tree cannot do this: every MT8163 product reports the
   same model.
2. **Describe.** Each board has a `Hardware` value in
   `device/pkg/board/hardware.go` naming its parts.
3. **Resolve.** `board.Resolve` finds each named part on the running device,
   using the files below. Two parts with the same name is an error, never
   "take the first".
4. **Open.** The drivers under `device/internal/bindings/` ask
   `board.CurrentLayout()` and open what it returned.

| Part | Named by | Looked up in |
|---|---|---|
| Buttons | input device names, a list; a key means what its code says, whichever device carried it, unless the board states another code for it (`KeyCodes`) | `/proc/bus/input/devices` |
| LED ring | i2c driver name | `/sys/bus/i2c/devices/*/name` |
| Microphone and speaker PCMs | ALSA stream name | `/proc/asound/pcm` |
| Ambient light sensor | driver name on the i2c or IIO bus, plus the attribute that reads lux | `/sys/bus/i2c/devices/*/name`, `/sys/bus/iio/devices/*/name` |
| Mute button LED | sysfs GPIO number | stated by the board |
| Microphone mutes | ADC mute mixer control names | stated by the board (`MicMutes`) |
| Bluetooth controller | HCI device path | stated by the board |
| Codec routes and mic input levels | mixer control names and values | stated by the board (`Routes`, `InputGains`) |
| Speaker | amp switch, hardware volume and its mute and 0dB values, the jack table, amp mute control, codec filter, bass band | stated by the board (`Speaker`) |

The firmware prints the result at start-up, one `[board]` line per part.

## See what a device resolves to

```
server board
```

This prints the board and where each part was found, and changes nothing. It
is safe to run next to a running firmware. On a Dot 2:

```
board: biscuit
keys: "mtk-kpd" at /dev/input/event1
keys: "keys" at /dev/input/event2
led ring: "is31fl3236" at /sys/bus/i2c/devices/0-003f
capture: "TLV320AIC3101 Capture" at card 0 device 24
playback: "TLV320AIC3204 Playback" at card 0 device 23
mute led gpio: "444"
light sensor: "tsl2540" (als_lux, i2c)
light sensor: "tsl2584tsv" (illuminance0_input, iio)
bluetooth hci: "/dev/stpbt"
```

On a board the firmware does not know, the first line is `board: unknown` and
the rest is the Dot 2's layout, because that is what the firmware assumed of
every device before boards were told apart. **Do not start the full firmware
on an unknown board on the strength of that output** — see the mute LED
warning below.

## Trying a new board

Before any code, collect what the device reports. Run
`porting/profile.sh` (read-only) and keep the output: it contains everything
the steps below ask for.

1. **Get the product id.** `cat /proc/idme/device_type_id`. The value ends in
   a NUL byte; the 14 characters before it are the id.
2. **Read the names.**
   - `cat /proc/bus/input/devices`: the `N: Name=` of the device that carries
     each key. Press the buttons under `getevent -l` to see which device each
     one arrives on.
   - `cat /proc/asound/pcm`: the stream name is the text after `CC-DD: ` up
     to the DAI name. On a Dot 2, `TLV320AIC3204 Playback`.
   - `for d in /sys/bus/i2c/devices/*; do echo "$d $(cat $d/name)"; done`:
     the ring driver and the light sensor.
3. **Add the board** in `device/pkg/board/`:
   - `board.go`: a `Board` with its `ID` and `DeviceTypeID`, added to `Known`.
   - `hardware.go`: its `Hardware`. Leave out anything you have not
     confirmed. Leave `Fallback` fields empty: they exist so the Dot 2 fleet
     keeps working if a kernel renames something, and a new board has no
     fleet to protect.
4. **Add a fixture** under `device/pkg/board/testdata/<board>/` with the
   files from step 2, and a test like
   `TestBiscuitResolvesToTheNumbersItAlwaysUsed` that pins where each part
   resolves. Every fixture must detect as exactly one board.
5. **Build and run `server board`** on the device. Every part should be found
   by name. A line saying `not available` is a part the firmware will not
   open.
6. **Then** start the firmware, with the speaker volume low and the device
   somewhere you can power-cycle it.

| File | What goes there |
|---|---|
| `device/pkg/board/board.go` | The board's id and Amazon product id |
| `device/pkg/board/hardware.go` | Where its parts are, by name |
| `device/pkg/board/tuning.go` | Thermal and CPU policy for emOS. Optional; without it the kernel's stricter defaults stay |
| `device/pkg/board/testdata/` | What the device reported, as a fixture |
| `device/pkg/board/guard_test.go` | Nothing to add. It fails the build if a driver opens hardware by number |

## What the description does not cover yet

These are still written for the Dot 2 inside the drivers. A board that
differs in any of them needs code, and the description will grow to hold
them as boards are added.

- **Microphone format.** The layout is the board's (`Mics`: the channel
  count, each edge microphone's channel and angle, the centre one if any, and
  a loopback channel if the frame carries one), but the samples must be the
  Dot 2's S24_3LE or the Dot 3's S32_LE (24 bits in the top three bytes),
  with the microphones on channels 0 onwards. A board
  whose capture is different states no capture PCM and runs as a speaker: no
  `mic` capability, its listening reported as degraded with the reason, and
  no voice turn from the button.
- **The speaker's start-up order** around the amp, the volume and a board's
  hardware mute, which is shared.
- **Start-up order.** Some boards need one PCM opened before another. The
  one case handled is a playback loopback opened before the microphones
  (`Loopback`).
- **Android services.** `stop mixer`, `stop media` and `stop ledcontroller`
  are run as they are named on the Dot 2. Amazon's button service is
  `acebutton` on FireOS 5 and `acebuttond` on FireOS 6, and both are stopped.
- **CPU core parking** under `/proc/hps`, which is MediaTek's.
- **WiFi.** `wlan0` and wpa_supplicant. What differs here is FireOS against
  emOS, which the firmware already handles.

## Caveats

**A wrong GPIO can silence the speaker until reboot.** The Dot 2's mute
button LED is sysfs GPIO 444. On the Echo Dot 3rd gen that number is a
different SoC pin, in use as an audio clock; exporting it switches the pin
to plain GPIO and the amplifier shuts down until the next boot. A board
states its own `MuteLEDGPIO`, and a board that states none has no mute LED
driven. An *unknown* board still gets the Dot 2's layout, including 444, so
add the board before running the firmware on it.

**The i2c bus listing is not an inventory.** Names under
`/sys/bus/i2c/devices` come from the kernel's board file and appear whether
or not the chip is soldered on. The Dot 2 lists two light sensors and has
one. A name with a working attribute behind it is a part; a name alone is
not.

**A device node existing does not say how it behaves.** `/dev/stpbt` is
MediaTek's combo-chip Bluetooth node on the Dot 2 and the Dot 3 both, but the
Dot 3's driver returns 0 bytes from `read()` when nothing is queued where the
Dot 2's blocks, and reading it as a file ended every session at its first
command. That is why each board states its Bluetooth device and how it is
read.

**Resolve keys by device name, not by what a device claims to support.** On
the Dot 2 both input devices advertise the volume-down key, and only one of
them ever sends it.

**Mixer control numbers move between kernels.** FireOS 6's kernel has two
more controls than FireOS 5's, so every number after them shifts. Writing to
the wrong control succeeds. Use names, through `internal/bindings/mixer`.

**Do not use Amazon's HAL constants as measurements.** The HAL's mute LED
constant is off by one from the kernel's numbering and its amp gain control
does nothing on the Dot 2. Measure on the device.

**Things that hang or wedge a device.** Do not `unbind` a driver to
experiment (the next read hangs until a power cycle). Do not run `tinyplay`
while the firmware is running (they contend for the same PCM). Do not read
`power_button_state` under the FireOS 6 privacy driver (it blocks).

**Do not carry Amazon's files.** Read values off your own device and put the
numbers in the description. Config files, firmware and libraries from the
stock system do not go in the repository.

**One unit is one data point.** Parts are second-sourced between production
batches: some Dot 2s have a different light sensor on a different bus. Say
how many units a value was read from.

## What reaches the controller

A part that was not found by name is reported to the controller once per
start, as a warning in the device's log on the dashboard: `[board] keys:
no input device named "mtk-kpd"; using /dev/input/event1 as on every unit
measured`. A device no board matched reports `[board] not identified`. If you
see either on a Dot 2, please open an issue with the output of `server board`.

## Credits

What this page says about boards other than the Dot 2 comes from people who
put the firmware on their own hardware and wrote down what they found:

- **Echo Dot 3rd gen:** @shortgame11 (the first working port, and the
  findings about the amplifier, its clock and GPIO 444, and that the speaker
  route is decided at stream open), @technotiger (profile and probe runs,
  and that its Bluetooth radio reads differently from the Dot 2's).
- **Echo 2nd gen:** @vithurshanselvarajah and @jcsnider (the port, emOS on
  it, the 9-channel capture and the speaker bring-up), @sascha-hemi (the
  jack's filter swap, and that the Dot 2's bass guard removed its bass),
  @colin715 (test runs).
- **Echo Show 5:** @imduffy15.
- **Echo Spot 1st gen:** @wilbowes (the first profile, #991), @pjacobs-eu
  (the board description, and the firmware and emOS running on it).

## Where the Dot 2's values came from

Names were read from three units on 2026-10-04: one on stock FireOS 5, one on
emOS with the FireOS 6 (32-bit) kernel and one on emOS with the FireOS 5
(64-bit) kernel. All three report the same names at the same numbers. The
first unit's output is the fixture at
`device/pkg/board/testdata/biscuit-fireos5/`.

## The Echo 2nd gen (`radar`)

Read from one unit (035T, stock FireOS 6, build NS6575) on 2026-10-23, and
checked against the port in #687. Every input device, PCM and i2c client is
the Dot 2's, by name and by number, and so is the microphone layout: the
same 9 channels, ch0 to ch5 clockwise around the ring, ch6 in the centre,
ch7 and ch8 the playback loopback. The fixture is
`device/pkg/board/testdata/radar-fireos6/`. What differs is the speaker:

- **A hardware mute, `MFP Gpio Mute`.** The codec driver sets it at every
  stream open and close and keeps it through an underrun, and the speaker is
  silent until it is released. The firmware releases it once the stream runs.
  The Dot 2 has a control of the same name that drives nothing.
- **A codec filter, `biquad coefficients` (117 bytes).** It resets to zeros,
  which is silence. The values are read at start-up from the unit's own
  `/system/etc/audio_device.xml`, one for the speaker and one for the jack,
  and never carried in the repository.
- **Its own bass band.** Band 1 of the unit's own `MBCL.cfg` is 0 to 70Hz
  from -25dB; the Dot 2's is 0 to 115Hz from -50dB, which removed the
  woofer's bass at any normal level.
- **Start-up.** The driver ramps the codec itself for about 1.3s before the
  stream runs. The amp comes on, the DAC goes to unity, and the mute is
  released last: of the orders tried, the quietest on the unit's own
  microphones.

No mute button LED is stated (`MuteLEDGPIO` empty), and there is no thermal
profile, so emOS runs the kernel's defaults.

## The Echo Dot 3rd gen (`donut`)

Read from one unit (41C8, stock FireOS 6.5.7.5, build NS6575) on 2026-10-24.
An MT8167 board with its own layout; no input device or PCM shares the Dot
2's name. The fixture is `device/pkg/board/testdata/donut-fireos6/`.

- **Buttons.** `gpio-keys` carries the action button (`KEY_HELP`) and the
  volume pair, and autorepeats while a key is held; `gpio-privacy`, Amazon's
  privacy driver, delivers the mute button. The button flips a hardware latch (`state`) and the driver reports one `KEY_MUTE` 200 ms after the last flip, so the firmware sets its mute from `state` rather than toggling per event. The mute LED is the privacy
  driver's own, so the board states no mute LED GPIO: GPIO 444 here is an
  audio pin, and exporting it silences the amplifier until reboot.
- **Speaker.** `DL1_Playback` into a TAS2770, which has no amp switch. Its
  digital volume (`PCM Playback Volume`, 0dB at 255) is held at unity and is
  what silences it. Routes, the speaker path and the headphone path are read
  from the unit's own `/system/vendor/etc/mixer_paths.xml`. The firmware runs
  the Dot 2's 2048-frame period on it.
- **Microphones.** `TDM_Capture`, 4 channels of S32_LE at 16kHz (24 bits
  used), one microphone beside each button and none in the centre, on two
  tlv320aic3101 (ADC_A and ADC_B, which are also the only mutes). The wake
  word listens on the one beside the action button, ch1.
  The playback loopback is its own PCM, `DL1_AWB_Record`, 2 channels of S16
  at 48kHz, and it **must be open before the microphones**: the other way
  round the amplifier loses its clock until reboot. The board states it as
  `Loopback`; if it is not found the microphones are not opened at all.
  It is also the echo canceller's reference, once the firmware has measured
  the echo delay from the audio, and the software reference until then:
  26-28 dB of cancellation against 8.5-17 dB (41C8, 2026-11-07). The firmware
  reads it a period at a time, because a whole-buffer read repeated stale
  audio.
- **Light sensor.** tsl2572 on the IIO bus, `in_illuminance0_input`, which
  reads lux as a decimal. The i2c bus also lists an opt3001 with no driver
  bound.
- **Bluetooth.** `/dev/stpbt`, MediaTek's node as on the Dot 2, but its
  driver (`btmtk_fops_*` in the kernel log) returns 0 bytes from `read()`
  when nothing is queued, so the firmware reads it through `poll(2)`
  (@Starker3, #1044). Measured on one unit under stock FireOS 6.5.7.5
  (2026-10-24): the proxy ran with 0 HCI errors, and Home Assistant saw 24
  BLE devices through it in 30 s against 7 through its own adapter. The
  driver is a module, `btmtksdio.ko`, for the MT7668 that also carries the
  WiFi; emOS loads it after the WiFi modules and makes the node from its
  uevent. Measured on 41C8 under emOS (2026-11-07): the scan starts about
  30 s after power-on with no HCI errors, and Home Assistant takes adverts
  through the Echo's proxy.
- **Bluetooth address.** Each Echo's own, from idme `bt_mac_addr`, is loaded
  into the chip at the start of every Bluetooth session; without it every
  Dot 2 shares one default address. A new board gets this if its idme has
  the address.

## The Echo Spot 1st gen (`rook`)

Read from one unit (02ET, stock FireOS 5.5.6.9) on 2026-12-20 and run on the
same unit under emOS with its own FireOS 5 kernel. A second unit (05EU) was
profiled in #991 and agrees on everything both measured. An MT8163 board
with the Dot 2's codecs: every PCM is the Dot 2's by name and by number, and
so is every mixer control the description uses. The fixture is
`device/pkg/board/testdata/rook-fireos5/`.

- **Buttons.** Volume arrives on `keys`, which is `event4` here and `event2`
  on the Dot 2; `event2` is a motion sensor. The mute button arrives on
  `mtk-kpd` as `KEY_POWER`, so the board states `KeyCodes` to have it read
  as `KEY_MUTE`. There is no action button.
- **Mute.** The kernel has Amazon's privacy driver with its three attributes
  (`privacy_state`, `privacy_trigger`, `privacy_timer_on`) on the keypad
  device itself, where the FireOS 6 kernels have them under `amz_privacy`.
  The firmware finds either. The driver lights the button's LED, so the
  board states no `MuteLEDGPIO`: gpio 444 is the kernel's own input here.
- **Microphones.** `TLV320AIC3101 Capture`, 6 channels of S24_3LE at 16kHz:
  four microphones on ch0 to ch3 from two tlv320aic3101 (ADC_A and ADC_B)
  and the stereo playback loopback on ch4 and ch5. The firmware confirmed
  the loopback at start-up (silent when idle, audio when playing) and uses
  it as the echo canceller's reference. **The microphones' angles are not
  measured**: the description states them a quarter turn apart, and the
  direction worked out for a talker is not to be relied on until someone
  runs a tap test.
- **Speaker.** The Dot 2's amp switch, volume and jack table, and the Dot
  2's bass band, because the Spot's own `MBCL.cfg` has not been read.
- **No LED ring.** The Spot has a round 480x480 screen (`mtkfb`), a
  touchscreen and a camera, none of which the firmware drives. What the ring
  states should look like on a screen is open in #991.
- **Bluetooth.** A Broadcom BCM43569 whose Bluetooth half is on a UART, not
  `/dev/stpbt`. The board states no HCI device, so there is no BLE proxy.
- **WiFi.** The same BCM43569, on USB, driven by the stock `bcmdhd.ko`.
  emOS needs its own changes to bring it up; they are not in the tree yet.

Run on 02ET under emOS (2026-12-20): wake word on the device, a voice turn
through Home Assistant with speech from the speaker, volume and mute from
the buttons. Not measured: echo cancellation depth, barge-in, the jack,
and anything under stock FireOS beyond `server board`.

**The partition layout is not the Dot 2's.** On the Spot `boot` is
`mmcblk0p9` and `recovery` is `mmcblk0p10`; on the Dot 2 `boot` is
`mmcblk0p10`. The setup wizard and the emOS update write the Dot 2's
numbers, so **do not run either against a Spot**: they would write a boot
image over its recovery.
