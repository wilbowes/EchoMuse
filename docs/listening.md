# Listening: who decides, and when audio leaves the Echo

This is the specification for how an Echo listens for its wake word and when
its microphone audio leaves the device. It is the reference for the firmware
(`device/internal/listen/`), the controller (`controller/em_listen.py`), the
wire protocol (`docs/device-controller-interface.md`) and every user-facing
privacy statement. If code and this document disagree, one of them is a bug.

## Two modes, chosen per Echo

| Mode | Stored value (`owwOnDevice`) | Wake word runs on | Audio leaves the Echo |
|------|------------------------------|-------------------|-----------------------|
| **On this Echo** (default) | `on` | the Echo | only while you are talking to it |
| **On the controller** | `off` | the controller | **all the time**, to the controller on your LAN |

There is no third user-facing mode. `shadow` (both detectors scoring the same
continuous stream, for comparing them) still exists as a **developer
diagnostic**: it is not offered in the dashboard and is set through the config
API. An Echo already in it shows it, labelled as streaming, because it does.

Each Echo is in exactly one mode. A fleet can mix them, and arbitration works
across the mix (see *Arbitration*). The dashboard shows each Echo's mode, says
plainly when an Echo streams, and summarises the fleet ("1 of 3 Echoes streams
audio continuously").

The stored values are kept from the three-mode design (`off`/`shadow`/`on`) so
existing configuration and firmware keep their meaning; only the presentation
changed.

## What "On this Echo" means, exactly

**No audio leaves the Echo until its own wake word detector fires.** Then it
streams the audio that follows the wake word, until any one of:

1. the controller says the utterance has ended (Home Assistant's end-of-speech,
   or the controller's own endpoint when HA's never engages),
2. the controller declines the wake (another Echo won arbitration, no Home
   Assistant connection, a turn already running with barge-in off),
3. the controller has not acknowledged the wake within `ackTimeout` (3s),
4. the session has been open for `maxOpen` (30s),
5. the Echo is muted, or its data connection drops.

Rules 3–5 are enforced **on the Echo**, so a lost message, a crashed controller
or a network partition cannot leave it streaming.

While a reply plays, the Echo keeps listening **locally**. Saying the wake word
over the reply (barge-in) is detected on the Echo, which then opens a new
session exactly as above. Nothing streams during the reply unless the wake word
is heard.

Only two things open the microphone without a local wake, and both are the
user asking, or being asked, to speak: the **action button**, and a Home
Assistant **follow-up question** ("continue conversation", or an
`ask_question` / `start_conversation` action). Both use the bounded turn stream (`mic_start` with
`lock_mic:true`), which the Echo gates on speech and ends itself after 5s of
nothing; the controller ends it at end of speech exactly as it closes a
session, and the Echo goes back to listening locally.

A telephone call opens it too, where calls have been turned on. That case has
its own rules, under *Calls* below.

### What is honest to claim, and what is not

- Say: *audio leaves the Echo only after it hears the wake word, and only
  until you finish speaking.*
- Say: *a false wake sends a few seconds of audio you did not intend.* That is
  true of every wake word system, Amazon's included, and we publish it rather
  than be caught by it.
- Do not say *audio never leaves the device* or *fully local*: the command goes
  to the controller and on to Home Assistant's speech-to-text, wherever the
  user configured that to run.

## Calls

A telephone call (`docs/calls.md`) is off until a login is set for it
(`EM_CALL_USERNAME`, `EM_CALL_PASSWORD`). Without one the controller refuses
every call and nothing in this section can happen.

- **Ringing sends nothing.** A call to the Echo opens the microphone only when
  it is answered: a tap on the action button, or the telephone system
  answering on the user's behalf.
- **A call the Echo places opens it at once**, because the telephone system
  starts that call. Whoever holds the call login can therefore hear the room
  without anyone at the Echo pressing a button. The ring is lit green for as
  long as a call is up.
- **During a call the Echo streams continuously.** The controller sets
  `owwOnDevice` to `off` on the Echo for the length of the call, without
  storing it, and passes the audio to the telephone system and nowhere else:
  it reaches no wake word scorer, no turn, no Home Assistant, no recording and
  no wake clip.
- **The Echo reports `stream` and is shown streaming.** A private Echo reads
  as `unknown`, "switching to private listening", for the length of the call:
  there is no state for a call.
- **The call's end puts the stored mode back**, on every exit path, and the
  Echo reports again. The push is not taken as proof, and neither is a
  report that may be older than the push. The controller pings the Echo after
  the push; the Echo answers behind the push and behind its own reports.
  Until that answer is in, the Echo's state is not `stream`, and the frames
  it sent before that have arrived, the controller still drops its audio as
  the call's, so the last frames of a call reach no scorer and no wake clip
  either. An Echo that has not answered, or goes on reporting `stream`, has
  its mode pushed again and is not released. If the stored mode cannot be read, the controller
  sends `mic_stop`: nothing falls back to streaming. An Echo whose own mode
  is a streaming one ("On the controller") is back in it with the push.
- **A configuration push in mid-call does not end the stream for good.** It
  puts a private Echo back to its own mode; the Echo reports that, and the
  call opens the stream again.
- **The wake word during a call opens nothing.** While a call rings the Echo
  still listens privately; a session it opens is closed at once, and is
  neither a voice turn nor a barge.
- **Home Assistant does not reach into a call.** An announcement is not
  played and is reported as not played. A question Home Assistant asks
  (`start_conversation`) opens the microphone after the call, never during it.
- **Mute wins.** A muted Echo rejects the stream; the call connects and the
  far end hears nothing.

One rule above does not hold for a call: **the Echo does not enforce a limit
of its own on this stream.** A session ends on the Echo after `maxOpen`
whatever the controller does; a call's stream ends when the controller ends
it. If the controller's link drops, the audio has nowhere to go and the stored
mode is pushed again when the Echo reconnects. A controller that hangs with
the link up leaves the Echo streaming to it, exactly as an Echo set to "On the
controller" would.

## Wake word off from Home Assistant

Home Assistant's **Wake word** picker on an Echo's device page turns its wake
word off ("No wake word") and back on. Off, a wake word never starts a turn;
the microphone stays live, so the button and a question Home Assistant asks
(`ask_question`, `start_conversation`) still work.

On an Echo listening privately, off reaches the Echo itself (`wakeWordEnabled`,
capability `wake_word_off`) and it stops at the crossing, so it sends
nothing. Firmware without that capability would still open a session and send
audio before the controller could close it, so off is **refused** for it and
the picker snaps back. An Echo streaming to the controller is stopped by the
controller.

Off behaves the same wherever the wake word is detected (#778). The wake word
neither starts a turn nor interrupts a reply; a turn Home Assistant or the
button starts still listens, and so does a follow-up question. And nothing is
streamed while it is off: if audio arrives from an Echo whose wake word is
off, the controller stops that stream. That case was found on hardware, when
an Echo switched from listening privately to "On the controller" kept a
stream running for 31 seconds under "No wake word".

## States an Echo can be in

The controller resolves one of these per Echo (`em_listen.resolve`) and the
dashboard shows it. Configuration says what was asked for; this says what is
true.

| State | Meaning | Streams continuously? |
|-------|---------|-----------------------|
| `local` | On-Echo wake word, listening | no |
| `controller` | Controller wake word, by configuration | **yes** |
| `diagnostic` | `shadow`, both detectors on | **yes** |
| `legacy` | Asked for On this Echo, but the firmware predates `oww_local_only` | **yes** — says "update firmware for private listening" |
| `degraded` | Asked for On this Echo, but the Echo cannot score (runtime or model missing, or failed to load) | no — **button only**, and says why |
| `unknown` | The Echo has not reported yet | shown as unknown, never as private |

**`degraded` never falls back to streaming.** A device that cannot run its
own wake word is either broken or waiting on an install, and it still answers
the button. Quietly streaming instead would make the dashboard's privacy
statement false without anyone choosing it.

**Nor does `unknown`.** Until a private-capable Echo set to On this Echo
reports `local` or `degraded`, the controller starts nothing for it: no
`mic_start`, no scorer (`em_listen.awaiting_report`). The Echo boots in the
streaming state and holds it until its first config arrives, so a `mic_start`
sent in that window would stream; one Echo that never reports stays
unanswered, which is button-only, never a stream.

`legacy` does stream, and is shown doing so. That is today's firmware
behaviour; the fix is a firmware update, and the dashboard says so.

The state comes from the Echo itself (`listen_state` on `/control`), never from
the controller's reading of configuration: the Echo is the only party that
knows whether its scorer loaded. `oww_local_only` in `capabilities` says the
firmware *can*; `listen_state` says whether it *is*.

## The session protocol

All of this is negotiated: the Echo announces `oww_local_only`, the controller
announces `listen_session` on its `ack`. **Local listening engages only when
both are present.** Against an older controller the Echo keeps its current
behaviour (continuous stream, triggering on its own wake), because an old
controller only acts on a device wake when frames are arriving.

### Messages

Echo → controller, `/control`:

| `type` | Fields | Meaning |
|--------|--------|---------|
| `listen_state` | `state` (`local`/`stream`/`degraded`), `reason?` | Sent on every change and after every `ack` |
| `oww_wake` | `score`, `threshold`, `ageMs`, **`session`**, **`floor`**, **`barge`** | A local wake opened session `session`. `ageMs` is how long ago the wake word's last frame was **captured**. `floor` is the Echo's noise floor (RMS). `barge` is true when the speaker was playing |
| `listen_end` | `session`, `reason` | The Echo closed a session on its own (`ack_timeout`, `max_open`, `muted`, `link`) |

Controller → Echo, `/control`:

| `type` | Fields | Meaning |
|--------|--------|---------|
| `listen_ack` | `session` | The wake was taken; stops the `ackTimeout` clock |
| `listen_close` | `session`, `reason` | End the session. **Ignored if `session` is not the open one** |

`mic_stop` changes meaning slightly under private listening: it ends a bounded
turn stream but never a session (those end only by id) and never the Echo's
local listening, which is what hears a barge-in over the reply. `mic_start` with `lock_mic:true` replaces the
local wake stream for the length of the turn.

Echo → controller, `/data`:

| Code | Layout | Meaning |
|------|--------|---------|
| `0x07` | `[0x07][session u32 BE][seq u16 BE][PCM]` | Session audio, mono `S16_LE` 16 kHz |

### Why sessions are numbered

Control and data travel on different sockets, so a session's first audio can
arrive before or after its `oww_wake`, and a late frame of one session can
arrive after the controller has moved on. Tagging every frame with its session
makes both harmless: the controller holds frames for a session it has not yet
heard about (bounded, `PENDING_MAX_S`), delivers them the moment the wake
arrives, and drops frames for any session it has closed. Untagged audio was
routed by a flag, and a frame landing on the wrong side of a flag flip became
the first half-second of the *next* user's command.

### The first audio of a session

The Echo keeps a ring of recent processed audio (`ringMs`, 2s) with the
capture time of every 80 ms frame. A wake reports the capture time of the
frame that crossed. The session starts **where the wake word ended**: the
Echo matches the ring's audio against marked takes of the wake word, carried
inside the model file, and takes the median of where their ends land
(`internal/wakeend`). A model without those takes, or a search with no
answer within 800 ms of the crossing, falls back to **260 ms before** the
crossing (`listen.WakeLead`). Either way the session then continues live.
The scorer crosses a few frames into
a command run on from the wake word, and starting at the crossing cut its
first word: "time is it?" for "what time is it", on 5 of 9 VVV captures
(2026-10-23). Offsets of 240–280 ms gave all nine whole with no "Jarvis"; the
sweep's margin is ±20 ms on one speaker. The lead is counted in frames back
from the crossing frame, because the mic hands frames over in 160 ms pairs
whose stamps jitter by tens of milliseconds. A barge-in's crossing is dated
from the first of its two frames; dated from the second, its session started a
frame late and "stop" reached speech to text as "Nope". In those captures what this adds is
the end of the wake word. The controller sends all of it to speech
to text: `VOICE_PREROLL_DISCARD` (240 ms) applies only to a stream the
controller scored itself, because on a session it removed the first word of a
command spoken straight after the wake word (`em_listen.tail_discard`).
A wake spoken over a reply opens a session the same way and is treated the
same. The Echo cuts its own reply at the crossing (`listen.CutReplyOnBarge`),
but it goes on sounding for up to ~210 ms, the ALSA ring plus one period, and
that audio is sent. Dropping it was tried (2026-10-23) and removed: it fixed
"Oh, never mind" after a pause following the wake word, but that case was
clean without it once the session started earlier and the Echo cut its own
reply, and with it a command run on from the wake word lost its first words
("it." for "what time is it").

Timestamps come from one `time.Now()` taken when the frame is handed to both
the scorer and the ring, so the scorer's queue delay (up to 640 ms when busy)
never shifts where the session starts, and `ageMs` measures from capture rather
than from when inference finished.

## Wake thresholds on the Echo

The Echo scores against:

- `owwThreshold` normally;
- `bargeInThreshold` while its speaker plays a response or an alarm, **or**
  music, when barge-in is enabled — the same rule the controller applies;
- and while that lower bar is in force, it needs **two consecutive frames**
  above it (`em_barge.decide`'s rule), because a single frame at a bar ten
  times below the wake threshold fired on the assistant's own voice, **or one
  frame at `owwThreshold`**: under the echo a real wake word often holds the
  bar for a single frame, and the reply alone never gets near the wake bar.
  With `OWW_MIN_FRAMES` above 1 the single-frame case does not apply.
- while a **response** plays and `owwThreshold` is at or under
  `bargeInThreshold`, still two consecutive frames at `bargeInThreshold`,
  with no single-frame case: the wake bar is no higher than the pair bar.
  Music alone keeps the normal wake rules there.

At `owwThreshold` one frame is enough by default. `OWW_MIN_FRAMES` on the
Echo (1–4, #294) asks for that many consecutive frames instead; the wake is
dated from the first of them, so the session starts at the same audio. It is
not on the dashboard and changes nothing at the barge-in bar.

With barge-in off, a wake heard while a reply plays is still reported and the
controller declines it (`listen_close`), so the rule lives in one place.

## Arbitration

First to **hear** wins, not first to arrive. Each claim carries the time its
audio was **captured**, in the controller's clock, measured so that time spent
in flight cannot move it. A home WiFi link loses packets, TCP retransmits
them, and a message can arrive seconds late; arrival time is exactly the
number that lies.

- **A wake the controller scored** is dated by the frame that crossed. The
  continuous stream sends every 80 ms frame, silence included, so frame *n*
  was captured *n* × 80 ms after the stream began; the controller learns
  when that was from the frames that arrived with the least delay
  (`em_listen.CaptureClock`, a sliding minimum that follows the Echo's clock
  drifting against ours). A frame held a second in a retransmit is still
  dated to its capture, and so is one that waited in the controller's own
  queue before it was scored.
- **A wake the Echo detected** carries `capturedMono`, the capture instant
  on the Echo's monotonic clock. The controller maps that clock onto its own
  from the ping replies it already exchanges every 5 s, each of which
  carries the Echo's `mono`: the reply with the shortest round trip in the
  last two minutes pins the mapping to within half that round trip
  (`em_listen.DeviceClock`, the rule NTP uses). A retransmit only lengthens a
  round trip, so it is never the one chosen. Firmware that sends no
  `capturedMono` falls back to arrival − `ageMs` − half the smoothed RTT,
  which is right only when the message was not delayed.

What remains uncorrected is the least delay any frame or ping had — a few
milliseconds — and the Echo's send batching, at most one 80 ms frame; both
are well inside `wakeArbitrationMs`. Neither estimate is ever later than
arrival or more than 3 s before it.

A claim cedes if it was heard within `wakeArbitrationMs` of the current
winner's, whenever it arrives. A granted claim is **never revoked** — that
would cut off a turn already listening — so the winner is the first claim to
arrive among those heard within the window, and the winner is held for
`wakeArbitrationMs` plus 3 s so a late claim still finds it. Holding costs
nothing: a separate wake in another room is told apart by when it was heard,
not by when it arrived. 3 s is the Echo's ack timeout; a private wake later
than that has already closed its session, and the controller ignores a wake
for a session the Echo has closed.

**Every contest is held, and the loudest Echo wins it** (#747).
Whenever two or more Echoes can claim, the first claim is held until 250 ms
after it was heard (`ARB_HOLD_S`, less whatever it already spent in flight),
and every claim heard within the window by then is collected. Nothing is
revoked: no one holds the turn until the hold ends.

Then one is chosen: the **loudest**. Loudness is the wake's averaged level as
the Echo measured it, after echo cancellation and with the mic gain setting
divided out. There is no margin. What has to be right is the room, and
between rooms the lead is large; inside one room the levels sit within a
decibel or two, and which of those Echoes answers does not matter. Loudness
is used only when it can be trusted, and the contest falls back to
earliest-heard when:

- any Echo sent no level (older firmware);
- any Echo heard the wake over its own speaker, since the reading then
  contains the reply or the music; a barge-in is always this case;
- the Echoes' MICPGA or digital gain settings differ, since those are still
  inside the reading.

**An Echo with a timer ringing wins before any of that** (#862): a wake word
over a ring is answering it, and the ringer, heard over its own alarm, would
otherwise lose on time to whichever neighbour heard it first. Among several
ringing Echoes the rules above choose. A ringer's claim that arrives after
the hold has ended still meets the granted winner.

Why not time: the scorer works in 80 ms frames on a grid that starts at a
different moment on each Echo, so the order of hearing is mostly frame
alignment. Three Echoes side by side reported one word 89 to 224 ms apart
(2026-10-06); sound covers a metre in 3 ms. In one house's fourteen contested
wakes the loudest Echo led every other by at least 9.7 dB, and first-to-hear
chose it in eight.

Not handled: an Echo with a weak microphone reads quiet and can lose the turn
to a louder one further away (#731), and on firmware before v2.18.0 an emOS
Echo reads about 6 dB below a FireOS 5 one (#806). A single-Echo house never waits. Until
2026-10-05 only a mixed fleet, some Echoes detecting on the device and some
scored by the controller, was held, and the earliest heard always won. A
barge-in during playback fires on the second of two frames and is dated from
the first.

The wake log line reports, for a controller-scored wake, how long after
arrival it was scored and how long its frame spent in transit.

## What each mode costs and loses

| | On this Echo | On the controller |
|--|--------------|-------------------|
| Echo CPU | ~0.4 of a core, always | none for wake word |
| WiFi | nothing while idle | ~32 KB/s per Echo, always |
| Near-miss counter on the dashboard | `—`: the Echo's own window stats carry its peak score | counted on the controller |
| Controller comparison score (`ctrl_wake_score`) | NULL — nothing to compare, and not logged as a miss | recorded |
| Survives a controller restart | wake still detected, no one to answer | no |

Absent measurements store as NULL, never 0: an Echo that did not stream has no
controller score, which is not a controller that scored zero.
