# Guide screenshots

The images in `docs/images/quickstart/`, `docs/images/device-card/` and
`docs/images/readme/` are generated, never edited by hand. One command boots the controller from this
tree, plays the guide's story with a fake Echo, drives the dashboard in
headless Chromium, draws numbered callouts on the page and writes the PNGs
(2x, light theme). Each guide has a shot list and the writer's brief it was
made from:

| guide | shot list | brief | images |
|---|---|---|---|
| `docs/quickstart.md` (the default) | `shots.yaml` | `quickstart-shots.md` | `docs/images/quickstart/` |
| `docs/device-card.md` | `device-card.yaml` | `device-card-shots.md` | `docs/images/device-card/` |
| `README.md` | `readme.yaml` | (the yaml's header) | `docs/images/readme/` |

```bash
/root/.venvs/em312/bin/python docs/screens/capture.py           # the Quick Start, ~2.5 min
... capture.py --shots docs/screens/device-card.yaml             # the device card guide, ~1.5 min
... capture.py --only wizard-flash,device-status                 # some shots
... capture.py --theme dark --out /tmp/quickstart-dark            # a dark copy
... capture.py --keep                                             # keep the work dir
... capture.py --shots docs/screens/readme.yaml                  # the README's, ~1.5 min, then:
python3 docs/screens/compose_readme.py                           # hero.png from those three
```

Needs Python with the controller's requirements plus `pyyaml` and
`aioesphomeapi`, Docker, and esbuild 0.20.2 (or `npx`). The first run
downloads the vendored JS (the URLs `controller/Dockerfile` pins) and the
Playwright driver into `~/.cache/em-screens/`; the browser is the
digest-pinned Playwright image CI uses. Nothing listens beyond 127.0.0.1.

## What the Quick Start's screens show

- **Home Assistant.** The dashboard is opened as the add-on's panel,
  `https://homeassistant.local/api/hassio_ingress/<session>/`, with the
  controller told the ingress path as Supervisor tells it. The browser's
  requests to that origin are answered by the controller on 127.0.0.1 and the
  events WebSocket is piped through; nothing leaves the machine. Supervisor's
  sign-in is not reproduced: the session is the admin's, labelled as an HA
  sign-in, which is all the page can tell. `--host standalone` opens the
  controller's own port instead.
- **The controller** reports `controller-ea/config.yaml`'s version without its
  `-ea.N` (main's next release, v2.28.0 today) through `EM_CONTROLLER_VERSION`;
  `--controller-version` overrides. The page is told its address is
  192.0.2.10 on 8767 / 8770 (`/api/system/status` is rewritten on the way in),
  and ESPHome ports start at 16001, the add-on's default, when those ports
  are free here.
- **Echo firmware** is what main's controller pairs with: the top entry of
  `controller-ea/CHANGELOG.md` ("Pair with firmware v2.20.0-ea.3") without
  `-ea.N`, so v2.20.0 today; `--firmware-version` overrides. The Echo runs it
  and the Latest Release tile shows it (the page is told it in place of
  GitHub's answer, whose newest GA is older), so header, tile and Echo agree.
- **One Echo**, a Dot 2nd gen with serial `G090DEMO0000X0AB`, set up by the
  wizard, approved as **Kitchen**, connected over TLS with the CA and token the
  wizard installed, reporting that it listens on the Echo, with a stand-in for
  Home Assistant's ESPHome integration attached. WiFi networks: HomeNet,
  HomeNet-IoT, Neighbour-6E (WPA3). Addresses are RFC 5737, BSSIDs locally
  administered.

A shot list's top-level `out:` (where its PNGs go, from the repo root; the
Quick Start's when absent) and `demo:` (the state its `fleet` phase is
brought to) say which guide it is for; `--out` overrides `out:`.

## The device card demo (`demo: device-card`)

`demo_fleet.py`, after Kitchen is approved and connected, and before the
fleet phase. Kitchen is at 192.0.2.21 on firmware v2.19.0 (the newest GA
`v*` tag before the paired firmware), emOS on the 64-bit 3.18.19 kernel
(reported as `armv8l`, as a real Dot's is to the 32-bit server), with Bedroom
(`G090DEMO0000X0CD`, 192.0.2.22) and Lounge (`G090DEMO0000X0EF`,
192.0.2.23) beside it, all over TLS with Home Assistant attached, announcing current firmware's
capabilities (control.go's list for a Dot 2, `identify_ring` among them). By real
code paths: approvals, TLS credentials, Kitchen's boot health and stats,
Playback scoped to Device (the device config API), six voice turns, with HA taking 0.3–0.55 s to transcribe and
0.4–0.85 s to answer so every bar has all three stages (two
underruns, a reply cut off by a barge and the barge-in itself, a button
press, a false wake that ends on the no-speech timeout, a plain answer), the
Echo's log lines, a console whose prompt the fake Echo sends, and the
On-device wake word panel reading Installed: the controller is given
placeholder asset files (`EM_OWW_RUNTIME_DIR` and a stand-in `openwakeword`
package it only locates) and each Echo's shell lists the same files. Kitchen
listens on the Echo (the default), so Near-misses reads "—". Database writes
only where no code path gets there: one timeline for Kitchen (first seen 40
minutes before its first turn, booted a minute before that, the turns spread
over the afternoon, each log line moved with its turn), Kitchen's rollback slot (only a real OTA sets it) and the emOS
version on each Echo (read over the device shell on hardware). The
controller's own update checks are off for this demo, so its 30 s GitHub
poll cannot replace the seeded release (whose newest GA is older than the
paired firmware); the page is told checks are on.

A shot list's `demo_options:` changes this demo (`demo_fleet.OPTIONS`; the
README's set uses the last two): `bluetooth: true` switches Kitchen's
Bluetooth proxy on through the device config API (its 06 Bluetooth section,
as Push config sends it), attaches Home Assistant's Bluetooth client to the
proxy port, subscribed to raw adverts, and has Kitchen scan: advert batches
on the data plane (frame 0x06) and scanner stats on each stats report, so the
Status tab's Bluetooth proxy panel reads Scanning / Streaming to HA with 0
HCI errors. `turns: day` replaces the six turns with seven at fixed clock
times (07:12 to 19:05 UTC, the browser's zone, the newest the latest such time
20 minutes or more ago): all answered but one reply a barge-in cut off, no
underruns. `kitchen_firmware: paired` puts Kitchen on the paired firmware,
so no update waits.

`compose_readme.py` (Pillow, as `shrink.py`) lays the README's three PNGs out
whole as `hero.png`: the dashboard (shot 660 px wide, Echoes two by two) in
the left column, the Status and Activity cards stacked in the right, columns
equal in width, on the dashboard's page colour with its border and corner
radius. Run it before `shrink.py`.

Not real: the link quality strip has only the minutes the run lasts (one or
two green, the rest grey), and the controller's shell probes are refused at
once by the fake Echo.

The set is shot at the Quick Start's 1280 px. The card is at most 900 px wide
at any viewport, so its header cuts "Update available" to "Update…" on an
Echo that reports a kernel; a wider viewport does not change that.

## Phases

Every shot names the phase it is taken in. They run in this order, and the
state moves on between them:

| phase | state |
|---|---|
| `setup` | first-run page, before any account exists |
| `signed-out` | the login page |
| `empty` | signed in, no Echo yet |
| `wizard-failure` | the wizard against a fake Echo whose `lk_a` reads back empty, so Escrow Boot Image fails |
| `wizard` | the wizard against a working fake Echo, start to finish |
| `pending` | that Echo registered and waiting for approval |
| `fleet` (default) | approved as Kitchen, connected over TLS, Home Assistant attached; with `demo: device-card`, the state above |

## Adding a shot

```yaml
  - id: device-logs              # file name: device-logs.png (+ .json)
    title: Kitchen's Logs tab
    phase: fleet
    steps:                       # from a freshly loaded dashboard, in order
      - device: Kitchen          # open this Echo
      - tab: Logs
    crop: dialog                 # optional: just the open dialog
    callouts:                    # numbered 1, 2, … in this order
      - text: Download           # visible text on the page
        label: Save the log
      - button: Refresh          # or a button by its name
        label: Fetch it again
```

**Steps:** `device: <label>`, `settings: <tab>`, `tab: <label>`,
`click: <button or text>`, `fill: {field: <label or placeholder>, value: …}`,
`scroll_to: <text>` (centred) or `scroll_to: {text: …, gap: 24}` (that far
below the top of its panel), `wait_for: <text>`, `hover: <text>` (the
pointer stays, for hover-only detail), `pause: <ms>`, `close`, and
`wizard: …` (below).

**Callout targets** (exactly one): `text`, `button`, `field` (an input, by its
label or placeholder), `tab`, or `selector` (CSS or `xpath=`, for an
engineer). Options: `exact: true` (whole text, case-sensitive), `nth: 0` (pick
one of several), `n: 3` (draw this number rather than its position, when a
frame can hold only some of the guide's numbers), `box: false`, `side: right`,
`beside: true` (the label only level with its number, never above or below).

**Shot options:** `viewport: {width, height}`, `crop: dialog` (or a target),
`labels: false` (numbers only), `insecure: true` (open over plain http, where
the browser has no WebUSB), and `protect:` — texts nothing may be drawn over.

## The overlay's rules, and how a shot fails

Nothing is drawn over text. Each number goes on or beside its target, in the
first spot that covers no visible text and no other callout, inside the crop.
Each label touches its own number (right, left, then above or below it), in
the first such spot that covers no text and no other callout and is nearer
its own target (or its own number) than any other target, so it cannot be read as naming a
neighbour. A label with no such spot is left off, with a note in the run's output and `"label_drawn": false` in the shot's
`.json`; its number stays.

Warning text is stricter: text in the `--warn`/`--error` colours, inside an
element whose class names a warning or error, inside a panel bordered in those
colours (the first-boot "What you do" panel), or listed under `protect:` (the
flash step's "Writes the built image to …"). If a number can only go over
warning text, the shot fails.

A shot also fails, naming itself and the target, when a step cannot be done,
or a callout's target is missing, on screen more than once, or not in view
(callouts never scroll the page; a `scroll_to` step does):

```
FAIL settings-controller-address: callout 2 ("Section 05"): text "Advanced", exact true is not in view (scrolled away, cut off by the crop, or behind something) — add or change a scroll_to step
```

Re-run with `--keep`; the work dir's `debug/` holds a screenshot of each failed
shot as the browser saw it.

## The provisioning wizard and the fake Echo

`wizard: <step>` opens the wizard and works through it as a person would,
until the step is current and waiting for its button (`wizard: flash_emos`),
or `{step: …, when: done}` (finished), `when: running` (in progress — Build
emOS starts by itself, so its button is never on screen in a normal run), or
`when: error` (failed, diagnostics captured), or `when: finishing`: a step
that runs by itself and moves on in the same frame it prints its last line
(Escrow Boot Image), held at that instant so its own heading and last line are
on screen together. The hold is a conditional breakpoint, over the DevTools
protocol, on runStep's "step done" line; it never pauses, and it hands the
next wizard step the three lines runStep would have run (mark done, move on,
stop running). If that line changes in dashboard.jsx, the shot fails naming
`HOLD_POINT` in `shoot.mjs`. Steps are named by their id in
`_EMOS_STEPS` or their label. Wizard shots in a phase share one wizard, so
they must be in step order; `--only` on a late step still works.

There is no Echo. `fake_echo/` stands in for one, test-side only; nothing in
the dashboard changes.

- **In the page** (`page_fake.js`, `adb_module.mjs`): the three esm.sh modules
  of `@yume-chan/adb` 2.1.0 the wizard loads are answered by a stand-in with
  the five names the wizard uses (requestDevice, authenticate, banner,
  `subprocess.noneProtocol.spawn`, the credential store); `navigator.usb` is a
  stub for the pre-flight and the disconnect listener; `navigator.serial` is
  the emOS console. The wizard's own ADB client, every step, check and
  verdict are the real code. A new esm.sh import or a version bump fails the
  run. On a page that is not a secure context none of this is installed, as a
  real browser has neither API there.
- **What answers** (`device.py`): every ADB command and console line runs in a
  real busybox shell chrooted into a fake TWRP or emOS filesystem, in a
  container with no network. The TWRP one is an Echo Dot 2nd gen unlocked
  with amonet 2: TWRP 3.7.0_9-0, amonet 2's LK in `lk_a`, FireOS 6 in both
  system slots, a stock 32-bit boot image in both boot slots. Partitions are
  files, so the escrow read, the flash and the read-back really happen. Shims
  stand in for `getprop`, `mount`, `umount`, `twrp`, `reboot`, `bcbtool`
  (TWRP) and `uname`, `stty`, `ip`, `wpa_cli` (emOS). `FAULTS` breaks it on
  purpose for failure panels. When the fake joins WiFi, the Echo registers
  with the controller as pending. `fake-echo.log` in the work dir lists every
  command and its answer.
- **Answered by the page instead of the controller:**
  `/api/provision/latest_binary` (a fake ARM ELF that passes the wizard's
  check) and `/api/provision/emos_image` (a fake emOS image, held 5 s so the
  build can be seen running). The real ones fetch from GitHub.
- **Not covered:** the FireOS flow; a device found in Android first (the fake
  starts in TWRP, so step 2 runs by itself); the wipe-data toggle; radar,
  donut and amonet 1 layouts; the restore path; real USB timing. Transfer
  speeds in the transcript vary run to run, so wizard PNGs differ by a few
  pixels between runs.

## Before committing

Shrink the PNGs: `python3 docs/screens/shrink.py` (Quick Start) or `python3 docs/screens/shrink.py docs/images/device-card` (or `docs/images/readme`, after `compose_readme.py`) (needs Pillow). A 256-colour palette cuts the set to about a third, and every re-render is a new copy in git history.
