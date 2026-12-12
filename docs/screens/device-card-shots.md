# Device card shot list

Screens for `docs/device-card.md` (reference) and `docs/fixing-problems.md` (how-to). Every shot except `device-config-sensitivity` is placed on device-card.md; fixing-problems.md links to those sections for the rest. Each renders to
`docs/images/device-card/<id>.png`. Callout numbers match the numbers in the
guide's text. Targets are visible label text unless marked *(element)*.

**Case:** tab names, panel titles, LCD labels and log levels are uppercased
by CSS (`.em-tab`, `.em-label`, `.em-lcd__label`). The DOM text is the
source case given here (`status`, `Device`, `Turns (last 50)`, `warn`);
match on that, or use `exact: false`.

Fixture defaults for every shot: as `quickstart-shots.md` (controller at
`192.0.2.10`, ports 8767 / 8770, ESPHome from 16001, admin signed in through
Home Assistant, light theme), plus:

- **Three approved Echoes**: `Kitchen` (Dot 2, serial `G090DEMO0000X0AB`,
  192.0.2.21, ESPHome 16001), `Bedroom` (`G090DEMO0000X0CD`, 192.0.2.22,
  16002), `Lounge` (`G090DEMO0000X0EF`, 192.0.2.23, 16003). All online,
  emOS 64-bit, TLS with token (**wss (TLS)**), Home Assistant connected,
  listen state `local` unless a shot says otherwise.
- Kitchen's stats populated (so nothing reads **waiting for device
  stats…**): CPU ~27% with `coresOnline 2 / coresTotal 4`, RAM and storage
  under 65%, RSSI −55 dBm on 5 GHz (`wifiFreqMhz` ≥ 4900), link quality
  `good` with a 30-minute strip mostly 0% and two or three grey (null)
  minutes, RTT ~40 ms, CPU temp 33.5 °C (max 35.0), `health.emmc` `0–10% used · normal`
  (level ok), `health.bootReason` a clean reason (level ok).
- Timeline: Kitchen first seen and approved ~40 min before its first turn; turns spread over ~5 hours; Status **Last boot** `reboot · 5h ago`. **Identify** enabled (firmware reports `identify_ring`).
- Kitchen's Config: **01 Playback** scoped to Device (`config_sections:
  ["playback"]`), every other section Fleet.

| id | Page → section | How to reach it | Callouts |
|---|---|---|---|
| `dashboard-devices` | device-card.md → Open the card | Dashboard, three Echoes under **Devices · 3**, nothing pending | 1 = the Kitchen tile *(element: the Card whose label is `Kitchen`)*: "Open it"; 2 = ⚙ Settings button *(element)*: "Settings" |
| `device-card-open` | device-card.md → The top of the card | Kitchen opened, **Status** tab; crop to the modal header (`.em-modal-head`) | 1 = the ring drawing *(element: the 72px LedRing svg in the header)*: "State colour"; 2 = `Kitchen` (the header label): "Rename"; 3 = the line `192.0.2.21 · G090DEMO0000X0AB · …`: "Address, serial, versions"; 4 = `IDLE` *(element: the header LCD; DOM text `Idle`)*: "What it's doing"; 5 = **Identify** button: "Find it"; 6 = 🗑 *(element: button titled "Delete device")*: "Delete"; 7 = × *(element: button titled "Close")*: "Close"; 8 = the tab bar *(element: `.em-tabs`)*: "Six tabs" |
| `device-status` | device-card.md → Status | Kitchen → **Status** | 1 = **Voice assistant** row (value `HA connected · port 16001`): "HA"; 2 = **Status** row (value `Online`): "Reachable"; 3 = `wss (TLS)` (the Link row's value; the word "Link" is on screen twice): "Encrypted"; 4 = the **Config** row (value `Local override (1 of 7)`): "Own settings"; 5 = the `Resources` panel heading: "Resources"; 6 = the Link tile *(text `dBm`, or `Link` nth 1)*: "Signal and loss"; 7 = `Latency`: "Round trip"; 8 = `Temp`: "Temperature"; 9 = `Link quality · last 30 min`: "Per minute" |
| `device-activity` | device-card.md → Activity (referred to from fixing-problems.md → It woke when nobody spoke) | Kitchen in the default **On this Echo** mode (listen state `local`), so **Near-misses** reads `—`. Six turns, newest first, each with listen / transcribe / respond timings so every answered row shows all three colours: `ok` 1.9s (wakeword-dev 0.81, `underruns: 2`), `no_speech` 5.0s (wakeword-dev 0.52, threshold 0.50: the false wake; listening only), `ok` 1.6s (button), `ok` 1.5s (the barge-in turn), `barged` 2.0s (0.83), `ok` 1.6s (0.74). Tiles: Turns 6, Success 67%, Median reply 1.6s, Near-misses `—`, Underruns 2. Clock times vary per run; the guide does not quote them. A real barge writes two rows (the cut-off turn and the turn it starts). Hover the `no speech` row so its detail line shows | 1 = `State` LCD label: "Now"; 2 = `Turns (last 50)`: "History"; 3 = `Success`: "Answered"; 4 = `Median reply`: "Reply time"; 5 = `Near-misses`: "Close calls"; 6 = `Underruns`: "Skips"; 7 = the newest turn row *(element)*: "One turn"; 8 = `no speech` (outcome text, DOM `no speech`): "How it ended" |
| `device-config-wifi` | device-card.md → Config → Network (WiFi) | Kitchen → **Config**, as it opens (no scroll) | 1 = `Current connection` panel heading: "This Echo's WiFi"; 2 = `Visible networks` heading: "Scan"; 3 = `Change network` heading: "Switch network" |
| `device-config-scope` | device-card.md → Config → Scope | Kitchen → **Config**, scrolled so the summary box and the **01 Playback** header are both in frame (`scroll_to: {text: Local override, gap: 24}`) | 1 = `Local override (1 of 7)` (summary box): "Own settings"; 2 = **Device** in Playback's Scope switch *(button `Device`, nth 0)*: "Scope" |
| `device-config-push` | device-card.md → Config → Scope | As above, then change **Response level** to **Medium (+6 dB)** so the form is dirty, and `scroll_to: Push config` | 3 = **Push config** button (draw as `n: 3`): "Apply it" |
| `device-config-sensitivity` | fixing-problems.md → It didn't hear me (step 6; reused in It woke when nobody spoke) | Kitchen → **Config**, scrolled to **02 Wake word** (on Fleet, so dimmed; threshold 0.500) | 1 = the wake word tiles *(element)*: "Wake word"; 2 = the **Sensitivity** slider *(element)*: "Sensitivity" |
| `device-logs` | device-card.md → Logs | Kitchen → **Logs**, shot before the Console shot (so no `Shell session …` lines). Twelve lines from the same run as the Activity shot, so every turn has its log line and every wake or button line has its turn (including `button: tap, voice turn` at the button turn), newest first: top is a `warn` from the `device` (`audio: 2 underruns during playback (period 1024)`), then `info` device lines, and two `controller` lines at the bottom (`Connected from 192.0.2.21 version=v2.19.0`, then `Device seen for first time — pending approval (192.0.2.21)` last) | 1 = the time of the top row *(element: first row's time span)*: "Time, no date"; 2 = `warn` (top row's level, nth 0): "Level"; 3 = `controller` on the `Device seen for first time` row (the bottom one): "Source"; 4 = the top row's message *(element)*: "Message" |
| `device-console` | device-card.md → Console | Kitchen → **Console**, shell opened (fake Echo answers `shell_open` with a PTY and a `root@emos:/ #` prompt, as the dashboard console shows on emOS: HOSTNAME=emos for the server's children, init.c:1717-1750) | 1 = the terminal *(element: the xterm container)*: "Root shell"; 2 = the prompt line *(element: xterm row 2, `.xterm-rows > div:nth-child(2)`)*: "Prompt". The terminal is xterm.js; its rows are DOM only with the DOM renderer. |
| `device-updates` | device-card.md → Updates → Firmware | Kitchen running firmware **v2.19.0** with the release offered as **v2.20.0** (`--firmware-version` for the release; the Echo reports the older one), `firmware_previous` set (so **Rollback slot** and **Roll back to** show), release notes present; emOS panel current | 1 = `On device` LCD label (Firmware panel, nth 0): "On the Echo"; 2 = `Available` (nth 0): "Newest"; 3 = `Update v2.20.0 available`: "Update waiting"; 4 = **Update to v2.20.0** button: "Update it" |
| `device-updates-wakeword` | device-card.md → Updates → On-device wake word | Kitchen → **Updates**, scrolled to the **On-device wake word** panel (Echo reports `oww_shadow`; assets installed, 1084 MB free) | 1 = `On-device wake word` panel heading: "Wake word files"; 2 = `1084MB free`: "Room left" |

12 screens.
