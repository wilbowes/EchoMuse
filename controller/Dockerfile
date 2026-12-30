# Silero VAD for the device's speech gate, rewritten so ONNX Runtime can load
# it on armv7 (tools/silero_typed.py — as openwakeword ships it, ORT 1.19
# takes SIGBUS in CreateSession on the Echo). A separate stage so `onnx` and
# its dependencies never reach the controller image; only the model is copied.
# Input and output are both pinned by sha256: the output is what devices run,
# and it is the file measured on VVV. MIT licensed.
#
# numpy is pinned here too, to requirements.txt's 2.3.5 (#496): onnx pulls the
# newest numpy, 2.4+ needs x86-64-v2, and this stage RUNS it — so a local
# add-on build on a kvm64 host died here ("NumPy was built with baseline
# optimizations: (X86_V2)"), while CI's v2-capable runners never saw it. The
# output hash is unchanged with 2.3.5 (checked on linux/amd64).
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016 AS silero
COPY tools/silero_typed.py /tmp/
# The pipes here only feed a hash to `sha256sum -c`, which is the status that
# counts, so pipefail would change nothing (hadolint DL4006).
# hadolint ignore=DL4006
RUN pip install --no-cache-dir --root-user-action=ignore onnx==1.20.1 numpy==2.3.5 && \
    python -c "import urllib.request; urllib.request.urlretrieve('https://github.com/dscripka/openWakeWord/releases/download/v0.5.1/silero_vad.onnx', '/tmp/in.onnx')" && \
    echo "a35ebf52fd3ce5f1469b2a36158dba761bc47b973ea3382b3186ca15b1f5af28  /tmp/in.onnx" | sha256sum -c - && \
    python /tmp/silero_typed.py /tmp/in.onnx /silero_vad.onnx && \
    echo "da5e8a9c9c07981b907e8affe5497fe604958c51b67bff07231778d701d164d0  /silero_vad.onnx" | sha256sum -c -

# openWakeWord's embedding model rewritten to take only the 8 mel frames that
# are new per call (tools/oww_stream.py, #893): identical embeddings for about
# a third of the CPU on an Echo. Same shape as the stage above: `onnx` stays
# out of the controller image, and input and output are pinned by sha256. The
# input is the file the openwakeword package ships, and the final stage checks
# the package's copy against the same hash, so the two models a device is
# given cannot come from different embedding models without the build failing.
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016 AS oww_stream
COPY tools/oww_stream.py /tmp/
# Pipes feed a hash to `sha256sum -c`; see the silero stage (DL4006).
# hadolint ignore=DL4006
RUN pip install --no-cache-dir --root-user-action=ignore onnx==1.20.1 numpy==2.3.5 && \
    python -c "import urllib.request; urllib.request.urlretrieve('https://github.com/dscripka/openWakeWord/releases/download/v0.5.1/embedding_model.onnx', '/tmp/in.onnx')" && \
    echo "70d164290c1d095d1d4ee149bc5e00543250a7316b59f31d056cff7bd3075c1f  /tmp/in.onnx" | sha256sum -c - && \
    python /tmp/oww_stream.py /tmp/in.onnx /embedding_stream.onnx && \
    echo "7a867551d8e96935336ad38a83b24f443c0ac133e3c7a770bc584b394a5725b1  /embedding_stream.onnx" | sha256sum -c -

# Base pinned by the multi-arch index digest, so every build of a given commit
# starts from the same bytes; Dependabot moves the digest weekly with the tag.
FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016
# Links the GHCR package page back to the repo (and lets the package inherit
# the repo's public visibility once connected).
LABEL org.opencontainers.image.source="https://github.com/wilbowes/EchoMuse" \
      org.opencontainers.image.description="EchoMuse controller — Echo Dot Gen 2 open-source voice assistant satellite"
WORKDIR /app
# `upgrade` before `install`, and it is not cosmetic (#365). A Debian
# security update reaches stable-security days to weeks before
# python:3.12-slim is rebuilt carrying it, and installing packages does
# not touch the ones the base already has — so every image built in that
# window shipped a vulnerable package whose fix was already in the archive
# the build had configured. The weekly scan was red for three Mondays on
# exactly that: util-linux, which then self-resolved when the base image
# was rebuilt, with openssl (CVE-2026-14456) sitting in the same window
# behind it. A gate scoped to "findings a rebuild can act on" has to mean
# a rebuild acts on them.
#
# `upgrade`, never `dist-upgrade` — the latter can remove packages, and a
# base-image build is not the place to discover which. This does make the
# layer's contents depend on when it was built, but so do the unpinned
# apt install below and the floating base tag; it adds no new class of
# nondeterminism.
#
# APT_SNAPSHOT is what makes the upgrade actually run in CI. Both workflows
# build with the GHA layer cache, and this layer's key is the base digest plus
# the text of the RUN line — neither changes week to week, so the layer was
# served from cache and apt never ran: main's build of 2026-10-05 still had
# openssl and pcre2 at versions Debian had already replaced, and the weekly
# scan failed on them. The workflows pass the ISO week (2026-W41), so the
# layer is rebuilt once a week and cached in between. It is echoed because an
# ARG only reaches a RUN's cache key when the RUN uses it. A local or add-on
# build passes nothing and behaves as before.
#
# curl is for vendoring JS dependencies. libopus0 decodes turn audio
# (em_opus) and encodes replies (em_opus_reply): ffmpeg brings it in anyway, but losing it would silently put every
# Echo back on raw audio, so it is asked for and loaded here.
ARG APT_SNAPSHOT=unset
RUN echo "apt snapshot: ${APT_SNAPSHOT}" && apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends curl ffmpeg libopus0 && python3 -c 'import ctypes; ctypes.CDLL("libopus.so.0")' && rm -rf /var/lib/apt/lists/*
# Install Python dependencies. requirements.txt is the hash-pinned lock
# compiled from requirements.in (#822), so a changed file on PyPI fails the
# build instead of installing.
COPY requirements.txt requirements-nodeps.txt ./
RUN pip install --no-cache-dir --require-hashes -r requirements.txt
# GPU=1 swaps the CPU onnxruntime from requirements.txt for the CUDA build
# (both provide the same `onnxruntime` import, so they can't coexist).
# Local docker-compose.yml sets it; the published GHCR image is CPU-only.
#
# The two packages DO NOT share a version line, so this pin cannot be kept
# in lockstep with requirements.txt by matching the string. onnxruntime
# publishes 1.20.1 and no 1.20.2; onnxruntime-gpu publishes 1.20.0 and
# 1.20.2 and no longer publishes 1.20.1 — it was there when this was
# written and has since gone. The failure only ever surfaces on a fresh
# local GPU build (the published image is CPU-only and never runs this
# line), which is why it sat here unnoticed until 2026-08-10.
ARG GPU=0
RUN if [ "$GPU" = "1" ]; then \
      pip uninstall -y onnxruntime && \
      pip install --no-cache-dir onnxruntime-gpu==1.20.2; \
    fi
# Install openwakeword without deps — tflite-runtime has no Python 3.12
# x86_64 build; onnxruntime handles inference instead. Hash-pinned in its
# own file because --no-deps applies to the whole invocation.
RUN pip install --no-cache-dir --no-deps --require-hashes -r requirements-nodeps.txt && \
    python3 -c "import openwakeword; openwakeword.utils.download_models()"
# Vendor JS dependencies — served locally, no CDN needed at runtime
RUN mkdir -p /app/static/vendor/fonts && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/static/vendor/react.min.js \
      https://cdnjs.cloudflare.com/ajax/libs/react/18.2.0/umd/react.production.min.js && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/static/vendor/react-dom.min.js \
      https://cdnjs.cloudflare.com/ajax/libs/react-dom/18.2.0/umd/react-dom.production.min.js && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/static/vendor/xterm.js \
      https://cdn.jsdelivr.net/npm/@xterm/xterm@5.5.0/lib/xterm.min.js && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/static/vendor/xterm.css \
      https://cdn.jsdelivr.net/npm/@xterm/xterm@5.5.0/css/xterm.min.css && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/static/vendor/addon-fit.js \
      https://cdn.jsdelivr.net/npm/@xterm/addon-fit@0.10.0/lib/addon-fit.min.js && \
    curl -sSfL --retry 5 --retry-all-errors -A "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36" \
      -o /app/static/vendor/fonts/dm-sans.woff2 \
      "https://fonts.gstatic.com/s/dmsans/v17/rP2Yp2ywxg089UriI5-g4vlH9VoD8Cmcqbu0-K4.woff2" && \
    curl -sSfL --retry 5 --retry-all-errors -A "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36" \
      -o /app/static/vendor/fonts/dm-mono-400.woff2 \
      "https://fonts.gstatic.com/s/dmmono/v16/aFTR7PB1QTsUX8KYvumzEYOtbQ.woff2" && \
    curl -sSfL --retry 5 --retry-all-errors -A "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36" \
      -o /app/static/vendor/fonts/dm-mono-500.woff2 \
      "https://fonts.gstatic.com/s/dmmono/v16/aFTU7PB1QTsUX8KYthqQBA.woff2"
# Controller version — baked in by the controller-release workflow from the
# controller-v* tag; "dev" for local builds (version.py falls back to git
# describe only outside a container).
ARG EM_CONTROLLER_VERSION=dev
ENV EM_CONTROLLER_VERSION=$EM_CONTROLLER_VERSION
# Controller source
# Every controller module in one layer: one COPY per module reached the
# builder's 127-layer limit ("max depth exceeded") as em_controller was split.
COPY em_*.py version.py ./
# ESPHome native API subpackage (frame protocol, message registry, vendored protobuf)
COPY esphome/ ./esphome/
# Device payloads (start_server.sh etc.) — canonical copies served to devices
COPY device_payloads/ ./device_payloads/
# Wake-end templates for the stock wake words, stamped into their classifiers
# on the way to an Echo (em_wakeend).
COPY wakeend/ ./wakeend/
# Timer alarm sound (HA Voice PE, CC BY 4.0 — attribution in sounds/LICENSE.md,
# which ships with the audio rather than only in the repo).
COPY sounds/ ./sounds/

# DTLN noise-suppression models (em_ns.py) — vendored at build time like the
# JS deps above; pinned to a commit so builds are reproducible. MIT licensed.
RUN mkdir -p /app/models/dtln && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/models/dtln/model_1.onnx \
      https://raw.githubusercontent.com/breizhn/DTLN/1de1f15a8b5b7e1c44905618ff2ef70ca8277fbc/pretrained_model/model_1.onnx && \
    curl -sSfL --retry 5 --retry-all-errors -o /app/models/dtln/model_2.onnx \
      https://raw.githubusercontent.com/breizhn/DTLN/1de1f15a8b5b7e1c44905618ff2ef70ca8277fbc/pretrained_model/model_2.onnx

# ONNX Runtime for the DEVICE (armeabi-v7a) — on-device wake word assets.
#
# NOT a controller dependency: it is a 12.3MB ARM shared library the
# controller only ever *distributes*, because it is deliberately absent from
# the firmware (12.3MB would double the OTA payload and both A/B slots).
# Vendored so devices never need internet, and pinned by AAR sha256 so a
# rebuild cannot silently change what gets installed on a device — a
# byte-for-byte match against what is already fielded is how the provenance
# of the hand-installed copy was confirmed. MIT licensed.
#
# Extracted with Python's zipfile because unzip is not in the slim base.
# Pipe feeds a hash to `sha256sum -c`; see the silero stage (DL4006).
# hadolint ignore=DL4006
RUN mkdir -p /app/models/oww_runtime && \
    curl -sSfL --retry 5 --retry-all-errors -o /tmp/ort.aar \
      https://repo1.maven.org/maven2/com/microsoft/onnxruntime/onnxruntime-android/1.19.2/onnxruntime-android-1.19.2.aar && \
    echo "84737dd1fdb715f0ee695c0a9864f6949b66ecb4c46ca733bc9211bf0c2a7b5f  /tmp/ort.aar" | sha256sum -c - && \
    python -c "import zipfile, shutil; z = zipfile.ZipFile('/tmp/ort.aar'); shutil.copyfileobj(z.open('jni/armeabi-v7a/libonnxruntime.so'), open('/app/models/oww_runtime/libonnxruntime.so', 'wb'))" && \
    rm /tmp/ort.aar
COPY --from=silero /silero_vad.onnx /app/models/oww_runtime/silero_vad.onnx
# The streaming embedding model, and a check that the stock model beside it in
# the openwakeword package is the one it was made from. A device verifies the
# pair itself and falls back to the stock model if they disagree, so a
# mismatch would cost every Echo the saving with nothing failing: fail here.
COPY --from=oww_stream /embedding_stream.onnx /app/models/oww_runtime/embedding_stream.onnx
# hadolint ignore=DL4006
RUN echo "70d164290c1d095d1d4ee149bc5e00543250a7316b59f31d056cff7bd3075c1f  $(python3 -c 'import openwakeword, os; print(os.path.join(os.path.dirname(openwakeword.__file__), "resources", "models", "embedding_model.onnx"))')" | sha256sum -c -
# Every file downloaded above, by sha256, and nothing else in those
# directories: a CDN can answer 200 with an error page, and curl -f only stops
# on an error status. openwakeword's download_models() checks nothing, and
# ea.4's arm64 image shipped a 431-byte "jwt:expired" page as alexa_v0.1.onnx,
# leaving every Echo on Alexa deaf (#1325). Before COPY static/, so a local
# build's untracked static/vendor/ is not what gets checked.
COPY build-downloads.sha256 /tmp/
# hadolint ignore=DL4006
RUN grep -v '^#' /tmp/build-downloads.sha256 | sha256sum -c --quiet - && \
    grep -v '^#' /tmp/build-downloads.sha256 | awk '{print $2}' | sort > /tmp/want && \
    find "$(python3 -c 'import openwakeword, os; print(os.path.join(os.path.dirname(openwakeword.__file__), "resources", "models"))')" \
      /app/static/vendor /app/models/dtln -type f | sort > /tmp/got && \
    diff /tmp/want /tmp/got && \
    rm /tmp/want /tmp/got /tmp/build-downloads.sha256
# Dashboard SPA — placeholder is index.html, full dashboard is dashboard.html
COPY static/ ./static/
# Compile JSX dashboard with esbuild. The tarball is pinned per arch by sha256
# (matches npm's published sha512 integrity for 0.20.2); see build-downloads.sha256.
# hadolint ignore=DL4006
RUN EARCH="$(dpkg --print-architecture)" && case "$EARCH" in amd64) EPKG=linux-x64 ;; arm64) EPKG=linux-arm64 ;; *) echo "unsupported arch: $EARCH" >&2; exit 1 ;; esac && curl -sSfL --retry 5 --retry-all-errors -o /tmp/esbuild.tar.gz "https://registry.npmjs.org/@esbuild/${EPKG}/-/${EPKG}-0.20.2.tgz" &&     case "$EPKG" in linux-x64) ESHA=552f7b19b3422ad79a90d2d0e21948fb5c5ad0f85f832161d99468a73bae95f2 ;; linux-arm64) ESHA=482c03216e8cccd641b55e25931ca4f5d585504b546a7b4cd23401adaeeb5ee3 ;; esac &&     echo "$ESHA  /tmp/esbuild.tar.gz" | sha256sum -c - &&     tar -xz -C /tmp -f /tmp/esbuild.tar.gz &&     install -m755 /tmp/package/bin/esbuild /usr/local/bin/esbuild &&     esbuild /app/static/dashboard.jsx       --bundle=false       --jsx=transform       --jsx-factory=React.createElement       --jsx-fragment=React.Fragment       --outfile=/app/static/dashboard.js &&     rm -rf /tmp/esbuild.tar.gz /tmp/package /usr/local/bin/esbuild
# The database, the device-link certificates and the recordings all sit beside
# DB_PATH, so it defaults to the directory the compose files mount (#629).
# The code's own default is the relative "echomuse.db", which in this image is
# /app: with no .env everything was written inside the container and lost on
# every recreate, certificates included, so every Echo needed pairing again.
# The add-on sets its own DB_PATH (/data), which overrides this.
ENV DB_PATH=/app/data/echomuse.db
RUN mkdir -p /app/data
# em_start.py bridges /data/options.json (Home Assistant add-on config) into
# the env vars em_controller.py already reads, then execs into it — a no-op
# outside the add-on, where /data/options.json doesn't exist.
CMD ["python", "-u", "em_start.py"]
