"""
Deployment-shape guards — not logic tests. A module the controller
Dockerfile does not COPY works fine on bare metal and crash-loops the
container at import time (bitten by em_scenes.py 2026-07-10 and
em_oww_models.py 2026-07-19, when each module had its own COPY line; one
glob has copied them all since #1252).
"""

import _sources
import ast
import fnmatch
import re
from pathlib import Path

CONTROLLER = Path(__file__).resolve().parents[1]


def test_dockerfile_copies_every_controller_module():
    dockerfile = (CONTROLLER / "Dockerfile").read_text()
    # Sources of each COPY into the app directory (globs allowed, one layer for
    # all modules), never --from stages or directories.
    patterns = [src for line in re.findall(r"^COPY\s+(?!--)(.+)$", dockerfile, re.M)
                for src in line.split()[:-1] if src.endswith(".py")]
    modules = {p.name for p in CONTROLLER.glob("em_*.py")} | {"version.py"}
    missing = sorted(m for m in modules
                     if not any(fnmatch.fnmatchcase(m, pat) for pat in patterns))
    assert not missing, (
        f"Dockerfile is missing COPY lines for {missing} — the container "
        f"will crash-loop at import time"
    )


def test_ci_runs_every_dashboard_test():
    """
    The dashboard job lists its tests by hand, so a new one that nobody adds to
    the list passes locally and never runs in CI — green forever, testing
    nothing. `device_tools.test.mjs` sat that way: written, passing, and run by
    no job but a developer's own shell.

    Same shape as the Dockerfile guard above, for the same reason: an
    enumerated list is only honest while something checks it.
    """
    ci = (CONTROLLER.parent / ".github" / "workflows" / "ci.yml").read_text()
    listed = set(re.findall(r"node\s+controller/tests/(\S+\.test\.mjs)", ci))
    on_disk = {p.name for p in (CONTROLLER / "tests").glob("*.test.mjs")}
    assert on_disk <= listed, (
        f"dashboard tests on disk but never run by CI: {sorted(on_disk - listed)}"
    )


def test_dashboard_bundle_is_cache_busted():
    """
    /dashboard must not hand the browser a bare /static/dashboard.js URL.

    aiohttp's add_static sends Last-Modified and ETag but no Cache-Control, so
    browsers apply heuristic freshness and serve a stale bundle without
    revalidating. That failure is invisible server-side — deploy correct, file
    correct, compiled bundle correct, browser showing the previous UI — so it
    reads as "my change didn't work" and sends you hunting in the wrong place.
    Asserted at the source level because the alternative is starting an aiohttp
    app, which this suite deliberately does not do.
    """

    handler = _sources.def_source("_serve_dashboard")

    assert "dashboard.js?v=" in handler, \
        "the bundle URL must carry a cache-busting token"
    assert "no-cache" in handler, \
        "dashboard.html itself must be revalidated, or the new URL is never seen"
    # A version-string token would not change between two local "dev" builds;
    # mtime changes on every rebuild.
    # The token must be an mtime, not a version string: `version.py` reports
    # "dev" for every local build and so would never change between two of
    # them. The stamp moved into bundle_version() when /api/system/status
    # started publishing it for stale-tab detection, so the requirement is now
    # that the handler uses that ONE definition and that the definition is an
    # mtime — see test_the_bundle_stamp_has_exactly_one_definition.
    assert "bundle_version()" in handler, \
        "the handler must take its token from bundle_version()"
    helper = _sources.def_source("bundle_version")
    assert "st_mtime" in helper, \
        "cache-bust on the bundle's mtime, not on a version string"


def test_dashboard_paths_are_ingress_safe():
    """
    As a Home Assistant add-on, the dashboard is mounted below a generated
    path (Ingress), not at the site root — an absolute "/static/..." or
    "/api/..." reference bypasses that path straight to the root and 404s.
    Every asset/API reference must therefore be relative, resolved against
    the <base href> em_api.py injects for the add-on case.

    Source-level because starting an aiohttp app + browser is outside what
    this suite does elsewhere (see test_dashboard_bundle_is_cache_busted).
    """
    static = CONTROLLER / "static"
    index = (static / "index.html").read_text()
    dashboard = (static / "dashboard.html").read_text()
    jsx = (static / "dashboard.jsx").read_text()
    api = (CONTROLLER / "em_routes_static.py").read_text()
    config = (CONTROLLER / "config.yaml").read_text()

    for name, html in (("index.html", index), ("dashboard.html", dashboard)):
        assert 'href="/static/' not in html, f"{name} has an absolute /static href"
        assert 'src="/static/' not in html, f"{name} has an absolute /static src"
        assert "url('/static/" not in html, f"{name} has an absolute /static url()"

    assert "'/api/" not in index, \
        "index.html must fetch relative api/... paths, not /api/..."
    assert "location.replace('/dashboard')" not in index, \
        "index.html must redirect to a relative dashboard path"

    assert "function ingressPath(path)" in jsx, \
        "dashboard.jsx must relativize absolute paths for ingress"
    assert "function ingressWebSocketUrl(path)" in jsx, \
        "dashboard.jsx must build ingress-relative WebSocket URLs"
    assert "document.baseURI" in jsx, \
        "the WebSocket URL must resolve against the injected <base href>"
    assert "fetch(ingressPath(path)" in jsx, \
        "the shared API helpers must route through ingressPath"
    assert "location.replace('/')" not in jsx, \
        "an absolute root redirect bypasses the ingress path"

    assert '"static/dashboard.js"' in api, \
        "the cache-bust replace must target the relative asset URL"
    assert 'web.HTTPFound(".")' in api, \
        "/setup must redirect relatively, or it bounces out of the ingress path"
    assert "_with_ingress_base" in api, \
        "index.html and dashboard.html must get a <base href> injected"
    assert 'request.headers.get("X-Ingress-Path"' in api, \
        "the base path must come from Home Assistant's ingress header"
    assert "ECHOMUSE_HOME_ASSISTANT_INGRESS" in config, \
        "config.yaml must set the env var that gates ingress-only mode"


def test_options_the_database_overrides_are_not_offered():
    """
    The wake word, its sensitivity and device approval were app options that
    did nothing: the database holds all three from first start, so the option
    was a fallback never reached. The dashboard sets them.
    """
    retired = ("oww_model", "oww_threshold", "device_approval")
    for name in ("config.yaml", "translations/en.yaml"):
        text = (CONTROLLER / name).read_text()
        for key in retired:
            assert not re.search(rf"^\s*{key}:", text, re.M), f"{name} offers {key}"
    # Saved by an older version, they must not be reported as drift.
    start = (CONTROLLER / "em_start.py").read_text()
    block = re.search(r"RETIRED_OPTIONS = \{(.*?)\}", start, re.S).group(1)
    assert all(f'"{key}"' in block for key in retired)


def test_addon_default_reply_wait_matches_the_controller():
    """
    Same shape as the wake threshold above, and the same failure: config.yaml
    ships the value a fresh add-on install meets, so a default that drifts
    from em_turnclock's silently hands out a reply wait nobody chose.

    The RANGE is pinned too, because the two halves of #805's ceiling live in
    different files: the schema enforces it in the add-on UI, em_turnclock
    clamps it for the standalone container, and both have to mean the same
    number. The number itself is bounded by the thinking ring — see
    `TTS_WAIT_MAX`.
    """
    import sys
    sys.path.insert(0, str(CONTROLLER))
    import em_turnclock

    config = (CONTROLLER / "config.yaml").read_text()

    default = re.search(r"^\s*tts_wait_timeout:\s*([0-9.]+)", config, re.M)
    assert default, "config.yaml has no tts_wait_timeout option"
    assert float(default.group(1)) == em_turnclock.TTS_WAIT_DEFAULT, (
        f"config.yaml ships tts_wait_timeout {default.group(1)} but "
        f"em_turnclock.TTS_WAIT_DEFAULT is {em_turnclock.TTS_WAIT_DEFAULT}"
    )

    rng = re.search(r'^\s*tts_wait_timeout:\s*"int\((\d+),(\d+)\)"',
                    config, re.M)
    assert rng, "schema has no tts_wait_timeout range"
    assert float(rng.group(2)) == em_turnclock.TTS_WAIT_MAX, (
        f"schema caps tts_wait_timeout at {rng.group(2)} but "
        f"em_turnclock.TTS_WAIT_MAX is {em_turnclock.TTS_WAIT_MAX} — the "
        f"add-on would accept a wait the controller then clamps"
    )


def test_addon_image_is_published_not_built_on_the_user_machine():
    """
    Without an `image:` key Supervisor builds the Dockerfile on whatever
    the user runs Home Assistant on — an onnxruntime/ffmpeg build on a Pi —
    and cannot pass EM_CONTROLLER_VERSION, so the controller reports "dev"
    and the update notice goes quiet. The arch list must also stay within
    what controller-release.yml actually publishes.
    """
    config = (CONTROLLER / "config.yaml").read_text()
    assert re.search(r"^image:\s*\S+", config, re.M), \
        "config.yaml must pull the published image, not build on the user's machine"

    workflow = (CONTROLLER.parent / ".github/workflows/controller-release.yml").read_text()
    platforms = re.search(r"platforms:\s*(\S+)", workflow)
    assert platforms, "controller-release.yml no longer declares platforms"
    published = platforms.group(1)
    arch_block = re.search(r"^arch:\n((?:\s+-\s*\w+\n)+)", config, re.M)
    assert arch_block, "config.yaml has no arch list"
    declared = set(re.findall(r"-\s*(\w+)", arch_block.group(1)))
    # Home Assistant's arch names vs Docker's platform names.
    equivalent = {"aarch64": "linux/arm64", "amd64": "linux/amd64"}
    for arch in declared:
        assert equivalent.get(arch) in published, (
            f"config.yaml offers {arch} but controller-release.yml only "
            f"publishes {published} — that install would find no image"
        )


def test_release_notes_survive_the_whole_relay():
    """
    Release notes have to make it through four places to be useful: captured
    from the GitHub response, persisted, re-read into the cache after a
    restart, and rendered. Miss any one and the dashboard shows a version
    number with no way to judge it — which is the state this replaced.

    The restart path is the one worth pinning: the in-memory cache is
    populated from the DB when cold, so notes omitted there would appear on
    first poll and silently vanish on every controller restart until the next
    one.
    """
    from pathlib import Path
    fetch = _sources.def_source("fetch_firmware")
    assert 'release.get("body")' in fetch or '.get("body")' in fetch, \
        "the GitHub release body must be captured"
    assert 'set_config("latest_notes"' in fetch, "notes must be persisted"

    cached = _sources.def_source("cached_firmware")
    assert '"latest_notes"' in cached and 'stored["latest_notes"]' in cached, \
        "the DB-cache path must restore notes, or they vanish on restart"

    jsx = (Path(__file__).resolve().parent.parent / "static" / "dashboard.jsx").read_text()
    assert "release.notes" in jsx, "the dashboard must render the notes"


def test_release_workflow_publishes_the_tag_annotation():
    """
    The notes shown in the dashboard come from the annotated tag, so the
    workflow must publish that rather than only GitHub's generated commit
    list. If this drifts, every future release silently shows a commit dump to
    whoever is deciding whether to update.
    """
    from pathlib import Path
    wf = (Path(__file__).resolve().parent.parent.parent
          / ".github" / "workflows" / "release.yml").read_text()
    assert "body_path:" in wf, "the release must publish notes from a file"
    assert "%(contents)" in wf, "notes must come from the tag annotation"


def test_every_device_payload_has_an_update_path():
    """
    A payload installed only at provisioning drifts forever.

    This has now bitten twice: start_server.sh (Lounge was a revision behind
    Office, 2026-07-11) and the debloat pair (round 2 added a package and every
    fielded device needed a manual push, 2026-07-30). Both fixes were the same
    shape — an md5-compared sync riding the OTA — so this asserts that every
    file in device_payloads/ is named by a sync function, and fails when a
    fourth payload is added without one.
    """
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent
    # The sync module, not em_api: the provisioning routes there name every
    # payload too, and "installed only by the wizard" is the case this catches.
    syncs = (root / "em_payloads.py").read_text()
    payloads = sorted(p.name for p in (root / "device_payloads").iterdir() if p.is_file())
    assert payloads, "device_payloads/ is empty — has it moved?"

    for name in payloads:
        assert name in syncs, (
            f"{name} has no update path: no sync in em_payloads.py references it. "
            f"A payload installed only by the provisioning wizard drifts on every "
            f"device already in the field."
        )


def test_debloat_sync_reconciles_both_halves():
    """
    The debloat is a boot script AND a pm-hide list. Round 2 added a *package*,
    so a sync that only refreshed the script would have looked like it worked
    and changed nothing on any device.
    """
    fn = _sources.def_source("sync_debloat")

    assert "echomuse-debloat.sh" in fn, "the boot script half must be synced"
    assert "debloat_packages()" in fn, "the pm-hide half must be reconciled"
    assert "pm hide" in fn, "drifted packages must actually be hidden"
    # Rename-based replacement: the running shell keeps the old inode.
    assert "mv " in fn and ".new" in fn, \
        "the script must be replaced by rename, not written in place"
    # md5 both before (skip when in sync) and after (verify the transfer).
    assert fn.count("md5") >= 2, "sync must md5-compare and md5-verify"


def test_debloat_reachable_without_an_ota():
    """
    The OTA-time sync cannot reach a device already on the latest firmware —
    which is the exact case that exposed the gap. A manual trigger is required,
    not a nicety.
    """
    # all_code() is unparsed, which writes every string single-quoted.
    assert "'/api/devices/{id}/debloat'" in _sources.all_code(), \
        "no manual debloat endpoint registered"
    jsx = (CONTROLLER / "static" / "dashboard.jsx").read_text()
    assert "/debloat`" in jsx, "the dashboard must be able to trigger it"


def test_stale_release_cache_is_not_returned_when_it_has_aged_out():
    """
    _get_cached_release used to fire a refresh into the background and return
    the STALE value. Two consequences, both seen on 2026-07-30: the dashboard
    reported "there's an update" only after someone pressed Check now, and an
    OTA pushed v2.9.9 while v2.9.10 was the current release.

    The refresh is now awaited when the DB cache has aged past the check
    interval, falling back to the stale value only if the fetch fails.
    """
    fn = _sources.def_source("cached_firmware")

    assert "await fetch_firmware()" in fn, \
        "an aged-out cache must be refreshed synchronously, not in the background"
    assert "create_task(fetch_firmware())" not in fn and "spawn(fetch_firmware())" not in fn, \
        "fire-and-forget refresh returns the stale value to this caller"


def test_release_change_is_pushed_to_open_dashboards():
    """A tab already showing the Updates panel should not sit on the old
    version until someone reloads."""
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent
    api = _sources.all_source()
    assert '"type":         "release_update"' in api or '"release_update"' in api, \
        "a release change must be broadcast on the event stream"
    jsx = (root / "static" / "dashboard.jsx").read_text()
    # And the tab must keep asking, as a fallback for a missed event.
    upd = jsx[jsx.index("if (tab !== 'updates') return;"):]
    assert "setInterval" in upd[:600], \
        "the Updates tab must refresh while open, not fetch once on entry"


def test_streamed_playback_waits_for_the_device_not_a_computed_sleep():
    """
    Turn playback must end when the DEVICE says its buffer drained, never on an
    `audio_duration - elapsed` estimate.

    That estimate was removed on 2026-07-24: it has no visibility of the
    device's own buffer and cleared the ring 6.1s early on Retreat, 3.2s on
    Lounge. The streaming path reintroduced it (PR #47) where it is worse still
    — streaming already consumes most of the audio duration, so the remainder
    computes to ~0 and the wait disappears while up to ~5.5s is queued in
    audioChanDepth.
    """
    fn = _sources.def_source("run_streaming_post_turn_playback")

    # Named on the API rather than on a variable: `playback_done` was a single
    # Event on the Device and became a queue of per-playback waiters (#373), so
    # the thing to assert is that this path registers one and waits on it, not
    # what the old attribute was called.
    assert "begin_playback()" in fn, \
        "streamed playback must register a playback waiter"
    assert "playback.ended.wait()" in fn, \
        "streamed playback must await the device's playback_stats"
    assert "end_playback(" in fn, \
        ("the waiter must be retired in a finally, or a cancelled playback "
         "takes the next one's report and desynchronises every one after it")
    assert "asyncio.sleep(remaining)" not in fn, \
        "the computed drain estimate was removed on 2026-07-24 — do not restore it"


def test_send_ms_stays_socket_write_time():
    """
    send_ms is documented as socket-write time that completes near-instantly
    however slow the link is — "never read it as delivery; that mistake cost a
    whole investigation on 2026-07-20". Timing the whole streaming loop instead
    folds HA's synthesis time in and makes it read exactly like delivery.
    """
    src = _sources.all_source()
    fn = src[src.index("async def stream_speaker_chunks"):]
    fn = fn[:fn.index("\n    async def ", 1) if "\n    async def " in fn[1:] else len(fn)]
    assert "send_seconds" in fn, \
        "socket-write time must be accumulated around the send calls"

    caller = _sources.def_source("run_streaming_post_turn_playback")
    assert "device.playback_send_ms = send_ms" in caller, \
        "send_ms must come from accumulated write time, not the loop duration"


def test_meter_ring_is_raised_when_audio_starts_not_at_playback_setup():
    """
    The meter pattern renders the live speaker RMS, so it draws an UNLIT ring
    until the device's ALSA write actually begins.

    On the buffered path that was invisible: the TTS fetch had already
    completed, so frames flushed at socket speed and audio began almost at
    once. Streaming moves fetch+decode inside playback, so raising the meter at
    setup time leaves the ring dark from the end of the spinner until HA
    returns audio — seconds on a slow response, and indistinguishable from a
    failed turn (user report 2026-07-31).

    The spinner must therefore stay up until the meter has something to show.
    """
    src = _sources.def_source("run_voice_locked")
    fn = src[src.index("async def post_turn_play_esphome"):]
    fn = fn[:fn.index("\n            # P0-1")]

    assert "on_start=meter_on" in fn, \
        "the meter must be gated on the first audio reaching the device"
    assert "meter_at_playback_start" not in fn, \
        "the wrapper must be applied by the playback, not at setup"

    # And the wrapper is applied AFTER the playback registered its own start
    # waiter, so a timer or announcement report cannot take it.
    stream = _sources.def_source("run_streaming_post_turn_playback")
    assert stream.index("playback = device.begin_playback()") < \
        stream.index("em_playstart.meter_at_playback_start("), \
        "the meter must watch the waiter this playback registered"

    # A meter send is legitimate inside the nested helpers (_meter_on, and the
    # dead-man refresher). What must not exist is one in the function's OWN
    # body — that runs at setup, before any audio. Nested bodies are indented
    # deeper, so indentation is the discriminator.
    assert "\n" + " " * 20 + "await device.send_led_anim(meter)" not in fn, \
        ("the meter is being raised at playback setup — on the streaming path "
         "that is before HA has returned any audio, leaving the ring dark")


def test_meter_gate_fires_for_responses_shorter_than_the_prime_window():
    """
    A response shorter than SPEAKER_PRIME_SECONDS never reaches the byte
    threshold — the device starts playing it at EOS instead. Exhaustion must
    fire the callback too, or short answers play with no ring at all.
    """
    import _sources
    fn = _sources.def_source("_estimate_at_playback_start")

    body = fn.split("async for")[1]
    assert "if not fired:" in body, \
        "the generator must fire on exhaustion for sub-prime-length responses"
    assert "await on_start()" in fn.rsplit("if not fired:", 1)[1], \
        "exhaustion must raise the meter, not just stop counting"
    assert "SPEAKER_PRIME_SECONDS" in _sources.def_source(
        "run_streaming_post_turn_playback"), \
        "the threshold must track the device's actual prime window"


def test_controller_update_is_advisory_only():
    """
    The dashboard may TELL you a newer controller exists; it must never offer
    to apply it.

    The controller is a container the user owns and updates with their own
    docker tooling. An in-app update would have to restart the process serving
    the page, mid-request, with no way to report the outcome — and it is an
    explicit product decision (Wil, 2026-07-31) that this stays out of the
    interface. The notice is information for a decision the user takes
    elsewhere.
    """
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent

    jsx = (root / "static" / "dashboard.jsx").read_text()
    start = jsx.index("{/* Controller update notice.")
    banner = jsx[start:jsx.index("{/* Summary */}", start)]
    for forbidden in ("API.post", "API.put", "API.delete", "onClick={doUpdate"):
        assert forbidden not in banner, (
            f"the controller update notice must not perform actions, found "
            f"{forbidden!r} — updating is the user's docker command to run"
        )

    api = _sources.all_source()
    assert 'add_get("/api/releases/controller"' in api, \
        "the controller release endpoint must be read-only (GET)"
    for verb in ("add_post", "add_put", "add_delete", "add_patch", "add_route"):
        assert f'{verb}("/api/releases/controller' not in api, \
            f"{verb} on /api/releases/controller would make the update actionable"


def test_controller_notes_come_from_the_tag_annotation():
    """
    controller-v* tags ship a GHCR image and no GitHub Release (CLAUDE.md,
    "Versioning / releases"), so the notes must be read from the annotated
    tag object. Reading them from the releases list would return the newest
    DEVICE firmware release instead — right shape, wrong product.
    """
    fn = _sources.def_source("fetch_controller")
    assert "GITHUB_TAGS_URL" in fn and "GITHUB_TAG_OBJECT_URL" in fn, \
        "controller notes must come from the tag annotation, not /releases"
    assert "GITHUB_API_URL" not in fn, \
        "that is the device firmware release feed, not the controller's"


def test_every_db_call_exists():
    """
    A typo'd db.<name> is invisible to pyflakes (it is a valid attribute
    expression) and raises AttributeError only on the request that uses it.
    That is the same shape as the NameError which stopped wake word
    fleet-wide on 2026-07-30: green CI, clean logs, broken at runtime.

    Written after db.get_global_config() — a function that has never existed —
    reached a live endpoint.
    """
    import ast
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent

    # Every module that imports em_db as `db`, not only em_api: a function
    # moved out of em_api keeps its db calls.
    used = {
        n.attr for path in _sources.MODULES for n in ast.walk(_sources.tree(path))
        if isinstance(n, ast.Attribute)
        and isinstance(n.value, ast.Name) and n.value.id == "db"
    }
    db_tree = ast.parse((root / "em_db.py").read_text())
    defined = {
        n.name for n in db_tree.body
        if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))
    } | {
        t.id for n in db_tree.body if isinstance(n, ast.Assign)
        for t in n.targets if isinstance(t, ast.Name)
    } | {
        # Annotated module constants, e.g. `MIGRATIONS: list[str] = [...]`.
        # Missing these produced a false positive on db.MIGRATIONS, which is
        # the failure mode that gets a guard disabled rather than fixed.
        n.target.id for n in db_tree.body
        if isinstance(n, ast.AnnAssign) and isinstance(n.target, ast.Name)
    }
    missing = sorted(used - defined)
    assert not missing, f"db.{{{', '.join(missing)}}} is called but em_db.py does not define it"


def test_wake_word_assets_reach_every_new_echo():
    """
    Every provisioned Echo carries the wake word runtime and models (Wil,
    2026-07-31): without them it advertises on-device wake word and cannot
    use it, the "I enabled it and nothing happened" the feature exists to
    remove.

    The emOS flow delivers them over WiFi, not through TWRP (Wil, 2026-11-15):
    em_reconcile.on_connect runs em_oww_sync.reconcile the first time the Echo
    connects, and until the files land it reports `degraded` with the reason.
    So the emOS wizard has no asset step, and the reconcile must keep one.

    The FireOS flow, reachable only by ?flow=fireos until it is removed, still
    pushes them itself and must auto-run that step: a button someone can leave
    unpressed is not mandatory.
    """
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent
    jsx = (root / "static" / "dashboard.jsx").read_text()

    emos = jsx[jsx.index("const _EMOS_STEPS = ["):]
    emos = emos[:emos.index("\n];")]
    assert "'install_oww'" not in emos, (
        "the emOS wizard pushes no wake word assets; the on-connect reconcile does")

    rec = (root / "em_reconcile.py").read_text()
    assert "em_oww_sync.reconcile(device_id, live)" in rec, (
        "with no wizard step, the on-connect reconcile is what delivers the "
        "wake word assets to a new Echo")

    if "const _WIZARD_STEPS = [" in jsx:
        auto_line = jsx[jsx.index("const autoSteps ="):]
        auto_line = auto_line[:auto_line.index("\n")]
        sets = re.findall(r"new Set\(\[([^\]]*)\]\)", auto_line)
        fireos_auto = {int(n) for n in re.findall(r"\b\d+\b", sets[-1])}
        steps = jsx[jsx.index("const _WIZARD_STEPS = ["):]
        steps = steps[:steps.index("\n];")]
        assert "'install_oww'" in steps, \
            "the wake word asset step is missing from the FireOS wizard"
        idx = steps.count("{ id:", 0, steps.index("'install_oww'")) - 1
        assert idx in fireos_auto, (
            f"FireOS step {idx} (install_oww) must auto-run — a step that "
            f"needs a click is one a user can skip")

    runner = jsx[jsx.index("async function runInstallOwwAssets"):]
    runner = runner[:runner.index("\n  async function ", 1)]
    assert "a.md5" in runner and "throw new Error" in runner, \
        "the push must verify md5 and fail loudly — a truncated file fails later at dlopen"


def test_turn_end_reports_real_media_state_not_a_hardcoded_idle():
    """
    Issue #53: "the esphome media player reports that it is idle even though
    the music continues to play on the echo."

    Every voice turn ended by asserting MediaPlayerState.IDLE regardless of
    what the media player was doing. The feed announces PLAYING exactly once,
    when the decoder starts, so this IDLE arrived afterwards and became HA's
    last word — the entity showed a play arrow over audible music, and nothing
    ever corrected it.

    _media_state_msg() exists for precisely this ("current media_player state
    as HA should see it — em_player truth") and was being bypassed.
    """
    from pathlib import Path
    src = (Path(__file__).resolve().parent.parent / "em_esphome.py").read_text()

    fn = src[src.index("        finally:\n            # Signal HA that the satellite has finished"):]
    fn = fn[:fn.index("self._turn_active    = False")]

    assert "self._media_state_msg()" in fn, \
        "the turn must report the real media state at the end"
    assert "state=MediaPlayerState.IDLE" not in fn, (
        "a hardcoded IDLE at turn end overwrites the feed's PLAYING and "
        "leaves HA showing idle over audible music"
    )


def test_no_unjustified_hardcoded_media_state():
    """
    Forbid the SHAPE, not just the instances.

    A hardcoded MediaPlayerState sent to HA asserts what the player is doing
    without asking em_player, so it is wrong whenever the guess is wrong — and
    it wins, because the feed announces PLAYING exactly once, at the start.

    This has now been the same bug twice: the turn-end IDLE (#53, "reports
    idle even though the music continues to play"), and then IDLE on every
    device volume report, which told Music Assistant the music had stopped
    while it was audibly playing. Fixing instances one at a time is how the
    second one survived the first fix, so this pins the rule.

    One remains legitimate: PLAYING, documented as optimistic — the feed
    pushes the authoritative state moments later. It covers the announce
    transition too, which used to send ANNOUNCING.

    ANNOUNCING is now FORBIDDEN rather than merely unused. It is a real
    protobuf value and the truthful one, and HA's esphome media_player has no
    mapping for it — `_STATES.from_esphome` raises `KeyError:
    <MediaPlayerState.ANNOUNCING: 4>` inside async_write_ha_state, on a path
    unrelated to the announcement's own result, so it surfaces only as "Task
    exception was never retrieved". Nothing in HA's UI says a word, which is
    why it survived.

    Anything else must go through _media_state_msg(), which reads em_player
    truth.
    """
    # Every module: a state message built outside em_esphome reaches HA too.
    src = _sources.all_source()

    code = "\n".join(
        l for l in src.splitlines() if not l.lstrip().startswith("#")
    )
    assert "MediaPlayerState.ANNOUNCING" not in code, (
        "HA cannot map ANNOUNCING — it raises KeyError in the entity state "
        "write on every announcement"
    )

    allowed = {"MediaPlayerState.PLAYING"}
    found = [
        line.strip()
        for line in src.splitlines()
        if "state=MediaPlayerState." in line
    ]
    offenders = [
        ln for ln in found
        if not any(a in ln for a in allowed)
    ]
    assert not offenders, (
        f"hardcoded media state(s) {offenders} — use _media_state_msg() so the "
        f"entity reflects what em_player is actually doing"
    )


def test_every_deliberate_cancel_also_flushes_the_speaker():
    """
    Cancelling a turn must stop the AUDIO, not just our end of it.

    cancel_event aborts the controller's feed. It cannot touch what is already
    on the device — up to ~5.5s sits in audioChanDepth — so without a
    speaker_flush the ring clears and the device carries on talking after you
    have visibly cancelled it. Reported 2026-08-01 for the action button,
    which was the one deliberate cancel missing it while mute and barge-in
    both had it.

    Forbidding the shape rather than fixing the instance: this is the second
    bug of exactly this kind today (the other was a hardcoded MediaPlayerState
    in one of three places), and fixing them one at a time is how the second
    one survived the first.
    """
    src = _sources.all_source()

    # Each deliberate cancel site, identified by its log line / guard, paired
    # with how far to look for the flush that must accompany it.
    sites = {
        "Dot button — cancelling voice turn": 900,
        "Muted during active turn": 900,
    }
    for marker, window in sites.items():
        i = src.find(marker)
        assert i != -1, f"cancel site {marker!r} not found — has it been renamed?"
        block = src[i:i + window]
        assert "cancel_event.set()" in block, f"{marker}: no cancel"
        assert "speaker_flush" in block, (
            f"{marker}: cancels the turn but never flushes the device speaker — "
            f"the response will keep playing after the turn is cancelled"
        )


def test_supervisor_log_path_matches_between_script_and_controller():
    """
    The supervisor writes its decisions to a persistent path and the
    controller reads them back from it. Two languages, one path — if they
    drift, the fetch silently returns nothing and a failed update stays
    unexplained, which is the exact failure this feature exists to remove.
    """
    from pathlib import Path
    root = Path(__file__).resolve().parent.parent

    script = (root / "device_payloads" / "start_server.sh").read_text()
    api = (root / "em_api.py").read_text()

    import re
    m = re.search(r"^SUP_LOG=(\S+)", script, re.M)
    assert m, "start_server.sh no longer defines SUP_LOG"
    script_path = m.group(1)

    m = re.search(r'^SUPERVISOR_LOG = "([^"]+)"', api, re.M)
    assert m, "em_api.py no longer defines SUPERVISOR_LOG"
    assert m.group(1) == script_path, (
        f"supervisor log path drifted: script writes {script_path}, "
        f"controller reads {m.group(1)}"
    )


def test_supervisor_log_is_persistent_and_bounded():
    """
    Two properties it cannot lose.

    PERSISTENT: under /data. /tmp is RAM-backed, so a log there is wiped by
    the reboot used to recover from the very failure it would explain.

    BOUNDED: these devices have ~350MB free and no operator. A crash-loop
    writing every few seconds must never be able to fill /data — so the trim
    happens BEFORE the append, not after.
    """
    from pathlib import Path
    import re
    script = (Path(__file__).resolve().parent.parent
              / "device_payloads" / "start_server.sh").read_text()

    m = re.search(r"^SUP_LOG=(\S+)", script, re.M)
    assert m.group(1).startswith("/data/"), \
        "the supervisor log must live on persistent storage, not /tmp"

    fn = script[script.index("sup_log() {"):]
    fn = fn[:fn.index("\n}")]
    trim = fn.index("SUP_MAX")
    append = fn.index('>> "$SUP_LOG"')
    assert trim < append, \
        "the size check must run before the append, or a crash-loop outruns it"


def test_a_failed_update_asks_for_the_supervisor_log():
    """
    The fetch cannot happen at failure time — the device is gone, which IS the
    problem. So every failure path must record that an explanation is owed,
    and the connect path must collect it.
    """
    from pathlib import Path
    api = (Path(__file__).resolve().parent.parent / "em_api.py").read_text()

    # The failure paths live in _run_update_locked, which is what awaits
    # _monitor_reconnect and decides what its result means. (_run_update is
    # now the queue wrapper in front of it.)
    monitor = _sources.def_source("em_ota._run_update_locked")
    assert monitor.count("supervisor_log_wanted.add") >= 2, (
        "both update-failure paths (auto-rollback and timeout) must request "
        "the supervisor log"
    )

    connect = api[api.index("async def notify_device_connected"):]
    connect = connect[:connect.index("\nasync def ", 1)]
    assert "_collect_supervisor_log" in connect, \
        "nothing collects the supervisor log when the device comes back"


def test_data_reconnect_grace_is_per_stream_not_per_frame():
    """
    A dropped data connection mid-stream should cost a pause, not the rest of
    the audio (#28, @kopiro — long read-aloud responses truncated by a brief
    Wi-Fi blip).

    The budget must be spent DOWN across the stream, never a fresh wait on
    each call. send_data runs once per audio period, so a per-frame wait means
    a device that is genuinely gone stalls every remaining frame in turn — a
    stream that should abort in seconds instead drains for hours holding the
    voice lock. That failure is worse than the truncation it replaces, which
    is why the shape is pinned rather than the constant.
    """
    src = _sources.all_source()

    fn = src[src.index("    async def send_data(self, data: bytes):"):]
    fn = fn[:fn.index("\n    async def ", 1)]

    assert "_data_grace_left -=" in fn, (
        "the reconnect grace must be spent down across the stream; a wait that "
        "does not decrement is a per-frame stall"
    )
    assert "_data_grace_left > 0" in fn, \
        "send_data must stop waiting once the stream's budget is exhausted"

    # Every path that streams audio has to arm it, or the budget is stale from
    # whatever ran last.
    for stream_fn in ("async def stream_speaker(self",
                      "async def stream_speaker_chunks(self"):
        body = src[src.index(stream_fn):]
        body = body[:body.index("\n    async def ", 1)]
        assert "begin_data_stream()" in body, \
            f"{stream_fn} does not arm the reconnect grace"


def test_support_bundle_attributes_metrics_to_a_device():
    """
    `db.get_device_metrics` builds its own result dicts and does NOT include
    the device, so the support handler must attach it. Without that, every
    device's hourly CPU, memory and RTT pool into one flat anonymous list —
    present in the bundle, useless for diagnosis, and wrong in the quiet way
    where the file still looks full of data. Shipped like that in #63.
    """
    body = _sources.def_source("_get_support_bundle")
    call = re.search(r"metrics \+= \[(.*?)\]\n", body, re.S)
    assert call, "could not find where the support bundle collects metrics"
    assert "device_id" in call.group(1), (
        "support bundle metrics rows must carry device_id — "
        "get_device_metrics does not return it"
    )


def test_support_bundle_redacts_account_names():
    """
    Account names reach the bundle through ordinary log prose ("Shell session
    opened by wil"), which no quote, URL or identifier rule matches. The
    handler must therefore pass the user table to em_support; the redaction
    itself is tested in test_support.py.
    """
    body = _sources.def_source("_get_support_bundle")
    assert "accounts=" in body and "get_all_users" in body, (
        "the support bundle must pass the real accounts to em_support — "
        "there is nothing in a log line to pattern-match them by"
    )
    assert '"role"' in body, (
        "accounts must carry the role: a name is replaced by <admin>, and a "
        "positional alias would be one-to-one with a real person"
    )


def test_the_music_feed_reads_its_lead_per_chunk():
    """
    A voice turn lowers the music feed's lead so the response gets the shared
    data plane (TURN_LEAD_S). That only works if the pacing loop reads the
    CURRENT lead each time round — capturing LEAD_S once, or referring to the
    module constant, silently restores the old behaviour and the fix becomes
    a no-op with every test still passing.
    """
    feed = _sources.def_source("em_player._feed")
    pacing = re.search(r"ahead = sent / BYTES_PER_SEC.*?await asyncio\.sleep\(([^)]*)\)",
                       feed, re.S)
    assert pacing, "could not find the feed's pacing sleep"
    window = feed[:pacing.end()]
    assert "self.lead_s" in window, (
        "the pacing loop must read self.lead_s, not the LEAD_S constant — "
        "otherwise lowering the lead for a voice turn does nothing"
    )


def _fn_body(src: str, name: str) -> str:
    """The source of the one top-level function `name` in `src`, exactly.

    It used to slice to the next `async def`, so it took in whatever came
    after, and grew when the next function moved to another module: a guard
    on _fetch_emos_payload passed on a check that lived in the function after
    it (#921)."""
    found = [n for n in ast.parse(src).body
             if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef))
             and n.name == name]
    assert len(found) == 1, f"{name}: {len(found)} top-level definitions"
    return ast.get_source_segment(src, found[0])


def _js_fn_body(src: str, name: str) -> str:
    """Slice one JavaScript function out of dashboard.jsx, by matching braces.

    Braces rather than the next declaration, because these are nested inside
    components at arbitrary indentation — there is no top-level boundary to cut
    at, the way _fn_body has for Python. Strings and comments are not parsed, so
    an unbalanced brace inside one would throw this off; none of the functions it
    is pointed at contain one, and a bad slice fails the caller's assertion
    rather than passing it.
    """
    for decl in (f"async function {name}(", f"function {name}("):
        if decl in src:
            start = src.index(decl)
            break
    else:
        raise AssertionError(f"no function {name} in the source")
    depth = 0
    for i in range(src.index("{", start), len(src)):
        if src[i] == "{":
            depth += 1
        elif src[i] == "}":
            depth -= 1
            if depth == 0:
                return src[start:i + 1]
    raise AssertionError(f"function {name} is never closed")


def test_firmware_transfer_is_verified_by_md5_not_by_an_exit_status():
    """
    TRANSFER_OK only ever proved that the decode pipeline and chmod exited 0 —
    not that the bytes on the device match the bytes we sent (#76).

    That matters because a corrupt binary and a genuinely broken one produce
    the SAME observable: three fast exits, a symlink flip, and a device back on
    its old version. Shipping an unverified binary therefore costs a reboot and
    a rollback to learn nothing at all.
    """
    fn  = _sources.def_source("stream_file")

    assert "hashlib.md5(data).hexdigest()" in fn, (
        "the transfer must hash what it actually sent — hashing anything else "
        "verifies the wrong thing"
    )
    assert ".part" in fn and "mv " in fn, (
        "bytes must land in .part and be renamed only once verified, so a bad "
        "transfer leaves the destination as it was"
    )
    # The rename must be conditional on the comparison, not merely nearby.
    assert re.search(r"case .*GOT.*in .*want.*mv ", fn, re.S), (
        "the rename must be guarded by the md5 comparison"
    )
    assert "rm -f" in fn, "a failed verification must remove the .part"

    # Anchored on the CALL, not the function body: the docstring explains why
    # require_verify is set, so a body-wide search passes on the prose alone
    # while the argument is gone (caught by reintroducing exactly that).
    slot = _sources.def_source("_stream_binary_to_slot")
    call = slot[slot.index("return await em_shell.stream_file"):]
    assert "require_verify=True" in call, (
        "firmware is the payload where an unverifiable transfer must fail "
        "rather than proceed — it is the one we are about to boot"
    )


def test_the_firmware_upload_leaves_the_event_loop():
    """One upload stalled the loop for the base64 encode and again for the send.

    The encode and the md5 are CPU on the whole binary, so they run in the
    executor. The heredoc send yields, because websockets' send does not
    while the buffer has room. Serialising uploads does not cover this: the
    stall was a single device.
    """
    fn = _sources.def_source("stream_file")
    assert "run_in_executor(None, _b64_lines, data)" in fn
    assert "_send_b64_lines" in fn
    md5 = fn.index("hashlib.md5(data).hexdigest()")
    window = fn[max(0, md5 - 180):md5]
    assert "run_in_executor" in window, (
        "the md5 of a firmware binary has to run off the event loop"
    )


def test_a_corrupt_binary_never_reaches_the_symlink_flip():
    """
    The real win of verifying is not the error message, it is the ordering:
    a mismatch must be caught while the device is still running fine, not
    after it has taken a reboot and a rollback to tell us the same thing.
    """
    src = (CONTROLLER / "em_ota.py").read_text()
    ota = src[src.index("_stream_binary_to_slot(live, binary"):]
    ota = ota[:ota.index("_monitor_reconnect")]

    guard = ota.index("if not ok:")
    flip  = ota.index("ln -sf")
    assert guard < flip, (
        "the transfer result must be checked BEFORE the symlink flip"
    )
    assert "return" in ota[guard:flip], (
        "a failed transfer must return, not fall through to the flip — "
        "otherwise verification changes the log message and nothing else"
    )


def test_ota_checks_free_space_before_writing_anything():
    """
    The OTA path had no space check at all, unlike the asset path.

    Two traps, both already paid for elsewhere: read the figure with
    parse_free_mb rather than an awk field index (busybox wraps a long
    filesystem name onto its own line, so $4 is the PERCENTAGE on these
    devices), and treat an unreadable df as "carry on" rather than as a full
    disk — refusing on an unparsed reading blocks updates on any device whose
    df we have not seen.
    """
    src = (CONTROLLER / "em_ota.py").read_text()
    ota = src[src.index("inactive_slot = "):src.index("_stream_binary_to_slot(live, binary")]

    assert "parse_free_mb" in ota, (
        "free space must be read with parse_free_mb, never an awk field index"
    )
    # Comments are stripped first: the trap is worth explaining in a comment,
    # and a test that reads its own warning as the bug is a test that can only
    # be silenced by deleting the explanation.
    code = "\n".join(l for l in ota.splitlines() if not l.lstrip().startswith("#"))
    assert "awk" not in code, "an awk field index reads the percentage on these devices"
    assert "free_mb is not None and free_mb <" in ota, (
        "an unknown reading must not be compared as if it were a number"
    )


def test_a_transfer_never_deletes_the_destination_before_sending():
    """
    For firmware the destination IS the rollback slot, so deleting it up front
    means a transfer that fails early leaves the device with a good active
    slot and an empty partner — and a later crash-loop flips the symlink onto
    nothing. Three Dots hit exactly that in #121, while being told the slot
    had been left untouched.

    The `.part` discipline only protects `dest` from a CORRUPT transfer. It
    cannot protect it from being removed before the transfer starts.
    """
    fn  = _sources.def_source("stream_file")
    code = "\n".join(l for l in fn.splitlines() if not l.lstrip().startswith("#"))

    assert "rm -f {dest}" not in code, (
        "deleting dest before sending destroys the rollback slot on any "
        "transfer that fails early"
    )
    # The .part cleanup on a bad md5 must survive — that one is load-bearing.
    assert "rm -f {landing}" in code or "rm -f {landing};" in code, (
        "a failed verification must still remove the .part"
    )


def test_a_failed_transfer_says_which_stage_it_failed_at():
    """
    One message covered five outcomes, and the two furthest apart are "the
    bytes arrived corrupt" and "no byte was ever sent". #121 was the second
    reported in the language of the first, and only the controller's own
    stdout could tell them apart — which is not something a user can produce
    mid-update.

    A device shell that answers nothing must NOT read as "no base64 decoder":
    one is a link problem worth retrying, the other is a property of the
    device that retrying cannot change.
    """
    src = (CONTROLLER / "em_shell.py").read_text()

    assert "class TransferResult" in src and "__bool__" in src, (
        "the result must stay truthy so `if not await ...` call sites keep "
        "their meaning"
    )

    fn = _sources.def_source("stream_file")
    for stage in ("shell", "decoder", "send", "verify", "corrupt"):
        assert f'_transfer_failed("{stage}"' in fn, (
            f"the {stage} failure must be distinguishable from the others"
        )

    assert "if DETECT_MARKER not in detect_buf" in fn, (
        "a silent shell must report as a link problem, not a missing decoder"
    )

    # The OTA message must carry the stage through rather than re-flattening it.
    api = (CONTROLLER / "em_ota.py").read_text()
    ota = api[api.index("_stream_binary_to_slot(live, binary"):]
    ota = ota[:ota.index("_monitor_reconnect")]
    assert "{ok}" in ota, (
        "the update failure message must name the stage the transfer reached"
    )
    # Comments stripped first, for the reason the free-space test gives: the
    # old wording is worth naming in a comment, and a test that reads its own
    # explanation as the bug can only be silenced by deleting the explanation.
    ota_code = "\n".join(l for l in ota.splitlines() if not l.lstrip().startswith("#"))
    assert "failed or did not verify" not in ota_code, (
        "the flattened message is what made #121 unreadable"
    )


def test_push_log_callers_do_not_also_persist():
    """
    `em_events.push_log` persists AND pushes. A caller that also calls
    `db.log_device` writes the line twice.

    That is not hypothetical: the device `log` handler did both, so every
    device log line landed twice about 6ms apart, and roughly half of
    `device_logs` was duplicates. It stayed invisible because a doubled log
    line looks like a device that logged twice.

    Two things it cost beyond the wasted rows. `em_support.thin_noise` keeps
    the newest three `[mem]` lines per device, so duplication halved the
    distinct readings a leak hunt gets from a bundle. And the redundant call
    was a synchronous SQLite write on the event loop, which
    `event_loop_lag_monitor` exists to catch.

    Checked by source shape because the alternative is importing
    em_controller, which the suite deliberately does not do.
    """
    for path in _sources.MODULES:
        name = path.name
        lines = _sources.source(path).splitlines()
        for i, line in enumerate(lines):
            if "em_events.push_log(" not in line or "async def" in line:
                continue
            # The persist would sit just above the push, in the same block.
            window = lines[max(0, i - 6):i]
            offenders = [w.strip() for w in window if "db.log_device(" in w]
            assert not offenders, (
                f"{name}:{i+1} calls em_events.push_log, which already persists, "
                f"but is preceded by {offenders[0]!r}. That writes the log "
                f"line twice. Drop the db.log_device call."
            )


# ── Ambient light status reaches a support bundle (#90) ──────────────────────
#
# Two users reported no light sensor and the bundle could not say why: the
# firmware knows whether the chip is absent or the driver simply has not
# bound, but writes that only to its own log, which the bundle does not
# collect and a reboot clears. Diagnosing it needed a shell session on their
# hardware. These pin the three links in the chain that fixes it, because
# each fails silently — a missing field just looks like an old device.

def test_register_handler_stores_ambient_light_status():
    """The controller must keep what the device reported at registration."""
    root = Path(__file__).resolve().parent.parent
    ctl = (root / "em_controller.py").read_text()
    assert 'device.ambient_light_status = msg.get("ambient_light_status")' in ctl, (
        "the register handler must store ambient_light_status off the register "
        "message — without it the reason is received and dropped"
    )


def test_bundle_live_state_carries_ambient_light_status():
    """And the support bundle must actually carry it.

    em_support takes live_state wholesale rather than through an allowlist, so
    the field has to be put there by em_api. A reason that never reaches a
    bundle leaves us exactly where #90 started.
    """
    body = _sources.def_source("_get_support_bundle")
    assert '"ambient_light_status":' in body, (
        "the support bundle's live_state must include ambient_light_status so "
        "bundles can answer why a device reports no light sensor"
    )


def test_ingress_login_passes_the_real_deployment_flag_and_peer_address():
    """
    The ingress login endpoint must hand em_ingressauth.decide the LIVE
    INGRESS_ONLY value and the LIVE peer address — not a literal.

    Hardcoding either turns the decision function into theatre: `True` makes
    the standalone container honour an attacker-supplied X-Remote-User-Id,
    which is an unauthenticated admin session on a dashboard that proxies a
    root shell to every device. The decision itself is tested in
    test_ingressauth.py; this pins that it is actually consulted with real
    inputs.
    """
    src = _sources.def_source("_post_ingress_login")
    call = re.search(
        r"em_ingressauth\.decide\((.*?)\)\s*\n", src, re.S)
    assert call, "_post_ingress_login no longer calls em_ingressauth.decide"
    args = call.group(1)

    assert "ingress_only=em_ingressauth.INGRESS_ONLY" in args, (
        "ingress_only must be em_ingressauth.INGRESS_ONLY, never a literal")
    # ...and that flag is the deployment's, read from the environment once.
    flag = re.search(r"^INGRESS_ONLY = (.*)$",
                     _sources.source(CONTROLLER / "em_ingressauth.py"), re.M)
    assert flag and "ECHOMUSE_HOME_ASSISTANT_INGRESS" in flag.group(1), (
        "INGRESS_ONLY must come from the add-on's environment")
    assert "remote=request.remote" in args, (
        "remote must be the live peer address, never a literal")
    for literal in ("ingress_only=True", "remote=em_ingressauth.INGRESS_GATEWAY_IP"):
        assert literal not in args, f"{literal} defeats the check entirely"


def test_ingress_login_is_the_only_reader_of_the_remote_user_headers():
    """
    X-Remote-User-* may be read in exactly one place. A second reader is a
    second chance to forget that the headers are only meaningful behind
    Supervisor's gateway — Supervisor strips client copies, nothing else does.
    """
    # Match the READ, not the mention — em_ingressauth names these headers in
    # prose explaining where they come from and why they can be trusted,
    # which is documentation rather than a second trust boundary.
    readers = []
    for path in CONTROLLER.glob("*.py"):
        text = path.read_text()
        if re.search(r'headers(?:\.get\(|\[)\s*["\']X-Remote-User', text):
            readers.append(path.name)
    assert readers == ["em_routes_auth.py"], (
        f"X-Remote-User headers read in {readers} — expected em_routes_auth.py only")


def test_addon_panel_stays_admin_only():
    """
    panel_admin gates the sidebar entry for a dashboard that proxies a root
    shell. It is Supervisor's default, pinned here so a future edit to
    config.yaml has to be deliberate.
    """
    cfg = (CONTROLLER / "config.yaml").read_text()
    assert re.search(r"^panel_admin:\s*true\s*$", cfg, re.M), (
        "config.yaml must set panel_admin: true explicitly")


def test_recordings_and_transcripts_are_admin_only():
    """
    Utterance audio and STT text are the most sensitive things the controller
    stores — recognisable speech from inside someone's home, and the reason
    saveUtterances defaults off.

    Under the add-on every Home Assistant user in the household can reach the
    dashboard (HA's ingress view sets requires_auth=False and panel_admin only
    hides the sidebar entry), so "read-only" stopped being a synonym for
    "someone the operator trusts with the recordings".

    Enforced server-side, not in the dashboard: /api/devices/{id}/turns is a
    plain GET with a session token, so a UI-only rule protects nothing from
    anyone who opens the network tab.
    """
    _, audio = _sources.find_def("_get_turn_audio")
    assert [ast.unparse(d) for d in audio.decorator_list] == ["auth.require_admin"], (
        "the utterance audio route must be admin-only")

    turns = _sources.def_source("_get_device_turns")
    assert "_redact_turns_for" in turns, (
        "_get_device_turns must strip transcripts for non-admin sessions")

    redact = _sources.def_source("_redact_turns_for")
    assert '"stt_text"' in redact, (
        "_redact_turns_for must remove stt_text")


def test_role_changes_refuse_to_strand_the_install():
    """
    PATCH /api/users/{id} must refuse to demote the last admin. On the
    standalone container local accounts are the only auth, so an install with
    no admin has no way back in — and the endpoint that creates that state is
    the one an admin reaches for while tidying up.

    """
    body = _strip_prose(_sources.def_source("_patch_user"))

    assert "admin_count" in body, "must count admins before demoting one"
    assert "last_admin" in body, "must refuse to remove the final admin"



def test_addon_options_are_wired_end_to_end():
    """
    An add-on option needs four separate things to work: a default in
    `options`, a type in `schema`, a translation, and a line in em_start.py's
    OPTION_ENV_VARS. Miss one and it fails a different way each time, none of
    them loud:

      - no `schema` entry — Supervisor rejects the whole options block
      - no translation      — the raw key renders as the field label
      - no OPTION_ENV_VARS  — the setting is accepted, displayed, stored, and
                              then ignored; em_start warns to the add-on log
                              and starts anyway, which is the right call for
                              boot resilience and means nobody sees it

    The reverse direction matters too: an OPTION_ENV_VARS entry with no
    option is a mapping for a setting Supervisor will never send.

    Added with the `debug` option (2026-08-16). DEBUG had no add-on option at
    all, so controller debug logging — the first thing support asks for — was
    reachable on the container and not on the add-on.
    """
    import yaml

    config = yaml.safe_load((CONTROLLER / "config.yaml").read_text())
    translations = yaml.safe_load(
        (CONTROLLER / "translations/en.yaml").read_text())

    options = set(config["options"])
    schema = set(config["schema"])
    translated = set(translations["configuration"])

    start = (CONTROLLER / "em_start.py").read_text()
    block = re.search(r"OPTION_ENV_VARS\s*=\s*\{(.*?)\}", start, re.S)
    assert block, "em_start.py no longer defines OPTION_ENV_VARS"
    mapped = set(re.findall(r'"(\w+)"\s*:', block.group(1)))

    assert not options - schema, \
        f"options with no schema entry: {sorted(options - schema)}"
    assert not schema - options, \
        f"schema entries with no default: {sorted(schema - options)}"
    assert not options - translated, \
        f"options with no translation: {sorted(options - translated)}"
    assert not options - mapped, (
        f"options not in em_start.py's OPTION_ENV_VARS: "
        f"{sorted(options - mapped)} — Supervisor would accept and store "
        f"these and the controller would never see them")
    assert not mapped - options, (
        f"OPTION_ENV_VARS entries with no add-on option: "
        f"{sorted(mapped - options)}")


# The .env.example variables that deliberately have no add-on option, each
# carrying its reason. A bare list of names would rot the same way the option
# table did — a variable nobody can account for looks exactly like one nobody
# wanted, and the audit runs once.
FIXED_IN_THE_ADDON = {
    # config.yaml's `environment:` block pins this to /data/…, the add-on's own
    # persistent storage. A user option could point the database anywhere,
    # including somewhere that does not survive a restart.
    "DB_PATH": "pinned to /data in config.yaml's environment: block",
    # Must equal config.yaml's ingress_port (8768): Supervisor proxies the
    # dashboard to that port, so any other value leaves ingress with nothing
    # to forward to.
    "API_PORT": "must equal config.yaml's ingress_port or ingress breaks",
    # Home Assistant ingress is how the add-on signs people in: Supervisor has
    # already authenticated them. OpenID Connect is for the standalone
    # container, which has only local passwords otherwise, and it has not been
    # exercised under the add-on.
    "OIDC_ISSUER": "the add-on signs in through HA ingress; SSO is container-only",
}


def _env_example_vars() -> set[str]:
    """
    Every variable .env.example actually DEFINES. The file carries commented
    examples too (`EM_EXTRA_CA_CERT=/certs/internal-ca.crt` in a block
    describing docker-compose), and a commented line is not a variable the
    controller offers.
    """
    defined = set()
    for line in (CONTROLLER / ".env.example").read_text().splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        name, sep, _value = line.partition("=")
        if sep and re.fullmatch(r"[A-Z][A-Z0-9_]*", name):
            defined.add(name)
    return defined


def test_every_env_var_reaches_the_addon_or_states_why_not():
    """
    The other half of test_addon_options_are_wired_end_to_end, which starts
    from config.yaml and so cannot see a variable that never became an option.
    This starts from .env.example — the list of settings a container user can
    change — and demands each one be reachable under the add-on or carry a
    stated reason it is fixed there.

    The audit this replaces was a reading of CLAUDE.md, and it is exactly the
    kind of check that rots: a missing option is invisible, because a setting
    nobody wanted and a setting nobody added look the same from the outside.
    SERVER_TLS_PORT sat that way for the life of the add-on: 8770 is the wss
    port, it is advertised to devices, and no add-on user could move it or see
    it was taken (#163).
    """
    start = (CONTROLLER / "em_start.py").read_text()
    block = re.search(r"OPTION_ENV_VARS\s*=\s*\{(.*?)\}", start, re.S)
    assert block, "em_start.py no longer defines OPTION_ENV_VARS"
    pairs = dict(re.findall(r'"(\w+)"\s*:\s*"(\w+)"', block.group(1)))

    # The inversion, and the reason this is not a one-liner: .env.example
    # names the ENV VAR while OPTION_ENV_VARS maps OPTION -> ENV VAR, so it is
    # the VALUES that answer "can an add-on user set this". Reading the keys
    # instead would see `server_tls_port`, report SERVER_TLS_PORT as
    # unreachable, and be silenced by listing it as fixed — the vacuous pass.
    reachable = set(pairs.values())
    defined = _env_example_vars()

    unreachable = defined - reachable - set(FIXED_IN_THE_ADDON)
    assert not unreachable, (
        f".env.example variables with no add-on option: "
        f"{sorted(unreachable)} — settable on the standalone container and "
        f"unreachable under the add-on, which is the divergence #163 was "
        f"about. Add an option (options + schema + translations/en.yaml + "
        f"em_start.py's OPTION_ENV_VARS) or a reason in FIXED_IN_THE_ADDON.")

    # The other direction, and the one OPTION_ENV_VARS' own keys cannot catch:
    # an option mapped to an env var em_controller never reads is accepted,
    # stored and displayed, and does nothing. That is the same quiet failure
    # as a missing option, from the far end of the table.
    unreadable = reachable - defined
    assert not unreadable, (
        f"OPTION_ENV_VARS values that .env.example does not define: "
        f"{sorted(unreadable)} — em_controller.py reads no such env var, so "
        f"the option would be stored and ignored")

    for name, reason in FIXED_IN_THE_ADDON.items():
        assert len(reason.split()) >= 4, (
            f"FIXED_IN_THE_ADDON[{name!r}] needs a reason a reader can act "
            f"on, not a placeholder")
        assert name in defined, (
            f"FIXED_IN_THE_ADDON lists {name}, which .env.example no longer "
            f"defines — either the exclusion is stale or the file changed and "
            f"this one needs re-deciding")


def test_debug_env_var_is_not_truthy_for_zero():
    """
    em_start.py renders a false bool option as the STRING "0", and every
    non-empty string is truthy in Python. So a bare
    `if os.environ.get("DEBUG")` puts every add-on install at DEBUG level
    with the toggle showing off — the failure being verbose logs nobody
    asked for, on the deployment least able to rotate them.

    Pinned rather than assumed because the original line read exactly that
    way, and the same shape is the obvious thing to write for the next
    bool env var.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    assert not re.search(r'if\s+os\.environ\.get\(\s*"DEBUG"\s*\)\s*else', src), (
        "DEBUG is being read as a bare truthiness test — the string \"0\" "
        "that em_start.py writes for a false option is truthy")

    match = re.search(r'^DEBUG\s*=\s*(.+)$', src, re.M)
    assert match, "em_controller.py no longer defines a DEBUG flag"
    assert '"0"' in match.group(1) and '"1"' in match.group(1), (
        "DEBUG must default to \"0\" and test for \"1\", the convention "
        "REQUIRE_DEVICE_TLS already uses")
def test_wake_word_phrase_is_sent_and_matches_what_we_advertise():
    """
    Home Assistant's voice satellite setup arms an interceptor for the next
    wake word and reads `wake_word_phrase` off the pipeline start. On None it
    raises AssistSatelliteError("No wake word phrase provided") and ends the
    run in milliseconds — so every voice turn worked while the one flow that
    asks a device to prove it heard a wake word could never complete, and the
    only way past was Skip (confirmed on hardware 2026-08-16).

    HA then matches that phrase against the STATE of its wake-word select
    entity, whose options are the display names we advertise
    (esphome/assist_satellite.py `ww_state.state == wake_word_phrase`). So the
    phrase and the advertised name must come from ONE function or they drift
    apart and HA silently matches neither.

    Source-shape assertions: this suite does not import em_esphome, which
    needs aiohttp and the protobufs.
    """
    src = (CONTROLLER / "em_esphome.py").read_text()

    start = re.search(r"api_pb2\.VoiceAssistantRequest\((.*?)\)\)", src, re.S)
    assert start, "the pipeline-start VoiceAssistantRequest was not found"
    assert "wake_word_phrase" in start.group(1), (
        "VoiceAssistantRequest must carry wake_word_phrase — without it HA "
        "refuses the run and the satellite setup dialog never advances")

    advertised = re.search(r"api_pb2\.VoiceAssistantWakeWord\((.*?)\)", src, re.S)
    assert advertised, "VoiceAssistantWakeWord advertisement not found"
    assert "self.oww_model_info.name" in advertised.group(1), (
        "the advertised wake_word must come from the connection metadata, "
        "the same source as the phrase we send")

    assert 'satellite.oww_model_info.name' in src, (
        "the phrase must use the same connection metadata — a second spelling "
        "is how it drifts from what we advertised")


def test_button_turns_claim_no_wake_word():
    """
    A button turn has no wake word, and saying otherwise tells HA something
    untrue about how the turn started — it would also satisfy a setup-flow
    interceptor with a wake word nobody spoke. aioesphomeapi maps "" back to
    None, so an empty string is the protocol's way to say "none".
    """
    src = (CONTROLLER / "em_esphome.py").read_text()
    gate = re.search(r'wake_word_phrase\s*=\s*\((.*?)else ""', src, re.S)
    assert gate, "the wake_word_phrase gate was not found"
    assert 'trigger_label.startswith("wakeword")' in gate.group(1), (
        "the phrase must be gated on the trigger being a wake word, so button "
        "turns send \"\"")


def test_a_run_ha_never_started_ends_the_turn():
    """
    Home Assistant's satellite setup intercepts a wake word by emitting
    RUN_END and returning, without ever starting a pipeline. The controller
    held the microphone anyway until its own timers expired — measured at
    20.0s (streaming hard cap) and 5.2s (no-speech window) — while HA had
    re-armed for the next wake word 18ms after ending the first. That is why
    the setup flow's second "say it again" step landed on a device still
    listening for the first.

    The discriminator is RUN_START, not timing. Measured on hardware, a
    genuine run is RUN_START (2ms before STT_START) … RUN_END (last, after
    TTS_END); an interception is RUN_END alone. So a RUN_END with no
    RUN_START cannot be the premature/duplicate RUN_END the other branch
    exists for, because that one arrives MID-turn and a mid-turn RUN_END
    follows the RUN_START that opened it.

    Also: the outcome is `pipeline_refused`, not `no_speech`. The audio was
    captured and streamed into a run that had already closed, and the outcome
    is persisted — so `no_speech` would put every HA-side refusal into the
    activity stats as a silent user.
    """
    src = (CONTROLLER / "em_esphome.py").read_text()

    assert "VOICE_ASSISTANT_RUN_START" in src, (
        "RUN_START must be handled — its absence is what identifies a "
        "RUN_END that HA emitted without running a pipeline")
    assert "_run_started" in src and "_ha_never_started" in src, \
        "no state tracks whether HA ever started the run it just ended"
    assert '"pipeline_refused"' in src, \
        "an HA run that never started must not be recorded as no_speech"

    handler = re.search(
        r"VOICE_ASSISTANT_RUN_END:(.*?)elif event_type", src, re.S)
    assert handler, "RUN_END handler not found"
    body = handler.group(1)

    assert "if not self._run_started:" in body, (
        "RUN_END must check whether a RUN_START was ever seen before "
        "treating itself as terminal")

    # The premature/duplicate branch must stay gated on INTENT_END — acting
    # on a mid-turn RUN_END would cut genuine turns short.
    premature = body.split("if not self._run_started:")[1]
    assert "self._intent_ended or self._turn_cancelled" in premature, (
        "a RUN_END that DID follow a RUN_START must stay non-terminal until "
        "INTENT_END — this is the guard against cutting genuine turns")


def test_entity_names_do_not_repeat_the_device_label():
    """
    Home Assistant sets `_attr_has_entity_name = True` for every esphome
    entity and composes "<device name> <entity name>" itself. Our device name
    is already "<label> Voice Assistant", so putting the label in the entity
    name too renders it twice:

        'EA Test Device 01 Voice Assistant EA Test Device 01 Ambient Light'
        'Lounge Voice Assistant Lounge'

    Observed on every device and every entity (2026-08-16). em_ble_proxy had
    it right all along with a bare "BLE advertisements", which is what makes
    this a slip rather than a misunderstanding.

    An empty name is HA's convention for the device's primary entity —
    `self._attr_name = static_info.name or None` in esphome/entity.py — and
    renders as the device name alone, so the media player is deliberately
    "" rather than a label.
    """
    src = (CONTROLLER / "em_esphome.py").read_text()

    block = re.search(r"ListEntitiesMediaPlayerResponse\((.*?)ListEntitiesDoneResponse",
                      src, re.S)
    assert block, "the ListEntities block was not found"
    body = block.group(1)

    assert "self.label" not in body, (
        "an entity name must not include the device label — HA already "
        "prefixes the device name, so it renders twice")
    assert 'name=""' in body, \
        "the media player should take the device's own name"


def test_asset_sync_does_not_shadow_its_accumulator():
    """
    em_oww_sync._sync_locked keeps a `pushed` list of installed asset names. Assigning
    the per-file transfer result to that same name shadowed the list on the
    FIRST file, so the append at the end of the loop raised
    AttributeError: 'TransferResult' object has no attribute 'append'
    and on-device wake word assets could not be installed at all.

    It reached a release because TransferResult is deliberately truthy-
    compatible so existing `if not …` call sites keep working — which is
    exactly why the one call site that treated the result as a list was the
    only thing that broke, and nothing else complained.

    Found on hardware 2026-08-16: a device reporting "classifier model not
    installed" while the dashboard offered to send it and returned 500.
    """
    body = _sources.def_source("em_oww_sync._sync_locked")

    assert "pushed = []" in body, "the accumulator is gone"
    assert "pushed.append(" in body, "nothing accumulates installed names"
    assert not re.search(r"pushed\s*=\s*await\s+(em_shell\.)?stream_file", body), (
        "the transfer result must not be assigned to `pushed` — that shadows "
        "the accumulator and the append raises AttributeError")


def test_a_new_wake_word_is_installed_before_the_device_is_told_about_it():
    """
    A device cannot score a wake word whose classifier it does not have, and
    under owwOnDevice=on the controller has stood down — so telling it to use
    a model it lacks produced a device with NO wake word: nothing fired,
    nothing warned, the dashboard reported it healthy (#191).

    The first fix stood the device down to controller-side scoring while the
    model installed. That works, and it silently overrides a setting the user
    chose — a posture change they did not ask for and cannot see. Holding the
    key back instead means the device keeps listening for its CURRENT wake
    word, on-device, throughout, and simply stays there if the install fails.

    The hold-back is invisible at the call site: the config push looks
    ordinary, and the whole guard is that one key was swapped out first.
    """
    body = _sources.def_source("apply_live_config")

    hold = body.find("em_oww_sync.hold_back_model(live, effective)")
    push = body.find('send_control({"type": "config"')
    assert hold != -1, "the new model is no longer held back"
    assert push != -1, "the config push is gone"
    assert hold < push, (
        "the model must be held back BEFORE the config is pushed, or the "
        "device is told to use a model it does not have"
    )
    assert "em_oww_sync.install_then_switch" in body, "nothing installs the pending model"


def test_only_devices_that_score_locally_are_held_back():
    """
    With owwOnDevice=off the controller does the scoring and the file on the
    device is irrelevant — holding the change back would delay it for no
    reason. That is the common case and it stays instant.

    Both the old and the new mode are consulted: enabling on-device scoring in
    the same save that changes the wake word must not slip through on the
    strength of the old mode being "off".
    """
    body = _sources.def_source("hold_back_model")

    assert "oww_shadow_capable" in body, (
        "a device that cannot score locally must not be held back"
    )
    assert body.count("MODE_OFF") >= 2, (
        "both the current and the incoming mode must be consulted"
    )
    assert 'effective.get("owwOnDevice"' in body, (
        "the incoming mode is not read — a save that turns on-device scoring "
        "on while changing the wake word would slip through"
    )


def test_a_failed_install_leaves_the_device_on_its_old_wake_word():
    """
    The failure direction that matters. Switching anyway is what produced the
    deaf device; standing the device down instead overrides the user's choice.
    Staying put means the device keeps answering, on a wake word it can hear.
    """
    body = _sources.def_source("install_then_switch") + "\n"

    # The failure BRANCH itself, not the span up to the switch — that span
    # contains other returns, which is how the first version of this test
    # passed against a branch that fell straight through.
    branch = re.search(r'\n    if not result\.get\("ok"\):\n(.*?)\n    (?=\S)',
                       body, re.S)
    assert branch, "the failure branch is gone"
    assert re.search(r"^        return\s*$", branch.group(1), re.M), (
        "a failed install must return, not fall through into switching the "
        "device onto a model it does not have"
    )



def test_an_announcement_clears_the_cancel_flag_before_playing():
    """
    cancel_event is set by a cancel — a button press during a turn, a mute —
    and was ONLY ever cleared when the next VOICE TURN started. Nothing in the
    announcement path cleared it, and _run_post_turn_playback checks it, so a
    cancelled turn silently killed every subsequent announcement until a turn
    happened to run.

    Measured on Test Device 01, 2026-08-17: a turn cancelled at 12:02:32 left
    seven announcements over the next three minutes logging "Cancelled during
    playback" and playing nothing. Adding a second device made it look like a
    routing bug — that device played fine, because its own flag was clear.

    An announcement is a new action; nothing that set the flag earlier has any
    claim on it.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    fn = re.search(r"async def _standalone_play\(.*?\n(?=        async def )",
                   src, re.S)
    assert fn, "_standalone_play not found"
    body = fn.group(0)

    # The literal calls, not the prose: this function's comments name
    # _run_post_turn_playback before either call happens.
    clear = body.find("_d.cancel_event.clear()")
    play = body.find("await em_playback.run_post_turn_playback(")
    assert clear != -1, (
        "an announcement no longer clears cancel_event — a cancelled turn "
        "will silently kill every announcement that follows it"
    )
    assert clear < play, "the flag must be cleared BEFORE the audio is played"


def test_an_announcement_reports_whether_it_actually_played():
    """
    The reply to HA carries one fact — did the user hear it. Something that
    cancels mid-playback means they did not, and `return True` regardless
    would make the reply decorative.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    fn = re.search(r"async def _standalone_play\(.*?\n(?=        async def )",
                   src, re.S)
    body = fn.group(0)
    assert "-> bool" in body, "_standalone_play must report whether it played"
    assert re.search(r"return not .*cancel_event\.is_set\(\)", body), (
        "the return value must reflect whether playback was cancelled"
    )


def test_the_speaking_flag_and_its_dashboard_push_cannot_drift():
    """
    The dashboard renders `speaking` above `thinking` and push_device_state
    has always carried it — but nothing pushed the transition. The only pushes
    were at listening, thinking and turn end, so a turn read
    listening -> thinking -> idle and never showed Speaking at all. It appeared
    only when the dashboard's 5s poll of /api/devices happened to land
    mid-playback, which for a ~2s response it usually did not.

    Setting the flag and telling anyone about it are now one operation, so a
    third streaming path cannot reintroduce the gap by doing only the first.
    """
    src = _sources.all_source()

    setter = re.search(r"async def _set_speaking\(.*?\n(?=    async def |    def )",
                       src, re.S)
    assert setter, "_set_speaking not found"
    assert "push_device_state(self)" in setter.group(0), (
        "the setter must push — that is the whole reason it exists"
    )

    # Every other write is a bug. __init__'s default and the setter's own
    # assignment are the two legitimate ones.
    writes = re.findall(r"self\.speaking\s*=\s*(?!=)", src)
    assert len(writes) == 2, (
        f"expected 2 assignments to self.speaking (the __init__ default and "
        f"the setter), found {len(writes)} — a streaming path is setting the "
        f"flag without pushing it"
    )


def test_speaking_clears_on_device_confirmation_not_on_the_socket_write():
    """
    The stream task returns when the last byte reaches the socket, which
    completes near-instantly however slow the link is — the device still has
    its whole buffer to play. Clearing the flag there dropped the tile out of
    Speaking seconds early, and because `thinking` was still set it fell BACK
    to Thinking mid-response before finally going idle.

    Exactly the mistake the LED ring made until 2026-07-24, in the same file.
    The playback functions wait on the device's playback_stats; they are the
    only things that know the speaker has stopped.
    """
    src = _sources.all_source()

    for fn_name in ("stream_speaker", "stream_speaker_chunks"):
        fn = re.search(rf"async def {fn_name}\(.*?\n(?=    async def |    def )",
                       src, re.S)
        assert fn, f"{fn_name} not found"
        assert "_set_speaking(False)" not in fn.group(0), (
            f"{fn_name} clears speaking when the socket write finishes, not "
            f"when the audio does"
        )

    for fn_name in ("run_post_turn_playback", "run_streaming_post_turn_playback"):
        fn = _sources.def_source(fn_name)
        assert "_set_speaking(False)" in fn, (
            f"{fn_name} waits for the device's playback_stats and must be what "
            f"clears speaking"
        )


def test_speaking_and_thinking_are_mutually_exclusive():
    """
    Both flags reach the dashboard and `speaking` outranks `thinking`, so a
    stale `thinking` is invisible until speaking clears — and then the tile
    reads as if the device started thinking again mid-response.
    """
    src = _sources.all_source()
    setter = re.search(r"async def _set_speaking\(.*?\n(?=    async def |    def )",
                       src, re.S).group(0)
    assert "self.thinking = False" in setter, (
        "starting to speak must clear thinking, or the tile falls back to "
        "Thinking when speaking ends"
    )


def test_the_speaking_push_cannot_fail_a_speaker_stream():
    """
    One caller is stream_speaker's finally, which is also reached when
    barge-in cancels the task mid-send. A push that cannot complete there must
    not take the stream down with it — turn end pushes the same state moments
    later. The flag assignment is synchronous and happens either way.
    """
    src = _sources.all_source()
    setter = re.search(r"async def _set_speaking\(.*?\n(?=    async def |    def )",
                       src, re.S).group(0)
    assign = setter.find("self.speaking = value")
    push = setter.find("push_device_state(self)")
    assert assign < push, "the flag must be set before the push is attempted"
    assert "except BaseException" in setter, (
        "a bare `except Exception` does not catch the CancelledError this sees "
        "during barge-in"
    )


# ── The wake listener must not be able to die quietly ─────────────────────────
#
# Source-shape tests, because the suite cannot import em_controller — which is
# precisely why this had no coverage. On 2026-08-20 a device went deaf with no
# error line and stayed that way until the add-on was restarted: the listener
# is started with create_task and catches only CancelledError, so any other
# exception ends it, and the connection handler holding a reference means
# asyncio never even logs "Task exception was never retrieved". The device
# meanwhile scores wake words and reports them into a dead loop, so it looks
# healthy from every side.

def test_the_wake_listener_is_started_through_its_supervisor():
    """
    A bare create_task(wake_word_listener(...)) is the bug. The whole guard is
    that the call site goes through the supervisor, and nothing else enforces
    that.
    """
    src = _sources.all_source()
    # The supervisor's OWN create_task is the one legitimate use, so check
    # everywhere else. Splitting on the def keeps this honest if the helper
    # moves.
    start = src.index("def supervise_wake_listener")
    end = src.index("async def wake_word_listener")
    outside = src[:start] + src[end:]
    assert "create_task(wake_word_listener(" not in outside, (
        "wake_word_listener started with a bare create_task outside its "
        "supervisor — an exception would end it silently and nothing would "
        "restart it. Use em_wake_listen.supervise_wake_listener()."
    )
    assert "em_wake_listen.supervise_wake_listener(device)" in outside


def test_the_supervisor_attaches_a_done_callback():
    """Without one the task ends and no code ever learns that it did."""
    body = _sources.def_source("supervise_wake_listener")
    assert "add_done_callback" in body
    # A restart that ignores cancellation would fight ordinary teardown.
    assert "cancelled()" in body
    # It must say so — silent recovery hides a recurring fault.
    assert "log.error" in body


def test_teardown_cancels_the_live_listener_not_a_stale_handle():
    """
    A supervised restart replaces the task object, so cancelling the variable
    captured at connect time would leave the live listener running against a
    closed connection.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    assert "(device.oww_task or oww_task).cancel()" in src


def test_a_stuck_pause_can_be_recovered():
    """
    The other silent-deafness path. While oww_paused is set the wake loop
    routes every frame away and the no-frames watchdog stands down, so a flag
    that is never cleared is deafness with nothing to end it.

    Recovery is gated on voice_lock being free as well as time, because a long
    turn is legitimate — the spinner TTL alone runs to 135s — and only the
    combination is impossible.
    """
    src = (CONTROLLER / "em_wake_listen.py").read_text()
    assert "OWW_PAUSE_STUCK_S" in src
    assert "oww_paused_since" in src
    stuck = src[src.index("oww_paused stuck for") - 2000:
                src.index("oww_paused stuck for") + 500]
    assert "voice_lock.locked()" in stuck, (
        "the stuck-pause recovery must check that no turn holds the lock — "
        "time alone would cut a long but healthy turn"
    )


def test_deleting_a_device_bounces_its_link():
    """
    Link auth is decided ONCE, at register time, so deleting a device's row
    does nothing to the socket it is already on: it disappears from the
    dashboard and carries on serving turns, and only comes back as pending
    after something else drops the link — a reboot, a controller restart, a
    WiFi blip. From the front that reads as a delete that did not happen.

    The bounce must come AFTER the row is gone. The device redials in 5s
    (`control.go` Run), and a close issued first races that redial against
    the delete — it re-registers into the row being deleted and survives.
    """
    fn  = _sources.def_source("_delete_device")
    # Comments stripped: this one explains the ordering it is pinning, and a
    # test that reads its own explanation as the code can be satisfied by
    # prose alone.
    code = "\n".join(l for l in fn.splitlines() if not l.lstrip().startswith("#"))

    assert "_disconnect_device(device_id)" in code, (
        "a deleted device keeps running on its existing connection unless the "
        "control plane is closed"
    )
    assert code.index("db.delete_device") < code.index("_disconnect_device"), (
        "the row must be gone before the device is told to redial, or it "
        "re-registers into the row being deleted"
    )


def test_deleting_a_device_drops_its_satellite():
    """
    `device_disconnected` keeps the DeviceESPhomeServer across a disconnect on
    purpose — the port belongs to that device for good. So a delete that does
    not remove it leaves the old port sitting in `_servers`, and a re-added
    device meets it in `device_connected`, returns early on "already
    listening", and never reaches assign_esphome_port: it keeps the port it
    was being deleted to move OFF, under the previous row's label and MAC,
    while its new row reads esphome_api_port NULL and the dashboard shows no
    port at all.

    The BT proxy already had this (`em_ble_proxy.reconcile`); the satellite
    did not.
    """
    fn  = _sources.def_source("_delete_device")
    code = "\n".join(l for l in fn.splitlines() if not l.lstrip().startswith("#"))

    assert "em_esphome.device_deleted(device_id)" in code, (
        "a deleted device's satellite must be dropped, or its port outlives "
        "the row and the next registration inherits it"
    )

    esp = (CONTROLLER / "em_esphome.py").read_text()
    body = _fn_body(esp, "device_deleted")
    assert "_servers.pop(device_id" in body, (
        "stopping the listener is not enough — the registry entry is what "
        "device_connected finds and reuses"
    )


# ── The ring must say something when there is nothing to talk to ──────────────
#
# Source-shape, because the suite cannot import em_controller. A turn with no
# HA behind it ends in milliseconds, so without a cue the ring lights and
# clears too fast to register and the device reads as broken at exactly the
# moment it is working — the same failure ack_anim was added for, and the one
# the ESPHome port-collision incident presented as ("the wake word stopped
# working", while every part of it worked).

def test_a_dropped_turn_surfaces_its_outcome_to_the_ring():
    """
    `last_turn_outcome` is what `_leds_turn_end` reads. A completed turn sets
    it; a turn that never started has to as well, or the cleanup finds None
    and blacks the ring with no signal at all.
    """
    fn  = _sources.def_source("em_turn_record.record_dropped_turn")
    assert "device.last_turn_outcome" in fn, (
        "a turn dropped for no HA must tell the ring cleanup why, or the "
        "user gets a ring that flashes and clears"
    )


def test_a_device_with_no_ha_stands_down_before_it_can_claim():
    """
    Detection order is a PROXIMITY proxy: the nearest Echo crosses threshold
    first whether or not HA has ever dialled its satellite port. So an
    unlinked device must stand down before `_claim_wake`, or it wins
    on nearness, silences the device that could have answered, and then dies
    no_ha — nothing answers, and the one that was ready is the one that went
    dark.

    Source-shape because the suite cannot import em_controller, and the
    ordering is the whole guard: a check placed after the claim would leave
    the claim taken.
    """
    src = (CONTROLLER / "em_wake_listen.py").read_text()
    body = src[src.index("async def wake_word_listener"):]
    serves = body.index("can_serve_turn")
    claim  = body.index("await em_wake_claim.claim_wake(")
    assert serves < claim, (
        "the capability check must come BEFORE the arbitration claim — "
        "after it, the unlinked device has already taken the window"
    )
    guard = body[serves:claim]
    assert "if serves and" in guard, (
        "the claim itself must be gated on it, not merely preceded by it"
    )


def test_the_button_path_stands_down_the_same_way():
    """
    The button is what someone reaches for when the wake word appeared to do
    nothing, so answering it with silence is the worst version of this bug.
    """
    src = _sources.all_source()
    assert src.count("esphome.can_serve_turn") >= 2, (
        "both the wake path and the button path must ask; a turn that cannot "
        "reach HA should never hold the voice lock"
    )


def test_the_no_ha_cue_does_not_depend_on_another_device_losing():
    """
    The cue reports the DEVICE's state, not a turn's outcome — it says the
    wake word works and the controller is here and HA is not. Firing it only
    when no other Echo took the utterance would make it disappear exactly on
    the multi-device fleets where the confusion is worst.
    """
    src = (CONTROLLER / "em_wake_listen.py").read_text()
    body = src[src.index("async def wake_word_listener"):]
    stand = body.index("if not serves:")
    tail  = body[stand:stand + 2000]
    assert "em_leds.leds_turn_end(device)" in tail, "no cue on the stand-down path"
    assert "record_dropped_wake" in tail, (
        "the wake must still reach the activity history, or an HA outage is "
        "indistinguishable from a device that heard nothing"
    )


def test_a_barge_that_stands_down_for_no_ha_leaves_the_same_trace_as_a_wake():
    """
    #417. `barge_ceded` covered two reasons and only the arbitration loss was
    handled, so talking over an answer during an HA outage produced silence,
    no cue and nothing in the Activity tab — indistinguishable from a device
    that heard nothing. The wake path's stand-down records and cues; both barge
    paths must not decide differently about it.

    The record and the cue are NOT written where the barge fires. That block
    runs before anything can unwind the turn, so the interrupted turn's own
    `em_turn_record.persist_turn` overwrites `last_turn_outcome` with "barged" before the
    ring reads it, and clearing `barge_detected` there skips the turn loop's
    ceded branch — leaving `barge_ceded` and `cancel_event` set into the next
    turn. So the watcher only CARRIES the reason across, and the loop's ceded
    branch records it, by then with nothing left to overwrite it.

    Source-shape because the suite cannot import em_controller, and the
    decision itself is already covered by `em_barge.cede` — what is not
    covered is whether the watcher acts on it, and where.
    """
    for name in ("barge_watcher", "_private_barge"):
        fn = _sources.def_source(name)
        assert "em_barge.cede(" in fn, f"{name} must use the shared decision"
        assert "(not serves) or won_by !=" not in fn, (
            f"{name} has the decision inlined again — two copies of a "
            f"stand-down rule can disagree about what leaves a record"
        )
        tail = fn[fn.index("em_barge.cede("):]
        assert "verdict.no_ha:" in tail, (
            f"{name} must branch on the no-HA reason separately from losing "
            f"arbitration"
        )
        no_ha = tail[tail.index("verdict.no_ha:"):]
        assert "device.barge_no_ha" in no_ha, (
            f"{name}: the no-HA reason must reach the turn loop's ceded branch"
        )
        assert "record_dropped_wake" not in no_ha, (
            f"{name}: recorded here, the row is overwritten by the interrupted "
            f"turn's em_turn_record.persist_turn before _leds_turn_end can read it"
        )
        assert "device.barge_detected = False" not in no_ha, (
            f"{name}: clearing this skips the ceded branch, so barge_ceded and "
            f"cancel_event survive into the next turn"
        )


def test_every_outcome_cue_names_a_scene_key_that_exists():
    """
    `device.led_scene.get(key)` falls through to a dark ring when the key is
    wrong, so a typo here costs the cue silently — and only on the outcome
    that is already the unusual one.
    """
    import em_scenes
    src = (CONTROLLER / "em_leds.py").read_text()
    block = src[src.index("_OUTCOME_ANIM = {"):]
    block = block[:block.index("\n}")]
    keys = re.findall(r':\s*"(\w+_anim)"', block)
    assert keys, "no cue mappings found — did _OUTCOME_ANIM move?"
    scene = em_scenes.resolve({})
    for key in keys:
        assert key in scene, f"_OUTCOME_ANIM names {key}, which no scene defines"


def _strip_prose(src: str) -> str:
    """
    Drop comments and string literals from a source slice.

    A guard that greps for the thing it forbids finds the comment explaining
    it and passes anyway — three separate tests in this tree have done exactly
    that. The prose below this function's subject is unusually chatty about
    locks, so strip it before asserting on code.
    """
    src = re.sub(r'""".*?"""', "", src, flags=re.S)
    src = re.sub(r"#.*", "", src)
    return src


def test_firmware_updates_are_serialised_across_the_whole_controller():
    """
    Three concurrent OTAs stalled the event loop for 11.1 seconds (measured
    2026-09-02, `[loop] event loop stalled` in the GA log) — and that loop is
    what sends speaker periods and LED frames, so a device answering someone
    pays for a device being updated.

    `_updates_in_progress` cannot prevent it: it stops ONE device being
    updated twice and says nothing about two devices at once. The serialiser
    has to be a global lock taken inside `_run_update`, so both entry points —
    the fleet deploy and a hand-clicked single update — go through it.
    """
    body = _strip_prose(_sources.def_source("em_ota.run_update"))

    assert "queue.acquire()" in body, (
        "run_update must take the global OTA lock — a per-device guard does "
        "not stop two devices updating at once"
    )
    assert "queue.release()" in body, "the lock must be released"

    # Nothing may reach the device before the lock is held, or the serialising
    # is decorative: the transfer is the expensive part, and it all lives
    # inside _run_update_locked.
    acquire = body.index("queue.acquire()")
    work    = body.index("_run_update_locked")
    assert acquire < work, (
        "the lock must be acquired BEFORE the update work starts"
    )
    inner = _strip_prose(_sources.def_source("em_ota._run_update_locked"))
    assert "_stream_binary_to_slot" in inner, (
        "the transfer must live inside the locked half"
    )
    assert not re.search(r"\bqueue\b", inner), (
        "the locked half must not touch the lock — one owner, or a release "
        "on a path that never acquired frees somebody else's turn"
    )

    # Bounded, or one wedged device holds the whole fleet's queue: the base64
    # send loop has no timeout of its own.
    assert "MAX_HOLD_S" in body and "wait_for" in body, (
        "the locked half must run under a timeout — serialising turns a "
        "device-local stall into a fleet-wide one"
    )

    # Released in the finally, not on the success path — an update that raises
    # would otherwise hold the lock for the life of the process and no device
    # could ever be updated again without a restart.
    tail = body[body.rindex("finally:"):]
    assert "queue.release()" in tail, (
        "release the lock in the finally — a failed update must not strand "
        "every later one behind it"
    )


def test_a_queued_update_is_reported_as_queued_not_as_in_progress():
    """
    Serialising means a device can be started and not yet touched. Reporting
    that as `update_in_progress` claims a transfer that has not begun, which
    is the same failure as any control that appears to work and does not.
    """
    src = _sources.def_source("merge_device")
    assert '"update_queued":' in src, (
        "/api/devices must expose update_queued, or the dashboard cannot tell "
        "waiting from working"
    )

    body = _strip_prose(_sources.def_source("em_ota.run_update"))
    add     = body.index("queued.add")
    acquire = body.index("queue.acquire()")
    assert add < acquire, "a device must be marked queued BEFORE it waits"
    assert "queued.discard" in body, (
        "queued state must be cleared once the lock is held, or a device "
        "reads as queued for the whole of its own update"
    )

    jsx = (CONTROLLER / "static" / "dashboard.jsx").read_text()
    assert "update_queued" in jsx, (
        "the fleet deploy modal must render the queued state it is sent"
    )


def test_ble_adverts_leave_the_control_plane_only_when_negotiated():
    """
    Adverts moved to the data plane because the control plane is where
    liveness is measured — `SendBleAdverts` wrote under the same mutex and TCP
    stream as the RTT echo and the keepalive pong (#404, proven by crossover
    on 2026-09-01).

    The negotiation is the half that fails SILENTLY if it is dropped: an older
    controller ignores unknown frame types, so a device sending 0x06
    unannounced loses every advertisement with no error at either end.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    wire = (CONTROLLER / "em_wire.py").read_text()

    assert "em_wire.BLE_ADVERTS_TYPE" in _sources.def_source("handle_data"), \
        "the data-plane frame code must be named"
    # Double-quoted: the prose around it uses backticks, so this matches the
    # announcement itself rather than the comment explaining it.
    assert '"ble_adverts_data"' in wire, (
        "the controller must announce the feature, or no device will ever "
        "use the data plane"
    )
    # Anchored on the CALL, not on the first mention: the module docstring
    # documents the ack too, and a body-wide search passes on the prose while
    # the field itself is gone.
    ack = re.search(r"send_control\(\{[^}]*\"type\": \"ack\"[^}]*\}", src, re.S)
    assert ack, "could not find the ack send_control call — did it move?"
    assert "em_wire.CONTROLLER_FEATURES" in ack.group(0), (
        "the ack must carry the controller's feature list"
    )

    # The advert branch must precede the mic guards, which would otherwise
    # drop a 0x06 frame on the mic header-length test and lose it silently.
    handler = _sources.def_source("handle_data")
    ble = handler.index("em_wire.BLE_ADVERTS_TYPE")
    mic = handler.index("!= em_wire.MIC_FRAME_TYPE")
    assert ble < mic, (
        "the BLE frame branch must come before the mic-frame guards, or the "
        "frame is dropped by a length check written for PCM"
    )


def test_the_control_plane_advert_message_is_still_handled():
    """
    Firmware in the field predates the data plane for this, and firmware
    negotiates rather than assuming. Removing the old handler would silently
    deafen every proxy running an older build — degrade to old behaviour,
    never to a wrong answer.
    """
    src = (CONTROLLER / "em_controller.py").read_text()
    table = src[src.index("CONTROL_HANDLERS = {"):]
    table = table[:table.index("}")]
    assert '"ble_adverts":' in table, (
        "the control-plane ble_adverts message must stay handled for firmware "
        "that cannot use the data plane"
    )


def test_a_barge_in_is_arbitrated_like_any_other_wake():
    """
    Until 2026-09-02 the barge path claimed nothing, so on a fleet with two
    Echoes in earshot a barge-in produced TWO answers: the barged device
    started its interrupting turn while an idle neighbour heard the same
    utterance on its ordinary wake listener and claimed an unopposed arbiter.
    Reported by Wil, reproduced in the source.

    The original wake's claim cannot cover it — `claim()` is bounded by
    `window_s` (300-700ms), not held until `release()`, so it expired seconds
    before anyone talked over the answer.
    """
    body = _sources.def_source("barge_watcher")

    assert "await em_wake_claim.claim_wake(" in body, (
        "the barge watcher must arbitrate — without it a second Echo answers "
        "the same interrupting utterance"
    )
    # Same ordering rule as the wake path: a device that cannot finish a turn
    # must not take the window first.
    serves = body.index("can_serve_turn")
    claim  = body.index("await em_wake_claim.claim_wake(")
    assert serves < claim, (
        "can_serve_turn must precede the claim, or an unlinked device takes "
        "the window and then dies no_ha"
    )


def test_a_ceded_barge_still_stops_playback_but_takes_no_turn():
    """
    The two halves answer different questions. Playback must stop whoever
    ends up answering — the user spoke over THIS device. Running the
    interrupting turn as well is the part that must not happen.

    Folding them into one flag is how both devices answered.
    """
    src = _sources.def_source("run_voice_locked")
    assert "barge_ceded" in src, "the ceded case needs its own flag"

    # The ceded branch must be tested BEFORE the branch that starts the
    # interrupting turn, or the turn starts regardless and the flag is
    # decoration.
    ceded = src.index("device.barge_detected and device.barge_ceded")
    start = src.index("Barge-in: starting interrupting turn")
    assert ceded < start, (
        "the ceded branch must come before the one that starts the turn"
    )
    branch = src[ceded:start]
    assert "break" in branch, (
        "a ceded barge must leave the turn loop rather than fall through "
        "into the interrupting turn"
    )


def test_the_no_ha_barge_records_where_nothing_overwrites_it():
    """
    The no-HA stand-down is the one barge outcome that must leave a row and a
    cue, and both are written in the ceded branch for a reason that is only
    visible as an ordering: the interrupted turn persists `barged` AFTER the
    barge fires, so a row written at the point of the barge is overwritten
    before the ring reads it. The branch also has to clear `barge_detected`
    first, because `_leds_turn_end` suppresses its own cue while it is set.
    """
    src = _sources.def_source("run_voice_locked")
    ceded = src.index("device.barge_detected and device.barge_ceded")
    start = src.index("Barge-in: starting interrupting turn")
    branch = src[ceded:start]
    for call in ("leds_listening(device)", "record_dropped_wake(",
                 "em_leds.leds_turn_end(device)"):
        assert call in branch, f"the no-HA stand-down needs {call}"
    assert branch.index("device.barge_detected = False") < \
           branch.index("record_dropped_wake("), (
        "the flag must be clear before the cue is painted, or "
        "_leds_turn_end suppresses it"
    )
    cleanup = src.index("await cleanup_esphome()")
    assert cleanup < ceded, (
        "the record must come after the interrupted turn's cleanup has "
        "persisted its own outcome, or that outcome overwrites this one"
    )


# ─── Connect-time reconcile ───────────────────────────────────────────────────
#
# Three payloads reach a device: the wake word assets, start_server.sh and the
# debloat pair. Until 2026-09-02 the first ran on connect but returned early
# unless the device scored locally, and the other two ran ONLY inside an OTA or
# from the Maintenance button — so a device already on the latest firmware
# never received a payload change. Office sat without three of the four stock
# classifiers from 17 August with every panel reporting it healthy.

def test_the_connect_handler_reconciles_all_three_payloads():
    """
    The handler must call the umbrella, not one payload's reconcile. Calling
    reconcile_oww_assets directly is what left the other two with no trigger
    that reaches a device on current firmware.
    """
    src = _strip_prose((CONTROLLER / "em_controller.py").read_text())
    assert "em_reconcile.on_connect(" in src, (
        "the connect handler must call em_reconcile.on_connect"
    )
    elsewhere = "\n".join(_sources.code_only(_sources.source(m))
                          for m in _sources.MODULES if m.name != "em_reconcile.py")
    assert "em_oww_sync.reconcile(" not in elsewhere, (
        "call the umbrella, not one payload — the other two then have no "
        "trigger that reaches a device already on the latest firmware"
    )


def test_the_reconcile_runs_the_three_payloads_sequentially():
    """
    All three talk to one device over one shell plane. Gathering them contends
    for a single session for no gain — nothing is on a critical path here.
    """
    fn = _strip_prose(_sources.def_source("em_reconcile._reconcile_payloads"))

    for step in ("em_oww_sync.reconcile", "em_payloads.sync_start_script", "em_payloads.sync_debloat"):
        assert step in fn, f"{step} must run on connect"
    assert "asyncio.gather" not in fn, (
        "the three payloads share one shell plane — run them in order"
    )


def test_one_failing_payload_does_not_skip_the_others():
    """
    Unrelated payloads. A device with a stale debloat list must still get its
    wake word models, so each step is caught individually rather than the loop
    being wrapped in one try.
    """
    fn = _strip_prose(_sources.def_source("em_reconcile._reconcile_payloads"))
    body = fn[fn.index("for name"):]
    assert "try:" in body and "except Exception" in body, (
        "each step must be caught inside the loop, not around it"
    )


def test_the_reconcile_is_debounced_and_claimed_before_the_work():
    """
    Reconnects are routine on this fleet and the payloads are not. The stamp
    goes in BEFORE the work: a run takes shell round trips and possibly a
    multi-megabyte push, and a device that reconnects mid-run must not start a
    second one against the same shell plane.
    """
    # on_connect wraps _on_connect (#1355); the debounce is in either.
    fn  = _strip_prose(_sources.def_source("em_reconcile.on_connect")
                       + _sources.def_source("em_reconcile._on_connect"))
    assert "_due(" in fn, "the reconcile must be debounced per device"

    decide = _strip_prose(_sources.def_source("em_reconcile._due"))
    stamp  = decide.index("stamps[device_id] = now")
    ret    = decide.index("return True")
    assert stamp < ret, "claim the debounce before returning, not after the work"


def test_emos_crash_logs_are_checked_on_connect_before_the_debounce():
    """
    A device that crashed and reconnected inside the debounce window is the
    one most worth looking at, so the crash check sits in front of it — and
    only for a device that positively reported emOS, which is what saves the
    ram console.
    """
    fn = _strip_prose(_sources.def_source("em_reconcile._on_connect"))
    assert "_on_connect(" in _sources.def_source("em_reconcile.on_connect")
    assert "_collect_crash_log(" in fn
    assert fn.index("_collect_crash_log(") < fn.index("_due(")
    gate = fn[:fn.index("_collect_crash_log(")]
    assert "not live.android_userspace" in gate


def test_the_crash_log_marker_is_written_only_after_a_complete_read():
    """
    The marker says "this boot was examined". Writing it before the read
    completed would lose a crash to a dropped shell session.
    """
    fn = _strip_prose(_sources.def_source("em_reconcile._collect_crash_log"))
    read = fn.index("cat {kmsg}")
    assert fn.index("em_shell.OK_MARK not in out") > read
    assert fn.index("summarise(") > fn.index("em_shell.OK_MARK not in out")
    assert fn.index("> {seen}") > fn.index("summarise(")


def test_deleting_a_device_forgets_its_debounce():
    """
    A re-added device is the one whose payloads are least likely to be right;
    inheriting the deleted row's stamp would skip its first reconcile.
    """
    fn = _strip_prose(_sources.def_source("_delete_device"))
    assert "em_reconcile.forget(device_id)" in fn


def test_the_payload_syncs_tell_a_missing_file_from_a_silent_device():
    """
    em_shell.run swallows every exception and returns "" — so an absent md5 and
    a device that never answered are the same string, and they want opposite
    actions. Without the marker, a shell plane that is not up yet (likely,
    seconds after connect) produces a push attempt and a user-visible "out of
    date" event that is not true.
    """
    for name in ("sync_start_script", "sync_debloat"):
        fn = _strip_prose(_sources.def_source(name))
        assert "em_shell.OK_MARK" in fn, (
            f"{name} must be able to tell a missing file from a silent device"
        )
        # The guard has to precede the push decision, or it guards nothing.
        assert fn.index("em_shell.OK_MARK not in out") < fn.index("em_shell.stream_file"), (
            f"{name} must check the device answered BEFORE deciding to push"
        )


# ─── Installing what a device already runs ────────────────────────────────────
#
# Hit by hand on 2026-09-03: the same engineering build uploaded to a device
# twice, costing a transfer, a reboot and a slot. The fleet endpoint had
# skipped this for releases since it was written; the single-device endpoint
# checked nothing, and neither could check an UPLOAD, because an uploaded
# binary was labelled `local-<timestamp>` rather than being read for its
# version. So the case most likely to happen by accident was the one case
# nothing guarded.

def test_the_update_endpoint_refuses_a_version_the_device_already_runs():
    fn = _strip_prose(_sources.def_source("_post_device_update"))

    assert 'version.install_refusal(' in fn and 'row["firmware_ver"]' in fn, (
        "the update endpoint must compare the target against what the device "
        "is already running (version.install_refusal; behaviour in "
        "tests/test_deploy_ahead_of_release.py)"
    )
    assert "already_running" in fn, "the refusal needs a named error code"
    assert 'body.get("force")' in fn, (
        "re-flashing the same version repairs a corrupt slot — force must "
        "exist, or this is a wall between an operator and their own device"
    )


def test_a_refused_update_does_not_consume_the_uploaded_binary():
    """
    The token is peeked and only popped once the update is actually started.
    Popping first meant a refusal cost an 11MB re-upload to act on the very
    advice the refusal had just given.
    """
    fn = _strip_prose(_sources.def_source("_post_device_update"))

    assert "_pending_uploads.get(upload_token)" in fn, (
        "peek the token — every refusal below it must leave it usable"
    )
    pop = fn.index("_pending_uploads.pop")
    run = fn.index("em_ota.run_update(")
    refuse = fn.index("already_running")
    assert refuse < pop, "the duplicate check must come before the token is consumed"
    assert pop < run, "consume the token only once the update is committed"


def test_the_fleet_endpoint_reads_the_version_out_of_an_uploaded_binary():
    """
    While an upload was labelled `local-<timestamp>`, it looked like a version
    no device had ever run — so `already_current` could never fire for one and
    a fleet push re-flashed every device with what it was already running.
    """
    fn  = _strip_prose(_sources.def_source("_post_deploy_all"))

    assert "em_ota.extract_binary_version(binary_override)" in fn, (
        "the fleet path must read the uploaded binary's own version"
    )
    assert "not upload_token and" not in fn, (
        "the already_current skip must no longer exclude uploads"
    )


def test_the_upload_endpoint_reports_what_was_uploaded():
    """
    The version rides back so the dashboard can warn at the point of deciding
    rather than after the operator has committed.
    """
    fn = _strip_prose(_sources.def_source("_post_upload_binary"))
    assert "em_ota.extract_binary_version(binary)" in fn
    assert '"version": version' in fn


# ─── The emOS provisioning flow ───────────────────────────────────────────────
#
# This flow writes a boot partition, so its guards are the kind that must not
# quietly disappear in a refactor. Source-shape tests, like the rest of this
# file: the dashboard compiles to one classic script with no module boundary,
# so there is nothing to import.

def _jsx():
    return (CONTROLLER / "static" / "dashboard.jsx").read_text()


def _step_ids(table):
    steps = _jsx()
    steps = steps[steps.index(f"const {table} = ["):]
    steps = steps[:steps.index("\n];")]
    return re.findall(r"\{ id: '([a-z_]+)'", steps)


def test_the_emos_flow_drops_every_android_only_step():
    """
    The whole point of the emOS flow. Magisk, the boot-image patch, the root
    pre-seed and the root check all exist to obtain root INSIDE Android, which
    this flow never boots; Disable Alexa never worked and silences a userspace
    about to be replaced; Debloat's package list targets that same userspace
    and its service.d script lives in the image being overwritten.

    Patch Boot Image is the one that matters most: it is the most dangerous
    step in the wizard, because in the wrong mode it writes over the amonet
    unlock payload.
    """
    ids = set(_step_ids("_EMOS_STEPS"))
    for gone in ("patch_boot", "install_magisk", "preseed_db", "verify_root",
                 "disable_alexa", "debloat"):
        assert gone not in ids, (
            f"'{gone}' is an Android-only step and must not be in the emOS flow")
    assert len(ids) == 8, f"the emOS flow is eight steps, found {len(ids)}: {ids}"


def test_the_emos_flow_escrows_before_it_flashes():
    """
    The escrowed image is both the build input and the ten-second undo, so
    every destructive step has to come after it. Ordering is the guard here —
    a flash before an escrow is a device with no way back.
    """
    ids = _step_ids("_EMOS_STEPS")
    assert ids.index("escrow_boot") < ids.index("build_emos") < ids.index("flash_emos"), \
        f"escrow must precede build must precede flash, got {ids}"
    # And the install lands on /data before the partition write, which is what
    # lets it survive the flash.
    assert ids.index("install_em") < ids.index("flash_emos")


def test_the_fireos_flow_escrows_before_it_patches():
    """
    #468: the FireOS flow wrote the boot partition with no copy of the original
    in the operator's hands. The escrow sits inside runPatchBoot, so ordering
    WITHIN the function is the guard: stored and downloaded before the first
    shell call that writes a partition. Matched on shell calls rather than on
    "of=", for the reason the flash test gives.
    """
    src = _jsx()
    fn = src[src.index("async function runPatchBoot"):]
    fn = fn[:fn.index("\n  async function runInstallMagisk")]
    writes = [i for i, line in enumerate(fn.splitlines())
              if "c.shell(" in line and "of=${boot.target}" in line]
    assert writes, "runPatchBoot's flash was not found; update this test"
    lines = fn.splitlines()
    for marker in ("setEmosRef(", "setEmosTarget(", "_downloadBytes("):
        at = next((i for i, l in enumerate(lines) if marker in l), None)
        assert at is not None, f"runPatchBoot must escrow via {marker}"
        assert at < writes[0], f"{marker} must come before the partition write"

    # And the restore is offered on the TWRP steps that follow the escrow.
    assert "(isEmos ? (step === _E.flash_emos || step === _E.reboot_watch) : (step >= 2 && step <= 4))" in src, (
        "the FireOS flow must offer the restore on a failed TWRP step")


def test_base_os_survives_the_device_going_offline():
    """
    base_os rides the register message and is stored (schema v21). The API
    used to read it off the live session only, so the dashboard's emOS /
    FireOS 5 slug would vanish whenever a device went offline — exactly when
    someone is trying to work out what it was. A live report still wins.
    """
    src = _sources.def_source("merge_device")
    at = src.index('"baseOs":')
    line = src[at:src.index("\n", src.index("\n", at) + 1)]
    assert 'getattr(live, "base_os", None)' in line, "a live report must come first"
    assert 'row["base_os"]' in line, "offline, baseOs must fall back to the stored value"


def test_only_a_registered_device_blocks_the_wizard():
    """
    The wizard refuses a device already on the controller — but a row with no
    firmware_ver is not one. ensure_device_token creates it when the TLS token
    is minted, before the device has ever connected, so matching on the serial
    alone refused every re-run of a provision that had got that far.

    Located by FUNCTION NAME rather than by scanning back from the error
    string: the decision moved into duplicateVerdict() so it could be unit
    tested, and textual adjacency then pointed at nothing. Behaviour is covered
    by controller/tests/duplicate_device.test.mjs; this pins that the rule is
    still expressed in the source at all.
    """
    src = _jsx()
    at = src.index("function duplicateVerdict")
    body = src[at:src.index("\n  }", at)]
    assert "knownDevices" in body and "d.firmware_ver" in body, (
        "the already-registered check must ignore rows that never registered")


def test_a_restore_ends_the_wizard_run():
    """
    A restore undoes the partition write that every later step builds on, and
    the wizard cannot step backwards, so carrying on provisions on top of a
    stock boot image — found on VVV 2026-09-18, sitting on Install Magisk as if
    Patch Boot had held. A successful restore therefore ends the run: the step
    controls go, nothing auto-runs, and the operator is told to start again.
    """
    src = _jsx()
    fn = src[src.index("async function restoreEscrowedBoot"):]
    fn = fn[:fn.index("\n  async function ", 1)]
    ok = fn.index("Escrowed image restored and verified")
    assert "setRestored(true)" in fn[ok:], (
        "setRestored(true) must follow the verified restore, never precede it")
    assert fn.index("setRestored(true)") > fn.index("_writeBootPartition"), (
        "the run may only end once the restore has been written and verified")
    assert "{!restored && (<>" in src, "the step controls must be hidden after a restore"
    assert "|| running || restored || stepState[step] !== 'pending') return;" in src, (
        "no step may auto-run after a restore")


def test_the_flash_step_verifies_against_the_partition():
    """
    A write that reports implausible throughput went to cache, and a read-back
    from that same cache passes. So the caches are dropped before reading, and
    a mismatch refuses rather than warns — and says not to reboot, because a
    device that has not rebooted is still recoverable from where it stands.
    """
    src = _jsx()
    # The write itself lives in _writeBootPartition, shared by the flash and the
    # restore. Shared rather than copied on purpose: this is the only code in
    # the wizard that can leave a device unbootable, and a second copy is one
    # that drifts from the checks this one carries — so pin that both callers
    # go through it and that neither grew a dd of its own.
    write = src[src.index("async function _writeBootPartition"):]
    write = write[:write.index("\n  async function runFlashEmos")]
    assert "conv=fsync" in write, "the write must be fsync'd"

    # The read-back must cover exactly what was written. It used to read whole
    # megabytes and compare against the image zero-padded to match, so 425,984
    # bytes of the PREVIOUS boot image were checked against zeros nobody wrote
    # — every emOS flash failed on a write that was provably complete. It hid
    # because the only path that had ever run was the restore, whose image is
    # the whole 16MB partition and therefore an exact number of blocks.
    assert "bs=2048" in write, (
        "the read-back must use page-sized blocks so it can cover exactly the "
        "bytes written, not round up to the next megabyte")
    assert "bytes.length / 2048" in write, (
        "the read-back block count must come from the image length")
    assert "% 2048 === 0" in write, (
        "an image that is not page-aligned must be detected rather than "
        "silently read short")
    assert "drop_caches" in write, (
        "the page cache must be dropped before the read-back, or the read-back "
        "confirms the cache rather than the partition")
    assert write.index("drop_caches") < write.index("Reading it back"), \
        "the caches must be dropped BEFORE the read-back, not after"

    fn = src[src.index("async function runFlashEmos"):]
    fn = fn[:fn.index("\n  // ── Steps 7 and 8")]
    assert "DO NOT REBOOT" in fn, (
        "a verification failure must tell the operator not to reboot")
    # Both callers write through the shared path, and neither writes a
    # partition any other way.
    for caller in ("runFlashEmos", "restoreEscrowedBoot"):
        body = fn[fn.index(f"async function {caller}"):]
        body = body[:body.index("\n  async function ", 1)] if "\n  async function " in body[1:] else body
        assert "_writeBootPartition" in body, (
            f"{caller} must write through _writeBootPartition, not its own dd")
    # Matched against shell CALLS, not against the text "of=" — the restore's
    # failure message quotes a dd command for the operator to run by hand, and
    # a guard that greps for the thing it forbids finds the prose explaining it
    # and fails on a file that is correct. Three times now. A dd whose output
    # is a scratch file under /tmp READS the partition (the restore reads its
    # header to compare boards, #1345), so only an of= elsewhere is a write.
    def writes_partition(line):
        return "c.shell(" in line and re.search(r"\bof=(?!/tmp/)", line) is not None
    assert writes_partition("await c.shell(`dd if=${img} of=${target} bs=2048`);")
    assert writes_partition("await c.shell('dd if=/tmp/x.img of=/dev/block/mmcblk0p10');")
    assert not writes_partition("await c.shell(`dd if=${target} of=/tmp/emos_hdr.img bs=4096 count=1`);")
    for line in fn.splitlines():
        assert not writes_partition(line), (
            "no caller may issue its own partition write — the one dd that "
            f"does lives in _writeBootPartition: {line.strip()}")


def test_the_serial_console_disables_echo_before_anything_else():
    """
    A port opened with default termios echoes everything the device sends back
    into its own input; the shell then executes its own prompt and every
    command returns 127. It looks alive, echoes what you type, and runs
    nothing. Web Serial has no stty to remind anyone, which is why this belongs
    in the client and why it is pinned.

    It cost an evening on 2026-09-04, a confident wrong diagnosis and a
    reverted commit.
    """
    src = _jsx()
    cls = src[src.index("class _EmosConsole"):]
    cls = cls[:cls.index("\n}")]
    assert "stty -echo" in cls, "the console client must disable echo"

    watch = src[src.index("async function _watchFirstBoot"):]
    watch = watch[:watch.index("\n  async function ", 1)]
    assert "disableEcho" in watch, "the reboot step must disable echo"
    assert watch.index("disableEcho") < watch.index("con.run("), \
        "echo must be disabled BEFORE the first command, or its reply is garbled"

    # Disabling echo is not enough on its own, and 2026-09-06 is how we know:
    # stty is not guaranteed present and the shell is not guaranteed up, so
    # echo survived and every run() returned the text of its OWN request. The
    # marker must therefore be assembled ON THE DEVICE, so it cannot appear in
    # the shell's echo of the command that asks for it.
    assert "; echo ${mark}" not in cls and "; echo ${mark}`" not in cls, (
        "the completion marker must not be sent whole — with echo on it "
        "arrives before the command runs and run() answers with its own request")
    assert "__a=__EM" in cls, (
        "the marker must be assembled on the device from parts that do not "
        "spell it in the echoed command")

    # Two markers, so the echo is discarded by POSITION. Recognising it
    # textually does not work — the terminal wraps at 80 columns, so the
    # request arrives split across lines and no line holds the whole command.
    assert "S__" in cls and "lastIndexOf(start)" in cls, (
        "run() must bracket the answer between a start and an end marker, or "
        "the console's echo of the request is returned as part of the answer")

    # A failed attempt must release the serial port. The browser refuses to
    # reopen one that is already open, and no amount of retrying clears it.
    step = src[src.index("async function runRebootAndWatch"):]
    step = step[:step.index("\n  async function ", 1)]
    assert "con.close()" in step, (
        "a failed first-boot watch must close the port, or every retry fails "
        "with 'The port is already open'")


def test_the_wizard_reads_the_device_list_the_way_the_api_returns_it():
    """
    /api/devices returns a bare ARRAY (`em_http.ok([...])`), not {devices: [...]}.

    The emOS WiFi step read `.devices` off it, which is undefined, and the
    `|| []` turned that into an empty list on every pass — so its wait loop
    never examined a single device and always timed out on a device that had
    registered perfectly. Three successive rewrites of the success condition
    were all debugging a predicate that was never evaluated against anything
    (2026-09-06).

    A shape mismatch between an endpoint and its caller is invisible at every
    layer: the fetch succeeds, the parse succeeds, and the empty result is
    indistinguishable from "nothing matched yet".
    """
    src = _jsx()
    assert "(await API.get('/api/devices')).devices" not in src, (
        "/api/devices returns an array; reading .devices off it is silently "
        "undefined")

    handler = _sources.def_source("_get_devices")
    assert "em_http.ok([" in handler, (
        "this test assumes /api/devices returns a bare list — if that changed, "
        "every caller in dashboard.jsx has to change with it")


def test_emos_wpa_cli_calls_carry_the_control_socket_path():
    """
    wpa_cli defaults to /var/run/wpa_supplicant. emOS starts its supplicant
    with -p/data/misc/wifi/sockets (init.c), so a bare `wpa_cli -i wlan0`
    fails every time with "Failed to connect to non-global ctrl_ifname".

    Found by hand on the console on 2026-09-06, before the WiFi step had ever
    run on hardware — it would have failed on its first call. The FireOS flow
    has always passed -p; the emOS step was written without it.

    Comments are stripped first: the explanation of this rule necessarily
    quotes the broken form, and a guard that greps for the thing it forbids
    otherwise fails a file that is correct.
    """
    src = _jsx()
    body = re.sub(r"^\s*//.*$", "", src, flags=re.M)
    bare = [ln.strip() for ln in body.splitlines()
            if "wpa_cli -i " in ln]
    assert not bare, (
        "every wpa_cli invocation must pass -p /data/misc/wifi/sockets: "
        + "; ".join(bare))


def test_the_emos_build_endpoint_stores_nothing():
    """
    The reference is the user's own boot partition and the one file we take
    care never to redistribute. Keeping a copy would mean holding a device
    image for no reason.
    """
    fn = _strip_prose(_sources.def_source("_post_provision_emos_image"))
    for writer in ("open(", "write_bytes", "Path(", "tempfile"):
        assert writer not in fn, (
            f"the emOS build endpoint must not persist anything (found {writer!r})")


def test_the_emos_and_firmware_release_namespaces_cannot_select_each_other():
    """
    Two release kinds live in one repo's release list, and each selector has
    to be blind to the other's releases. `emos-v0.1` does not start with "v",
    and a firmware release carries `server` rather than `init` — either
    property alone is enough, and both are present, which is what makes this
    safe rather than lucky.

    Same mechanism that keeps controller-v* out of the firmware poll. The
    failure if it broke would be the OTA offering an aarch64 init to a fleet
    of armv7a devices as a firmware update.
    """
    fw = _strip_prose(_sources.def_source("fetch_firmware"))
    assert "_choose_firmware_release(" in fw, \
        "the firmware poll must select through version.choose_firmware_release"
    vsrc = (CONTROLLER / "version.py").read_text()
    node = next(n for n in ast.parse(vsrc).body
                if isinstance(n, ast.FunctionDef) and n.name == "choose_firmware_release")
    chooser = _strip_prose(ast.get_source_segment(vsrc, node))
    assert 'startswith("v")' in chooser and '"server"' in chooser, \
        "the firmware poll must select on a v* tag AND a server asset"

    emos = _strip_prose(_sources.def_source("fetch_emos"))
    assert "choose_release(" in emos, \
        "the emOS poll must select through em_emos_update.choose_release"
    chooser = _strip_prose(_sources.def_source("choose_release"))
    assert 'startswith("emos-v")' in chooser and '"init"' in chooser, \
        "the emOS poll must select on an emos-v* tag AND an init asset"

    workflow = (CONTROLLER.parent / ".github" / "workflows" / "emos-release.yml").read_text()
    assert "'emos-v*'" in workflow, "the emOS release workflow must fire on emos-v* tags"
    fw_workflow = (CONTROLLER.parent / ".github" / "workflows" / "release.yml").read_text()
    assert "'v*'" in fw_workflow


def test_the_emos_init_is_verified_before_it_is_served():
    """
    A release built wrong is wrong for everyone, so it is refused at download
    rather than at boot. The checks live in the shared resolver: there are two
    ways to get an init, and a check at only one is a way in that does not
    verify.
    """
    resolver = _strip_prose(_sources.def_source("em_emos_ota._fetch_one_init"))
    assert "init_binary_problems" in resolver, (
        "the init must be checked for architecture/static before it is served")
    assert "bad_release_asset" in resolver
    # The architecture asked for is what it is checked against, not a constant.
    assert "init_binary_problems(binary, arch)" in resolver, (
        "the init must be verified against the architecture that was requested")

    # Every route to an init goes through that one function, so none of them can
    # serve an unchecked one.
    assert "_fetch_one_init" in _strip_prose(_sources.def_source("em_emos_ota.fetch_init")), \
        "the download endpoint's resolver must go through _fetch_one_init"
    assert "_fetch_one_init" in _strip_prose(_sources.def_source("em_emos_ota.fetch_payload")), \
        "the image endpoint's resolver must go through _fetch_one_init"
    for name, want in (("_get_provision_emos_init", "em_emos_ota.fetch_init"),
                       ("_post_provision_emos_image", "em_emos_ota.fetch_payload")):
        fn = _strip_prose(_sources.def_source(name))
        assert want in fn, f"{name} must resolve through {want}"


def test_the_busybox_build_can_satisfy_the_gpl_obligation():
    """
    busybox is the only GPL-2.0 thing emOS ships, and the obligation is met by
    publishing source ALONGSIDE the binary — not by a link, which would leave
    compliance depending on busybox.net's server layout.

    Asserted against code rather than prose: every string checked here is an
    executable line, because a test that greps for the words would be satisfied
    by the comment explaining them.
    """
    script = (CONTROLLER.parent / "emos" / "tools" / "build-busybox.sh").read_text()
    body = "\n".join(l for l in script.splitlines()
                     if l.strip() and not l.lstrip().startswith("#"))

    # The tarball is pinned, and checked on EVERY run rather than only after a
    # download — a cached or pre-seeded one is no less likely to be wrong.
    assert "BB_SHA512=" in body, "the busybox source must be pinned by hash"
    assert "sha512sum -c -" in body, "the pin must actually be checked"

    # Both artifacts reach the output directory, which is what the release
    # publishes. Without these the binary ships with no corresponding source.
    assert '"$OUT/busybox-$BB_VER.tar.bz2"' in body, \
        "the source tarball must be installed into the output directory"
    assert '"$OUT/busybox-LICENSE"' in body, \
        "the licence text must be installed into the output directory"

    # And the tarball must actually BE the source of the binary. The build diffs
    # the tree it compiled against a fresh extraction and refuses on any
    # modified or missing upstream file — the supplicant build beside this one
    # patches its sources with inline python, so "we do not patch busybox" has
    # to be enforced rather than assumed.
    assert "diff -rq" in body, \
        "the build must prove the tree it compiled matches the published tarball"

    # The release gate, which fails the publish rather than the build.
    wf = (CONTROLLER.parent / ".github" / "workflows"
          / "emos-release.yml").read_text()
    assert "busybox-LICENSE" in wf and "busybox-$BB_VER.tar.bz2" in wf, \
        "the release must verify both GPL assets exist before publishing"


def test_the_emos_release_workflow_asserts_what_it_publishes():
    """
    The last point before the artifact is something people flash. CI checks a
    branch tip; this checks what is published.

    Read as YAML, not grepped: the old substring check pinned the FORMATTING of a
    one-item list, so adding an asset broke a test with no opinion about it.
    """
    import yaml
    path = CONTROLLER.parent / ".github" / "workflows" / "emos-release.yml"
    wf = path.read_text()
    assert "ARM aarch64" in wf, "the release must assert the init is aarch64"
    assert "32-bit LSB executable, ARM" in wf, \
        "the release must assert init32 is a 32-bit ARM binary"
    assert "statically linked" in wf, "the release must assert the inits are static"
    # The off-target checks run against the source being published. Each one
    # drives a parser or an invariant whose failure is silent on hardware.
    for check in ("ringsim --check", "pwcheck", "tmoutcheck", "wpacheck",
                  "cmdlinecheck", "dnscheck", "wifiundocheck", "dhcpcheck"):
        assert check in wf, f"the release must run {check}"
    # The bundle is what carries everything but the compat init, so a release
    # that skipped building it would publish an empty-handed payload.
    assert "make-payload-bundle.py" in wf, \
        "the release must build the payload bundle"
    for f in ("init32", "wpa_supplicant", "wpa_cli", "em-wifi", "e2/e2fsck"):
        assert f in wf, f"{f} must go into the bundle"

    published = set()
    for job in yaml.safe_load(wf)["jobs"].values():
        # A job that calls a reusable workflow (armv7-tools) has no steps of
        # its own; it publishes nothing.
        for step in job.get("steps", []):
            files = (step.get("with") or {}).get("files")
            if files:
                published |= {f.strip() for f in files.split("\n") if f.strip()}

    # Pinned as an exact SET, so adding an asset is a deliberate edit here. The
    # invariant is that we have the RIGHT to redistribute everything in it: two
    # inits (one per kernel architecture) and emOS's own userspace, which is
    # hostap under BSD, libnl-tiny under LGPL, busybox under GPL-2.0 and our own
    # shell script.
    #
    # The two busybox-* assets are the GPL-2.0 OBLIGATION, not extras. §3(a) wants
    # the corresponding source to accompany the binary, so the verified upstream
    # tarball and the licence text are published beside it — a link to busybox.net
    # would leave compliance depending on a third party's server. Dropping either
    # ships GPL-2.0 object code with no source, which is why they are pinned here
    # rather than left to the release step. The two e2fsprogs-* assets are the
    # same obligation for e2fsck (GPL-2.0; NOTICE is e2fsprogs' licence text).
    #
    # A BOOT IMAGE MUST NEVER APPEAR. It carries the device's own kernel and
    # DTBs, so publishing one would redistribute Amazon's code — the image is
    # assembled on the user's side from the partition they read off their device.
    assert published == {"emos/build/init", "emos/build/emos-payload.zip",
                         "emos/build/bb/busybox-*.tar.bz2",
                         "emos/build/bb/busybox-LICENSE",
                         "emos/build/e2/e2fsprogs-*.tar.gz",
                         "emos/build/e2/e2fsprogs-NOTICE"}, (
        f"the published set changed — got {sorted(published)}. Everything here "
        f"must be redistributable by us, and a boot image must never be among "
        f"it. The loose `init` is not redundant: _fetch_latest_emos_release "
        f"matches it by exact name, so dropping it strands every fielded "
        f"controller. The busybox and e2fsprogs sources and licences are a "
        f"GPL-2.0 obligation.")
    assert not any(".img" in f or "boot" in f.rsplit("/", 1)[-1]
                   for f in published), (
        "an image or boot partition must never be a release asset — it carries "
        "the device's own kernel and DTBs")
    # `init` keeps that exact name. The controller selects release assets by
    # exact name, so renaming it strands every controller already in the field
    # looking for it — which is why the second init was ADDED as `init32`
    # rather than the pair being renamed to `init-arm64`/`init-arm`.
    ota = (CONTROLLER / "em_emos_ota.py").read_text()
    mapping = ota[ota.index("INIT_ASSETS = {"):]
    mapping = mapping[:mapping.index("}") + 1]
    assert '"init"' in mapping and '"init32"' in mapping, (
        f"the arch-to-asset map must name the published assets, got: {mapping}")
    # init32 is not a published asset any more — it travels inside the bundle,
    # which the step check above pins.
    assert "emos/build/init" in published, \
        "the compat init must still be published loose"


def test_the_init_architecture_is_decided_where_the_reference_is():
    """
    An init of the wrong architecture flashes fine and then produces no output at
    all, so the decision belongs where the reference is. The wizard must not pick
    — that needs a second copy of reference_kernel_arch in JavaScript. Shape
    rather than behaviour, the build step having no seam to test through.
    """
    jsx = (CONTROLLER / "static" / "dashboard.jsx").read_text()
    build = _js_fn_body(jsx, "runBuildEmos")

    # The wizard asks the controller to resolve it, and does not fetch one to
    # send. Fetching would mean choosing an architecture with no reference in
    # hand, which is the guess this whole path removes.
    assert "use_latest_init" in build, (
        "the wizard must ask the controller to resolve the init, so the "
        "architecture is read off the reference rather than guessed")
    assert "/api/provision/emos_init" not in build, (
        "the build step must not fetch an init — that endpoint cannot know "
        "which architecture this image needs")

    # Neither the sniffer nor its magic numbers may be reimplemented here.
    for magic in ("016f2818", "ARM\\x64", "0x24", "reference_kernel_arch"):
        assert magic not in build, (
            f"{magic!r} in the wizard means a second copy of the architecture "
            f"sniffer — it lives in em_emos_build.reference_kernel_arch")

    # The endpoint reads it off the reference, and refuses rather than
    # defaulting when it cannot: an init chosen by guess is the one failure with
    # no symptom on the device.
    handler = _sources.def_source("_post_provision_emos_image")
    assert "reference_kernel_arch" in handler, (
        "the image endpoint must read the architecture off the reference")
    assert "unknown_reference_arch" in handler, (
        "an unreadable reference must refuse, not fall back to an architecture")


def test_the_wifi_tools_go_only_into_a_32_bit_image():
    """
    init prefers /sbin/wpa_supplicant the moment one exists, so including these
    in a FireOS 5 image would move the whole fleet off Amazon's working
    supplicant as a side effect of a provisioning change. Same for wpa_cli, which
    init's nudge now prefers.

    Missing them on FireOS 6 is fatal, not degraded: Amazon's aborts under emOS,
    so the image would have no WiFi and no way to report it but a cable.
    """
    ota = (CONTROLLER / "em_emos_ota.py").read_text()
    # The gate is in select_payload, which fetch_payload hands the release to.
    assert "select_payload(" in _strip_prose(
        _sources.def_source("em_emos_ota.fetch_payload"))
    fn = _strip_prose(_sources.def_source("em_emos_ota.select_payload"))
    assert "ARCH_ARM" in fn, (
        "the WiFi tools must be gated on the reference's kernel architecture")
    assert "no_wifi_tools_for_arch" in fn, (
        "a 32-bit image with no WiFi tools available must refuse, not build "
        "something with no network")

    # The gate must test for the 32-bit kernel specifically. `ARCH_ARM64` is a
    # prefix-free constant but `ARCH_ARM` is not a substring test anyone should
    # rely on, so the comparison is pinned literally.
    assert "arch == em_emos_build.ARCH_ARM" in fn, (
        "the gate must be an equality against ARCH_ARM, so arm64 cannot satisfy it")

    # And all three travel together: em-wifi is useless without the two binaries
    # it drives, and wpa_cli alone would change which binary init's nudge uses.
    assert "SBIN_ASSETS" in fn, \
        "the tools must come from the one list, so they cannot diverge"
    tools = ota[ota.index("\nSBIN_ASSETS = ("):]
    tools = tools[:tools.index(")") + 1]
    for name in ("wpa_supplicant", "wpa_cli", "em-wifi", "busybox"):
        assert f'"{name}"' in tools, f"{name} missing from SBIN_ASSETS"


def test_a_v2_device_is_refused_by_the_fireos_flow_and_accepted_by_emos():
    """
    FireOS 5 does not boot on v2's bootloaders, so the FireOS flow must still
    refuse. emOS must not — it now runs on FireOS 6's kernel, the only FireOS v2
    boots, and its escrow-build-flash sequence is not FireOS-5-specific.

    Both directions pinned: refuse in emOS and the feature is unreachable behind
    a message blaming the device; accept in FireOS and somebody flashes a boot
    image that cannot boot.
    """
    jsx = (CONTROLLER / "static" / "dashboard.jsx").read_text()
    fn = _js_fn_body(jsx, "runConnectAndroid")

    assert "unlock.v2 && !isEmos" in fn, (
        "the hard refusal must be gated on NOT being the emOS flow — emOS "
        "supports the FireOS 6 kernel a v2 device has")
    # The FireOS refusal still closes the connection and writes nothing.
    assert "setAdb(null)" in fn and "hard-bricked" in fn, (
        "the FireOS refusal must still stop the flow and warn against flashing "
        "bootloaders by hand")
    # And a v2 device reaching the emOS flow is told so, loudly, while it can
    # still be stopped — the escrow is what makes the write recoverable.
    assert "Escrow Boot Image step is the way back" in fn, (
        "a v2 device on the emOS flow must be told the escrow is the way back, "
        "before anything is written")

    # The release gate is flow-aware too, and names what it accepts rather than
    # accepting everything that is not 5.x: an unexpected release is still a
    # wrong device, which is the whole point of the check.
    assert "isEmos ? ['5.', '7.'] : ['5.']" in fn, (
        "the emOS flow must accept Android 5.x and 7.x (FireOS 6 is 7.1) and "
        "the FireOS flow only 5.x")


def test_every_debloat_push_asks_which_userspace_the_device_booted():
    """
    The debloat payload is Android-only — a pm-hide list and a Magisk
    service.d script — and emOS has neither a package manager nor Magisk.

    `em_payloads.sync_debloat` has THREE call sites and for a while only two of them
    asked. `em_reconcile.on_connect` gates on `live.android_userspace` and
    `_post_debloat` refuses with `not_android`, but the OTA path in
    `_run_update_locked` called it unconditionally. Found on EFF, 2026-09-07,
    at its first OTA after being moved to emOS: the transfer targeted
    `/sbin/.core/img/.core/service.d/` on a device with no Magisk daemon to
    have created it.

    That cost only a wasted shell round trip, because the destination
    directory probe caught it — but the probe is the backstop, not the gate.
    Without it this is the 240s stall measured on the same device on
    2026-09-04, where TRANSFER_OK never arrives and the transfer holds the
    device's shell lock for its full timeout, twice.

    Asserted per call site rather than by counting, so a fourth one has to
    answer the question too.
    """
    # Parsed, not grepped, so _strip_prose is neither needed nor wanted: an
    # AST contains no comments at all, and stripping them first breaks the
    # parse on any line whose prose was load-bearing to the syntax. Every
    # module, so a call site that moves out of em_api is still asked.
    def gated(node) -> bool:
        """True when `android_userspace` is tested anywhere above this call."""
        for anc in ancestors.get(node, ()):
            if isinstance(anc, ast.If) and "android_userspace" in ast.dump(anc.test):
                return True
        return False

    ancestors: dict = {}
    calls = []
    for path in _sources.MODULES:
        tree = _sources.tree(path)
        for parent in ast.walk(tree):
            for child in ast.iter_child_nodes(parent):
                ancestors[child] = (parent,) + ancestors.get(parent, ())
        calls += [
            n for n in ast.walk(tree)
            if isinstance(n, ast.Call)
            and getattr(n.func, "attr", getattr(n.func, "id", None)) == "sync_debloat"
        ]
    assert len(calls) >= 3, (
        f"expected at least three sync_debloat call sites, found {len(calls)} — "
        "if one was removed, update this test rather than deleting it"
    )

    ungated = [n.lineno for n in calls if not gated(n)]
    # _post_debloat guards by returning `not_android` BEFORE reaching the call,
    # so its call site has no enclosing `if` and is exempt by name.
    enclosing = {
        n.lineno: next(
            (a.name for a in ancestors.get(n, ())
             if isinstance(a, (ast.AsyncFunctionDef, ast.FunctionDef))),
            "?",
        )
        for n in calls
    }
    ungated = [ln for ln in ungated if enclosing[ln] != "_post_debloat"]
    assert not ungated, (
        "these sync_debloat call sites do not check android_userspace: "
        + ", ".join(f"line {ln} in {enclosing[ln]}()" for ln in ungated)
        + " — an emOS device has no package manager to hide packages from and "
          "no Magisk daemon to have created the service.d directory."
    )


def test_the_bundle_stamp_has_exactly_one_definition():
    """
    A stale-tab check is worthless if the two ends derive the stamp
    separately.

    `_serve_dashboard` stamps the bundle URL and `/api/system/status`
    publishes the same value for a running page to compare against. If those
    two ever compute it independently they can drift, and the failure is
    silent in both directions: permanently stale (a reload prompt nobody can
    satisfy) or permanently fresh (the check does nothing, which is the state
    this replaced).

    The bug it exists for: a tab open across a controller update keeps its old
    JavaScript, the wizard silently ran a step that had shipped hours earlier,
    and the version in the header named the NEW controller because it comes
    from the API — so the one number somebody checks to rule this out was the
    number lying to them (2026-09-10).
    """
    _sources.find_def("bundle_version")   # exactly one, in any module
    status = _sources.def_source("_get_system_status")
    assert '"bundle_version": em_routes_static.bundle_version()' in status, (
        "/api/system/status must publish the stamp via bundle_version(), so "
        "the page can compare what it loaded against what is being served")

    # The URL stamp must come from the same call, not a second stat().
    serve = _sources.def_source("_serve_dashboard")
    assert "bundle_version()" in serve, (
        "_serve_dashboard must stamp the URL from bundle_version() rather "
        "than re-deriving the mtime")
    assert "st_mtime" not in serve, (
        "_serve_dashboard re-derives the bundle mtime — that is the drift "
        "this test exists to prevent; use bundle_version()")


def test_the_stale_bundle_check_does_not_refresh_the_displayed_version():
    """
    The header must keep naming the controller the page was LOADED against.

    Calling setStatus from the staleness poll would show the new version
    beside a reload prompt, which reads as a bug in the prompt rather than a
    stale page — and it is exactly the misleading behaviour being fixed, just
    arrived at from the other side.
    """
    jsx = (Path(__file__).resolve().parent.parent
           / "static" / "dashboard.jsx").read_text()

    start = jsx.index("const stale = setInterval(")
    block = jsx[start:jsx.index("return () => {", start)]
    assert "bundle_version" in block, "the staleness poll must compare bundle_version"
    assert "setStatus" not in block, (
        "the staleness poll must not call setStatus — the header's version "
        "has to keep naming the controller this page was loaded against")


def test_the_fireos_flow_refuses_an_emos_boot_image_before_it_writes():
    """
    Patching an emOS boot image with Magisk bootloops the device — reported and
    reproduced on hardware 2026-09-20. Step 1's FireOS 5 check cannot catch it
    and is not wrong: emOS mounts FireOS's /system, so build.prop reports 5.1.1
    and the device passes by that test's own logic.

    The ORDERING is the assertion, as it is for the OTA's md5: a refusal that
    happens after the pull and patch is a refusal that has already spent the
    device's boot slot.
    """
    src = _jsx()
    fn = src[src.index("async function runPatchBoot"):]
    fn = fn[:fn.index("\n  async function ", 1)]
    assert "isOurBootImage(" in fn, (
        "runPatchBoot must check whose image is in the slot before patching it")
    assert fn.index("isOurBootImage(") < fn.index("of=/tmp/work/boot.img"), (
        "the emOS check must precede the pull, or the refusal comes too late")


def test_asset_installs_queue_behind_the_ota_lock():
    """
    An upgrade that adds an asset has every device reconnect and push at once
    — ~14MB each for a device that never had the runtime — over the transport
    where three concurrent OTAs stalled the event loop 11.1s. So asset installs
    take the same global lock, and only the wrapper may reach the unlocked body.
    """
    import ast
    # Every module: a caller of the unlocked body is a caller wherever it is.
    _, wrapper = _sources.find_def("em_oww_sync.sync")
    _sources.find_def("em_oww_sync._sync_locked")   # the body exists to be guarded
    assert any(isinstance(n, ast.AsyncWith) and "em_ota.queue" in ast.unparse(n.items[0].context_expr)
               for n in ast.walk(wrapper)), "em_oww_sync.sync does not take em_ota.queue"
    callers = [f"{path.name}:{fn.name}" for path in _sources.MODULES
               for fn in ast.walk(_sources.tree(path))
               if isinstance(fn, (ast.FunctionDef, ast.AsyncFunctionDef))
               and fn is not wrapper and fn.name != "_sync_locked"
               and "_sync_locked(" in ast.unparse(fn)]
    assert not callers, f"unlocked asset sync called from {callers}"


def test_the_image_keeps_its_data_on_the_mounted_directory():
    """
    #629: with no .env, DB_PATH fell back to the relative "echomuse.db", which
    in the image is /app, outside the ./data:/app/data volume. The database,
    the device-link CA and the recordings were lost on every recreate.

    Read from the Dockerfile's instructions, not its comments.
    """
    root = Path(__file__).resolve().parent.parent
    instructions = [ln.strip() for ln in (root / "Dockerfile").read_text().splitlines()
                    if ln.strip() and not ln.lstrip().startswith("#")]
    assert "ENV DB_PATH=/app/data/echomuse.db" in instructions
    # sqlite will not create the directory, and without a volume nothing else does.
    assert any(ln.startswith("RUN mkdir -p") and "/app/data" in ln.split()
               for ln in instructions)
    # The directory the default points at is the one both compose files mount.
    for compose in ("docker-compose.yml", "docker-compose.deploy.yml"):
        assert ":/app/data" in (root / compose).read_text(), compose
    # The add-on keeps its own path, which has to win over the image's.
    assert 'DB_PATH: "/data/echomuse.db"' in (root / "config.yaml").read_text()


def test_every_emos_panel_button_runs_its_own_step_by_id():
    """
    #1183 dropped the wake word step and moved the emOS runner and panel
    conditions to ids, but left the panel BUTTONS on their old numbers. On
    41C8 (2026-11-15) "Flash emOS" ran Reboot and Watch, so nothing was
    flashed, and Configure WiFi's Connect named a step that no longer existed
    and hung. Each emOS panel's buttons must run that panel's step, by id.
    """
    from pathlib import Path
    jsx = (Path(__file__).resolve().parent.parent / "static" / "dashboard.jsx").read_text()
    marks = list(re.finditer(
        r"\{(?:!isEmos && step === \d+|isEmos && step === _E\.(\w+)|\(isEmos \?)", jsx))
    assert marks, "no wizard panels found; update this test"
    emos = [(m, marks[i + 1].start() if i + 1 < len(marks) else len(jsx))
            for i, m in enumerate(marks) if m.group(1)]
    assert len(emos) >= 5, f"expected the emOS panels, found {[m.group(1) for m, _ in emos]}"
    for m, end in emos:
        region = jsx[m.start():end]
        args = re.findall(r"runStep\(([^,)]*)", region)
        for a in args:
            assert a.strip() == f"_E.{m.group(1)}", (
                f"a button in the {m.group(1)} panel runs runStep({a}); it must "
                f"run its own step, by id")


def test_only_the_add_on_manifests_look_like_add_ons():
    """
    Home Assistant's Supervisor clones this repository and reads every
    `**/config.*` ending .yaml, .yml or .json as an add-on manifest, at any
    depth, skipping only paths with a dot-directory or `rootfs` in them
    (supervisor/store/data.py, _find_app_configs). The forge's training
    template was named config.template.yml, and each store refresh logged an
    error about it (#1446).
    """
    import subprocess
    root = CONTROLLER.parent
    tracked = subprocess.run(["git", "ls-files", "-z"], cwd=root, check=True,
                             capture_output=True, text=True).stdout.split("\0")
    found = {p for p in map(Path, filter(None, tracked))
             if fnmatch.fnmatchcase(p.name, "config.*")
             and p.suffix in (".yaml", ".yml", ".json")
             and not any(part.startswith(".") or part == "rootfs" for part in p.parts)}
    assert found == {Path("controller/config.yaml"), Path("controller-ea/config.yaml")}, (
        "Home Assistant would read these as add-on manifests: "
        f"{sorted(map(str, found))}")
