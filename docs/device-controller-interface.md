# The Device ↔ Controller Interface

This is the contract a device binary implements to be driven by the EchoMuse
controller. It exists so a **new board** — the Echo Show 8 (`crown`) is the
first after the Echo Dot (`biscuit`) — can be built against a written
specification rather than by reading the Dot's source. The controller is
already board-agnostic; a new board is almost entirely a fresh set of hardware
**Bindings** behind this same wire protocol.

The authoritative
source for every message and field is the code cited inline; where this
document and the code disagree, the code wins and this document is the bug.

## The two rules everything else serves

Both are guarded by `controller/tests/test_capabilities.py`. A board that
honours them can pair with any controller version, and vice versa.

- **Negotiate by capability, not version.** The device announces what it
  implements in its `register` message; the controller reads
  `Device.capabilities` and gates each feature on the relevant string. Never
  compare version strings — that puts release history in the controller and
  misjudges dev builds. A UI control whose capability the device lacks is shown
  **disabled with the reason**, never as a control that silently does nothing.
- **Degrade to old behaviour, never to a wrong answer.** Unknown JSON fields
  and message types are ignored in both directions. Where a new field records a
  measurement, absence stores as **NULL, not 0** — a device that cannot report
  a thing must not read as having reported zero.

## The three planes

Each device opens **three** WebSocket connections to the controller. The
controller is discovered by mDNS (`_emcontroller._tcp.local`); the device dials
out on all three.

| Path | Payload | Direction | Purpose |
|------|---------|-----------|---------|
| `/control` | JSON text | bidirectional | Registration, LEDs, mic start/stop, button/state events, config push, WiFi, shell control |
| `/data` | binary | bidirectional | Mic PCM in; speaker + music PCM out |
| `/shell/{device_id}` | raw binary | device-dialled on demand | Root shell proxy, opened only after a `shell_open` command |

All three exist in plain (`ws://`) and TLS (`wss://`) form; see
[Link auth & TLS](#link-auth--tls). The `/shell` plane is not dialled until the
controller asks for it. A plain `/shell` session carries raw bytes both ways;
a `pty:true` session frames what reaches the device: `0x00` + stdin bytes, or
`0x01` + cols and rows as two `u16 BE` for a resize
(`device/internal/client/control.go`, `shellFrameStdin`/`shellFrameResize`).

**Keepalive and loss.** The controller sends a WebSocket ping every 20s on each
plane and closes a connection after **30s** with no pong
(`WS_PING_TIMEOUT_S`); answer pings promptly, which means never blocking the
goroutine or thread that reads the socket. Home WiFi loses packets, so a device
should set **`TCP_THIN_LINEAR_TIMEOUTS`** on its sockets (Linux: retransmit on a
linear timer while under four segments are in flight, instead of doubling);
the controller sets it on its end. On a board whose radio shares an antenna
with Bluetooth, **stop any BLE scan while the link carries a turn, a reply or
a shell session** — on the Dot a running scan made the AP resend 47-150% of
frames (see "The LE scan costs the WiFi link" in `device/CLAUDE.md`).

## Registration and capabilities

Immediately after the `/control` socket opens, the device sends one `register`
message (`device/internal/client/control.go`):

```json
{
  "type": "register",
  "device_id": "<stable id>",
  "version": "<firmware version, from build ldflags>",
  "capabilities": ["mic", "speaker", ...],
  "ip": "<local ip, omitted if 127.0.0.1 or unresolved>",
  "ambient_light_status": { "...": "..." },
  "base_os": "emos | fireos | unknown",
  "pairing": true,  // only during a pairing window (capability `pairing`)
  "board": "<pkg/board id, or unknown>",
  "kernel_arch": "<uname -m, e.g. aarch64>",
  "kernel_release": "<uname -r, e.g. 3.18.19+>",
  "boot_id": "<the kernel's /proc/sys/kernel/random/boot_id>",
  "boot_reason": "<androidboot.bootreason, e.g. power_key, wdt_by_pass_pwk>",
  "firmware_trial": true,  // only while new firmware is on trial
  "emmc": { "rev": 7, "preEol": 1, "lifeA": 1, "lifeB": 2,
            "name": "FJ25AB", "date": "08/2017", "manfid": "0x000015" }
}
```

`base_os`, `board` and the two `kernel_*` fields describe the boot and are
informational: the controller stores and displays them, gates Android-only
payloads on `base_os`, and names the Echo's model in Home Assistant from
`board` (`em_boards`; absent or `unknown` shows the Dot 2's). The kernel pair is omitted if `uname` fails. A device
for a new board should send all of them.

`firmware_trial` is there while `/data/local/etc/echomuse/firmware.trial` is:
the controller writes that file as it switches firmware slots, and must remove
it over `/shell` within ten minutes of the Echo's start or the Echo goes back to
the old slot (`em_firmware_trial`, `start_server.sh`).

`boot_id`, `boot_reason` and `emmc` are boot-time health, each omitted when it
cannot be read. The controller keeps one row per `boot_id` (a device
re-registers on every redial) for the reason, and one row per day for the
wear, which the device also sends on the `stats` tick, re-read every six
hours, because a device can run for months without rebooting. Both show on
the Status tab. `emmc` carries the eMMC's own EXT_CSD bytes (JEDEC JESD84-B51): `rev` is
EXT_CSD_REV [192], and below 7 the other three mean nothing; `preEol` is
PRE_EOL_INFO [267] (1 normal, 2 warning, 3 urgent); `lifeA`/`lifeB` are
DEVICE_LIFE_TIME_EST_TYP_A/B [268]/[269] (1–10 in 10% steps, 11 past rated
life). Find the eMMC by type (`/sys/bus/mmc/devices/*/type` = `MMC`), not by
number. `boot_reason` comes from the kernel cmdline and is absent where the
cmdline is truncated before it, as on biscuit's FireOS 6 kernel.

`capabilities` is the negotiation signal. The Dot announces the capabilities
below (`capabilities()` in `control.go`):

| Capability | Condition | Meaning |
|------------|-----------|---------|
| `mic` | unless the firmware found no microphone it can read (`MicUnavailable()`) | Streams mic PCM on `/data` |
| `speaker` | always | Plays speaker PCM from `/data` |
| `leds` | always | Accepts `leds` frames |
| `led_anim` | always | Renders animations locally from one `led_anim` spec per state change (vs. controller-streamed frames) |
| `buttons` | always | Emits `button` events |
| `oww_shadow` | always | Can score the wake word locally and **report** (never act) |
| `oww_trigger` | always | Can **act** on its own wake detection — kept separate from `oww_shadow` on purpose (see below) |
| `button_hold` | always | Emits long-press (`heldMs`) |
| `audio_mix` | always | Holds music on its own frame types and mixes it under voice rather than pausing |
| `oww_local_only` | always | Can listen **privately**: score its own wake word and send nothing until it fires. Whether it is doing so is `listen_state` — see [listening.md](listening.md) |
| `aec_hw_ref` | always | Can take the AEC far-end reference from a playback loopback in the mic capture itself, and falls back to the software tap at the ALSA write when the board has none |
| `output_chain` | always | Can run the speaker output chain (EQ → bass guard → limiter) itself, at the ALSA write, from the config keys `eqBands`, `eqLoudness`, `limiter*`, `bassGuard*`. Runs it only when the controller's `ack` carries `output_chain` too, which is the controller saying it has stopped processing: either half alone keeps the old path, so audio is never shaped twice |
| `wake_cue` | always | Can generate its own wake sound, at `wakeSoundLevel`, independent of volume. Plays it when `wakeSound` is on and a wake has WON: on `listen_ack` for a private-listening session, or on `play_cue` otherwise — never at the crossing, so a ceded wake is silent |
| `volume_cue` | always | Can generate a `volumeButtonSound` preview at the newly selected level after a physical-button change, or repeat it for another Volume Up press at maximum; only while voice and music are idle |
| `wake_mic` | always | Reads `wakeMic` (0 = the centre microphone, 1 to 6 = perimeter MK1 to MK6) and listens for the wake word on that microphone. For a unit whose centre microphone has failed (#705). Without it the controller shows the setting disabled. |
| `remote_volume_arc` | always | Can show the cyan level arc for changed, non-zero remote volume commands when the opt-in `remoteVolumeArc` setting is on. Physical buttons remain unconditional; mute, boot restore, and duplicate state syncs remain silent |
| `response_level` | always | Can boost the voice plane relative to device volume with `responseLevel` (`low` / `medium` / `high` = 0 / +6 / +12dB). The boost is applied before voice/music mixing and capped so it plus device volume never exceeds unity |
| `stock_sound` | only on a board whose speaker layout has a `Voicing` (`board.CurrentLayout().Speaker.Voicing`) | Voices its own speaker while it runs the output chain with no plug in the jack: its own volume law, driver correction and compressor bands, with no key to turn them off. Keeps the bass guard on while it does, whatever `bassGuardEnabled` says; the controller hides that switch for such a device |
| `identify_ring` | always | Handles `identify` (#860) by taking the whole ring for 30s, above turns, replies, the mute ring and the volume arc, whatever the Echo is doing and whether or not it is muted. The mute button's own LED is a separate GPIO and keeps showing mute. No fallback: the controller offers Identify only to firmware that announces this |
| `playback_start` | always | Sends `playback_started` when a voice stream's first period reaches its ALSA write, so the controller raises the meter ring at the moment sound begins instead of estimating it from the prime window. Without it the controller keeps the estimate, which errs early by up to that window |
| `wake_clip` | always | Can send the audio before each of its own wakes (`0x0B` on `/data`) while listening privately, when `wakeClipUpload` is on for it and the controller announced `wake_clip`. Whether it is doing so is `wakeClips` on `listen_state` |
| `relay` | always | Can reach its controller through a relay when home does not answer. Home comes first: its last address is kept in `home.json` across restarts (TLS links only), and is checked again just before the relay is tried. Takes `relay_config` and answers with `relay_key`, both only on a TLS link at home. See [relay-security.md](relay-security.md) |
| `voice_opus` | always | Decodes voice replies sent as Opus packets (`0x09` on `/data`), about a twelfth of the data of raw `0x02` audio. The controller uses it only for a device that also runs the `output_chain`, and falls back to `0x02` when it has no encoder. Music (`0x04`) stays raw |
| `music_opus` | always | Decodes music sent as Opus packets (`0x0A` on `/data`), a sixth of the data of raw `0x04` audio. Used only for a device that also runs the output chain |
| `ambient_light` | only if the sensor is actually readable (`als.Present()`) | Reports light readings |
| `thermal` | only if the kernel exposes a thermal zone | `cpuTempC` and `maxTempC` on the `stats` report become CPU Temperature and Hottest Zone Temperature in Home Assistant, diagnostic sensors disabled by default; a reading it could not take is `null` |
| `ssh` | only if the image carries `/sbin/tinysshd` (emOS) | The config keys `sshEnabled` and `sshAuthorizedKeys` (Ed25519 only) are written for emOS's init, which runs SSH itself so it works when the firmware does not. The `stats` report carries `ssh`: `{listening, hostKey}`, read from the kernel's socket table and the host key, never from the setting; `null` without the capability |
| `sendspin` | always | Can be a Sendspin player (#89) for synchronised multi-room audio from Music Assistant, run when `sendspinEnabled` is on. Music Assistant connects to the device directly (port 8928, advertised as `_sendspin._tcp`); nothing of the session crosses the controller. Whether it is running, connected or paired is the `sendspin` status |
| `wake_word_off` | always | Honours `wakeWordEnabled: false` (Home Assistant's "No wake word"): a wake crossing is reported as a shadow cross and opens no session and no turn. The button still works. Without it the controller declines "No wake word" for an Echo in `listen_state` `local` |
| `wake_word_2` | always | Scores a second wake word beside the first (`owwModel2`, `owwThreshold2`) on the same melspectrogram and embedding, and names the model that fired on `oww_wake` (`model`). Without it the Echo hears its first word only; the dashboard hides the slot-2 choice and says the firmware needs updating, unless the controller scores the wake word (#112) |
| `pairing` | always | Asks to pair itself when its owner holds the action button 7 s while it has no controller link or one over plain (5 s, on any link, before v2.19.0; an Echo on wss is already paired, and its hold reaches HA as a long press): a `pair_request` every 5 s on a live link, or otherwise registers with `"pairing": true` on every dial for the 2-minute window, falling back to plain (without its token) when wss cannot connect. The window closes early once new credentials land, so the redial they cause does not ask again. Without it the controller offers the admin a **Pair** action instead, since the device cannot ask |
| `no_speech_timeout_s` | always | Accepts a per-turn override of the 5-second wait for speech on a bounded `mic_start` |
| `ble_connect` | always | Can hold Bluetooth LE connections for the controller and speak GATT over them (#656): up to three links, requests and results as `0x08` frames on `/data`. Acts only while `bleProxyEnabled` and `bleProxyConnections` are both on, and only against a controller announcing `ble_connect` back |

**`aec_hw_ref` is a capability with a runtime companion, and both are needed.**
The capability says the firmware knows *how* to use a hardware echo reference.
Whether the board actually has one is answered by `aecRef` on the periodic
`stats` message — `"hw"`, `"sw"` or `"off"`, and **absent** from firmware too
old to say, which must not be read as `"sw"`.

The split exists because the proof is only available at runtime: a channel is
confirmed as a playback loopback by being bit-exact silent at idle *and*
carrying audio while the speaker plays, and nothing has played at registration
time. It matters for the AEC delay control, which compensates write-to-ear
latency for the software tap and means nothing on a frame-aligned hardware
reference. Gating that control on the capability would grey it out on every
current device, including those that fall back to the tap and need it; gating
it on `aecRef == "hw"` disables it exactly where it does nothing.

A board with no loopback announces `aec_hw_ref` and reports `aecRef: "sw"`
forever, which is the correct degraded behaviour and needs no controller
change.

**`oww_shadow` and `oww_trigger` are two capabilities, not one, and that split
is load-bearing.** Shadow shipped first, so there is firmware in the field that
scores and reports but has no code to act on a detection. A controller that
treated "can score" as "can trigger" would stand down its own wake detection
and wait for a trigger the device never sends — a device that scores perfectly
and never answers. A board that scores locally SHOULD announce both; a board
that only relays scoring announces `oww_shadow` alone.

The controller reads capabilities via `@property` gates on the `Device` class
(`controller/em_device.py`): `led_anim_capable`, `audio_mix_capable`,
`mic_capable`, `button_hold_capable`, `oww_shadow_capable`,
`oww_trigger_capable`, `oww_local_capable`, `aec_hw_ref_capable`,
`pairing_capable`, `ble_connect_capable`, `sendspin_capable`,
`wake_cue_capable`, `follow_up_timeout_capable`, `wake_word_off_capable`, `wake_mic_capable`,
`identify_ring_capable`, `volume_cue_capable`, `remote_volume_arc_capable`,
`response_level_capable`, `stock_sound_capable`, plus direct membership
checks for the rest. Every
string the controller checks must be one the device can send, and every string
the device sends must be one the controller understands — both directions are
pinned by `test_capabilities.py`, because a typo on either side fails silently.

## `/control` — JSON messages

Dispatched on the device by the type switch in `control.go`. Unknown types are
ignored (forward-compatibility). Payload fields below are the ones acted on;
absent optional fields take prior/default behaviour.

**Device → Controller**

| `type` | Payload | Meaning |
|--------|---------|---------|
| `register` | see above | Handshake, sent once at connect |
| `button` | `clickType`, `down`, `heldMs`, `muted`, `button.type` | Button press/release; `heldMs` only if `button_hold` |
| `mute_state` | `muted` | Mute toggled (mute is device-sovereign — see `device/CLAUDE.md`) |
| `volume_state` | `level` | Volume changed; controller persists it as `startupVolume` |
| `oww_shadow_cross` | `score`, `ageMs` | Shadow-mode wake crossing (report only) |
| `oww_wake` | `score`, `threshold`, `ageMs`, `capturedMono`; `model` (the `owwModel` or `owwModel2` value that fired) from firmware announcing `wake_word_2`; `level`, `peak` when the crossing frame is still buffered; under private listening also `session`, `floor`, `barge` | On-device trigger fired (`owwOnDevice=on`). With `session` it opened a private-listening session whose audio follows as `0x07` ([listening.md](listening.md)); without, it lands in `Device.pending_wake` and the continuous stream carries the audio. `level`/`peak` are the wake word's loudness in dBFS with `micGainDb` removed, over the 2.0s ending at the crossing frame (definition: `controller/em_wakelevel.py`); logged, not acted on |
| `listen_state` | `state` (`local`/`stream`/`degraded`/`waiting`), `reason?`, `wakeClips?` | What the device is doing with its wake stream, and whether each wake also sends the audio before it. Sent on every change and after every `ack` |
| `listen_end` | `session`, `reason` | The device closed a session itself (`ack_timeout`, `max_open`, `muted`, `link`, `stopped`) |
| `ambient_light` | `lux` | Light reading, sent on a real change (only if `ambient_light`); the ~30s `stats` report carries it as `ambientLux` |
| `stats` | hardware and link telemetry (`internal/client/stats.go`, `DeviceStats`) | Every ~30s, plus once on connect. Every field is optional and absence means **not measured**, never zero. `tcpUpRetrans` is the device's own TCP retransmits across its planes since the last report, `tcpUpSegs` the segments sent where the kernel counts them (FireOS 5's 3.18 does not); `ble` carries the scanner's counters, including `yields`/`yieldedMs` for time the scan stood aside for the link |
| `ble_adverts` | `adverts[]` | Batch from the passive BLE scanner. **Legacy path** — send these on `/data` as `0x06` whenever the controller announced `ble_adverts_data`, and use this message only when it did not (#404) |
| `wifi_scan_result` | `networks[]` of `{ssid, ssid_hex, signal}`, or `error` | Answer to `wifi_scan` |
| `wifi_result` | `ok`, `ssid`, `error?` | Outcome of a `wifi_change`, re-sent until `wifi_commit` |
| `pair_request` | — | The owner held the action button on a connected device (only if `pairing`). The controller shows **Approve pairing**; approval issues a rotated token and the CA over the shell plane, then bounces the link |
| `sendspin_status` | `status` (`sendspin.Status`), or null when the player stopped | The Sendspin player's state as it changes: `state` (`listening`, `connected`, `playing`, `busy` while Home Assistant holds the music plane, `error`), `server`, `paired`, `pairedWith`, `group`, `synced`, `syncErrUs`, `bufferedMs`, player counters. No secrets. The `stats` report carries the same object as `sendspin` |
| `sendspin_token` | `token`, `clientId`, or `error` | Answer to `sendspin_token_request`. The token (`SP:0…`) carries the device's Sendspin pairing key: the controller hands it to the one waiting request and never logs or stores it |
| `playback_started` | — | A voice stream's first period has reached the device's ALSA write (only if `playback_start`). The instant playback actually begins, which the controller uses to raise the meter ring instead of estimating it from the prime window; one per playback, in the order the streams were started |
| `relay_key` | `key` | This Echo's relay public key (base64, 32 bytes), in answer to an enabling `relay_config`. The controller takes it only at home, over TLS, from a connection that presented the Echo's token |
| `playback_stats` | `periods`, `underruns`, `stats`, `barge?` | One completed speaker stream (a response or announcement), sent once it has drained. `stats` is the delivery margin (`minDepth`, `primeWaitMs`, `recvSpanMs`, `maxGapMs`, `bytesRecv`, from `speaker.StreamStats`); `periods`/`underruns` are also sent flat for controllers that predate `stats`. `barge` is the on-device scorer's `{peak, bar, frames}` over the stream when it scored one |
| `log` | `level`, `message` | A device log line for the dashboard and support bundles. The controller persists and pushes it |
| `pong` | `id`, `mono` when answering a `ping` that carried an `id` | Keepalive reply. `id` echoes the ping's; `mono` is the device's monotonic clock in ms (any fixed origin), which the controller maps onto its own to date `capturedMono`. Unsolicited keepalive pongs carry neither |

**Controller → Device**

| `type` | Payload | Meaning |
|--------|---------|---------|
| `ack` | `device_id`, `features[]`, `time_ms` | Registration accepted. `time_ms` is the controller's wall clock in ms; the device steps its clock to it only when it is 30s or more out (`clock.StepThreshold`). `features` is the CONTROLLER's capability list — the mirror of the device's own, and read the same way: a feature that is absent is one the controller cannot do. Absent entirely on controllers before 2.23.0. Current: `ble_adverts_data`, `listen_session`, `output_chain`, `ble_connect`, `opus_turns`, `wake_clip` |
| `refused` | — | Not admitted: link auth refused this device's credentials (a wrong token, or a token it has stopped presenting). Sent before the close; firmware with `pairing` shows the refused ring, which tells the owner to hold the action button to pair. A device also treats a TLS certificate its CA did not sign as refused. Older firmware ignores it |
| `pending` | `pairing?` | Not admitted: the device is unapproved, or with `pairing:true` its pairing request is recorded and waiting for an admin. Keep redialling within the window; an approval admits the next dial |
| `leds` | `leds[]`, `listening?` | One LED frame; `listening:true` marks the listening ring so the direction overlay keys off it |
| `led_anim` | `{pattern, colors, periodMs, ttlSec}` | Local animation spec; sent only if `led_anim` |
| `mic_start` | `lock_mic?`, `no_speech_timeout_s?` | With `lock_mic` false or absent, start the always-on wake stream and ignore `no_speech_timeout_s`. With `lock_mic:true`, start a bounded, VAD-gated turn. `no_speech_timeout_s` sets how long to wait for speech (1–15 whole seconds) before ending the turn with `0x05`. The controller sends it only to devices that report the `no_speech_timeout_s` capability. Devices without it keep the 5-second default, which also applies if the field is missing or invalid |
| `mic_stop` | — | Stop the mic stream. Under private listening it ends a bounded turn but **not** a session (only `listen_close` does, by id) and **not** local listening, which is what hears a barge-in |
| `listen_ack` | `session` | A private-listening wake was taken; stops the device's 3s ack clock |
| `listen_close` | `session`, `reason` | End that session. Ignored if it is not the open one |
| `beam_lock` / `beam_unlock` | — | Lock beamformer to the chosen perimeter mic for a turn / return to omni |
| `volume_set` | `level` | Set absolute volume |
| `duck` | `on` | Duck music under a voice turn (turn start/end) |
| `config` | `ConfigMessage` fields | Push configuration (see below) |
| `wifi_scan` | — | Scan for networks; answered with `wifi_scan_result` |
| `wifi_change` / `wifi_commit` | `ssid`, `ssid_hex?`, `psk` / — | Switch WiFi with auto-rollback; commit finalises |
| `shell_open` / `shell_close` | `pty?` | Ask the device to dial `/shell` (`pty:true` = interactive) / close it |
| `relay_config` | `enabled`, `host?`, `home?` | Store or remove the relay settings (only if `relay`). Sent on every connection at home and when the switch changes; ignored by the Echo on a link that is not TLS |
| `identify` | — | Take the whole ring for 30s so a person can find this Echo; sent only if `identify_ring`. No payload and no duration: the device owns the 30s, and a second `identify` while one runs extends it. Overrides mute, the volume arc, the link pulse and every turn animation, which keep their state underneath and get the ring back afterwards |
| `play_cue` | `cue` | Play a cue the device generates itself. Only `"wake"` today, sent when `wakeSound` is on and a wake outside a private-listening session has won arbitration; unknown names are ignored |
| `music_flush` / `speaker_flush` | — | Flush the music / voice buffer (barge-in uses `speaker_flush`) |
| `sendspin_token_request` | — | Ask for the Sendspin pairing token, for the dashboard to show on an admin's request; answered with `sendspin_token` |
| `ping` | `id?` | RTT probe. With an `id` the device answers `pong` with the same `id` and its `mono` clock; without one, a bare `pong` |

**An SSID is 0–32 arbitrary bytes**, so a name alone cannot always address
one. `ssid` is for display (invalid UTF-8 shown as U+FFFD); `ssid_hex` is the
exact bytes, reported in each scan result and sent back in `wifi_change` when
the network came from a scan. A `wifi_change` without it means the UTF-8 of
`ssid`. `psk` is empty for an open network, 8–63 printable ASCII characters,
or a raw 64-hex PSK. Firmware that predates `ssid_hex` ignores it.

## `/data` — binary frames

First byte is the frame type; the rest is the payload. **The type codes are
namespaced by direction** — `0x04`/`0x05` mean different things depending on who
sent them, and this is deliberate (the frame-type constants at the top of
`device/internal/client/data.go`). A
board implementer must not read a single global table.

**Controller → Device (playback)**

| Code | Name | Meaning |
|------|------|---------|
| `0x02` | speaker | Voice-response PCM chunk; played immediately |
| `0x03` | speaker EOS | End of voice stream |
| `0x04` | music | Music PCM chunk on its own plane — **only if `audio_mix`** |
| `0x05` | music EOS | End of music stream — **only if `audio_mix`** |
| `0x09` | voice opus | One Opus packet (RFC 6716) of a voice response, 48 kHz mono, in place of `0x02`; the stream still ends with `0x03` and its decoder state ends with it — **only if `voice_opus`** |
| `0x0A` | music opus | One Opus packet of music, 48 kHz mono, in place of `0x04`; the stream still ends with `0x05` — **only if `music_opus`** |
| `0x08` | ble gatt | One JSON request of the Bluetooth connection bridge — **only if the device announced `ble_connect`** |

**Device → Controller (capture)**

| Code | Name | Meaning |
|------|------|---------|
| `0x01` | mic | `[0x01][seq u16 BE][PCM]`: mic PCM chunk (mono `S16_LE`, 16 kHz) |
| `0x04` | VAD-end | Bounded turn: speech was detected, then ended |
| `0x05` | no-speech-timeout | Bounded turn: no speech ever detected before the timeout |
| `0x06` | ble adverts | Batch of scanned BLE advertisements — **only if the controller announced `ble_adverts_data`** |
| `0x07` | session audio | `[0x07][session u32 BE][seq u16 BE][PCM]` — private-listening audio, **only if the controller announced `listen_session`** |
| `0x08` | ble gatt | One JSON result or event of the Bluetooth connection bridge — **only if the controller announced `ble_connect`** |
| `0x09` | turn audio, Opus | `[0x09][session u32 BE][seq u16 BE][speech u8][packet]` — one 80 ms frame of turn audio as one Opus packet (RFC 6716, 16 kHz mono), **only if the controller announced `opus_turns`** |
| `0x0B` | wake clip | `[0x0B][session u32 BE][seq u16 BE][flags][PCM]` — the audio up to a wake (at most 2 s, 16 kHz mono), sent after its session closes; `flags` bit 0 marks the last frame. **Only if the controller announced `wake_clip`** and `wakeClipUpload` is on |

`0x09` stands for the raw frame it replaces, with that frame's sequence number:
a non-zero session is a `0x07` frame, session 0 a `0x01` frame of a bounded
turn. Both ends reset their codec when the session changes and at sequence 0,
so a sender starts each mic stream and each session with a fresh encoder. The
bounded-turn sentinels stay on `0x01`. `speech` is the Echo's own probability
that the frame holds speech, 0-255 for 0-1, measured before encoding: the
controller's speech gate uses it as is, because quiet whispers do not score as
speech once decoded. A sender with no speech model sends raw frames. The always-on wake stream is never
encoded, because the controller scores it. A sender may drop back to raw frames
at any time; a controller without libopus does not announce the feature.

`0x04`/`0x05` are safe to reuse because playback frames only ever flow to the
device and capture frames only ever flow from it. The two capture sentinels are
distinct on purpose: "wake word then silence" (quietly give up) must be
distinguishable from "spoke, and the backend had nothing to say."

Mic stream shapes (`device/CLAUDE.md`, Device audio pipeline):

- **Always-on wake stream** (`mic_start` without `lock_mic`) is ungated and
  AGC-free — every period is sent continuously so the wake scorer sees an
  uninterrupted stream.
- **Bounded turn stream** (`lock_mic:true`) is VAD-gated with a preroll ring,
  ends with a `0x04` sentinel when the gate closes after speech, and ends with
  `0x05` if no speech arrived within the timeout.
- **Private listening** (`owwOnDevice=on`, device announces `oww_local_only`,
  controller announces `listen_session`): the always-on stream still runs, but
  on the device only — it feeds the local scorer and sends nothing. A wake
  opens a session and its audio goes up as `0x07` until the controller closes
  it at end of speech or a device-side limit does. The full contract is
  [listening.md](listening.md); a new board that scores locally should
  implement it rather than stream.

### `0x06` — BLE advertisements

Payload is UTF-8 JSON, `{"adverts": [ ... ]}`, each entry as described under
`ble_adverts` above. It carries no sequence header: a batch is self-contained
and a lost one is not worth retransmitting.

**Send these only when the controller announced `ble_adverts_data` in its
`ack`.** A controller that did not will ignore the frame — unknown frame types
are ignored in both directions — and every advertisement disappears with no
error anywhere. Fall back to the `ble_adverts` control message instead.

Two sender-side rules, neither of which the controller can enforce for you:

- **Do not send while a BOUNDED TURN is streaming** (`mic_start` with
  `lock_mic:true`). The data plane is one TCP stream, so a frame already
  written cannot be preempted; the only way a turn's audio is not queued
  behind telemetry is not to write the telemetry. A turn lasts seconds and
  Home Assistant tolerates 195s of staleness per device, so nothing
  downstream notices.

  **Do not extend that to the always-on wake stream.** It is always on for
  any device whose wake word is scored controller-side, so holding adverts
  back whenever the mic is streaming drops every batch forever and the proxy
  dies with no error at either end.
- **Drop a batch you cannot send, rather than falling back to the control
  plane.** Falling back puts bulk telemetry onto the liveness channel exactly
  when the link is already in trouble, which is what this frame exists to
  avoid.

### `0x08` — Bluetooth connections (GATT)

The one frame code used in both directions. The payload is one UTF-8 JSON
object. The device is a GATT **client**: it connects out to peripherals for
Home Assistant, and holds at most three links (`limit` below says how many).

**Negotiated both ways.** The device sends nothing unless the controller's
`ack` carried `ble_connect`; the controller sends nothing unless the device
announced it. Connections also need `bleProxyEnabled` and
`bleProxyConnections` on — the links live inside the scan session.

Controller → device. Every request carries a `req` number the result echoes.
Addresses are `aa:bb:cc:dd:ee:ff`; `addr_type` is 0 public, 1 random.

| `t` | Fields | Result adds |
|-----|--------|-------------|
| `connect` | `addr`, `addr_type` | `mtu` |
| `disconnect` | `addr` | — (already gone is `ok`) |
| `services` | `addr` | `services[]`: `uuid`, `start`, `end`, `chars[]`: `uuid`, `handle` (declaration), `value_handle`, `props`, `descs[]`: `uuid`, `handle` |
| `read` | `addr`, `handle` | `value` (base64; a long value is followed to its end) |
| `write` | `addr`, `handle`, `value` (base64), `response` | — |
| `slots` | — | answered by a `slots` event carrying the `req` |

Device → controller.

| `t` | Fields | Meaning |
|-----|--------|---------|
| `result` | `req`, `ok`, and on failure `error`, `att?`, `detail?` | The answer to one request |
| `notify` | `addr`, `handle`, `value` (base64), `ind` | A notification, or an indication (`ind:true`, already confirmed to the peer) |
| `disconnected` | `addr`, `reason` | A link ended, whoever ended it. `reason` is the HCI code (`0x08` supervision timeout, `0x13` the peer, `0x16` us) |
| `slots` | `free`, `limit`, `addrs[]` | Sent whenever it changes. `free` is 0 while connections are switched off |

`error` is one of: `disabled` (the setting is off), `no_slots`, `timeout` (the
peer did not answer a connect within 20s), `already_connected`,
`not_connected`, `disconnected` (the link dropped mid-request), `att` (the
peer refused; `att` carries its ATT error code, e.g. 5 for insufficient
authentication), `att_timeout` (no answer in 30s, after which the link is
dropped, as the ATT specification requires), `too_long` (a write over
MTU−3 bytes), `not_running` (the scan session is down), `busy`, `bad_request`,
`failed` (`detail` says what, for a log).

Rules a device must keep:

- **Requests for one peer run in the order they arrived.** Home Assistant
  writes a command and then reads its result. Different peers must not wait
  for each other: a connect can take 20s.
- **UUIDs are the full 128-bit form**, lowercase with hyphens, whatever
  length the peer used.
- **Uuids, handles and values are the peer's own and are passed on as given.**
  The device does not subscribe on the controller's behalf: enabling a
  notification is a `write` of the CCCD descriptor like any other, and every
  notification that arrives is forwarded.
- **There is no pairing.** A peer's Security Request is answered with Pairing
  Not Supported, and attributes that need it fail with `att` 5.
- **Drop every link when the control connection goes.** A result has nowhere
  to go, and a peripheral's connection slot is better freed than held.
- **Do not hold these frames back for a turn**, unlike `0x06`. A result is
  owed to a request.
- A link is made at a 30ms connection interval and moved to 500ms after 5s
  without a request, because the interval decides how much of the scan
  survives beside it (24% of adverts at 30ms, about 56% at 500ms, measured on
  biscuit). A board with separate radios need not do this.

## Config push — `ConfigMessage`

The controller sends `config` on connect and on any per-device config change.
Fields are camelCase (`device/internal/config/config.go`). **Partial update:
non-zero/non-nil fields are applied; zero/nil fields are ignored**, so pointer
types (`*bool`, `*int`) exist where `false`/`0` must be distinguishable from
"unset." Changes take effect immediately — no restart.

The canonical key list, with each key's default, type and whether the Echo
applies it, is [config-keys.md](config-keys.md), generated from the code. The
stored keys:

```
vadThreshold, vadSpeechMs, vadSilenceMs,
owwThreshold, owwModel, owwSpeexNs, owwOnDevice,
wakeClipCapture, wakeClipKeep, wakeClipMinScore,
adcDigitalGain, adcMicpga, micGainDb, wakeMic,
startupVolume,
beamAngle, beamformingEnabled,
aecEnabled, aecDelayMs, aecTailMs, aecRefSource, agcEnabled, nsAsr,
bargeInEnabled, bargeInThreshold,
bleProxyEnabled, bleProxyConnections,
sendspinEnabled, sendspinUnpaired,
eqBands, eqLoudness, limiterEnabled, limiterThreshold, limiterRelease,
bassGuardEnabled, bassGuardDb,
ledScene, ledListenColor, ledThinkColor,
meterAttack, meterDecay, meterFloor, meterGamma, meterRef, meterCurve,
wakeArbitrationMs, followUpTimeoutS, duckDb, responseLevel, remoteVolumeArc,
buttonSingleTapEvent, buttonMultiTapMs,
saveUtterances, streamReply,
wakeSound, wakeSoundLevel, volumeButtonSound,
consolePassword, consoleTimeoutMin, sshEnabled, sshAuthorizedKeys
```

The message also carries fields that are not stored config: `owwMinFrames`,
`hasBeamforming`, `sendspinName` and `listeningAnim`. The device acts on
the ring keys (`led*`, `meter*`) only through `listeningAnim`.

`wakeWordEnabled` is sent on its own, not with the stored config: it is
Home Assistant's per-Echo picker state, pushed on connect and on change to
firmware announcing `wake_word_off`. A pointer, because false is the value
that matters.

`owwModel2` is a pointer for the same reason: `""` takes an Echo back to one
wake word. `owwThreshold2` is its bar, resolved by the controller as
`owwThreshold` is (`em_wake_bar`); a device given none uses `owwThreshold`.

Not every field is acted on by the device. `owwSpeexNs`, `nsAsr`,
`saveUtterances`, `streamReply`, `wakeArbitrationMs`, `followUpTimeoutS`, the `wakeClip*` keys
and the `button*` timing keys are **controller-side**: the device receives
and ignores them. The output-chain keys (`eq*`, `limiter*`, `bassGuard*`) are
applied by the device when both sides announce `output_chain`, and by the
controller before the audio reaches the wire otherwise. `owwOnDevice` is both
controller-consumed (scoping) and device-acted. `controllerEndpoints` is
fleet-only; the device reads it from the `controller.json` file the
controller's payload sync writes, not from this message.
`sendspinName` is not a stored setting: it is the device's label, added to
the push at registration and sent alone on a rename, because Music Assistant
lists the player by it. A new board only needs to implement the keys
relevant to hardware it actually has; unknown keys are ignored, which is the
correct degrade.

## Link auth & TLS

- All three planes carry an `X-EM-Token` header, read from the device's
  credential file on **every dial** (`device/internal/client/tlscreds.go`), so
  a pushed credential takes effect on the next reconnect without a restart.
  A device holding a CA **never** sends its token on a plain dial.
- A device with a CA on disk dials **only** `wss://`, at the `tls_port` from
  mDNS TXT or its endpoint file; with no `tls_port` it does not dial at all.
  The one exception is a pairing window (`pairing`, below): wss first, then
  plain without the token, both registering with `"pairing": true`. A device
  with no CA dials plain. The server identity is the fixed DNS SAN
  `echomuse-controller`, never an IP.
- Certs are backdated/long-lived **and** the device clamps its verification
  clock to the firmware build time, because an Echo boots with a bogus clock
  pre-NTP and a device that cannot connect cannot fix its clock. A new board
  inherits this — do not "normalise" either half.
- Enforcement is `em_linkauth.decide` (`controller/em_linkauth.py`): a wrong
  token always rejects; a stored token with none presented is allowed only
  until the device has presented it once (the credential push itself rides
  the plain plane), and refused after that; a token for a device with nothing
  on record is ignored, not rejected. `REQUIRE_DEVICE_TLS=1` makes TLS+token
  mandatory. **A device binary must send its token on all three planes**, or
  it is refused on the ones that lack it once the controller has seen it.
- `/data` and `/shell` are admitted only from the address, and with the
  scheme, of the device's live `/control` connection
  (`em_linkauth.follows_control`), so a real device must dial all three from
  one address.

## What the device binary owns

For any board, the device binary is the local hardware agent for a voice
satellite. Its responsibilities:

- **Voice assistant capture** — mic streaming (wake stream + bounded turns),
  the on-device capture pipeline (beamform/gain/AEC/AGC/VAD as the hardware
  supports), and optionally on-device wake scoring/triggering.
- **Playback** — speaker output, and music on its own plane mixed under voice
  (ducking) if `audio_mix` is announced.
- **Buttons** — press/hold/mute events, resolved by device **name**, not by
  index (`event2` is a button on one board and a touchscreen on another).
- **Announcements** — playing controller-pushed audio outside a turn.
- **Status output** — LEDs on the Dot; on a screenless-or-borrowed-screen board,
  whatever minimal status surface that board defines (or none).

Everything a backend can reasonably drive — intents, TTS, HA entities — stays
in the controller / Home Assistant via the ESPHome Voice Assistant API. The
device does not reimplement it, and does not depend on Amazon HALs or libraries
to do its own job (see the direction note in the repo-root `CLAUDE.md`).

## Board profile — `crown` (Echo Show 8, 1st gen)

The `crown` bindings are built behind a Go build tag mirroring `server`
(ADR-0001). The hardware inventory — ALSA cards/devices, formats, input-device
paths, autostart — lives in `docs/echo-show-8-hardware-map.md` on the branch of
[PR #358](https://github.com/wilbowes/EchoMuse/pull/358), which has not merged; this section records
only what the *interface* commits to for MVP.

**Capabilities for MVP** (subset of the Dot's):

| Capability | crown MVP | Note |
|------------|-----------|------|
| `speaker` | yes | `card0,device0` → RT5616 (issue #5). Streams clean, but `Ext_Speaker_Amp_Switch` is inverted (`On`=silent, `Off`=audible) — same trap as checkers, confirmed by ear 2026-08-26. Must be driven `Off` in the binding's init; the boot default is `On` |
| `mic` | **proven** | `card0,device22`, 6ch/16kHz/`S24_3LE`, confirmed by capture on real hardware 2026-08-26 — real signal, not digital zeros. HW_REFINE matches checkers' driver constants exactly. Open: quiet-room/across-room SNR, not raw capture — see below |
| `buttons` | yes | Resolved by name (`gpio-keys` vol, action button, camera shutter) |
| `leds` / `led_anim` | **no** | No LED ring; a "voice turn" status overlay on the display is deferred past MVP and even then stays out of the user's way |
| `audio_mix` | later | Not required for the MVP voice loop |
| `ambient_light` | tbd | Only if a readable sensor is found |
| `oww_shadow` / `oww_trigger` | no (MVP) | MVP uses **controller-side** wake word |

**Audio ownership** (ADR-0002): `crown` seizes the mic and speaker exclusively
while EchoMuse runs, exactly like the Dot. The mic is **held continuously** —
MVP wake word is controller-side, so the device streams mic PCM the whole time
or it goes deaf to the next wake word. The **speaker** is grabbed for a turn
(the reply plus any media the turn asked for) and released to idle — the Alexa
model. The screen belongs entirely to the user's own software throughout.

**The mic was the MVP blocker; it isn't any more.** The mics sit on external
TLV320AIC3101 dies (TDM, `card0,device22`, 6ch/16 kHz/`S24_3LE`) — the same
format the Dot already captures (`device/internal/bindings/mic/pcm_microphone.go`,
9ch/16000 Hz/`tinyalsa.PCM_FORMAT_S24_3LE`), just fewer channels, same
`Channels * 3` stride, same `DeviceConfig`-driven path downstream. Proven on
real hardware 2026-08-26 with `device/tools/capture_mics`: opens clean, real
signal on all 4 mic channels, no digital zeros. `device/tools/hw_refine_probe`
confirms the driver's own range matches checkers' constants exactly. Full
history (why "digital zeros" was the original wrong read, the gain-fix
investigation, the actual capture data) is in the same file on
[PR #358](https://github.com/wilbowes/EchoMuse/pull/358)'s branch.

**Still open: quiet-room/across-room SNR**, not raw capture — today's test was
a loud-room sanity check with music playing, not a wake-reliability
measurement. Speaker (#5) and mic (#6) are both proven now; SNR is the
remaining go/no-go for the MVP milestone (boot → connect → HA → wake → Assist
→ spoken reply).

Applies to every crown binding, not just mic: resolve input devices and i2c
addresses **by name**, never by number — `eventN` numbering isn't stable
across boards (it's the volume button on `biscuit`, the touchscreen on
`checkers`), and a wrong-number open fails silently rather than erroring. See
also issue #36 (Echo Show 5 / `checkers`) — same shape of bring-up problem,
worth reading before writing crown-specific bindings.

## Invariants (what the tests pin)

`controller/tests/test_capabilities.py` is the guard rail for this contract:

- The device announces the expected baseline capabilities.
- Every capability string the controller checks is one the device can send, and
  vice versa (bidirectional typo guard).
- `oww_shadow` and `oww_trigger` stay separate.
- Pending capabilities reported before the ESPHome server exists are not lost.
- A capability change bounces the HA connection so the entity list refreshes.
- A disabled UI control does not silently write when its capability is absent.
- Private listening is negotiated both ways: `oww_local_only` from the device,
  `listen_session` on the ack, with the same strings on both sides.

The session rules themselves — the device-side deadlines, the ring, which
session a frame may reach — are pinned by `device/internal/listen` and
`controller/tests/test_listen.py`.

A board or protocol change that breaks one of these must update the test with
the reason, not route around it.
