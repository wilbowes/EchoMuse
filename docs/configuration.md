# Configuration Guide

Every setting, what it actually does, and when you'd touch it — in plain
language.

## Where settings live

- **Fleet config** (gear icon → Config): the defaults every device
  uses.
- **Per-device config** (device page → Config tab): each section carries its
  own **Fleet / Device** switch in its header.

Scoping is **per section**, not all-or-nothing. Leave a section on *Fleet*
and it keeps following the fleet-wide value, including future changes. Flip
it to *Device* and only that section becomes this device's own — everything
else carries on tracking the fleet.

So a Dot in a small room can have its own **Ring** scene and its own
**Microphones** gain while still picking up every fleet change to the wake
word, EQ and Bluetooth settings. Before this, one override forked *all* the
settings and froze them against fleet changes permanently.

A section showing *Fleet* is displayed read-only rather than hidden, so you
can always see what it is inheriting. The banner at the top of the tab
summarises — `Fleet`, or `Local override (2 of 7)` with the sections named —
and **Revert all to fleet** puts everything back.

Flipping a section back to *Fleet* **discards** the values it was holding.
There is no hidden shadow copy waiting to reappear if you flip it to *Device*
again months later; it starts from the fleet value.

Changes apply **immediately** — no restarts, no rebuilds. The Config tab
opens with the device's **network (WiFi)** settings at the top — always
per-device, never inherited from the fleet — followed by the
fleet-inheritable sections, in order of how often you'll realistically touch
them: **Playback**, **Wake word**, **Microphones**, **Ring**, **Advanced**,
**Bluetooth**, **Sendspin**.

The **CPU** meter shows the core count beside the percentage — "27% · 2/4
cores". The Dot has four CPU cores and parks the ones it isn't using, and the
percentage is a share of the cores that are *awake*, so the same amount of
work reads as a bigger number when fewer are. Without the core count beside
it the figure can appear to halve when nothing actually changed.

Two other device tabs worth knowing: **Status** (IP, firmware, WiFi network,
ESPHome port, current volume, whether the config is fleet or overridden,
resource meters including **Latency** (the round trip to the device — amber
past 200ms, red past 1s; the only link-health signal the Echo's WiFi driver
actually provides, since it reports no retry or noise figures) and **Temp**
(the Dot's CPU sensor, and the hottest of its eleven sensors when that's
meaningfully warmer; it idles around 33°C, so anything amber is genuinely
unusual — and if the chip's thermal governor ever starts capping CPU
capacity, this is where it says so), and the
Bluetooth-proxy diagnostics panel when enabled —
the Status row reads `Online`, or `Offline` with how long ago the device was
last heard from) and **Activity** (voice-turn history — what was heard, how it was
transcribed, wake-word scores, playback underruns, near-misses, and — if
**Save utterances** is on — the recorded audio of each turn, playable and
downloadable). If **Save wake-word samples** is on, Activity also lists
score candidates and detector hits for review and labeling. Activity
history is stored in the controller's database, so it survives controller
and device restarts; hourly hardware trends (CPU, memory, WiFi signal) are
kept for 180 days and available via the API
(`/api/devices/{id}/activity?days=N`).

---

## 01 — Playback

How responses sound.

**Two things to know before you tune anything here.**

**Changes take about four seconds to be heard.** Audio is sent to the device
several seconds ahead of when you hear it, so what is playing right now was
processed before you moved the control. Wait five seconds before judging, and
do not flip a setting back and forth quickly — you will be listening to the
old audio and conclude nothing happened.

**Change the settings on the device you are listening to.** If a device has
its own Playback settings (the Fleet/Device switch on that section), editing
the fleet defaults will not affect it. The save succeeds either way, so the
symptom is a control that appears to do nothing at all.

### Equalizer (8 faders + presets)
Shapes the tone of everything the speaker plays. On firmware with the new
sound, the Echo already corrects its own speaker, so **Flat** is the
recommended setting and the presets lean it one way:

- **Flat**: the Echo's own voicing, no extra shaping.
- **Warm**: more body, softer top.
- **Clear**: leaner low end, more presence.
- Drag any fader for a custom curve.

Upgrading resets the old **Speech** and **Music** presets to Flat, because
on the new sound they would boost the bass twice. A custom curve is kept.

### Response level
Sets spoken responses relative to the device's normal volume: **Low** keeps
the existing level, **Medium** adds 6dB, and **High** adds 12dB. The volume
buttons still move both media and responses together; this setting only makes
voice louder within that range. Near maximum volume the extra boost tapers
away, reaching none at maximum, so it cannot drive the output above full
scale. The wake sound remains independent and uses Wake sound level.

Older firmware cannot apply this gain. Its control is disabled for those
devices and explains that newer firmware is required.

### Speak while the reply is written
Off by default. When it is off, the Dot starts speaking once Home Assistant
has the whole reply. When it is on, it starts as soon as Home Assistant has the
first sentence, so a long reply begins sooner. The gain is the time between the
first words and the last, less about a second for the first sentence to be
synthesised, and a short reply gains little.

Home Assistant only offers this when both the conversation agent and the
text-to-speech engine can stream. If either cannot, the setting has no effect
and the reply plays when it is complete, as before.

**The catch is speed.** Speech reaches the speaker no faster than it is
produced. A model that writes more slowly than the reply is spoken (very
roughly under four tokens a second), or a text-to-speech engine slower than
realtime, leaves the Dot with nothing to play between sentences. It waits in
silence and carries on when the next part arrives, so the reply is not lost, but
it pauses. Try it with a few long replies. If they come out in fits and starts,
turn it off.

With it on, the wait for a reply to begin — 30 seconds by default, and the
add-on's **Reply wait** option if a tool-using agent needs longer (#805) — only
has to be met by the first words.

### Speaker protection
Keeps bass the driver cannot deliver from muddying everything above it. Leave
it on.

It sounds backwards, and it is the right answer for a speaker this small.
Frequencies below about 115Hz still move the cone even though you cannot hear
them, and that movement smears the midrange — which is what people usually
describe as thin, boxy or "tin-can". Removing them makes the middle clearer,
and on loud material slightly *louder*, because the limiter no longer has to
hold everything down to contain bass peaks you were never going to hear.

Quiet passages keep their low end. Only loud content is affected, which is why
it is a guard rather than a filter.

This one switch covers two stages: the bass guard described above, and a
limiter that stops the equalizer distorting what it boosts. Turning any EQ
band up can push the audio past the maximum the hardware can represent, and
without a limiter that gets clipped — measured at nearly 5% of samples on an
ordinary response with a modest bass boost, audible as harshness or crackle,
and it only ever happened to people who touched the EQ to improve their sound.

**It used to be five controls and now it is one, deliberately.** None of the
five could be judged by ear. The two stages cancel out each other's most
obvious effect — at a flat EQ, switching the guard on is a 7.7dB change in
overall level, and with every band at +12dB it is 0.2dB, because the limiter
simply gives back what the guard takes. The depth slider moved the overall
level by 0.14dB across its entire range. Controls whose effect ranges from
"large" to "nothing" depending on where the others sit are not a tuning
surface; they are a way to conclude the feature is broken, which is what kept
happening.

The individual values still exist and still apply — if you had tuned the
ceiling, release or depth, your settings are unchanged. They are reachable
through the API for anyone who wants them, just not on the dashboard.

The crossover frequency and the shape of the curve come from measurements of
Amazon's own firmware on this same speaker, so they are not guesses. Our
default depth is gentler than Amazon's, because theirs sits in front of an
equalizer curve we have not yet measured — see issue #247.

### Duck depth
How far music drops while the assistant is talking over it. Music **keeps
playing** through a voice turn — it isn't paused — so the answer arrives
mixed over a quiet bed, and the bed comes back up when the answer ends.

Default **−18dB**. Less negative (−6, −10) leaves the music more present;
more negative (−25, −30) all but silences it for the length of the answer.
It's worth setting by ear in the room it plays in: the right depth depends
on what you listen to and how loud, and there is no value that is correct
everywhere. The response itself is never turned down, only the music under
it — so if an answer is hard to hear over music, this is the setting, not
the volume.

Requires firmware **v2.10.0 or newer**, which mixes the two audio streams on
the device itself. That is not an arbitrary requirement: the controller runs
about four seconds ahead of what you actually hear, so when you say the wake
word those four seconds of music are already sitting on the Echo, past
anything the controller could still change. Older firmware shows the slider
disabled and falls back to pausing the music for the turn and resuming
after.

### Volume
Volume **tracks what you actually use** and survives reboots: every change —
buttons, Home Assistant slider, wherever — is remembered by the controller
and restored when the device reconnects. Set it low in the evening and a
midnight power blip brings it back low.

There is no volume slider in this section. There used to be, and it was
misleading: the device only re-applies the stored level on the first config
push after it boots, so moving the slider did nothing until the device
restarted — and any real volume change overwrote it in the meantime. Volume
is remembered device state rather than a setting you dial in, so the current
level is now shown read-only on the **Status** tab. Change it from Home
Assistant or the device buttons.

It is also never inherited from the fleet, whatever the section's Fleet /
Device switch says — otherwise a device would come back at another room's
volume.

**The top of the range changed in 2.20.0.** EchoMuse used to drive the
codec's digital volume past the point where it can only clip — measured at
65% distortion three button presses above the midpoint, and 89% at the
maximum, with the output no longer getting any louder. Stock Alexa never
touches that control, which is why EchoMuse sounded worse than stock when
turned up. The range now stops at the codec's unity gain, so the loudest
setting is quieter than it was and everything below it is cleaner.

The percentage Home Assistant shows also moved: a device at the same
physical level reads a higher number than before, because the scale no
longer includes a stretch that only distorted. Nothing changed about how
loud it actually is. If you have an automation with a volume threshold in
it, check that threshold.

The physical buttons step 1dB per press across the audible range, 35
presses from barely audible to full. They don't go all the way to silent; to do
that, set the volume to 0% in Home Assistant. The mute button is for the
microphones and doesn't silence the speaker. The cyan ring spans that same range in 36 states, three
brightnesses for each of its 12 lights, so every press moves it by one.

Home Assistant's percentage covers the same range: 0% is silent, 1% is the
quietest button step and 100% the loudest, and every percentage lands on a
button step, so a volume set from Home Assistant shows the same ring as the
presses that reach it. Music Assistant over Sendspin uses the same scale.

**Volume button sound** plays a short, low beep with a quick decay at the newly
selected volume when you change it with the Dot's physical buttons while the
speaker is idle. It stays silent for Home Assistant volume changes and while
voice or music is already playing. Pressing Volume Up again at maximum replays
the beep so the upper limit is audible. The switch follows the Playback
section's Fleet / Device scope and is on by default.

Mute is remembered too, but by the device itself: a muted Dot stays muted
through reboots, power cuts, and firmware updates — red ring and all —
whether or not the controller is reachable.

---

## 02 — Wake word

How the device decides you said the magic word. By default the Dot does this
work itself and sends nothing until it hears the word. The controller can do
it instead, with the Dot streaming audio to it all the time; see **Wake word
detection** below.

### Wake word model
Which word wakes it: Hey Jarvis, Alexa, Hey Mycroft, or Hey Rhasspy. These
are pre-trained recognisers — you're picking a word, not training anything.
Pick one that doesn't collide with words you say a lot (and if your
household still talks to real Alexas, don't pick Alexa).

Want your own word? Train a model with `oww_forge/` (see its README), then
use the **+ Custom model** tile to upload the `.onnx` — it's stored in the
controller's data volume and appears as a tile next to the stock words.
Choosing any tile, stock or custom, changes nothing until you press **Save &
push to fleet** (Fleet Config) or **Push config** (an Echo's own settings).
The `×` on an unselected custom tile
deletes it. The upload is checked first: a file that could not run as
a wake word model is refused with the reason. That shows the model can run;
whether it hears its word is for you to test by saying it.

**If the device does its own wake word detection** (see *On-device wake
word*), it needs the recogniser on it before it can listen for that word.

All four stock words are installed during provisioning, so switching between
them is instant and needs no copy. A **custom** model is copied across when you
select it: the device carries on answering to its **current** wake word until
the new one arrives — usually a few seconds — and if the copy fails it stays on
the word it already has and the log says why. It is never left listening for a
word it does not have.

Devices provisioned before this was added get the missing stock recognisers
automatically the next time they connect.

**Changing the wake word briefly reconnects the device in Home Assistant.**
Home Assistant only reads a satellite's wake word configuration when it
connects, so the controller drops and remakes that connection to make the new
name show up. It takes a few milliseconds, but during it **every entity for
that device goes unavailable and comes straight back** — the voice assistant,
the media player, the action button, the ambient light and temperature
sensors and the Microphone Muted sensor.

That matters if you have an automation using a **state trigger** on any of
them: coming back online is a state change, and the automation will fire. The
action button's event entity is the one people hit, because a returning event
entity restores its last event and looks exactly like the button being pressed
again. Exclude the transition:

```yaml
trigger:
  - platform: state
    entity_id: event.your_device_action_button
    not_from:
      - unavailable
      - unknown
```

Nothing is wrong with the device when this happens, and it only happens when
you change the wake word.

### Arbitration window
With more than one Echo, saying the wake word in earshot of two of them
used to start two competing conversations. Now **one answers**: the Echo
that heard you loudest, which is normally the one in the room you are in.
Any other Echo that heard the same word within this window (default 700ms)
quietly stands down.

Choosing takes a moment. With two or more Echoes online, a wake waits up to a
quarter of a second so that every Echo that heard it is counted. With one
Echo there is no wait. The window itself only decides how long afterwards a
second Echo counts as "the same utterance". `0` disables arbitration.

Before controller 2.26.0 the first Echo to hear the word answered.
[listening.md](listening.md) has the reasons that changed.

### Wake sound
Plays a short rising tone when the Echo hears the wake word. Off by
default, because it adds a beat between the wake word and the request. It's
there first as an accessibility option: without it the ring is the only sign
the Echo is listening, which is no help from the next room or to someone who
cannot see it.

**Wake sound level** sets it to Quiet, Medium or Loud. The level is the
same whatever the Echo's volume is set to, so a turned-down Echo still
confirms it heard you.

Only the Echo that answers plays it: one that stands down for another (see
**Arbitration window**), or that has no Home Assistant behind it, stays
silent. That means the Echo waits to hear back from the controller first,
one network round trip. Needs firmware that announces `wake_cue`; on older
firmware the toggle is disabled and says so.

### Follow-up listening time
How long you have to start answering when Home Assistant asks you a question,
from 1 to 15 seconds (default 5). It only covers the wait: once you start
talking, you have up to 20 seconds. A longer time keeps the microphone open
longer when nobody answers. The wake word and the action button always wait
5 seconds.

On older firmware the Echo always waits 5 seconds while it listens for the
wake word itself, so the setting is disabled and says so.

### Sensitivity (Precise ↔ Eager)
The confidence bar the recogniser must clear.

- Toward **Precise**: fewer false wakes (it triggering off the TV), but it
  may ignore you sometimes.
- Toward **Eager**: catches you more reliably, but expect the occasional
  ghost activation.

**How to tune it**: if you're being ignored, move one step toward Eager. If
it wakes up when nobody spoke, hover over that turn on the Activity tab: the
detail line shows its score against the threshold, and a score just over it
means one step toward Precise should stop it. With wake word detection on the
controller, the Activity tab also counts **near-misses** (moments where the
score came close but didn't trigger); an Echo listening on its own shows
`—` there, because the controller scores nothing from it.

### Barge-in
Lets the wake word **interrupt the assistant mid-turn** — say the wake word
while it is reading you a paragraph (or still thinking about your last
question) and it stops and listens. **Turn on Echo cancel (AEC) first**:
barge-in works by leaving the microphones live while the device speaks, and
AEC is what stops it hearing itself. On an Echo set to **On this Echo** it is
the Echo that listens for the interruption, and nothing is sent while the
reply plays unless it hears the wake word.

The **barge threshold** is the wake confidence required during playback, and
counter-intuitively it sits *lower* than the normal wake threshold. The
speaker is far louder at the microphones than you are, so your voice scores
lower over playback than it would in a quiet room — around 0.3 to 0.5
measured, against 0.5 for an ordinary wake.

**The default is 0.25, raised from 0.05.** The old value was chosen against
short replies and it did not survive long ones: asking for a story, the
assistant's own narration scored up to 0.18 and interrupted itself
mid-sentence. Continuous speech simply offers more chances to briefly sound
like a wake word. Two consecutive detections are now required as well, which
is what makes a single stray frame harmless. One detection at the normal wake
threshold still counts on its own: under the echo a real wake word often
reaches it for a single frame, and the reply alone does not.

If a response ever cuts itself off, raise this. If interrupting stops working,
lower it — but check whether AEC is on first, since that is the more common
cause.

**During the silent *thinking* pause the normal wake sensitivity applies
instead** — nothing is playing, so the low threshold is not needed there.

> **This only became true in 2.21.0.** Until then a separate, lower bar
> applied while the Echo was thinking, and it sat inside the range ordinary
> room noise reaches — so background sound could cancel the question you had
> just asked and reopen the microphone at you, before anything had been
> transcribed. Measured across 505 near-misses and 30 real detections on this
> hardware: no genuine wake word scored below 0.502, and noise reached 0.462.
> The lower bar was compensating for a fault that had since been fixed
> elsewhere. Note that **Barge threshold** never governed the thinking phase,
> so raising it was not the fix and lowering it now costs nothing here — the
> old tier was derived from the *wake* threshold instead.

**What happens after you interrupt.** The device stops talking and listens
straight away — say the wake word and your new command in one breath and it
hears both, without waiting for a second prompt. This only started working
properly in 2.20.1: before that the interrupt cut the response off but the
command that followed was never picked up, so you had to wait and ask again.

**Interrupting cannot be taken back.** If you say the wake word and then stay
quiet, the original answer is gone rather than resumed — Home Assistant has no
way to restart a reply it has already abandoned. The turn just ends quietly.

### Speex denoise
Runs a noise cleaner on the audio *only for wake-word scoring* (your actual
commands are untouched). Worth trying in rooms with constant background
noise (TV, air-con) if wake detection is unreliable there. Off by default —
it's a "try it and compare" option.

### Wake word detection
Where the wake word is heard. Set per Echo; two choices.

- **On this Echo** (default for new installs) — the Echo listens for the
  wake word itself and **sends nothing until it hears it**. Then it sends
  what you say until you stop speaking, and goes back to listening on its
  own. Talking over a reply (barge-in) is also heard on the Echo.
- **On the controller** — the Echo **streams its microphone to the
  controller all the time**, on your network, and the controller listens.
  This is how EchoMuse worked before private listening, and installs from
  before it keep this setting until you change it.

### Wake-word sample capture
For collecting examples to improve a custom wake model, enable **Save
wake-word samples** under Config → Wake word. It works only with **Wake word
detection** set to **On the controller**. The controller keeps a short
in-memory audio buffer and saves a clip when its score reaches **Minimum
sample score**, plus every actual wake trigger. In the developer diagnostic
mode (shown as **Diagnostic (streams)**) it also saves crossings reported by
the Echo. A clip starts about 3 seconds before the score that opened it. A
trigger clip then keeps about 0.5 seconds after the crossing, so it can be
replayed through the model. That half second can include the start of the
command spoken after the wake word. Capture writes only these bounded clips;
it does not continuously write room audio to disk.

Review clips in the device's Activity panel. Label each as **Wake word**,
**Not wake word**, or **Unsure**. This makes a reviewable set of positive and
negative examples; it does not train or change the model automatically.
Labeling also copies the clip into a permanent, uncapped store on disk,
organised by label, alongside its score and model as a small metadata
file — so a clip worth keeping survives the per-device limit below rather
than eventually being pruned with everything else. Capture is off by default,
and clips are admin-only because they may contain ordinary speech. A phrase
that scores below the chosen minimum on both detectors will not be captured.

Both the reviewable clips and the labeled archive are plain WAV files on
disk, in `data/recordings/wake_samples/` and
`data/recordings/wake_samples_archive/<label>/` respectively — never
uploaded anywhere. The controller retains **50 clips per Echo** in the first
folder, oldest pruned automatically (on Early Access, **Clips kept per
device** sets it, from 10 to 500); the second has no limit and
nothing removes from it. Turning capture off stops new clips immediately but
leaves existing ones, reviewable or archived, exactly where they are.

Under the setting, a line says what the Echo is actually doing right now,
from its own report rather than from the setting: listening privately,
streaming, or **button only** with the reason. The home screen has one line
for the whole fleet — for example *1 of 3 Echoes streams all the time*. The
full rules, including exactly when audio leaves an Echo, are in [listening.md](listening.md).


Things to know about **On this Echo**:

- **It needs files on the Dot** that aren't part of the firmware — ONNX
  Runtime plus the wake-word models, about 15MB, in
  `/data/local/share/echomuse/oww`. The controller installs them when the Echo
  connects. Until they are there the Echo is **button only**: it does not
  quietly fall back to streaming, and the dashboard says why.
- **It costs the Echo about 0.4 of a CPU core, all the time**, because it is
  now doing the listening. The Dot 2 has room for it; the **Resources** panel
  on the Status tab shows it.
- **It needs recent firmware.** Older firmware streams in every mode, and the
  dashboard shows it as streaming with "update the firmware for private
  listening" until you do.
- **A false wake sends a few seconds of audio you did not intend.** That is
  true of every wake word system, Amazon's included.
- **Activity has no controller score for these turns**, and the near-miss
  counter shows `—`: the controller never hears the audio, so there is
  nothing to compare.

**Mixed fleets are fine.** When one utterance wakes more than one Echo, the
one that *heard* you first answers, whichever side detected it — claims are
compared by when the audio was captured, not when the message arrived, so a
slow link no longer hands the answer to the wrong room.

---

## 03 — Microphones

How your voice gets captured. These settings were tuned carefully — the
presets are the only part most people should touch.

### Pickup presets (Omni / Front / Rear)
The Dot has 7 microphones. During a command, it can favour the mic closest
to your voice:

- **Omni** — use the centre mic for everything. The safe choice; also the
  fallback if directional pickup ever misbehaves.
- **Front / Rear** — permanently favour one side. For Dots against a wall or
  next to a TV: point the pickup *away* from the noise.
- With directional pickup on and no fixed direction, the device picks the
  mic automatically at each wake — see the pipeline doc's "lock-back"
  section.

### Advanced (inside the Microphones section)

**MICPGA / Digital gain** — hardware amplifier levels inside the Dot's audio
chips, matched to Amazon's own factory values. *Leave these alone* unless
you're deep-diving; wrong values can distort every mic at once.

**Mic gain (dB)** — the software gain applied to the raw 24-bit microphone
signal before anything else hears it. Default **24dB**, chosen from real
measurements (the Dot's raw capture is extremely quiet — without this boost,
speech recognition regularly failed). Raise only if a device in a very large
room still tests quiet; the device reports "clipped" samples in its log if
you've gone too far. Lower toward 0 if you ever see clipping.

**Beam angle / Beamforming** — the raw controls behind the pickup presets.
Beam angle `-1` means "choose automatically at each wake"; any other number
fixes the pickup direction in degrees (0 = the side with the volume-up
button, clockwise). The presets set both of these for you.

**Noise suppression** — cleans the audio sent to speech-to-text (and only
that — wake-word listening is untouched). It uses a small neural denoiser
(DTLN) running on the controller, so there's no load on the Dot. Helps most
with *steady* noise — fans, air-con, appliance hum — in rooms where
transcripts come back garbled. It does not remove other people talking or
the TV; pointing the beamformer away from them is the tool for that. Off by
default — turn it on per device and compare transcripts.

Suppression is limited to 20 dB, so a passage the denoiser judges to be noise
is pushed well down rather than removed outright. Before that limit existed it
could silence quiet speech completely — a word or two vanishing mid-sentence
rather than sounding muffled.

**Echo cancel (AEC)** — teaches the mics to *subtract the Dot's own voice*
from what they hear. Benefits: the device can hear you properly during and
right after its own responses (follow-up questions work much better), its
own speech can't confuse the listening logic, and it's what makes barge-in
possible. Off by default; turn it on per device and check the `[aec] att=`
lines in the device log show attenuation climbing during a response. Two
tuning knobs:

- **AEC delay** — alignment between what was played and what the mics
  heard. **Leave it at 0** — that's the measured correct value for this
  hardware (the mic pipeline's own buffering absorbs the speaker latency).
  Raising it can silently disable cancellation entirely.
- **AEC tail** — how much room echo/reverberation the canceller models.
  Default 300ms; raise toward 500 in big empty-sounding rooms.

**Save utterances** — keeps the audio of recent voice turns so you can
*listen* to what was sent for transcription. The **Activity** tab then shows
a ▶ (play here) and a ⤓ (download the WAV) on every turn that has a
recording.

What's saved is the audio **exactly as speech-to-text received it** — so if
**Noise suppression** is on, you're hearing the cleaned-up version, not the
raw microphone. That's deliberate: when a transcript comes back wrong, the
only recording that can explain it is the one the recogniser actually heard.

This is the honest way to answer "is my microphone any good?". Without it
you're guessing from a garbled transcript, which can't tell you whether the
room was noisy, the gain was too low, or the denoiser chewed a word. Thirty
seconds of listening usually settles it — and it's the only sensible way to
A/B **Mic gain**, the pickup presets, or **Noise suppression**, since you can
compare the same phrase before and after.

**Off by default, and worth thinking about before switching on.** The
controller stores no speech unless you turn on this setting, **Save wake-word
samples** or **Save wake clips**. What this one keeps:
the **last 10 turns per device**, as plain WAV files in the controller's data
folder, each overwritten as newer ones arrive. Only the audio sent for
recognition is saved — never the always-on wake-word listening, which is
discarded continuously and never written anywhere.

Turning the setting back off stops new recordings immediately, but **leaves
the ones already saved where they are** — deliberately, so that switching off
doesn't destroy samples you were part-way through comparing. They stay until
newer recordings push them out (which needs the setting back on) or you
delete the device, which removes its recordings too. To clear them out sooner,
delete the files from the controller's `data/recordings/` folder.

A turn recorded a while ago may show no buttons — that just means its
recording has aged past the last 10 and the turn history has outlived it.

**Wake word microphone** — which of the seven microphones listens for the
wake word. **Centre** is right for nearly every Echo. MK1 to MK6 are the six
around the edge, for an Echo whose centre microphone has failed and no longer
wakes. Older firmware ignores it, and shows the control disabled.

---

## 04 — Ring

The colours the LED ring uses during conversations. Scenes apply
instantly and can differ per device. On current firmware (v2.9+) the
device animates the ring itself — the controller sends one "play this
animation" instruction per state change, so the spinner stays perfectly
smooth regardless of WiFi or controller load, and while a response is
speaking the ring **throbs in time with the audio** (brightness follows
the actual level coming out of the speaker). If the controller ever
vanishes mid-conversation the ring times itself out rather than spinning
forever. Older firmware falls back to controller-rendered frames.

- **Standard** — the classic green.
- **Airy** — a pale, calm sky blue.
- **Malevolent** — deep crimson listening ring with an ember spinner.
- **Pride** — a rotating rainbow.
- **Custom** — pick your own **Listening** (solid ring while recording) and
  **Thinking** (spinner while processing) colours.

Two things never change, in every scene: the **red mute ring** (a solid
red ring means the microphones are off — it's a privacy indicator, not
decoration) and the cyan volume arc. The Malevolent scene listens in a dark
crimson, which can look similar across a room. The directional "which mic is listening" highlight
also adapts automatically: it brightens the scene's ring colour rather than
painting green.

The volume arc holds the ring for about two seconds so a turn animation
can't wipe it the instant it appears — but **pressing the action button
cancels it immediately**, so adjusting the volume and then talking to the
device still shows you the listening ring straight away.

**Remote volume arc** is an opt-in accessibility setting. When enabled, a
volume change from Home Assistant, an automation, the EchoMuse dashboard, or
another remote player shows that same cyan arc. It is off by default because
remote changes can otherwise make the ring light unexpectedly. Physical
volume buttons always show the arc. Setting volume to zero (including Home
Assistant mute), repeating the current level, and restoring the saved volume
at boot never do. Older firmware shows the setting disabled until updated.

### Remote volume arc
The physical volume buttons always show the cyan level arc. With this on,
the arc also shows for about two seconds when the volume is changed from
somewhere else: Home Assistant, Music Assistant, an automation. Off by
default. It never shows for volume zero (which is how Home Assistant mutes),
for a repeat of the current level, or when the level is restored at start-up.
Older firmware cannot do this, and shows the switch disabled.

### How a turn ends
The ring tells you *why* a conversation stopped, using rhythm rather than
colour (red, orange and cyan already mean mute, no-controller and volume):

- **One slow throb** — the device was listening and heard nothing.
- **A few quick blinks** — something went wrong (Home Assistant errored, or
  no speech came back).
- **All lit for about a second, then dark**: your assistant finished and had
  nothing to say.
- **Two orange pulses**: the Echo heard you, but Home Assistant isn't connected
  to it.
- **Ring simply goes out** — normal end, or you cancelled it yourself.

The ring also now clears when the audio *actually* finishes, rather than
when the controller estimates it should have. On a slow WiFi link the old
estimate could clear the ring several seconds before the Dot had stopped
talking.

### Meter response (Advanced)
While a response plays the ring throbs with the live speaker level. The
**Advanced** panel here shapes how hard it throbs — the device renders it
locally, so changes apply on the next response with no restart:

- **Decay** — how fast it falls. Higher tracks individual syllables; lower
  reads as a slow swell.
- **Attack** — how fast it rises on a peak.
- **Gamma** — contrast. Higher makes the swing more visible.
- **Floor** — brightness during silence. `0` goes fully dark between words.
- **Reference** — the speaker level mapped to full brightness. Lower is more
  sensitive.
- **Curve** — below `1` lifts quiet consonants into view.

These are taste settings, which is exactly why they're adjustable here
rather than baked into firmware. The defaults are tuned for speech; if the
ring looks too static, raise **Decay** and **Gamma** first.

## 05 — Advanced

Everything in this section affects **only button-press conversations**
(tapping the action button to talk without a wake word — a *hold* is a
separate gesture that fires an event in Home Assistant instead). Wake-word
conversations ignore all of it — they're managed by Home Assistant's own
speech detection.

While the mic is muted a tap does nothing, but a hold still fires its event:
the mute silences speech, not the button.

### Make the tap an event instead

**Tap sends an event** (`buttonSingleTapEvent`) — turns a tap into a Home
Assistant event rather than the start of a conversation, so you can bind it to
anything you like. With it on, the device no longer starts a voice turn from
the button at all; the wake word is untouched, and a hold still fires `long`.
A tap fires while muted too, for the same reason a hold does — it's an event,
not speech.

Needs firmware v2.10.0 or newer. On older firmware the toggle is disabled and
says so.

**Bind destructive automations to the hold, not the tap.** The button has no
authentication, and a speaker sitting on a counter is a great deal easier to
tap by accident than to hold for three quarters of a second.

**Multi-tap window** (`buttonMultiTapMs`) — set it above zero and taps are
grouped into `single`, `double` or `triple`. The cost is that *every* tap is
delayed by this window, because a tap can only be called single once no
second one follows.

**Use 350ms.** Below about 300ms it fights both human timing — double taps
land roughly 150–400ms apart — and network jitter, because the gap is
currently measured when the taps reach the controller rather than on the
device. On a busy or distant device you may need more. Zero disables
grouping, and a tap fires `single` immediately.

### Turn processing

**Auto gain (AGC)** — automatically levels your voice volume on button
turns, so whispering and shouting come out similar. Harmless here; it's
deliberately never applied to wake-word listening (automatic gain drifting
with room noise was the root cause of a "stops responding after a few days"
bug, and it stays banished from that path).

### Speech gate

Decides when a button-press or follow-up utterance starts and stops. On
current firmware the Dot decides "is this speech" with a small speech model
(Silero) once the controller has installed it alongside the wake word files,
so loud non-speech — music under a duck, a fan, the TV — no longer holds a
turn open. The **Threshold** below is then only its fallback, used until the
model is installed; the two gate timings apply either way.

- **Threshold** — how loud counts as "speech". Measured in pre-gain units
  (the mic gain doesn't change what this number means). The default 0.001
  was validated by measurement; raise slightly (0.003–0.005) only in
  genuinely noisy rooms.
- **Speech gate (ms)** — how much continuous speech opens the gate. Higher =
  ignores brief noises, but clips fast talkers.
- **Silence gate (ms)** — how much silence ends your turn. Higher = you can
  pause mid-sentence without being cut off; lower = snappier responses. 900ms
  default; raise to ~1200 if you get cut off mid-thought.

Note (v2.9.4): these two timings now behave exactly as configured. Older
firmware quietly applied them ~5× longer than the number said (a counting
bug against the mic's real batch size), so button-press turns used to hang
on for a few seconds of silence before ending — if turns feel snappier
after updating, that's why, and if a slow talker now gets clipped, raise
the silence gate.

---

## 06 — Bluetooth

**Bluetooth proxy** — turns the Dot into a Home Assistant Bluetooth proxy.
The device passively listens for Bluetooth Low Energy advertisements
(presence beacons, BLE temperature/humidity sensors, phones and watches for
room-presence systems like Bermuda) and forwards them to Home Assistant.

In Home Assistant the proxy appears as a **separate ESPHome device** (named
`<label> BT Proxy`), independent of the voice assistant — you can add,
remove, or ignore it without touching the voice satellite. Once added, its
scanner feeds HA's Bluetooth integration exactly like an ESP32 Bluetooth
proxy would, and a diagnostic sensor counts received advertisements.

Two things to know before enabling:

- Enabling **permanently switches the Dot's Bluetooth chip away from
  Android's stack** (it survives reboots). Nothing EchoMuse uses needs
  Android Bluetooth — but stock-style Bluetooth speaker pairing stops being
  possible on that device.
- On its own the proxy is **receive-only** (passive scanning). Devices that
  need a connection to read data or take commands need **Allow connections**
  as well, below.
- The Dot's WiFi and Bluetooth **share one antenna**, and scanning costs the
  WiFi link. So the scan **pauses automatically** while the Dot is hearing
  you, while a reply is arriving, and while its console or an update is
  running, then resumes; presence tracking loses a few seconds per voice
  turn.

**Allow connections** — lets Home Assistant connect to Bluetooth devices
through the Dot: smart locks, SwitchBot, anything that needs more than its
advertisements. Off by default. It needs **Bluetooth proxy** on, and firmware
that supports it (the toggle says so when it does not).

Turning it on changes one thing you have to act on: **the proxy's Home
Assistant connection becomes encrypted, and Home Assistant will ask for an
encryption key.** Save the setting, press **Show encryption key** under the
toggle (admin only), and paste it into Home Assistant when the `<label> BT
Proxy` device asks to be reconfigured. Until you do, that proxy stops
delivering advertisements too, because Home Assistant cannot connect to it.
The key stays the same for that Dot from then on.

The key is required, with no option to skip it: a connection can operate
whatever is at the other end, and without it anything on your network could
use the proxy to do so. Treat the key like a password. Turning connections
off again makes the proxy unencrypted and ends any open connection.

Limits to know:

- **Three connections per Dot** at a time.
- **No pairing.** Devices that require Bluetooth pairing (bonding) will
  refuse; most locks and SwitchBot devices encrypt in their own app layer
  and do not need it.
- **A held connection costs presence tracking.** The scan shares the radio
  with the connection: the Dot catches roughly half as many advertisements
  while a connection is open. A connection goes to a slower rhythm after
  five seconds idle to keep that cost down, so the first command after a
  quiet spell takes about a second.
- Connections end when the Dot loses its controller, and Home Assistant
  reconnects them.

Diagnostics live on the device's **Status tab** (Bluetooth proxy panel):
scanner state, advertisements seen, nearby device count, and whether Home
Assistant is connected and receiving.

## 07 — Sendspin

**Sendspin player** makes the Echo a [Sendspin](https://github.com/Sendspin/spec)
player, so Music Assistant can put it in a group with other speakers and play
to all of them in sync. Music Assistant connects to the Echo directly; the
controller only turns the player on and shows its status. It needs Music
Assistant 2.10.7 or later.

To set it up:

1. Turn on **Sendspin player** for the Echo. Music Assistant finds it on the
   network within a few seconds, listed under the Echo's name.
2. Press **Show pairing token** under the switch, then **Copy**.
3. In Music Assistant, open the player and pair it with the token.

The token pairs the Echo with a server, so treat it like a password. Anyone
who has it can pair with that Echo. Pairing is remembered on both sides, so it
is a one-time step per Music Assistant install.

**Play without pairing** skips the token: any server that Music Assistant's
operator approves can play. It is off by default, because without pairing the
Echo cannot tell a real server from anything else on your network claiming to
be one.

Things to know:

- **Music from Home Assistant wins.** Asking the Echo for music by voice, or
  playing to its Home Assistant media player, takes the speaker. The Echo
  leaves its Sendspin group, and Music Assistant does not put it back by
  itself. Start the group again from Music Assistant.
- **Voice still ducks the music.** A wake word lowers synced music exactly as
  it lowers other music, and the other speakers in the group carry on.
- **One volume.** Music Assistant's volume slider for the Echo is the Echo's
  own volume: moving it moves Home Assistant's slider too, and the Echo's
  buttons move both. Music Assistant's mute silences only the synced music;
  the Echo's mute button still mutes the microphone.
- **It needs the controller.** When the Echo loses its controller (the ring
  pulses orange) it stops playing and leaves its group, and Music Assistant
  reconnects it once the link is back.
- **Mono.** The Echo asks for one channel, which is what its speaker plays.
- The player listens on port **8928** and advertises itself over mDNS as
  `_sendspin._tcp`. The connection is encrypted.
- Decoding and decryption cost about 4% of one CPU core while playing,
  measured on a Dot.

---

## WiFi (device page → Config tab, top section)

Move a device to a different WiFi network without touching ADB. The section
at the top of the Config tab shows the current network, signal, and IP, lets
you scan for visible networks, and switches with a confirmation step.

The switch is designed to be **unbrickable**: the device applies the change
itself and must pass three checks — join the network, get an IP, and
**reconnect to this controller** — before the change is kept. Fail any of
them (wrong passphrase, DHCP trouble, or a network that works but can't
reach the controller, like an isolated guest VLAN) and it automatically
restores the previous network and tells you why. Even a power cut
mid-switch recovers: an unconfirmed change is rolled back on boot. Allow
about two minutes for the device to drop off and come back.

### Static controller endpoint

Devices normally find the controller with link-local mDNS. If a device
reaches the controller through a routed tunnel or an isolated VLAN where mDNS
cannot cross, list the controller's address under **Config → Advanced →
Controller address**. It applies to the whole fleet, with no per-device
override:

- Each entry is an IP address or a host name, with the device port and the
  encrypted (TLS) port. They start as this controller's own; a TLS port of `0`
  means that address has no encrypted listener.
- Echos try the addresses in order, twice each, then look for the controller
  by mDNS once before starting again. A wrong address therefore slows a
  reconnect down; it cannot leave an Echo unable to find its controller.
- Saving writes the list to every connected Echo straight away; the rest get
  it when they next connect. An Echo uses it from its next reconnect, with no
  restart. The provisioning wizard writes it to a new Echo as it stands when
  the wizard runs.
- Needs firmware v2.16.0 or later. Older firmware ignores it and uses mDNS.

The list lands on the device as `/data/local/etc/echomuse/controller.json`,
which the firmware re-reads on every reconnect attempt. You can still write
that file by hand, for example to turn the mDNS fallback off for a test fleet
that must never reach another controller:

```json
{
  "endpoints": [
    {"host": "192.0.2.10", "port": 8767, "tls_port": 8770},
    {"host": "controller.example.internal", "port": 8767, "tls_port": 8770}
  ],
  "mdns": false
}
```

The dashboard list wins. While it is empty the controller leaves a
hand-written file alone; once you set a list, it replaces the file on every
Echo, including any hand edits. The provisioning wizard goes further: it
writes the list as set, and with none set it removes any `controller.json`
the device already has, so a device from a previous setup cannot carry
another controller's addresses.

---

## Controller settings (the `.env` file)

These are set once, on the server, and need a controller restart to change:

| Setting | What it is |
|---|---|
| `SERVER_IP` | The controller computer's LAN IP — what devices are told to connect to. Leave it empty to detect it from this host; the controller refuses to start rather than advertise an address it had to guess at, and warns if the detected one looks like a container bridge. mDNS is advertised on this address's interface only, so Home Assistant has to be on the same network to discover the Echoes; if the address is not one of this host's, the controller says so in its log and advertises on every interface. |
| `DB_PATH` | Where the database is kept. The device certificates and recordings are stored beside it. The published image defaults to `/app/data/echomuse.db`, the folder the compose files mount, so it survives an update with or without a `.env`. Bare-metal installs should set it. |
| `SERVER_TLS_PORT` | Encrypted device link (wss) port — default 8770, `0` disables. Don't set `0` once Echoes are paired: an Echo holding credentials will not fall back to the plain link. Devices switch to it automatically once they hold credentials: from the wizard, from approving a new device, or from pairing (hold the Echo's action button 7 s, or 5 s on firmware before v2.19.0, then **Approve pairing**). |
| `REQUIRE_DEVICE_TLS` | Set to `1` **only after every device shows "wss (TLS)"** on its Status tab — from then on the controller rejects unencrypted or tokenless device connections. |
| `EM_EXTRA_CA_CERT` | Path to a PEM CA certificate to trust — needed if Home Assistant, or a media server you stream from, is served over HTTPS with your own internal certificate authority. See below. |
| `EM_TTS_WAIT_TIMEOUT` | Seconds to wait for Home Assistant's reply to begin before giving up on the turn — default 30, at most 120. Raise it if your conversation agent uses tools and needs longer. The add-on has the same setting as **Reply wait (seconds)**. |
| `EM_OWW_RUNTIME_DIR` | Run from source only: the folder holding the ARM ONNX Runtime and models the controller installs on each Echo for on-device wake word. The image keeps them in `/app/models/oww_runtime`, which a source install does not have. Not used by the image or the add-on. |

See `.env.example` for the complete list with comments.

### Single sign-on (OpenID Connect)

The dashboard can sign people in through an OpenID Connect provider such as
Authentik, Keycloak or Authelia, instead of (or alongside) its own
passwords. Roles follow group membership at the provider, and an account is
created the first time someone signs in.

Set these on the controller, and restart it:

| Setting | What it is |
|---|---|
| `OIDC_ISSUER` | The provider's issuer URL, which has a `/.well-known/openid-configuration` beneath it. Must be `https` (plain `http` only for `localhost`). Setting it turns single sign-on on. |
| `OIDC_CLIENT_ID` / `OIDC_CLIENT_SECRET` | The client you registered for EchoMuse. Register it as a confidential client using the authorization-code flow. |
| `OIDC_REDIRECT_URI` | `https://<where you open the dashboard>/api/auth/oidc/callback`. Register exactly this at the provider. |
| `OIDC_ADMIN_GROUPS` | Comma-separated group names whose members become **admin**. |
| `OIDC_READONLY_GROUPS` | Comma-separated group names whose members become **read-only**. |
| `OIDC_GROUPS_CLAIM` | The ID token claim that lists a person's groups. Default `groups`. |
| `OIDC_SCOPES` | Default `openid profile email groups`. |
| `OIDC_PASSWORD_LOGIN` | `false` removes the password form and refuses password sign-in. Default `true`. |
| `OIDC_SESSION_HOURS` | How long a single sign-on session lasts. Default 12. A change to someone's groups takes effect when their session next signs in, so this is the longest a removed person keeps access. |
| `OIDC_BUTTON_LABEL` | The text on the sign-in button. Default "Sign in with SSO". |

What to know before turning it on:

- **A person in none of the listed groups cannot sign in.** There is no
  default role. Removing someone from the group at the provider is how you
  remove their access.
- **An admin group wins** over a read-only group when someone is in both.
- **The role is set by the provider at every sign-in.** It cannot be edited
  on the Users tab for these accounts, which are marked "SSO".
- **Accounts are tied to the provider's stable user id**, not the name, so a
  rename at the provider does not create a second account.
- **Keep a local admin.** Leave `OIDC_PASSWORD_LOGIN` on, or at least keep one
  password account, until you have signed in by single sign-on and seen it
  work. If the provider is down, that account is the way back in, but only
  while `OIDC_PASSWORD_LOGIN` is on. With it `false`, the way back is to
  unset it (or `OIDC_ISSUER`) and restart the controller.
- **Start sign-in from the address in `OIDC_REDIRECT_URI`.** The browser is
  sent back to exactly that host, and the cookie that ties the return trip to
  the sign-in belongs to the host you started from. Starting from a different
  address (the controller's bare LAN IP, say) ends in "That sign-in expired".
- A half-set configuration is logged and ignored, so a typo leaves you with
  the password form rather than locked out.

### Encrypted device link

The controller generates its own certificate authority on first start
(stored in `tls/` next to the database) and listens for encrypted device
connections alongside the plain ones. Each device gets two credentials —
the CA certificate and a private token — installed automatically by the
provisioning wizard, or given to an existing device by pairing: hold its
action button for 7 seconds (5 on firmware before v2.19.0), then press
**Approve pairing** on its Status tab (**Pair** there, on firmware too old to
ask). A device with credentials connects
encrypted from its next reconnect; the Status tab's **Link** row shows
which mode each device is using. Once the whole fleet shows `wss (TLS)`,
set `REQUIRE_DEVICE_TLS=1` to lock out unencrypted connections entirely.

### Home Assistant behind a private certificate authority

If Home Assistant is served over HTTPS with a certificate from your own
internal CA, EchoMuse cannot fetch the spoken response and **every turn ends
silently** — the controller starts normally, the Echo wakes, and no audio
arrives. Nothing on screen explains it; the failure is a certificate
verification error in the log.

**Try this first, because it needs no certificate.** If Home Assistant itself
still listens on plain HTTP and something in front of it (a reverse proxy,
Nginx Proxy Manager, Cloudflare) handles TLS, set Home Assistant's **internal
URL** to `http://<its-address>:8123`. Home Assistant builds the audio URL from
that setting, so it becomes a plain local fetch and the problem disappears.
EchoMuse is on your own network and the hop is local, so nothing is lost.

**If Home Assistant itself is configured with `ssl_certificate`**, give
EchoMuse the CA:

- **Add-on** — put the CA certificate (PEM format) in Home Assistant's `ssl`
  folder, then set the **Private CA certificate** option to
  `/ssl/<filename>`. The add-on reads that folder read-only.
- **Container** — mount the certificate and set `EM_EXTRA_CA_CERT` to its path
  *inside* the container:

  ```yaml
  volumes:
    - /path/to/internal-ca.crt:/certs/internal-ca.crt:ro
  environment:
    - EM_EXTRA_CA_CERT=/certs/internal-ca.crt
  ```

It must be a **PEM** file — the `-----BEGIN CERTIFICATE-----` kind. If yours is
DER, convert it first:

```bash
openssl x509 -inform der -in ca.der -out ca.crt
```

If the file is missing, unreadable or not PEM, the controller **refuses to
start and says which**, rather than starting and failing on every voice turn
afterwards with an error nothing connects back to this setting.

**Media playback verifies too.** The media player fetches its streams —
Music Assistant, radio, anything handed to `play_media` — through ffmpeg,
which used to accept *any* certificate on HTTPS URLs (an ffmpeg build
default nobody would have chosen). Media URLs are now verified like every
other fetch. A stream served over HTTPS with a private CA needs the same
setting as above; when a stream is refused, the log says so and points
here.

## What leaves your network

EchoMuse has **no telemetry**. There is no usage reporting, no analytics, no
crash reporting and no install counter. Nothing reports which features you
use, how many devices you have, or that you installed it at all. This is a
deliberate decision rather than an omission: the project exists to take a
cloud voice assistant off your network, and quietly adding a ping home would
undo the reason to run it.

A consequence worth stating plainly: **nobody, including the maintainers, can
tell how many people use EchoMuse.** Adoption is guessed at from GitHub stars
and release download counts, which is the trade being made.

### The one outbound connection

The controller contacts `api.github.com` once an hour to ask what the newest
release is, so the dashboard can tell you an update is available and show its
notes. When you choose to update a device, the firmware binary is downloaded
from `github.com` at that moment.

That is the whole of it. The request carries no identifiers — it is an
ordinary unauthenticated API call — but like any request it does reveal your
public IP to GitHub, the same exposure as a `git clone` or opening the repo
in a browser.

Set `update_check_interval` (seconds, default `3600`) in the system config to
change how often it runs. A long interval, say `86400`, reduces it to once a
day, and `0` turns it off entirely — the controller then makes no outbound
connection at all, and the dashboard shows whatever it last knew about
releases rather than nothing.

Re-enabling takes effect without a restart. Turning it off does not disable
the **Check now** button on the Updates tab: that is a deliberate request, so
it still asks GitHub when you press it.

> **Before controller 2.21.0, `0` did the opposite** — it removed the pause
> between checks instead of stopping them, so the controller polled
> continuously until GitHub rate-limited it. If you set it to `0` on an
> earlier version and left it there, updating fixes it; there is nothing to
> undo.

### What never leaves

- **Voice audio and transcripts.** Mic audio goes from the device to your
  controller and on to your Home Assistant, over your LAN — on an Echo set to
  **On this Echo**, only after it hears the wake word and until you stop
  speaking; on one set to **On the controller**, continuously to the
  controller. What happens next
  is whatever your Assist pipeline does — if you have configured HA to use a
  cloud speech-to-text service, HA sends it there. EchoMuse itself sends it
  nowhere but HA.
- **Saved utterance recordings** (`saveUtterances`, off by default) — written
  to disk beside the database and never uploaded. Playing or downloading them
  is **admin-only**, as is seeing the transcript text of a turn: on the Home
  Assistant add-on every household user can reach the dashboard, so read-only
  accounts get turn timings, scores and outcomes without the speech. Enforced
  on the server, not just hidden in the page.
- **Wake-word sample clips** (`wakeClipCapture`, off by default) — written to
  disk beside the database and never uploaded, same as utterance recordings
  above. Playing, downloading, labeling and deleting them is admin-only.
  Labeling a clip additionally copies it into a permanent archive on disk,
  organised by label — still never uploaded, still admin-only to reach.
  An Echo that detects its own wake word has a separate switch on its own
  page, **Save wake clips** (off by default): after each wake it also sends the
  controller the 2 seconds before it, which on a false wake is whatever the
  room was saying. Those clips are kept and reviewed the same way.
- **Device serials, WiFi credentials, network names and your fleet's
  configuration.** These live only in the controller's database.
- **Support bundles** are built only when you ask for one, and sharing the
  file is your decision. They deliberately exclude speech, transcripts,
  network names and account names — see
  [support-bundle.md](support-bundle.md).

## Notification sounds

The Notification sounds section supports fleet defaults and per-device overrides. Upload a WAV up to three seconds long (2 MB input); the browser converts it to mono 16 kHz PCM16. Clips are saved in the controller configuration and sent to supporting devices over their existing control connection. The preview plays in the browser. No recording, wake model, or media player configuration is changed.

- **Wake:** custom clip replaces the built-in wake tone. Enable Wake sound in the Wake word section. Removing the clip restores the stock tone.
- **Processing:** plays once, after speech ends, if the turn is still processing after the configurable delay (750 ms default). Pending/playing processing is cancelled when the reply begins or the turn ends.
- **Completion:** a recognized request reached the end of the intent with no speech response or pipeline error. This is confirmation of the pipeline outcome, not verification of a physical device action.
- **Error:** pipeline failures including cloud authentication errors; empty speech, duplicate wakes, and cancelled turns stay quiet.

The last three cues are silent without an uploaded clip, and have independent enable switches. Custom volume is independent of the music volume; the stock wake tone retains its own level. Use short non-speech cues to avoid self-triggering. Old firmware ignores the new configuration and device-specific controls are disabled when it is connected. Remove a clip to clear it. Uploaded cues form part of config backups; use only sounds you wish to keep in the controller's configuration.
