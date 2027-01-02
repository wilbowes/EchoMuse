# controller/CLAUDE.md — history

The why behind `controller/CLAUDE.md`'s rules: incidents, measurements and the backstory of each decision, under the same headings as there. Read it when changing that area. Each section below is the full text as it stood before the instruction file was trimmed on 2026-10-28.

The Python asyncio controller, its Home Assistant add-on, and the dashboard.
Project-wide direction, the device/controller compatibility rules, the wire
protocol and the release scheme are in the repo-root `CLAUDE.md`; the device
firmware is in `device/CLAUDE.md`.

## Running the controller

**Bare metal (Python 3.12):**
```bash
cd controller
cp .env.example .env   # fill in SERVER_IP
pip install -r requirements.txt
python em_controller.py
```

**Docker:**
```bash
cd controller
docker-compose up --build
```

Dashboard available at `http://<SERVER_IP>:8768`. WebSocket devices connect to port 8767.

Key env vars in `.env` (see `.env.example` for the full list):
- `SERVER_IP` — LAN IP advertised via mDNS (devices connect here)
- `OWW_MODEL` / `OWW_THRESHOLD` — OpenWakeWord model name and detection threshold
- `DEVICE_APPROVAL` — `strict` (admin must approve new devices) or `auto`
- `DEBUG` — `1` raises the controller to DEBUG. Read **once at import**, so
  a change needs a restart, and parsed as `== "1"` rather than a bare
  truthiness test: every non-empty string is truthy in Python including the
  `"0"` that `em_start.py` writes for a false add-on option, which would put
  every add-on install at DEBUG with the toggle showing off. It is also an
  add-on option (`debug`), because it went unreachable there until
  2026-08-16 while being the first thing support asks for — the #163 class
  of gap. `tests/test_deploy.py` walks all four things an option needs (a
  default, a schema type, a translation, an `OPTION_ENV_VARS` line) in both
  directions; the missing env mapping is the quiet one, since Supervisor
  accepts, displays and stores the setting and `em_start` warns to a log
  nobody reads.
- **2026-11-12: `DEVICE_APPROVAL` / the add-on's "Device approval policy" has
  no effect.** Found by the scenario harness. The first migration seeds
  `system_config.device_approval = 'strict'`, and `handle_control` reads
  `db.get_config("device_approval", DEVICE_APPROVAL)`, so the env value is
  only a default for a key that always exists. `auto` set in the add-on is
  stored and shown by Supervisor and silently ignored; only the dashboard's
  PATCH `/api/system/config` changes it. Fails safe (strict).
  **2026-12-25: removed** (Wil), with "Wake word model" and "Wake word
  sensitivity", which were dead the same way (`get_global_device_config`
  underlays the defaults, so `OWW_MODEL`/`OWW_THRESHOLD` were never reached).
  The dashboard sets all three. `em_start.RETIRED_OPTIONS` keeps a saved copy
  from being logged as drift.

### Home Assistant add-on

The controller also ships as a Home Assistant Supervisor add-on
(`controller/config.yaml` + `repository.yaml` at the repo root, from #122).
Supervisor clones the **default branch**, so add-on files only take effect
once they are on `main` — a branch cannot be installed.

**The add-on and the standalone container are both first-class, and neither
may gain or lose capability relative to the other.** A setting reachable in
one and not the other is a divergence that silently invalidates
documentation and support answers depending on how someone installed. Every
`.env` variable therefore needs a matching add-on option (`options` +
`schema` + `translations/en.yaml`, plus `em_start.py`'s `OPTION_ENV_VARS`)
or a stated reason it is fixed. Two are deliberately fixed: `DB_PATH`
(pinned to `/data/…` so it cannot point somewhere that does not survive a
restart) and `API_PORT` (must equal `ingress_port`), listed with their
reasons in `test_deploy.FIXED_IN_THE_ADDON`. `test_every_env_var_reaches_the_addon_or_states_why_not`
checks both directions: every variable `.env.example` defines is an option
or listed there, and every option maps to a variable the controller reads.
`SERVER_PORT` and `SERVER_TLS_PORT` became options on 2026-10-19 (#720,
@forming; #163). The TLS one is `int(1,65535)` and cannot be 0: with the
wss listener off, `_issue_credentials` returns early, so a re-pair issues
nothing and an Echo holding a CA, which never dials plain, is stranded.

**`config.yaml`'s `version:` pins the image Supervisor pulls**, so it names
an artifact that must exist AND must contain the add-on code. Shipping it
pinned to `2.18.0` — an image built before the add-on existed — started a
controller with no ingress support at all, which presented as two unrelated
faults: the dashboard answering the LAN with 200 instead of 403, and the
panel throwing `JSON.parse ... column 4` because the old bundle's absolute
`/api` paths reached Home Assistant, which answers `404: Not Found` as plain
text. `controller-release.yml` now refuses to build when the tag and the pin
disagree; there is nothing else that catches it, since it fails no test and
fails no release.

**Ingress.** `em_start.py` bridges `/data/options.json` into the env vars
`em_controller.py` already reads and execs into it, so the controller stays
unaware of Home Assistant. `em_api` injects a `<base href>` from the
`X-Ingress-Path` header and `dashboard.jsx` routes every fetch through
`ingressPath()`; absolute paths bypass the base and hit HA instead.
`_ingress_only_middleware` rejects anything whose `request.remote` is not
Supervisor's gateway `172.30.32.2` — **verified on hardware 2026-08-13**,
including under `host_network: true`, where the container shares the host
netns and the assumption looked shaky. That gate is the add-on's only
network protection, since host networking exposes 8768 on the LAN.
`/api/system/status` reports `ha_ingress` for presentation only: the
dashboard does provisioning, OTA, the shell and turn history, none of which
HA offers, so **nothing is gated on it**.

**Auth under ingress: Home Assistant has already done it.** Supervisor
forwards the authenticated user as `X-Remote-User-Id` (plus optional name
headers) and **strips any client-supplied copies** before proxying, so on a
genuine ingress request those values are proof of an HA session. `POST
/api/auth/ingress` mints an EchoMuse session from them and the landing page
tries it before rendering any form, which also removes the bootstrap-token
step under the add-on — the first HA user through the door becomes admin,
exactly as the token holder does on the container.

The decision is `em_ingressauth.decide`, pure and tested, for the reason
`em_linkauth.decide` is: **two conditions, never one.** The header only means
something when `INGRESS_ONLY` **and** the peer is Supervisor's gateway. On the
standalone container that same header is attacker-supplied, so honouring it
there is an unauthenticated admin session on a dashboard that proxies a root
shell. `tests/test_deploy.py` pins that the call site passes the live
`INGRESS_ONLY` and `request.remote` rather than literals, and that nothing
else in the tree reads those headers.

Users are keyed on the **HA user id, never the name** (schema v18,
`users.ha_user_id`) — names are editable in HA, and keying on one would hand a
renamed user a fresh account, or hand somebody else's account to whoever took
the old name. These rows carry a password sentinel that no bcrypt check can
match, so they can never be used on the password form.

**Roles are NOT mirrored from Home Assistant.** The first user through the
door is admin; everyone after is read-only until promoted via
`PATCH /api/users/{id}` (admin, and it refuses to demote the last admin —
on the standalone container local accounts are the only auth, so there would
be no way back in). Nothing overwrites a role on a later login, which is what
makes a promotion stick.

Mirroring was built and then removed on 2026-08-14, deliberately. Supervisor
forwards **no admin flag** — only the user id and names — and HA core's
ingress view sets `requires_auth=False` and leans on the session token, so
`panel_admin` hides the sidebar entry rather than gating the URL: **reaching
this dashboard is not evidence of being an HA admin.** Asking HA therefore
needs a permission, and both routes are too expensive for one boolean.
`homeassistant_api` grants the entire HA API; `auth_api` looks narrow but its
`/auth` set includes **`POST /auth/reset`, which sets any Home Assistant
user's password with no verification**. On a single-operator system that is a
steep price for automation the `PATCH` endpoint already covers. Revisit under
#171 if real multi-user demand appears.

**Recordings and transcripts are admin-only** — `_get_turn_audio` is
`require_admin` and `_redact_turns_for` strips `stt_text` from `/turns` for
non-admin sessions. This is recognisable speech from inside someone's home,
and once every household HA user can reach the dashboard, "read-only" stopped
meaning "trusted with the recordings". Enforced **server-side**: `/turns` is a
plain GET with a session token, so a dashboard-only rule protects nothing from
anyone who opens the network tab. `tests/test_deploy.py` pins both.

There is no **Sign out** control on a session obtained through ingress: HA owns
it, so signing out would re-authenticate immediately and read as a broken
button. Keyed on how the session was obtained (`em_auth_via`), not on whether
the page is under ingress — those differ when Supervisor forwards no user and
the person falls back to the password form, and they can sign out.

Note HA display names contain spaces, unlike every local username, and they
now reach the user table — `em_support`'s account redaction already covers
them because it reads that table rather than matching a pattern, and a test
pins it.

**Release channels.** Home Assistant has no channel concept — one add-on is
one version — so a channel is a **second add-on with its own slug**, opted
into by installing it (the shape ESPHome uses). `controller/` is GA;
`controller-ea/` is Early Access and is **generated** by
`controller/tools/sync_channels.py`, never edited: everything but the add-on's
identity and its own `version:` is copied verbatim, and
`tests/test_channels.py` fails on drift (verified by reintroducing it). Two
hand-maintained config files describing one program is #160's failure
multiplied by every option, schema entry and permission.

One publish path, channel taken from the tag: `controller-v2.20.0` →
`:2.20.0` + `:latest`; `controller-ea-v2.20.0-ea.1` → `:2.20.0-ea.1` only.
**EA never moves `:latest`** — that is what `docker-compose.deploy.yml` pulls,
so an EA build touching it would push a prerelease to every standalone
container on the next `docker compose pull`. The prefixes are distinct rather
than one scheme with a suffix because `em_releases.fetch_controller` lists tags
by **prefix match** on `controller-v`, which excludes `controller-ea-v*` from
the dashboard's update notice for free.

**Channels share no storage.** Each slug gets its own `/data`, so switching is
a migration: a new database *and a newly generated CA*, and devices holding the
old CA then dial `wss`, fail verification and cannot connect (they take `wss`
from the mDNS `tls_port` record, so `require_device_tls: false` does not help).
Copy the old `/data` — at minimum all four files in `tls/` — before starting
the other channel. Isolation is deliberate: `MIGRATIONS` is append-only and
forward-only, so a shared database would let EA upgrade the schema out from
under GA, permanently.

**Because they share no storage, they must not share satellite PORT ranges
either.** Each channel has its own port counter, so both would allocate from
16001 and hand the same numbers to different devices — and Home Assistant keys
an ESPHome config entry on host and port, so after a switch its stored entries
reach whichever device now holds that number. Measured 2026-08-19: every
satellite entity unavailable for a day, the wake word still firing and the ring
still lighting, every turn dying in milliseconds because no HA pipeline was
behind it. It reads as a wake-word regression, and it is not one.
`EM_ESPHOME_PORT_BASE` (add-on option `esphome_port_base`) separates them — GA
16001, EA 16101, BLE proxies derived at +`BLE_PORT_OFFSET` so 17001/17101
follow with no second setting. It is applied as a **floor at allocation time,
never a seed**: the counter only moves forwards, so a base can never land on a
port a device already holds, a fresh database starts at the base, and an
established one jumps at its next allocation leaving every fielded device
alone. `sync_channels.py` owns EA's value as channel identity, and
`test_channels.py` fails if the two ever collide or come within 100 ports.
This bounds the damage of a switch; it does **not** make channels
interchangeable — the CA and database still have to be copied.

**`version.parse` does not order prereleases** — `2.20.0-ea.1` parses equal to
`2.20.0`, so the dashboard's update notice cannot tell an EA build from the GA
release of the same version. Advisory-only and Supervisor drives real updates,
so it is a wrong banner rather than a wrong install. Fixing it needs care: git
describe output (`2.19.0-3-gabc`) must keep parsing **equal** to its tag, so
a real prerelease has to be distinguished from a describe suffix.

**Testing add-on changes before they land.** Supervisor clones the **default
branch**, so a branch cannot be installed. `controller/tools/make_dev_addon.sh`
packages the working tree as a **local** add-on (dropped `image:`, distinct
slug) that Supervisor builds from `/addons/<folder>` on the HA host. The build
compiles nothing — ffmpeg is apt, onnxruntime/speexdsp-ns/scipy/scikit-learn
are prebuilt wheels — so it costs minutes.

**Migrating an existing fleet is not just a config change.** The device
picks `wss` from the mDNS `tls_port` TXT record, NOT from
`REQUIRE_DEVICE_TLS` (`internal/client/control.go`) — so a device holding
an old CA meeting a controller with a freshly generated one dials wss,
fails verification and cannot connect, and `require_device_tls: false` does
not help. Copy the old `data/tls/` (all four files — the server cert must
match the CA) into the add-on's `/data/tls/`. The devices then verify,
arrive at a controller whose DB does not know them, and are allowed through
because `em_linkauth` **ignores** a token for a device with nothing on
record; they appear as pending and are approved onto fresh config.

- 2026-11-03: the EA and dev add-ons cannot run at once: both take the
  device ports 8767/8770 on the host network, so whichever starts second
  errors. Satellite ports differ by channel; the device link does not.
- 2026-11-16: OIDC sign-in (#868) merged as container-only, the one
  accepted exception to "neither may gain or lose capability" (Wil: "a valid
  deviation for a standalone container"). The add-on's dashboard is reachable
  only through ingress (`_ingress_only_middleware`), so HA's own login already
  plays the identity-provider role there, and OIDC was never run under
  ingress. Enforced by `OIDC_ISSUER` in `test_deploy.FIXED_IN_THE_ADDON`. If
  the add-on ever serves the dashboard outside ingress, this exception ends:
  wire the `OIDC_*` options through `em_start.OPTION_ENV_VARS` instead.

### Voice backend

The controller impersonates ESPHome voice satellites: one asyncio TCP listener per device on ports 16001+ (persisted in the device registry, never reused). Home Assistant's built-in ESPHome integration dials in and drives voice turns via Assist. Implemented in `em_esphome.py` on top of the protocol layer in `controller/esphome/` (`frame_protocol.py`, `satellite_server.py`, vendored aioesphomeapi protobufs in `esphome/vendor/`). Servers are created at startup for every approved device **and on demand** when a device approved after boot first connects (`_register_device_server` — idempotent on purpose: the startup loop and `device_connected()` race, first creation wins). HA naming: friendly name is `<label> Voice Assistant` (BT proxy: `<label> BT Proxy`); `project_name` carries `ESPHOME_DEVICE_MODEL` after the dot because HA displays that segment as the device Model, overriding DeviceInfo's `model` field. (A legacy `claracore` WebSocket backend was removed 2026-07-12 — ESPHome/HA is the only voice path.)

**The ESPHome `mac_address` is a stored IDENTITY, not a derivation and not a
network address.** Nothing routes to it and no packet carries it; HA keys its
device registry on it, and its config flow aborts the zeroconf step with
`mdns_missing_mac` when the TXT record lacks one — so a device advertised
without it never produces a discovery card, silently. The mDNS TXT value and
the `DeviceInfoResponse` value must agree, so the mac is resolved once and
**passed** to `_make_device_mdns_info` rather than derived twice.

It used to be computed from the serial on every call, and that was two bugs in
one. The derivation stripped non-hex characters from an alphanumeric serial, so
devices from one batch differing only in the trailing letters collapsed onto
one address and HA treated two Echoes as one, overwriting the first (#212,
found by @lennart24 in #217). And because identity was a *function*, fixing the
derivation would have moved EVERY device, orphaning every HA device row and the
automations referencing their entities.

`db.get_esphome_mac` assigns once and stores (schema v19), the same
assign-once discipline `get_esphome_port` already uses. The v19 fixup seeds
existing rows with their **current** address wherever it is unique, so nothing
that works today moves; within a colliding group the oldest keeps it and the
rest take the new derivation, since they are the ones being overwritten now.

The new derivation is a **fixed prefix** `02:EC` plus 4 bytes of md5, not a
masked hash. `0x02` is the locally-administered bit — the private-address
equivalent for MACs — and bit 0 is a *different* flag (unicast vs multicast)
that must stay clear; a raw hash sets it half the time and produces something
that is not a valid unicast address. A fixed prefix satisfies both by
construction, so there is no bit for a later change to forget, which is what
Docker (`02:42`) and QEMU (`52:54:00`) do. The cost is 32 bits of hash rather
than 48, affordable because uniqueness is only ever needed within ONE HA
registry — 1.15e-6 at 100 devices.

**Entity names must NOT repeat the device label.** HA sets
`_attr_has_entity_name = True` for every esphome entity and composes
`<device name> <entity name>` itself, and our device name is already
`<label> Voice Assistant` — so a label in the entity name renders twice
("Lounge Voice Assistant Lounge"). It did, on every device and every entity,
until 2026-08-16. The media player takes an **empty** name, which is HA's
convention for a device's primary entity (`self._attr_name =
static_info.name or None`) and renders as the device name alone.
`tests/test_deploy.py` pins that no `ListEntities` name references
`self.label`. Note fixing this changes only the displayed name: entity keys
are untouched, so registry rows and **entity_ids survive** and automations
keep working.

**`wake_word_phrase` is not optional.** The pipeline start must name which
wake word fired, and the string must be **identical** to the `wake_word` we
advertise — HA matches it against the STATE of its wake-word select entity
(`ww_state.state == wake_word_phrase`), whose options are those display
names. Both therefore come from `em_oww_models.display_name`, one function,
pinned by test. Send `""` for a button turn: aioesphomeapi maps empty back to
`None`, which is how the protocol says "no wake word", and claiming one would
be untrue. Sending nothing at all is what stalled HA's **voice satellite
setup dialog** for the life of the feature — it arms an interceptor for the
next wake word, and on `None` raises
`AssistSatelliteError("No wake word phrase provided")` and ends the run in
milliseconds. Every ordinary turn worked, so only the one flow that asks a
device to prove it heard a wake word ever noticed.

**A `RUN_END` with no preceding `RUN_START` is terminal; one after it is
not.** HA's interception path emits `RUN_END` and returns without ever
starting a pipeline, while a genuine run is `RUN_START` (measured 2ms before
`STT_START`) … `RUN_END` (last, after `TTS_END`). That is the discriminator —
structural, not a timing race — and it matters because HA *does* emit a
premature `RUN_END` mid-turn, which must stay non-terminal or genuine turns
get cut short. Without it the turn held the mic until our own timers expired
(20s streaming cap, 5s no-speech) while HA re-armed 18ms later. The outcome
is `pipeline_refused`, never `no_speech` — the audio was captured and
streamed into a closed run, and `no_speech` is persisted, so it would put
every HA-side refusal into the activity stats as a silent user.
Note this makes turns end in **milliseconds**, so the ring needs an explicit
`ack_anim` cue or it flashes and reads as a glitch; it previously stayed lit
only because the turn was hung.

- **2026-12-20, HA sends `RUN_END` with the TTS URL, before playback.** On
  HA 2026.12.2 (dev add-on, 15LE) every run ended at TTS start (`type=2` in
  the same millisecond as `TTS starting`), so a barge or a `start_conversation`
  during playback has no live run to race: a stale-`RUN_END` race needs a
  cancel and a new run within milliseconds while HA is still before TTS. Why
  #1393 (any `RUN_END` after `RUN_START` ends the turn) could not be benched
  and was held (Wil 2026-12-20).

**A `RUN_END` after `STT_END` and before `INTENT_END` is HA cancelling its own
run, and it ends the turn (#506, 2026-10-12).** `ask_question`, `announce` and
`start_conversation` all open with `_cancel_running_pipeline()` (read in HA
2026.9.4's `assist_satellite/entity.py`). When the turn's own intent is what
asked — a sentence-triggered automation calling `ask_question` on the Echo
that heard it — the run cancelled is that turn's, and the question arrives
2ms later. The premature `RUN_END` the guard above exists for arrives before
`STT_START`, so `_stt_ended` tells the two apart. Ignored, the turn held the
voice lock for the whole reply wait and the question's listening turn queued
behind it: measured on 15LE, wake turn `timeout` at 33.1s, listening turn
`no_speech`, no answer to the script; with the fix `superseded` at 3.3s,
listening 2ms after the question, `answered`. Two things the turn must do
with `_ha_ended_early`: record `superseded`, not `no_tts`; and NOT send its
closing `AnnounceFinished`, which HA would take as the reply to the question
it has just sent. No abort is sent, because HA has already ended the run and
a `start=False` then would land on the question's. #794 (@forming) found the
deadlock and proposed superseding from the announce side; the run-end
handling made that unnecessary.

**A run that reaches `INTENT_END` and ends with no `TTS_START` and no
`ERROR` is HA choosing to say nothing, and its outcome is `silent_reply`
(#688, #1005).** HA's pipeline skips TTS when the reply is empty
(`assist_pipeline`, "Skip TTS"), and that is what its built-in "never mind"
(`HassNevermind`, English sentences "never mind"/"nevermind" only) returns.
It was `no_tts` and ended on the error cue, so the advice for stopping a
reply worked and then reported a failure. It ends on `done_anim`, a solid hold
for 1s in the ring scene's own colour (Wil, 2026-10-21: the thinking ring then
dark read as cut off; a fixed green until 2026-10-24, which clashed with every
scene but standard). A `TTS_START` with no URL after it stays `no_tts`. With an LLM agent,
HA only tries its own sentences when "Prefer handling commands locally" is
on. **Over a reply it works since #1007 and #1014** (VVV, 2026-10-23): on
2026-10-21 the barge-in turn's transcript was `" one quince. Never mind."`,
the reply still playing through the 250ms arbitration hold before the flush,
so HA did not match the sentence and the LLM answered 11s later. Both barge
paths now flush BEFORE the claim (`tests/test_barge_flush_order.py`), and the
Echo cuts its own reply at the crossing. Two faults that order exposed:
the reply can end inside the hold, so the turn recorded `ok` before
`abort_ha_run` set `barged` (`note_barged` now marks it at the flush); and
the turn loop started the interrupting turn before the claim resolved, which
killed it in 199ms (`Device.barge_decided` / `_await_barge_decision`,
bounded by `BARGE_DECISION_TIMEOUT_S` 3s). A one-word command over a reply
still fails sometimes ("stop" 2 of 5, heard as "Go."/"Storpe."): whisper
flips on it with the reply tail under it.

**The protocol has NO run identifier, and HA does not serialise runs.**
`VoiceAssistantEventResponse` is an event type plus a name/value list and
nothing else, so a client structurally cannot attribute an event to a run: the
protocol assumes one pipeline run at a time per connection and **the satellite
is what enforces that**. HA does not — `handle_pipeline_start` clears the audio
queue and cancels `_tts_streaming_task`, then overwrites `_pipeline_task`
*without cancelling the old one*, so a second start orphans the first run and
leaves it emitting onto the same socket.

Barge-in is the only place two runs overlap, and it was broken for the life of
the feature: measured 2026-08-17, five barge-ins, five interrupting turns dead
in 4-17ms with zero audio, because the aborted run's `RUN_END` landed ~4ms
after the new turn started and the branch above read it as terminal. Two
halves, both required:

- **`VoiceAssistantRequest(start=False)` IS a server-side abort** —
  aioesphomeapi maps it to `handle_stop(True)` → HA's `_abort_pipeline()`,
  which queues the audio sentinel AND cancels `_pipeline_task`. `cancel_turn`
  used to claim the protocol had no such mechanism, citing an
  `ESPHOME_SPEC.md §7.4` that is not in this tree. It has one; we never sent
  it. (`VoiceAssistantAudio(end=True)` → `handle_stop(False)` is the *graceful*
  end, which is what VAD end already sends.)
- **HA acknowledges an abort with no wire message at all**, so the barrier is
  ordering, never a timeout: after an abort, discard every event until the next
  `RUN_START`, which is necessarily ours. `em_runbarrier` holds that state.
  Bounded to **one turn**, so the `_ha_never_started` path above — a genuine
  `RUN_END` with no `RUN_START`, which stalled the satellite setup dialog when
  it was missed — stays untouched. `RUN_START` releases the barrier and is itself **delivered**, not
  swallowed; eating it would leave `_run_started` False and re-arm the same bug
  for the turn's own terminal `RUN_END`.
- **A barge is not the only way to orphan a run, and the guard belongs at
  teardown.** Any turn that stops waiting while HA is still working leaves the
  run live: a `timeout` gives up after 30s, and `no_speech` never sends the
  `end=True` sentinel at all. Both used to walk away silently, and the stale
  `RUN_END` then landed on the NEXT turn, which had not seen its own
  `RUN_START` — `_ha_never_started` read it as terminal and killed that turn in
  ~3ms. Measured 2026-08-25: every `pipeline_refused` in a 15-hour sample
  followed a timeout, none followed a good turn, so one slow HA intent cost
  three turns and asking again was the guaranteed failure.
  `timeout` was fixed on its own path first (#329) and `no_speech` — the far
  more common one — sat one branch away, so the guard moved to the turn's
  `finally` (#333): `if self._run_started and not self._run_finished:
  end_ha_run()`. That is the invariant, and it covers returns nobody has
  written yet. `_run_finished` is set by both branches where HA genuinely ends
  a run, so an ordinary turn tears down with nothing to do.
  `end_ha_run` is split out of `abort_ha_run` because **teardown is not a
  barge** — letting it default `_turn_end_reason` to "barged" would invent a
  cause on every turn that merely stopped waiting — and it is **idempotent**,
  because a barge ends the run and then teardown runs anyway, and a second
  `start=False` there races the *interrupting* turn's pipeline, which is the
  failure the barrier exists to prevent.

**A low barge threshold needs TWO consecutive frames, and the reason it went
unnoticed is that responses used to be short.** The watcher scores 80ms frames
of the device's own microphone during playback, at a bar ~10x below the wake
threshold (speech over TTS is depressed ~25dB by the echo). It fired on ONE
frame. Measured 2026-08-20 on a conversational agent asked for a story:

| turn | frames scored | peak | outcome |
|---|---|---|---|
| short reply | 353 | 0.029 | fine, under the bar |
| story | 336 | 0.091 | **false barge at 8s** |
| story | 604 | 0.184 | **false barge at 24s** |

Long-form narration scores higher — continuous speech offers far more
phoneme sequences resembling a wake word — and gets hundreds more chances.
Note the shape of the old code: the careful two-consecutive-frame rule
guarded the **thinking** phase, where the threshold is the full wake bar and
nothing is playing, while the phase with the low bar scoring the assistant's
own voice had no debounce at all.

`em_barge.decide` now owns both phases, pure and tested — the suite cannot
import `em_controller`, which is why this shipped untested. `bargeInThreshold`
also moved 0.05 → 0.25, measured against real speech-over-TTS scores of
0.3–0.5. **The two are meant to move together**: the frame rule is what makes
a low bar survivable, and the threshold is what buys margin when it is not.
The old default's comment predicted this exact symptom ("a device cutting its
own response short") and asserted the fleet did not do it — the measurement
had simply never included a long answer.

**Moving the default did not move the fleet, and it took two weeks to notice.**
A support bundle on 2026-08-23 showed `bargeInThreshold: 0.05` still stored in
the fleet config, because a stored value beats a changed default — the rule
already written down under "check the fleet before changing defaults", met
again from the other direction. The consequence was live in the same bundle's
log: a barge fired on scores of **0.072/0.111**, which is noise rather than
speech, and cut the response off. Two consecutive frames is no protection when
the bar is where noise sits. When a default moves for a *safety* reason, read
the live DB and decide explicitly whether fielded devices are migrated —
shipping the new number to new installs only leaves the people who already
hit the bug still hitting it.

**The user-visible damage is bigger than the interruption**, because a false
barge starts a phantom turn that hears nothing and runs 20–46s, and
`oww_paused` covers the whole turn — so the device is deaf throughout. It
reads as "it stopped talking and then ignored me". Bounding that is #195.

**HA's endpointing can fail to engage AT ALL, and when it does the turn does
not end late — it ends at exactly 15s and reports that as success.** The C1
fix made HA's VAD authoritative over the device's RMS gate, on the correct
grounds that a model beats a fixed threshold. What it did not anticipate is
HA's VAD producing no verdict whatsoever.

`VoiceCommandSegmenter` needs 0.3s of audio scored above 0.2 before it will
set `in_command` and emit `STT_VAD_START`. A command that never clears that
bar has one remaining exit, `timeout_seconds = 15.0`, and the `STT_VAD_END`
it then emits is **byte-identical to a real endpoint** — the segmenter sets
`timed_out` and nothing in the whole of home-assistant/core reads it. Our own
streaming cap is 20s, above HA's 15s, so HA won that race every time and the
user sat through it with the ring lit.

Two things make the bar unreachable, both measured against HA's own segmenter
and its pinned `pymicro-vad==1.0.1`. microVAD returns a **`-1.0` sentinel for
its first 760ms** whatever the input — identical for digital silence, room
tone at either measured floor, continuous speech and a 1kHz tone — and HA
compares it straight against the threshold, so the warm-up counts as silence
while still spending the 15s budget. And a short command is over before that
warm-up ends: synthesised "Stop" yields 0.09s of detected speech against the
0.30s needed, and 0.00s once `VOICE_PREROLL_DISCARD` has taken 240ms off the
front. Filed upstream as home-assistant/core#181747; the symptom was reported
in #122177 in 2024 and closed by the stale bot without a diagnosis.

**It was in our own stats the whole time.** 3.2% of wake turns (27 of 845,
2026-07-14..08-13) sit in a single 250ms bin at 15.25s with 0-3 turns in every
neighbouring bin, each carrying exactly 15,120ms of audio, half of them
returning `no_tts`. Nobody had looked at the shape of `vad_end_ms`. Confirmed
live on 2026-09-09: "stop" via the wake word hit the cap both times it was
tried, while the same word as a **continuation** — which passes
`preroll_discard=0` — endpointed normally at 3.7s. Same word, same room, same
device; the 240ms is the margin.

`em_turnclock.ha_vad_stalled_verdict` is the answer, and the shape matters:
it keys on the **absence of `STT_VAD_START`**, not on a timer, exactly as the
`RUN_END`-with-no-`RUN_START` rule above does — the protocol's structure says
what a timeout cannot. While HA's VAD is engaged it never fires and HA keeps
end-of-turn, which is where it belongs. Both constants are conservative
because cutting somebody off mid-sentence is worse than the stall: 2.5s grace
(more than twice the earliest an `STT_VAD_START` can physically arrive) and
1.0s of silence, measured from the LAST speech frame so a mid-sentence pause
restarts it and a turn whose frames stop arriving still ends.

**The fix hides the fault rather than removing it, so `vad_start_ms` is the
thing to watch** (schema v22, on the `[TURN]` line as `vad_start=` and in the
support bundle). `-1` means HA's VAD never engaged on that turn; NULL means
the row predates the column, and the two must not be conflated. It is also
the number the 2.5s grace should be retuned from — it is currently set
against a single measured turn (1.077s) plus microVAD's structural floor.

**Announcements: HA has TWO paths and only one waits for a reply.**
`VoiceAssistantAnnounceRequest` blocks —
`assist_satellite.entity.async_internal_announce` holds `_is_announcing` and
the RESPONDING state for the duration and raises `SatelliteBusyError` on a
concurrent announce, and the esphome side awaits
`send_voice_assistant_announcement_await_response`. `play_media` with
`announce=true` is an ordinary media_player command and waits for nothing;
sending `AnnounceFinished` there answers a question nobody asked. Both resolve
their playback callback through **one** `_announce_play_cb`, because renaming
the old shared helper updated one call site and not the other and shipped an
`AttributeError` on every `play_media` announce (2.20.1-ea.1).

So `AnnounceFinished` is sent when playback **actually finishes**, from a
`finally` on every path, and `success` reports whether the audio reached the
speaker. Answering early returns the service call while audio is still playing,
drops the entity out of RESPONDING, and lets chained announcements overlap. Not
answering at all is worse: it parks HA for `_ANNOUNCEMENT_TIMEOUT_SEC`
(**5 minutes**) holding `_is_announcing`, after which every announcement fails.
The old code answered synchronously and justified it as stopping the setup
wizard timing out — it would not have: the wizard's connection test does not
wait on this message, it fires when the device fetches
`CONNECTION_TEST_URL_BASE`.

**Announce-then-listen is the SAME message with field 4 set** (#335, #396).
`assist_satellite.start_conversation` and `assist_satellite.ask_question` both
reach us as `VoiceAssistantAnnounceRequest` with `start_conversation=True`;
`preannounce_media_id` (field 3) is the attention chime, and both were carried
by the vendored protobuf and read by nothing. Four rules:

- **HA filters eligible targets on `VoiceAssistantFeature.START_CONVERSATION`**,
  so without that bit the device does not appear in the action's target picker
  at all — no error, an empty list. It is advertised **per device**, gated on
  the `mic` capability (`_voice_assistant_flags`), which is the only reason the
  rest of `VOICE_ASSISTANT_FLAGS` being a module constant is a gap rather than a
  bug. That gating works only because `set_device_capabilities` bounces the HA
  connection when the set changes: the flags ride `DeviceInfoResponse`, a
  one-shot at connect.
- **Listen AFTER `AnnounceFinished`, not before.** HA blocks on it for the whole
  announcement, and `async_internal_ask_question` arms its answer future only
  once `async_start_conversation` returns.
- **`ask_question` truncates HA's own pipeline at STT** — it sets
  `end_stage = STT`, keyed on that future — so the run ends after `STT_END` with
  **no `INTENT_END` and no TTS**, which the `RUN_END` guard above waits for.
  Without `_answer_only`, every question was answered correctly and then parked
  the device on the 30s TTS wait and recorded a timeout. The flag is derived
  from the trace's own trigger label so it cannot disagree with the stats, and
  the outcome is `answered`, not `no_tts`: the transcript IS the deliverable.
- **The wake-tail discard is for a stream the controller scored, never for a
  session** (#829, `em_listen.tail_discard`). `VOICE_PREROLL_DISCARD` drops
  240ms from the start of a wake turn to keep the end of the wake word out of
  the transcript. An Echo that detects its own wake word trims the session
  itself (`listen.WakeLead`, docs/listening.md), so on a session the 240ms
  was the command: "hey
  Verona tell me a joke" in one breath reached STT as "me a joke". Measured
  2026-10-09: four run-on recordings began mid-speech at 0-80ms; with the
  discard off, 14 commands (run-on, paused and barge-in) kept their first word
  and none gained a tail. A barge-in the Echo heard opens a session too and is
  treated the same. The timer-dismiss listener keeps its skip: there the tail
  must not count as speech.
- **The reply wait is `tts_wait_timeout` / `EM_TTS_WAIT_TIMEOUT`** (#811,
  default 30s, clamped to `em_turnclock.TTS_WAIT_MAX` 120s, parsed in
  `em_turnclock` so a typo cannot stop the import). It is a stop-gap. A Voice
  PE has NO timer on this wait (ESPHome `voice_assistant.cpp`, state
  AWAITING_RESPONSE, read 2026-10-09): it leaves only on HA's TTS start,
  run end or error, or the user stopping it. #830 is the aligned behaviour,
  with this option as the dead-man. Two things it must carry: HA sends
  nothing between `intent-start` and `intent-end` during a long tool-using
  think, so progress cannot be the heartbeat; and `em_scenes.SPIN_TTL` (135s)
  covers the wait PLUS the TTS fetch, so at a 120s wait the ring has 15s left.
- **A muted device runs the turn anyway, and that is deliberate.**
  `async_internal_ask_question` awaits its answer future with **no timeout**, so
  a satellite that refuses by staying silent hangs the caller's script for good.
  The mute is enforced where it always was — the device rejects every
  `mic_start` while muted and the ADC is muted in hardware — so nothing is
  captured, the streaming phase gives up at its cap, and HA ends the run with no
  answer. Refusing controller-side is the change that looks safer and is worse.

The turn is the button turn with a different label (`CONVERSATION_TRIGGER`,
`preroll_discard=0`, `is_wakeword=False`). It must **not** borrow "button" or a
"wakeword(…)" label — the dashboard groups wake statistics by it, and
`wake_word_phrase` is keyed on the prefix.

**`cancel_event` must be cleared by anything that starts playing, not just a
voice turn.** It is set by a cancel (a button press mid-turn, a mute) and was
cleared *only* at voice-turn start, so a cancelled turn silently killed every
subsequent **announcement** — `_run_post_turn_playback` checks the flag.
Measured on Test Device 01: a turn cancelled at 12:02:32 left seven
announcements over three minutes logging `Cancelled during playback` and
playing nothing. With two devices it reads as a routing fault, because the
other device is fine. An announcement is a new action and nothing that set that
flag earlier has a claim on it.

**`VoiceAssistantSetConfiguration` turns the wake word off and on (#286,
#552).** We advertise one model with `max_active_wake_words=1`, so HA's
picker is an on/off per Echo: "No wake word" is off, our model is on; WHICH
model stays a dashboard setting (#112). HA sends the union of its two
pickers, reads the config back straight after writing it (so state is set
before the handler returns), and never re-sends its restored choice, so the
controller stores it per device in `system_config` (`em_db.get_wake_word_enabled`)
rather than in device config, where a dashboard save would write a stale
copy back. The policy is `em_wakeword.py`; the mic mute button and the
picker never move each other.

**Off has to reach the Echo when it listens privately.** It detects its own
wake word and opens a session before the controller can close it, so firmware
announcing `wake_word_off` gets `wakeWordEnabled` (a pointer; false is the
value that matters) on connect and on every change, and stops at the crossing.
Older firmware reporting `listen_state=local` has off DECLINED
(`em_wakeword.decline_off`) and HA's re-read snaps the picker back: accepting
it would show "No wake word" while each wake still sent up to 3s of audio.
An Echo streaming to the controller is stopped with `mic_stop`. The
`listen_close(wake_off)` in `_private_wake_turn` stays as a backstop for the
moment between boot and the first push.

**Off is the same in both listening modes, and `em_wakeword` is where that is
held** (Wil, 2026-10-05, #778: "the two options must be functionally
identical"). #552 was run on hardware only with the wake word on the Echo.
Three things followed, all from running the other mode:

- `wake_allowed` is asked for wakes AND barges, and takes no argument for
  where the wake word is detected, so the modes cannot branch on it. The Echo
  applies the same rule itself at `onWakeCrossing`, before a session can open.
  The barge check on the controller is a safeguard only: with the wake word
  off every turn is started by HA or the button on a bounded turn stream that
  ends at end of speech, so the barge watcher has no audio to score.
- A follow-up takes a turn stream whenever there is no wake stream to reuse
  (`follow_up_needs_turn_stream`): a private Echo, or one scored here with the
  wake word off. Before, the controller-scored follow-up reused a stream that
  was down, through a `mic_start` that is skipped while off, and ended
  `no_speech`.
- **Nothing streams while off**, and `_stream_listen` enforces it
  (`stray_stream`): audio arriving unmuted with the wake word off gets a
  `mic_stop`, at most once per 2s. A private Echo restarts its own local
  stream after a turn that ended itself (`turnEndedItself`), harmless there;
  switched to "On the controller" it became a network stream nobody stopped,
  31s on 15LE, with the controller silently dropping the frames.

**A stored off is not revisited when firmware goes backwards (#776).** An Echo
stored as off that reconnects on firmware without `wake_word_off` still opens
a session per wake, closed by the `listen_close(wake_off)` backstop. Clearing
it needs HA's connection bounced too, since HA does not re-read the picker on
its own.

**Announcements show the playback meter (#780).** `_standalone_play` raises
the same `meter_anim` a reply gets, for the clip's known length, and clears it
after; not while a voice turn or a ringing timer owns the ring
(`em_scenes.announcement_ring`). Until then the opening message of a
`start_conversation` played with the ring dark.

- **2026-11-03, HA's "Set up voice assistant" failing with `required key not
  provided @ data['entity_id']`** after a satellite was deleted and re-added
  was a STALE BROWSER TAB: the dialog looks the satellite up in the page's
  `hass.entities`. HA's registry and `assist_satellite/get_configuration` were
  correct throughout; a refresh fixed it.

### HA entities beyond the voice satellite

Both are advertised **only when the device declares the capability** — an
entity whose events can never fire, or whose state is permanently missing, is
worse than no entity, because someone writes an automation against it and it
silently never runs. Entity keys are per-device and **append-only**: HA keys
its registry on them, so renumbering renames everyone's entities.

**The entity list is a ONE-SHOT at `ListEntities`, so a capability that
arrives late is lost for the life of the HA connection** — and HA does not
reconnect on its own. There are two ways to arrive late and they need
different fixes. Arriving before the server exists is `_pending_caps`, below.
Arriving after HA has already enumerated is `set_device_capabilities`
bouncing the HA connection so it redials and re-reads, the same remedy
`update_oww_model` uses for the wake word configuration. **Gate that bounce on
the set actually changing**, or HA is disconnected on every device reconnect.
It is not a theoretical path: `als.resolve()` deliberately does not cache a
negative result, so a device can register without `ambient_light` and acquire
it on a later scan. A device **registers before its ESPHome server exists**
(the listener only comes up once the device is present), so
`set_device_capabilities` used to find no server and silently do nothing;
`_pending_caps` holds them until there is a server to take them, and the
server seeds from it at creation. Being a race it resolved differently on
every controller restart, which is why an ambient-light sensor came and went
rather than never working, and why it survived so long (measured on Retreat:
registered 05:25:33, server created 05:25:34). Never assume ordering between
registration and server creation — `tests/test_capabilities.py` pins both
directions.

- **Action Button** (`ListEntitiesEventResponse` / `EventResponse`, `button_hold`)
  — a hold fires `long`. Hold time is measured **on the device** (`heldMs`,
  reported on release), never by timing the down/up messages controller-side:
  RTT excursions past 1600ms have been measured on this fleet, which would
  turn a 750ms gesture into noise. Absent `heldMs` reads as a tap, so old
  firmware keeps its existing behaviour. A hold always fires `long`; a tap
  fires `single` only under `buttonSingleTapEvent`, which makes the tap an HA
  event rather than a voice turn. `double`/`triple` need `buttonMultiTapMs`
  as well, since knowing a press was *single* means delaying it by the
  multi-tap window — a cost worth paying only once a tap is an event and not
  speech.
  **`buttonSingleTapEvent` is gated on `button_hold`** — the event entity is
  only advertised for a hold-capable device, so on older firmware the setting
  is refused rather than leaving the button inert.
  **Multi-tap repeats the mistake `heldMs` exists to avoid** (#115). The hold
  is timed on the device; the multi-tap window is timed at the CONTROLLER, on
  arrival, so the gap it measures is the real gap plus the RTT difference
  between the two taps. Measured on Test Device: 2566 probes, **26.4% over
  200ms**, min 1ms, max 9255ms — so a genuine 120ms double-tap routinely
  arrives >150ms apart and reads as two singles, and a slow-then-fast pair can
  merge taps that were never a burst. `buttonMultiTapMs: 350` is reliable
  here for double and triple and 150 is not, but that is a value that clears
  today's jitter, not one derived from anything. The fix is for the device to
  report the gap since the previous tap from its own monotonic clock; the
  expiry timer can stay controller-side, since it only answers "has the burst
  stopped", where being late costs nothing. **Do not rewrite the coalescer** —
  per-tap window restart, `enabled()` re-checked at expiry rather than at tap
  time, and count reset before emit are all correct.
  **Mute blocks the voice TURN, not the gesture.** A hold fires `long` while
  muted; only the tap-starts-a-turn path is refused (`em_button.decide`, with
  the mute state read off the press itself — the device sends `muted` on every
  button event). The device used to drop every dot press while muted, which
  was right while the button meant one thing and became wrong the day a hold
  started firing an HA event: a hold bound to something unrelated to speech
  stopped working whenever the mic was off, with nothing on the device
  connecting the two. It shipped that way in v2.10.0 and no test noticed,
  which is why the decision is now a pure function with one.
  **Moving that check controller-side does not weaken mute**: sovereignty is
  the device rejecting every `mic_start` while muted plus the hardware ADC
  mute, not the button filter. A controller with a stale mute view can at
  worst start a turn that captures silence and ends `no_speech` — keep that
  rejection in `cmd/server.go` where it is, it is what makes this safe.
  A tap under `buttonSingleTapEvent` fires while muted too, for the hold's
  reason: it is an event, not speech.
  **The evdev reader must filter to `EV_KEY`**: every press is followed by an
  `EV_SYN` whose code and value are both 0, and without the filter that SYN
  read as a release microseconds after the press. The button therefore acted
  on the SYN rather than the real release for its entire history — invisible
  until something needed to know how long it was held.
- **Ambient Light** (`ListEntitiesSensorResponse` / `SensorStateResponse`,
  `ambient_light`) — lux. A device with no sensor sends `missing_state`, not
  0, because 0 lux is a real reading.

## Schema migrations

`em_db.MIGRATIONS` is **append-only** — the stored `schema_version` is an
index into it, so appending to a deployed entry corrupts every database that
already ran it. (Doing exactly that once broke every stats write and
disconnect-looped the fleet.)

**One deployed entry rewrites itself every time a config default is added, and
it is fine — but not for a reason the rule above would tell you.** Migration
**v3 is an f-string interpolating `DEFAULT_DEVICE_CONFIG`**, so adding any key
to the defaults silently changes v3's text. It has been happening for a long
time: v3 on main already carries `bleProxyEnabled`, `ledScene` and `agcEnabled`,
all far newer than schema v3. It is harmless because the statement is
`INSERT OR IGNORE` and a database past v3 never runs it again, so the only
effect is that a FRESH database seeds its global config with today's defaults
rather than 2025's. Noticed 2026-09-05 while adding v21, by diffing the
migration list against main rather than by any test — `test_migrations_are_
append_only` pins the LENGTH, which is the mistake worth catching, and says
nothing about content. Do not "fix" v3 into a literal: that would freeze the
seed at whatever the defaults were the day it was frozen, and every new install
would then start with a config missing every key added since.

A controller applies everything it is missing in one startup, so **a user
several releases behind jumping straight to latest is the normal case**, not
an exotic one — verified end to end from v11 to v16 with data intact. Each
migration is its own transaction including its Python fixup, and a failure
refuses startup rather than running on a half-migrated schema; re-running
resumes from the last committed version.

Two guards sit in front of that, both tested by reintroducing the bug:
- **A backup is taken before migrating** (`<db>.pre-v<N>.bak`, via sqlite3's
  backup API so it is consistent and WAL-correct). Named for the version
  being left, so a retry overwrites rather than accumulating; skipped for a
  fresh database and for an ordinary restart. A backup that cannot be written
  **refuses to migrate** — disk-full is precisely when the schema should be
  left alone — with `EM_SKIP_DB_BACKUP=1` as the escape hatch.
- **A newer database refuses to start.** `MIGRATIONS[current:]` is empty when
  the DB is ahead, so an older controller used to start silently against a
  schema it did not know. It mostly works, since the newer schema is a
  superset — and "mostly" is the problem, because the failure then surfaces
  as odd behaviour elsewhere, exactly when someone has rolled an image back
  and is already troubleshooting.

**The image defaults `DB_PATH` to the mounted folder (#785).** The code's
default is the relative `echomuse.db`, which in the image is `/app`, outside
the `./data:/app/data` volume: with no `.env`, the database, the device-link
CA (`em_pki` derives its directory from DB_PATH's parent) and the recordings
were lost on every recreate. The Dockerfile now sets
`DB_PATH=/app/data/echomuse.db` and creates the directory. A warning banner
for the unset case was declined (#755): the fix removes the fault.

**mDNS is advertised on SERVER_IP's interface alone (#604).** zeroconf's
default opens a socket per host interface, and a send failing on one mDNS
never needed stalled the event loop. Both responders are built by
`em_hostip.bind_mdns`, which falls back to every interface, with a warning,
when SERVER_IP is not an address on the host (zeroconf raises OSError ENODEV
or ValueError at construction).

## Controller audio pipeline

1. **Wake word** — **two paths, chosen per Echo from its own `listen_state`** (docs/listening.md). `wake_word_listener` dispatches to `_private_listen` for an Echo listening privately (it detects its own wake word and sends a `0x07` session only after it) and to `_stream_listen` otherwise, and each returns when the Echo moves to the other. Rules for the private path:

    - **Turns run as tasks; the loop never awaits them**, so a wake during a turn is decided at once (`_private_barge`) rather than queued behind the turn it should interrupt. The stream path gets that from `_barge_watcher`, which a private Echo gives nothing to score.
    - **End of speech closes the session** (`on_thinking_esphome`), or ends the lock_mic stream of a button/follow-up turn with `mic_stop` — which on a private Echo returns it to local listening rather than stopping it. `_run_voice_locked`'s finally closes any session still open, on every exit path.
    - **Session audio is routed by `SessionRouter`, never by `oww_paused`.** It arrives on another socket from its `oww_wake`, before or after it; the router holds it, then `_run_voice_locked(session=)` delivers it AFTER the stale-frame drain. A flag-routed frame on the wrong side of a flip became the start of the next command.
    - **Follow-up questions use the bounded turn stream** (`mic_stop` + `mic_start_turn`), exactly as the button does — there is no controller-opened session.
    - **Controller-only measurements are absent, not zero**: `ctrl_wake_score` is not recorded (and no "controller MISS" is logged), `owwNearMisses` is null, `noise_floor` comes from the Echo's `floor` on each wake.

    On the stream path, openwakeword (ONNX) runs in a thread executor per device on `mic_queue`. **The scorer bounds its own lag by how long a frame WAITED, never by queue size** (#946, `em_listen.skip_backlog`): a frame more than 1s old is dropped with everything that arrived before the last 0.5s, and the model is spliced rather than reset. The queue holds 5.12s and drops the oldest when full, so one stall used to leave a scorer only just faster than real time permanently full — every wake scored ~5s late on a Pi scoring four Dots, and a late claim lost arbitration to a farther Echo. A smaller queue would not fix it: it would only make the standing lag shorter. What stalls the scorer is not addressed: it shares the default executor with DB reads. When 2+ Echoes can claim, `em_arbiter.py` holds the first claim until `ARB_HOLD_S` (250ms) after it was HEARD, collects every claim heard within `wakeArbitrationMs` (default 700, 0 = off), and `pick()` chooses **the loudest, with no margin** (Wil, 2026-10-05 and 10-06, #747): what has to be right is the room, between rooms the lead is 10dB or more, and inside one room nobody minds which Echo answers. Time was measured as noise on 2026-10-06 (one word, three Echoes side by side, reported 89-224ms apart) and decides only when levels cannot be compared. Each claim carries its capture time (arrival − device-reported age − half the smoothed RTT) and the wake's averaged level from `em_wakelevel` (post-AEC, AGC never on the wake stream, mic gain divided out). Losers stand down and log "Wake ceded"; the claim is released at turn end. Loudness decides only when it can be trusted: the contest falls back to earliest-heard when a level is missing (older firmware), when any claim was heard over that Echo's own playback (every barge-in), or when MICPGA/digital gain differ between the Echoes, because those are still inside the reading. **Why time alone was not enough:** the scorer works in 80ms frames, so at close range hearing order is frame alignment; in #747's twelve contested wakes the nearest Echo heard the word 54–164ms AFTER the winner in four, and was 11–26dB louder than every other in all twelve. **History, so it is not undone by reflex:** until 2026-07-20 this waited ~364ms on every wake and ranked by SNR at detection, which could not tell Echoes apart (0.9/1.15/0.93) and picked a worse transcript; first-detector-wins replaced it with no wait. On 2026-09-24 a MIXED fleet got a 250ms hold granting the earliest heard, after an Echo 10m away took a barge-in from one a metre away by 16ms of arrival. The present rule is not the SNR design back again: it measures a quantity that separates Echoes by 11dB or more and keeps time as the answer whenever it does not. **Not handled:** a weak microphone reads quiet and loses to a louder Echo further away; the fix is the per-Echo check against its other six mics (#731), not a wider margin. The 6dB margin and whether to trust a reading taken over playback are unmeasured on our own Echoes as of 2026-10-05.

    **A device with no HA behind it stands down BEFORE arbitration, and never runs the turn at all** (`em_esphome.can_serve_turn`, the same `get_server`/`get_satellite` pair `trigger_voice_turn` refuses on, so a device counted as able cannot turn out to be unable a tick later). Detection order is a **proximity** proxy and says nothing about whether HA has ever dialled that device's satellite port, so unqualified first-detector-wins hands the utterance to an unlinked Echo, stands down the linked one, and the winner then dies `no_ha` in milliseconds: nothing answers, and the device that could have is the one that went dark. Measured on the fleet 2026-08-29 — a device scoring **0.912** lost to one scoring 0.609 that crossed 449ms earlier, so loudness and detection order do genuinely disagree; that is one observation and not a case for reopening best-SNR, which stays settled. The ordering is the guard: a check after the claim leaves the claim taken, and `tests/test_deploy.py` pins that `can_serve_turn` precedes the claim (`_claim_wake`) and gates it. `em_arbiter` deliberately does **not** know about any of this — a second copy of the rule is one that can disagree with the first.

    **The stand-down still records the wake and still plays the cue, every time** (`em_esphome.record_dropped_wake` + `_leds_turn_end`). Both matter for the same reason the row exists on the turn path: a wake during an HA outage that leaves no trace is indistinguishable from a device that heard nothing. And the cue reports the **device's state, not a turn's outcome**, so it fires whether or not another Echo took the utterance — gating it on losing would make it vanish exactly on the multi-device fleets where the confusion is worst. That is the correction to the first version of this, which only cued when the device ran its own doomed turn: standing in front of an unlinked Echo, you got a ring that lit and went dark while another room answered, which reads as a broken cue (Wil, 2026-08-29). The button path stands down identically — it is the control someone reaches for when the wake word appeared to do nothing, so silence there is the worst version of the bug.
2. **Voice turn** — on wake or dot-button: drain stale frames → acquire `voice_lock` → stream mic to HA via the ESPHome satellite → receive TTS URL → **incrementally** fetch + ffmpeg-decode straight to 48kHz mono → **EQ → bass guard → limiter** (`em_eq.py`, `em_mbc.py`, `em_limiter.py` — see "The output chain" below for why that order) → stream back as 0x02 frames, **paced to `VOICE_LEAD_S`=4.0s ahead of realtime** (see below). `_stream_tts_audio` yields PCM as the HTTP response arrives, so playback starts while HA is still generating — neither the encoded response nor the decoded speech is accumulated. **TTS is requested as WAV at the wire format and passed straight through, with no decoder** (`em_wav`, 2026-09-22). It was FLAC, copied from Voice PE, and ffmpeg's FLAC decoder holds audio back — ~1.7s with default frame threading on an 8-core host, 0.9s with one thread, measured feeding real-time input. With streaming TTS behind an LLM, HA pauses between sentences; audio held in the decoder then reaches the Echo only when the next sentence's bytes arrive, so HA's pause became a longer silent gap mid-answer (VVV, 2026-09-22: `maxGap=2041ms`, a voice underrun 2s into the response). Any other format still goes through ffmpeg, now `-threads 1`. The stream is closed with `contextlib.aclosing` at every level: the player BREAKS out of its loop on a barge-in, and an unclosed generator runs ffmpeg's kill-first teardown only when collected — measured leaving ffmpeg running after the close. **A retry is only safe before the first PCM has been emitted**; `_fetch_tts_audio` remains for callers that genuinely need the whole buffer

## Pacing: why the voice stream is held 4s ahead, not sent as fast as it can go

**The voice path used to send every period as fast as the socket accepted, and
that cut long responses off mid-sentence.** The chain is mechanical, and every
link is in the code:

1. `stream_speaker_chunks` drains every available period back to back, with TCP
   backpressure as the only brake
2. the device's WebSocket read goroutine calls `PumpPeriod` **inline** per
   `0x02` frame (`data.go`)
3. `pump()` ends in a **blocking** channel send, on a channel `audioChanDepth`
   = 128 periods ≈ **5.5s** deep (`stream.go`)
4. once full, that goroutine blocks inside `PumpPeriod` and stops calling
   `ReadMessage`
5. gorilla fires the pong handler only **inside** `ReadMessage`, so a blocked
   device **cannot answer a keepalive ping**
6. the controller pinged every 20s and closed after 10s without a pong
   (`ping_timeout=10` then; `WS_PING_TIMEOUT_S` is 30 since 2026-09-23)
7. the buffer drains at realtime, so the block outlasts the timeout
8. `1011 keepalive ping timeout`, mid-response

Measured on Test Echo 1, 2026-08-30: 3,397,174 bytes — **35.4s of audio sent in
21.3s**, 9.8s of it blocked in socket writes, connection closed five seconds
later. Short responses never reproduce it because they never fill 5.5s, which
is exactly why it read as intermittent for three sessions.

**Sending faster bought nothing.** The device holds ~5.5s and no more;
everything beyond that sat in TCP buffers, which are lost on a reconnect
exactly like audio that was never sent. The excess never improved stall
resilience — it only bought the block.

**`VOICE_LEAD_S` = 4.0 matches `em_player.LEAD_S`**, which reached the same
number from the same constraint for the music plane. Music had been paced since
2026-07-25; voice never was, and that asymmetry was the bug. `tests/
test_voice_pacing.py` guards the lead against `audioChanDepth` **read from the
Go source**, so raising one without the other fails in CI rather than on
hardware.

**The whole-clip path was missed until 2026-12-27.** Only
`stream_speaker_chunks` was paced; `stream_speaker` (announcements, and a reply
fetched complete) still wrote as fast as the socket took it. 15LE, WiFi at
-50dBm with 1.9% retries: a 63 s announcement went out in 3.9 s, the ping
waited behind it, and we closed the link at 30 s. Four drops
in 30 clips of 40 s or more, none in 174 shorter ones.
The Echo played everything it had, so all that was lost was its hearing while
it reconnected. Both paths now share `Device._hold_voice_lead`, and
`test_voice_pacing.py` drives each against a socket that takes everything at
once: the older tests read the source of one of them.

**Pacing whole clips broke two things that relied on the instant write**, found
by review the same day it merged (2026-12-28, never released; off-hardware,
real code against a modelled socket). A second clip (another `tts.speak`, a
reply over an announcement) used to queue behind the first in the socket; now
both were being written for their whole length and went out alternately, 92
switches in 14 s of audio against 1 in v2.29.0. `em_device._one_voice_stream` lets
one voice stream out at a time. And the flat 120 s announcement cap now stopped the
writer, so a 150 s clip was cut at 124 s: playback is held only to
`ANNOUNCE_LIMIT_S` (290 s, under Home Assistant's 300 s). A clip longer than
that is cut there, where v2.29.0 played it out after telling HA it had failed.
Taking turns has its own hazard: a clip blocked on a dead link holds the turn,
and `close()` on the replaced connection waits behind the same full socket, so
replies stayed silent after the Echo had redialled. `em_planes._retire` gives
the close 1 s and then aborts (`tests/test_replaced_data_link.py`, real sockets).

Three properties keep it safe: a stream behind realtime computes a **zero**
delay (`em_pacing.lead_delay`), so a slow HA or a stalled link is never made
worse; the **first period is exempt** and the lead builds at full speed, so the
prime gate is as prompt as it ever was; and the wait is **raced against
`cancel_event`** rather than a bare sleep, or pacing would add its own latency
to barge-in. `send_ms` deliberately still excludes the pacing wait — it is
documented as socket-write time, and folding a deliberate wait into it would
recreate the misreading that cost an investigation on 2026-07-20.

## The output chain: EQ → bass guard → limiter

Firmware announcing `stock_sound` adds the speaker's own voicing to this
chain on the device (device/CLAUDE.md → "The speaker's voicing"); this
section is the plain chain, still used for the jack and older firmware.

Everything the speaker plays runs through three stages in `em_eq.apply` /
`StreamingEQ.process`, in this order, all in float so nothing is quantised
twice. **The order is load-bearing.**

- **EQ** (`em_eq`) — eight bands, static, per device.
- **Bass guard** (`em_mbc`) — a dynamic law below 115Hz. Not a high-pass: it
  removes low frequencies only when they are loud enough to cost real
  excursion, so quiet content keeps its low end.
- **Limiter** (`em_limiter`) — look-ahead peak limiter.

**The chain updates in place while a stream is playing, and is never
rebuilt.** `em_player._feed` used to construct it once per feed, so a setting
only took effect on the next track — which defeats tuning by ear, since a
track skip is far longer than anyone can hold two versions of a sound in their
head. `StreamingEQ.update()` now re-applies the settings per chunk, comparing
first, so the steady-state cost is one tuple comparison ~23×/s. Three things
are load-bearing:

- **Instances persist.** Both processors carry filter and gain state; a new
  instance mid-track restarts the crossover and snaps the limiter's gain back
  to unity.
- **Enable/disable is a FLAG, not a `None` instance.** A bypassed limiter
  still holds its tail, so the stream keeps its 5ms latency rather than
  jumping forward on the toggle. A bypassed guard still runs the crossover and
  sums it — and LR4's halves sum magnitude-flat but the sum is an **allpass**,
  so that branch is deliberately not `return x`; a test pins the difference.
- **Crossover frequency and look-ahead are NOT settable.** Both own carried
  state, and both are measured values rather than taste ones.

**A change is heard `LEAD_S` (4s) later, and that is not a fault.** The feed is
paced that far ahead of realtime, so processing happens when the audio is
generated and the listener hears it a lead-time afterwards. Anyone A/B-ing must
wait ~5s before judging; quick toggling reads as "nothing happened" because the
old audio is still in the device buffer. Moving the chain onto the device is
the only real fix (#243) — the same argument that forced ducking device-side —
and it now exists: `device/internal/outchain`, negotiated as `output_chain` in
BOTH directions. The device announces it; the controller announces it back on
the ack and then sends that device's audio untouched (`em_eq.Passthrough`, gated
on `Device.output_chain_on_device` at all three playback paths —
`tests/test_output_chain_on_device.py` finds them by AST). A change there is
heard within one period. **This Python is still the reference**: the Go is held
bit-exact to vectors generated from it (`device/internal/outchain/testdata/`),
and `tests/test_outchain_vectors.py` fails when the Python changes without the
vectors being regenerated — carry the change to the Go in the same PR.

**`bassGuardDb` barely moves the output, and the default hardly matters.**
Measured 2026-08-19 on a 50Hz + 1kHz mix at ordinary level: across the whole
range the depth changes 50Hz by ~9dB and the OVERALL level by **0.14dB**, with
1kHz unchanged. What is audible is the guard being **on at all** — −17.7dB at
50Hz and −5.0dB overall, and on loud material where the limiter is working the
midrange comes up **+2.6dB**. So tune with `bassGuardEnabled`, not with the
depth; an A/B between −20 and −40 is below audibility and will read as a broken
feature.

**The guard and the limiter cancel each other's most obvious cue, so "I hear
no difference" is not evidence.** The guard's effect on OVERALL LEVEL depends
entirely on whether the limiter is working. Measured 2026-08-20, guard on
versus off on the same bass-heavy signal:

| EQ            | overall | sub (30–80Hz) | 1kHz  |
|---------------|---------|---------------|-------|
| flat          | 7.68dB  | 24.4dB        | 0.0dB |
| +12 all bands | 0.17dB  | 20.4dB        | 4.2dB |

Under a heavy boost the limiter gives back exactly what the guard takes, so
the level difference goes to nothing and the whole change moves into the
midrange. An A/B run at that operating point tests almost nothing, and reads
as a dead control on a chain that is working perfectly — which is how an
entire morning went on 2026-08-20, after three earlier listening tests had
already failed for three unrelated real bugs. **A/B the guard at FLAT EQ**, or
not at all.

That is also why `em_eq.describe_chain` / `describe_activity` exist and are
logged per stream. Settings answer "did the config reach the audio"; max
reduction answers "did the law engage". `n/a` means bypassed and `0.00dB`
means running but idle — identical from a listening seat, opposite
investigations. `em_limiter` keeps `release_ms` purely so it can be reported;
the gain law uses the derived slew.

**Guard before limiter.** Limiting first spends gain reduction on bass that is
about to be discarded, pulling the midrange down for no reason. Measured on a
50Hz + 1kHz mix: with the guard on, the 50Hz component drops 17.2dB and the
1kHz component gets **0.5dB louder**, because the limiter no longer has to
hold the whole signal down to contain bass peaks nobody was going to hear.

**The EQ used to hard-clip** (#231). `np.clip` ended both paths with no
headroom management, and the dashboard offers ±12dB faders plus a presence
boost that stacks on top — measured at 4.74% of samples clipped at −1dBFS with
a modest bass boost, 17.95% at the top of the sliders. A flat EQ short-circuits
and returns the input untouched, which is why it went unnoticed: it hit exactly
the people who reached for the controls to improve their sound. A gain trim is
the obvious fix and the wrong one, since it costs the full boost in level.

**The bass guard's parameters are measured, not chosen.** Stock's
`/system/vendor/etc/audio-algorithms/MBCL.cfg` on this speaker: crossover
115Hz, ratio 20:1, threshold −50dB, floor −40dB, release 200ms. Stock's bands
2–4 are deliberately not implemented — one gentle 2:1 law at −10dB repeated
three times, which is broadband compression for loudness rather than
protection. Our default depth is **−30dB rather than stock's −40dB**, because
stock's sits in front of stock's own EQ curve, which we have neither nor have
measured; copying the depth without the curve it was tuned against is not the
same setting. It shipped at −20 and moved to −30 after the first listening
test that heard the chain working (2026-08-20), on the grounds that mid-range
leaves room to go either way — the depth is very nearly a free choice, since
the whole range moves the overall level 0.14dB.

**The crossover is Linkwitz-Riley, and the first attempt was not.** LR4's
lowpass and highpass sum flat (measured: 0.0000dB deviation across 4096
points), so the guard cannot colour a stream it is not compressing. The first
implementation split subtractively (`rest = x - lowpass`), which reconstructs
exactly by construction and looks obviously right — and does not work: at 60Hz
the lowpass passes 0.998 of the signal and the residual is **1.279**, larger
than the input, because subtracting a phase-shifted copy is not removing a
band. 20dB of in-band reduction produced 0.4dB at the output. A test pins that
measurement so nobody simplifies back to it.

**Both processors carry state and must be one instance per stream.** Sharing
one would let a voice response duck the music underneath it. Both are also
bit-identical between the chunked and one-shot paths, since TTS arrives as one
buffer and music as many; `em_limiter`'s chunk seed must be `_gain_db + _slew`,
not `_gain_db`, or the two drift apart.

**Both are gain-staged the same way and use the same maths**: instant attack,
slew-limited release, written as a running extremum in a sheared coordinate
system so it is exact and vectorised rather than a sequential recursion. The
limiter's threshold is taken against 32767, not 32768 — int16 is asymmetric, so
a 0dBFS threshold against 32768 produces a sample that WRAPS to full-scale
negative on the cast.

What stock does that we do not, and why (#229): its six `EQ_*.cfg` files are
**one filter at six gains** (`EQ_100` is `EQ_50` × 5.334838 exactly, +14.54dB),
so tone is constant across volume and there is no volume-banded EQ to copy. A
measured driver response is the remaining unknown, and the item that needs
hardware.

## Ducking: music and voice are separate planes on the device

- **2026-12-30, D142: a stop said or sent during a voice turn waited for the
  whole conversation.** 15LE: stop at 17:04:04 took effect at 17:04:58, because
  the assistant kept asking which player was meant and each follow-up held the
  speaker. The deferral dates from Echoes with one plane, where the music was
  already paused on the wire. On one that ducks, `music_flush` cannot touch the
  reply, so stop and pause now act at once; play and resume still wait. Home
  Assistant had shown `playing` throughout: `push_media_state` sends
  `reported_state` whatever it is handed, and that ignored `pending`.
  `reported_state` now answers with what the deferred command will leave.

**A voice turn DUCKS music; it does not pause it** — on firmware announcing
the `audio_mix` capability. Music rides its own frame types (`0x04`/`0x05`)
into a second buffer on the device, and the two are mixed at the ALSA write.

It has to be device-side, and that is the whole design constraint. `LEAD_S` =
4.0s means the next four seconds of music are already in the device's buffer
when a wake word fires, so **audio that has left the controller cannot be
ducked by the controller**. Every controller-side alternative buys ducking by
shortening that lead — giving back the stall protection it exists for, during
the seconds the user is listening most closely.

What this removes, not just improves: pausing needed a seek to resume, and a
Music Assistant flow stream **cannot seek**, so a 28s turn cost 28s of the
song and a long one landed in the next track. Behaviour differed by source
with no way for the user to tell which they had.

- **Voice is never attenuated**; only the bed under it. The sum saturates
  rather than wrapping (a wrap turns a loud peak into full-scale opposite
  polarity, far worse than the clipping).
- **The gain ramp is a constant slew, not proportional.** `(target-gain)/n`
  per period is an exponential approach, which made "4 periods" a time
  constant rather than a duration — measured at 31 periods (1.3s) to settle
  against the 170ms intended. Gain is interpolated per SAMPLE across the
  period: a step at a period boundary is a click, landing on exactly the
  moment the user started speaking.
- **`duckDb` is config** (default −18dB, Playback section), because it is a
  taste parameter that wants tuning by ear in a real room — same reasoning as
  the LED meter response curve.
- **`music_flush` vs `speaker_flush`.** A genuine stop/pause flushes the
  MUSIC plane; `speaker_flush` would cut the response and leave the music
  playing. A voice turn sends neither — flushing discards the buffered audio
  that makes ducking instant, and on a non-seekable stream it cannot be
  recovered.
- **`MediaSession.ducked` changes what turn end must do.** On the pausing
  path `interrupt()` had already paused, so a deferred user "pause" needed no
  wire action. When we duck, nothing was ever paused — the pause has to
  actually happen at release, or it is silently dropped and the music plays
  on.
- **Music counts for the device's wake bar since private listening**
  (`speakerPlaying` = `VoiceAudible || MusicAudible`), mirroring this side's
  wake-over-music rule, since a private Echo sends nothing for the controller
  to score. `VoiceAudible` alone still decides the `barge` flag on `oww_wake`.
- Taps see the MIXED output, which is more correct than before: the AEC
  far-end reference is what needs cancelling from the mic, and with music
  under a response the echo is the sum.
- `reported_state` stays for firmware that cannot mix. On the ducking path it
  is simply never triggered, because nothing is ever paused behind HA's back.

3. **Media playback** (`em_player.py`) — the HA `media_player` entity accepts `play_media`/browse (PLAY_MEDIA+BROWSE_MEDIA feature flags): ffmpeg subprocess streams s16le/48k/mono, fed to the same 0x02 plane, paced to `LEAD_S`=**4.0s** ahead of realtime. That is sized against the device's own depth (`audioChanDepth` 128 periods × 42.7ms ≈ 5.46s) leaving ~1.4s headroom so the feed can never outrun `audioCh`. It was 1.5s until 2026-07-25, which left ~4s of hardware buffer unused and let measured 1.8-2.6s link stalls drain it into audible gaps. **The lead is NOT what makes pause/stop/voice-preempt instant** — `speaker_flush` drains the device buffer and the discard-until-EOS contract swallows what is still in TCP; the old comment misattributed that. Resume passes `-ss` before `-i`, an INPUT seek: ffmpeg does NOT ignore a seek it cannot perform, it decodes and discards until it reaches the timestamp, so a 173s bookmark on a non-seekable live stream (Music Assistant flow) is 173s of silence — a first-chunk deadline (`SEEK_STALL_S`) catches that and rejoins the live edge. Pause = speaker_flush + position bookmark, resume = ffmpeg `-ss` (live streams rejoin the live edge); teardown always EOSes the stream (flush-discard contract, same as barge-in). **Voice turns and announcements OWN the speaker**: `interrupt()` takes ownership and `resume_interrupted()` releases it. Ownership is taken unconditionally, even with nothing playing — the old behaviour only paused what was ALREADY playing, which did nothing to stop something *starting* mid-turn, and "play some jazz" runs the intent **before** HA generates the spoken reply, so `play_media` lands while the TTS is still coming and puts music on the same 0x02 plane as the response. While owned, `play`/`resume`/`pause`/`stop` record the user's intent instead of touching the wire; the release applies it, **last write wins** ("play jazz… actually, pause"). A user command **overrides** the auto-resume — theirs is an instruction, `resume_after` is bookkeeping — which is what makes pausing during a barge-in possible at all (issue #53: `MediaSession.pause()` returns early unless PLAYING, so the command was discarded and then contradicted by the resume). Deferred commands still push the **intended** state to HA (`push_intent`) so the entity is not stale for the length of a turn. The feed must NOT set `device.speaking` (that makes the wake loop drop frames — deaf for a whole song); wake-over-music scores against `bargeInThreshold` when barge-in is enabled, same physics as barge during TTS. Music EQ runs through `em_eq.StreamingEQ` (chunk-carried filter state — per-chunk `apply()` would click at boundaries).

    **Never send HA a hardcoded `MediaPlayerState`.** The feed announces `playing` exactly ONCE, when the decoder starts producing audio, so anything sent afterwards becomes HA's last word. Two places asserted a constant `IDLE` — turn end, and every device volume report — and each left the entity showing idle over audible music (issue #53, twice: fixing the first instance is how the second survived). Use `_media_state_msg()`, which reads em_player truth. `tests/test_deploy.py` forbids the shape, allowing only the documented optimistic `PLAYING` for `play_media` and `ANNOUNCING`.

    **What HA is told is not always our internal state — use `em_player.reported_state`, never `state`.** While a turn owns the speaker our state is `PAUSED`, but that pause is *ours* and invisible to the user, so the entity must keep reporting `PLAYING`. Reporting the truth made HA answer "it's already paused" to a spoken pause and **never send the command** — so `em_player.pause()` was never called, no intent was recorded, and `resume_after` put the music back (issue #62). Note #53's fix was correct and still did not cover this: it makes a user pause win over the auto-resume, but the pause never arrives. The entity was never wrong about the state machine; it was wrong about what the user could see, **and HA acts on the latter**. Once the user does issue a command `pending` holds it and the real state is reported again. `_media_state_msg()` must use the same source — it rides volume reports and turn end, and would otherwise undo the fix from the other direction.

    **`SOURCE_STALL_MS`** (500ms) times the READ from ffmpeg, and exists to answer a question the device cannot: a device-side gap between frames arriving looks identical whether the controller had nothing to send (source starving — a Music Assistant flow) or the link swallowed it, and `send_ms` cannot settle it either since a socket write completes near-instantly however slow the wire is. A device gap WITH a source stall logged at the same moment is upstream; without one it is the link. Only the read is timed — the pacing sleep must stay outside it, or every healthy stream reports as permanently stalled. **And a slow read is a stall only when the feed is under `SOURCE_BEHIND_S` (1s) ahead of real time when it returns**: Music Assistant paces a flow at 1.03x after a 3s burst, so every read waits ~1s while the feed is seconds ahead, and warning on that logged ~60 false stalls a minute (2026-09-27). **A Music Assistant flow URL is known unseekable at `play()`** (`known_unseekable`, `/flow/<session>/<player>/<item>/<file>`), so its resume goes straight to the live edge instead of waiting out `SEEK_STALL_S` — 7.2s to sound before.

    **`DATA_RECONNECT_GRACE_S`** (3s) rides out a brief data-plane drop instead of discarding the rest of the audio (#28). The budget is per STREAM, armed by `begin_data_stream()` and spent down by `send_data` — **never per frame**: `send_data` runs once per audio period, so a per-frame wait makes a genuinely-gone device stall every remaining frame in turn, draining a stream for hours while holding the voice lock.
4. **Speaker** — the wire carries **mono** 48kHz; `_fetch_tts_audio` decodes at the wire rate (the satellite declares `supported_formats` 48k/mono/FLAC so HA transcodes at source when it can; ffmpeg resamples otherwise — no numpy resample step anymore). The device duplicates L=R at the ALSA write (stereo ALSA config is an I2S/codec constraint, not a wire one). Device buffers ~5.5s (`audioChanDepth`) and holds playback until ~1s is queued or EOS arrives (`primePeriods`) — WiFi-stall protection for marginal links

## Sendspin: the music plane's second producer never crosses the controller

Music Assistant connects to the Echo's Sendspin player directly (#89,
`device/internal/sendspin`, design in `docs/audio-states.md` §6). The
controller's whole part is four things, and none of them is audio:

- **Config**: `sendspinEnabled` / `sendspinUnpaired` in their own `sendspin`
  section, both default off; `sendspinName` is the device LABEL, added to the
  registration push and sent alone by `_patch_device` on a rename, never stored.
- **Status**: `sendspin_status` on change and `sendspin` on the stats tick,
  held as `Device.sendspin` and surfaced in `/api/devices`.
- **The pairing token** is fetched from the device per request
  (`GET /api/devices/{id}/sendspin/token`, admin) and handed to that one
  request. **Never log it, store it or put it in an event**: it carries the
  device's pairing key, and events reach every open tab and support bundles.
  `test_capabilities.py` pins that the handler does nothing else with it.
- **Ducking needs nothing new.** `interrupt()` sends `duck on` on every turn to
  an `audio_mix` device whether or not the controller thinks music is playing,
  so synced music is ducked like `0x04` music. HA's own music still wins the
  plane; that rule is enforced on the device.

Volume is unified on the device (a server's volume IS the Echo's volume, and
flows back to HA through the ordinary `volume_state`), and the player runs
only while the controller link is up — both decided 2026-09-30.

The output chain covers synced music only on the device path: behind a
controller that does not announce `output_chain`, Sendspin audio is unshaped,
because it never reaches this process.

## Timers, and owners are COUNTED not flagged

Voice-assistant timers (#167, @bluescreen10) make the alarm ring a **fourth
owner of the speaker**, alongside voice, music and announcements. `em_timers.py`
holds the matchers and constants; `start_timer_alarm` / `stop_timer_alarm` /
`_ring_timer_alarm` in `em_controller.py` drive it. Bursts are gated on
`device.speaker_busy`, dismissal sends `speaker_flush` (or the ring plays out of
~5.5s of device buffer after it has been stopped), and an unanswered ring stops
at `MAX_RING_S` = 15 minutes, Voice PE's cap. It was 120s until 2026-09-29:
a timer rings for as long as it needs to, and one that stops early can be
missed (Wil, declining #667's shorter setting). A longer ring leaves #373's
announcement collision open for longer, which is one more reason that fix is
owed.

**The ring asks before writing the plane; the announcement does not, and that
is #373.** `_ring_timer_alarm` gates every burst on `speaker_busy` because two
writers would interleave frames on `0x02` — but `_standalone_play` performs no
such check and streams straight into a chime already in flight. Measured
2026-08-28: an announcement landing between bursts plays, one landing during a
burst is **inaudible**.

**The priority model is decided (Wil, 2026-09-07) and it INVERTS what the ring
does today.** A timer must go off exactly when it ends — ringing late is simply
wrong — so the alarm never waits; it silences music in its favour and is itself
ducked under a voice response. The announcement is the writer that waits: for a
response to finish, and behind other announcements. So the fix is not "add the
missing check to `_standalone_play`", it is to move the check to the other
side, and the code currently makes the one writer whose timing is the whole
point the one that defers.

**Ducking the alarm under a response needs no new firmware**, which is why this
shape was chosen. `Mixer.Mix(voice, music, target)` takes exactly two inputs
and attenuates only the music side, so the alarm rides the music plane, music
is suspended while it rings, and the existing duck does the rest — on the
device, sample-interpolated and click-free. It must be gated on `audio_mix`:
firmware without it never plays `0x04`, and a silent timer is the worst
available failure. Those devices keep `0x02`, where the alarm takes the plane
rather than yielding. An alarm-specific duck depth is wanted rather than
borrowing `duckDb`, which was tuned for a music bed under speech.

**Do not "fix" the announcement by blocking it for the whole ring** — HA blocks
on the announce call holding `_is_announcing`, and a 15-minute `MAX_RING_S` would
fail every other announcement to that satellite. Waiting for the BURST in
flight is a different thing: the chime is 1.68s of every 2.3s, and real
responses measure 1.6–2.6s of audio, so a capped wait is seconds rather than
minutes. That distinction is why this sat open — the warning against the
unbounded wait was read as forbidding the bounded one too.

**The shared completion Event is FIXED** (#481, 2026-09-07). `playback_done`
was one `asyncio.Event` per device with two waiters and one setter, so
concurrent playbacks both woke on whichever report arrived first — two
`Playback complete` lines in the same millisecond. It is now a FIFO queue of
per-playback waiters (`begin_playback` / `signal_playback_done` /
`end_playback`), FIFO because the device plays one stream at a time and reports
in the order it finishes them. **`end_playback` belongs in a `finally`**: a
playback cancelled mid-stream never gets its report, and a waiter left queued
takes the next playback's report and desynchronises every one after it,
permanently. The old `clear()` calls are gone with it — a fresh Event per
playback cannot carry a stale set, so that hazard is removed by construction
rather than by discipline.

See `docs/audio-states.md` §6 Q4 for the surrounding options.

**A cancelled playback must release `speaking` (#366).** `_run_post_turn_playback`
clears it in the `finally`, beside `speaker_busy`, and shielded — it used to sit
after the try, so `stop_timer_alarm`'s cancel skipped it and the flag stayed set
for the life of the process. That is not a cosmetic tile: the wake listener
skips every frame while `speaking` is set and no alarm is ringing, so the device
went **permanently deaf** after a mid-chime dismissal. Roughly three dismissals
in four hit it, the chime being 1.68s of every 2.3s.

**HA hands ringing to the satellite and expects the satellite to own dismissal**
— the same shape its own Voice PE hardware has. The registry's CANCELLED path
stays for the cases HA *does* answer.

**By voice, a ringing timer stops on the wake word followed by anything
spoken** (Wil, 2026-10-04; `em_timers.DismissListen`,
`em_controller._dismiss_by_speech`). The wake holds every ringing alarm in the
fleet silent (`_hold_alarms`: a flush, and a DEADLINE on
`timer_alarm_hold_t`, never a flag, so a wake that goes nowhere cannot leave
an alarm silent); `_run_voice_locked` then runs the dismissal listen INSTEAD
of a turn, scoring the session's frames with the speech gate's Silero for
`DISMISS_LISTEN_S`. Two consecutive speech frames after the preroll stop the
ring everywhere; silence releases the hold and the ring resumes. Nothing
reaches Home Assistant. Three things to keep:

- **It asks whether someone spoke, never what they said.** It replaced an
  English stop-word list matched against the transcript (#167), which needed a
  list per language (#737 was German) and depended on a transcript the chime
  garbled. Do not add words back.
- **A wake alone must not stop it** (Voice PE's rule, considered and
  declined): while audio plays the wake bar is the lower barge bar, so a false
  wake is likeliest exactly while a timer rings, and it would silence an alarm
  nobody answered. The preroll frames are skipped for the same reason — they
  carry the wake word's own tail, which is speech.
- **Fleet-wide, because arbitration can hand the wake to an Echo that is not
  ringing** (measured 2026-08-28: the ringing device scored 0.794 and ceded to
  a quiet one at 0.501).

The accepted cost: a command spoken over a ringing timer stops the timer and
is not sent to HA. Without the Silero model the wake alone stops the ring,
since an alarm that cannot be stopped by voice is the worse failure.

**Run on three Echoes, 2026-10-04:** wake plus speech stopped the ring every
time, including when a different Echo took the wake (15LE stopped VVV's and
C95's) and when the ringing Echo listened for itself; wake alone resumed after
four seconds with a peak speech probability of 0.02-0.26. The listening ring
lights on the Echo that took the wake AND on each ringing one, and stays up
until `DismissListen.finished` (five quiet frames, or `DISMISS_TAIL_S`): the
ring stops at the first word, but going dark mid-sentence read as being cut
off. Stopping an alarm darkens its Echo (`stop_timer_alarm`'s finally), so the
listening ring is sent again after the dismissal. The wiring in em_controller
has no unit test.

**A "timer that never started" is usually Home Assistant's LLM, not us.** On
the same evening three requests on one Echo got "OK. I have started a 10
second timer." and no timer event at all. HA's debug view showed the
conversation agent was the LLM (`processed_locally: false`,
`prefer_local_intents: false`) inside one conversation that had lasted since
that Echo's first timer; after eight quiet minutes the same sentence worked.
Our side logs every timer event before acting on it (`on_timer_event`), so no
log line means no event arrived. Check HA's pipeline debug before our code.

**Overlapping owners are COUNTED, and this is the bug class the two fixes
share.** `ducked` was one boolean per session, so a barge-in turn or an
announcement landing mid-turn both set it and whichever finished FIRST sent
`duck: false` while the other was still speaking (#261). `owned_by_turn`,
`pending` and `resume_after` had exactly the same shape (#314): an announcement
ending mid-turn released the turn's ownership, and a `play_media` arriving then
went straight to the wire and put music under the response — the precise thing
`interrupt()` exists to prevent.

- `duck_depth` and `owner_depth` are **separate counters on purpose.**
  `duck_depth` only increments on the mixing path (`audio_mix_capable`), so a
  device that pauses instead of ducking has overlapping owners and no duck
  depth at all. Reusing one as the other is correct everywhere except on
  exactly those devices, which is the worst kind of wrong.
- The wire command goes out only on the **0→1 and 1→0 transitions**, never on
  the intermediate ones.
- `s.lead_s` follows `duck_depth`, not the first release — holding `TURN_LEAD_S`
  while another owner still has the duck.
- Only the FIRST claim clears `pending`. A nested `interrupt()` must not wipe a
  playback command the user genuinely issued during the turn.
- **The hazard refcounting introduces is a leaked owner**, which turns a
  self-healing transient into permanently quiet music. Both call sites are
  balanced across `try`/`finally` (the voice turn and the announcement path);
  keep them that way.

**The alarm is a fourth owner and the state map is still owed** — `speaker_busy`
handles it as far as the ring goes, but voice/music/announcement/alarm has no
single written ladder. `docs/audio-states.md` §2 is the nearest thing.

## Key Python modules

| File | Role |
|------|------|
| `em_controller.py` | WebSocket server, `Device` registry, voice pipeline, mDNS |
| `em_api.py` | The aiohttp app: `create_app` registers every `em_routes_*` module, the two middlewares, session pruning, and the hooks em_controller calls (`notify_*`). Split by area in #907–#940; `docs/controller-modules.md` maps every old em_api name to where it lives now |
| `em_routes_*.py` | One module per route area (auth, devices, activity, config, updates, provision, link, system, static, shell, events, oww), each with `register(app)`. Shared pieces sit below them: `em_http`, `em_events`, `em_shell`, `em_device_view`, `em_device_config`, `em_ota`, `em_emos_ota`, `em_oww_sync`, `em_reconcile`, `em_payloads`, `em_releases`, `em_process_stats` |
| `em_state.py` | Process-wide live state: the device registry, shell session coordination, the OWW model caches, the wake arbiter, the loop lag peak. **Its own module because em_controller runs as `__main__`**, so anything importing em_controller by name gets a second copy with empty state (#306). Every reader and writer imports em_state by name; no aiohttp or openwakeword, so the suite imports it unstubbed |
| `em_emos_update.py` | Updating emOS in place: the checks, the device commands and the sequence, against an `io` the tests can stand in for. Pure |
| `em_boards.py` | Which Echo a device is, as Home Assistant shows it (#1016): the firmware's `board` from registration, stored as one JSON map in system_config (`device_boards`) for satellites started before their Echo connects. **Biscuit's model string must never change**, or every existing HA device shows a new model; a board newer than the controller shows `Echo (<id>)`, never biscuit's. Pure |
| `em_db.py` | SQLite persistence (devices, config, logs, users) |
| `em_auth.py` | Session auth with bcrypt |
| `em_eq.py` | Parametric EQ applied to TTS and music before playback; also hosts the chain, calling the guard and limiter in order |
| `em_mbc.py` | Dynamic bass guard — drops low frequencies the driver cannot deliver. Pure, unit-tested; parameters measured off stock |
| `em_limiter.py` | Look-ahead peak limiter — stops the EQ clipping what it boosts. Pure, unit-tested |
| `em_oww_assets.py` | On-device wake word asset distribution — plans what a device needs (runtime + shared models + classifiers), what to push and what to evict. Pure logic; the two transports are `em_oww_sync` (shell plane) and the wizard (ADB) |
| `em_shadow.py` | On-device wake word shadow mode — correlates device-reported threshold crossings with the controller's own detections (clock domains, match window, consume-on-match) |
| `em_scenes.py` | LED ring scenes — resolves `ledScene`/`ledListenColor`/`ledThinkColor` config into render-ready listening/spinner frames |
| `em_esphome.py` | ESPHome-mode satellite servers (`EchoMuseSatellite`, `DeviceESPhomeServer`) |
| `em_arbiter.py` | Multi-device wake arbitration — claims carry capture time (`heard_at`) and the wake's averaged level; with two or more Echoes `contest()` waits 250ms from hearing, then `pick()` grants the loudest, or the earliest heard when levels cannot be compared; the winner is held for window + slack, never revoked |
| `em_listen.py` | Private listening (docs/listening.md): `resolve` (what an Echo is actually doing with its mic — the only source for privacy statements), `SessionRouter` (which `0x07` session audio may reach a turn), capture-time maths. Pure, tested in test_listen.py |
| `em_player.py` | Media playback sessions — `media_player.play_media` → streaming ffmpeg decode → paced 0x02 feed; pause/resume/stop; voice preempts music (`interrupt`/`resume_interrupted`) |
| `em_config_sections.py` | Fleet-vs-device config scoping — the six sections, `STATE_KEYS`, and the merge that resolves a device's effective config |
| `em_tap_burst.py` | Coalesces a burst of action-button taps into one single/double/triple event. The window is restarted per tap and `enabled()` is re-checked at expiry, both correct. **The window is timed at the CONTROLLER, on arrival**, so the gap it measures is the real gap plus the RTT difference between the two taps — 26.4% of probes on this fleet exceed 200ms, which is why double/triple are unreliable below ~350ms (#115). The fix is a device-measured gap, the same reasoning as `heldMs` |
| `em_recordings.py` | Utterance capture storage — WAVs in `recordings/` beside the DB, per-device file-count retention, ownership-checked path resolution |
| `em_turnclock.py` | When a voice turn stops waiting, as a pure function. **The no-speech window is measured from the FIRST REAL AUDIO FRAME, not from turn start** — those answer different questions, and measured from turn start a slow link masquerades as a silent user. A 1373ms delivery gap (#139) shortened a 5s window to 3.6s and answered `no_speech` to someone mid-sentence, with the audio captured perfectly on the device and TCP holding it. `FIRST_AUDIO_GRACE` bounds the other side so audio that never arrives still ends the turn. Also holds `ha_vad_stalled_verdict` — the controller's own endpoint for turns HA's VAD never engaged on, see below |
| `em_speechgate.py` | Holds a turn's audio until Silero VAD (shipped inside openwakeword) hears speech, then releases the last `RELEASE_LEAD_S` (1.2s) of the held stream in order — so a turn nobody speaks in sends HA nothing, and Whisper cannot transcribe music residue as "Thank you". Every trigger and both listening modes pass through it in `_stream_mic_audio`. Once open, `speech_seen` comes from the gate, not the RMS check, which residue passes. Fails open (no model = ungated). `SpeechGate` is pure and tested; see the module docstring for why it holds rather than trims. **2026-11-19: releasing the whole hold ended barges on the reply's residue.** C95, barge over a reply, 1.5s pause, then "be quiet": the gate opened at +1840ms, released three loud frames of wake tail and reply residue (61-64 dB) plus 1.5s of quiet in one burst, and HA's segmenter called the command finished 67ms later; STT returned "Yeah." and the real command arrived after the end. HA 2026.11.2's `vad.py` with pymicro-vad 1.0.1 over the saved turn ends it at 1.89s, matching live; released from 1.0-1.2s before the opening frame it is still listening, and a clean turn still ends after its command. 5 of 14 barge transcripts on 2026-11-18 had such junk. 1.2s keeps HA's 760ms warm-up plus 0.3s `speech_seconds` ahead of the opening frame **2026-12-26: two ways of scoring, by whether the Echo was making a sound (#1293).** The first way (640-sample chunks, mean of two) holds whispers back: of 30 whispered commands at 1 m on 15LE it opened for 23. Silero's own (512, best chunk) opened for 30, and for 28 of 30 at normal voice, the same as before. It also opens on ducked music, 3 of 10 silent wakes from 0.32 s on against 0, so it is used only when nothing was playing and the Echo had not spoken for `SETTLE_S` (2 s). Costs, offline: a silent wake in a quiet room, where the wake word's own tail already opened the old gate for 18 of 47, opens the new one for 20; lounge TV with nobody talking to the Echo opened 217 of 338 five-second windows before and 232 after. One talker, one room, 1 m. **The same evening live, that alone passed 13 of 19 whispers**: the office was 15 dB quieter than for the recordings (floor -54 dBFS, whispers about -45), and Silero misses speech that is quiet in absolute terms. Lowering the bar to 0.4 gave 8 of 10. So a quiet turn is scored up to 6 dB louder, by how far the floor the Echo reports sits under `QUIET_FLOOR_DBFS`; a fixed 6 dB opened on the noise of the December room. Live: 8 of 10 whispers against 2 of 10 for the old way on the same audio, 0 of 5 silent wakes opened (old way 0), over music 2 of 5 on the wake word's tail as before. That missed the mark of 9 set beforehand, and no bar would reach it: the two misses peaked at 0.32-0.33, two silent wakes at 0.43-0.45. **Opus turn audio is NOT cleared by this**: replaying that evening's 30 whispers, 28 opened raw and 18 as 24 kbps Opus. **2026-12-27: the wake word's own tail opened the gate** on 10 of 44 silent wakes (15LE, 1 m, one talker: 24 in a quiet room, 20 over ducked music), always within four frames, and the Echo then listened 8 to 15 s to nobody. A private session starts `listen.WakeLead` (260 ms) before the crossing, on purpose, so that is where the tail is. Those four frames are now held but cannot open the gate: 0 of 44. Live the same day that was not enough: a silent wake opened it on the fifth frame at 0.63, the tail's score still fading, so frames five to eight need 0.8. A one-breath "stop" scored 0.98 to 0.99 there (4 of 4). With that, live: 10 of 10 silent wakes held and 5 of 5 one-breath "stop"s opened (0.97 to 1.00). None of those ten tails reached 0.5, so the higher bar itself rests on the recordings. All 60 commands of the 2026-12-21 corpus said in one breath with the wake word still opened it, 24 of them one word and half of them whispered, and of 45 whispers after a pause 41 against 42. Skipping 12 lost three one-word commands. Barge-ins get it too, which these recordings do not cover |
| `em_wav.py` | Incremental WAV header parsing so TTS reaches the device with no decoder: placeholder sizes on a stream, chunks before `data`, RIFF pad bytes, PCM/EXTENSIBLE `fmt`. `is_wire_pcm` decides passthrough vs ffmpeg. Tested from the format's edges and against ffmpeg's real piped header |
| `em_runbarrier.py` | Serialising ESPHome pipeline runs across a barge-in, as a pure state machine. The protocol carries **no run identifier**, so the satellite is what keeps two runs from overlapping — see the barge-in rules under the voice backend. Split out for `em_linkauth`'s reason: the suite cannot import `em_esphome` |
| `em_announce.py` | Running an HA announcement to completion. Owns the two rules that pull against each other — never reply early, always reply — because `VoiceAssistantAnnounceFinished` is HA's completion signal and HA **blocks** on it |
| `em_wakelevel.py` | How loud a wake was at the Echo that heard it — per-80ms-frame RMS, `micGainDb` removed, over the 25 frames ending at the crossing, as `level` (energy mean) and `peak` dBFS. The same definition as `device/internal/client/wakelevel.go`, held by a shared test vector. Logged per claim in `_claim_wake` with capture time to the ms; **nothing decides on it yet** (step 1 of the level work, 2026-09-24) |
| `em_endpoints.py` | The fleet's controller address list (`controllerEndpoints`, fleet-only via `em_config_sections.FLEET_KEYS`): validation to what a device can dial (IP literals, RFC 1123 names, ports) and the `controller.json` #166's firmware reads. Delivered as a FILE over the shell plane on save (one retry at 30s) and on connect, and by the wizard over adb. **Two removal rules on purpose**: the fleet sync removes only a file carrying `managed_by`, so hand-written files survive an upgrade; the wizard removes any file, because at provisioning this controller is the source of truth (Wil, 2026-09-24). mDNS fallback always on |
| `em_wifi.py` | What a WiFi network may be called (0–32 arbitrary bytes, `ssid_hex` on the wire) and what its WPA2 passphrase may be. Mirrors `device/internal/wifi/ssid.go` and the dashboard's `_ssidProblem`/`_pskProblem`; `_post_device_wifi` checks with it so a bad request fails before a device-side switch and rollback |
| `em_tcp.py` | The device link at the TCP layer: thin-stream retransmission on every accepted device socket (`tune`), `TCP_INFO` reads for downlink loss (`read_info`, `LossWindow`), and the per-minute grade behind the Status tab's Link tile (`MinuteStrip`, `verdict`). Tested against real sockets |
| `em_health.py` | Boot-time health from the register message as dashboard lines: eMMC wear (EXT_CSD life-time and pre-EOL, worse of the two estimates; below rev 7 the bytes are not health) and boot reason (watchdog/panic = warning). Schema v28: `device_boots`, one row per kernel `boot_id` for the reason; `device_wear`, one row per device per day (latest reading wins, written on change) from the register message and the stats tick, so a device that never reboots still builds a history. Pure, tested from the spec's edges. Schema v33 (#1135, 2026-11-08): MediaTek routes its own software restarts through the watchdog, so every donut and emOS Dot reboot read `wdt_by_pass_pwk` and showed as unplanned; the previous boot's `em_crashlog` verdict is stored as `device_boots.prev_clean`, a watchdog reason with a clean log is "(clean restart)", level ok, and panic, crash, thermal or an unread log stay warnings |
| `em_dbwriter.py` | One worker thread for database writes nothing reads back, in submission order. **No coroutine in `em_controller` calls `db.*` directly** (`tests/test_db_off_loop.py`, by AST): writes go through `em_dbwriter.submit`, reads through `run_in_executor`. A synchronous write held the loop for the commit plus any wait on `_db_lock`, which executor threads share — measured 2026-09-26 at 114ms p99 / 122ms max loop lateness with a 20,000-turn activity read holding the lock, against 18ms / 42ms queued. `submit` never raises, which also fixed a delete bug: the disconnect path's `log_device` hit `FOREIGN KEY constraint failed` for the device just deleted, inside `handle_control`'s `finally`, and skipped the `_devices.pop` and service release after it with nothing logged |
| `em_tasks.py` | `spawn` for background tasks nothing awaits: held in a set until done, exception logged when it happens. **No `asyncio.create_task` result is discarded** in em_api/em_controller/em_esphome, and every task wrapping an `Event.wait()` is torn down in a `finally` of the function that made it (`tests/test_tasks.py`, by AST). The second rule is the one that bit: `_run_post_turn_playback` cancelled its helpers at the end of its `try`, so a cancelled playback left two `Event.wait()` tasks pending — "Task was destroyed but it is pending!" on the dev add-on 2026-09-25, reproduced against 2.23.0 |
| `em_linkauth.py` | The device-link auth decision as a pure function. Split out of `em_controller._link_auth_ok` so it is testable: the suite does not import em_controller, so this was security logic with no coverage until it orphaned a device |
| `em_output_mute.py` | HA's media-player mute (#675, #678): mute sends volume 0 and remembers the level, unmute restores it; a volume from HA unmutes at it; the device's 0 echoing back is never persisted as `startupVolume`; volume-up on the Echo while muted restores the old level + one button step (8) rather than the button floor; a reconnect while muted re-sends 0. Controller-side so it works on every firmware. Pure, tested, with a source guard that mute is handled wherever `VOLUME_MUTE` is advertised |
| `em_timers.py` | Voice-assistant timers (#167) — the timer registry, the alarm sound, and `DismissListen`: whether someone spoke after a wake word heard while a timer rings, which is what stops it by voice. It asks whether, never what, so there is no word list and no language |
| `em_ble_proxy.py` | BLE proxy ESPHome servers — a second, separate ESPHome device per Echo (own port from the shared counter, own mDNS, MAC = serial-derived with the locally-administered bit flipped). Forwards `ble_adverts` control messages from the device's passive scanner (`device/internal/bluetooth`, raw HCI over `/dev/stpbt`; enabling durably disables Android's BT stack) to HA as raw advertisements. Lifecycle = idempotent `reconcile()` driven by `bleProxyEnabled`, under a per-device lock across create and start; a second start, or a port already bound, is logged and ignored, and a reconcile failure is logged rather than raised, because it ran outside `handle_control`'s per-message try and a bind error there dropped the Echo's control link (#904, #967, @Dutch365) | **Connections never go out on a plaintext port** (Wil, 2026-10-03): with `bleProxyConnections` on and firmware announcing `ble_connect`, the proxy is rebuilt with a per-device key (`devices.ble_proxy_key`, schema v31, assign-once), its listener requires it, and only then do the `em_ble_gatt` handlers and the ACTIVE_CONNECTIONS flags exist — one fact (`key is not None`) decides all three, pinned by `tests/test_ble_proxy_rules.py`. The key reaches the dashboard through one admin GET and nothing else, like the Sendspin token. Turning it on makes HA ask for the key (reauth) and the proxy delivers nothing until it has it; an offline device keeps its last mode so a reconnect does not flip the port and make HA ask again |
| `em_ble_gatt.py` | Bluetooth CONNECTIONS through an Echo (#656). `GattLink` is one Echo's bridge (the `0x08` data-plane JSON: request ids, results, slots); `GattProxy` maps one Home Assistant connection's ESPHome Bluetooth messages onto it. Takes the protobuf module as an argument, so the suite needs none. Rules that are Home Assistant's, each confirmed against its real client: the characteristic handle is the VALUE handle; a write without response is never answered with an error (errors match on address+handle and would fail the next request); a disconnect gets exactly one `connected=false`; HA writes the CCCD itself. **Events are queued behind results**, because a result wakes its task a loop step later and "write ok, then disconnected" otherwise reaches HA reversed |
| `esphome/` | ESPHome native API protocol layer (framing, handshake, vendored protobufs). `noise.py` + the encrypted half of `frame_protocol.py` are ESPHome's API encryption, responder side, used ONLY by a Bluetooth proxy with connections on. `noise.py` is held to a published vector; `tools/noise_client_check.py` and `tools/gatt_client_check.py` run `aioesphomeapi` itself against a listener (two processes: its `api.proto` collides with our vendored one). Run both after touching either file |

## Fleet vs device scoping (schema v8)

The wire contract for the config push — which keys exist and which the device
ignores — is in the repo-root `CLAUDE.md`. This is how a device's effective
values are resolved before that push.

Scoping is **per section**, not one boolean. `em_config_sections.py` is the single source of truth mapping each config key to one of six sections (playback, wakeword, microphones, ring, advanced, bluetooth); `devices.config_sections` stores the set a device overrides, and `get_effective_device_config` = fleet overlaid with the device's values for those sections only. `use_global_config` survives as a derived compat view (no sections == fleet) and must not be treated as authoritative.

Three invariants, each guarded by `tests/test_config_sections.py`:
- **The partition must stay total** — a new key in `DEFAULT_DEVICE_CONFIG` that belongs to no section can never be overridden and never renders. Add the key to a section in the same change.
- **`dashboard.jsx`'s `CONFIG_SECTIONS` mirror must match Python** — it is parsed as JSON out of the file, so keep it comment-free and double-quoted. Drift puts a control under a toggle that does not govern it.
- **`STATE_KEYS` (`startupVolume`) are never section-scoped** — persisted device state, always taken from the device, never fleet-inherited.

Reverting a section **discards** its stored values (`set_device_config_sections` prunes), so no shadow values resurrect on a later re-override. Both config write paths push the **effective** config via the shared `em_device_config.apply_live_config`, never the request body — with per-section scoping a body is partial by design, and the fleet endpoint now pushes every connected device rather than only fully-inheriting ones.

**A fleet edit to a section a device overrides silently does nothing to that
device, and the dashboard reports success.** It is the merge working as
designed — `em_config_sections.merge` layers the device's stored values over
the fleet's for its overridden sections — but from the front it is a control
that saves, says "pushed", and changes nothing. It cost an hour of a listening
test on 2026-08-19: fleet `eqBands` was set to −12dB across all eight bands, an
18dB drop that is impossible to miss, and nothing happened, because the device
being listened to overrode `playback` and kept its own curve. Note the failure
is **per key, not per push** — the same save can apply half its values and
discard the other half, depending on which sections each key belongs to.
Absent keys DO fall through to fleet (`if key in device_cfg`), which is why a
device overriding `playback` before the output-chain keys existed still
receives them from the fleet.

The rule this project already holds elsewhere applies: a control that cannot
act must say so rather than appear to work.

**Every controller-consumed key needs mirroring in BOTH places, and a test
enforces it.** Config reaches the running controller as attributes on `Device`,
set in `em_controller.handle_control` when a device registers AND in
`em_device_config.apply_live_config` when someone saves. A key in the first but not the
second reads as working: the database is written, the device is sent a value it
discards, and the setting takes effect at the next reconnect — which is exactly
what someone does before investigating further. That happened to all five
output-chain keys, which have no device-side consumer at all, so the mirror was
the only thing that could have carried them.
`tests/test_config_mirrors.py` diffs the two sites; `startupVolume` is the one
deliberate exemption, because it is device state and a later push must not
stomp a volume changed by hand.

**Every config value has a JSON type, and `em_config_types.KINDS` is it.**
Values used to be stored exactly as the API received them. The device decodes
the push into `ConfigMessage` and applies it only if `json.Unmarshal` returns
no error, so one mistyped field — `"0.5"`, `30.0` for an `int`, `NaN` —
dropped the WHOLE push silently (measured against Go's decoder). At
registration `float("abc")` raised after the device was added, so it
redialled into the same failure for good; and `bool("false")` is True, which
for `saveUtterances` means recording. Both config POSTs now refuse a value of
the wrong type with `bad_config_value`, judging only values the write CHANGES
so a read-modify-write carrying a value stored before the check still saves.
Every full-config push drops stored bad values first (`drop_invalid` at
registration, `em_config_types.well_typed` for every other full push), and a dropped
key reads as absent at both ends. `tests/test_config_types.py` holds `KINDS`
against `config.go`, makes every `DEFAULT_DEVICE_CONFIG` key either listed or
named as read defensively elsewhere, and fails if a push skips the filter —
so **a new config key needs its type added there**.

## Persistent activity stats

Every voice turn is persisted to SQLite at completion (`turns` table, `db.insert_turn` from `em_esphome`): trigger, wake model/score/threshold, room noise floor at detection, outcome, STT text, stage latencies, and playback underruns.

**`vad_start_ms` and `vad_end_ms` are a PAIR and only mean something together** (schema v22). An end with no start is a turn Home Assistant's VAD never engaged on — it ran to HA's 15s cap and reported that as an ordinary endpoint, which is the fault described under the voice backend. Storing only the end is why 3.2% of turns were doing this for months in plain sight. `-1` is "never engaged" and NULL is "row predates the column": the sentinel is deliberately not NULL, because an old row and a stalled VAD want opposite conclusions and this is precisely the "absence stores as NULL, not 0" rule seen from the other side.

**Delivery instrumentation (schema v7, firmware v2.9.6+).** Underruns are rare and binary; these measure the *margin* on every stream so degradation is visible before it's audible. Device-reported in `playback_stats`: `min_depth` (fewest periods left in the device buffer mid-stream — the headline number), `prime_wait_ms`, `recv_span_ms` (first→last frame arrival; longer than the audio duration means delivery was slower than realtime), `max_gap_ms`, `bytes_recv`. Controller-measured: `send_ms`, `delivery_ms` (first frame sent → device's `playback_stats` arrival), `eq_ms`. **`send_ms` is a socket-write time and completes near-instantly however slow the link is — never read it as delivery; that mistake cost a whole investigation on 2026-07-20.** `device_metrics` gained link context (`link_speed_last/min`, `wifi_freq_last`, `wifi_bssid_last`, tx/rx byte and error sums) — band and BSSID matter because one SSID spanning 2.4/5GHz lets a device silently re-associate to a much slower radio. `event_loop_lag_monitor` tracks controller-side stalls (peak on `/api/system/status` as `loop_lag_peak_ms`); anything blocking the loop also delays speaker frames. **It read 0 under the add-on for months (#306)**: `em_start.py` execs `em_controller.py`, so the running module is `__main__`, and a reader doing `import em_controller` gets a SECOND module object whose globals are all defaults. The peak now lives in `em_state` with the rest of the process-wide state, and `tests/test_loop_lag_reader.py` fails if any module imports `em_controller` by name. The underrun count arrives asynchronously — the device reports `playback_stats` (periods + underruns) once per completed speaker stream, and the controller attaches it to `device.last_turn_id` (consumed on use so an announcement's report can't overwrite a turn's stats; NULL underruns = never reported, e.g. pre-v2.9 firmware). Two hourly rollup tables ride alongside: `wake_counters` (near-miss counts/max score, flushed through the existing 2s-rate-limited near-miss path; plus non-turn underruns) and `device_metrics` (CPU/RAM/storage/RSSI sums+extremes upserted per ~30s device stats report — averages computed at read). `Device.turn_history` is hydrated from `turns` on connect, so the dashboard Activity tab survives restarts. Read APIs: `/api/devices/{id}/turns` (raw, `limit`/`since`) and `/api/devices/{id}/activity?days=N` (per-day aggregates, per-wake-model rollups, counters, metrics — plot-ready). Keep instrumentation at this cost class: one insert per turn, one upsert per 30s/2s — nothing per audio frame. The v7 device counters honour this: per-period work is one `len(chan)` compare plus one `time.Now()` on a single-writer path (no locks, no allocation, no logging), all of it emitted on the *existing* `playback_stats` message. `wpa_cli` is the one exception that costs a process spawn, so `linkInfo()` caches it for 2 minutes rather than running per stats tick.

**Control-plane RTT (schema v9/v10).** The RF layer is OPAQUE on this hardware and its counters are worthless: the MTK driver leaves retry/discard/missed-beacon at zero in `/proc/net/wireless` whatever the link is doing, reports `NOISE=9999`, and there is no `iw` binary — so `tx_errors`/`tx_dropped`/`rx_crc` are STRUCTURALLY zero and `get_device_metrics` deliberately does not surface them (a zero there reads as "healthy link" and is not). RTT is the latency signal that works: the controller stamps each control-plane `ping` with a sequence id (every `PING_INTERVAL_SEC`=5s), the device echoes it, and RTT is computed against one monotonic clock — the device never stamps its own, because Echos boot with bogus clocks pre-NTP. Unsolicited keepalive pongs carry no id and are ignored rather than paired with whatever ping is outstanding. Samples aggregate in memory (`Device.record_rtt`/`drain_rtt`) and flush on the existing ~30s stats report, so the DB cost is unchanged; note this means **adding an RTT field needs `drain_rtt` updated as well as `record_device_stats`** — the relay guard in `tests/test_db_instrumentation.py` covers both sources. Excursions (≥`RTT_EXCURSION_MS`=200) are split by whether the device was busy at SEND time, and `rtt_samples_idle` is the denominator that makes the split meaningful: without it "every excursion was idle" is vacuous, since almost every sample is idle. Read API exposes per-state RATES, never raw counts. **ROOT-CAUSED 2026-08-11 (#139): the link is fast and LOSSY, and the
excursions are TCP retransmission delays rather than latency.** ICMP from the
device to the controller measures p50 5.5ms / max 16.8ms with **zero** samples
over 200ms, in the same 240s window that the app RTT threw 13 excursions up to
1356ms. What ICMP does show is **4.6-7.1% packet loss**, and `ss -tin` on the
device sockets shows the consequence: 4308 retransmissions on one socket,
14.4% of its bytes retransmitted, TCP's smoothed RTT reading 84-119ms against
the real 6ms, and **RTO driven to 500-800ms**. That is where the excursions
come from, and they cluster accordingly (400-700ms and 1000-1400ms).

Three things follow, and the third is the one that bites:
- **RSSI does not order the results.** Main Bedroom threw 15.7% excursions at
  **−38dBm / 150Mbps**; Lounge has the worst signal of the original three
  (−71dBm) and the fewest excursions. Nor does load — six connected devices
  produced a *lower* aggregate rate than three.
- **The measurement has to be driven from the device.** These Dots drop all
  unsolicited inbound: 1270/1270 ICMP lost over 22 minutes, and a TCP SYN to a
  closed port gets no RST either. Ping *out* from the Dot instead.
- **WebSocket rides TCP, and TCP is ordered**, so one lost segment blocks
  everything behind it. This is what turns a 6ms link into 1.4s application
  stalls — a measured 1373ms gap before a turn's first audio frame, and a
  1466ms gap mid-playback that drained the device buffer to `min_depth=0`.
  The device is not at fault in either: `[mic] clock: stalls=0` throughout.

The architectural response is #140 (assume 5-10% loss and 1-2s outages;
`tc netem` test mode).

**Most of that loss was the BLE scan** (2026-09-23, `device/CLAUDE.md`, "The
LE scan costs the WiFi link") — which is also why RSSI never ordered the
results. The scan now yields while the link carries anything that cannot
wait. For what remains, both ends run **thin-stream TCP**
(`TCP_THIN_LINEAR_TIMEOUTS`: a connection with under four segments in flight
retransmits on a linear timer for six retries instead of doubling), set per
socket by `em_tcp.tune` in `_route` and by the device's dialer
(`internal/client/tcptune.go`). HA OS already sets it host-wide; a plain Docker
host and the Echo's kernel do not. And the keepalive timeout went 10s → 30s
(`WS_PING_TIMEOUT_S`): the overnight `1011 keepalive ping timeout` closes were
live devices whose retransmits outlasted 10s.

**Link loss is now measured where it happens: TCP's own retransmit counters
(schema v26).** The RF counters are structurally zero and RTT is a symptom, so
the cause went unseen for months. `Device.drain_tcp` reads `TCP_INFO` off the
controller's control and data sockets each stats report — segments and
retransmits, so DOWNLINK loss is a rate (`tcp_down_retrans_pct`) — and the
device reports its own retransmits (`tcpUpRetrans`) as UPLINK loss. FireOS 5's
kernel predates `tcpi_segs_out`, so uplink is a count there, with segments only
where the kernel fills them. Both sides take deltas per connection and treat a
first sighting as a baseline (`em_tcp.LossWindow`, `client.LinkLoss`), so a
reconnect cannot read as a burst; and every column is NULLABLE, because a window
nothing measured is not a clean link. Exposed by `get_device_metrics` and the
support bundle.

**On the Status tab the Link tile is graded on that loss, not on signal
strength** (`em_tcp.MinuteStrip` → `linkQuality` in `/api/devices`): Good below
1%, Poor from 5%, over the last 10 minutes, with a 30-block strip of loss per
minute under the tile row, and grey for a minute nothing measured. RSSI had
headlined "healthy" on the worst link measured (VVV, full bars at −43dBm, 66%
AP resends); the signal bars stay beside the verdict, where "Poor with full
bars" reads as interference rather than distance. **Known gap, parked by Wil
2026-09-23:** raw loss is not user experience. At idle the scan runs and loss is
high while turns (scan yielded) are clean, so the strip reads worse than anyone
hears. The intended replacement grades turns on responsiveness, smoothness and
listening, and calibrates network readings against them; see JOURNAL
2026-09-23. **Do not attribute recording artefacts to this** — TCP
does not lose data, so a stall delivers late, never never, and cannot punch
holes in a saved utterance. That mistake was made and corrected on the day.

**Utterance recordings (schema v12).** Opt-in per device via `saveUtterances` (Config → Microphones): the mic audio streamed to HA for a turn is kept as a 16kHz mono WAV in `recordings/` beside the DB, playable and downloadable from each turn's row in the Activity tab (`GET /api/devices/{id}/turns/{turn}/audio`). Lets you hear what STT heard instead of inferring it from a bad transcript. Buffered in `_stream_mic_audio` **below the denoiser**, so the file is byte-for-byte the ESPHome wire payload — it first shipped tapped pre-NS, which answered "how good is the mic" but could not answer "why was the transcript wrong" on any device with `nsAsr` on, and that is the question people actually ask. **Keep the tap below NS**; if a raw comparison is ever wanted it belongs as a *second* file, not by moving this one. Capped at `MAX_UTTERANCE_BYTES` (30s), written in `_persist_turn` because the filename is keyed on the turn's rowid. Retention is a hard per-device **file count** (`em_recordings.KEEP_PER_DEVICE`=10) — much shorter than `TURN_RETENTION`, so **a non-NULL `audio_file` on an older row is a claim to check, not to trust**; every reader goes through `em_recordings.resolve`, which also re-checks that the file belongs to the device in the URL (the endpoint takes both from the path) and treats a missing file as an ordinary 404. Default OFF and it should stay that way: this setting writes recognisable speech to disk. `db.delete_device` unlinks a device's recordings explicitly — nothing cascades to the filesystem. Note the dashboard fetches the WAV via `API.blob` rather than an `<a href>`: sessions are Bearer-header-only, no cookie is ever set, so browser-initiated requests would 401.

**Wake-word sample capture (schema v29).** Separate opt-in via `wakeClipCapture` and `wakeClipMinScore` in Config → Wake word. `handle_data` keeps a 3s in-memory pre-roll only while enabled; `wake_word_listener` starts a clip on the first trusted controller score above the floor, and the control path also starts one for on-device crossings, **but only while that Echo is streaming** (`listen_view.streams`). Private-session `0x07` audio never feeds the pre-roll, and the pre-roll resets on session close and on any `owwOnDevice` change: the ring has no timestamps, so fed only by sessions it holds the PREVIOUS session's tail, and the first version saved exactly that as wake audio (reproduced in the #696 review: 42,240 bytes, all stale, none from the wake). A candidate collects 1.25s post-roll; a trigger collects 0.5s and is untrimmed, because the clip has to retain the roughly 2s model input that produced the crossing and a device-reported crossing can arrive ahead of its audio (#1375) — both capped at 5s total. `em_wake_samples` then writes a WAV and `wake_samples` stores its review metadata. A real trigger is always retained even below the floor; rising-edge gating prevents one sustained score from opening repeated clips. Admin-only Activity routes play, label, download and delete clips. Keep 50 per device; disabling capture clears the in-memory buffer, device deletion removes the files, and the controller never writes audio continuously. This dataset is operator-labelled only — it does not feed training automatically. Both wake samples and `saveUtterances` contain speech, so keep both opt-in and the sample APIs admin-only.

## The emOS console password

`consolePassword` (Config → Advanced → USB console) puts a prompt in front of
the USB serial console's root shell on emOS. FireOS is unaffected — adbd
honours `ro.adb.secure` and is already better than this.

**A nod to security, not Fort Knox**, and it should not be hardened later into
something more complicated for a threat it was never meant to address: the
record lives on `/data`, so anyone holding the device deletes it from TWRP.

**Provisioning DELETES the record, and that follows from the line above rather
than contradicting it.** The record survives a boot-partition write, so a
device re-provisioned — or moved from somebody else's EchoMuse — arrives still
carrying the previous operator's password, and emOS's init puts it in front of
the console. The new owner, holding the device and its cable, is locked out by
somebody who has neither. Since the threat model already excludes physical
access and the wizard is executing in TWRP with `/data` mounted, it is one
command from doing this anyway; what the hash protects is the PASSWORD, and
that argument is untouched by removing the record from hardware being handed
on. Safe because `em_controller` pushes the whole effective config on every
connect rather than only on change, so it comes back by itself — and the push
carries the real record, not `for_display`'s `__unchanged__` sentinel, which
is applied in the API read path only. Were that ever to change, the device
would write an unparseable record, which reads as NO password: a silent
failure, not a loud one.

It also unbroke the emOS wizard, which drives the serial console at two steps
and had no way past a prompt — see the emOS flow's rules below.

**The hash therefore does not protect the device. It protects the PASSWORD**,
which the owner has probably reused somewhere that matters — someone who dumps
`/data` should get work to do rather than a credential. So `em_console_pw`
hashes BEFORE the value is stored or pushed, and plaintext exists only in the
browser and the request body. Salted SHA-256, iterated, because the other half
of the comparison runs in emOS's init, a static C binary that cannot link a
crypto library; the count rides the record (`<iterations>:<salt>:<hash>`) so
raising it later strands nobody. Measured at **0.32s** on the Echo's own A53.

`emos/init/pwcheck.c` includes `init.c` whole and drives the real functions, so
the two implementations are compared rather than assumed — verified matching at
1, 2, 3 and 100,000 rounds, on x86 and on the device. A drift here refuses a
password the dashboard just set, and nothing else in either tree would notice.

Four rules, each of which fails the safe way round:

- **Reads return a sentinel, writes resolve it.** Sentinel means unchanged,
  empty means remove, anything else is new plaintext to hash. That is what lets
  a client read-modify-write the config without the record ever being disclosed
  to it. Removal is an explicit button, not "clear the box and save", so an
  accidental clear cannot silently unlock the fleet.
- **An unparseable record means NO password**, at both ends. Refusing every
  login on the strength of a corrupt string locks the owner out with nothing to
  type, and the file is all that stands between them and a device they own.
- **The control is disabled only when every device has POSITIVELY reported
  Android.** An empty `fleet_base_os` means nothing has ever said, which is not
  the same answer — the same field takes opposite defaults in its two readers,
  because absence must keep today's behaviour for payload gating and must not
  hide a setting from someone configuring their first emOS device.
- **The record is redacted from support bundles twice**: by key name in
  `redact_config`, and by shape in the log sanitiser (`_PW_RECORD`). The second
  was added because the first works on KEY NAMES and a record quoted in a log
  line has no key attached — found by the test that asserts no part of a record
  survives a whole serialised bundle, which is the only kind that catches a leak
  nobody predicted.

`base_os` is persisted for this (schema v21). It rides the register message and
used to live only on the live `Device`, which answers "what is THIS device" —
all payload gating ever needs. "What is the fleet" is a question about devices
that are mostly offline.

## Support bundles (`em_support.py`)

`GET /api/support/bundle` (admin) produces one JSON file for attaching to a
public issue — built because remote diagnosis was costing days per round trip
(#62 could not be answered without knowing which entity a user's pause reached).

**It is an ALLOWLIST and must stay one.** Fields are named individually, so a
new database column is excluded until someone deliberately adds it: the
failure mode is that support loses a field, never that user data reaches a
public issue. A denylist gets this wrong once and it is unrecoverable.

**`controller.log_levels` is the levels IN FORCE, read from the loggers**
(#797, @forming), never the `LOG_LEVELS` string: a pair naming a logger that
does not exist is dropped with a warning, and `DEBUG` sets the global level
underneath whatever was asked for. Only loggers with a level of their own are
listed, plus the root. It is there because a thin log tail is otherwise
ambiguous between "nothing happened" and "it was not being logged".

Three rules, enforced by `tests/test_support.py`, which asserts secret values
appear **nowhere in the serialised output** rather than checking field-by-field
— a leak through a log line or nested config is the one nobody predicts:

1. **No speech, and no opt-in for it.** `stt_text` and recordings are out.
   `build()` must not grow a `transcripts` parameter; a test asserts that,
   because a flag is a thing people tick.
2. **No user-authored free text.** Device labels routinely contain names
   ("Bedroom - Sam"), so they are replaced with positional pseudonyms.
3. **No network identifiers.** SSID, BSSID and IP are excluded — an SSID is
   geolocatable from public wardriving databases.
4. **No account names.** Dashboard logins reach a bundle through ordinary log
   prose — `Shell session opened by wil` — which is not quoted, not a URL and
   has no identifier shape, so every other rule passed it through (found by
   Wil in a real bundle, 2026-08-02). The names come from the **user table**,
   never a pattern, and are replaced longest-first: with `wil` and
   `wilbowes`, the short one first leaves `<admin>bowes`. A name becomes its
   **role** (`<admin>`), not a positional alias — this is a single-operator
   system, so `user-1` would be one-to-one with a real person, and the role
   is the diagnostic content anyway. The role is validated before it is
   published; it comes from a database column. This is also why the
   controller's own stats report **sizes and never paths** — a data directory
   is `/home/<name>/…` on a bare-metal install.

**Controller CPU is reported over 1m/5m/1h, not just a lifetime average**
(`em_support.CpuHistory`), because a lifetime figure cannot tell a controller
busy *now* from one that was busy for an hour this morning, and those want
opposite investigations. Percent of ONE core, as `top` reports it — over 100%
is a real reading, not a bug. Sampled on the **existing** event-loop lag
ticker (one `os.times()` per 30s, ring bounded to the longest window); do not
give it a task of its own. A window with less than half its span of history
is **omitted rather than extrapolated** — 40s of data reported as `cpu_pct_1h`
is a wrong answer, a missing key is visibly missing.

**An allowlist naming a key nothing produces fails silently and still looks
careful.** `_METRIC_FIELDS` listed the `device_metrics` *column* names while
`db.get_device_metrics` resolves its sums into averages at read, so every
bundle shipped with no device CPU or memory figure at all — most of the
reason to include metrics. Two guards now: `test_metric_fields_match_what_the
_reader_returns` diffs the allowlist against the reader's own source, and a
deploy-shape test pins that the handler attaches `device_id` to each metrics
row (the reader does not, so the fleet's hours pooled into one anonymous
list). Both were verified by reintroducing the bug.

Log lines are **sanitised, never passed through**: quoted strings and URLs are
replaced, and lines from transcript-bearing sources (`STT result`, `text=`,
`Utterance saved`) are dropped whole rather than edited, since partially
redacting a line that quotes a transcript is a bet on a regex. Order matters —
quotes are substituted before URLs, or the URL pattern eats the closing quote
and leaves the line malformed.

**Two log sources, and the distinction is load-bearing** (bundle `format` 2).
`controller_log_tail` is the controller's OWN log, held in a bounded
in-memory ring (`em_support.LogRing`, installed by `em_controller` at
`basicConfig` time); `device_log_tail` is the relayed per-device
`device_logs` table. Until 2026-08-02 only the second existed and it was
named as if it were the first — so every line that would have explained #62
(media state pushed to HA, the ESPHome command flow, barge-in decisions) was
in neither, because it goes to stdout. **A bundle that cannot answer the
issue it was built for is the failure mode to watch for here**, not a
missing field.

Both are sized against measurement, not intuition:
- The ring **drops `aiohttp.access`** (65% of a measured 38 lines/min — the
  dashboard polling itself) and holds 2000 lines, covering a couple of
  hours. At 600 lines including access logs it covered sixteen minutes: a
  ring that reliably contains everything except the event someone opened a
  bundle to report.
- Device lines are **thinned, not truncated**: `[mem]` heap dumps were 89% of
  that table and 87% of a real bundle's tail. `thin_noise` keeps the newest
  three per device and drops the rest — kept rather than dropped outright
  because goroutine count is recorded nowhere else, so a leak hunt would
  lose its only source. Measured effect: 339 lines of which 35 were evidence
  became 195 lines of which 179 are.

Serials ARE included: nothing correlates without them, and they identify the
user's own hardware to them. User-facing contract: `docs/support-bundle.md`.

## OTA update system

**When an update fails, the device explains itself.** `start_server.sh` logs
its decisions to `/tmp/server.log`, which is RAM-backed — so the power cycle
used to recover a device that never came back wipes exactly the lines that
would explain it (2026-08-01, still unexplained as a direct result). The
supervisor therefore ALSO writes its own decisions — boot slot, start, exit
with runtime and code, each fast-exit, the rollback, and **why it is exiting**
— to `/data/local/etc/echomuse/supervisor.log` (`em_api.SUPERVISOR_LOG`; a
test pins the two paths together). Bounded at 64KB with the trim **before**
the append, so a crash-loop cannot outrun it. Timestamps are seconds since
boot, not wall clock, for the usual reason. The controller cannot fetch it at
failure time — the device being gone IS the failure — so both failure paths
record that an explanation is owed and the next successful connect collects
it into the device's log events. Takes effect on the next device reboot after
the script syncs.

**A kernel crash on emOS is collected the same way** (`em_crashlog`,
`em_reconcile._collect_crash_log`, 2026-09-17). emOS init copies the ram console to
`/data/emos/last_kmsg.prev` on every boot, and nothing read it — a crash was
found only if someone opened a USB console before the next reboot. On connect,
before the reconcile debounce, the controller md5s that copy and compares it
with `last_kmsg.prev.seen` on the device; a new copy is read, and if the boot
did not end cleanly an excerpt becomes an `error` log event from `kernel`,
which is how it reaches support bundles. Three rules: **clean is positive
evidence** — `reboot: Restarting system` or `reboot: Power down` — because
MediaTek prints a `Call trace:` on every restart and a crash need not leave a
panic line (C95's recursed in its own printk until reset); the crash markers
only anchor the excerpt, with the tail as the fallback. **The marker is written
after a complete read**, so a dropped session retries on the next connect.
**Lines naming an SSID are dropped and addresses masked** before storage, since
the WLAN driver logs association. `messages.last` is not used: init writes it
only on an orderly shutdown, so it never exists after a crash.


The device runs an A/B slot binary system:
- `/data/local/bin/server` is a symlink to either `server_a` or `server_b`
- `start_server.sh` counts fast exits (< 15s runtime); after 3 consecutive failures it flips the symlink to the other slot and exits, letting Android init restart with the fallback binary

OTA is triggered from the dashboard — the controller pushes the new binary via the `/shell` WebSocket.

**Updates are SERIALISED across the whole controller, and the queue is
bounded.** Three concurrent OTAs stalled the event loop for 11.1 seconds
(measured 2026-09-02 updating three devices to v2.14.0, in the `[loop] event
loop stalled` warnings — the reliable source, since the reported peak reads 0
under the add-on, #306). That loop sends speaker periods and LED frames, so a
device answering someone pays for a device being updated.
`em_ota.in_progress` could never have prevented it: it stops ONE device
being updated twice and says nothing about two at once. So `em_ota.queue` is
global and both entry points go through it — the fleet deploy and a
hand-clicked single update collide identically, and only the first was ever
going to be noticed.

- **Wake word asset installs take the same lock** (`em_oww_sync.sync`, 2026-09-22). Every device carries the full asset set whatever its mode, so an upgrade that adds an asset has the whole fleet reconnect and push at once — ~14MB each for a device on the controller's wake word that never had the runtime, which is most of an existing fleet. Same transport, same stall; same queue, same `em_ota.MAX_HOLD_S` cap. A test pins that only the wrapper reaches `em_oww_sync._sync_locked`.
- **The binary is fetched inside the lock**, so a queued device holds nothing
  but its place in line, and the lock is released in a `finally` — an update
  that raises would otherwise hold it for the life of the process and no
  device could be updated again without a restart.
- **A failure does not stop the queue.** Mark it, carry on, report at the end:
  one device that will not come back must not strand a fleet update behind it.
- **`em_ota.MAX_HOLD_S` (300s) caps the hold**, because serialising turns a
  device-local stall into a fleet-wide one. Every `recv` in
  `em_shell.stream_file` is `wait_for`-bounded but `await ws.send(line)` in
  the base64 loop is not, and a device that stops reading applies backpressure
  and can hang there. `em_ota.run_update` is a thin wrapper around
  `em_ota._run_update_locked` so the whole of the update sits under one timeout.
- **Queued is reported separately from in-progress** (`update_queued`), and
  rendered as "queued": a device that has been started and not yet touched is
  not having a transfer, and claiming otherwise is the same failure as any
  control that appears to work.

**Every payload reconciles on OTA or on a click, and nothing reconciles on
CONNECT — which is the wrong trigger and is why devices drift.**
`em_payloads.sync_start_script` and `em_payloads.sync_debloat` run inside `em_ota._run_update_locked` and
from the Maintenance button; `em_oww_sync.reconcile` does run on connect but
returns early unless `owwOnDevice` is on, and then checks only the SELECTED
classifier. So a device can sit for weeks missing three of the four stock wake
words — measured on Office 2026-09-02, provisioned 17 Aug with `hey_jarvis`
alone — while every panel reports it healthy. A device arriving is exactly the
moment we know what it has. Wil's call, same day: reconcile all three payloads
on connect, debounced per device.

**The shell lock is released by its OWNER, never by whoever happens to be cleaning up.** `Lock.locked()` answers "is anyone holding this", not "am I", and both cleanup paths used it as though it meant the second — so a caller that merely timed out WAITING ran the same cleanup as one that held the lock, closing the websocket and releasing the lock belonging to a transfer still using them. `em_shell.owners` records the task, and every cleanup path is gated on being it. Seen end to end on EFF 2026-09-04: a debloat push hung 108s, the wake word reconcile behind it timed out and released the debloat's lock, and the slot detect that followed died with `Lock is not acquired` and returned `""` — surfacing to the operator as "could not determine active slot", three steps from anything to do with locking.

**A transfer probes that the destination DIRECTORY exists before sending.** The heredoc writes with `>`, so a write into a directory that is not there fails, the trailing `echo TRANSFER_OK` never runs, and the transfer waits out its whole 120s timeout holding the device's shell lock. The probe rides the round trip that already detects the base64 decoder and the md5 tool, so it costs nothing, and it is checked BEFORE the decoder because "nowhere to put the file" is the more specific answer. The case that found it: the debloat payload targets Magisk's `/sbin/.core` overlay, which a device without Magisk has no daemon to create.

**Android-only payloads are gated on `Device.android_userspace`** (`em_platform`, pure and tested), which is False only for a device that has POSITIVELY reported `base_os: emos`. Old firmware, a device that has not registered, and any unrecognised value all keep today's behaviour — the two ways of being wrong are not equal. `_post_debloat` refuses server-side rather than relying on the greyed-out control, since it is a plain POST with a session token; the endpoint and the dashboard read the same derived `androidUserspace` so they cannot disagree. **All THREE call sites must check, and for a while only two did.** `em_reconcile.on_connect` gates on `android_userspace` and `_post_debloat` refuses `not_android`, but the OTA path in `em_ota._run_update_locked` called `em_payloads.sync_debloat` unconditionally until #480. Found in the field 2026-09-07 on EFF's first OTA after it moved to emOS: the transfer targeted `/sbin/.core/img/.core/service.d/` on a device with no Magisk daemon to have created it. It cost only a wasted shell round trip because the destination-directory probe above caught it — **the probe is the backstop, not the gate**, and without it this is the 240s stall measured on the same device on 2026-09-04. `tests/test_deploy.py` now asserts per call site rather than by counting, so a fourth has to answer too.

Worth noting HOW it was missed, because this exact line was already documented as special: the reconcile debounce does NOT cover it either — `em_payloads.sync_debloat` is called directly inside `em_ota._run_update_locked`, so every OTA pushes it regardless of the stamp. Somebody reasoned about one guard this call site bypasses and stopped there. **A call site documented as an exception to one rule is worth checking against every rule its siblings follow.**

`em_payloads.sync_start_script` beside it is deliberately NOT gated: emOS runs that same script — its init supervises `/system/bin/sh /data/local/bin/start_server.sh` (`emos/init/init.c`) because the script owns the A/B slot symlink and the fast-exit backoff, which both bases need. Gating it by symmetry would strand every emOS device on whatever script it was provisioned with.

**md5 decides whether a transfer succeeded, not the shell's exit status.**
`TRANSFER_OK` only ever proved that the base64 decode pipeline and `chmod`
exited 0 — never that the bytes on the device match the bytes sent. Bytes
therefore land in `{dest}.part` and are renamed only on an md5 match
(`em_shell.stream_file`), the same discipline the asset path has always
had. **The point is the ordering, not the error message**: a corrupt binary
and a genuinely broken one produce the *same* observable — three fast exits,
a symlink flip, a device back on its old version — so an unverified transfer
costs a reboot and a rollback to arrive at the same place with less
information, and the mismatch must be caught while the device is still
running happily on its current slot. A failed verification must never reach
the `ln -sf`; `tests/test_deploy.py` pins that ordering.

**A transfer must never delete its destination before sending.** For firmware
the destination IS the rollback slot, so an opening `rm -f {dest}` meant every
failed OTA left a good active slot beside an empty partner — and a later
crash-loop then flips the symlink onto nothing. It also contradicted the
message the user was shown, which promised the slot was left untouched. The
`.part` discipline protects `dest` from a *corrupt* transfer; it cannot
protect it from being removed before the transfer starts (#121).

**A failed transfer names the STAGE it reached** (`TransferResult`, truthy so
existing call sites are unchanged). One message covered five outcomes, and the
two furthest apart — "arrived corrupt" and "no byte was ever sent" — read
identically; #121 was the second reported in the language of the first, three
Dots failing 15s after starting, which is far too fast to have attempted 10MB.
Note a device shell that answers nothing must report as a **link** problem,
never as "no base64 decoder": one is worth retrying, the other is a property
of the device that retrying cannot change.

Three things not to undo:
- Verification rides the **same shell session** as the transfer, and the md5
  tool is detected alongside the base64 decoder in the round trip that was
  already happening — so it costs a round trip on an open socket, not a
  session.
- **No `cut`.** `md5sum` prints `<hash>  <path>`, and the branch where
  busybox is absent is exactly the branch where `busybox cut` is absent too.
  A `case` glob needs no external tool.
- `require_verify` separates "no md5 tool on this device" from "md5 did not
  match". Callers default to accepting the former with a warning — their
  prior behaviour, and the base64 detection already treats a busybox-less
  device as a contemplated state. **Firmware passes True and refuses**, being
  the payload we are about to boot.

Free space is checked before anything is written, via
`em_oww_assets.parse_free_mb` — never an awk field index, for the busybox
line-wrap reason documented in the asset section. An unreadable `df` reads as
**carry on**: it is not evidence of a full disk, and refusing on it would
block updates on any device whose `df` we have not seen. Note binary growth
is not a plausible cause of a space failure here — v2.9.8 is 10.1MB and
v2.10.0 is 10.3MB.

**Installing the version a device already runs is refused, and the guard that
existed could not fire.** `_post_deploy_all` has skipped `already_current`
since it was written — but gated on `not upload_token`, and it labelled every
uploaded binary `local-<timestamp>` instead of reading the version out of it.
So an upload always looked like a version no device had ever run, and a fleet
deploy would have re-flashed the whole fleet with exactly what it was already
running. `_post_device_update` checked nothing at all on either path. The case
most likely to happen by accident — an engineering build pushed by hand,
twice — was the one case nothing guarded, and it took a person doing it
(2026-09-03) to find that.

Both endpoints now read the binary's own version via
`em_ota.extract_binary_version`. Three rules:

- **The single-device path REFUSES** (`already_running`) rather than skipping
  silently: someone pressed a button, and a no-op reported as success is how
  they press it again. The fleet path keeps skipping, which is what a fleet
  operation should do.
- **`force` overrides both and is not optional.** Writing the same version
  again is how a corrupt slot is repaired, so this must never become a wall
  between an operator and their own device.
- **The upload token is PEEKED, and popped only once the update is
  committed.** Popping first meant a refusal consumed the binary, so acting on
  the advice the refusal had just given cost an 11MB re-upload.

`/api/releases/upload` returns the extracted version so the dashboard can warn
at the point of deciding rather than after the operator has committed; it
sends `force` when they say yes. That check is a convenience — the server
refuses either way.

**The release binary is cached on disk** (`em_firmware.py`, `firmware/` beside
the DB). `em_releases.download` used to re-download the whole ~10MB asset per call, so
a fleet update pulled it once per device and the provisioning wizard again per
device set up; a published tag never changes what it points at. Two rules, both
of which read as over-caution until they are not:

- **md5 decides a hit, not the file existing.** A truncated download leaves a
  file of plausible size, and the OTA's device-side verification *cannot* catch
  it — that check confirms the device received what the controller SENT, so a
  corrupt entry verifies perfectly all the way onto the device, where a corrupt
  binary and a genuinely broken one produce the same observable (three fast
  exits, a rollback).
- **A cache failure is never an update failure.** Every path degrades to "use
  the bytes we already have". This is the *opposite* of the DB-backup-before-
  migration rule, deliberately: there refusing is the safe action, here it
  costs the user the thing they asked for and protects nothing.

Note `Path.with_suffix` is unusable for these names and the first version used
it: a tag contains dots, so pathlib reads `server-v2.11.0` as stem
`server-v2.11` with suffix `.0`, and `with_suffix(".md5")` silently writes a
digest filename that never matches its payload — every read a miss, the cache
doing nothing, and nothing saying so.

**New firmware is on trial until the Echo comes back on it** (2027-01-02, D144).
The rollback counted fast exits only, so firmware that ran and could not reach
its controller stayed for good. At home that is a cable; for an Echo living in
another house (Wil, 2026-12-30: updates included, nobody there can plug in a
cable) it is a visit. emOS images had a trial already. The controller confirms
over the shell rather than the firmware confirming itself, because that also
proves the next update can be sent, and because a rollback to firmware that
predates the trial could not confirm itself. Three starts also end it: firmware
that takes the whole Echo down never lasts the ten minutes. The start script is
replaced by rename and its running copy is the old one, so the first update
after an Echo receives this script is not protected until the Echo restarts.

**Files go in acknowledged pieces** (2027-01-02, D144, D133). The first update
over the relay, from a phone hotspot, sent 15MB as one heredoc: 20MB queued in
front of the keepalive ping, which timed out 51 s in and closed the link (1011).
A fixed rate under the relay's 512 KB/s was the first idea and was dropped: a
slow uplink stalls below any rate chosen, and a home link would be held to it.
One 128KB piece outstanding follows the link instead. It also gives a stopped
link a one-minute limit, so the 300 s cap, which needed 650 kbit/s (D133), could
go up to half an hour.

Device-side payloads the controller distributes (`start_server.sh` via `/api/provision/start_script`; the debloat pair `debloat_packages.txt`/`echomuse-debloat.sh` via `/api/provision/debloat_packages`+`debloat_script`, applied by the wizard's Debloat step — pm hide list + Magisk service.d daemon stops) live canonically in `controller/device_payloads/` and are read from disk per request — never embed copies in Python or `dashboard.jsx`. `device/scripts/start_server.sh` is a symlink into that directory. Every firmware OTA also syncs the device's `/data/local/bin/start_server.sh` against the canonical payload (`em_payloads.sync_start_script` — md5 compare, heredoc push, rename into place; takes effect on next device reboot), so script drift heals fleet-wide without a separate update path.

**All three payloads reconcile when the device CONNECTS** (`em_reconcile.on_connect`, called from the register handler). A device arriving is the one moment we know what it has, and until 2026-09-02 nothing used it: the wake word assets reconciled here but returned early unless the device scored locally and then checked only the selected classifier, while `em_payloads.sync_start_script` and `em_payloads.sync_debloat` ran **only** inside an OTA or from the Maintenance button. So a device already on the latest firmware never received a payload change at all — Office sat without three of the four stock classifiers for a fortnight with every panel calling it healthy. Four rules:

- **Sequential, never gathered.** All three talk to one device over one shell plane; concurrency contends for a single session and none of them is on the critical path of anything.
- **One failure must not skip the other two.** Unrelated payloads — a device with a stale debloat list should still get its wake word models — so each step is caught individually, not the loop.
- **Debounced per device** (`em_reconcile.DEBOUNCE_S`, 15 min), because reconnects are routine on this fleet and the payloads are not; they change when someone deploys or edits a config, which is minutes to days apart. The stamp is claimed **before** the work, so a device reconnecting mid-run cannot start a second one against the same shell plane. **A run that does not finish gives the stamp back** (#1029, 2026-10-24): `_reconcile_payloads` reports whether every step completed, and `_after_failure` either runs again at once, once, for the connection the device has since redialled on, or backdates the stamp so the next connect after `RETRY_S` (60s) retries. Before that, approving a new device cut its first push short (the approval bounces the link ~3s after connect to hand over credentials), the redial was turned away by the stamp, and 035T sat for 15 minutes with a truncated `Hey_Verona.onnx` and no wake word. `_delete_device` calls `forget_reconcile` — a re-added device is the one whose payloads are least likely to be right.
- **A silent device is not a missing file.** `em_shell.run` swallows every exception and returns `""`, so an absent md5 and a device that never answered were the same string — and the syncs read empty as out-of-date. That was harmless while they only ran mid-OTA against a shell already proven; seconds after connect the shell plane is very likely **not up yet**, so it meant a pointless push and a user-visible "out of date" event that was untrue. Both syncs now append `em_shell.OK_MARK` to the probe and return untouched without it. Same shape as `em_oww_sync.reconcile`'s "failure to LOOK is not evidence of absence".

**The wake word MODE does not gate the assets reconcile — every device carries the full set** (Wil, 2026-09-22: "either could be switched to the other mode and should be already in a state to accommodate the switch — consistency across the devices is key"). It used to return early under `owwOnDevice=off` on the grounds that such a device scores nothing and the 12.3MB runtime is irrelevant. Two things made that wrong: the speech gate's `silero_vad.onnx` is used in BOTH modes, so a controller-scoring device was left on the RMS gate; and a device that must install 14MB before it can switch mode is the "enabled it and nothing happened" this whole system exists to remove. The mode now decides one thing only, in `em_oww_assets.reconcile_action` (pure, tested): a device scoring LOCALLY whose selected classifier is missing is deaf, so it is warned about and sent its config again once repaired; any other gap is a quiet repair. **The mode itself is never changed** — no device is moved to the controller's wake word because a model is missing, and there is no opt-in for it (Wil, 2026-09-22: "the button still works regardless"); `effective_mode` takes no readiness, and an AST test fails if the reconcile ever assigns the mode. Only firmware that cannot load a runtime at all (`oww_shadow` absent) is skipped. An AST test fails if a `MODE_OFF` early return reappears. The other two payloads are md5 compares and run regardless.

**Every payload needs an update path, and `tests/test_deploy.py` enforces it** (a file in `device_payloads/` that no sync function in `em_payloads.py` names fails CI). The debloat pair had none until 2026-07-30 and every fielded device needed a manual push. `em_payloads.sync_debloat` also rides the OTA and reconciles **both** halves — the boot script by md5, and the `pm hide` list by asking the device which listed packages are still visible — because round 2 added a *package* and a script-only sync would have looked like it worked while changing nothing. It is additionally exposed as `POST /api/devices/{id}/debloat` (Updates tab → Maintenance), which is **required, not a convenience**: the OTA path cannot reach a device already on the latest firmware. Two traps in that reconcile, both of which produced confident wrong answers: match package names with `grep -qx` (whole line) — an unanchored `*package:$p*` also matches `package:$p.client` — and never treat `pm list packages -u` minus `pm list packages` as the hidden count, since it includes uninstalled packages.

`com.amazon.whad` is `PERSISTENT`: `pm disable` is ignored, **`am force-stop` is a no-op**, and `pm hide` does not stop a running instance — it stays until the next reboot, which is why the log line says so. Note RSS overstates the win ~6x (shared zygote pages): the measured recovery is ~20-35MB per device by `memUsedMb`, not the 62MB RSS suggests.

## emOS update (`em_emos_update.py`, #573)

**An emOS device is updated over the network by REBUILDING its own image**,
because the image cannot be shipped: it carries the device's kernel and DTBs.
The controller reads the running image off `mmcblk0p10` over the shell plane,
keeps its kernel, load addresses and cmdline byte for byte, swaps the ramdisk
for one built from the release's init, and writes it back. Offered per device
on the Updates tab (`emosUpdateAvailable`, decided server-side), queued behind
`em_ota.queue` like firmware, `POST /api/devices/{id}/emos_update`.

**amonet 1 and 2 take the same path**, and that is the point of rebuilding from
the running image rather than from stock: the kernel architecture and the
`emos.system=` stamp (or its absence on v1) are already inside it and are
carried across untouched. Nothing asks which amonet a device has.

`em_emos_update.run_update(io)` is the whole sequence, written against a small
`io` so it runs in `tests/test_emos_update_flow.py` against a simulated device
whose commands are executed by a REAL shell with busybox. `em_emos_ota._EmosIO` is
the real carrier and decides nothing. That test found two things no reading
would have: `dd` without `conv=notrunc`, and that not every busybox has
`base64` (Ubuntu's does not), which is why preflight probes each tool by
running it.

The gates, in order, and what each is for:

- **Preflight refuses an unconfirmed boot** (`boot.state` not 0): init is still
  deciding about the running image, and replacing it would hide the answer.
- **The image read must BE the running image** (`reference_problems`): its
  ramdisk's os-release must match what the device reports, and its stored id
  must match its contents. On OUR images a wrong id is damage, unlike a stock
  reference, where f1r30s leaves a stale one.
- **`boot-good.img` must equal the running image by md5 before anything is
  written**, and is refreshed if not. Otherwise a rollback lands on whatever
  was confirmed last, which may be two versions back.
- **The init must contain the trial mark's path** (`init_supports_trial`).
  Asked of the binary, not of the version, so a local build is judged the same
  way as a release. `MIN_TARGET` (0.10) is only for OFFERING, where there is no
  binary to ask.
- **`built_problems`**: the kernel and cmdline are identical to what was read,
  the id is new (init promotes `boot-good.img` on an id change — #573's first
  question), and the image fits the partition.
- **The write is read back after `drop_caches`.** A reply that never arrived
  (the link dropped mid-`dd`) is settled by asking the flash again, not assumed
  either way. A write that does not verify is undone from `boot-good.img` on
  the spot, while the old init is still the one running.

**The trial mark is what makes it safe unattended** (`/data/emos/update.pending`,
init from 0.10, `emos/init/trialcheck.c`). init's own rollback counts boots and
confirms at network-up, which leaves two holes when nobody is at the device: an
image with broken WiFi never reboots to be counted, and an image that gets an
address but cannot run the firmware is promoted. So the controller writes the
new image's id to the mark before flashing and removes it once the device has
re-registered on that build; until then init does not confirm, reboots at 180s,
and restores the old image after three tries (~10 min, hence `WATCH_S`). **A
controller that is down through that window costs a good update its place** —
it is rolled back and has to be retried. That was chosen over promoting an
image nobody could reach (Wil, 2026-10-02).

**Confirmation is stateless on purpose.** `em_emos_ota.status_on_connect` runs for
every emOS connect, not debounced: the mark carries the build it was written
for, so a controller that restarted mid-update still confirms. It also stores
`emos_version`/`emos_build` (schema v30) — read over the shell plane rather
than added to the register message, because the mark needs that round trip
anyway and it works on every fielded firmware.

**init says when it rolled back** (`/data/emos/rollback.last`, from 0.10:
failed id, restored id, tries). It removes the mark as it restores, so before
this the returning controller could only infer a rollback from the image an
update had left on `/data` — C95's forced rollback, 2026-10-02, came back
with nothing reported and 7MB left behind. `settle_on_connect` reads the
record, reports it and removes it; with no record (an init older than 0.10) a
pushed image and no mark is still reported, as "did not complete".

**A redial is told from a restart by kernel uptime.** The old build on a new
connection is a rollback only if the kernel has NOT been up since before the
restart was asked for; otherwise it never restarted, and the mark is left so
the trial still applies when it does.

- **2026-12-20, the boot-header read `settle_on_connect` makes (#1395) works on
  both bases:** `busybox dd if=/dev/block/mmcblk0p10 bs=2048 count=1 | busybox
  base64` returned the full block on 15LE (emOS 32-bit) and C95 (64-bit). C95
  has no `/data/emos/boot-good.img`, so a failed trial there has nothing to
  restore (init then stays up, by design).

**Run on hardware 2026-10-02**, C95 (amonet 1, 64-bit) and 15LE (amonet 2,
32-bit): 0.9 to a test build on both, partition md5 equal to the image sent
and to the promoted `boot-good.img`, confirmed 10s after network-up. Forced
failure on C95 with the controller stopped: three trial boots of ~185s, amber,
the previous image back byte-identical, 11 minutes in all. FireOS 5's own
busybox takes `dd conv=notrunc,fsync`.

**What it cannot recover** is an image that fails before init runs, which
needs TWRP and a cable. A power cut during the ~1s write lands there. The
identical-kernel check and the read-back exist to make that the only way in.

**`emos-v0.10` was tagged the same night** and is the first release the panel
offers. The rollback RECORD was added after that hardware run and went out
without one (Wil, 2026-10-02); the rollback itself was run. Exercise it with
`echo 3 > /data/emos/boot.state` and a restart on a 0.10 device: init rewrites
its own image and the controller should log the "rewrote its known-good
image" line.

**emOS has an Early Access channel too (#1018, 2026-10-23):** `emos-vX.Y-ea.N`
publishes as a GitHub prerelease, and `em_emos_update.choose_release` makes a
GA controller skip a release by the prerelease flag AND by the `-ea.N` name,
as `choose_firmware_release` does; EA and dev controllers get both, newest by
version, never list order. `version_key` orders `0.11-ea.1 < 0.11-ea.2 <
0.11`, so an EA device is offered its next EA and its GA and never an older
GA. First used for radar's init (`emos-v0.11-ea.1`). A controller sees a new
release on its hourly poll or "Check for updates".

**Radar runs the same init as biscuit's 32-bit kernel (#1017).** Init tells
the board from the product id in `/proc/idme`, as the firmware does: no third
init asset, no `emos.board=` stamp, no board choice in the wizard. Radar's
bootloader starts `boot_a` whatever the slot suffix says (amonet 2's
behaviour, #544), so init's fixed boot partition and the wizard's slot plan
hold, and every node init creates has biscuit's numbers. Radar's WiFi bring-up
adds the WMT calls its stock launcher makes (from #687, needed on NS6572);
07MU's first boot on 0.10's init, without them, associated anyway on NS6575,
so they are kept as the safe default rather than proven necessary. Radar's
LK appends `skip_initramfs`, and the build renames it in the user's own kernel
(`em_emos_build.keep_initramfs`), **checked by structure, never by kernel
hash** (one compressed stream, one occurrence, same length, verified by
decompressing): #687 pinned it to one NS6572 SHA and refused both of our
kernels. Radar's stock cmdline is 976 bytes against the 32-bit kernel's 1024,
so emOS's cmdline truncates LK's tail, `skip_initramfs` included, which is
luck and not a reason to drop the patch. A network update keeps the running
kernel byte for byte and needs none of this.

Not built yet: a manual roll-back button, emOS in the fleet "update all", and
checking the release's attestation before use (firmware does not either).
`POST /api/emos/upload` takes a locally built `emos-payload.zip`, as Local
Build does for firmware.

## Provisioning wizard (`dashboard.jsx`, `_WIZARD_STEPS`)

The WebUSB/ADB wizard that takes a stock Dot to a fielded device. Four rules,
each of which has already been broken once and each of which fails *silently*
when broken — the wizard drives hardware nobody is watching a log of.

**The failure panel carries the reason, and what it offers must be able to
help (#850, 2026-10-11).** `stepError` holds the failed step's message and the
panel shows its first paragraph (`_stepFailureReason`); command output stays
in the transcript. Until then the panel read "Click Retry first" whatever had
happened. Three consequences of the same rule:

- **FireOS step 3 asks for `f1r30s.zip`.** The flow has always read
  `/sdcard/f1r30s.zip` off the device and never uploaded it. `ensureF1r30s`
  runs ahead of `runPatchBoot`: absent, the panel shows a picker, and the
  retry checks the file against `_F1R30S_SHA256` (the build the August
  recovery tool pinned), pushes it and reads it back. A probe that did not
  run to its `_F1CHK` sentinel is not "absent". It is a separate function
  because `boot_target.test.mjs` builds `runPatchBoot` with an explicit list
  of injected names, so a new dependency inside it fails that test.
- **The restore-escrow panel needs an escrow**: `emosRef`, or `restored` (a
  session resumed after a reload, where the operator may hold the download).
  It used to show on any failure at steps 2-4, including one before the
  escrow, asking for an image "downloaded at step 3" that did not exist.
- **A registered Echo at step 1** offers keep-record or delete, shows no
  Retry (it could only stop again), and keep-record runs the step.

Found by Wil running the FireOS wizard in the 2.26.0 UAT on an Echo whose
`/sdcard` had been cleared after a stock restore.

- **The finishing reboot belongs to the LAST step, and moving the last step
  means moving the reboot.** Install EchoMuse used to be last, so it ended by
  rebooting and clearing `adb`. When the wake word asset step was appended
  after it, that step's auto-run gate (`&& adb`) was false, so it never fired
  once: no error, no log line, no button, just a wizard sitting on a step
  against a device that had already rebooted away. An auto step reached with
  no connection now marks itself failed and says why.
- **A step must never report success having achieved nothing.** A run once
  reached Configure WiFi having disabled 0 of 11 Alexa packages and hidden 0
  of 32, both steps green. Zero successes is a package manager that was not
  working, not an unusual SKU — and continuing to WiFi with the Alexa stack
  live is the outcome most worth failing loudly to prevent.
- **`pm` not being ready has TWO error shapes.** Before PackageManagerService
  is published you get the friendly `Could not access the Package Manager`;
  once it IS published but not yet initialised you get
  `NullPointerException: ... ArrayList.size() on a null object reference`
  straight out of the binder call. Matching only the first is why the retry
  path never fired. `_pmNotReady` matches both.
- **The operator may click Reconnect the instant the device appears in the
  USB picker; working out when Android is ready is the wizard's job.** adbd
  and magiskd both come up long before the framework — `su -c id` returning
  root in 0.4s says nothing about `pm`. `waitForFramework` polls
  `sys.boot_completed` *and* probes `pm path android` (the flag is necessary,
  not sufficient), budgets 10 minutes, and **throws** on timeout. No step may
  require the operator to have guessed a long enough wait.
  **The boot this step waits on is the SLOWEST one the device will ever do,
  and the number to expect is 163s.** Measured 2026-09-09 on a factory-fresh
  device straight off the amonet unlock. The unlock wipes `/data` and the
  documented path is unlock → wizard, so a post-wipe first boot is the NORMAL
  wizard experience rather than an unlucky one. Almost certainly dexopt:
  Android 5.1 is ART, PackageManagerService compiles every installed APK on a
  fresh `/data`, and the whole Amazon stack is still present because nothing
  is hidden until step 10. Nothing to optimise — the cost is paid before the
  wizard has any say in it.
  **The same device booted in 34s once provisioned**, which is the figure to
  quote to a user asking how long their Echo takes to come back.
  The ~86s this used to say is superseded rather than a middle point: it
  predates the second round of debloating and its `/data` state was never
  recorded, so it is not comparable to either number above and should not be
  read as one. Do not reconstruct a series out of the three.
  This belongs in the doc and not a code comment because the figure is what
  somebody consults to decide whether a run has HUNG. Against 86s, a real
  163s boot emitting `boot_completed=0` every 16 seconds looks hung at about
  the halfway mark — and the response to that belief is pulling the cable,
  which is the one thing this flow does not survive cleanly.

Three more rules, all learned on 2026-08-08 by pulling a cable at the wrong
moment:

- **A step that loses the device does not fail. It HANGS.** The ADB calls do
  not reject when the device goes away: `shell` waits on a stream reader that
  never produces. `running` stays true, and every control in the panel is
  gated on `!running`, so the wizard sits there looking busy with no way out
  but a page reload. A `navigator.usb` `disconnect` listener abandons the step;
  an epoch counter makes the step's own later completion a no-op. Do NOT
  replace this with a timeout on `shell`: `waitForFramework` budgets ten
  minutes and `twrp install` takes thirty seconds, so any timeout loose enough
  to be safe is useless. Note the in-flight transfer can ALSO throw first; the
  two race, so both paths take the same exit.
- **Pulling the cable powers the Dot off.** Micro-USB carries power and data,
  and `reboot recovery` is a one-shot BCB flag, so a replug is a cold boot into
  **Android** whatever phase the wizard thinks it is in. `_STEP_MODE` records
  which mode each step needs and Reconnect says so when they disagree. This is
  not cosmetic: in Android `/dev/block/other-boot` points at the unlock
  payload, so retrying Patch Boot Image there would destroy the unlock.
- **`Unknown package` is pm ANSWERING, not pm refusing.** It is an
  `IllegalArgumentException` meaning the package is not installed. Counting
  only successes made "this build lacks these packages" and "the package
  manager is broken" identical, and the advice for the second (wait and retry)
  can never fix the first, so a device on such an image could never finish the
  wizard (#91). `_pmVerdict` returns disabled / absent / rejected, and only a
  rejection stops the run. Anything unrecognised counts as rejected, because
  the cost of being wrong is continuing to WiFi with the Alexa stack live.

Two device behaviours the wizard works around rather than fixes:

- **Amazon's OOBE cannot be stopped in time.** It announces itself and spins
  an amber ring the moment the framework is up (163s on a post-unlock device
  — see the boot measurements above), and the earliest root lands is magiskd
  attaching (~74s later, measured; 64s on 2026-09-09) — so Disable Alexa is
  structurally too late, and `pm hide` in Debloat is later still and does not
  stop a running instance. The speaker is muted instead, right after the
  framework answers, with `input keyevent 25` — shell user only, no root.
  Keyevents rather than a volume API: `service call audio` needs a
  transaction number that differs per release, and
  `settings put system volume_music` is not read live by AudioService. Safe
  to leave muted — EchoMuse drives the codec and seeds `startupVolume` after
  the final reboot. **It does not reliably work.** Observed 2026-08-08: she
  talks regardless, either raising the volume back or playing on a stream
  `keyevent 25` does not address (25 adjusts whichever stream is ACTIVE).
  `dumpsys audio` while she is talking would settle which. Left in because
  turning the volume down costs nothing, but the log line says what was done,
  not what was achieved.
- **`SmartHomeWifid` cannot be killed, only stopped.** It rewrites
  `wpa_supplicant.conf`, and `kill -9` does not hold because it is an init
  service — init restarts it and the re-check finds a fresh pid. Read the
  service name out of `init.svc.*` at runtime (init's own record, so it
  survives the name differing across SKUs), `stop` it, then kill. Its
  presence is not cosmetic: a run with it running spent 9s cycling
  DISCONNECTED/SCANNING before associating, against 1s on a clean one.

### Radar (#1017, 2026-10-23)

The wizard recognises radar from its `/system` (`AEORD` / `radar_puffin`,
`_echoBoard`, `echo_board.test.mjs`), refuses it on the FireOS flow, and sends
the board with the build. `donorVerdict` skips amonet-biscuit's bootloader
fingerprint, which means nothing on radar, and keeps every FireOS 6 check on
both slots and the kernels. **The board is read off the device, never taken
from what the page says**: a DTB says `MT8163` on every board. First full run
on 07MU 2026-10-23, end to end, then a network update to `emos-v0.11-ea.1` in
39s. Restoring a radar to stock is in TWRP with the XDA sequence, except that
this TWRP marks the slot it installed to as active, so the post's flip makes
the second install hit B again: install until slot A has been written, and
finish on `_b`, the slot `boot-root.zip` patches for root.

### Donut (2026-11-10, first run on hardware 2026-11-15)

- **2026-11-10, walked the emOS flow for a donut, code only.** Before this a
  donut was refused at Connect (`_echoBoard` knew biscuit and radar), and past
  that `donorVerdict` would have refused it three ways: no amonet LK (it is
  unlocked with kaeru), a 64-bit kernel where FireOS 6 meant 32-bit, and
  `/system` lacking biscuit's MT6620 WiFi tools (its MT7668 is SDIO, brought
  up from `wlan_mt76x8_sdio*.ko`). All three are now board-aware. The
  controller side already knew the donut (`em_emos_build` cmdline recipe,
  `skip_initramfs`, `FIREOS6_BOARDS`; `em_boards` model; init's ttyGS0 major).
- **Bench run on 41C8, 2026-11-15** (back to stock first: boot_a d57017aa,
  boot_b 5e10fa26, cache and data wiped in TWRP). TWRP reports **3.7.0_9-0**
  (omni_donut); by-name is the same under `platform/bootdevice` and
  `platform/mtk-msdc.0`: boot_a p10, boot_b p11, swdl p12 (`recovery` →
  swdl), system_a p13, system_b p14, cache p15, userdata p16. `lk_a`, `lk_b`,
  `tee1`, `tee2` and `preloader` point at `/tmp/ota-decoy/*`, the real ones at
  `*_real`: the unlock's guard against an OTA, and names the wizard never
  writes. Both slots hold FireOS 6 but different builds (system_a 6.5.5.5,
  system_b 6.5.7.5); slot B was active, and the gate read it right. **No
  `bin/e2fsck` in either slot**, only `vendor/bin/fsck_msdos_mtk`: the gate
  refused before any write. emOS now carries its own (#1182), so the donut
  list no longer asks for Amazon's. `/init recovery` from the emOS console
  reaches TWRP on the donut too.
- **First full donut run, 2026-11-15** (dev controller, `emos-v0.12-ea.1`,
  which carries #1134 and #1182). Three attempts. (1) Step 1 hung silently on
  the duplicate-serial path: `AdbClient.close()` was awaited before the choice
  was shown and never returned on this TWRP; a retry got through. (2) The
  Echo reset partway through step 5's wake word push (~18 MB into the
  run's writes, official power brick, nothing logged) and booted stock
  FireOS; nothing had been written but /data. (3) Clean: flash to boot_a,
  slot set to A, `fsck_data status=0 by=/sbin/e2fsck`, /dev/stpbt, all ten
  wake word files from the on-connect reconcile within seconds, listening
  privately, HA connected. Deleting the old record made it a new device, so
  strict approval asked once. TWRP's format of /data sets **max mount count
  10** (biscuits read -1), so e2fsck runs a full check every tenth boot; a
  read-only full check of its 1.5 GB /data took 0.07 s. TWRP's toybox `dd`
  rejects `conv=fsync`. Led to: no picker, no asset step, bounded close.
- **An Echo reports `stream` from boot until its first config, and the
  controller could start a stream into it** (41C8, 2026-11-15). After a
  reboot the Echo registered with `stream` (firmware default before config),
  the controller logged "listening: unknown (streams continuously)" and began
  `_stream_listen`, which loads its model and THEN sends `mic_start`. The
  Echo reported `local` 0.9s after connecting; the load took 2.9s (no other
  Echo had the model cached), so `mic_start` reached a private Echo and sent
  nothing. With a cached model it would have landed in the window. Fixed by
  `em_listen.awaiting_report`: an `unknown` Echo is waited on, and
  `_stream_listen` re-checks before `mic_start`. The firmware's boot default
  (stream until config) is the other half: **Wil 2026-11-15, the Echo is
  inert until its first config** (device side owed, spec first).
- **`test_a_signature_is_kept_beside_its_binary_and_pruned_with_it` is flaky**
  (2026-11-15: pass, fail, pass on one checkout): `em_firmware.prune` orders by
  mtime and the test's three writes share a tick. Not yet fixed.

### The emOS flow, and what a run against real hardware found

The nine-step emOS flow ran end to end for the first time on 2026-09-06 and
failed at four different steps. Every one of those failures was in a CHECK
rather than in the thing it was checking — the writes and pushes were correct
throughout — so the rules below are all one rule seen from different angles.

- **Test whether a thing RUNS, never whether a file exists.** TWRP is already
  root and frequently has no `su`, so the flow installs a shim to let the
  shared install steps run unchanged. It was written with `#!/bin/sh` and there
  is no `/bin` in a recovery ramdisk, so it could never execute — and the guard
  was `command -v su`, which a broken shim satisfies. A failed first attempt
  therefore handed the retry a shim that was on PATH, executable and unusable,
  and the retry SKIPPED the verification that had just caught it. Step 3 went
  green and every `su` in step 4 died. The test is now `su -c "id -u"` returning
  0, unconditionally.
- **A check that cannot run must not read as a pass.** `readlink` with stderr
  discarded returns the same empty string for "the symlink is gone" and for
  "`su` is not working", and the install step logged `Cleared.` after every
  command had failed. Probes carry a sentinel (`echo _CLEARCHK`) so the two
  answers are distinguishable — the same fix `em_payloads.sync_start_script` needed for
  `em_shell.OK_MARK`, in a different file. Patch Boot Image and Pre-seed Root DB
  read their artifact back the same way (#723, @forming: `_magiskbootVerdict`
  with `_MBCHK`, `_preseedVerdict` with `_DBCHK`). **The size probe relies on
  `wc`, and that is only safe where the step runs**: TWRP on a Dot 2 is
  BusyBox 1.22.1 and prints `DB=36864` unpadded (run on VVV, 2026-10-08),
  while FireOS 5's own shell has no `wc` at all and prints `DB=` for a file
  that exists. A probe moved to another shell needs running there first. Step 1's own `lk_a` probe is one that was not (#903): it pipes through `od -An`, which TWRP 3.2.3's BusyBox 1.22.1 rejects, so on amonet 1 it reads nothing and the step falls back on the TWRP version. The emOS gate decodes the bytes in the browser and is unaffected (VVV, 2026-10-15).
- **Verify the bytes you wrote, not the block that contains them.** The flash
  step read back whole megabytes and compared against the image zero-padded to
  match, so 425,984 bytes of the PREVIOUS boot image were checked against zeros
  nobody had written. Every emOS flash failed on a write `dd` reported as
  complete. It hid because the only path ever exercised was the restore, whose
  image is the whole 16MB partition — an exact number of blocks, so the padding
  was empty and the comparison was accidentally right.
- **The recovery environment is a RAMDISK and every step must build its own.**
  The `su` shim and the `/sdcard` symlink live in `/sbin` and vanish on a
  replug — which the wizard actively invites after any failure. Steps 4 and 5
  call `prepareTwrpForInstall` themselves; it is idempotent and costs three
  round trips.
- **Nothing `getprop` returns distinguishes TWRP from Android.** Recovery
  reports `ro.build.version.release` 5.1.1 and answers every other property
  with its own values, and `boardOk` passes on `omni_biscuit` because it
  contains "biscuit" — so step 1 ran to completion against a device in
  recovery, printed "FireOS 5 confirmed", warned about an untested firmware it
  had read off the ramdisk, and rebooted recovery into recovery. The BANNER is
  the only discriminator. The real answers are on `/system`: mount
  `system_<slot>` read-only, by NAME and by slot rather than as p13, and read
  `build.prop`. That is also the partition emOS mounts at runtime for bionic
  and tinyalsa, so it is the build that actually matters.
  **The FireOS 5 check itself used TWRP's getprop until 2026-09-11**, and
  passed only because v1's TWRP 3.2.3 happens to report 5.1.1. In recovery
  the release now comes from `/system` (`readFireosBuild().release`), and an
  unknown one skips the check rather than guessing.
- **A device unlocked with amonet-biscuit v2.0.0 is refused at the connect
  step, on EVIDENCE, never on absence** (`_unlockVerdict`). v2.0.0 (R0rt1z2,
  10 Sep 2026) writes a newer preloader, LK and TrustZone, FireOS 5 does not
  boot on them, and neither does emOS, which runs the FireOS 5 kernel — so
  without this the emOS flow would escrow, build and flash an image that
  cannot boot. Any one of three signs refuses: amonet 2's LK in `lk_a`
  (`_amonetLk`, below); TWRP 3.7 or later (v2 ships 3.7.0_9-0, v1 3.2.3-0,
  and firebreak's 3.7.0_9-bboeN on v1 is the exception, never evidence); or
  Android 6+ as the release that matters. **The LK replaced a check on
  `expdb` on 2026-10-12 (#845, #846, @bboe).** v2's preloader exploit loads
  LK from `expdb` (amonet-koboreru's `LK_PART_NAME`), so an MTK image header
  (`88168858`) at its start was read as v2. But nothing clears `expdb` when
  amonet 1 is written over amonet 2, so a Dot taken v2 then v1 kept the
  payload and was refused as an unlock that "does not add up", on a correct
  amonet 1 install. Each amonet release writes its own LK to both LK slots,
  so `lk_a` says which one RUNS, where `expdb` only says v2 was once there.
  `_amonetLk` reads the first eight bytes: the MTK magic, then the image
  length from the header, `8816885824790500` (358,692) for amonet 1 and
  `88168858407b0500` (359,232) for v2.0.0. v1.0.0 and v1.1.0 ship a
  byte-identical `lk.bin` and firebreak's `v1.1.0-bboe` writes it unchanged,
  so that is the only amonet 1 value; read on VVV, C95 and a contributor's
  `v1-bboe` Dot, and v2's on 15LE (whose `expdb` starts `8816885870b20300`).
  `lk_a` is found by the kernel's GPT name ONLY at this step: under both
  amonet TWRPs the by-name `lk_a` is a decoy file in tmpfs. A probe
  that could not run yields empty strings, and empty is NOT evidence — the
  error that must not happen is refusing a working v1.1.0 device because `od`
  was missing. The absence of `boot_[ab]_amonet` is deliberately not one of
  the signs, but NOT for the reason this used to give. It said v2's installer
  does not rewrite the GPT, so an upgraded device might still carry v1's
  names. **It does rewrite it, and that is the whole of the v1-versus-v2
  partition story** (read out of `modules/main.py` and `modules/gpt.py` on
  amonet's `mt8163-biscuit` branch, 2026-09-21, and confirmed on the spare):

    - **v1 patched the table.** It renamed the real boot partitions to
      `boot_a_x` / `boot_b_x` and carved two NEW `boot_a` / `boot_b` entries
      out of the end of userdata to hold the exploit. That is why the bare
      name is the payload there and why TWRP remaps it — and why writing a
      kernel to a bare name on such a device costs the unlock.
    - **v2 undoes it**, at install step 1.2 "Undo the partition table an older
      amonet patched in": `unpatch()` renames `boot_a_x` back to `boot_a`,
      zeroes v1's two added entries, and extends userdata to the last LBA
      again. It then re-parses and raises `bad gpt` if any `_x` survived.
    - **So a correctly installed v2 device has no `_x` and its bare `boot_a`
      IS the real boot partition.** Measured on the spare (unlocked on v1,
      upgraded to v2): no `_x` and no `_amonet` anywhere, and v2's own `_real`
      aliases on `lk` and `tee` instead.

  An `_x` alias on a device claiming v2 therefore means the restore did not
  run or did not take, which is #598 — refuse it, because the bare name there
  really is the payload. `unlock_verdict.test.mjs`.
- **Before the escrow reads anything for the build, the unlock, the recovery,
  the system partitions the image depends on and every stock kernel must be
  READ and must agree on one FireOS generation** (`donorVerdict`, #619).
  amonet 2 = its LK in `lk_a` + TWRP 3.7.0 + the v2 partition layout
  + FireOS 6 (7.1, system-as-root) in BOTH system slots + 32-bit stock
  kernels; amonet 1 = its LK in `lk_a` + TWRP 3.2.3 or 3.7.0_9-bboeN + the
  v1 layout + FireOS 5 (5.1.1, root layout) in `system_a` at `mmcblk0p13` +
  a 64-bit kernel. **Which system slots must pass is one question asked the
  same way everywhere — does the image, or its way back, depend on it?** Both
  do on amonet 2 (the plan builds from either slot, and the stock image kept
  in B boots against `system_b`); only `system_a` does on amonet 1, whose image
  carries no `emos.system=` and so mounts `SYSTEM_PART_DEFAULT` (13). Any other
  slot is logged as a warning and cannot block: C95 had FireOS 6 in `system_b`
  beside a working FireOS 5 `system_a`, and refusing it would have made the
  outcome depend on a partition emOS never touches. Partitions are found by the
  kernel's GPT name (`PARTNAME` in sysfs) before TWRP's by-name map, and
  `lk_a`'s bytes are read in the browser, because amonet 1's TWRP 3.2.3 read
  expdb as unreadable through by-name + `od` when that was the partition
  checked. **An LK that is neither amonet's is refused here**, where the
  expdb check read anything without v2's header as amonet 1: a later amonet
  release needs its constant added to `_amonetLk` before the wizard accepts
  it, and the refusal writes nothing. Every file emOS runs from
  `/system` must be non-empty (`_emosSystemFiles`, pinned against `init.c`).
  #619 was amonet 2 with a FireOS 6 flash that never finished: expdb and TWRP
  said amonet 2, `boot_b` and `system_b` said FireOS 5, and every check
  passed because each looked at one thing — the builder correctly matched a
  64-bit init to the FireOS 5 kernel it was given, and amonet 2's bootloader
  boot-looped on it. **This inverts `_unlockVerdict`'s rule on purpose**:
  there, an unreadable probe is not evidence, because step 0 only chooses a
  flow and must not refuse a working device; here, before the first read that
  feeds a write, anything unreadable REFUSES (Wil, 2026-09-25: "be really
  strict about what we need, rather than assuming a certain state"). The
  kernel check reads 64KB per stock slot and applies
  `reference_kernel_arch`'s own rule, so the gate and the builder cannot
  disagree — verified against real FireOS 5 and 6 images. It checks the image
  KEPT in slot B too: a way back that cannot boot is not one.
  `donor_gate.test.mjs`.
- **`_STEP_MODE` is enforced at every step, not only on Reconnect.** It existed
  and was correct and was consulted in one place, where a mismatch logged a
  line and left Retry enabled. In Android `/dev/block/other-boot` is amonet's
  unlock payload, and `classifyBootTarget` was the only thing in front of that
  write.
- **A serial console command's completion marker must be assembled ON THE
  DEVICE.** Sending `cmd; echo __EMxxx__` puts the marker in the shell's echo
  BEFORE the command runs, so `indexOf` matches instantly and `run()` returns
  the text of its own request. `uname -a` "answered" with `uname -a; echo `,
  and the emOS check then received the text of the next command and reported
  the device was not emOS. `stty -echo` is still sent first but cannot be what
  correctness rests on: it needs `stty` present and the shell up.
- **A failed step must release the serial port.** The browser refuses to reopen
  one that is already open, no retry clears it, and it blocks terminal programs
  outside the browser too.
- **Home Assistant's ingress caps a request body far below what the controller
  accepts** (58MB). Sending the whole 16MB escrow plus the init was refused
  with a 413 that never reached the add-on at all — no controller log line, so
  nothing server-side to read. `_bootImageLength` sends the boot image rather
  than the partition: four little-endian u32s at fixed offsets, verified
  against real headers, and returning 0 (send everything) on anything it does
  not understand, because a size optimisation must never be why a build cannot
  happen.
  **The image then crosses in 512 KB pieces** (#800, `em_chunked`,
  `/api/provision/upload_chunk`): ~9MB was still over nginx's 1MB default, and
  #769 and #1001 stopped at a 413 in front of Home Assistant. The build POST
  names the upload (`reference_upload`, `init_upload`) and takes it once; the
  pieces live in memory only, for the reason nothing else here is stored. Run
  through a stock `nginx:alpine` on 2026-10-22: one 9MB POST 413, the same
  bytes in 19 pieces built.
- **The emOS flow must leave a `wpa_supplicant.conf` behind.** emOS starts the
  supplicant with `-c/data/misc/wifi/wpa_supplicant.conf` and the control
  socket comes from `ctrl_interface` INSIDE that file, so with no file there is
  no socket and every `wpa_cli` fails — including init's own `reassociate`
  nudge, which is what association depends on. The device then sits at boot
  stage 11 for ever. WiFi is configured at the END of this flow, over a console
  talking to a supplicant that must already be running, so the skeleton is
  written at step 4 while `/data` is writable and before the flash. **Never
  overwritten**: a FireOS-provisioned device's conf has real networks in it.
  It stayed hidden because the first emOS device had crossed from FireOS
  carrying a good conf on `/data`.
- **`/data` surviving the flash cuts both ways, and the console password is
  the case where it cut.** The same persistence that carries the WiFi conf
  across also carries `console.pw`, and emOS's init gates the console on it —
  so a device re-provisioned out of a fleet that had one arrived asking for a
  password, and the wizard drove that console with no login step at all. It
  sent `stty -echo` and then `uname -a` straight into the gate, both consumed
  as wrong attempts, and reported that the console **"did not answer"** —
  pointing the operator at the boot, the flash and the image, at everything
  except a login, while the device was running perfectly (2026-09-09). The
  install step now clears the record; see the console password section above
  for why deleting it is right rather than merely convenient. `run()` also
  names the gate when it times out with a prompt in the buffer, because the
  wizard is not the only way to reach a console and somebody re-flashing a
  working device on the strength of that error message is the expensive
  outcome. **Anything else that ever lands on `/data` needs this question
  asked of it**: does it belong to the DEVICE, or to the deployment that
  previously owned it?
- **The packer does not require the reference's image id to reproduce.** It is
  a SHA1 over the kernel and ramdisk, and a tool that repacks a ramdisk while
  preserving the header verbatim leaves a stale one — f1r30s does, so stock
  FireOS 5 + f1r30s was refused, which is the state `docs/rooting.md` tells
  users to be in. The round trip used to double as an integrity check on the
  escrow through that same id; it now checks the reference's **md5 on
  arrival**, which covers the whole transfer instead of two of its regions. Do
  not try to keep both in the id: "stored id does not match the regions" is
  equally true of a stale id and of a corrupted byte, so any rule tolerating
  one tolerates the other.

- **`/api/devices` returns a bare ARRAY, not `{devices: [...]}`.** The WiFi
  step read `.devices` off it, which is `undefined`, and the `|| []` made that
  an empty list on every pass — so its wait loop never examined a single device
  and always timed out on a device that had registered perfectly. THREE
  successive rewrites of the success condition were all debugging a predicate
  that was never evaluated against anything, while two other call sites in the
  same file use the response directly as an array. A shape mismatch between an
  endpoint and its caller is invisible at every layer: the fetch succeeds, the
  parse succeeds, and an empty result is indistinguishable from "nothing
  matched yet". Pinned by `tests/test_deploy.py`.
- **Success is the device REGISTERING, not connecting.** An unapproved device
  is recorded with `upsert_device_seen`, sent `{"type": "pending"}` and then
  DISCONNECTED, so it never enters `_devices` and `connected` stays false until
  somebody approves it — which the operator cannot do without closing the
  wizard. Waiting on that is a deadlock. `firmware_ver` is the signal:
  `ensure_device_token` leaves it NULL when it creates the row for the TLS
  token, and only a real registration sets it. **Nothing in the wizard's
  completion may depend on something reachable only after the wizard is
  closed.**

**The stock boot image is PRESERVED, not overwritten, and the slot it keeps is
not the one the device booted.** Until 2026-09-14 the flow escrowed and wrote
`boot$(getprop ro.boot.slot_suffix)` — which on a stock device is the slot the
stock image is in, so every provision destroyed it. That image is the build
reference for any future emOS image and the only way back to FireOS, and we ship
neither a kernel nor a userspace: once both slots hold emOS there is nothing on
the device to rebuild from.

**emOS always goes in `boot_a`, because amonet v2's bootloader on biscuit only
ever starts `boot_a` (#544).** The BCB changes `androidboot.slot_suffix` and
nothing else. Measured twice: the reporter's device, BCB B-active, ran the stock
image in `boot_a` while a marker stamped into `boot_b`'s cmdline never
appeared; and the spare on 2026-09-17, BCB B-active, booted the emOS image in
`boot_a` with `slot_suffix=_b`. kaeru hooks the slot choice and passes normal
boots straight to the stock LK's `get_boot_part()`, so the source does not
settle it — the hardware does. The earlier rule (write the slot that is not
stock) was right only when stock happened to be in B, which is why the spare
provisioned fine on 09-16 and @jthoward64's device did not.

`classifyBootSlots` reads each slot's own 512-byte header and `chooseBootSlots`
decides; both are pure, and `tests/slot_choice.test.mjs` covers them. The
target is A in every case:
- **stock in A, stock in B** — build from A, overwrite A, B keeps its stock.
- **stock only in A** — copy A to B first, through the same verified
  `_writeBootPartition`, and do not touch A unless that copy verified.
- **stock only in B** (the re-provision case) — build from B, overwrite A.
- **no stock anywhere, or no slot B to keep a copy in** — refuse.

The escrow reads the DONOR slot (`plan.donorDev`), not the slot LK reports
booting, since the suffix says nothing about which image is running. The
restore writes the escrow to A, which is what makes it boot.

- **A slot is `stock` only when its contents match the SHA-1 in its own header**
  (2026-12-25, `bootImageIntact`). `ANDROID!` and the cmdline are the first
  bytes a write puts down, so a copy to B that lost power, or failed its
  read-back twice, classified as a kept stock image and the next run overwrote
  A, the only complete one. Reproduced on the fake Echo with B cut at half:
  before, A became emOS and B was never written; after, B is copied again and
  matches. Such a slot is `partial`: copied over in B, never built from in A,
  and a refusal when no other slot holds stock. The hash is mkbootimg's `id`,
  SHA-1 over kernel, ramdisk and second, each with its length. All 30 dumps we
  hold with an `id` match (FireOS 5 and 6 biscuit, radar, donut, crumpet, rook,
  lidar), including 0EFF's slot A after our FireOS flow (permissive cmdline,
  Magisk 17.3). Not covered: Amazon's signature after the second, and an image
  repacked by f1r30s' magiskboot with Magisk never installed, untested because
  that binary does not run under qemu 6.2. The proven bytes are the escrow, so
  the cost is one extra 16 MB read when both slots hold stock. Not yet run on a
  real Echo.
- **No Cancel step while the boot partition is written** (2026-12-25,
  `bootWrite`). `abandonStep` only stops the page waiting; the `dd` carries on,
  and "Step cancelled" invites an unplug. Hidden for the flash, the FireOS
  patch and Magisk steps, and a restore. Pulling the cable still ends the step.
- **Ours-vs-stock is decided in SHELL, not in the parser**, so no test of
  `classifyBootSlots` can reach it. It matches TWO markers: `emos.system=`,
  which the packer stamps, and `ramoops.mem_address=0x44400000`, which it has
  appended to every image it has ever built. The stamp alone classified a
  FIELDED emOS image as stock — measured on the spare, slot B — which would have
  escrowed an emOS image AS the stock recovery image while the real one was
  never found. Matched by full ADDRESS, because reading OURS as stock costs the
  escrow and reading STOCK as ours overwrites it.
- **The BCB is still set to A** (`_activateBootSlot`, TWRP's `bcbtool
  set_active`, raw read as fallback). It no longer chooses the image, but it
  decides the suffix LK passes, and a stock image restored into A expects its
  own slot's system. Layout at `misc`+864: magic `0x42424100`, a version byte,
  then AOSP's `slot_metadata` bitfield per slot (priority low 4 bits, tries
  next 3, successful top), no checksum.
- **The image records which `/system` it was built beside** (`system_part` on
  the build POST → `emos.system=` on the cmdline). The wizard resolves
  `system_a`/`system_b` through TWRP's by-name map because that is the only
  place those names exist; emOS has none. Do NOT derive it from the BCB or
  the suffix — neither says which image is running.
- **v1 is gated out of all of it.** Its `other-boot` names the active slot and
  it has no BCB of this shape. It therefore still overwrites the stock image,
  and fixing that needs a v1 device: the boot partitions are p17/p18 in
  Android's map against p10/p11 on v2, so nothing here transfers by inspection.

**The restore is the wizard's undo and it is proven.** `_writeBootPartition` is
shared by the flash and the restore deliberately — it is the only code here
that can leave a device unbootable, and a second copy is one that drifts from
its checks. On 2026-09-06 the restore put a device back after two failed
flashes, verified against the partition, and the device booted. It needs ADB,
so it only helps while the device is in TWRP — which is where both the flash
failure and the first-boot failure leave it.

- **2026-11-15, biscuit TWRP (`omni_biscuit`, 15LE), dry run of a user's
  recovery commands for #1163.** TWRP mounts `/data` on its own here, so a
  bare `mount /data` prints `Device or resource busy`. After `umount /data`,
  **`twrp mount data` printed "Mounted '/data'" and mounted nothing**:
  `/proc/mounts` had no `/data` line and its files were absent (TWRP's own
  bookkeeping still thought it mounted). `mount -t ext4
  /dev/block/by-name/userdata /data` worked; both `by-name` and
  `platform/bootdevice/by-name` exist, `bootdevice/by-name` does not. So
  `prepareTwrpForInstall`'s by-name fallback is the step that actually
  works when TWRP has unmounted it, and its `mounted()` check, not the
  command's output, is what tells. `grep ' /data ' /proc/mounts` through
  `adb shell "..."` is the portable check (a host-side `| grep` fails on
  Windows). Also seen: a wizard-provisioned emOS Echo keeps its WiFi in
  Android's `/data/misc/wifi/wpa_supplicant.conf` with no
  `/data/emos/wpa.conf`; a controller WiFi change writes the latter and its
  `.echomuse-bak` beside it. `/data/emos/trail` records `stage 8 reached`
  and the USB gadget state after it (`state=CONFIGURED`): the record of
  whether the console came up.

### The one partition the wizard writes

Patch Boot Image is the only partition write in the whole wizard, and the only
point at which it could reach below FireOS. EchoMuse writes the FireOS kernel
and userspace; it does not write the preloader, LK, amonet's unlock payload or
TWRP. `docs/rooting.md` states that boundary for users.

**The by-name map differs between TWRP and Android**, measured on hardware:

```
                 TWRP    Android
  boot_a          p10        p17
  boot_a_x        p10        p10
  boot_a_amonet   p17          -
```

TWRP remaps the bare names onto the KERNEL partitions and exposes the payload
explicitly as `*_amonet`. So a rule written against one map is INVERTED in the
other, and `p10` answers to two names at once. The first version of this guard
was written against Android's map and passed anyway, on the accident that the
glob listed the safe alias last. So `classifyBootTarget` matches on
suffix, reads every alias of the target, and has a test that reverses the
probe output.

Around it: `dd`'s stderr reaches the log rather than `/dev/null`, the pulled
image must carry the `ANDROID!` magic before the fixed-offset cmdline patch
runs against it, and the cmdline is read back off the partition afterwards.
Every failure path leaves the device in TWRP and says so.

### Diagnostics when a step fails (`em_support.build_provision_diagnostics`)

On a step failure the wizard runs a fixed read-only probe set, POSTs it raw to
`/api/provision/diagnostics`, and offers the sanitised result as a download.
Collection is automatic; sharing is deliberate.

**Packaged on the controller, never in the browser.** The redaction rules and
their tests live in `em_support.py`; a second copy in JavaScript would drift
until a file carried an SSID. The wizard collects raw and `em_support` decides
what survives, which also treats the browser as untrusted input. That is
correct, since it is talking to a device we know nothing about yet.

It is an allowlist twice over: an unlisted probe name is dropped whole, and
the key/value probes have their keys listed too. `tests/test_support.py` pins
the JS probe list against the Python allowlist. Drift there is silent, since
a probe collected and dropped looks identical to one never asked for.

**The emOS serial steps have no ADB, so they ask over the console (#773).**
`_EMOS_PROBES` holds one probe, `net_log`: the tail of `/run/net.log`, the
only place the supplicant and the DHCP client write. Chosen by step, not by
whether an ADB handle is still held. Its redaction is `_probe_net_log`, not
`_scrub` alone: wpa_supplicant quotes an SSID without escaping an apostrophe,
so the quote-matching rule turned `SSID 'Bob's WiFi'` into `<redacted>s
WiFi'`. Each line is cut where a name starts, and two tails are kept because
they are the diagnosis (the channel, and `reason=WRONG_KEY`).

Scan results are the real tension: the flags and frequency ARE the diagnosis
(`[SAE-CCMP]` is the whole answer to #82) while the names locate someone's
house, so rows survive with the SSID replaced and the selected network marked.

- **Firefox 151 still cannot run the wizard (2026-12-05).** It has Web Serial
  but no WebUSB, and the ADB/fastboot steps need WebUSB. Chrome or Edge stay
  the only supported browsers; recheck when Firefox ships WebUSB.

## Dashboard device state

`deviceState()` in `dashboard.jsx` ranks pending / offline / muted / speaking /
thinking / listening / idle, and `_push_device_state` carries all of them. The
trap is that **the flag and the push are separate things and drifted apart**:
pushes existed for listening, thinking and turn end, but nothing pushed the
`speaking` transition, so a turn read listening → thinking → idle and the tile
never showed Speaking at all. It surfaced only when the dashboard's 5s poll of
`/api/devices` happened to land mid-playback, which for a ~2s response usually
did not — so it presented as "stuck on thinking", not "Speaking is broken".

Setting the flag and pushing it are therefore **one operation**
(`Device._set_speaking`), and a test pins that no other assignment to
`self.speaking` exists — a new streaming path cannot reintroduce the gap by
doing only half.

**Which edge is truth, and which is a guess.** `False` is the DEVICE's — the
playback functions wait on its `playback_stats` (sent once the audio channel
drains after EOS) and clear the flag there. Clearing it in the stream task's
`finally` instead drops the tile out of Speaking **seconds** early, because
that returns when the last byte reaches the socket and a socket write completes
near-instantly however slow the link is; the device still has its whole buffer
to play. That is the same mistake the LED ring made until 2026-07-24, in the
same file. `True` is still a controller-side **estimate** — the first period on
the wire — and leads the speaker by up to `SPEAKER_PRIME_SECONDS`, because the
device holds audio until primed. Firmware announcing `playback_start` now
reports that instant as `playback_started` (#203), and the meter ring is raised
from it, but `speaking`'s True edge still comes from the first period on the
wire and keeps the lead above.

**`speaking` and `thinking` are mutually exclusive and starting to speak clears
`thinking`.** Both reach the dashboard and `speaking` outranks `thinking`, so a
stale `thinking` is invisible until speaking clears — and then the tile reads
as if the device started thinking again mid-response. The push is guarded with `except BaseException`, because one
caller is `stream_speaker`'s `finally`, which is also reached when barge-in
cancels the task mid-send; a plain `except Exception` does not catch the
`CancelledError` that arises there, and a dashboard push is not worth failing a
speaker stream over. The assignment is synchronous and always happens.

**Every route that ends a turn's speech must call `_enter_thinking`, and there
are two (#370).** HA's `STT_VAD_END` event and the device VAD sentinel in
`_stream_mic_audio` both mean "the user stopped talking"; only the first was
wired to `on_thinking`, so a turn ending on the sentinel held the listening ring
through the whole STT/intent/TTS window — ~11s measured. It presented as "the
button is slower than the wake word" and the trigger is a red herring: there is
exactly ONE deliberate branch on it in the turn path (`preroll_discard`), and
which endpoint route wins is a race. 33/33 wake turns ended on HA's VAD, 11/11
button turns on the sentinel, but nothing holds that on a slower link.
`_enter_thinking` is idempotent because on a slow turn both routes fire.
`tests/test_thinking_transition.py` pins that `_on_thinking` has exactly **one
call site**, so a third endpoint route gets the ring right for free — and that
the no-speech timeout deliberately does NOT enter it, since nothing was said.

Note `em_player` must **not** set `device.speaking` for music — it makes the
wake loop drop frames, deafening the device for the length of a song.

## Device labels (`em_labels.py`)

A label becomes the dashboard name and Home Assistant's "<label> Voice
Assistant"; HA slugifies that for every entity_id and accepts any Unicode, so
the limits are ours. `check_label` (rename and approve): 32 code points after
trimming; refuses control characters (Cc), lone surrogates (Cs — json.loads
takes them and the mDNS TXT encode would raise), and labels with no letter or
number (an emoji-only label slugs to plain `voice_assistant`). Cf stays
allowed, since ZWJ is part of ordinary emoji. **A duplicate is a hard no**
(#650, Wil 2026-09-25): `label_key` compares NFKC + casefold + collapsed
whitespace, so `KITCHEN`, fullwidth `Ｋｉｔｃｈｅｎ` and `Kitchen ` all clash;
renaming an Echo to a new spelling of its own name is allowed. Stored labels
are never rewritten — only setting one is checked. Tests are written from the
edges (#649).

## Dashboard styling and theming

`dashboard.jsx` is inline-styled, which for a long time meant its colours
could not be restyled from a stylesheet at all — 126 distinct hexes typed at
389 call sites, with four different reds doing the same job. That is a
correctness problem before a taste one: **a light/dark toggle is impossible
while a value lives at the call site.**

- **Every chrome colour is a token** in `dashboard.html`'s `:root` block, and
  both themes must define the same set. `tests/test_design_tokens.py` enforces
  three things and has *no opinion about how anything looks*: every `var()` is
  defined, the two themes define identical token sets, and literal colours
  cannot increase (a ratchet, so remaining call sites get cleaned a pane at a
  time). The first matters most — **an undefined `var()` renders as nothing**,
  transparent text and invisible borders, and reports no error.
- **Three groups keep literal colours on purpose.** `LedRing` /
  `DeviceDiagram` render the physical Dot and its real LED colours (a device
  drawn in "dark mode" would be a different device); the LED scene swatches in
  `DeviceConfigForm` are values sent to the hardware, not styling; `Shell`'s
  xterm theme is a 16-colour contract programs address by index. `deviceState`
  is the subtle one: `dot` is the simulated LED and stays literal, `color`
  beside it is chrome and is tokenised.
- **Type size, font family and corner radius are tokens too** (#820,
  2026-10-16): `--fs-2xs`…`--fs-lg` (8–14px), `--font-mono`/`--font-sans`,
  `--radius-xs`…`--radius-xl` (2–10px), and spacing as `--space-N` = N ×
  2px (2–32px; a 2px step because 6, 10 and 14 are among the most used
  values), in a theme-independent `:root` block. Each is a value the dashboard already used, so the conversion moved
  no pixel; `tests/test_design_scale.py` ratchets the literals left per
  component. Exempt: `Shell` (xterm options are canvas settings, a `var()`
  is never resolved there) and the Echo drawings. A radius that is half the
  element's height is that element's shape, not a scale step, so the
  Toggle's stays literal. The wizard is untouched until #687 and #358 land.
  **Proof of "no visual change" is a computed-style diff**, not a look:
  two controllers (before/after) with the same fake Echoes, every view in
  both themes, each element's computed size, spacing, radius, colour and box
  compared; screenshots alone hide a 1px move.
- **Anything clickable is reachable by keyboard** (#820 audit, 2026-10-16).
  A `<button>` where the content is text; a card or tile holding block
  content (which HTML does not allow inside `<button>`) takes
  `{...asButton(onActivate, { pressed, expanded, disabled })}`: role, tab
  stop, Enter and Space, and `aria-pressed` for the chosen one of a set.
  Fourteen were `div onClick` until then, including the device card, so a
  keyboard user could not open a device. The wizard's emOS/FireOS choice
  is the one left, until #687 and #358 land. Backdrops that close a dialog
  stay plain `div`s; Escape is their keyboard path.
- **A text input is `className="em-inset em-input"`.** One with neither
  gets the browser's white box; eight did, in dark mode too. Its name comes
  from a `<label>` or an `aria-label` matching the visible label, never the
  placeholder alone.
- **Never concatenate hex alpha onto a colour.** `` `${color}88` `` worked
  only while every value was a literal; the moment call sites became
  `var(--lcd-green)` it produced `var(--lcd-green)88`, invalid CSS that drops
  the whole declaration — the LCD glow silently vanished for a release. Use
  `color-mix(in srgb, X 53%, transparent)`, which takes a `var()`.
- **The theme is applied by an inline script in `<head>`**, before first
  paint, not in React — the bundle is ~220KB and loads at the end of `<body>`,
  so a dark-mode user would get a full flash of the light dashboard on every
  navigation. It defaults to the OS preference until the user picks; the pick
  then wins permanently and is stored in `localStorage` under `em-theme`.
- **Dark is not an inversion.** The warm grey is the product's identity, so
  dark is the same hue family taken down past the LCD rather than a neutral
  charcoal. Semantic colours are lifted (`#286040` on a dark ground is
  unreadable), and the inset dark regions — LCD readouts, console, wizard
  transcript — stay dark in *both* themes because they are meant to read as a
  lit panel set into the surface; in dark they go slightly darker still and
  lean on their own border to stay distinguishable from the ground.
- **Sheens and hairlines are tokenised too**, and that is the half that would
  otherwise look broken rather than merely wrong: `rgba(255,255,255,0.7)
  inset` is a highlight on a light card and fog on a dark one. Black drop
  shadows are correct on both grounds and are deliberately left alone.
- **Repeated chrome lives in CSS classes** (`.em-pill` with additive
  `--small/--big/--accent/--danger` variants and `:disabled` handled in CSS so
  it beats every variant; `.em-panel` and `--stacked`, `.em-label`,
  `.em-lcd`, `.em-inset`, `.em-console`, `.em-iconbtn`; `.em-tab` behind the
  `TabBar` component that both tab strips use; `.em-field` with `__label`,
  `__aside` and `__help` for the six form-field components). One-off layout stays inline, next to the
  markup it positions — moving that into CSS trades an inline object for a
  class name plus a rule in another file, which is not an improvement. Note
  inline styles cannot express `:hover` or `:focus-visible` at all, so until
  the class layer existed the dashboard had **no keyboard focus ring
  anywhere**.
- **Colours meet WCAG 2.2 AA, and `tests/test_contrast.py` proves it** (#652,
  2026-09-25): 4.5:1 for text, 3:1 for control edges, states and focus. The
  test computes WCAG's own ratio from `dashboard.html` in both themes — every
  text token on every surface, at BOTH ends of every gradient, with the
  translucent tints (`--hairline`) composited over the panel beneath first.
  Those two are what a flat pairwise check misses, and both were live bugs.
  When a colour moves, move it to the smallest value that passes and keep the
  hue; the test tells you which.
- **Surfaces that are dark in both themes redefine the text tokens.**
  `.em-lcd, .em-inset, .em-console, .em-ctrl-update, .em-on-dark` set
  `--text/--text2/--muted/--ok/--warn/--error/--accent` to the DARK theme's
  values whatever the page theme is. A light-theme `--warn` is tuned for a
  light panel and measured 1.9:1 on the LCD; before the rule, `em-inset`
  inputs painted `--text` dark-on-dark at 1.1:1. An inline LCD panel must carry
  `className="em-on-dark"` to join. Something light nested inside one sets its
  own colours. The test holds the rule's values equal to the dark theme's.
- **A device state's NAME is `deviceState().lcd`, never `.dot`.** `dot` is
  the LED's exact simulated colour and stays literal; written as text on an
  LCD it gave muted red 2.3:1. `lcd` is a `--lcd-<state>` token, the same hue
  lifted to pass — including against the readout's own glow, which lightens
  the panel behind the glyphs by about 12% of the way to the text colour
  (`_glow` in the test).
- **Never dim text with `opacity`, and never write text in a rule colour**
  (`--border-hard`, `--lcd-faint`, `--lcd-line`): each took real labels to
  1.2-1.9:1. `body` has `color: var(--text)`, because uncoloured text
  otherwise falls back to black — invisible on the dark theme.
- **How to audit it for real**: layer the branch onto the published image
  (as CI's boot job does), `DB_PATH` on a scratch dir, publish the dashboard
  port on `127.0.0.1` only, seed devices through `em_db` after `em_db.init()`,
  build `dashboard.js` with esbuild 0.20.2, and run axe-core in Chromium. Three
  traps: axe calls text on a gradient UNDECIDED rather than failing it (flatten
  each gradient to its first and then its last stop and run twice); `.em-pill`
  animates, so disable transitions or axe reads a button mid-fade; and with a
  modal open, scope axe to `.em-modal` or it reports the page behind the
  backdrop. Axe will not judge SVG text or overlapping text — measure those.
- **Slider or NumberField is a question about the SETTING, not the layout.**
  A slider is right where the value is tuned by ear against a real room — the
  LED meter response, `duckDb` — and you drag, listen, and the number is
  incidental. It is wrong where somebody already knows the number they want,
  because `step` decides which values exist at all: the console idle timeout
  ran 0-90 at step 5, so "twenty minutes" meant hitting a 1px target and
  "seven" could not be expressed (Wil, 2026-09-10).
  **NumberField takes integers by STRIPPING non-digits as they are typed, not
  by rounding afterwards**, and those are not equivalent in the way they look.
  `Math.round("0.1")` is 0, and 0 in that control means NEVER — so the single
  entry somebody makes when they want the shortest possible timeout would have
  silently switched the timeout off. Stripping makes 0 reachable only by typing
  it. It is `type="text"` with `inputMode="numeric"` rather than
  `type="number"`, because a number input accepts `0.1` and `1e3` anyway and
  hands some browsers an empty string for them, leaving the filter nothing to
  bite on. Empty is "still typing" and commits nothing; out of range clamps
  rather than rejects, since an error nobody can act on beside a box still
  showing their number is worse than the nearest legal value.
