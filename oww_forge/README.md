# oww_forge — custom wake-word trainer

Trains custom [openWakeWord](https://github.com/dscripka/openWakeWord) models
("hey biscuit", "computer", …) for EchoMuse, entirely from synthetic speech —
no recording sessions needed. Deliberately **separate from the controller**:
training is a heavy, occasional batch job with ~25GB of assets and a fat
PyTorch image, none of which belongs in the always-on controller container.

## How it works

The pipeline is openWakeWord's official automatic-training flow, containerised
and orchestrated by `forge.py`:

1. **Generate** — [piper-sample-generator](https://github.com/rhasspy/piper-sample-generator)
   (LibriTTS-R VITS, ~900 speakers) synthesizes tens of thousands of positive
   clips of the wake phrase, plus *adversarial negatives*: phrases chosen for
   phoneme overlap ("hey biscuit" → "hey bisque", "hay brisket") that teach
   the model precise boundaries. Optionally layered with Google Cloud TTS
   samples for extra voice diversity (see below).
2. **Augment** — clips are convolved with room impulse responses (MIT RIR
   dataset) and mixed with background noise/music (AudioSet + Free Music
   Archive), then converted to openWakeWord input features (melspectrogram →
   frozen Google speech embedding).
3. **Train** — a small classifier head (the same `dnn/32` architecture as the
   stock models) trains against the positives plus ~2,000 hours of
   precomputed negative features (ACAV100M), with false-positive validation
   against an 11-hour held-out set. Output: a single `.onnx` file, typically
   under 1MB — the file the Echo and the controller both load.

Versions are pinned in the Dockerfile: openWakeWord @ `368c0371` (with a
one-line patch for its `--convert_to_tflite` argparse bug — string default
`"False"` is truthy, which would end every run importing TensorFlow),
piper-sample-generator @ `v2.0.0` (the last release with the flat layout
openWakeWord's `train.py` imports from — don't bump casually; its
`torch.load` is patched for torch ≥ 2.6's `weights_only` default flip).
`train.py` is also patched so that no adversarial negative contains one of
your target phrases: unpatched, training "hey echomuse" beside "echomuse"
makes "echomuse" a negative as well, and the bare name stops firing.

## Quickstart — web UI

```bash
cd oww_forge
docker compose up -d --build forge-ui
# → http://<host>:8769
```

The UI covers the whole flow, laid out like the dashboard's provisioning
wizard: your wake words and setup in a rail on the left, and each wake word
walked through **Train → Try it → Improve → Use it** — asset download, creation
with a spoken preview of each spelling, build with per-stage progress and time
left, a microphone or file test scored against the wake threshold, the three
accuracy levers, and the `.onnx` download with the steps to add it to
EchoMuse. The job log is a flyout (**Show log**). One job runs at a time
(training saturates the machine anyway); state is derived from disk on every
poll, so it survives container restarts. While a build runs, the Train step shows
how far the current stage is: clips generated, feature files finished, or
training steps parsed from the log across all three of `train.py`'s
sequences. Light and dark follow the dashboard, sharing
its `em-theme` setting. No auth — LAN tool.

A run can be **stopped** from the Train step or the log, its settings changed
under *Training settings*, and started again. Stopping keeps everything already
produced: clip generation is resumable and both later steps check what
exists, so the loop is stop, adjust, train again rather than start over. The
stop kills the whole process group, because `forge.py` is only the parent —
openWakeWord's `train.py` underneath it is what holds the GPU, and killing
the parent alone leaves that running behind a UI that says it stopped.

Note the credentials endpoint writes a Google service-account key, and there
is no auth in front of it. That is the same trust model as everything else
here (the UI can already delete training data and run arbitrary jobs), but
it is a secret at rest now, so keep the port on the LAN.

## Quickstart — published image

```bash
cd oww_forge
docker compose -f docker-compose.deploy.yml up -d forge-ui   # http://<host>:8769
```

Four images, and picking the wrong one costs a night:

| tag | torch | platforms | for | service |
|-----|-------|-----------|-----|---------|
| `:latest` | CUDA 12.8 | linux/amd64 | an NVIDIA GPU | `forge-ui` |
| `:latest-rocm` | ROCm 6.3 | linux/amd64 | an AMD GPU | `forge-ui-amd` |
| `:latest-xpu` | XPU | linux/amd64 | an Intel Arc / Core Ultra GPU | `forge-ui-intel` |
| `:latest-cpu` | CPU | linux/amd64, linux/arm64 | everything else, including Apple Silicon | `forge-ui-cpu` |

**The AMD and Intel images are built in CI but have not yet trained a model
on AMD or Intel hardware.** The forge's log names the GPU it found at the
start of a build; if yours says CPU with one of these cards, please open an
issue with the card and that line.

On Apple Silicon use `-cpu` and the `forge-ui-cpu` / `forge-cpu` services. The
arm64 image runs natively instead of under emulation, which is the difference
between the overnight CPU run described below and one nobody would sit
through. It is **still CPU training**: Docker on macOS runs containers in a
Linux VM with no Metal passthrough, so there is no GPU in there to reach. Using
the M-series GPU means running the trainer outside Docker against torch's MPS
backend, which is not what this ships.

Prefer the published image unless you are changing the trainer itself. Every
pin in the Dockerfile is load-bearing, and a local build re-resolves the
floating layers underneath them on every run; the published image is the only
artifact that preserves what was actually verified.

## Quickstart — local build

```bash
cd oww_forge
docker compose build forge-ui   # same image serves both

# 1. one-time asset download (~25GB — see table below; ./data can be a
#    volume on any disk with room)
docker compose run --rm forge assets

# 2. create a wake word
docker compose run --rm forge new "hey biscuit"

# 3. (optional) mix in Google TTS positives — needs credentials, see below
docker compose run --rm forge google-tts hey_biscuit

# 4. train (GPU: ~1-2h; CPU: overnight)
docker compose run --rm forge build hey_biscuit

# 5. sanity-check against a recording
docker compose run --rm forge test hey_biscuit --wav /data/my_recording.wav
```

Result: `./data/models/hey_biscuit.onnx`.

Every stage is resumable: `assets` skips completed parts, clip generation
tops up to the target count, and `build --from-step augment|train` restarts
mid-pipeline.

`build` (and Retrain in the UI) recomputes the augmented features when the
clips or the augmentation settings have changed since they were built, and
reuses them when they have not. `build --overwrite` recomputes them anyway.

## GPU / CPU

The default image builds **CUDA 12.8 torch 2.7.1**, which supports Blackwell
cards (RTX 50xx, sm_120) as well as older generations — note that
notebook-era torch 2.1/cu121 cannot drive an RTX 5060 Ti at all. Fallback is
automatic: if no CUDA device is visible at runtime, torch runs on CPU and
`forge.py build` logs which device it's using (the UI shows it at the foot
of the rail).

- **AMD** (`GPU=rocm`): ROCm torch answers as CUDA, so openWakeWord and
  Piper run unchanged. The host needs the `amdgpu` kernel driver; the image
  carries the ROCm runtime. A card ROCm does not list may run with
  `HSA_OVERRIDE_GFX_VERSION` set to the nearest one it does.
- **Intel** (`GPU=xpu`): the image carries Intel's user-space GPU driver, and
  `patch_xpu.py` points upstream's CUDA-only device code at the XPU. Feature
  extraction stays on the CPU, as it does on NVIDIA (ONNX Runtime here is the
  CPU build). The host needs the `i915` or `xe` kernel driver.
- Host **with** the nvidia container runtime: use `forge` / `forge-ui` as-is.
- Host **without** it, web UI: `docker compose up -d forge-ui-cpu` (the same
  service minus the GPU reservation; naming it starts its `cpu` profile). CLI:
  `docker compose run --rm forge-cpu …`. Both work from the ~10GB CUDA image;
  build with `GPU=0 docker compose build forge-ui-cpu` for a ~3GB CPU-only
  image instead. With the published image, the same services are in
  `docker-compose.deploy.yml` on the `:latest-cpu` tag.

### Asset sizes

| Asset | Size | Purpose |
|---|---|---|
| ACAV100M negative features | ~17GB | 2,000h of precomputed non-wake-word features |
| validation features | ~0.5GB | false-positive validation (11h speech/noise/music) |
| AudioSet (2,000 clips, streamed) | ~2GB | background noise for augmentation |
| FMA small (1,000 clips) | ~1GB | background music for augmentation |
| MIT RIRs | ~50MB | room reverb simulation |
| piper LibriTTS-R checkpoint | ~430MB | positive sample synthesis |

### Tuning knobs

`forge.py new` writes `data/wakewords/<name>/config.yml` — edit before
`build`. The interesting fields:

- `n_samples` — 30,000 default; 50,000–100,000 measurably helps difficult phrases.
- `custom_negative_phrases` — add real-world confusions you observe
  ("hey brisket") and retrain; the cheapest fix for false activations.
- `target_false_positives_per_hour` / `max_negative_weight` — the
  false-accept vs. false-reject trade; defaults match upstream guidance.
- Choose a **3-4 syllable phrase**; short words make weak wake words no
  matter how much data you throw at them.

### Pronunciation & accents

The synthetic positives come from an **American** TTS corpus (LibriTTS-R),
and phrases are phonemized with US readings — "hey clara" trains on the
US vowel, not a British "clar-ra". Three levers, in increasing strength:

1. **Phonetic spelling variants** — `target_phrase` accepts multiple
   entries that train *one* model firing on any of them. Comma-separate them
   at creation time (`forge.py new "hey clara, hey clarra"` or in the UI's
   phrase field) and cover how your household actually says it. Trade-off
   observed in practice: covering two pronunciation clusters with the same
   small classifier makes the auto-trainer more conservative (the two-spelling
   `hey_clarra` trained to *zero* false positives/hour but lower recall than
   single-spelling `hey_clara`, 0.43 vs 0.52 on the augmented test set) —
   if a variant model feels deaf, add real recordings and retrain, or lower
   the device's `owwThreshold` a notch.
2. **Piper voices in another accent or language** (local, free) — **Improve →
   Add voices with your accent** in the UI, or `forge.py piper-voices <name>
   --language en_GB`. Piper publishes voices in **55 languages** and the
   catalogue is read at runtime, so this is not an English-only lever.
   Where a language has a multi-speaker voice it is chosen automatically,
   because speaker identity is what buys variety: en_US 904 speakers,
   de_DE 236, fr_FR 125, en_GB 109, vi_VN 65. `forge.py voices` lists what
   is available; the first run downloads the voice (20–80MB) and keeps it.

   Note the wake-word model still rests on openWakeWord's frozen **English**
   speech embedding, so a wake word in another language is not as well
   served by the rest of the pipeline as an English one.
3. **Google TTS mix-in** — defaults to `en-US,en-GB,en-AU` voices, so a
   `google-tts` pass before build adds genuinely British/Australian
   synthetic speakers (`--languages en-GB,en-AU` to skip the US ones).
4. **Real recordings** (best) — the UI's **Improve → Add your own recordings** (or dropping
   16kHz wavs into `positive_train/`) adds actual samples of you and the
   kids to the training set; any phone recording format works (ffmpeg
   converts). Even 20–50 real clips measurably pull the model toward the
   voices that matter. They're augmented with reverb/noise like everything
   else, and displace synthetic clips rather than growing the set.

### Hearing the phrase before training on it

Spelling variants only pay off if they read the way you intended, and until
2026-08-20 the only way to find out was to generate 30,000 clips and train
on them. **Hear each spelling** (when creating a wake word) speaks the
variants in order, and each spelling on an existing wake word is clickable.
The speaker is held fixed, so two spellings can be compared without the
voice changing underneath the comparison. It uses the same Piper voices as
the accent lever above, so the first press downloads one.

### Testing a built model

Three ways: the UI's **Try it → Record** (browser mic → score; needs
HTTPS or localhost for mic permission, and the page says so when it has
neither), **Test a recording…** (upload any audio file), or `forge.py test <name> --wav <files-or-dir>`. Scores near 1.0 on
your voice and near 0.0 on ordinary speech are what you want; the
controller's default threshold is ~0.5.

### Google TTS positives (optional)

`forge.py google-tts <name>` synthesizes the phrase across all premium Google
voices (Neural2/Studio/WaveNet/Chirp, en-US/GB/AU by default) with
rate/pitch variation, and drops the clips into the same positive train/test
dirs — the subsequent piper generation counts them toward `n_samples`, so
you get a mixed-family training set at no extra training cost. Piper remains
the volume source; Google adds acoustic character a single TTS family can't.

**It will be rate-limited, and that is handled.** Google refuses requests at
any real concurrency — measured at 1388 of 2000 clips on one run — so
transient failures back off and retry the same request five times, jittered,
at four workers. A run of a few thousand clips therefore takes minutes
rather than seconds, and the log distinguishes errors absorbed by retrying
from clips actually abandoned. Do not read "absorbed N transient errors" as
a fault; it means the quota was hit and the retries covered it.

Two related behaviours worth knowing: a voice is only retired from a run for
a **permanent** refusal (Chirp rejects `pitch`, for instance, and is then
asked without it), never for a transient one; and the working request shape
is remembered per voice, which removes about a third of the API calls.

Setup, from the web UI: **Google voices** under Setup in the rail, then upload (or
paste) the JSON key and press **Save key**, which tests the connection. The key is written to
`./data/google-credentials.json` with mode 600 and picked up by the next job
with no container restart, so the compose mapping is no longer something you
have to arrange yourself. Test connection is worth pressing: the usual
failure is a perfectly valid key on a project where the Text-to-Speech API
was never enabled, and nothing local can see that.

Setup, by hand: create a GCP service account with the Text-to-Speech API
enabled, save the JSON key as `./data/google-credentials.json`. Note this
must be a **service account** key, not an OAuth client secret — the UI
rejects the latter, but the CLI will only fail later, inside a job.
**Usually free**: the API's
always-free tier covers ~1M premium-voice characters/month and a 2,000-clip
wake-word run is ~25k characters (~2% of it). Past the free tier it's ~$16/1M
chars; the command prints an estimate and asks before running.

## Installing a model into EchoMuse

Use the dashboard: **Config tab → Wake word → “+ Custom model”** and pick
the `.onnx` from `data/models/`. The upload lands in the controller's
persisted data volume (`oww_models/` beside the SQLite DB, so it survives
image upgrades), the model appears as a tile alongside the stock ones and
is auto-selected for the device you uploaded from. The OWW listener
hot-reloads on config change (same path as switching stock models), and
the ESPHome layer pushes the new wake-word name to Home Assistant
automatically. A custom tile's `×` deletes the file (refused while any
device or the global default still selects it).

Equivalent API (`em_routes_oww.py`):

```bash
curl -X POST http://<controller>:8768/api/oww_models/upload \
     -H "Authorization: Bearer <token>" \
     -F model=@data/models/hey_biscuit.onnx
# → {"model": {"name": "hey_biscuit", "path": "/app/data/oww_models/hey_biscuit.onnx", …}}
# then set owwModel to that path via /api/devices/<id>/config or the global config
```

Dropping a file into `controller/data/oww_models/` by hand works too —
`GET /api/oww_models` scans the directory per request, so it shows up on
the next dashboard load.

`owwModel` stores the **file path** for custom models (stock models stay
plain names). Note openwakeword keys its prediction dict by the filename
*stem*, not the path — the controller maps path → stem everywhere it reads
scores (`em_oww_models.prediction_key`), so keep filenames unique.

## Using a model with other assistants (TFLite)

Every build also writes `<name>.tflite` and `<name>.json` beside the `.onnx`
in `data/models/`, for assistants that load openWakeWord models as TFLite,
such as Linux Voice Assistant (the Home Assistant Assist Satellite app). In
the web UI they're on the model's **Use** page under **Other assistants**.
Put both files together in that assistant's custom openWakeWord folder.
EchoMuse itself only uses the `.onnx`.

- Only openWakeWord reads these. microWakeWord (Home Assistant Voice PE and
  other ESPHome devices) needs a different kind of model with its own
  training.
- The `.json` is Linux Voice Assistant's model description: the wake word,
  the `.tflite` file name, the language, and, when the training config sets
  `recommended_threshold`, `openWakeWord.probability_cutoff` (otherwise the
  app's own default of 0.7 applies).
- Each copy is scored against the `.onnx` before it's written, and refused
  if any score differs by more than 0.0001. If the copy fails, the build
  still succeeds and the log says why.
- For a model built before this existed: `python forge.py tflite <name>`
  (in the container: `docker compose run --rm forge tflite <name>`).

## Model metadata

New ONNX exports carry `wake_word` (the first `target_phrase`), the complete
`target_phrases` list, `language`, `trained_by`, and a UTC `training_date`.
Set `language` in the training config before building a non-English model.
`recommended_threshold` is optional and advisory: it does not change a device's
configured threshold. If the build environment supplies `FORGE_VERSION`, that
value is recorded as `oww_forge_version`; an unknown version is omitted.

The controller uses the metadata name and language when advertising the wake
word to Home Assistant. A voice turn uses the same name that its HA connection
advertised; button turns still carry no wake phrase. Model IDs and prediction
keys remain filename-based. Replacing a model invalidates the metadata cache,
and a config refresh reconnects HA if its name or language changed, even if
the filename did not.

Stock models and older or third-party files without metadata retain the existing
filename-derived name and English language fallback. Unreadable optional metadata
also falls back, with a warning. Publication preserves other ONNX metadata and
uses an atomic replacement, so a failed stamp cannot replace a finished model.
The exported file's hash changes, causing normal model asset synchronization.

Each export also carries `echomuse.wakeend.v1`: up to 32 of the build's own
generated takes of the phrase, which an Echo uses to find where the wake word
ended, so the command after it reaches speech to text whole (#1173). Your own
recordings (`real_*`) are never used for this. A build that cannot make them
logs a warning and publishes without; that Echo starts each command at a fixed
260 ms before the detection instead.

This exporter publishes ONNX only. Converting it separately to TFLite does not
preserve these ONNX fields; metadata must be carried by that converter if a
future consumer needs it.

The real export/read/inference regression runs in the separate CI job:
`python -m pytest oww_forge/tests/` (pytest, numpy, pyyaml, onnx and onnxruntime).
The normal lightweight controller suite tests fallback and refresh behavior
without importing runtime dependencies.

## Layout

```
oww_forge/
  Dockerfile           pinned training environment (openWakeWord + piper + deps)
  docker-compose.yml   forge-ui (web) + forge/forge-cpu (CLI) services
  forge.py             CLI: assets | new | voices | piper-voices | google-tts |
                            build | test | tflite | ui
  tflite_export.py     the .tflite + .json copy, run in the image's own
                       TensorFlow venv (/opt/tflite)
  forge_web.py         aiohttp web UI (port 8769) — thin layer over forge.py
  static/index.html    the web frontend (single file, no build step)
  google_tts.py        Google Cloud TTS positive-sample generator
  forge_g2p.py         phonemes for words the CMU dictionary lacks, from espeak
  forge_negatives.py   keeps your target phrases out of the adversarial negatives
  forge_progress.py    per-stage build progress for the web UI
  model_metadata.py    stamps the wake word's name and language into the .onnx
  wakeend_templates.py the wake-end templates stamped beside them
  patch_oww_*.py       apply the two forge_* modules to the pinned openWakeWord
  patch_xpu.py         points upstream's CUDA-only device code at Intel's XPU
  piper_voices.py      Piper ONNX voices — accents/languages, and the phrase
                       preview; catalogue fetched, never hardcoded
  docker-compose.deploy.yml   pulls the published image instead of building
  config.template.yml  per-wake-word training config template
  tests/               the forge's own suite, run in its own CI job
  data/                (gitignored) assets, per-word workdirs, finished models
```
