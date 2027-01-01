# device/CLAUDE.md — history

The why behind `device/CLAUDE.md`'s rules: incidents, measurements, worked
examples and superseded approaches, moved verbatim from it on 2026-10-28.
Each heading matches a section there. Read the matching section when changing
that area.

## Building the device binary

The Echo Dot runs FireOS 5 (API 22). Standard Go cross-compilation won't work — a custom Docker build environment is required.

**One-time setup:**

```bash
# GoTinyAlsa is a git submodule at the repo root — the wilbowes/GoTinyAlsa
# fork, NOT upstream Binozo. It carries two GetAudioStream fixes: the
# defer-in-loop leak (v2.9.2) and a fresh slice per read (fork PR #1, #607 —
# one reused buffer meant queued batches were overwritten by the next read),
# both now upstream (Binozo/GoTinyAlsa#2). It also carries a PLAYBACK fix,
# upstream since 2026-10-03 (Binozo/GoTinyAlsa#3): WriteFrames blocks signals around pcm_write (fork
# PR #2, #711). tinyalsa's pcm_write ignores the partial count a
# signal-interrupted WRITEI returns, so the rest of the buffer was silently
# dropped — ~15 audible clicks an hour per device, on every playback path,
# before; 0 after.
# Fork PR #4 (2026-11-08) added GetAudioStreamChunked for the donut loopback
# (#1139), merged with a merge commit so 990b29c, the commit EchoMuse pins,
# stays reachable from the fork's master; a squash would orphan the pin.
# Upstream does not have that one, which is why the fork stays.
git submodule update --init

# Build the compiler Docker image (from device/)
cd device
docker build -t echomuse-compiler compiler/
```

**The compiler base is pinned by DIGEST, and must stay that way.**
`compiler/Dockerfile` carries the Go toolchain (1.24.0) and NDK
(21.4.7075529) that compile the firmware, so it is the layer sitting
directly on top of FireOS 5 — a 2015 platform that cannot be upgraded. It
was `FROM ghcr.io/binozo/echogo:latest`, a third party's floating tag, and
`release.yml` rebuilds the image **from scratch on every tag push**: every
release was free to pick up a different compiler than the last, with no PR
and no CI signal. The first symptom would be a binary the hardware refuses
to run, which is the one failure here not recoverable from the dashboard.

Moving the pin needs **a real device in the loop**. The host tests and
`go vet` cannot speak to it — they run on amd64 with the host toolchain,
and this image is exercised only by `compile.sh` and `release.yml`, so a
green CI run on a pin change proves nothing about it.

**Compile:**

```bash
cd device
./compile.sh
# Output: build/server
```

`compile.sh` embeds the git version string via `-ldflags "-X .../client.Version=..."`. Dirty trees get a `YYYYMMDD-HHMM-dev` timestamp instead of the tag.

**Run Go tests (host):**

```bash
cd device
go test ./...
```

Tests only cover pure-Go logic — hardware-dependent code is not testable on the host.

**Run controller tests (host):**

```bash
cd controller
python -m pytest tests/        # needs: pytest numpy scipy pyyaml — not the full requirements.txt
```

Controller tests cover the pure-logic modules only (`em_eq`, `em_limiter`, `em_mbc`, `em_scenes`, `em_oww_models`, `em_oww_warmup`, `version`, `em_hostip`, `em_ingressauth`, and the decision modules — `em_linkauth`, `em_button`, `em_shadow`, `em_turnclock`, `em_runbarrier`, `em_announce`) — keep it that way unless you're prepared to pull openwakeword/aiohttp into the test environment. Both suites (plus `go vet`) run in CI on every push/PR (`.github/workflows/ci.yml`).

**Release:** pushing a `v*` tag triggers `.github/workflows/release.yml`, which builds the binary in the compiler image and attaches it to a GitHub release. **Tag with `git tag -a --cleanup=verbatim`** — the annotation message becomes the release body (`body_path` from `git tag -l --format='%(contents)'`), which is what the dashboard shows next to an available update. Write it for the person deciding whether to push firmware to a device they depend on: what changed, what to expect, anything required of them. GitHub's generated commit list is still appended below it. A lightweight tag yields an empty body and falls back to that list, which is a worse experience, not a broken one.

**`--cleanup=verbatim` is not optional if the notes use Markdown headings.**
`git tag -a` defaults to `--cleanup=strip`, which treats a line beginning with
`#` as a comment and deletes **the whole line** — so `## Volume` does not lose
its markers, it disappears entirely. v2.12.0 shipped that way: the notes were
structurally correct in the file, five headings gone from the published body,
and the only visible sign was a wall of paragraphs. Fixing it afterwards means
`gh api -X PATCH repos/<owner>/<repo>/releases/<id> -F body=@notes.md`
(`gh release edit` has no `--notes-file`), and re-appending GitHub's generated
commit list by hand, since the PATCH replaces the whole body.

## Device audio pipeline

Playback has a second plane: music rides `0x04`/`0x05` into its own buffer and
is mixed against voice at the ALSA write, so a voice turn **ducks** music
rather than pausing it. The rules for that mix — the constant-slew ramp, the
per-sample interpolation, `music_flush` vs `speaker_flush` — are under
"Ducking" in `controller/CLAUDE.md`.

Each mic buffer passes through, in order:

On the hardware reference the AEC stage cancels **all seven microphones**
and passes on the one the beamformer chose (see "One filter per microphone"
below); the diagram is the path the chosen one takes.

Note the real buffer cadence: GoTinyAlsa's `GetAudioStream` reads the whole ALSA buffer per chunk (PeriodSize 512 × PeriodCount 5), so the mic pipeline runs on **160ms batches of 2560 samples**, not single 32ms periods. Anything assuming 512-sample buffers must handle multiples (this silently disabled AEC for four releases — see `aec.Process`).

- **2026-11-06: the beamformer had the same bug.** `Process` decoded only the
  first 512 frames of each 2560-frame batch and stepped its smoothers, baseline
  and lock-back ring once per call, so it analysed 32ms of every 160ms and
  every time constant ran 5x long: lock-back window 10.24s (meant 2.05s),
  top-8 burst 1.28s (meant 256ms), warm-up 16s (meant 3.2s). A loud voice
  elsewhere in the room up to ~10s before the wake word could win the lock.
  It now analyses every 512-frame period in whatever it is handed, carrying a
  partial one over (`TestAnalysisIndependentOfBufferSize`). Same change:
  `angle` in auto mode was the loudest smoothed direction, not the locked
  mic, so the LED arc could point away from the audio. Found by an external
  review (Codex) of the mic pipeline.
- **2026-12-27, the ring points at the voice, no longer at the locked
  microphone** (`beamformer/pointer.go`, biscuit only). Wil: "never felt
  accurate". The microphone `Lock` picks is not a direction: on a 72mm array a
  voice is within 3dB at every microphone. 15LE, 39 wakes from one spot at 1m,
  quiet office: the pick used all six microphones and landed on the two
  nearest the talker 6 times (chance: 13).
  - Arrival times (SRP-PHAT, 500-4000Hz, 5 degree grid, loudest 25 of 63
    64ms frames) put 38 of the same 39 within 30 degrees, all seven mics;
    the firmware's six edge mics lose nothing that matters.
  - **The room before the wake is taken off as a cross spectrum.** Without
    it the pointer went to steady noise: with 15LE's own room noise raised
    9dB, 3 right, 12 wrong, 14 plain of 29 normal wakes; with it 29 right.
    Whispers in the quiet room 8 -> 28 of 30.
  - **Not over playback**: there it reads the Echo's own speaker (42 of 43
    windows of music), so any loopback in the 3.5s kept means no pointer.
  - Go code on the same recordings: 28 right, 0 wrong, 8 plain of 36; 0 of
    12 pointed over music. Live on 15LE: 98-115ms, on its own goroutine; 5
    of 7 wakes pointed at a cutoff of 0.07, 6 of 6 at 0.05, right by Wil's
    eye, not measured against marked positions.
  - The microphone `Lock` picks is unchanged. Picking it by arrival time
    instead gave no clear gain in transcripts (60 commands, offline).
  - Owed: radar (`RadiusMm` 0 keeps the old behaviour).
  - **2026-12-29, the Dot 3 too.** 41C8, talker at 6 o'clock in a quiet lounge:
    `Lock` picked the 9 o'clock microphone on 7 wakes of 8, then the 3 o'clock
    one on the next two. Its array is 65mm between opposite microphones (Wil,
    2026-11-04). The Go code on 16 minutes of film sound from one speaker close
    to the volume-up side (2026-11-28 captures): 93 of 93 bursts within 30
    degrees of it. Its loopback is its own PCM, bit-exact zero when idle (3 x
    120s), so playback comes from there (`PlayedWithin`, held 500ms).
    The LEDs of both Dots straddle the hours, so one bright LED was 15 degrees
    off at every button: a direction between two LEDs now lights both alike, on every board
    (`directionLift`, Wil's idea).

The always-on wake stream (`mic_start` without `lock_mic`) is **ungated and AGC-free**: every 32ms period is sent continuously (batched into 80ms frames) so openwakeword scores an uninterrupted stream, and no adaptive gain state can drift with room noise. The VAD gate and AGC apply only to bounded `lock_mic` turn streams (button-triggered), which get a fresh `ResetAGC()` per stream.

- **Beamformer** (`internal/beamformer/`) — selects the perimeter mic with the highest onset energy ratio (fast/slow EWMA) at voice turn start, then locks for the duration. Its `extractChannel` also applies the fixed mic gain (`micGainDb`, default +24dB) against the full 24-bit sample before quantising to S16 — captured speech sits at ~−70dBFS, so gain must happen pre-truncation to recover real resolution. `vadThreshold` stays in pre-gain units (the device scales it by the gain internally). **It is a selector, not a summing beamformer, and that is settled — do not propose delay-and-sum.** A frequency-domain implementation (exact FFT phase shifts, no interpolation artefacts) exists in `device/tools/bf_capture` and was measured as only marginally better than mic selection. The reason is the 72mm aperture, not the code: diffuse-field noise coherence is 0.84–0.99 below 1.5kHz where speech energy lives, so a sum has almost nothing uncorrelated to cancel, and 36mm adjacent spacing puts spatial aliasing at 4.76kHz — a working window of roughly 2–4.7kHz. Superdirective/differential beamforming is the only class that works at this aperture and it trades against white-noise gain (20dB+ amplification of sensor self-noise) on unmatched capsules across four ADCs. Full derivation and the coherence table are in SETUP.md's mic-array section (SETUP.md is the architecture reference; the chronological log is JOURNAL.md, the rooting prerequisites docs/rooting.md). **Far-field reach is therefore not a beamforming problem here** — it is room noise floor, distance and placement; the single-channel levers (`nsAsr`, wake model) are the ones that exist. **Reopened by Wil on 2026-10-14** for superdirective, with the metric
  set as wake word and commands at normal voice in household noise. On quiet
  captures delay-and-sum gave +1.4dB speech-to-noise over the centre mic and
  superdirective +2.9dB at diagonal loading 0.1, falling to -4.2dB at 0.001;
  gain mismatch between the mics is within about 1dB, and correcting it moves
  nothing (2026-10-19). What does is the quiet-room noise being about a third
  mic self-noise (magnitude coherence 0.82-0.87 at 150-500Hz, against about
  0.99 for diffuse sound at 36mm), which superdirective amplifies. So quiet
  captures cannot rank beams; noisy-room captures (TV at an angle, fan, the
  Echo's own music) decide, and until they do the selector stays

- **AEC** (`internal/aec/`) — speexdsp echo canceller (vendored C, SpeexDSP-1.2.1), whole mic path including the wake stream; far-end reference tapped at the speaker ALSA write (every period incl. silence), delayed by `aecDelayMs` — **keep 0**: the mic side's 160ms batch reads absorb the speaker's output latency, and higher values make the echo non-causal (zero cancellation). The mic ALSA ring is only 160ms deep, so >160ms capture stalls silently lose whole batches (~every 20–30s in steady state, load-correlated); an occupancy governor trims the resulting reference backlog **without resetting the filter** — the trim restores the alignment the filter converged against, and the reset that used to live there thrashed convergence to ≤5dB (the v2.7.8 fix). `[aec] att=`/`far:` telemetry logs ~1/s during playback; `[mic] clock/stall` lines track capture loss. `far:` carries `rms`, `mean` and `peak` — **rms alone cannot tell audio from a constant offset**, since both read high, and that ambiguity cost an evening on #117 where the device was writing rms≈4000 to a codec while every speaker stayed silent. `mean≈±rms` with a small peak-to-peak is a DC offset; `mean≈0` with peak well above rms is real audio and the fault is downstream. Note this tap sits after the (L+R)/2 downmix and 3:1 decimation, so DC survives intact but `peak` is mildly smoothed — read it as a floor. It reports only while `aecEnabled`, so a diagnosis that needs it must not have AEC turned off. Default off (`aecEnabled`); ~14dB per response, held across turns

  **Implemented (#385), detected rather than assumed.** `beamformer.EchoRef`
  pulls ch8 out of the same raw period the mic channels come from, and
  `aec.ProcessWithRef` cancels against it with no ring, no `aecDelayMs` and no
  occupancy governor — all three are bypassed on that path, and `WriteFar`
  returns early so nothing fills a ring nothing drains. Measured 41.2dB in the
  unit test with the real 33-sample offset and polarity inversion applied.

  **One filter per microphone (#814, 2026-10-08).** The echo path from the
  speaker differs per microphone, the wake stream reads the centre one, and
  each turn locks to whichever edge microphone heard the wake word best and
  holds it through the reply. One filter after the selection is therefore
  converged on the LAST turn's microphone when the next turn starts, which is
  when the wake sound plays. Measured on 15LE from a raw capture: a filter
  learnt on a microphone removed 24-26dB of the wake sound on that microphone
  and between 23dB and MINUS 7dB on another (ch0/1, ch3/4 and ch2/5/6 share a
  path; across those groups it does nothing or adds echo). The same night a
  wake sound reached speech-to-text at -6.4dBFS, above the speech, and a
  command lost the word naming its room. `aec.ProcessMicsWithRef` runs a
  state per microphone on every period (`beamformer.MicChannels`,
  `OutputChannel`), so all seven are converged whichever is chosen: on that
  capture the second turn's wake sound, on a different microphone from the
  first, went from 6.2dB removed to 26.2dB. Cost: 6.04ms per 32ms period for
  the seven on an Echo, 19% of a core (JOURNAL 2026-10-03), while something
  plays. The six not in use rest after 256ms of a bit-exact silent reference
  (`quietHold`) and resume on the first frame that is not, which is the wake
  sound's first frame; a rested microphone cancels the same as one that never
  rested (35.1dB both in the test, over room noise). First run on 15LE: 17.6
  to 23.7dB of the wake sound removed on four turns across three microphones,
  leaving it 7.5-11.1dB below the speech where at the microphone it is 9-12dB
  above, and speech within 0.2dB. The saved echo paths are one file for the seven
  (`aec_echo_path.v2.bin` since #975), all or nothing on load. **Hardware reference
  only**: the software tap's ring is drained once per period and keeps one
  filter on the microphone in use. The beamformer still chooses on RAW
  energy, so playback still biases the choice; choosing on cancelled audio is
  the next step in #731. `ProcessWithRef` and the single saved path remain
  for `tools/aec_replay` and the tests, and the firmware no longer calls them.

  **The detector is deliberately narrow, and the narrowness is the point.**
  A reference channel is BIT-EXACT ZERO when nothing plays *and* carries audio
  when something does; only both together promote it (`data.go`,
  `noteEchoRef`). "Has energy" alone would promote a genuine microphone on a
  board that wires ch8 differently, and cancelling the near end against
  another mic is far worse than not cancelling at all. Confirmation is
  one-way — a device that flipped sources every time the room went quiet would
  throw away a converged filter for nothing. `EM_AEC_HW_REF=off|on` overrides
  it; an env var and not a config key, because this is a property of the board
  rather than a user preference, and it exists so the two paths can be A/B'd on
  one device without a controller round trip.

  **The reference needs no volume scaling, because the volume is applied
  before it.** Until 2026-09-24 the volume was the DAC's own digital control,
  downstream of the loopback, so every volume change was an echo-path gain
  step the filter could only find by re-converging — cancellation collapsed
  to −1.7dB after a change and took 3–4s to recover (2026-08-29), fixed then
  by multiplying the reference by `10^((level−127)/40)`. Volume is now applied
  to the PCM in the speaker's write loop (`speaker/swvolume.go`) with the DAC
  held at unity, so the loopback and the software tap both carry post-volume
  audio and the scalar is gone. The saved echo path is unaffected: it was
  learned against a reference already scaled to the same level. **Do not
  reintroduce a scalar** — it would apply the volume twice.

  **Unity gain on the extraction, non-negotiably.** Mic channels get
  `micGainDb` (+24dB default) applied pre-truncation because speech sits at
  ~−70dBFS; the reference is playback at −7.3dBFS, and the same gain on it is
  17dB of hard clipping — which does not merely cancel badly, it teaches the
  filter a distorted echo path. Pinned by test.

  **The hardware has been handing us a sample-aligned reference all along, on
  Ch7/Ch8** (measured 2026-08-29 — see SETUP.md's Mic Array section). Those
  two channels are not unconnected mics: they are a stereo loopback of the
  device's own playback, Ch7 left and Ch8 right, present unconditionally with
  no mixer change. It is every third sample of the bytes we write to ALSA
  (aliased, see below), so the win is not fidelity, it is that the
  reference arrives **in the same TDM frame as the mic samples**. The offset is
  fixed by hardware at +33 samples (2.06ms, polarity-inverted) instead of being
  inferred, which is what `aecDelayMs`, the occupancy governor and the
  capture-stall trim all exist to approximate. Anyone rebuilding this path
  should start there rather than tuning the delay further.

  Two bounds. It is **pre-DAC** (unchanged across a commanded 33.5dB DAC cut,
  which is why moving the volume into software made it post-volume). And it
  does not represent the acoustic echo once the DAC clips: at index 170 the
  mic's loudest component is the *seventh* harmonic while the reference stays
  a clean fundamental. Unreachable in shipping firmware, since the DAC is held
  at unity (127) — but it is a hard reason never to raise that.

  **It is also ALIASED, so the canceller is never handed it as captured
  (#975, 2026-10-18).** Ch8 keeps every third sample of the 48kHz output with
  no anti-aliasing filter: tones at 9, 12, 15 and 20kHz land in ch8 at 7, 4, 1
  and 4kHz at full level, while the mics, filtered by the codec, show nothing
  there. Music always has content above 8kHz, so the canceller chased signal
  the echo does not contain: pink noise through the firmware measured 1dB of
  cancellation. `internal/aec/dealias.go` finds ch8's position in the
  firmware's own 48kHz output by exact match (every third sample, ±1 LSB) and
  hands the canceller those output samples decimated through a 95-tap
  low-pass: 25dB on VVV, 22dB on 15LE, 17-22dB on C95, and barge-in over loud
  bass-heavy music at 70% went from 1/5 to 4/5. With no match (nothing feeding
  the tap, or a board whose loopback is filtered or scaled) ch8 is used as
  before, so a board needs no setting. **Do not "simplify" this back to ch8**:
  the plain channel passes every test that plays nothing above 8kHz, and the
  capture refuses 48kHz, so it cannot be fixed at the source. The search runs
  on a copy outside the speaker's lock (#866), backs off after three misses
  and allocates nothing once locked. Saved echo paths learnt against the
  aliased reference are versioned out (`aec_echo_path.v2.bin`; the old files
  are deleted at start). Shipped with it: while the canceller is armed the
  mics are extracted 6dB below `micGainDb` and the 6dB is given back after it
  (`aecHeadroom`), because at 24dB loud playback clipped the extraction (943
  samples a minute) and cost a wake word. The overall gain is unchanged.

- **Barge-in** (controller-side `_barge_watcher`) — wake word spoken during TTS cancels playback (device does a stateful `speaker_flush`: drains buffer + discards until stream EOS, since the rest of the stream is typically still in TCP buffers; controller-side, both `stream_speaker` and the post-playback drain sleep race `cancel_event`). `bargeInThreshold` is used as-is and sits *below* `owwThreshold` by design (0.05–0.10): echo at the mic is ~25dB louder than the person, so speech-over-TTS scores are depressed (~0.3–0.5 observed), while converged self-echo scores 0.002–0.003. **A barge must abort HA's run before starting the interrupting turn** — see the voice backend section in `controller/CLAUDE.md`

- **AGC** (`internal/processor/`) — lock_mic turns only; release is frozen during silence (RMS speech flag), preventing noise floor amplification. (Device-side RNNoise NS was removed 2026-07-12 — noise suppression is controller-side now: `em_ns.py`/DTLN on the ASR-bound stream, per-device `nsAsr` flag)

- **VAD** (lock_mic turns only) runs on pre-NS/AGC audio; opens gate after `VAD_SPEECH_MS` of speech, closes after `VAD_SILENCE_MS` of silence, then sends an end-of-speech sentinel

- **2026-11-03, the Dot 3 woke 1 time in 5 beside the radar's 5 of 5** (41C8
  and 035T side by side, normal voice, "Hey Verona"). Not mic gain: on the one
  wake both heard the Dot 3 was louder by only 1.2 dB, noise floors matched
  (0.0074 vs 0.0066-0.0122), and a raw capture puts its four mics at -65 dBFS
  against a Dot 2's -63..-65 in the same quiet room. Its wake stream is ONE
  corner mic (ch1, no centre mic), so the leading suspect is the body shading
  that mic from a talker on another side; not yet tested per corner. Its high
  clip count (29,631 in 13 min, against hundreds on a Dot 2) came while it
  played, i.e. its own speaker into its mics.
- **2026-11-03, superdirective beams are the direction** (Wil), for the Dot 2
  and the Dot 3, still gated on noisy-room captures. The 10-14 "noisy" run
  (`log-noisy.txt`) was SYNTHETIC: quiet-room takes with their own noise
  raised 12-30 dB, so a real TV/fan/music/own-reply capture has never been
  made. Commercial devices (Echo, HomePod, XMOS-based satellites) cancel echo
  per mic, form fixed directional beams and score the wake word per beam or
  best stream; none uses one raw mic or a plain sum. Tooling for the capture:
  `device/tools/capture_session` with the bench raw tap.
- **2026-11-10, the barge bench was optimistic** (offline, em-diag
  `fable-2026-11-10-barge-parity`). The real barge captures of 11-06
  (run0/1/3, never replayed before) score centre mic + post-filter + the
  echo-null beam at 0.25-0.50 recall, against 0.83-0.91 on the bench's mixes,
  because `listen_bench` sums a silent-room voice into a reply capture. Also
  found: `quiet_bench` scored one frame phase, not eight; `data.go` falls back
  to `ProcessMicsWithRef` with no log when `ProcessMicsAllWithRef` returns nil;
  the bench build reads `echonull.bin`/`postfilter` from
  `/data/local/etc/echomuse/`, not `/data/local/tmp`.
- **2026-11-11, why fixed beams cost quiet wakes** (offline,
  `fable-2026-11-11-beams`). Every beam steered by a plane-wave model, at any
  diagonal loading from 0.01 to 1.0 (near delay-and-sum), loses 10-14 dB of
  the talker at 2-7 kHz against the centre mic: a talker at 1 m is not an
  in-plane plane wave at a 36 mm ring, so seven mics sum with the wrong
  phases. It is steering mismatch, not the echo null. Beams steered by a
  transfer function learnt from the talker's own wakes hold 2-4 dB. Geometry:
  `null_bench` azimuth = label angle - 90 deg, so `echonull-135` points at
  7:30. Picking a beam by steered power is useless while the Echo plays
  (0.04-0.21 recall).
- **2026-11-11, a union of 2-3 fixed beams, one wake scorer each, fire on
  any** (same runs, plus `fable-2026-11-11-frontend`). Barge recall with the
  streams chosen on the other captures: 0.75/0.75/0.54 (run1/run3/run0)
  against centre + post-filter 0.38/0.20/0.02 and the shipped echo-null beam
  0.34/0.50/0.21; 32/32 quiet wakes kept, weakest peak 0.77 (centre 0.67),
  where every one of 188 single beams has a quiet wake under 0.5. The beams
  are what does it: a union of 3 plain cancelled mics scores 0.57/0.27/0.29.
  The union's barge bar stays 0.25 (at 0.15-0.20 it fired on the reply 1-2
  times in 7 min). One talker, one room, one Echo, 6-8 barges per capture,
  talker position unlabelled; live A/B on 15LE not yet run. Cost: ~23% of a
  core per scorer with the streaming embedding.

### The speaker's voicing (stock sound, #229, 2026-10)

**Firmware that announces `stock_sound` always voices its own speaker; there
is no key to turn it off** (Wil, 2026-10-22: replace the legacy sound as soon
as possible). **The voicing is board data** (`board.Speaker.Voicing`,
`pkg/board/voicing.go`, Wil 2026-10-24): every number is measured on that
board's driver, so a board with none (radar, until it is measured) plays the
plain chain with its own bass band and does not announce `stock_sound`, and
`outchain` clears `StockSound` from the params in force so the speaker keeps
the plain law. While the chain runs on the device and no plug is in the jack,
the order is volume → user EQ → driver correction → bass guard + three upper
compressor bands → limiter (`outchain`, with `speaker.refreshStock` choosing
the law). **The law is on only with a voicing** (`stockLawOn`, #1028):
`DefaultParams` asks for the profile on every board, and the chain clears it
only on its own copy, so radar applied the law with a nil voicing and
panicked on every connect (035T, 2026-10-24, four restarts). With a plug in, or behind a controller that processes the audio
itself, the plain chain and the old law stay, because the correction is for
this driver and nothing else.

- **Volume law** (`StockVolumeDb`): the plain 0.5dB per level lifted by the
  voicing's `CeilingDb` (biscuit: 10dB), so unity is level 107 and the top 20 levels push into the compressors. Applied
  in float BEFORE the chain. Stock's own 31-step table was measured and
  dropped: uneven presses, and its top 30% bought compression, not loudness.
  The volume-button tone follows the law in force (`CueVolumeGain`), capped
  at unity because it is mixed after the chain.

- **Correction** (`em_eq.CORRECTION_*`, biscuit's `Voicing`): picked by ear on
  2026-10-18 between stock's curve and the measured inverse (Yeti Nano, 30cm),
  with an 80Hz high-pass and a 65Hz notch, since boosting where the driver
  cannot radiate is what distorted the first trial. A voice-plane filter
  (`VoiceFilter`) shapes replies only.

- **Compressor bands**: the upper bands need a smoothed attack (10-20ms) and
  a hold; instant attack was the grit heard at every volume on 2026-10-16.

- **The bass guard is held on** whatever `bassGuardEnabled` says (`apply`),
  and the dashboard hides that switch for an Echo announcing `stock_sound`:
  the voicing was tuned with it on and drives the chain past full scale near
  the top.

- **The user's EQ presets are relative to this voicing**, so Flat is the
  voicing and refining it moves everyone with it. Changing a preset's own
  values strands whoever chose it at "Custom", which is why schema v32 had to
  reset the old Speech/Music presets: they were partial driver corrections
  and stacked +4-8dB at 250Hz on this one.

Python (`em_eq`, `em_mbc`, `em_volume`) is the reference, with biscuit's
numbers, and Go is held bit-exact to it by `outchain/testdata` vectors; regenerate with
`gen_vectors.py` after any change to either. The model, captures and stock's
own files that informed it stay off the repo (Amazon's).

- **2026-11-17, the echo canceller is near its linear ceiling; the rest is
  non-linear** (Fable, offline, 15LE's 11-06 captures;
  `/root/em-diag/fable-2026-11-16-aec/REPORT.md`, local only). Speex settles
  at 15.5dB against 17.5dB for the best per-bin least-squares filter; it
  neither diverges nor freezes under real double talk; 98.6% of the echo's
  energy arrives within 16ms, so tails of 32-256ms all give 15.4-15.9dB; a
  saved path from another room still starts 4dB above cold. The residual is
  12-33dB above the noise floor at 300Hz-2kHz and scales 1:1 with level:
  non-linear (speaker or chassis), at a talker's level at 1-3m. Not measured:
  the donut (the only loopback capture predates #1139 and is zeros), level
  dependence (every capture is at volume 89), A53 timings.
  - **Frame 1280 / tail 80 adopted.** The firmware's own `aec_replay`, same
    captures: steady +1.3 to +2.3dB on replies, music unchanged; cold start
    slower through second 4 (once per Echo, the v2 path does not carry over);
    warm about even in the first second, ahead after (mix1 trails at second 4,
    11.9 vs 14.0, level by 6).
  - **Choosing the turn's microphone on cancelled energy is NOT a win**
    (local branch `wip/lock-after-cancelling`, `tools/lock_replay` there). At
    each real barge: talker at 1m, the best microphone 6/6 (+2 to +7dB
    talker-to-residual); at 3m, worse 4/9, better 2/9, because the bursty
    residual on ch3/ch4 wins the onset ratio after cancelling too. The premise
    (raw onset favours the echo-hot microphones) skipped the per-microphone
    baseline in the ratio. The beam bank is where this is decided.
  - The bench post-filter moved real-barge recall +0.05/+0.08/-0.21 (n=17):
    keep it off the single-microphone wake path. AEC3 and speex's preprocess
    suppressor stay dropped: no new evidence.
  - Lock()'s baseline smoother (`baselineAlpha` 0.995) advances once per
    Process call, a 160ms batch, so its time constant is ~32s, not the ~10s
    its comment says.

## Building the listening layer: how we work (Wil, 2026-11-20)

- **2026-11-20, why the rules exist.** For a week the donut and Dot 2 showed
  "200 ppm" loopback drift, 16 ms slips, stale echoref locks and a mic clock
  running 176-270 ppm fast. Each got a compensator or a tuning pass (aligner
  follow, re-centre, governor, SCHED_FIFO readers). Hardware timestamps then
  showed one cause: readers took audio at the hardware pointer, before the DMA
  had written it. Reading a period behind (#1238) made both PCMs exactly
  nominal and the aligner made 0 moves; SCHED_FIFO had made it worse (stale
  reads every ~2 s). Measured at the source first, it was a day.
- **2026-11-20, the lock as the stage that cannot be trusted.** One still
  talker at 3 m on 15LE: the lock went ch4, ch0, then the ch1/3/5 side across
  six tries. Adjacent taps beside it would have bet on a wrong side; evenly
  spaced taps caught every announcement. The LED arc reads the same lock.
- **2026-11-20, catches versus attempts.** The second 15LE round cut 6 of 6
  announcements but took about 10 attempts. The first round's attempt count
  was never taken. A protocol records each attempt.
- **2026-11-20, CPU grows per idea.** Three reply taps took a Dot 2 reply
  from 69% to 97% of a core (peak 126%); on the donut three taps plus four
  filters were 107%, 149% peak. Each scorer runs its own melspec and
  embedding; native melspec (#1216) took ~20 points off a donut reply on the
  bench and is not merged.
- **2026-11-20, sprawl.** Six worktrees held uncommitted bench code, one of
  them ~1,000 lines across 33 files on a base a week old; `client/data.go`
  1,669 lines, `cmd/server.go` 1,982.

## Key Go packages

| Package | Role |
|---------|------|
| `cmd/server.go` | Entry point: wires hardware, callbacks, and clients together |
| `internal/client/control.go` | WebSocket client to controller `/control` — registration, message dispatch |
| `internal/client/data.go` | WebSocket client to controller `/data` — mic streaming, speaker playback |
| `internal/server/` | Local state machine: mute, volume, LED mode priority |
| `internal/config/config.go` | Global runtime config; env var defaults, overridden by controller push |
| `internal/bindings/` | Hardware drivers: mic PCM, speaker PCM, LED I2C, button evdev. None of them names hardware by number: each opens what `pkg/board` resolved (see "Boards" below) |
| `pkg/board/` | Which board this is (idme `device_type_id`), where its parts are BY NAME (`Hardware`), the lookup (`Resolve`), and the emOS thermal tuning. `guard_test.go` fails on an event number, i2c bus address, pcm path or `NewDevice` with literal numbers anywhere outside this package |
| `internal/wakeword/` | openWakeWord streaming feature pipeline (mel ring → 76-frame windows → embedding ring → classifier). Pure Go: inference sits behind the `Inferer` interface so the buffering is host-testable with no ONNX/cgo. Validated tensor-for-tensor against Python via a golden fixture (`testdata/`, regenerate with `gen_fixture.py`) |
| `internal/wakeword/ort/` | The `Inferer` implementation: ONNX Runtime via cgo. The library is **dlopen'd at runtime, never linked** (only the MIT C header is vendored) so a device without it boots normally and falls back to controller-side wake word — verified by the ARM binary needing only libdl/liblog/libc with zero undefined `Ort*` symbols. `DefaultOptions` (1 thread, XNNPACK, `allow_spinning=0`) is the measured optimum: 37.7% of one core against 243% for ORT's defaults. Don't "fix" the thread count — more threads lowers latency and *raises* CPU, the wrong trade for duty-cycled work |
| `internal/wakeword/shadow/` | On-device scoring that reports but never acts (see "On-device wake word"). `Push` must never block: inference runs on its own goroutine and drops frames when behind |
| `internal/listen/` | Private listening (docs/listening.md): the session gate that decides what of the wake stream may leave the device, and `Resolve` for local/stream/degraded. Pure, clock-injected, tested |
| `internal/wakeword/fixture/` | Shared golden-fixture parser, tolerance policy and `Verify`. Used by both the host test and `tools/oww_probe`, deliberately — the probe's answer is the trusted one because it runs on hardware, so it must be exactly as strict as the test by construction. Tolerances are relative to the **tensor's** scale, not per element: per-element relative error is meaningless for tensors straddling zero |
| `internal/bindings/als/` | Ambient light (ams **TSL2540** on i2c). Android does not expose it AT ALL — `dumpsys sensorservice` reports an empty list, nothing under `/sys/class/sensors`, no input device; it is visible only on the raw i2c bus, the same shape as the mute LED being on a different GPIO than the vendor HAL believed. Resolved **by name, not address** (`0-0039` is an enumeration accident). **The bus listing is not a hardware inventory**: both ALS names are registered by Amazon's board file, so a `tsl2540` at 0x39 and a `tsl2584tsv` at 0x29 appear on every unit whatever is soldered on (`modalias` is static kernel data). Which one answers differs by batch — ours have the 2540 and nothing at 0x29 (`taos_probe() err = -6`, ENXIO), the `G090LF096` batch has the 2584 instead, reachable only through IIO at `/sys/bus/iio/devices/iio:device0` (#90). A second-sourced part, not a driver fault, so the board lists both (`board.LightSensors`, tried in order: the 2540's `als_lux` on i2c, then the 2584's `illuminance0_input` on IIO), never a looser `tsl` match. **Never read the 2584's `calibrated_lux`**: its `parse_alscal_idme()` kfree()s a pointer strsep() has moved, which corrupts kernel memory and surfaces later as an oops or a watchdog reset (#90, found by the reporter in `drivers/misc/tsl2583.c`; a test fails on the name in any firmware string). `illuminance0_input` is safe only when the idme `alscal` string has an `ams_0_0` baseline: `get_baseline()` (compiled into the FireOS 5 and 6 kernels, checked by its strings) otherwise leaks its copy and logs two lines on every lit read, so without one the status is `unsafe` and the sensor is not read. The **boot log is the real inventory** — both drivers probe on every unit and log what replied — but `dmesg` rolls, so it needs reading soon after a reboot. Never `unbind` the driver to experiment: it succeeds, leaves the `als_*` attributes in place, and the next read hangs the device until a power cycle. **Polled every 5s, not every 1s, and the reason is the kernel log rather than the syscalls.** The driver prints a line on every read under its darkness threshold (`tsl2540_get_lux: darkness (0 <= 10)`), so a 1Hz poll is ~86,000 kernel lines a day — and it only fires in the dark, so it runs all night, which is exactly when a device sits idle and a crash most needs explaining. Measured on EFF 2026-09-04: the whole log ring was that one line and `messages.last` had reached 609KB. The cost is not disk — MediaTek's ram_console is the ONLY crash channel this kernel has and it is a fixed-size ring we do not control, so anything filling it evicts the evidence. `MinInterval` already refuses to report more often than every 2s, so 1Hz was finer than the reporting floor it feeds; if #296 ever wants faster, make the poll adaptive rather than paying a permanent flood. `Lux()` returns **nil, never 0** — a covered sensor reads a genuine 0. `Watch` reports a step change immediately (25% relative, 10-lux floor, measured noise ±1.5%); the steady value rides the ~30s stats tick. `Report()` says **why** there is no sensor (`ok`/`no_chip`/`no_attribute`/`unknown`, plus every i2c name it saw) and rides the register message as `ambient_light_status` — absence used to be logged only to the device's own stdout, which support bundles do not collect, so two users could not be told apart without a shell session (#90). The whole bus is enumerated **before** matching: returning at the match truncated the list on working devices, which is exactly the side you compare against |
| `internal/bindings/jack/` | Headphone jack detect (`/sys/class/switch/h2w`, mediatek accdet). Polled, not evented — the ACCDET input node reports no keys on this hardware. `Watch` dispatches the state it STARTS in as well as every change: accdet is edge-triggered and a boot has no edge, so a device booted with a cable in got no correction at all. The callback (`PcmSpeaker.SetJackRouting`) owns both positions — the amp switch, and the `HP Driver Gain Volume` that accdet drops to the floor of its range on insert and nothing used to raise. Output *destination* is still physical, done by the jack's own switch contacts, so no mux layer should be driven — but level is ours |
| `internal/outchain/` | Speaker output chain — EQ → bass guard → limiter — run on the MIX at the ALSA write, after the duck and before the taps. A port of `em_eq`/`em_mbc`/`em_limiter`, held **bit-exact** to vectors the Python generates (`testdata/gen_vectors.py`), on the host and on VVV's A53. Inactive until the controller's ack carries `output_chain`, so it never runs twice. Processing is mono (L+R)/2 written to both channels — exact, since the wire is mono. Idles after ~2 silent periods, so a quiet speaker costs nothing. **Cost on VVV, 2026-09-22: 1.9ms per 42.7ms period at defaults (4.4% of one core), 2.6ms worst case (shaped EQ + speech boost, 6.2%)**, only while audio plays. Most of it is per-sample `Log`/`Exp` in the guard and 13 biquads; a `%` in the limiter cost a runtime divide call per sample, since Go's 32-bit ARM build has no divide instruction |
| `internal/sendspin/` | Sendspin player (#89, EA): Music Assistant connects to the Echo directly for synchronised multi-room audio. Noise KKpsk2 responder, token pairing, the spec's Kalman time filter, FLAC decode, and a **pull** scheduler: `PcmSpeaker.SetMusicSource` makes the write loop read the substream's ALSA `delay` each period and ask for the audio due when that period reaches the DAC — the `0x04` plane plays in order and has no timestamps, so a push could not place anything. Consulted only while `0x04` is empty (HA wins), and the player reports itself taken while `0x04` has anything. **Speaks aiosendspin 9.1.1's wire, which disagrees with the spec in seven places** — `docs/audio-states.md` §6.4 lists them; re-run `tools/sendspin_interop/run.sh` against any new aiosendspin before trusting a Music Assistant upgrade. Held to references rather than readings: the time filter to aiosendspin's to the microsecond, FLAC bit-exact against its encoder, the token and Sentinel psk_id to the spec's vectors. **It is the first thing on the Echo that LISTENS, and emOS drops inbound** (init's `firewall()`): `internal/firewall` inserts an ACCEPT for 8928 before `Start` advertises and removes it on every stop, so an Echo with Sendspin off stays outbound-only. Without it the player logs "listening" and every connection times out, and Music Assistant does not list the player at all, so it looks like discovery failing. First heard on 15LE (emOS 32-bit) 2026-09-30: play, duck, seek, volume both ways, pause/resume, discovery. 2026-10-01, 15LE + C95 grouped: in sync by ear, 0.1–0.4ms self-reported, corrections 2–7/min settled (bursts to ~300/min for a minute or two), playback cost below what /proc resolves, both players stop in the same second as the controller link and resume with it, and a Music Assistant left/right stereo pair works with the mono player (MA picks the channel before encoding). `[sendspin] playing:` logs the counts once a minute. The occasional crackle was dropped audio, not corrections: tinyalsa's `pcm_write` discards the rest of a signal-interrupted write, fixed in the fork (see the GoTinyAlsa note above). `OutputClock` gates any reading over 3ms from prediction and `pullSource` brackets its status read with two clock reads (#710) |
| `internal/wifi/` | Safe WiFi network change with auto-rollback (wifi_change/wifi_commit/wifi_scan control messages; pending-marker recovery at startup). Reload path is `svc wifi disable/enable` ONLY — see package comment for the hardware-proven constraints. **An SSID is 0–32 arbitrary BYTES and is handled as bytes** (`ssid.go`): decoded from wpa_cli's printf_encode, carried as `ssid_hex`, compared as bytes, and written quoted when wpa_supplicant's quoted form can hold it (it reads to the LAST `"`, so quotes and backslashes are literal) or as hex when not. Until 2026-09-19 every path refused `"` and `\`, trimmed spaces, and wrote escaped text back as a different network — and the emOS wizard put SSIDs into a shell command |
| `internal/bluetooth/` | BLE proxy — raw HCI passive scan over `/dev/stpbt` (single-owner, so Android's Bluedroid is durably `pm disable`d first), parsed into adverts and forwarded to the controller. `emit.go` decides which of them are worth sending; see "The BLE proxy" below, and read it before changing the scan cadence or the filtering |
| `pkg/led/`, `pkg/mic/`, `pkg/speaker/`, `pkg/buttons/` | Hardware abstractions (interfaces) |

- **2026-11-02, FireOS's WifiService rewrites `wpa_supplicant.conf` from
  memory on `svc wifi enable`**, so restoring a backed-up conf by copying it
  and toggling WiFi does nothing (VVV lost its network that way). Change WiFi
  through the firmware's own wifi change path, never by copying the conf.
- 2026-11-02: on 64-bit emOS (no busybox payload) the shell's `nslookup` and
  `wget` are Amazon's bionic builds, which resolve through netd's
  `dnsproxyd` and so fail; the firmware resolves since #1085. Debugging only.

- **2026-11-10, Sendspin asks for stereo Opus** (Wil: stereo from the
  source, downmixed on the device where the output is mono). libopus 1.5.2
  decoder, fixed point with NEON, measured on VVV at 1.3GHz with 60s of
  synthetic audio: stereo 128k **2.14%** of one core, 160k 2.22%, mono 64k
  speech 1.42%, music and speech at once 3.53-3.62%, three identical runs.
  Mono FLAC, what it replaces, was 3.28% (PR #271), at about three times the
  bytes. Firmware +193KB. Built from libopus's own source lists with the NDK
  clang in echomuse-compiler: no cmake; the encoder needs OPUS_SOURCES_FLOAT
  (analysis.c), the decoder alone does not.
- **2026-11-10, Music Assistant 2.10.9 pins aiosendspin 10.2.1** (dev: 10.3.0),
  not the 9.1.1 the interop test was written against. 10.x always sends the
  13-byte chunk header; renames `decode_token` to `decode_psk_token` with the
  `SP:0` token format unchanged (an Echo's token still pairs); and wants
  `client_id` in a `PairingAttempt`. The interop test now runs both versions.
- **2026-11-10, `client/state` carries the delay under both names.** 9.1.1
  reads `static_delay_ms`, 10.x `output_delay_ms` (it maps the old key, logs
  "non-compliant client ... pre-rename" twice per connection, key and
  `set_static_delay`, and aiosendspin #393 plans to stop accepting them).
  Neither handshake identifies the server, and 9.1.1 rejects an unknown
  command name, so the command keeps its 9.1.1 name. MA moved to 10.x in
  2.10.7 (2026-10-17); 2.10.0-2.10.6 run 9.1.1. Drop the old names when
  supporting those stops being worth the warnings. Interop now checks the
  delay round trip on both.
- **2026-12-26, turn audio goes up as Opus** (`opus_turns`, frame `0x09`;
  Wil: first step towards Echoes away from home, and it helps weak WiFi).
  24 kbps asked for, 21-23 sent, against 256 raw. Word errors on 60 recorded
  commands (15LE, 1 m, one talker, quiet office), three starts each, Parakeet,
  one 80 ms packet per frame: whispered raw 7.9%, complexity 5 7.9%, complexity
  2 7.2%; normal voice 1.8, 0.4, 1.1%. Every 95% interval includes no change;
  the widest reaches 5.7 points better and 3.8 worse. Not measured: 3 m, a TV
  on, other speech-to-text engines.
  **The controller's speech gate cannot judge decoded audio**, so the Echo
  scores it (next entry). On the same lines, after the wake word, the gate
  before #1445 (640-sample chunks, mean of two) opened for 23 of 30
  whispers raw and 15 as Opus; complexity 5 and 10 gave 18 and 17, 48 kbps 18,
  64 kbps 20, so no setting repairs it. Silero's own framing (512, max) opened
  for 30 of 30 with or without Opus. That did not hold in a quieter
  room the same evening: with #1293's fix, 30 live whispers opened 28 times raw
  and 18 as Opus (32 kbps 20), so the gate has to score raw audio. Normal voice 28 raw, 29 Opus. A round-trip
  through the codec costs whispers a little score, and that gate's median
  whisper is 0.60 against a bar of 0.5.
  CPU on 15LE at 1.3 GHz (`tools/opus_bench`, 60 s of speech, firmware idle
  beside it): complexity 0 1.8% of a core, 2 2.8%, 5 4.1%, 8 6.9%; at 2 a
  packet takes 2.2 ms, 3.6 at most. 16, 24 and 32 kbps cost the same. The
  encoder needs no float sources while `DISABLE_FLOAT_API` is set, which
  corrects 2026-11-10 above.
- **2026-12-26, the Echo scores each Opus frame itself** (`turnscore.go`, one
  byte ahead of the packet). The controller's gate opened for 28 of 30 quiet
  whispers raw and 18 as Opus (complexity 5 at 32 kbps 20, 12 dB of gain before
  the encoder 24), yet speech-to-text lost little: words wrong raw 3.8%, 24
  kbps 4.8% (95% interval of the difference -1.1 to +3.3), 32 kbps 6.3%, with
  the gain 5.8%, over 28 of them with three starts each. So the gate was the
  loss, and it scores raw audio now. On 15LE over the same 30 recordings the
  Echo opened for the same 28 as the controller, every turn at the same frame,
  peaks equal to four places. Cost beside the live firmware and its wake word,
  1.3 GHz: scoring 12.6 ms a frame and encoding 4.0, 21% of one core and only
  while a turn is open; worst frame 46 ms by the clock against 80. The encoder
  alone reads 4.0 ms here and 2.2 run back to back; probably a cold cache,
  not checked. No microphone batch was dropped. Radar and donut the next
  day, same test beside their live firmware: 16.8 and 16.7 ms a frame, both 21%
  of a core; worst frame 47 and 41 ms; no batch dropped, same 28 of 30 at the same
  frames. Donut's kernel parks idle cores
  (`/proc/hps`, floor of two of its four; 2 or 3 seen online), so read `present`, not
  `online`, for how many it has.
  **Live the next day** (15LE at 1 m, one talker, marks set beforehand): 50
  turns, all as Opus with the Echo's score, 0 capture drops in 20 minutes.
  Normal commands 5 of 5, and 5 of 5 over music. Whispers in a room at -40 dBFS
  opened 14 of 15 (mark 12), one word wrong in 14. Silent wakes opened 3 of 14 (mark
  1), all on the second or third frame, the wake word's own tail; the same turns replayed
  from raw with the old scoring open 2, so Opus is not why. Replaying the
  Echo's raw stream gives its scores to 0.01 on 47 of 50 turns once the first
  60 ms are silenced, as `OpenLead` does. The controller scoring the same Opus
  audio would have opened 12 of the 15 whispers.
- **2026-12-13, 9.1.1 dropped: the device sends the spec's forms only (Wil).**
  MA 2.10.16's log flagged C95 (and GA Office) "non-compliant client" on four
  forms; the interop run found a fifth (`pair-finalize` without `pair-init`).
  aiosendspin is at 13.1.0 (2026-12-09) and #393 (open) removes acceptance of
  all of them, which would leave every Echo unpairable on a current MA; MA
  2.10.0-2.10.6 (9.1.1, before 2026-10-17) is the only server that needs
  them. Also fixed with it: `client/state` listed only `set_static_delay`, so
  under the current spec (the state's list is the one a server reads) a strict
  server must treat volume and mute as read-only. Interop: 13.1.0 and 10.2.1,
  both with `allow_noncompliant_clients=False`, every scenario PASS and no
  warning; the same harness on main's code fails with all five.
- **2026-12-15, Opus turned to noise 15-30s into a track on 2.21.0-ea.1.**
  Reported on an Echo Dot 3rd gen with Music Assistant 2.11.0rc10 (aiosendspin
  14.0.0), Spotify through MA's Opus; firmware 2.20.0 played the same thing
  cleanly. Cause: the hello change above. aiosendspin sends 9.1.1's 9-byte
  chunk header to a client whose hello lists player `supported_commands`
  (`_legacy_hello`, `connection.py`), so 2.20.0 got 9 bytes; the spec hello
  gets 13. The device guessed the length for Opus from byte 9, the top byte
  of `send_ahead` (µs), which is zero only under 2^24µs = 16.78s ahead. MA
  sends a non-live stream up to 30s ahead, so once it got past 16.78s every
  packet reached libopus with four header bytes in front. FLAC was safe (told
  apart by its sync code). The interop Opus scenario never got past ~3s
  ahead. Fix: the header is always 13 bytes; new interop scenario
  `scenario_opus_far_ahead` sends 23.5s ahead and fails on the old parser
  (decode error), passes on 14.0.0, 13.1.0 and 10.2.1.
- **2026-11-10, left/right pairs survive a stereo request.** MA 2.10.9
  (`controllers/streams/audio.py`) pans a left or right player with
  `pan=stereo|c0=FL|c1=FL` when the format is stereo, so the Echo gets its own
  side on both channels and the average is that side. From the code; by ear
  on 2026-11-15 (below).
- **2026-11-10, under 10.x a stream that starts before the player's first
  `client/state` loses ~its lead (~1.8-2s for us).** Not the clock and not a
  drop on the device: 10.x keeps a role "awaiting state" out of every stream
  (`SendspinClient.join_active_stream`), and when the state arrives joins it
  to the running stream as a late joiner at now + that role's lead
  (`get_late_join_target_timestamp_us`); the skipped audio is never sent.
  Timeline (interop, ms after activation): stream started 52, our state 78,
  first chunk stamped 1.86s past the stream's start. Generic to every spec
  client (the spec holds the first state until the clock converges); ours
  loses more because we ask for a 2s lead. Narrowed, spec-aligned: the
  clock now converges in two round trips (onTime asks again at once) where
  the 200ms ladder took ~250ms. Wil: keep spec-aligned, no early state. Real
  exposure: MA starting a stream within ~80ms of connecting. The fix belongs
  upstream: hold a stream whose members all await state rather than skip.
- **2026-11-15, real music through Music Assistant 2.10.9, on hardware.** MA
  chose `opus 48000Hz 2ch` on its own for VVV, 15LE and C95, 0 underruns.
  The `server` process's CPU (utime+stime over 60s, music minus idle, % of
  one core), ea.4's FLAC → #1159's Opus: 15LE 36.4 → 35.5, VVV 43.1 → 38.4,
  C95 40.9 → 38.4; one window each, so read it as "no worse", the decoder
  difference being ~1 point. **Playing music costs 35-43% of a core whatever
  the codec**: decode is a few percent of that; the rest is the playback path
  (voicing, mix, ALSA writes, the echo cancellers waking on a live reference),
  which is where to look if music ever needs to get cheaper. aiosendspin
  10.2.1 opens libopus with no bitrate (its options argument is ignored), so
  it is FFmpeg's default: 96k stereo, 64k mono, VBR, 20ms frames. A 15LE +
  C95 left/right group passed by ear (Wil); each Echo held syncErr 68-73us
  against the server clock and ~30s buffered (MA sends a group that far
  ahead). ea.4 drops a standalone aiosendspin 9.1.1 or 10.2.1 server after
  the hello (WS 1006) yet plays with MA; not chased, #1159 replaces it.

## Boards: hardware is found by name (#541, 2026-10-04)

**`docs/boards.md` is the guide for anyone trying a new board; this is what
must stay true.** A board states its parts in `pkg/board/hardware.go`: the two
input devices, the ring's i2c driver, the mic and speaker PCM stream names,
the light sensor and its lux attribute, the mute LED GPIO and the Bluetooth
HCI device. `board.Resolve` finds them (`/proc/bus/input/devices`,
`/proc/asound/pcm`, `/sys/bus/i2c/devices/*/name`) once per process, and the
bindings open `board.CurrentLayout()`. Biscuit, radar (the Echo gen 2,
never "Dot 3": that is donut) and donut (the Echo Dot 3rd gen) are registered.

- **Biscuit keeps its old numbers as a FALLBACK, and a new board must not get
  one.** The fallback exists so a FireOS build that names a part differently
  behaves as before; it is used only when the name is absent, logged, and sent
  to the controller once per start as a `[board]` warning
  (`Layout.Problems`), because the device's own log is RAM-backed and nobody
  reads it on a working Echo. No unit we own takes that path: it is covered
  by tests only, and the EA is how we learn whether any unit does.

- **An unidentified device gets biscuit's layout**, as every build before
  this assumed. That includes gpio444, so a new board is ADDED before the
  firmware is run on it. On the Dot 3 that pin is an audio clock, and
  exporting it silences the speaker until reboot.

- **Ambiguous is refused, never first-match.** Biscuit has four
  `tlv320aic3101` ADCs; a name that matches twice does not identify a part.

- **Match input devices by NAME, not by key capability.** Both of biscuit's
  claim `KEY_VOLUMEDOWN`; only `keys` sends it.

- **The Bluetooth node is stated, never probed.** `/dev/stpbt` exists on the
  Dot 3 too, where the radio is an MT7668 over SDIO.

- **`server board`** prints the layout and changes nothing, so it runs beside
  the supervised server: push the binary to a temp path and run it before
  installing a build that changes any of this.

Names were read on 2026-10-04 from VVV (FireOS 5.5.5.4), 15LE (emOS, FireOS 6
32-bit kernel) and C95 (emOS, FireOS 5 64-bit kernel): `mtk-kpd` on event1,
`keys` on event2, `is31fl3236` at 0-003f, `TLV320AIC3204 Playback` 0-23,
`TLV320AIC3101 Capture` 0-24, identical on all three. VVV's output is the
fixture `pkg/board/testdata/biscuit-fireos5/`.

**Radar is biscuit's board with a different speaker (#1016, 2026-10-23).**
Read on 035T (stock FireOS 6, NS6575): every input device, PCM and i2c client
matches biscuit by name and number, the capture is the same 9 channels in the
same order (a tap test on each mic hole: ch1,2,3,4,5,0 clockwise from the
action button, ch6 centre), the ring runs the same way, and the right channel
reaches the driver (58dB apart, 07MU 2026-10-24). The differences are data in
`Hardware.Speaker`, never a branch in a driver (`TestNothingBranchesOnBoardIdentity`):

- **`AmpMute` (`MFP Gpio Mute`).** The codec driver asserts it at every stream
  open and close and keeps it across an XRUN, so the speaker is silent until
  it is released. Biscuit has a control of that name that drives nothing,
  hence "" there.

- **`Filter`, the codec's 117-byte `biquad coefficients`**, read at start-up
  from the unit's own `/system/etc/audio_device.xml` (the speaker and
  headphone paths' "turnon"), never compiled in: the codec resets to zeros,
  which is silence (#535), and the values are Amazon's. Swapped while a plug is
  in.

- **`Setup`** (`DRC Control` Disabled), written once before the stream opens,
  as both HAL output paths do.

- **`BassGuard` 70Hz / -25dB**, radar's own stock MBCL band 1. Biscuit's
  115Hz / -50dB took the woofer's bass off at any normal level.

**Start-up is amp, then DAC, then the mute released once the stream is
RUNNING**, chosen by recording radar's own mics through each order. The driver
ramps for ~1.25s in prepare on BOTH boards (RUNNING after it), so biscuit's
start now waits for it too and starts ~1.1s later than before #1016.
`Ignore Ramp Up` On skips the ramp and clicks; it was tried and rejected.

**The capture is board data too (#1037, #1038, #1040, 2026-10-25).**
`Hardware.Mics` is a `MicArray`: the channel count, the sample format
(S24LE3, or S32LE read as its top three bytes), the edge microphones in
steering order with each one's channel and angle, the centre channel or -1,
and an in-frame loopback channel or -1. Microphones are channels 0 to
NumMics-1, which is how the canceller indexes its per-microphone filters; a
board test holds every array to it. The beamformer and canceller are sized
from it (`beamformer.New(array)`, `aec.New(nMics)`), and with no centre
microphone the wake word listens on the first edge one. Proven unchanged on
biscuit by replaying a VVV capture through main and the branch: byte-identical
mic, reference and cancelled output.

**The Dot 3 (donut, 41C8)** has one microphone beside each button and none in
the centre: with volume up at 12 o'clock, ch0 by volume up, ch1 by action at 3,
ch2 by volume down at 6, ch3 by mute at 9 (one tap per hole, each 10-25dB
above the rest). Its TDM is 4ch S32_LE at 16kHz on two tlv320aic3101, and:

- **`Loopback` (`DL1_AWB_Record`, 48kHz x2) must be OPEN AND DELIVERING
  before the microphones open**, or the TAS2770 loses its clock until reboot.
  The mic binding opens it, waits for its first audio, and retries for 4s
  because `stop mixer` returns before Amazon's mixer lets the PCM go (the
  first open on 41C8 failed at once). A board that states a loopback the
  kernel does not list gets NO microphones, never an open in the wrong order.
  It is drained and unused until it becomes the hardware AEC reference: it
  carries exactly the samples played (correlation 1.0 per channel), in 16ms
  periods in step with the TDM's.

- **2026-11-07, it became the AEC reference (#1139, #1140, 41C8).** Read as a
  whole ring per `pcm_read` (`GetAudioStream`), the loopback-to-echo delay
  jumped 144 ms and then 32 ms within one minute of speech: a read completes
  only when the ring is full, a late reader is lapped, and tinyalsa restarts
  on EPIPE without a word. With `GetAudioStreamChunked` (768-frame reads, the
  same ring, 160 ms slices out) there was no jump in 50 s and three 16 ms
  single-period slips in a second play, which a tracker can follow. Between
  slips the delay held to half a millisecond, hence a slow search (1/s,
  decimated) and two agreeing searches before a move. Live: lead 3.9 ms
  (correlation 0.84), cancellation 26.3 / 27.6 / 27.3 dB against the software
  tap's 8.5-17. **The first live run cancelled 0 dB**: the lead was inverted,
  the reference 4 ms BEHIND the echo, and the unit test asserted the same
  wrong sign, so it passed. The live check caught it; the test now checks
  samples against first principles. Also learned: the canceller runs only
  during a stream, so anything that must be warm before a turn (the aligner)
  has to run from the capture loop. `tools/echoref_replay` caught every jump
  the offline analysis found on four raw captures.

- **2026-11-19, barge-in over a reply almost never fired on 41C8 (C95
  fine): the reference, not the acoustics.** Three faults, all in how the
  loopback reaches the canceller. (1) A locked `Take` that came back nil
  (late) dropped the canceller to the software tap and back, rebuilding it
  from the saved path each time: 86-380 flaps an hour at idle, so every reply
  started at ~4 dB and took ~10 s to reach 25. Now silence for that batch
  (`fillRefGap`) and a `[echoref]` line when the counters move. (2) The
  aligner flipped ±21-25 samples between two peaks of the echo's own
  correlation (0.85/1.00, ringing near 650 Hz); the talker's voice tipped it,
  so it moved exactly on the wake words (cap1: 68.2, 71.5, 77.1, 79.4 s,
  `tools/echoref_replay`) and mis-registered a converged filter. Real slips
  are whole 16 ms periods (256 samples), so a locked move under 128 is the
  echo, not a slip (benched separately). (3) Sub-period steps are real too
  (−4.1 samples at 55.8 s: 1-2 kHz cancellation 15 → −4 dB); a 10 ms speex
  frame inside the 80 ms block recovers in ~3 s against 6-12 s, at ~1.9x
  CPU. Offline over two captures, device-like 0-1 barges, all three fixed ~5.
  **Ruled out, measured:** voicing (residual ≈ linear in level), mic clipping
  (0.1-0.2%), the wake scorer (offline chain = device scores on the device's
  own scorer input), frame drops (0), the mixer (ADC_A/B PGA 40, digital 88,
  unmuted, no AGC; the ADC_C/D write failures are the 8-mic table on a 4-mic
  board), a delay-and-sum beam (mics within ±1 sample). The donut has less
  margin than the biscuit to begin with: echo over a clean wake in the
  scorer band 26-29 dB on ch1 against C95's 18-25. Data and scripts:
  `/root/em-diag/donut-barge-2026-11-19` (local).

- **2026-11-19, the rest of the donut AEC findings (41C8, offline on raw
  captures r1/r2/cap1/cap2 plus live rounds).**
  - **No 12 dB ceiling: converged, the donut cancels 26-29 dB** at every speex
    frame size (fills the "not measured: the donut" gap in the 11-17 bullet
    above). The 10-12 dB seen was cold-start convergence of the 80 ms frame
    (6-12 s; 10 ms ~3 s). Coherence ref→mic gives a linear ceiling of ~22 dB
    broadband over a reply (2-4 kHz weakest, 7-11 dB); a Wiener IR cut to
    40/80/160/300 ms gives 21.8/22.6/23.8/24.2 dB, so the 80 ms tail is not
    the limit. A standalone mdf.c harness reproduces the device's replay
    exactly. Device CPU on 41C8 (srv, top): idle 47%, playback with the
    canceller ~70%, +3 tap scorers ~105%, +3 taps at the 10 ms frame ~97%.
  - **#1229: an unlocked search of ±250 ms missed a real jump.** A lost 160 ms
    loopback batch moved the echo 151.6 → 311.4 ms and the second reply was
    never cancelled; ±500 ms relocks in 1.1 s on replay. Extraction at +18 dB
    clipped 1-2.5% of samples on loud replies, so the donut takes 12 dB of
    AEC headroom (`AECHeadroomDb`), residual −7 → −12..−18 dB.
  - **The scored mic matters.** The device scores one mic idle and in a reply
    (ch1, the first edge mic); on cap1 it was the weakest of the four (a try
    scored 0.01-0.61 on ch1 against 0.74-0.92 on ch0/ch2). Best-of-4 roughly
    doubles offline barges against ch1 alone. Delay-and-sum gains nothing (mics
    within ±1 sample). The bench taps' `SpreadChannels` began at the locked
    mic, so tap 0 duplicated the scored one.
  - **Sub-sample delay tracking is the next lever.** Integer moves of whole
    samples leave real sub-period drift uncorrected; a phase-slope tracker
    following the echo to a fraction of a sample (offline, cap1, 10 ms frame)
    gave 4 of 5 barges on ch1, against 1 with the aligner fix alone.
  - **Confounds to remember:** 41C8 was at volume 0.35 and C95 at 0.60 during
    the comparison; a donut barge's STT carried story words (`On the corner
    because`) as the gate opened on frame 2, and the real command went as
    a continuation. Two methods for echo over voice disagreed (27-28 dB on a
    quiet wake, ~5 dB at the loudest try frame); settle it with a mixed
    bench (a recorded wake at a fixed level over real echo).

- **2026-11-20, the aligner needs no faster follow once the reads are
  fixed.** With this change on 41C8 the echoref made 0 moves and 0
  re-centres across a 3 m barge session; the '200 ppm' loopback drift, the
  16 ms slips and the stale locks were all the stale reads. A branch that
  followed slips in one search, gated moves on a correlation margin and
  re-centred on the arrival gap was dropped. Kept on a local branch
  (`fix/echoref-stale-lock`): dropping a lock whose Takes come back late
  three times running. Rig sweep (30 s of silence losing N periods, then
  speech): same as main for N <= 8; N = 10-20 gets a good reference 1.28 s
  into speech against 3.52 s; N = 26 (past the ±500 ms wide search) recovers
  in neither. Worth a PR only if `[mic] loopback stall` lines show periods
  lost in the field.

- **`MicMutes`** are the board's ADC mutes; the donut has only ADC_A and ADC_B
  fitted.

- **`RingLED0`** is the angle of the ring's LED 0 in the microphones' frame:
  225 on biscuit, 195 on the donut (`ringLEDFor`). Both rings straddle the
  hours. Biscuit had 240 until 2026-12-29, 15 degrees off: LEDs 7, 10 and 2
  lit on C95 read as 75, 165 and 285 degrees (Wil, 2026-12-24). Radar had it
  until 2026-12-30: three LEDs lit there for the action button were the two
  beside it and one above, so 225. Its microphones are biscuit's too (Wil), so
  it points by arrival times as the Dots do; no raw radar capture exists.

- The idme `miccal.0-3` values are not applied: read as Q30 they are within
  0.3dB of each other, and stock's config names a Q14 default, so the format
  is unconfirmed.

- The TAS2770 plays left and right equally (biscuit and radar: right only).

**Still biscuit's, inside the drivers:** the amp switch and DAC unity, the
jack tables and the Android `stop <service>` names.

- **2026-11-03, the Dot 3 runs EchoMuse under emOS** (41C8): packer image
  from its own stock boot_a + the emos-v0.11-ea.2 release init, firmware
  v2.19.0-ea.4 installed as the wizard does, started by init through
  `start_server.sh`; registered, a full voice turn, ambient light and mute
  work. The packer refuses the 16 MB partition as its reference: trim it to
  the image's own length from the header first (9,336,832 bytes here), as the
  wizard does.
- **The Dot 3's eMMC cannot report wear.** H4G2a is eMMC 4.5 (EXT_CSD_REV 6);
  the life-time bytes 267-269 arrived in 5.0 and read 00 00 00, the spec's
  "not defined". "Not reported by this part" is the right answer.
- **2026-12-29: the stats tick wrote to the eMMC through wpa_cli.** Android
  5.1's wpa_cli (`/system/bin`, so FireOS 5 and the 64-bit emOS image) binds
  its client socket to a file in `/data/misc/wifi/sockets`, made and deleted
  on every call. C95: 60,000 write requests, 640 MB, in 5.3 days; 035T on the
  32-bit image, whose own `/sbin/wpa_cli` uses `/tmp`: 223. On the same C95,
  96 requests in 11 min 48 s before `wifi.Status` asked the supplicant itself,
  0 in 11 min 42 s after. Life time estimate 01/01 before and since 2026-09-06.
  Found from the folder's modification time: the file is always gone again.
  `/sys/block/mmcblk0/stat` field 5 is the count, and reading it writes
  nothing. On VVV (FireOS 5) 989 requests in 41 min before, about
  1,450 an hour, and 190 in 21 min after, 543 an hour, with the sockets folder
  untouched since the install. The rest is Android's own: `batterystats.bin`,
  `procstats`, `property`, `timeservice_db`. (VVV also moved from a 12-24 build
  to this one, so the fall is not all this change's.)
- The Dot 3's boot reason after a plain `adb reboot` is `wdt_by_pass_pwk`,
  which the dashboard shows as a warning: its normal reboot misread as a
  fault (not fixed).
- **2026-11-08, fixed by #1135 (schema v33).** MediaTek sends its own software
  restarts through the watchdog, so every reboot of a donut or an emOS Dot
  reports `wdt_by_pass_pwk`. The previous boot's saved kernel log
  (`em_crashlog`) now decides: it is stored as `device_boots.prev_clean`, and a
  watchdog reason with a clean log reads "(clean restart)". 41C8 and C95 both
  save `/proc/last_kmsg` under emOS; 41C8's last restart ends `reboot:
  Restarting system`.
- **2026-11-07, Bluetooth on the donut under emOS (#1134).** Two things were
  missing. emOS loaded only the WiFi modules, so `btmtksdio.ko` never loaded
  and `/dev/stpbt` never existed; init now loads it after them and makes the
  node from its uevent (a failure costs Bluetooth only). And the driver's
  `read()` returns 0 bytes when nothing is queued, which `os.File` reads as
  EOF, ending every session at its first command; the poll reader is
  @Starker3's from #1044 (co-author), on @technotiger's diagnosis in #527.
  41C8: the scan starts ~30 s after boot, no HCI errors, adverts reach HA.

## Private listening (the default since 2026-09-21)

**The spec is `docs/listening.md`; this is what the firmware does to meet it.**
Under `owwOnDevice=on`, against a controller announcing `listen_session`, with
a scorer loaded, the device is `local`: the always-on wake stream still runs
and feeds the scorer, and **nothing is sent**. A crossing opens a session in
`internal/listen.Gate`; the audio from `listen.WakeLead` (260ms) before the
crossing frame goes up as `0x07` frames tagged with the session until the controller's `listen_close`
(end of speech) or a device-side limit. `listen.Resolve` is the whole state
decision and `syncListenState` reports it as `listen_state` on every config
push and every connect.

- **The limits are the device's, not the controller's.** No `listen_ack`
  within 3s closes the session; nothing outlives 30s; mute, `StopMic` and a
  data-link drop close it. A controller that crashes mid-command must not
  leave an Echo streaming, and that can only be guaranteed at this end.

- **Missing scorer is `degraded`, never `stream`.** The button still works
  (lock_mic turns are untouched); the wake stream sends nothing. Falling back
  to streaming would make the dashboard's privacy statement false without
  anyone choosing it. The controller's `effective_mode` has the matching rule:
  it no longer degrades an `oww_local_only` device to "off".

- **One timestamp per frame, taken once**, handed to both `PushBytesAt` and
  `Gate.Push`. The scorer reports the CAPTURE time of the crossing frame, not
  when inference finished (its queue holds up to 640ms). Two clocks would
  duplicate or drop the first word.

- **The session starts `WakeLead` (260ms) before the crossing, counted in
  FRAMES back from the crossing frame** (#1014). The scorer crosses a few
  frames into a command run on from the wake word, so starting at the
  crossing cut its first word on 5 of 9 VVV captures ("time is it?"). It is
  counted in frames because the mic is read in 160ms batches: two frames
  carry near-equal stamps and batches land 130-190ms apart, so a start chosen
  by time moved by a frame. The window that works is about two frames wide
  (240-280ms quiet, 180-340ms barge, 38 dumps replayed through HA's whisper,
  2026-10-23); anchoring on the score's peak was tried and is no better,
  since the score plateaus for 2-4 frames. The part of the first frame before
  the lead is silenced on a copy: the ring's buffer is shared.

- **2026-12-10: the lead is now found per wake (`internal/wakeend`, #1173),
  and `WakeLead` is the fallback.** Subsequence DTW of the ring's mel frames
  against marked takes of the wake word (templates, stamped into the
  classifier's ONNX metadata); the median of the templates' ends. Judged by
  Whisper's clean-start window, not a marked end: cutting AT the aligner's
  end gave a clean transcript on only 17 of 37 run-on clips, and 8 of 168
  clips have no clean cut at all ("Jarvis is" -> "this is"). Chatterbox set,
  7 cloned voices x Hey Jarvis/Hey Verona x 6 commands x 2 takes, decided at
  the crossing with no lookahead: run-on 14/29 clean vs WakeLead's 12/29;
  paused 44/46 vs 38/46. Tried and not used: a trained BiGRU end detector
  (ties DTW, 18/31, only once the test engine is in its training; 54% at
  ±30ms on an unseen engine), a silence-first rule (adds nothing once
  templates are licensed Kokoro/Piper), extending through falling energy,
  shifting the cut, averaging DTW with the detector, marking templates at
  their own window centre (all flat or worse). Same-voice "enrolment"
  templates did not beat 72 cross-voice ones. Piper x24 = x72. Scripts and
  numbers: em-diag/wake-end-2026-12-09, notes plan-wake-end-2026-12-05.md.
  15LE (armv7): 52 ms per wake with the C/NEON DTW (Go loops: 217 ms); fewer
  templates or a 1.3 s ring cost accuracy. Bench 2026-12-10, 15LE, one real
  speaker, Hey Verona (Piper x32 templates): 9 turns, no wake word in any
  transcript (the fixed lead had let "Hey Verona" through); leads 75-325 ms.
  3 of 7 transcripts began with a stray "Now"/"They": re-cutting the
  recordings, two needed the cut 80-120 ms later and Whisper heard the third
  clean (so possibly HA's STT). +120 ms would have cleaned all seven without
  losing a first word, but the offline set says shifting does not help:
  decide on a real-voice set judged with HA's own STT.
- **2026-12-20, real voice: the stock Hey Mycroft templates end the word
  ~260 ms early; snap-to-pause decided (Wil).** Wil, Yeti Nano at ~1 m, 10x
  "Hey Mycroft, (command)" + 10x "Hey Verona, (command)", truth = start of the comma
  pause; the Echo's pipeline offline (oWW crossing 0.5, 2 s ring, reference
  DTW). Mycroft with the shipped Piper x32 templates: median -260 ms, 8/10
  more than 150 ms early (fixed lead: -295 ms, so not a regression); Verona
  (forge-stamped) +35 ms, 8/9 within 80 ms. Not the window: extending the
  ring 80-240 ms past the crossing changed nothing. Not the -35 dB trim (it
  removes 0 ms from the real takes). Templates from Kokoro run-on clips were
  worse (-375 ms); leave-one-out templates from Wil's own takes -75 ms (test
  only, not shippable). So synthetic "-croft" is shorter than a real one.
  Snap: wait 300 ms after the crossing and start at a >= 200 ms pause (every
  10 ms frame below the ring's p98 - 25 dB) found after the DTW end, else the
  DTW end: paused Mycroft -260 -> +25 ms (9/10 within 80); Kokoro run-on
  unchanged (66/87, none late; 150 ms pauses gave one late snap that would cut
  the first command word). This revives 12-10's silence-first WITH lookahead
  (it added nothing decided at the crossing). Next: per-Echo offset learned
  from wake scraps in transcripts. One speaker; run-on set synthetic.
  Data: em-diag/wake-end-mycroft-2026-12-17/yeti/RESULTS.md.

- **A crossing inside an open session is words, not a wake** — `Gate.Open`
  refuses and `onWakeCrossing` drops it.

- **`mic_stop` does not stop local listening, and does not end sessions.**
  It ends a lock_mic turn and hands straight back to the wake stream, which is
  what hears a barge-in over the reply. Sessions end only by id
  (`listen_close`): mic_stop carries none, and one crossing a barge-in's
  `oww_wake` on the wire would close the session the controller is about to
  take. `mic_start` with lock_mic
  REPLACES the wake stream rather than being refused as "already active",
  which is what the button and HA follow-up questions rely on.

- **The barge bar applies to music too** (`speakerPlaying`), mirroring the
  controller's wake-over-music rule, and at that bar the scorer needs **two
  consecutive frames** — em_barge.decide's rule, now on the device because a
  private Echo sends the controller nothing to decide over. **Such a crossing
  is dated from the FIRST of the two frames**; dated from the second, the
  barge session started a frame late and "stop" reached HA as "Nope".

- **The Echo cuts its own reply at a barge crossing** (`listen.CutReplyOnBarge`,
  #1014), instead of waiting a round trip for the controller's `speaker_flush`
  (1.3s late on a stalled link). Only while the reply is still to be heard
  (`replyStillHeard`): the barge flag stays true for `ScoreSpan` after a reply
  ends, and a cut there flushed a silent speaker. Up to ~210ms (the ALSA ring
  plus a period) still plays after the cut and is sent with the session.
  **Dropping that reply audio from the session was built and removed**: it
  fixed "Oh, never mind" after a pause, but once the session started earlier
  and the Echo cut its own reply the pause case was clean without it, and it
  ate a command run on from the wake word ("it." for "what time is it").
  Dropping the ALSA ring on the cut is the untried next step; it needs a
  GoTinyAlsa change and would click ducked music.

- **The beam lock ends with the listen session** (2026-11-06). Since private
  listening (09-21) the controller locked the beam at `listen_ack` and
  unlocked after the whole turn, reply included, so barge-ins were heard
  through whichever edge mic the turn had picked; streaming had released it
  at the reply's mic restart. On 15LE the same 2 m spot barged 4/4 with a
  near-side lock (ch0/ch5) and 0/4 with a far-side one (ch3/ch4), which is
  "works during thinking, not during the reply" (no echo while thinking).
  The device now unlocks when the session closes and ignores a lock with no
  session open (`beamStep`); the controller sends `beam_unlock` after its
  turn closes for older firmware. This restores the old behaviour (the
  centre mic through the reply); it is not shown to be the best mic. On a
  bench of 32 labelled wake words mixed into a recorded reply, every mic
  scored 9-38% barge recall at 1-2m, and +12dB of voice only reached 70%:
  the residual echo after the ~11dB canceller is what loses the wake word.

- **Older controllers keep the old behaviour.** Without `listen_session` the
  state is `stream` in every mode, because an old controller only acts on a
  device wake when stream frames are arriving.

- **2026-11-18, barge at 3m on C95: one frame at the wake bar now barges.**
  Four 2-minute rounds over long replies (~37 attempts). The device's own
  score trace showed 9 misses that held the 0.25 barge bar for ONE frame
  only, four of them at 0.53-0.73, and the two-frame rule cut none. A
  20-minute soak of 21 stories with nobody talking: 15,156 frames scored,
  one frame at 0.302, every other reply peak <= 0.006. So a single frame at
  `owwThreshold` crosses during playback as well (not with minFrames > 1).
  Ruled out the same night: cutting the reply's 175Hz voicing peak by 6dB
  (same story text, no gain), and the centre mic is the wrong one to score:
  offline the edge mic facing the talker scored about twice its recall.
- **2026-12-20, voice barge over a long LLM reply missed (15LE, dev add-on,
  house HA 2026.12.2).** Reply-window wake peak 0.16 under the 0.25 bar for
  950 frames (76 s); radar-TTS barges 0/2, a person 1 of several. Same
  weakness as the 11-06 barge record (centre mic 9-35%); not attributed to
  that bench firmware (no A/B run).

## On-device wake word (shadow mode)

The Echo can run the wake model itself. `owwOnDevice` = `off` (default),
`shadow` or `on`; an unknown value normalises to `off` at BOTH ends rather than
being guessed at — the two plausible guesses are "score silently" and "start
triggering", and one of those is a live behaviour change on a device that
cannot honour it. Neither end may assume the other is the careful one.

**`on` is gated on the `oww_trigger` capability, which is separate from
`oww_shadow` on purpose.** Shadow shipped first, so there is firmware in the
field that scores and reports without being able to act on it; offering those
`on` produces a device that scores perfectly and never answers.
`em_shadow.effective_mode` degrades `on` to `shadow` when the capability is
absent — never to `on`, which would leave the controller waiting for wakes the
firmware has no code to send while no longer acting on its own. That is a wrong
answer rather than the old behaviour, which is the line the whole capability
rule is drawn along.

- **2026-11-03, a custom wake model that "stops" after a turn (#1094) kept
  scoring**: the Echo scored every frame of the dead stretches (about 15,700
  frames in 22 minutes, 0 drops, 55-74 ms inference); the model's scores just
  never crossed 0.50 again. Read `wake_counters.dev_frames`/`dev_drops` before
  calling a stall.

### `on` — the device decides, the controller keeps watching

The device sends `oww_wake` (score, the threshold it actually cleared, and how
long AGO — never a timestamp) instead of `oww_shadow_cross`. It lands in
`Device.pending_wake` and the wake listener acts on it on its next mic frame
(~80ms), because that is where turn setup lives: capture routing, beam lock and
arbitration have to happen together, and driving them from the control-plane
handler would be a second copy of the most delicate sequence in the controller.
`em_shadow.decide_wake_source` is the decision, pure and tested, for the reason
`em_button.decide` and `em_linkauth.decide` are.

- **The controller keeps scoring, and its detections stop triggering.** Its
  score still records whether it agreed (`turns.ctrl_wake_score` /
  `ctrl_wake_delta_ms`, schema v17) — the comparison that justified shipping
  this, with the roles inverted, and the only place a *controller* miss can be
  seen at all. Without it, turning a device `on` would silently end the
  measurement: every turn would show a device score with nothing to compare
  against, which reads as perfect agreement rather than as no data.

- **It is also what leaves barge-in alone.** Barge is scored controller-side
  over the turn's own audio (`_barge_watcher`) and is untouched by this.

- **`last_wake_mono` is the CROSSING instant, not arrival.** Using arrival
  would fold the network hop into every comparison and every arbitration
  decision, which this fleet's measured 1.1–2.6s RTT excursions make certain
  to matter.

- **Mute is checked on the device** (`onWakeCrossing`), not only controller-
  side. The existing `mic_start` refusal plus the hardware ADC mute already
  make a muted wake harmless, but "harmless" still means the ring lights up and
  HA runs a pipeline because a muted device thought it heard something. The
  crossing is still *reported* — it is real data about the detector.

- **A pending wake expires** (`MAX_PENDING_WAKE_S`, 4s, measured from the
  crossing). A wake that stale means the person has finished speaking, so
  acting on it answers into silence; expiry logs the age, which is the
  instrument for whether the trigger needs more slack.

- The trigger label is `wakeword-dev(score)`, which still matches every
  existing reader's `wakeword` prefix — including `_persist_turn`'s shadow
  block.

**Arbitration compares capture times, measured so time in flight cannot move
them** (2026-09-22; docs/listening.md is the reference). A wake carries
`capturedMono`, the crossing frame's capture instant on `client.MonoMs`'s
clock, and every ping reply carries `mono`; the controller maps the one onto
its own clock through the cleanest exchange of the last two minutes
(`em_listen.DeviceClock`). The first version dated a wake as arrival − `ageMs`
− half the RTT, which is right only when the message was not delayed: on the
bench a wake spent 3.1s in flight and read as a separate utterance.
A controller-scored wake is dated from the stream's sequence numbers instead
(`CaptureClock`), so no firmware is needed for that half. A claim heard
within the window of the winner's cedes whenever it arrives, the winner is held
for the window plus 3s, and a granted claim is never revoked.

**Shadow mode scores and reports; it never acts.** It exists to answer whether
on-device detection is good enough to trust, by comparing both detectors on the
same audio. The tap sits where the ungated wake stream's frames are written to
the wire, so the device scores byte-identical 80ms frames on identical
boundaries — a score difference can then only be the engine, not the framing.

Three things are load-bearing:

- **Inference must never run on the mic goroutine.** It costs ~31ms per 80ms
  frame, the mic loop reads 160ms ALSA batches, and the ring is only 160ms
  deep — two frames inline would spend 62ms of that budget and risk the capture
  stalls that lose whole batches. `shadow.Scorer.Push` hands off to a buffered
  channel and returns; the scorer goroutine **drops frames and counts them**
  when it falls behind. A shadow run that drops frames is informative; one that
  stutters the microphone is not.

- **Nothing is sent per frame.** Threshold crossings go immediately (they are
  rare — a refractory period collapses each utterance to one — and their whole
  value is the timing). Everything else is a window summary riding the existing
  ~30s stats tick, so the DB cost is one extra upsert per 30s per device.

  The window summary carries `maxInferMs` and `maxGapMs` (schema v16) because
  `dev_drops` alone had stopped being able to answer its own question — turn
  bursts, core hotplug and controller redeploys were each falsified by
  measurement. A drop means the 8-frame (640ms) queue overflowed, which has two
  causes needing opposite fixes: the slowest single inference is the CONSUMER
  stalling, the longest gap between frames arriving is the PRODUCER bursting.
  **Maxima, not averages** — a stall IS the tail, and a 700ms event averaged
  over 375 normal frames disappears. They are `atomic.Int64`, not mutex state,
  because `Push` runs on the mic goroutine; and the gap is measured in
  `enqueue` so one site covers `Push` and `PushBytes` alike, the same reason
  drops are counted in exactly one place. Note the first frame must record NO
  gap: a zero-valued `lastPush` would report a gap of however long the process
  had been running and point at a producer stall that never happened.

- **The device never sends a WALL-CLOCK timestamp.** An Echo's wall clock is
  bogus before NTP, so it reports how long *ago* a crossing happened and the
  controller converts against its own monotonic clock — same reasoning as the
  RTT instrumentation. `capturedMono` and the ping reply's `mono` are the
  device's MONOTONIC clock, which is immune to that, and mean nothing until
  the controller has mapped them.

**Thresholds must match or the comparison is meaningless.** The controller drops
its wake bar to `bargeInThreshold` while the speaker is streaming (echo at the
mic is ~25dB louder than the person, so speech-over-TTS scores are depressed), so
the device mirrors that: `shadow.Scorer.SetBargeThreshold` uses the lower bar
while `PcmSpeaker.VoiceAudible(wakeword.ScoreSpan)` is true (arriving, queued, or
played within the 1.96s the model can still see — it was `IsStreaming`, "still
arriving", until 2026-09-22, which dropped the bar ~0.1s into a reply), and never *raises* the bar if
misconfigured above the normal one. The device reports the threshold in force
with each window summary; it lands on the turn as `dev_threshold` (schema v15).
`turns.wake_threshold` now records the **effective** threshold the wake actually
cleared, not the nominal one — recording 0.5 for a wake that fired at 0.055 made
rows self-contradictory (present in data since at least 2026-07-25) and made
every barge-in look like an on-device miss. The activity rollup therefore reports
three buckets, not two: agreed, missed, and **not_comparable** (controller used a
lower bar, or the device's threshold is unknown).

Correlation (`em_shadow.ShadowTracker`, schema v13) happens at turn-persist
time, not at detection: the crossing report can land after the wake it belongs
to, and by turn end it has had seconds to arrive. The nearest crossing within
`MATCH_WINDOW_S` (2.0s) wins and is **consumed**, so two turns in quick
succession cannot both be credited to one crossing. The window is loose on
purpose — both detectors see the same frames but not in the same detector
*state*, since the controller drops wake frames while a turn or TTS is in
flight, and a false "miss" argues against a feature that is actually working.
`turns.dev_shadow` records whether the device was scoring at all, which is what
separates "the device missed this" from "the device was not looking";
`wake_counters.dev_*` carries the hourly view, where crossings with no matching
turn are the false-accept side that per-turn rows structurally cannot show.

Requirements and cost: ONNX Runtime plus the three models must be installed at
`shadow.DefaultDir` (`/data/local/share/echomuse/oww`, override `EM_OWW_DIR`)
— they are **not** in the firmware, since 12.3MB would double the OTA payload
and both A/B slots. Absence is an ordinary condition, logged once, and the
device carries on with controller-side wake word. `device/tools/oww_probe`
verifies a device reproduces Python and reports the real CPU cost. With the
streaming embedding (#894, `embedding_stream.onnx`, installed with the other
assets) it costs ~23% of one core on VVV (`oww_probe`, p50 17.3ms), against
41% for the stock embedding it falls back to when the file is missing or
disagrees at load; either is on top of the ~18-20% mic-pipeline baseline, so
**enable it on one device at a time**.

**The scorer pointer must be re-read PER FRAME, never cached for a stream.**
A config push replaces the scorer and **closes** the old one, so a mic stream
holding the pointer it captured at `StartMic` is feeding a dead object. This
cost two bugs in succession on 2026-08-16, and the second is the instructive
one:

- `Close()` used to close the channel `enqueue` sends on, so the next 80ms
  frame panicked the process. It restarted in ~6s, opened a fresh mic stream,
  picked up the new scorer, and worked — the crash was **accidentally
  self-healing**.

- Making `enqueue` drop silently removed the crash *and* the recovery. The new
  scorer then received nothing and detection stayed dead until the next
  `StartMic`, which only follows a voice turn, which cannot happen because the
  wake word is dead.

So `Close()` signals a dedicated `quit` channel and never closes `ch`, AND the
push site re-reads `d.ShadowScorer()` per  frame. A mutex read per 80ms is
nothing beside the inference it feeds. Both halves are needed; either alone
leaves a device that goes deaf or panics. The comment that justified caching
("a stream that began before the change keeps using the scorer it started
with") described exactly what made it fatal.

**A missing classifier used to silently deafen a device under
`owwOnDevice=on`.** The device cannot score without the model, and the
controller has stood down and no longer triggers on its behalf — so nothing
fired, nothing warned, and the dashboard reported the device as healthy. That
is a degradation to *no* behaviour, which the capability rule above exists to
forbid. Selecting a wake word a device was never provisioned with is enough to
produce it, and that is an ordinary dashboard action.

**Bouncing the HA connection flaps EVERY entity for that device.**
`update_oww_model` drops and remakes the connection so HA re-reads the wake
word, and that is the only lever the protocol offers — HA calls
`_update_satellite_config()` from `async_added_to_hass` and nowhere else. The
cost is that the voice assistant, media player, event and sensor entities all
go unavailable and back in the same instant.

For the **event** entity that is user-visible and looks like a fault: HA's
`EsphomeEvent._on_device_update` deliberately writes state on reconnect
("Event entities should go available directly when the device comes online"),
restoring the last event's timestamp. `_trigger_event` is NOT called, so HA
does not think a new event happened — but a **state-triggered** automation sees
`unavailable` → timestamp and fires. Reported 2026-08-17 as "changing the wake
word triggers a long button press"; the controller had sent no event at all.
The user-side fix is `not_from: [unavailable, unknown]`, documented in
docs/configuration.md. Worth remembering before adding any new bounce.

**The fix is install-before-switch, not a fallback.** A device is never told
about a new `owwModel` until the classifier is on it
(`em_oww_sync.hold_back_model` swaps the key back to the current model, and
`_install_then_switch` pushes the real config once the file has landed). The
device keeps listening for its CURRENT wake word, on-device, throughout; if the
install fails it simply stays there and says so loudly.

The first attempt stood the device down to controller-side scoring while the
model installed. That works and was rejected: it silently overrides a setting
the user chose, and the dashboard goes on reporting `owwOnDevice: on` — the
same "reports healthy while something else is true" shape the capability rule
exists to forbid. On firmware from before private listening there is no
privacy difference between the modes (it streams either way); on current
firmware there is all the difference, which makes a silent override to
streaming the worst version of this.

Only devices that actually score locally are held back — with
`owwOnDevice=off` the file is irrelevant, so the change stays instant. Both the
old and the incoming mode are consulted, or a save that enables on-device
scoring while changing the wake word slips through on the old mode.

**A missing model never changes the mode — for the offline case either.**
Install-before-switch covers every path where the device is connected;
**`em_oww_sync.reconcile`**, run in the background from the connect
handler, covers the one where it was not — a device whose wake word changed
while it was offline is told to use the new model by the ordinary connect-time
config push, with nothing checking it has the classifier. The reconcile
installs it and pushes the config again so the scorer rebuilds. Until then the
device keeps its mode and answers the button. It used to drop the mode to
`off` so the controller would trigger meanwhile (`effective_mode`'s
`model_ready`); private-listening firmware was already exempt, and on
2026-09-22 Wil removed it for older firmware too and declined an opt-in for it
("the button still works regardless") — `effective_mode` now takes no
readiness at all, and a test pins that the reconcile never assigns the mode.

The hold-back is invisible at the call site — the config push looks entirely
ordinary and the whole guard is that one key was swapped out first — so tests
pin the ordering, the capability gate, and that a failed install returns rather
than falling through into the switch. The install runs as a background task:
blocking the config save on a multi-megabyte shell-plane push would time out
the request without making anything safer, and nothing is degraded while it
runs.

**Every device carries all four stock classifiers**, not just the one selected
when it was provisioned (`em_oww_assets.STOCK_MODELS`, 3.04MB for the set).
That removes the whole class of "you selected a wake word this device has never
had" for stock models — which under `owwOnDevice=on` is a device with no wake
word at all. The set is what `dashboard.jsx`'s `WW_MODELS` offers, pinned by
test in both directions: a wake word offered but not installed is #191, and one
installed but not offered is dead weight. openwakeword's `timer` and `weather`
are NOT included — they are intent models, not wake words, and are offered
nowhere.

Both transports share `desired_assets` (`include_stock` defaults True), so a
device provisioned today and one synced today carry the same files.

**`CLASSIFIER_SLOTS` budgets LEFTOVER CUSTOM classifiers, not every classifier
on the device.** It used to be a budget for all of them, which was right while
only the selected model was ever desired; the four stock models fill it exactly,
so under the old rule installing them would have silently deleted every custom
model on the device — including ones a user trained and cannot re-download.
Stock models are required by definition and never evictable.

**Reconcile-on-connect** (`em_oww_sync.reconcile`, reached through
`em_reconcile.on_connect` — see controller/CLAUDE.md for the other two payloads
that ride with it) closes the offline case, and four rules keep it from doing
harm:

- **Failure to LOOK is not evidence of absence.** Any error reading the
  device's inventory changes nothing — the shell plane is very likely not up
  yet moments after connect. Only a successful listing that lacks a file
  counts.

- **Repair, never switch.** The mode is left alone whatever is missing; a
  device missing its selected model is warned about, repaired, and sent the
  config again so its scorer rebuilds. **Every device carries the full set
  whatever its mode** (`em_oww_assets.reconcile_action`), so switching modes
  never waits on an install.

- **Quiet when there is nothing to do.** Devices reconnect often on this
  fleet, so the ordinary path is one shell round trip and no log line.

- **An install is followed by the config** (`em_oww_sync.push_config`,
  #1029): the firmware builds its scorer from the config push, so a model
  installed without one sits unused. The dashboard's **Install assets** said
  "restart the device" for this until 2026-10-24, and the reconcile's own
  repair path already re-pushed; now both do.

Presence is judged by **md5, not filename**: a re-trained custom model keeps
its name, and counting that as installed leaves the device scoring against a
classifier that silently disagrees with the controller.

**"Can it score today" and "is it complete" are two questions, and only the
first was ever asked.** `missing_selected_classifier` decides whether the
device is deaf (warned about, config re-pushed once repaired), and correctly
looks only at the selected model —
a missing spare is not a deaf device. But nothing looked at the spares at all,
so Office ran from 17 August to 2026-09-02 without `alexa`, `hey_mycroft` or
`hey_rhasspy`, scoring its own wake word perfectly and reported healthy by
every panel. The status was right; the question was too narrow, and the cost
lands the day someone selects one of the missing ones — which is the deaf
device the whole path exists to prevent. `em_oww_assets.missing_assets`
answers the wider one, and the reconcile acts on it **without degrading
anything**: repair quietly, log at info, no warn event, because the user has
lost nothing today.

The rest of #191 — custom slots and a per-device Repair action — is designed
on the issue and not yet built.

### Asset distribution (`em_oww_assets.py`)

Installing those files is automatic. `em_oww_assets` plans (pure, unit-tested);
`em_api` carries it out. Two transports, one plan: the **provisioning wizard**
pushes over USB/ADB (a fresh device is not connected to the controller yet, and
USB suits 15MB far better than a base64 heredoc), and **fielded devices** use
the shell plane from the device's Updates tab. The wizard step is **mandatory**
— a device advertising `oww_shadow` without the assets is exactly the "I
enabled it and nothing happened" this removes.

- The ARM runtime is **vendored into the controller image**, pinned by AAR
  sha256 (`onnxruntime-android` 1.19.2), so devices never need internet. The
  models come from the installed openwakeword package or `oww_models/` — no
  second copy to keep in step.

- **md5 is the only definition of success**, both transports. Push to `.part`,
  rename only on match: a truncated file is the right size and fails later at
  `dlopen` with an error naming nothing.

- **Four classifier slots, LRU by device mtime** — no controller-side
  bookkeeping to lose across a restart. The selected model is **pinned**;
  evicting it is the one outcome that breaks a device rather than costing a
  re-push. Only files positively recognised as evictable classifiers are ever
  deleted.

- Free space is checked against **what actually needs sending**, so a device
  that already has everything is never blocked. Read it with
  `parse_free_mb`, never an awk field index — busybox wraps a long filesystem
  name onto its own line, so `$4` is the *percentage* on these devices, which
  parsed as "unknown" and silently disabled the check.

- **`TransferResult` is truthy-compatible so existing `if not …` call sites
  keep working — which is exactly how a call site that treated it as a LIST
  reached a release.** `_sync_oww_assets` assigned the per-file transfer
  result over its own `pushed` accumulator, so the first file replaced the
  list and the append raised `AttributeError`. Every classifier push 500'd,
  and provisioning is the only other path that installs one, so a device
  could never be given a wake word it had not been provisioned with. Pinned
  by test.

- `DEVICE_DIR`, the shared model names and the classifier stem rule are pinned
  against the firmware constants **by test**. Drift installs assets the device
  never looks for, and the only symptom is shadow mode silently never starting.

- **`silero_vad.onnx` rides the same path, for the turn stream's speech gate**
  (`internal/client/speechgate.go`), and it is NOT openwakeword's copy. As
  shipped, that file takes ORT 1.19 on armv7 down with SIGBUS (`BUS_ADRALN`)
  inside `CreateSession`: its tensors are protobuf `raw_data` at arbitrary
  offsets. Rewriting the int64 tensors alone still faulted and graph
  optimisation off did not help; every tensor in its typed field loads and is
  bit-identical (`controller/tools/silero_typed.py`, run in the Dockerfile's
  `silero` stage, input and output pinned by sha256). **It presents as a
  hang**: debuggerd itself crashes dumping the 32-bit process, the tombstone
  is 340 bytes, and the process sits in state `T` with no output — look in
  `logcat` for `BUS_ADRALN`, not in the tombstone. The asset is optional and
  never evictable; a device without it gates on RMS as before, and picks it up
  on the next turn once installed, no restart. Measured on VVV: 9.2% of one
  core at 12.5 frames/s continuous, p50 6.9ms; it only runs while a turn is
  open. Every device carries the full asset set whatever its wake word mode
  (controller `reconcile_action`), so this reaches controller-scoring devices
  too, on their next connect.
- 2026-11-20, 41C8 (donut) on the stale-read-fixed bench build (server_x),
  3 m barge round, 120 s, 86 s of full-volume reply: offline replay of the raw
  capture found 9 wake attempts over playback; the device's
  own stream passed the two-frame barge rule on 6, 8 of 9 peaked >= 0.5, and
  the controller logged on-device wakes at 0.55-0.89 throughout. Offline
  variants against the same capture, mean over 4 mics: speex echo 23.5 dB
  removed; + preprocess residual-echo suppression 25.8 dB but barge-rule
  catches 4.8/9 vs 5.3 (helps one quiet try, costs two loud ones); x^2 far-end
  channel (#1219) +0.0-0.3 dB, 5.6/9: the donut's speaker has no even-order
  distortion worth cancelling, unlike the Dot 2's. Neither is worth shipping
  for the donut. Replay traps: the loopback-to-mic lag is 1469 samples
  (constant, sync clean) and the reference needs ~32 samples of lead or the
  echo onset falls before tap 0 (8.5 dB -> 19.8 dB); speex preprocess skips
  residual suppression entirely while denoise is off.
- 2026-11-20, 15LE (Dot 2, emOS 32) on the stale-read fix (chunked mic reads,
  AvailMin): capture clock went from 176 ppm "fast" (EA ea.1, 19 h) to flat
  (-150 ms first-batch offset, 0 ppm), so the Dot 2's "fast clock" was the
  same stale whole-ring reads as the donut's. Idle mics carry a 45 Hz tone at
  ~950 rms (Wil's server fans, acoustic; also on plain main). 3 m barge round,
  11 tries over full-volume announcements: the wake scorer's mic (ch6) caught
  4; offline, the best other mic passed the two-frame barge rule on 10 of 11
  (ch0-ch2, the side facing the talker, 0.71-0.93 where ch6 scored 0.01-0.23).
  The misses are the scoring mic facing away, not sync or cancelling (11-14 dB
  on device and offline alike). All four catches were then closed by the
  controller: the wake-over-announcement bug fixed the same day.
- 2026-11-20, same 15LE round replayed through the 11-11 bench beam union
  (sd0.1_30, rtf-en0.01_45, rtf-sd1.0_45 on the per-mic canceller output, no
  post-filter): two-frame barge catches of 11, mean over 4
  frame phases: ch6 alone 4.25, three beams 10.5 (ch6 adds nothing), three
  plain mics (ch0/2/4) 8.25, all seven mics 9.5. No false fire in 20 s of
  reply with nobody talking (max 0.04): too short to bound the false rate, which
  11-11 put at 1-2/h only at bars of 0.15-0.20. The beams were learnt on 15LE
  itself on 11-06, so this is the same unit, room and talker: not yet shown on
  another Dot 2 or on the radar.
- 2026-11-20, 15LE (Dot 2, emOS 32) with three reply taps (#1241, ch0/2/4
  evenly spaced from the last lock): Wil barged 6 announcements at 3 m and
  all 6 were cut, wakes 0.54-0.86; the wake stream's own mic (ch6) peaked
  0.003-0.055 on every one, so each catch was a tap's. All six from one
  spot, yet the tap set swung between ch0/2/4 and ch1/3/5 as the beam lock
  wandered (ch4, ch0, the ch1/3/5 side): evenly spaced taps held up where
  three beside the lock would have bet on a wrong direction. Second round,
  one try from each button and both diagonals: all 6 announcements cut,
  wakes 0.27-0.89, but two took three attempts each (Wil), so about 6 of 10
  attempts; the stream alone would have missed two of the catches (peaks
  0.16, 0.26). Round 1's attempt count was not recorded. Count attempts,
  not announcements cut. Server CPU during a reply 69% ->
  97% of a core (peak 126% at the reply's start, scorers primed), idle 33%
  unchanged; 2 cores online. No false-barge figure yet: no reply played with
  nobody talking.
- 2026-11-20, donut beams offline on the 41C8 3 m round (per-mic speex
  outputs): plane-wave superdirective MVDR (diffuse,
  loading 0.1) for the four button mics, 12 azimuths. Two-frame barge catches
  of 10 tries, mean of 4 phases: the four plain mics 6.75; three evenly spaced
  beams 5.25-6.50 depending on rotation; four beams 5.75; all twelve 7.25. No
  false fire in 49 s of reply-only audio for any set. Geometry-steered beams do
  not beat plain mics on the donut (4 mics, 3 degrees of freedom); talker-learnt
  steering was not tried (no calibration capture on 41C8).
- 2026-11-21, donut 41C8 moved to the lounge (no other Echo listening), volume
  21%, Wil at 6, 4 and 8 o'clock, 3 m at 6 and nearer 4 m at 4 and 8. Quiet
  wake 10/10 first try (crossings 0.51-0.87, peaks 0.79-0.92). Barge over a
  28 s announcement, one try each, on the 11-20 bench build (taps + stale
  reads, speex frame 1280): 4 of 8; every miss peaked 0.03 or lower against
  the 0.25 bar, i.e. nothing heard, and 6 o'clock went 0 of 3. Replaying the
  captures through speex at 10 ms frames removed 19.4-21 dB of the reply
  against 14-15 dB at 80 ms (the device's own 14.5-19 dB, which was the
  "gap at source" of 11-20), and the misses scored 0.57, 0.90 and 0.85 on a
  tap at 160 against 0.00 at 1280; one miss (the first announcement of a
  window) scored nothing at any frame. 20 ms frames removed 18.6 dB, 40 ms
  17.2 dB, and recovered fewer. Bench build at 160: 11 of 12 live (5/6 then
  6/6, 6 o'clock 4 of 4), +6% of one core during a reply (112% vs 106%),
  idle unchanged, reply self-score peak 0.09. The one miss (8 o'clock, ~4 m)
  showed no voice burst in the cancelled audio and scored at most 0.35 with
  residual suppression: level or model, not residue. The same replay on
  15LE's 11-20 Dot 2 round gave +0.1-0.4 dB at 160 (9.9-13.9 vs 10.2-14.0),
  so #1211's one-block filter costs the Dot 2 nothing and donut 6 dB. Not
  established why: a longer or more diffuse echo path on the donut needing
  the finer partition is the guess. Captures in
  em-diag/donut-lounge-2026-11-21 (local).
- 2026-11-22, reply taps vs ONE locked mic, offline, Hey_Verona, rule = two
  frames >= 0.25 or one >= 0.5, mean of the capture's frame phases. C95 11-18
  (4 rounds, 37 attempts over replies, talker still): ch6 alone 6.75, the
  single mic SRP-PHAT picked at the preceding wake 7.0, energy-burst pick
  5.5, best-scoring mic at the wake 4.6; ch6 + 3 taps 16.0, all seven 18.9.
  41C8 11-20 (8 tries): fixed mics 4.25-6.0, locked from the previous try
  3.5-4.25, all four 6.25. So the taps win by scoring several looks at a
  near-threshold score, not by finding the talker's side: the best-scoring
  mic moved between opposite mics from try to try with the talker standing
  still, on both boards. SRP-PHAT (300-4000 Hz, 7 mics, 5 degree grid) was
  the only stable direction: 20-30 degrees on all 15 quiet wakes across the
  4 C95 rounds, where the energy-burst pick landed on 5 different mics.
  During playback both estimators failed on 15LE (0/7 agreement with the
  best mic; residual echo dominates), so direction must be taken before the
  reply. Scripts: scratchpad lockreplay.py, c95lock.py (not kept).
- 2026-11-22, AEC3 rematch on the donut after the capture fixes (#975 does
  not apply: the donut's loopback is clean), offline on 41C8 11-21 round 4
  and 11-20 round 4, same mics, aligned reference and scorer. Removed during
  reply, mean of 4 mics: speex (frame 160) 19.9 / 23.5 dB, AEC3 linear 10.0 /
  16.9, AEC3 full 13.4 / 28.4. Barge catches by any mic over audio-found
  tries: speex 2.25/7 and 5.75/14, AEC3 linear 0 and 1.75, AEC3 full 0 and 0
  (its suppressor removes the talker with the echo). Speex stays. Same
  rounds: missed and caught tries sit at the same ~10 dB over the residue
  (e.g. 9.6 dB caught at 0.88, 9.7 and 10.5 dB missed at 0.07), so the misses
  are the model's all-or-nothing response at that SNR; residue-trained v3
  (11-20) did not move it.
- 2026-11-22, model-agnostic front-end sweep on the same two donut rounds,
  shipped Hey_Verona, barge catches by any mic (11-20 of 14 / 11-21 of 7):
  make-up gain +6/+12/+18/+24 dB 5.75 / 1.75-2.25 (flat: the log-mel front
  end does not care about level in this range); high-pass 200 Hz 5.75 / 1.75,
  400 Hz 5.50 / 1.75 (no help); scoring at a 40 ms hop instead of 80 ms
  6.00 / 3.00, +0.25 and +0.75 tries for double the scorer CPU across four
  streams. Same audio through livekit-wakeword's conv-attention heads (#838,
  same features, static [1,16,96] export): small 9.0 / 4.0, medium 7.5 / 4.0;
  highest score over 31 s of reply with nobody talking (11-20): forge 0.05,
  small 0.15, medium 0.59 (medium would false-barge). Needs an hour-long
  reply soak before any of it goes on an Echo.
- 2026-11-22, false-barge soak on 41C8 (office, normal volume 71/127, 30
  stories, 38.5 min of reply scored on the device's own scorer inputs, people
  talking in another room): fires per model and rule, via
  controller/tools/barge_replay.py. forge Hey_Verona 0.25/0.5: 1 (a tap at
  0.49). livekit small 0.15/0.3: 20; 0.20/0.40: 1; 0.25/0.50: 0. livekit
  medium 0.45/0.7: 2; 0.55/0.8: 1. Barge catches on the 11-20 / 11-21 rounds
  for small: 9.0 / 4.0 at 0.15/0.3, 8.5 / 4.0 at 0.20/0.40, 7.5 / 4.0 at
  0.25/0.50 (forge 5.75 / 2.25). So small at the shipped barge rule is the
  candidate; medium false-barges. Open: its idle wake threshold. On
  synthetic positives small at 0.50 recalled 10% vs forge 26% (#838 results),
  and the wake threshold is also the barge rule's one-frame bar, so quiet
  wakes at 0.5 vs 0.3 need a real-voice round before it ships. Wil listened
  to all four fires at realistic bars: reply residue in every one, none the
  people talking elsewhere, so they are true false barges (forge ~1.6/h).
- 2026-11-22, late-reverb suppression and a coherence gain on the donut
  barge rounds, offline, after the device's speex AEC, shipped Hey_Verona at
  +12 dB, 4 mics, rule two frames >= 0.25 or one >= 0.5, 4 phases. Lebart
  2001 (exponential decay, Td 50 ms) per mic: T60 0.3 s 5.50/14 and 1.25/7,
  T60 0.5 s 2.50/14 and 1.50/7, against 5.75/14 and 2.25/7. Allen 1977 /
  Zelinski 1988 coherence gain (mean pairwise |cross-PSD| over mean
  auto-PSD, squared, floor 0.15) applied to each mic's own STFT: 7.00/14 and
  2.00/7, and the reply-only peak rose 0.05 -> 0.29 on 11-20, over the 0.25
  bar. Both together 6.00/14 and 2.00/7. So enhancement after the AEC loses
  catches or buys them with residue; with the gain/high-pass/hop sweep and
  the AEC3 rematch, that is three front-end families with no clean gain on
  the shipped model. Not run on C95 or the soak for that reason.
- 2026-11-22, a residue floor as a barge gate, offline (minimum statistics,
  Martin 2001, simplified): fire only when the score rule holds AND the
  scorer's own post-AEC audio is G dB over the minimum of its smoothed
  300-3400 Hz frame power over the last 1.6 s of reply. Same 11-20 / 11-21
  donut rounds and the 41C8 38.5 min soak, via barge_replay.py. livekit
  small 0.15/0.3: false barges 21 -> 13 / 12 / 10 at G = 3 / 6 / 9 dB,
  catches 9.00/14 and 4.00/7 at 3 and 6 dB, 8.00/14 at 9 dB. At 0.20/0.40
  and 0.25/0.50 the soak already had 1 and 0 fires, so the gate only costs
  catches there. forge's one fire (a tap at 0.49) survives every gate. So
  the floor halves small's fires at the low bar but leaves 16-20/h, nowhere
  near forge's ~1.6/h: it does not unlock 0.15/0.3. Tracker item 3 closed,
  no.

- **2026-12-12, replies keep the pair rule whatever the thresholds (#1281).** With `owwThreshold` at or under `bargeInThreshold` the playback rules switched off, so one frame of the Echo's own reply could barge: danielhernik's office Dot 2 (both 0.25, powered speakers on the jack, 1.5–3.8 dB of AEC) cut a reply at 0.317 with nobody talking, then opened a phantom `no_speech` turn, which is audio leaving the Echo on no wake word. The fix asks two consecutive frames at `bargeInThreshold` during a reply (`replyAudible`), no one-frame rule. This RAISES the reply bar when `owwThreshold` < `bargeInThreshold` (0.20/0.25: a pair at 0.25), against the 2026-07 rule that the barge bar "never raises" (JOURNAL.md:475). Chosen anyway: it matches `em_barge.decide`, which already paired at the barge bar, so only the Echo changed; and fewer false wakes during a reply fits "smarter, not more sensitive" (Wil, 2026-11-28). The alternative, a pair at the lower of the two, would have loosened the controller too. Music alone keeps the never-raises rule. The jack-AEC cause is open on our side.

## The external audio jack

Three separate faults, all fixed 2026-08-09 (#80), and one non-fault worth
knowing so nobody builds it.

**Boot with a plug inserted used to strand the whole device.** Android's
mediaserver claims the speaker PCM when a headset is present, and ALSA parks a
blocking open behind it with no timeout:

```
/proc/<pid>/task/<tid>/wchan          -> snd_pcm_open   (parked indefinitely)
/proc/asound/card0/pcm23p/sub0/status -> PREPARED, owner_pid: 659
fuser /dev/snd/pcmC0D23p              -> 258 (/system/bin/mediaserver)
```

`main()` initialises the speaker **before** `SubscribeToButton`, mDNS and the
control client, so one held device cost everything — no buttons, no wake word,
no registration. That is the whole of the "no wake word and no working
buttons" report. `Init()` now runs `stop media` first (the same stock-service
takeover as `stop mixer` beside it and `stop smarthomewifid` in `main`) and
waits on the substream status before opening.

**`stop media` does NOT stick, and the fix does not depend on it doing so.**
Android restarts mediaserver — measured on hardware: `init.svc.media` reads
`running` again, with a live pid, while our server still owns `pcm23p` in
`RUNNING` state. What makes this work is winning the race ONCE and then
holding the device for the life of the process, and `Init()` re-runs
`stop media` on every start, so an OTA or a supervisor restart gets the same
treatment. Do not "improve" this into a permanent disable: mediaserver
returning is what keeps Amazon's audio HAL — and therefore the DSP and the
I2S clock — initialised, which SETUP.md's Audio Notes describe as load-bearing.

**Android still reacts to jack events.** With mediaserver back, an insert
makes its `AudioOut_2` thread reconfigure the amp, DAC mux and ramp
underneath us (`EXTAMP Enable=0`, `Audio_DacMux_Set()`, `set_ignore_ramp`).
Removal produced no such reaction — only our own `tinymix`. Worth knowing
before blaming our code for codec state changing without us. **The speaker is card 0 device
23**; the mic is 24. Checking `pcm0p` reads `closed` and proves nothing — that
is Android's own device, and mistaking it for ours cost a wrong conclusion.
On timeout it opens anyway, which is the pre-existing behaviour: the wait is
there to make the common case work and to leave a log line naming the holder.

**The log looks healthy while this happens**, which is most of why it went
undiagnosed: `[mic] clock` lines keep appearing every 60s from a goroutine
started before the block. The tell is what is *missing* — `PcmSpeaker
initialised` never appears.

**Unplugging left the speaker silent until the next reboot.** accdet mutes
`Ext_Speaker_Amp_Switch` on insert, which is correct — the Dot should not also
play to the room — and nothing ever turned it back on. `Init()` was the only
thing that set it, which is exactly why a reboot appeared to fix it.
`internal/bindings/jack` watches `h2w`, and `PcmSpeaker.SetJackRouting` now
applies BOTH positions rather than only re-enabling the amp on removal.

**Booting with a plug in was a third instance of the same gap, and it is
edge-triggering all the way down.** accdet acts on the insert *transition*;
`jack.Watch` used to seed its baseline from the first reading and dispatch
nothing; and `Init()` sets the speaker amp **On unconditionally**, because its
click-free startup order needs the amp brought up onto a DAC already clocking
silence and it has no idea whether a plug is present. A boot has no transition,
so nothing corrected it: measured 2026-09-03 with `h2w=1` and
`Ext_Speaker_Amp_Switch=On`, i.e. the Dot playing to the room with a cable
connected, and the jack simultaneously at minimum gain. That is why unplugging
and replugging was the folk remedy — it manufactures the edge the boot never
had. `Watch` now dispatches the state it starts in, which is why
`SetJackRouting` must stay idempotent.

**Routing is PHYSICAL and needs no code — but LEVEL is not, and that
distinction cost three weeks.** The jack's own switch contacts divert the
signal: a voice response was heard in headphones while the mixer still read
`Ext_Speaker_Amp_Switch=On`, `Ext_Headphone_Amp_Switch=Off` and
`Headphone_Speaker_Mux=Speaker`, so those controls do **not** describe where
audio goes and no mux/destination layer should be built.

That is still true. What it was read as — "the mixer has nothing to do with the
jack" — is not, and it is why nobody looked at the gain. **`HP Driver Gain
Volume` (ctl 62) is the jack's output stage**, and accdet drops it to **0, the
FLOOR of a 0..35 range** on insert. On a stock Dot the audio HAL then raises it
to 11; we had nothing that did, so the external output sat at minimum gain.
Measured 2026-09-03 by diffing all 239 mixer controls across an insert on both
a stock FireOS 5.5.5.4 Dot and ours: writing ctl 62 with music playing took the
jack from inaudible to audible, while the `ref` loopback tap stayed flat —
confirming it is a post-DAC analog stage and not something upstream.

**2026-11-19, correction: the jack does NOT physically cut the speaker.**
The 2026-09-03 boot measurement below (`h2w=1`, `Ext_Speaker_Amp_Switch=On`)
had the Dot playing to the room with a cable in, so `Ext_Speaker_Amp_Switch`
decides whether the speaker plays and accdet turns it off on insert; the
observation above is accdet and Android's `AudioOut_2` acting under the mixer
readings. What is shared is the DAC: speaker and jack carry the same signal,
the speaker the right channel only. So voice on the speaker with music on the
jack is possible only as voice on R and music on L, which puts voice on the
jack too; Wil judged that a workaround, and #409 and #1222 were closed as not
planned. Not measured as a split; radar and donut jacks unchecked.

**`Audio_DacMux_Setting` is the jack's second missing piece (#700, found by
@Kozikodi).** emOS left it Off and stock runs it On; with it Off the jack sat
20-30dB under stock's level on FireOS 5, and on FireOS 6 only one channel
played (@sascha-hemi, #669). It is written On with a plug in and Off on
removal, and it is in the 30s reconcile. Merged 2026-10-06 on those two
contributors' hardware runs; the internal speaker after an unplug has not
been checked on our own Echoes.

Stock changes five controls on insert, we now change three. `Right Channel Only`
and `Ignore Ramp Up` are deliberately **not** copied: our wire is mono and
`toStereo` duplicates L into R, so channel selection carries the same samples
either way (it becomes real the day the wire carries stereo), and the ramp
control's effect on this hardware has never been measured. Copying a stock
value whose effect is unknown is not the same as matching stock.

**Unresolved, and it is not only on removal (#117, #141).** A plug in the
jack degrades the whole audio subsystem for as long as it is present — mic
capture stalls on a ~102.3s metronome, and output dies and cycles between
three audible outcomes, recovering instantly on removal. Downstream the
controller sees `no mic frames for 10s`, breaches `ping_timeout` and tears
down the ESPHome satellite, BLE proxy and data plane, and **that teardown is
what users report** as music pausing and skipping (#141).

**Characterisation, exonerated surfaces and the live hypothesis are on issue
#117 and in JOURNAL.md (2026-08-12) — read them before touching this.** The
short version, so nobody repeats the work: all 6016 codec registers, all 218
MediaTek SoC audio registers and the full ALSA mixer are IDENTICAL between
audible and silent, so **do not go looking there again**; the fault is
load-independent (3-pole, 4-pole and headphones all fail); a stock Alexa Dot
plays the same speaker correctly, so it is ours, not the hardware; and the
live hypothesis is the audio HAL, which we displace by taking `pcm23p`.

Two traps for whoever picks this up:

- **`Ext_Speaker_Amp_Switch` was observed `Off` while the internal speaker
  was audibly playing**, and that observation has NOT been retested since
  the jack gain was fixed. It matters: if the control does not gate the
  internal driver, `SetJackRouting` cannot deliver "external only", and the
  remaining lever is unknown. The test is cheap and specific — cable in the
  jack with the powered speaker switched OFF, so the mic array can only be
  hearing the internal driver, then toggle ctl 5 with music playing and
  watch the `[aec] mic=` level.
  The older warning attached to this — that making the mute deterministic
  would turn "wrong speaker" into "no sound" — **no longer applies**. It was
  conditional on the external path being dead, and it was dead because
  nothing set ctl 62. Now that it is set, muting the internal driver on
  insert leaves a working output rather than silence. Note the residual
  risk this shifts onto volume: a user at a low `PCM Playback Volume` who
  plugs in now gets a quiet external output instead of a loud internal one,
  which reads as a fault. Stock avoids this by sitting at unity (127) and
  attenuating in software; we sit wherever the user left the control.

- The mic stall log line says "ALSA overrun", which is an interpretation.
  It measures the arrival gap in `readLoop`, and the GoTinyAlsa stream
  channel is 16 batches (2.56s) deep, so a stall of that goroutine looks
  the same. A **positive** clock skew does show audio is genuinely lost —
  and the sign is the whole reading. Every healthy device runs negative and
  grows more so forever: the ALSA sample clock is ~345ppm fast (measured on
  SPJ over 11.8h, 2026-09-02), which banks a whole 160ms batch every ~7.7
  minutes and reached -14.8s in one uptime with `stalls=0`. That growth is
  step-shaped, so steps do not distinguish drift from overruns either. The
  field is named `skew` and says `lost`/`capture fast` for this reason.
  **Superseded by #1238 (2026-11-20):** the surplus was stale periods read
  twice, not a fast clock. Healthy is 0ppm, and the label now says `repeated`.

**Stereo is not supported and the device end is not the blocker.** ALSA is
already opened with two channels and `PumpPeriod` duplicates L=R; the mono
downmix happens at the controller, in three ffmpeg calls (`-ac 1`). That was
right when a mono internal speaker was the only output. With a jack it throws
information away — see the stereo issue rather than reinventing the analysis.

**`tinymix` IS on these devices** (`/system/bin/tinymix`), and the codec
regmap is readable at `/sys/kernel/debug/regmap/2-0018/registers`
(`tlv320aic32x4`). Do not drive `tinyplay` while the server is running: it
contends for the same PCM and wedged a device hard enough to need a power
cycle.

**MIXER CONTROL IDS ARE NOT STABLE ACROSS KERNELS, and addressing a control by
number is therefore a bug waiting for a new board.** FireOS 6's kernel exposes
two more controls than FireOS 5's, early enough in the list that everything
after shifts by two. Measured 2026-09-16 on two Dots running emOS side by side:

| Package | Role |
|---------|------|
|  | FireOS 5 | FireOS 6 |
|---|---|---|
| controls in the mixer | 239 | 241 |
| `HPR Output Mixer R_DAC Switch` | 234 | 236 |
| `ADC_A Left Ip Select ADC_A DIF1_L switch` | 223 | 225 |

Until 2026-09-17 `codec.Routes` addressed all ten of its DAPM switches by
number, so on every FireOS 6 device all ten landed two places early: 234 set
`Left Input Mixer IN3_L P Switch` and the DAC was never connected to the output
mixer (silence), while the eight capture writes set the single-ended IN2 inputs
when the array is on the differential DIF1 ones. Reported as #546 by
@jthoward64 and reproduced here on 2026-09-16. The shift starts after id 160,
so mute (105–160), volume (61), the amp (5) and mic gain were right on both
kernels; only the routes were not.

**The failure is SILENT by construction and that is the general lesson.**
Writing `1` to the wrong control is a perfectly valid write — `tinymix` exits
0, the route loop's failure count stays 0, and its own "audio may be silent"
warning cannot fire. A device logs a clean boot and plays nothing. This is the
same shape as the mute LED being on a different GPIO than Amazon's HAL
believed, and as `event2` being the volume button on biscuit and a touchscreen
on checkers: **resolve by NAME, and let a name that is absent be loud.**

**Fixed: every mixer write goes through `internal/bindings/mixer`**, which
calls tinyalsa's `mixer_get_ctl_by_name` — the lookup is native, a control this
board lacks is an error, and there is no process spawn per write. The
firmware no longer runs `tinymix` at all (`guard_test.go` fails on
`exec.Command("tinymix"`), and `start_server.sh` names its controls too
(`controller/tests/test_mixer_names.py`). Four things to keep:

- **Call only functions both devices' `libtinyalsa.so` export.** The NDK
  sysroot header is tinyalsa 2.x and the devices are not; a symbol the device
  library lacks stops the binary loading, which is a crash-loop and an A/B
  rollback. Checked 2026-09-17 with `llvm-nm -D` against both libraries; do
  it again when adding a call.

- **The names are measured**, present and unique on both kernels and on stock
  FireOS 5 (32 controls). `device/tools/mixer_probe` reads any list of them
  through the same code path, for comparing against `tinymix -D 0 <name>`.

- **`tinymix` accepts names on both kernels' binaries**, quoted, which is what
  the script relies on.

- **Verified on the bench 2026-09-17 on both kernels**, with the installed
  server paused and the routes opened first: the new binary closed all ten,
  the DAC path registers (`003f`, `0089`, `008c/8d`) returned to their
  running values, and capture was live (VAD rms 0.0019–0.0023 against the
  dead-path 0.00035). On EFF (FireOS 5, the fleet's kernel) the full 239-control
  listing under the new binary matched the old one except a timestamp control.
  The four mic ADCs (`tlv320aic3101`, `0-0018`..`0-001b`) have no regmap, so
  capture is proven by signal, not by register.

## The BLE proxy, and what it costs the device running it

Passive HCI scan over `/dev/stpbt`, forwarded to the controller and
re-presented to Home Assistant as a second ESPHome device. The recon and the
scan cadence are in `controller/CLAUDE.md`; this is about what it does to the
Echo it runs on.

**It degrades the control plane of its own device, and that is measured, not
suspected** (#404). Crossover on two Dots on one desk, same room as the AP,
2026-09-01: the one running the proxy logged **3615 idle RTT excursions in
24h against its neighbour's 2**, worst 20049ms against 4792ms, and 5
keepalive timeouts against 0. Moving the proxy to the other device moved the
fault within minutes and reproduced the same *rate* — 2.64/min against
2.49/min — on different hardware. This section used to conclude "It is not
RF coexistence", on the grounds that stock FireOS drove a Bluetooth speaker
while streaming over WiFi. **That was wrong, and the next section is what
replaced it** — the traffic below was real, but most of the fault was the scan
itself.

### The LE scan costs the WiFi link, and the scan YIELDS for it (2026-09-23)

Measured AP-side, from UniFi's per-client counters, which nobody had looked at:
while a Dot scans, the AP resends **47-150% of the frames it sends that Dot**,
against **0.2-0.4%** for other Amazon devices and an LG TV on the SAME radio
at weaker signal (VVV at -43dBm: 66%; an Amazon device at -53dBm: 0.4%).
Crossover both ways and on both userspaces: VVV (FireOS) 126% → 0.1% with the
proxy off, 15LE (emOS) 168% → 0.2%, ping loss 8% → 0, RTT excursions gone. The
frames that exhaust the AP's retries are lost, and TCP backing off over them
is the multi-second "RTT", the choppy reply and the stuttering console.
Absolute rates depend on the traffic (146% under server traffic, ~37%
ping-only), so compare within one session only.

What the bench (`tools/ble_probe`, `-tags bench` for `internal/bluetooth/bench.go`)
established, so nobody repeats it:

- **The chip ignores the scan interval and window.** 320/30, 1280/120, 1280/30
  and 10240/3 caught the same adverts (~1000 in 4 min) and cost the same;
  adverts arrive on a fixed 80ms grid whatever is asked. The payload is
  spec-correct (Core Vol 4 Part E 7.8.10) and answers status 0.

- **Bluetooth powered, reset and NOT scanning costs nothing** (0.0%). Only
  the scan does.

- **Amazon's vendor init does not fix it.** `libbluetooth_mtk.so` sends six
  vendor commands, none of them coexistence; the likely one, sleep `0xFC7A`
  `03 40 1f 40 1f 00 04` (from `/data/nvram/APCFG/APRDEB/BT_Addr`, struct
  offset = file offset + 4), plus radio `0xFC79` and `0xFC93`, made no
  difference. The kernel sends the chip only `coex_wmt_ant_mode` (1, shared
  antenna); the rest of MediaTek's coex table is compiled out
  (`CFG_SUBSYS_COEX_NEED 0`).

- **Damage is proportional to time scanning and recovers at once.** Toggling
  the scan from our side: 50% on → 15%, 25% → 7-18%, 10% → 3%, against ~37%
  continuous in the same session. Adverts fall in the same proportion, so
  there is no ratio that keeps Bermuda and frees the link.

- **The antenna really is shared, so `coex_wmt_ant_mode=1` is right.** Two
  antennas on the board, both fed from one source (FCC ID 2AHSE-2045 photos).

- **WiFi power save does not help, and Amazon forces it off anyway.** The
  driver replaces any power-save request with CAM for `"biscuit"` by name
  (FireOS 6 GPL source, `wlan_oid.c:7216`). With that line removed in a kernel
  built from Amazon's source, fast and max power save left AP resends where CAM
  had them, and max multiplied control-link RTT excursions 4-6x (JOURNAL
  2026-09-25). Do not rebuild the kernel to try it again.

- **2.4GHz is worse, not better**: the shared-antenna cost is band-independent,
  and 2.4 adds overlap with advertising channels 37/38 and slower frames — and
  Amazon's driver caps 2.4GHz Block Ack at 2 frames on biscuit.

- Every Dot reports BD address `00:00:46:81:63:01`, the NVRAM default.

**So the scan runs whenever nothing needs the link and stops while something
does** — `Scanner.Yield`, driven by a 100ms poll in `cmd/server.go` over a
button turn streaming, a private-listening session open, a voice reply still
arriving (`PcmSpeaker.VoiceArriving`, which also ends 2s after the last period
so a lost EOS cannot hold it), and any shell session (console, OTA, asset
pushes). Polled rather than set and cleared at each edge, so no missed "done"
can leave the proxy quiet. Only the scan stops — `/dev/stpbt` stays open, so
resuming is one HCI command — and the silence watchdog is disarmed while
yielded, or it would re-initialise the chip mid-turn. `scanning` in the stats
still means "session up"; `yields`/`yieldedMs` count the pauses.

Why this shape: Bermuda (source, 2026-07) re-decides areas every 1.05s,
refuses adverts older than 10s for an area contest and calls a device away
after 30s, and even a continuous scan gave nearby devices a fresh advert in
only 35-77% of its cycles. A voice turn's few seconds fit that; music does
not (hours), so music gets BURSTS instead of a yield (`bluetooth.MusicDuty`). Scanning
straight through music was the earlier rule and it failed: on VVV with Music
Assistant, 23 RTT excursions over 250ms in 2.7 min (worst 2.1s) and 15+
audible dropouts, none with the proxy off.

**Bursts are sized from the buffer, never the clock (#1004, 2026-10-22).**
The first duty was 2s of scan every 7s, none below 2.5s buffered, and on
Sendspin it never ran: Music Assistant streams a LIVE source (Spotify,
radio, plugin sources) at exactly the player's declared `min_buffer_ms`,
which was 2000 — 1862ms measured against aiosendspin 9.1.1 — while library
tracks get up to 30s (`_PRODUCER_BUFFER_LIMIT_US`). How much a source buffers
is the source's choice, so: a burst starts once 5s have passed and the lead
covers the reserve plus 0.5s, and ends after 2s or the moment the lead falls
to the reserve. The reserve (start 1.5s, 1–3s) is LEARNED from the lowest
lead between a burst's start and the buffer's recovery: under 750ms raises
it by the shortfall, a clean burst lowers it 100ms. A link still short at the
3s cap backs the bursts off fourfold to 5 min, because each probe there can
cost a dropout: the music wins, and the lost presence is counted. A lead that
falls faster than real time is a flush or seek and teaches nothing. The HA
music plane runs ~5s ahead (a flow stream at 1.03x) and, paced from a clock
estimate, stays low after a real dropout; it now gets short bursts there
rather than none for the rest of the stream. While the
proxy is on, the Sendspin player declares `bluetooth.MusicHeadroom` (4s) and
gets 3812ms on a live source; the cost is that a group containing that Echo
starts and responds ~2s later. Stats carry `ble.music` (bursts, scanMs, cut,
nearMisses, lowMarginMs, reserveMs, starved, starvedMs), and the log says
`[ble] no scan for 8s of music` with the lead and what a burst needed — that
is the line to read when someone reports Bermuda going quiet during music.
The tests simulate a link that stalls for the whole burst plus a tail, and
assert both goals: never dry, and no gap past 8s (Bermuda's AREA_MAX_AD_AGE
is 10s). A controller-scoring device's always-on stream does not count as a turn. Remaining idle loss
(pings, keepalives) is for TCP tolerance to absorb, not the scanner.

**The mechanism was our own traffic on the liveness channel.**
`SendBleAdverts` wrote to the CONTROL WebSocket through `writeJSON`, which
takes `connMu` — the same mutex and the same TCP stream as the RTT echo, the
keepalive pong, wake events and stats. So bulk telemetry
head-of-line-blocked the channel a device's health is judged on, and RTT
excursions were partly measuring the advert traffic itself.

**Fixed by moving them to the data plane as `frameTypeBleAdverts` (`0x06`),
and the negotiation is the part not to unpick.** The device sends `0x06` only
when the controller announced `ble_adverts_data` in its `ack`; otherwise it
keeps using the control message. Unknown frame types are ignored in both
directions, so an unnegotiated `0x06` would drop every advertisement in
silence — a worse fault than the one being fixed, and one nothing would
report. The controller keeps handling the control-plane message forever, for
firmware that predates this.

**Two sender-side rules in `DataClient.SendBleAdverts`, both of which look
like caution and are not:**

- **A batch that cannot be sent is DROPPED, never failed back to the control
  plane.** Falling back puts bulk telemetry on the liveness channel exactly
  when the link is already struggling. The scanner's own
  `emitGlobalMaxSilence` is 30s and HA retires a scanner after 90s, against a
  data reconnect measured in seconds, so a normal blip costs nothing.

- **Nothing is sent while a BOUNDED TURN is streaming** — and it must be the
  turn, not `micActive`. The always-on wake stream is always on for any device
  scoring controller-side, so gating on "is the mic streaming" drops every
  batch forever and the proxy dies in silence; that bug was written and caught
  in review on 2026-09-02, one branch below the negotiation that exists to
  prevent exactly this. `advertsYieldToTurn` is split out so the decision is
  testable without a socket.
  The rule is narrow on purpose. One WebSocket is one TCP stream and a written
  frame cannot be preempted, so admission control is the only lever — but an
  advert batch is a few hundred bytes against ~32KB/s of mic, so it buys
  little. The control plane suffered because adverts took `connMu` against the
  keepalive pong AND because RTT is measured on that stream; neither is true
  here.

The plane is chosen **per batch** in `cmd/server.go`, not once at
registration: the control connection can drop and re-register against a
different controller without the scanner callback being rebuilt.

### A connected Echo never looked for a better access point (2027-01-01, #1485)

- **Nothing on emOS scanned while the link was up.** Our supplicant (v2.10,
  FireOS 6 layouts) is built without a `CONFIG_BGSCAN_*` module, Amazon's
  (v2.3, FireOS 5) has none either, and init reassociates only on lost
  carrier. A `bgscan=` line in the conf needs the module, so it does nothing.
- **11C8 (donut, emOS) sat on one access point for 239 h without a roam**, at
  -66 dBm by its own reading and -81 by the access point's. One `SCAN` moved
  it in 5 s to -48 dBm, link rate 27 to 351-433 Mbps, 1 ping of 125 lost
  (0.2 s apart), worst round trip 503 ms. Idle only: a scan during music is
  unmeasured.
- **The Echo hears the access point far better than it is heard**, 15 dB here,
  so a threshold on the Echo's own reading has to sit high: -60, not -75.
- **The weak access point was the donut's uplink loss**: 27-82 retransmits in
  every one of the 30 full hours before the move, 2 in total over the 12 after.
- **A raw reading needs smoothing** (bench, 2027-01-02). Three in a row at -65
  or weaker never came on that access point: -68, -64, -65, -64, -64. Its
  hourly averages were -65 or weaker in 35 of 154 hours and -60 or weaker in
  129. Smoothed, at -60, 11C8 pushed back onto the old access point scanned
  by itself 66 s later and was on the better one at the next reading.
- **Amazon's supplicant takes the same command**: `SCAN` on C95 answered OK,
  18 access points, link up throughout.
- The firmware asks for the scan (`wifi/roam.go`) and the supplicant decides
  whether to move, since it already has the margins. In the firmware because
  that covers both supplicants and knows when the Echo is busy.

### New WiFi over Bluetooth, for an Echo that lost its own (2026-12-25)

- **The Echo as a peripheral works on the MT6625/27** (15LE, emOS 32-bit, HA's
  iOS app, `ble_probe -improv`): found, a network received, "unable to
  connect" and success both shown by the app. Improv needs a plain ATT server
  and 31 bytes of advertisement; nothing of BlueZ.
- **Across the house it did not work**: 52 links in under two minutes, none
  carrying a packet (37 ended 0x3E, 15 0x08). Close to, it did. Not pursued:
  whoever sets an Echo up stands next to it (Wil). Unexplained: on one link
  the Echo read the phone at -59 dBm for a second and at about -97 from then
  on, how far away is not recorded.
- **An iPhone picks a 720 ms supervision timeout** and lost the link in the
  second its network arrived, coming back two minutes later to read the
  outcome. So the outcome outlives the link, and the Echo asks for 6 s once a
  link works, which iOS granted; that link held 2.5 minutes at -90 to -107.
- **The error goes out before the state** on a failed join: the iOS app sends
  its network again the moment it reads Authorized.
- **iOS keeps the first name it saw for an address**, so an Echo's name must
  not change with its state. HA lists one Echo twice: its server's scan by
  address, the phone's own by name.
- **The firmware's own setup on 15LE** (2026-12-25/26, build 20261225-1104,
  taken off WiFi by pointing its conf at a network that does not exist): hold,
  phone, press, and it was on the network 11 s after the press, registered
  with the controller in the same second, token intact, the phone's link
  still up. A wrong passphrase was reported after 45 s and the previous conf
  put back, marker and backup gone.
- **HA's iOS app then sits on "Connected" for ever**, and that is the app: its
  Improv SDK calls `didConnect` from `didDisconnectPeripheral`
  (improv-wifi/sdk-iOS `BluetoothManager.swift`, read 2026-12-25), so tapping
  through the error disconnects the phone and shows it as connected. The Echo
  logged the phone leaving 6 s after the error. The way out is to close the
  sheet and tap Add again, which needs another press on the Echo.
- **Encryption works with the app as it is** (15LE, 2026-12-26). Improv is
  cleartext, and no client has pairing code of its own, but refusing the write
  with Insufficient Authentication makes iOS pair and repeat it: a pairing
  prompt, then the network, over LE Secure Connections. The Bluetooth 4.0 chip
  takes a key worked out in Go. All seven links that day; nothing is left in the
  phone's Bluetooth list, and it asks again next time. Android, a browser and
  HA's own server (BlueZ, or an ESPHome proxy) are untested, and the firmware
  requires encryption.
- **A wrong passphrase ends the join at the second WRONG_KEY**, 27 s after the
  network was sent against 45 s before.
- **The right passphrase can fail once just after a wrong one**. Of six joins made straight after a wrong passphrase, two needed a
  second try and took 20 and 27 s, the rest 6-12 s; none needed a third. So
  one refusal must never be believed. Believing two costs nothing the 45 s
  wait would have saved: hostap holds off 20 s after the second. Seen from
  supplicant output buffered across restarts, so which try got which reason is
  not certain. A join Wil believed correct was refused twice on the
  first retry; a typo was not excluded.
- **Rescued from a cold start with no network** (15LE, 2026-12-26, emOS
  emos-v0.13-dev.1 installed as a trial over the network, build
  20261226-0152-dev): power pulled with the conf naming a network that does
  not exist. The firmware started 131 s into the boot, the button and the
  phone did the rest, on the network 14 s after the press and registered
  within 45 s of that. Before this, emOS never started the firmware without a
  network, and every earlier test had cut the WiFi of a running Echo, which
  hid it.
- **To a network with no controller and home again** (15LE and the radar 035T,
  2026-12-30): each joined a phone's hotspot, kept it, took a second hold and
  went home with its token intact, every link encrypted. The radar's first conf
  was Android's own file, 15LE's emOS's.
- **A browser works, encrypted** (15LE, 2026-12-30, Chrome on macOS, the
  improv-wifi.com BLE button): link encrypted, on the network 7 s after it was
  sent, registered 2 s later. Identify works from there too. Windows, Linux and
  Android are untested.
- **The old network's address outlives it on emOS** (same day): both reported
  home joined while still holding the hotspot's 172.20.10.x, so a network with
  no DHCP would have been called a success. Dropped on every switch now
  (`wifi/addr.go`).
- **So does the controller link** (same day): 035T, moved to the hotspot from
  the dashboard, passed the reconnect gate after 2 s on a connection that took
  45 s to die, and stayed. The rollback came only at the next start, 20 s after
  it. The released firmware's gate is the same `IsConnected`; now `NewLink`.
- **SSIDs are case-sensitive and people type them by hand**: two of six tries
  were a real network's name without its capitals, 45 s each and the same
  "unable to connect".

### Each Echo's own Bluetooth address (#1136, 2026-11-07)

Amazon writes each Echo's address into idme and its own stack loads it after
power-on. Nothing did under emOS or under our scanner, so every Dot 2
reported the NVRAM default `00:00:46:81:63:01` (seen fleet-wide 2026-09-22)
and the donut a different default. A passive scan does not care; a
connection, pairing or the A2DP speaker output does, since two Echoes with
one address cannot both be one device's peer. The write is `0xFC1A`, six
bytes little-endian, the command Linux's `btmtk` uses for set_bdaddr. It does
not survive an HCI Reset or a power cycle, so it follows the reset that opens
every session. On C95 and 41C8 the chip read back exactly the idme address
and HA kept taking adverts through the proxy.

### The emission gate (`emit.go`) — derived from what HA reads, not from taste

Nothing downstream wants every broadcast. `habluetooth` tolerates 195s
(connectable) to 900s between advertisements per device before treating one
as stale and retires a *scanner* only after 90s of total silence; it smooths
RSSI itself (EWMA α=0.3) and switches which proxy owns a device on 16dB with
a 6dB deadband. The binding constraint is **Bermuda re-deciding which area a
device is in every second**. So the requirement is about one advertisement
per device per second, and a beacon broadcasting every 100ms is 10x waste.

The gate forwards on: a payload a **known** address has not sent before; an
RSSI move ≥3dB, rate-limited to one per 250ms; or nothing sent for that
payload in 1s. A global 30s ceiling keeps the scanner alive to HA with 3x
margin. Output is therefore bounded by **devices in range, not by how fast
they broadcast** — measured at 20 devices: 10x reduction at 100ms intervals,
5x at 200ms, 2x at 500ms, forwarding 1200 in every case.

**A first sighting is NOT an arrival, and treating it as one is the trap.**
BLE privacy addresses rotate every ~15 minutes, so "never seen this address"
fires continuously in any room with phones in it. The first version of the
gate flushed immediately on that branch, which in a busy room emits **more**
small writes than the plain 250ms batching it replaced — on the goroutine
that reads HCI. Urgency now requires a *known* address whose payload changed
(a button press, a sensor reading), and an early flush **resets the flush
ticker** so it moves a write earlier rather than adding one. A genuine
arrival waits at most one tick, which nothing downstream can perceive.

**Two things that look like the fix and are not:**

- **Lowering the scan duty cycle.** The chip ignores it (above). 320/30 stays
  because it is `esp32_ble_tracker`'s default, not because it does anything.

- **`filter_duplicates=1` at the chip.** It suppresses identical
  advertisements — but RSSI is the field that varies and the field Bermuda
  consumes, so the chip filter discards the signal and keeps the noise.
  Filtering on the device can be RSSI-aware; the chip cannot.

### The HCI transport resets, unresolved as of 2026-09-01

**Two on C95 in ~40 minutes of gate runtime, against zero on EFF in 23.5h
with the proxy and no gate.** `read /dev/stpbt: socket operation on
non-socket` (ENOTSOCK), then ~30s of `network is unreachable` — the WiFi
interface itself, not a dropped socket. The counter has been on the Status
tab as `HCI errors / restarts` since 2026-07-12 and read zero for seven
weeks, so these are the first ever observed.

Four things to know before picking this up:

- **BLE is not the first thing to fail.** A **mic capture stall** precedes
  the BLE read error by ten seconds, in a different goroutine reading ALSA.
  Audio, then Bluetooth, then WiFi. Something stalls the whole process and
  the read error is what that looks like from the driver.

- **The WiFi was already failing BEFORE our reopen of `/dev/stpbt`.** The
  "reopening re-initialises the radio WiFi shares" text in `em_ble_proxy`'s
  warning is a hypothesis printed as a fact, and it produced a confident
  wrong call on the night — the timestamps rule it out. Fix that wording.

- **Coexistence costs the link while scanning** (see "The LE scan costs the
  WiFi link"), so "not RF coexistence" no longer holds as a general
  statement. Whether it explains these resets is untested.

- **Memory pressure from the gate's table is RULED OUT — do not re-derive
  it.** The theory was that a 250ms buffer became a 5-minute retained table
  and cost GC pauses. The table is ~300 entries at ~200 bytes (privacy
  addresses rotate every ~15min, so a 5-minute window holds one or two per
  device, not a stream), and C95's own `[mem]` lines show `heap_sys` flat at
  7.4MB and RSS flat at 26MB of 471MB. Decisively: **`pause_total` moved 2ms
  → 22ms across five minutes**, against mic stalls of 465ms, 1661ms and
  2481ms — three orders of magnitude short. EFF, with no gate, runs *more*
  GC than C95 (39/min against 17/min).

**What is left is restart proximity and something below us.** Both resets
came 3-7 minutes after a fresh process start on a device flashed four times
that evening, and every `/dev/stpbt` open triggers WMT BT function-on plus a
firmware patch download; EFF's clean record was earned running for days
between restarts. The gate remains correlated (2 events against 0) with **no
known mechanism**, which is where it honestly sits — resist the urge to
promote that to a cause without one.

## CPU topology, thermals and why `cpuPct` lies

The MT8163 is a **quad-core** Cortex-A53 (`/sys/devices/system/cpu/present` =
`0-3`) and MediaTek's hotplug strategy parks all but cpu0 when idle. So
`/proc/cpuinfo` showing one processor is a **power state, not a limit** — a
mistake worth not making twice, because it turns a comfortable measurement into
an apparent ceiling.

HPS (`/proc/hps/`) governs it: `up_threshold=80` / `up_times=2` bring another
core online after two samples above 80% utilisation, `down_threshold=70` /
`down_times=20` park it again (slowly), `rush_boost_threshold=98`,
`input_boost_cpu_num=2` boosts on button presses. cpu0 runs at 1.3GHz — its
maximum — under the `interactive` governor, so no frequency headroom is being
withheld. The `num_limit_*` files are ceilings (all 4 = nothing capping);
**`num_base_perf_serv` is the FLOOR**, and the firmware raises it to 2 at
startup (`applyCoreFloor`). That is deliberate: the mic pipeline has a hard
160ms deadline and now shares a core with wake word inference running in ~31ms
bursts, and a floor of 2 lets them run in parallel instead of relying on
hotplug reacting to a burst that has already begun. It is procfs, so it does
not survive a reboot — hence applying it in the binary, which re-applies every
start. Do NOT write `cpu1/online` directly: HPS re-parks it within
`down_times`, giving a setting that appears to work and silently stops.

**Board tuning under emOS (`pkg/board`, 2026-09-17).** Nothing in emOS applies
what FireOS's `thermal_manager` and init did, so the kernel's compiled-in
defaults ran instead — measured against a stock device: the FireOS 6 kernel
scales cores at 50/30% (FireOS 5: 80/70), CPU throttling starts at 65°C (stock
84°C) and the board sensor `tmp103` at 50.25°C (stock 56.5°C). `server
platform-init`, run once per boot by `start_server.sh` on emOS only, applies
stock's values. Three rules: the board is identified POSITIVELY by idme
`device_type_id` (the device tree says only `MT8163`, as every MT8163 product
does — and idme values are NUL-terminated); every zone and cooler the profile
names is resolved by type before ANY write, else nothing is written; and every
value is read back. An unknown board keeps the kernel defaults, which are the
stricter setting — the wrong profile on the wrong device is the failure to
avoid. The script greps the binary for `EM_PLATFORM_INIT_V1` first, because a
binary without the mode ignores the argument and starts a second server.
Stock's `.tp/thermal.conf` is MediaTek's obfuscated format (char minus
position mod 10); Amazon's `thermal.policy.conf` is plaintext. The
`thermal_budget` cooler's `levels` are written 0-based and read back 1-based.

**`cpuPct` is a share of ONLINE capacity**, derived from the aggregate
`/proc/stat` line. The same absolute work therefore reads as *half* the
percentage once a second core comes up — measured on Lounge, 51% on one core
became 25.5% on two with the workload unchanged. Always read it next to
`coresOnline`; a `cpu_avg` series without the core count can show a "drop" that
is purely a change of divisor. That is why both are reported and persisted.

Thermals: 11 zones. `mtktscpu` is the CPU/SoC (reported as `cpuTempC`),
`mtktspmic` the PMIC and `tmp103` a discrete board sensor; `maxTempC` is the
hottest of all of them, because trouble does not always appear on the zone you
thought to watch. Idle sits at 31–34°C, nowhere near throttling.
**`thermalCoreLimit` (`num_limit_thermal`) is the sharpest throttling signal
this SoC offers** — below `coresTotal` means the governor is already capping
capacity, which bites well before any temperature reading looks alarming.

- **2026-11-03, the Dot 3's `cpuPct` (18-20%) is not an outlier.** With the
  on-device wake word running on both, it is about 36% of a core (2 cores
  online) against the radar's 45% (15% of 3); inference 33 ms vs 19 ms. A
  muted Echo scores nothing, so compare unmuted. Its load average (~3.6 at
  86% idle) is Amazon kernel threads asleep in D state (`GCPU`, `fuse_log`,
  `entropy_thread`), counted in load, using no CPU.

## Volume / mute persistence

**Volume is applied in software, and the DAC stays at unity (2026-09-24).**
`PcmSpeaker.SetVolume` scales each period after the output chain, ramped
across one period so a change never lands as a step; the DAC's
`PCM Playback Volume` sits at 127 while audio is live and is only used to
mute around amp and stream changes. That is stock FireOS's arrangement
(AudioFlinger attenuates, the DAC is never written). It was done so the wake
sound (#120), mixed in AFTER the volume, plays at its own level whatever the
volume — with the volume in the DAC nothing we write can escape it. The level
keeps the control's law (0.5dB per step, unity at 127), so the controller, HA
and stored `startupVolume` values are unchanged; level 0 is now true silence
rather than −63.5dB. The speaker is silent until told a volume, and the
volume controller applies its level the moment it is wired (`SetVolumeApply`),
starting from 100, which is where Init used to leave the DAC.

**The scale stops at the codec's unity gain, and that ceiling is load-bearing.**
tinymix ctl 61 is the tlv320aic32x4 DAC *digital* volume: 176 steps of 0.5dB
spanning −63.5…+24dB, with 0dB at index **127**. The firmware shipped
`volumeMax = 175` — the control's own maximum — so the top 27% of the range
applied up to +24dB of digital gain to already near-full-scale PCM and
saturated inside the DAC. Measured on hardware 2026-08-13 (1kHz at −6dBFS,
recorded through the mic array): THD 1.5% at index 127, 2.3% at 136, **65% at
153, 89% at 170**, with the output level *flat* from 153 upward because it had
stopped being able to get louder, and h3 at −1.1dB relative to the fundamental
(very nearly a square wave). The control that isolates it: index 170 with the
source scaled down to land at the same acoustic level reads 1.1% — clean — so
the gain stage is fine and it is purely source × gain exceeding full scale.
Stock FireOS never writes this control **at all** (absent from
`/system/etc/audio_device.xml` and from every `/system` binary), leaving the
DAC at its 0dB reset default and taking user volume from AudioFlinger's
software attenuation, which only ever attenuates — that is why native Alexa
has no such distortion.

Two things not to undo: `DEVICE_VOLUME_MAX`/`volumeMax` stay at 127 (both
pinned by test), and the conversion lives in **one** place — `em_volume.py`,
because `level / 175` was copy-pasted into `em_controller`, `em_esphome` and
`em_api` with no test on any of them, which is how the wrong ceiling survived.
The lost headroom **cannot** be bought back from `Ext_Amp_Gain` (ctl 13): that
control is inert on this board — sweeping its full 6/12/18/24dB range moves
the output 0.0dB while still reading its new value back, the same shape as the
mute LED being on a different GPIO than Amazon's own HAL believed.
`HP Driver Gain Volume` (ctl 62) *is* live (+18dB commanded → +18.1dB actual,
THD 2.25%) if more output is ever wanted, but that is a taste call to make by
ear, and the speaker's behaviour above stock level is unmeasured.

The **physical buttons** traverse `volumeButtonFloor`(47, −40dB)…127 in 4dB
steps rather than the whole control: the scale is dB-linear, so the bottom
third is indistinguishable from silence and stepping across it spends presses
to go nowhere. Silencing the device is the mute button's job. Explicit `Set()`
calls are deliberately **not** floored — HA's volume 0.0 must still mean
silent — and a press from below the floor lands *on* it, so one press always
reaches audible.

`volumeButtonSound` is the optional physical-button preview (#637). It plays
only when the button actually changes the level and both voice and music have
been quiet for 100ms; HA/controller volume sets never play it. The cue mixer
sits after software volume for the wake sound's sake, so `VolumeCue` receives
`speaker.VolumeGain(newLevel)` and bakes that gain into its samples exactly
once. The cue is a single 350Hz electronic beep: a 36ms level body followed by
a 125ms exponential release, with only 3% second harmonic so the fundamental
remains dominant on the Echo's raw speaker path. Its rendered peak is
normalised to -3dBFS at maximum volume; the extra headroom keeps the sustained
low tone clean at the top of the range. It still bypasses EQ and the output
chain so its timbre never changes, while `VolumeGain` makes its level follow
playback's 0.5dB-per-index law. An extra Volume Up press at the ceiling replays
the max-level cue even though the level cannot change; Volume Down at the floor
remains silent. Repeated button presses replace the in-flight cue instead of
queueing.
The dashboard gates the setting on `volume_cue`, separate from `wake_cue`, so
firmware that can play wake sounds but predates the volume behaviour is not
offered a switch it will ignore.

Volume is **state, not a setting** — it rides the config channel but has no dashboard control (the slider was removed 2026-07-25: `SeedVolume` ignores later pushes, so moving it did nothing until the device restarted and any real volume change overwrote it). It is listed in `em_config_sections.STATE_KEYS`, exempt from section scoping, and shown read-only on the Status tab.

Volume persists through reboots **controller-side**: every device `volume_state` report is stored into the device's `startupVolume` config, and the device restores it via `Server.SeedVolume` on the **first config push per run only** (later pushes must not stomp live changes). Until seeded (or a local volume change makes the device authoritative), the device suppresses its connect-time `volume_state` report — reporting the boot-default level is what used to clobber the stored value on reboot. Mute is the opposite: **device-sovereign**, persisted locally in `/data/local/etc/echomuse/state.json` (survives OTA slot flips; written on toggle, restored at boot pre-connect — ADC mute immediately, red ring/button LED after LED init). **The write is synced, not only atomic (#849, 2026-10-11):** temp file, `Sync`, rename, then a sync of the directory. Write-then-rename alone survives a torn write but not a power cut: ext4 can commit the rename ahead of the data. In the 2.26.0 UAT a mute followed by pulling the power within seconds left VVV with a zero-length `state.json` ("unreadable, ignoring", boots unmuted) and 15LE with the previous `{"muted":false}`, twice each, while C95 kept its mute on timing; the same step had passed in the 2.25.0 UAT for the same reason. An unreadable file still boots unmuted. `sendspin/store.go`, `aec/persist.go` and `config/report.go` use the unsynced pattern and were left: losing them costs a re-pair, a re-learn or a snapshot.

- **2026-12-02, Dot 3 mute follows the privacy latch, on 41C8.** Before the fix
  (v2.20.0-ea.3), presses about 0.17 s apart left the ring and the button LED
  opposite until a reboot: the gpio-privacy driver merges flips into one
  `KEY_MUTE`, and we toggled per event. On the fix build (20261130-0751-dev):
  6 slow presses, 5 double-taps, and runs of 3 and 4 quick presses all kept
  `state` and `state.json` in agreement, the saved mute following within
  ~0.25 s. A mute press raised the gpio-privacy interrupt count by 3 to 5, an
  unmute by 1. **Presses faster than about 0.2 s are partly dropped by the
  hardware**: three quick presses flipped the latch only twice (muted for
  0.2 s), so neither LED showed anything; a deliberate press mutes. Wake word
  ignored while muted, answered unmuted. Restart, reboot and power-cut checks
  not yet done.
- **2026-12-05, the Dot 3's privacy latch survives a warm reboot, on 41C8**
  (same fix build, over the USB console). Muted, then: firmware restart (kill
  `server`) came back muted ("restoring persisted muted state"), `mic_start`
  rejected; a clean reboot came back with `state` still 1, muted restored
  before registering, `mic_start` rejected, and the button LED red throughout.
  Unmute cleared ring and button together and the wake word answered. A cold
  boot (moved to the dock, so USB power cut) from UNMUTED came up 0 and
  unmuted; a power cut while muted is untested. **`reboot` does nothing on
  emOS** (Amazon's binary needs Android's property service): a clean reboot
  from the console is `kill -TERM 1`, which runs init's `do_shutdown`.

## LED priority system

Turn-state ring colours (listening ring, thinking spinner) come from **LED scenes** (`em_scenes.py`), configurable per device (`ledScene` + custom colours). Firmware with the `led_anim` capability (v2.9+) **animates locally**: the controller sends one `led_anim` message per state change ({pattern: solid|spin|rotate|pulse|meter|off, colors, periodMs, ttlSec}) and the device renders frames on its own ticker (`internal/server/animator.go`) — controller/WiFi jitter can't judder the ring. `meter` throbs with the live speaker RMS (tapped at the ALSA write, so it tracks audible audio, not the ~5.5s-ahead send) — measured on the **voice plane only, before the music mix**, unlike the AEC far-end tap which deliberately sees the mixed output; a meter fed the mix throbs to the music bed before the response has started; its response curve is config-tunable (`meter*` keys → `AnimSpec` pointer fields → `resolveMeter`, which clamps independently of the dashboard ranges) because it is a taste parameter that needs iterating in a real room, not a firmware OTA per pass. `ttlSec` is bounded per phase — 30s listening, 135s spinner (**coupled to `_fetch_tts_audio`'s 60s timeout ×2 attempts, since the spinner spans HA think time AND the fetch — move one and move the other**), and computed per response for `meter` via `em_scenes.meter_ttl` so a long TTS cannot self-clear mid-answer. Loss-resilience: newer spec or raw `leds` frame atomically replaces the animation (generation counter), and `ttlSec` is a dead-man that self-clears the ring if the controller dies mid-turn. Legacy firmware falls back to controller-streamed frames. Controller `leds` messages carry an explicit `listening: true` flag on listening-ring frames — the device's direction overlay keys off it (pre-scene firmware inferred "listening" from an all-green ring, which breaks for any other scene; the heuristic remains as fallback for old controllers). The direction overlay brightens the base ring colour instead of painting green. Mute ring (red) and volume arc (cyan) are device-local and scene-independent by design.

Turn *outcomes* are distinguished by rhythm, not colour (red/orange/cyan are taken by mute/link/volume): `no_speech` gets one slow throb, `no_tts`/`tts_error`/`timeout` fast blinks, everything else ends silently. Both ride the existing `pulse` pattern with a 1s TTL so they retire on the device's own ticker — no follow-up message to lose. Driven by `device.last_turn_outcome` (set in `em_esphome._persist_turn` **and in `_record_dropped_turn`**, consumed once by `_leds_turn_end`).

**`no_ha` is the one cue that uses colour, deliberately.** A turn with no ESPHome server or no HA connection behind it does not report an outcome of the turn — it reports that there is nothing above the device to answer — and orange already carries exactly that on this hardware, since it is what `pulseOrange` shows while the device cannot find a *controller*. HA missing is the same condition one hop further up, and no rhythm in the scene colour can say "the fault is upstream". It runs as two throbs (500ms period against the 1s TTL floor; `runPulse` starts and ends dim, so the count is the readable part) after a 600ms hold of the listening ring — the wake word WAS heard, and the ack has to land before the fault or the two read as one signal. The hold costs the wake listener the same delay before it restarts.

**Start a device-local pulse ONCE per state, never once per attempt.** `OnDisconnected` fires at the top of every reconnect-loop iteration and again after each failed connect, and the handler used to cancel the running goroutine and start a new one at phase zero — mid-brightness, rising. So the ring ran ~two cycles and hard-cut back to the middle, at an interval that is not a multiple of the pulse period, which is why the jump landed somewhere different each time ("like a poorly repeating gif", reported 2026-08-29). `pulseKind` at the call site makes the restart idempotent; all three state callbacks run on the single `Run` goroutine, so it needs no lock. Phase is derived from elapsed time (`pulsePhase`), not a step counter, for `runPulse`'s reason: a step counter advances one step per tick however late the tick was, so the cycle stretches under load instead of skipping ahead within it.

Playback ring clearing waits for the device's `playback_stats` (`device.playback_done`), NOT a wall-clock estimate. The old estimate subtracted socket-write time — which completes near-instantly however slow the wire is — so it cleared the ring up to 6.1s early on exactly the links that needed longest. `playback_stats` is emitted once the audio channel drains after EOS, i.e. the real end of audio; the timeout is only a backstop for the report never arriving.

`server.go` maintains a `ledMode` (direction arc vs. system). System-level LEDs (controller commands, mute ring, pulse animations) always win over the beamformer direction arc. Two paint suppressions in `SetLEDs`/`SetDirectionLEDs` (state is still recorded in `baseLEDs` so the ring can be restored):

- **The ring belongs to the LINK STATE, and mute yields to it.** `linkDown`
  (disconnected OR pending approval) is set by the connection callbacks, and
  `suppressPaint` — pure, truth-tabled — lets the device's own orange/white
  pulse paint through the mute suppression. A muted device that lost its
  controller used to sit showing red, which is not merely less useful than the
  pulse, it is FALSE: red says "muted and working". `OnConnected` has always
  called `RestoreMuteRing` with the comment "orange pulse overwrote the red
  ring — restore it", and the pulse never overwrote it, because the
  suppression below could not tell a controller frame from the device's own.
  The same bug hid the white pending pulse.
  **The action and volume buttons go inert while `linkDown`**, gated at the
  consumers in `cmd` rather than in the evdev binding, which is the portable
  hardware layer and knows nothing about sessions. **The MUTE button stays
  live**: the ADC mute is hardware and its button LED is a GPIO, so it is the
  one control that works with no controller at all — and making it inert would
  hand back a live mic on reconnect, since mute is persisted in `state.json`.
  **One action-button gesture is handled BEFORE that gate: a 5 s hold asks
  to pair** (`client.PairHold` → `StartPairing`, `internal/client/pairing.go`),
  since the device that cannot connect is the one that needs it. The press is
  forwarded as usual (the controller ignores presses); the release ending the
  hold is swallowed so it does not also reach HA as a long press. The window
  is two minutes and closes early when the credential files change — the
  approval installs new ones and bounces the link, and a redial still
  carrying `pairing` would raise a second request for a device already paired.
  **Three link rings, and they must stay three.** Orange pulse: no controller
  answered. Orange with odd and even LEDs alternating: a controller answered
  and refused this device (`errRefused`: a certificate our CA did not sign, or
  the controller's `refused` message), which the owner fixes by holding the
  button. White pulse: pending approval. The first two looked identical until
  2026-09-26, so a device that needed pairing looked like one waiting for its
  network. Run keeps whichever held state it is in across redials (`held`).

- **On a FireOS 6 kernel the mute button LED is Amazon's, not ours.** Its
  `amz_privacy` driver (`amz_priv.c`) owns gpio444, toggles its own state on
  every mute release, can be put INTO privacy from software
  (`privacy_trigger`) but never out, and always boots unmuted. So after a
  reboot while muted the two ran opposite for good, including a lit button
  over a live mic (15LE, 2026-09-26). `internal/bindings/led/privacy.go`
  finds it by name; `server/privacy.go` reconciles after every press and at
  boot, and every disagreement resolves to muted. FireOS 5's kernel has no
  such driver and we drive gpio444 ourselves. Never read its
  `power_button_state`: it blocked the console.

- **Mute ring** (solid red) is device-sovereign — enforced since v2.7.8: controller LED writes are recorded but not painted while muted. Needed because muting now terminates an active turn (controller cancels + `speaker_flush` on `mute_state`), so the cancelled turn's LED cleanup arrives after the red ring is up.

- **Volume arc** owns the ring for its 2s display window against *animations* — they repaint ~every 100ms and would otherwise stomp the arc within one frame. It does **not** outrank a deliberate action-button press: a dot release calls `CancelVolumeDisplay()`, which drops the hold so the listening frame paints (it deliberately does not repaint — the controller's frame lands within an RTT, and clearing to black would put a dark gap between the two). The arc is protection from repaint churn, not from the user. On expiry the ring repaints the latest `baseLEDs` frame (`onDisplayExpire` → `paintBaseLEDs`), handing back mid-animation. The arc shows only for physical volume button presses (v2.9.5): remote sets and the boot-time volume seed apply silently (`volumeController.Set` showRing flag). The mute-button LED is sysfs gpio444, active-high — not the gpio445 in Amazon's `libled_hal.so`, whose constant is off by one and whose pad is muxed away (stock drives the pin via the `/dev/mtgpio` ioctl; see `mute_button.go`).

## Where the serial comes from

The whole fleet is keyed on it, so a missing one is not cosmetic: every device
that cannot resolve a serial registers as `unknown-device` and they collide
with each other. Three sources, in `GetSerialNo`, and emOS's `init.c` mirrors
the same order for the same reasons:

1. **`/proc/idme/serial`** — Amazon's ID Manager, exported by their kernel
   driver and world-readable. The hardware value, needing no property service
   and no bootloader argument, and it answers identically under FireOS, emOS
   and TWRP. Verified 2026-09-15 on a v1 (matching `getprop` exactly) and a v2
   in recovery.

2. **`getprop ro.serialno`** — needs Android's property service, so FireOS only.

3. **`androidboot.serialno` on the kernel cmdline** — needs Android's init NOT
   to have run, since it consumes every `androidboot.*` argument and strips it.

**idme leads because the cmdline is not reliably there to be read.** On FireOS 6
the kernel is 32-bit, so `COMMAND_LINE_SIZE` is 1024; LK wraps the image cmdline
with 421 bytes of prefix and 344 of suffix, and emOS's own cmdline is 385 bytes
against stock's 70. Total 1150, and `androidboot.serialno` — near the end of
LK's suffix — starts at byte 1040 and is cut off before the kernel sees it.
FireOS 5 boots aarch64 where the limit is 2048 and the same string fits, which
is why this presented as specific to amonet 2.x. Measured on the spare,
2026-09-15.

**The cmdline is the only source that can be WRONG rather than absent**, and it
cannot be guarded against: a value cut mid-truncation is short but well formed,
and procfs appends a newline either way, so it is byte-identical to a serial
legitimately last on the line. Using it at all is therefore logged.

A value that is not printable ASCII is **rejected**, not passed on. This is an
identifier the controller stores, logs and keys rows on, so a plausible-looking
wrong one is worse than none — `unknown-device` at least says it does not know.
`emos/init/serialcheck.c` covers both parsers off-target.

**`/proc/idme` carries more than the serial**: `board_id`, `product_name`,
`productid`, `device_type_id`, and per-unit `alscal` and `miccal.0`–`miccal.6`.
The board fields are the identity candidate for #541 — `/proc/device-tree/model`
reads `MT8163` on every board using that SoC and cannot discriminate between
them, while `device_type_id` (`A3S5BH2HU6VAYF` on a Dot 2) can. The calibration
values have never been read by anything here.

## The emOS console password

`consolePassword` arrives on the config push and the firmware does exactly one
thing with it: writes `/data/local/etc/echomuse/console.pw`
(`config.WriteConsolePassword`). It never checks it. **emOS's init reads that
file and puts the prompt in front of the shell**, because the console has to
work when the firmware is not running — which is precisely when someone needs
it.

Three things not to undo:

- **The field is a POINTER.** An empty record is the legitimate "no password"
  setting, so with a plain string plus `omitempty` a removal would be
  indistinguishable from a field nobody sent, and clearing the password could
  never reach a device. Same reason `DuckDb` is a pointer.

- **Written only when the content changes.** The config push repeats every
  setting on every reconnect, and this device runs for years on eMMC that
  cannot be replaced, so an unconditional write spends a flash write per
  reconnect to store bytes already there.

- **Written from the config handler in `control.go`, not through
  `OnConfigApplied`.** There is no in-process consumer for a callback to serve,
  and a callback nobody registers is a feature that silently does nothing.

Written to a temp file and renamed, so init can never read a half-written
record: a truncated one parses as unusable, which is read as NO password, and
would leave the console open exactly while it looked configured.

The record is `<iterations>:<salt hex>:<hash hex>`, already hashed by the
controller — no plaintext passes through the firmware. The rest of the design,
including why hashing is worth it when deleting the file defeats it, is in
`controller/CLAUDE.md`.
