"""
Support-bundle privacy contract.

A bundle exists to be attached to a public GitHub issue, so a leak here is
not recoverable — it is already on the internet by the time anyone notices.
These tests assert the contract rather than the implementation, and are
written as "this value must not appear ANYWHERE in the serialised output"
rather than "this field is absent", because a leak via an unexpected path
(a log line, a config value, a nested dict) is exactly the one nobody
predicts.
"""

import inspect
import itertools
import json
import re
import time
from pathlib import Path

import em_support as S


class Row(dict):
    """Stand-in for sqlite3.Row — supports .keys() and subscripting."""
    def keys(self):
        return list(super().keys())


SECRETS = {
    "token": "tok_9f3aSECRETdeviceauth",
    "psk": "psk_SECRETnoisekey==",
    "pwhash": "$2b$12$SECRETbcrypthash",
    "session": "sess_SECRETlogin",
    "speech": "turn off the bedroom light",
    "label": "Bedroom - Sam",
    "ssid": "Bowes-Family-5G",
    "bssid": "d6:9b:22:11:aa:bb",
    "ip": "10.99.1.104",
    # Dashboard account name. Reported against a REAL bundle on 2026-08-02:
    # "Shell session opened by wil" is ordinary prose with no quotes, no URL
    # and no identifier shape, so every other rule here passed it through.
    "username": "wilbowes",
}

ACCOUNTS = {SECRETS["username"]: "admin", "wil": "admin", "sam": "readonly"}


def _bundle():
    device = Row({
        "device_id": "G090LF4D5E6F7A8B",
        "label": SECRETS["label"],
        "approved": 1,
        "firmware_ver": "v2.9.13",
        "ip": SECRETS["ip"],
        "token": SECRETS["token"],
        "esphome_noise_psk": SECRETS["psk"],
    })
    turn = Row({
        "id": 1, "device_id": "G090LF4D5E6F7A8B", "outcome": "ok",
        "wake_score": 0.98, "total_ms": 1200,
        "stt_text": SECRETS["speech"],
    })
    metric = Row({
        "device_id": "G090LF4D5E6F7A8B", "hour_ts": 0, "rtt_samples": 100,
        "rtt_excursions": 20, "wifi_bssid_last": SECRETS["bssid"],
        "wifi_ssid": SECRETS["ssid"],
    })
    return S.build(
        controller_version="v2.12.1",
        devices=[device],
        fleet_config={"owwThreshold": 0.5, "wifiPsk": SECRETS["psk"]},
        schema_version=16,
        turns=[turn],
        metrics=[metric],
        counters=[],
        device_configs={"G090LF4D5E6F7A8B": {"owwModel": "hey_mycroft_v0.1",
                                             "some_token": SECRETS["token"]}},
        live_state={"G090LF4D5E6F7A8B": {
            "connected": True,
            "capabilities": ["mic", "ambient_light"],
            # A whole stats dict — the path that actually leaked in a REAL
            # bundle, because it was handed over unfiltered.
            "stats": S.redact_stats({
                "cpuPct": 27.5, "wifiRssi": -58, "ambientLux": 16,
                "wifiBssid": SECRETS["bssid"], "wifiSsid": SECRETS["ssid"],
            }),
        }},
        controller_log=[
            "10:00:01 [INFO] echomuse — Barge-in: cancelling playback",
            "10:00:02 [DEBUG] echomuse.esphome — MediaPlayerCommandRequest command=PAUSE",
            f"10:00:03 [INFO] echomuse — Shell session opened by {SECRETS['username']}",
        ],
        device_log=[
            f"[TURN] trigger=wakeword outcome=ok text='{SECRETS['speech']}'",
            "play_media: 'http://10.99.1.81:8097/flow/abc/media.flac'",
            "Playback chain: decoder spawned 3ms, first audio 194ms",
            "RTT excursion: 1450ms (idle)",
            # Bare identifiers in prose: neither quoted nor a URL, so the
            # quote and URL rules both miss them. Found by auditing a real
            # bundle against the live database — the synthetic fixture had
            # no such line, which is exactly why it passed.
            f"Device connected: G090LF4D5E6F7A8B v=v2.9.13 at {SECRETS['ip']} caps=[mic]",
            f"associated bssid {SECRETS['bssid']} freq 5805",
            f"Shell session opened by {SECRETS['username']}",
            "Shell session closed by wil",
        ],
        accounts=ACCOUNTS,
        controller_stats={"cpu_pct_1m": 12.4, "rss_mb": 210.5, "db_mb": 38.2,
                          "data_free_mb": 51204.0, "uptime_s": 3600,
                          # Not allowlisted: a data directory carries the
                          # account name on a bare-metal install.
                          "data_dir": f"/home/{SECRETS['username']}/echomuse"},
    )


def test_no_secret_value_appears_anywhere_in_the_bundle():
    """
    The load-bearing test. Serialise the whole thing and search it — a field
    check would miss a leak through a log line or a nested config value,
    which is the leak nobody anticipates.
    """
    text = S.to_json(_bundle())
    for name, value in SECRETS.items():
        assert value not in text, (
            f"{name} leaked into the support bundle: {value!r}"
        )


def test_speech_is_excluded_with_no_opt_in():
    """
    No flag, deliberately. A flag is a thing people tick, and this one cannot
    be untickled once the bundle is on a public issue.
    """
    import inspect
    sig = inspect.signature(S.build)
    for param in sig.parameters:
        assert "transcript" not in param.lower(), (
            f"build() grew a {param!r} parameter — speech must have no opt-in"
        )
    assert "stt_text" not in S._TURN_FIELDS


def test_labels_are_replaced_with_positional_pseudonyms():
    """Device labels are user-authored and routinely contain names."""
    b = _bundle()
    d = b["devices"][0]
    assert d["name"] == "device-1"
    assert "label" not in d


def test_the_useful_diagnostics_survive():
    """
    Privacy that removes the diagnostic value is not a win — the bundle has
    to still answer the questions it exists for.
    """
    b = _bundle()
    d = b["devices"][0]
    assert d["device_id"] == "G090LF4D5E6F7A8B", "serials correlate everything"
    assert d["firmware_ver"] == "v2.9.13"
    assert d["live"]["capabilities"] == ["mic", "ambient_light"], \
        "capabilities decide which HA entities exist — the #62 question"
    assert d["config"]["owwModel"] == "hey_mycroft_v0.1"
    assert b["turns"][0]["outcome"] == "ok"
    assert b["turns"][0]["wake_score"] == 0.98
    assert b["metrics"][0]["rtt_excursions"] == 20
    assert b["controller"]["version"] == "v2.12.1"
    assert b["controller"]["schema_version"] == 16

    log = "\n".join(b["device_log_tail"])
    assert "Playback chain" in log and "194ms" in log, \
        "timings are the point of shipping logs at all"
    assert "RTT excursion: 1450ms" in log


def test_transcript_bearing_log_lines_are_dropped_whole():
    b = _bundle()
    log = "\n".join(b["device_log_tail"])
    assert "[TURN]" not in log, \
        "turn traces quote transcripts verbatim and must not be sanitised in place"


def test_announce_request_lines_survive_with_the_text_redacted():
    """
    The AnnounceRequest line is the only record that an announcement arrived
    and the only place `start_conversation` is logged, so dropping it hides
    the difference between a plain announce and `ask_question`. Its `text=`
    is a TTS string HA sent us, quoted by repr, so the quoted-string rule
    already covers it: keep the line, lose the payload. Reported in #507
    after a bundle showed announcement audio playing with no announcement
    ever received, which is not a state the code can reach.
    """
    out = "\n".join(S.sanitise_log([
        "[Kitchen] AnnounceRequest: media_id='http://10.99.1.81:8123/api/tts_proxy/a.mp3' "
        "text='Dinner is ready' start_conversation=True",
        # The turn trace is the transcript-bearing line the marker existed
        # for; it must still go whole, apostrophes and all.
        "[TURN] trigger=wakeword outcome=ok text=\"what's the weather\" tts_bytes=1",
    ]))
    assert "AnnounceRequest" in out
    assert "start_conversation=True" in out
    assert "media_id=<redacted>" in out
    assert "text=<redacted>" in out
    assert "Dinner" not in out and "ready" not in out
    assert "[TURN]" not in out and "weather" not in out


def test_announce_text_with_mixed_quotes_redacts_whole():
    """
    Announcement text is written by the user in their automations, so a
    partial redaction is a leak. repr escapes an inner quote of the same
    kind, and the quoted-string rule has to honour that escape instead of
    ending the match at it.
    """
    line = (
        "[Kitchen] AnnounceRequest: text=" + repr("it's \"late\"")
        + " start_conversation=False"
    )
    out = "\n".join(S.sanitise_log([line]))
    assert out.split("text=")[1] == "<redacted> start_conversation=False"


def test_spoken_dismissal_lines_are_dropped():
    """
    The spoken-dismissal line logs the STT transcript by repr. Transcript
    lines go whole, not redacted, like the other speech markers.
    """
    out = "\n".join(S.sanitise_log([
        "[Kitchen] Spoken dismissal 'stop the alarm' — stopping alarm locally",
        "[Kitchen] Device connected: ABC v=v2.9.13",
    ]))
    assert "Spoken dismissal" not in out and "stop" not in out
    assert "Device connected" in out


def test_live_stats_are_allowlisted_not_passed_through():
    """
    Regression: live.stats was handed over as a whole dict and leaked
    wifiBssid/wifiSsid into a real bundle. Passing a nested structure through
    unfiltered defeats an allowlist just as surely as using a denylist.
    """
    out = S.redact_stats({"cpuPct": 27.5, "wifiRssi": -58,
                          "wifiBssid": "aa:bb:cc:dd:ee:ff",
                          "wifiSsid": "Some-Home-Network"})
    assert out == {"cpuPct": 27.5, "wifiRssi": -58}, \
        "stats must be projected onto the allowlist, not filtered"


def test_bare_identifiers_in_log_prose_are_stripped():
    """
    "Device connected: ... at 10.99.1.60" is neither quoted nor a URL, so the
    first two rules both miss it. Real logs are full of these.
    """
    out = "\n".join(S.sanitise_log([
        "Device connected: ABC v=v2.9.13 at 10.99.1.60 caps=[mic]",
        "associated bssid 24:5a:4c:83:7b:e5 freq 5805",
    ]))
    assert "10.99.1.60" not in out and "<ip>" in out
    assert "24:5a:4c:83:7b:e5" not in out and "<mac>" in out
    assert "v=v2.9.13" in out, "the diagnostic content must survive"


def test_config_redaction_catches_credential_shaped_keys():
    out = S.redact_config({"owwThreshold": 0.5, "wifiPsk": "x", "api_token": "y",
                           "somePassword": "z", "eqBands": [1, 2]})
    assert out["owwThreshold"] == 0.5
    assert out["eqBands"] == [1, 2]
    for k in ("wifiPsk", "api_token", "somePassword"):
        assert out[k] == "<redacted>", f"{k} should have been redacted"


def test_the_console_password_never_reaches_a_bundle():
    """
    A bundle is written to be attached to a PUBLIC issue, and the console
    password record is the one config value whose disclosure has consequences
    beyond this device — the owner has probably reused the passphrase.

    It is caught by NAME rather than by anything knowing what it is, which is
    the point of _CONFIG_DENY existing, so this pins the belt-and-braces rule
    against the specific key rather than assuming the substring survives.
    """
    import em_console_pw as pw

    record = pw.hash_password("a real password")
    out = S.redact_config({"consolePassword": record, "owwThreshold": 0.5})
    assert out["consolePassword"] == "<redacted>"
    assert out["owwThreshold"] == 0.5, "the useful config must survive"


def test_no_part_of_a_console_password_record_survives_a_whole_bundle():
    """
    Field-by-field checks miss the leak nobody predicts — a log line, a nested
    config, a fleet default copied somewhere new — so this asserts the record
    appears NOWHERE in the serialised output, the same way the other secrets
    in this file are checked.
    """
    import json

    import em_console_pw as pw

    record = pw.hash_password("a real password")
    bundle = S.build(
        controller_version="test",
        devices=[{"device_id": "SERIAL1", "label": "Kitchen", "approved": 1}],
        fleet_config={"consolePassword": record, "owwThreshold": 0.5},
        schema_version=21,
        turns=[],
        metrics=[],
        counters=[],
        device_configs={"SERIAL1": {"consolePassword": record}},
        live_state={},
        controller_log=[f"[control] Console password set {record}"],
        device_log=[],
    )
    text = json.dumps(bundle)
    assert record not in text
    # The salt and hash halves separately, in case a partial redaction ever
    # leaves one of them behind.
    iterations, salt, digest = pw.parse(record)
    assert salt.hex() not in text
    assert digest.hex() not in text


def test_account_names_are_stripped_from_log_prose():
    """
    Regression, from a real bundle: "Shell session opened by wil" carries the
    dashboard account name in plain prose. Nothing about it is quoted, and it
    has no identifier shape to match, so it survived every rule here.
    """
    out = "\n".join(S.sanitise_log(
        ["Shell session opened by wil", "Login failed for wilbowes"],
        accounts=ACCOUNTS))
    assert "wil" not in out and "wilbowes" not in out
    assert out.count("<admin>") == 2, "a name becomes its role, not an alias"
    assert "Shell session opened by" in out, "the event must survive the name"


def test_longer_usernames_are_replaced_before_their_prefixes():
    """
    With users `wil` and `wilbowes`, replacing the short one first leaves
    `<user>bowes` — the leak, still legible, wearing a redaction marker.
    """
    out = "\n".join(S.sanitise_log(["opened by wilbowes"],
                                   accounts={"wil": "admin", "wilbowes": "admin"}))
    assert out == "opened by <admin>"


def test_username_redaction_does_not_eat_substrings():
    """
    Word boundaries: a user called `sam` must not turn `samples=120` into
    `<user>ples=120` and destroy the diagnostic.
    """
    out = "\n".join(S.sanitise_log(["stats samples=120 for sam"], accounts={"sam": "readonly"}))
    assert "samples=120" in out and out.endswith("<readonly>")


def test_no_usernames_is_not_an_error():
    """A fresh install with no users must not blow up the bundle."""
    assert S.sanitise_log(["nothing to redact"], accounts={}) == ["nothing to redact"]
    assert S.sanitise_log(["nothing to redact"]) == ["nothing to redact"]


def test_controller_stats_are_allowlisted():
    """
    System stats are not secret in themselves, but the tempting neighbours —
    data directory, hostname, cwd — carry an account name on a bare-metal
    install, which is the same leak in a different field.
    """
    b = _bundle()
    stats = b["controller"]["stats"]
    assert stats["cpu_pct_1m"] == 12.4 and stats["rss_mb"] == 210.5
    assert stats["db_mb"] == 38.2 and stats["uptime_s"] == 3600
    assert "data_dir" not in stats, "paths must never be reported"


def test_metric_fields_match_what_the_reader_returns():
    """
    The allowlist named the TABLE's columns (`cpu_sum`, `mem_used_sum`) while
    `db.get_device_metrics` resolves those sums into averages at read — so
    every device CPU and memory figure was silently dropped from every
    bundle, which is most of the reason to include metrics at all. An
    allowlist naming a key nothing produces fails silently and looks careful.
    """
    import em_db

    src = inspect.getsource(em_db.get_device_metrics)
    returned = set(re.findall(r'"(\w+)":\s', src))
    assert returned, "could not read the keys get_device_metrics returns"

    allow = set(S._METRIC_FIELDS) - {"device_id"}  # attached by the caller
    unknown = allow - returned
    assert not unknown, (
        f"allowlisted metric fields that get_device_metrics never returns: "
        f"{sorted(unknown)} — they will silently be dropped"
    )

    # The converse is not an error (wifi_bssid_last is excluded on purpose),
    # but the resource figures are the point of the section.
    for key in ("cpu_avg", "cpu_max", "mem_used_avg", "mem_total_mb",
                "storage_used_mb", "storage_total_mb"):
        assert key in allow, f"{key} is the reason metrics are in the bundle"


def test_metrics_carry_the_device_they_belong_to():
    """
    Metrics are pooled across the fleet into one flat list, so a row without
    a device_id cannot be attributed to anything — six devices' CPU and
    memory with no way to tell whose is whose.
    """
    b = _bundle()
    assert b["metrics"], "fixture should produce a metric row"
    for m in b["metrics"]:
        assert m.get("device_id"), "every metric row must name its device"


def test_the_role_is_published_not_the_person():
    """
    A single-operator install has one account, so `user-1` would be a
    one-to-one alias for a real person. `<admin>` says the thing worth
    knowing — who had the authority to do it — and says nothing about who.
    """
    out = "\n".join(S.sanitise_log(
        ["Shell session opened by wil", "config changed by sam"],
        accounts={"wil": "admin", "sam": "readonly"}))
    assert "<admin>" in out and "<readonly>" in out
    assert "wil" not in out and "sam" not in out


def test_a_junk_role_does_not_reach_the_published_file():
    """The role is a database column, so it is checked, not trusted."""
    out = "\n".join(S.sanitise_log(
        ["opened by bob"], accounts={"bob": "admin<script>alert(1)</script>"}))
    assert out == "opened by <user>"


class TestCpuWindows:
    """
    CPU over 1m/5m/1h. Fed explicit samples so the maths is tested without
    sleeping for an hour.
    """

    def _history(self, points):
        h = S.CpuHistory()
        for t, cpu in points:
            h.add(t, cpu)
        return h

    def test_windows_report_percent_of_one_core(self):
        # 30s of wall clock, 15s of CPU consumed = 50% of one core.
        h = self._history([(0.0, 0.0), (30.0, 15.0), (60.0, 30.0)])
        out = h.windows(60.0, 30.0)
        assert out["cpu_pct_1m"] == 50.0

    def test_over_one_hundred_percent_is_reported_not_clamped(self):
        """More than a core's worth is exactly what a runaway looks like."""
        h = self._history([(0.0, 0.0), (60.0, 150.0)])
        out = h.windows(60.0, 150.0)
        assert out["cpu_pct_1m"] == 250.0

    def test_a_window_without_enough_history_is_omitted(self):
        """
        Reporting 40 seconds of data as `cpu_pct_1h` is a wrong answer; a
        missing key is one the reader can see is missing.
        """
        h = self._history([(0.0, 0.0), (30.0, 5.0), (60.0, 10.0)])
        out = h.windows(60.0, 10.0)
        assert "cpu_pct_1m" in out
        assert "cpu_pct_5m" not in out and "cpu_pct_1h" not in out

    def test_recent_load_is_distinguishable_from_an_old_burst(self):
        """
        The whole reason for windows: an hour of idle after a busy hour must
        not read the same as busy now.
        """
        pts = [(float(t), 0.0) for t in range(0, 1800, 30)]          # idle
        pts += [(float(t), (t - 1800) * 0.9) for t in range(1800, 3660, 30)]  # busy
        h = self._history(pts)
        out = h.windows(3630.0, (3630 - 1800) * 0.9)
        assert out["cpu_pct_1m"] == 90.0, "recent load must show at 1m"
        assert out["cpu_pct_1h"] < out["cpu_pct_1m"], \
            "the hour includes the idle half and must read lower"

    def test_the_ring_stays_bounded(self):
        """A day of sampling must not accumulate a day of samples."""
        h = S.CpuHistory()
        for i in range(0, 86400, 30):
            h.add(float(i), i * 0.1)
        expected = S.CpuHistory.WINDOWS[-1][0] / S.CpuHistory.INTERVAL_S
        assert len(h._samples) <= expected + 3, "ring should hold ~1h of samples"


def test_the_controllers_own_log_is_in_the_bundle():
    """
    It was not, and that is why the bundle could not answer #62: the media
    state pushed to HA and the ESPHome command flow both go to stdout, while
    `controller_log_tail` in fact held the relayed per-device table.
    """
    b = _bundle()
    ctrl = "\n".join(b["controller_log_tail"])
    assert "Barge-in: cancelling playback" in ctrl
    assert "MediaPlayerCommandRequest command=PAUSE" in ctrl, \
        "the HA command flow is the evidence #62 turned on"
    assert "device_log_tail" in b, "the per-device log keeps its own key"
    assert b["format"] >= 2, "the shape changed; the format marker must say so"


def test_the_controller_log_is_sanitised_like_any_other():
    """A new log source is a new leak path unless it goes through the same rules."""
    b = _bundle()
    text = json.dumps(b["controller_log_tail"])
    assert SECRETS["username"] not in text and "<admin>" in text


class TestNoiseThinning:
    def test_heap_dumps_are_thinned_not_dropped(self):
        """
        [mem] was 87% of a real bundle's log tail, for a number already in
        metrics — but goroutine count is recorded nowhere else, so a few of
        the newest must survive for a leak hunt.
        """
        lines = [f"[mem] goroutines=19 heap_alloc={i}KB" for i in range(50)]
        out = S.thin_noise(lines, keep=3)
        assert len(out) == 3
        assert out[0].endswith("heap_alloc=0KB"), "newest first must be kept"

    def test_evidence_is_never_thinned(self):
        lines = ["Wake word detected (score=1.000)"] + \
                [f"[mem] heap_alloc={i}KB" for i in range(20)] + \
                ["Device connected: ABC"]
        out = S.thin_noise(lines, keep=2)
        assert "Wake word detected (score=1.000)" in out
        assert "Device connected: ABC" in out
        assert sum(1 for l in out if "[mem]" in l) == 2

    def test_a_key_lets_the_caller_carry_a_timestamp(self):
        """So the caller sorts by real time instead of parsing it back out."""
        pairs = [(3, "[mem] a"), (2, "[mem] b"), (1, "Wake word detected")]
        out = S.thin_noise(pairs, keep=1, key=lambda p: p[1])
        assert out == [(3, "[mem] a"), (1, "Wake word detected")]


class TestLogRing:
    def test_it_holds_the_most_recent_lines_and_no_more(self):
        import logging
        ring = S.LogRing(capacity=5)
        ring.setFormatter(logging.Formatter("%(message)s"))
        for i in range(20):
            ring.emit(logging.LogRecord("x", logging.INFO, "f", 1, f"line {i}", None, None))
        assert ring.tail() == [f"line {i}" for i in range(15, 20)]

    def test_a_broken_record_cannot_take_down_its_call_site(self):
        """
        A logging handler that raises breaks the code it was only meant to
        observe — and it would do it inside the bundle's own logging.
        """
        import logging
        ring = S.LogRing(capacity=5)
        ring.setFormatter(logging.Formatter("%(message)s %(nonexistent)s"))
        ring.emit(logging.LogRecord("x", logging.INFO, "f", 1, "boom", None, None))
        assert ring.tail() == [], "the bad record is dropped, not raised"


def test_the_ring_ignores_the_dashboards_own_http_chatter():
    """
    aiohttp.access was 65% of the measured log rate and says nothing about a
    device — it is the dashboard polling itself. Keeping it meant the ring
    covered sixteen minutes, so it reliably held everything except the event
    someone opened a bundle to report.
    """
    import logging
    ring = S.LogRing(capacity=10)
    ring.setFormatter(logging.Formatter("%(message)s"))
    for name, msg in (("aiohttp.access", "GET /api/devices 200"),
                      ("echomuse", "Barge-in: cancelling playback")):
        ring.emit(logging.LogRecord(name, logging.INFO, "f", 1, msg, None, None))
    assert ring.tail() == ["Barge-in: cancelling playback"]


# ─── Provisioning diagnostics (#87) ───────────────────────────────────────────
#
# Realistic raw probe output, carrying every kind of thing that must not reach
# a public issue: an SSID, a BSSID, an IP, a MAC, and a home network name.

_RAW_PROPS = """
[ro.product.model]: [AEOBC]
[ro.build.version.incremental]: [272.6.8.0_user_680767620]
[ro.serialno]: [G090LF6F7A8B9C0D]
[persist.sys.usb.config]: [mtp,adb]
[net.hostname]: [SamsPhone-Bedroom]
[wifi.interface]: [wlan0]
[dhcp.wlan0.ipaddress]: [10.99.1.188]
""".strip()

_RAW_STATUS = """
bssid=02:00:00:5a:9b:21
freq=5180
ssid=Harbour-Media
id=0
mode=station
pairwise_cipher=CCMP
group_cipher=CCMP
key_mgmt=WPA2-PSK
wpa_state=COMPLETED
ip_address=10.99.1.188
address=ac:63:be:11:22:33
uuid=6f1c2b3a-0000-1111-2222-333344445555
""".strip()

_RAW_SCAN = (
    "bssid / frequency / signal level / flags / ssid\n"
    "02:00:00:5a:9b:21\t5180\t-52\t[WPA2-PSK-CCMP][ESS]\tHarbour-Media\n"
    "24:5a:4c:83:7b:e4\t2437\t-71\t[SAE-CCMP][ESS]\tPixel_0042\n"
    "aa:bb:cc:dd:ee:ff\t2412\t-80\t[ESS]\tSams Room 2.4\n"
)


def _diag(**kw):
    kw.setdefault("step", "configure_wifi")
    kw.setdefault("error", "Association failed")
    kw.setdefault("probes", {})
    return S.build_provision_diagnostics(**kw)


def test_provision_diagnostics_leak_nothing_identifying():
    """
    The whole point is that this gets attached to a public issue, so the
    check is on the SERIALISED output rather than field by field. A leak
    through a probe nobody thought to parse is the one that gets missed.
    """
    out = json.dumps(_diag(
        probes={
            "props":      _RAW_PROPS,
            "wpa_status": _RAW_STATUS,
            "wpa_scan":   _RAW_SCAN,
            "storage":    "/dev/block/mmcblk0p23 5.0G 3.1G 1.9G 62% /data",
        },
        transcript=["Writing config for \"Harbour-Media\"…",
                    "Connected! IP: 10.99.1.188"],
        selected_ssid="Harbour-Media",
    ))
    for secret in ("Harbour-Media", "Pixel_0042", "Sams Room",
                   "SamsPhone-Bedroom", "10.99.1.188",
                   "02:00:00:5a:9b:21", "ac:63:be:11:22:33",
                   "6f1c2b3a"):
        assert secret not in out, f"{secret!r} reached the diagnostics file"


def test_the_radio_facts_survive_the_scan_redaction():
    """
    Names out, radio in. `[SAE-CCMP]` is the entire answer to #82 and the
    reason scan results are included at all, so a redaction that took the
    flags with the SSID would leave the probe pointless.
    """
    d = _diag(probes={"wpa_scan": _RAW_SCAN}, selected_ssid="Harbour-Media")
    rows = d["probes"]["wpa_scan"]
    assert len(rows) == 3, rows
    assert [r["flags"] for r in rows] == [
        "[WPA2-PSK-CCMP][ESS]", "[SAE-CCMP][ESS]", "[ESS]"]
    assert [r["freq"] for r in rows] == ["5180", "2437", "2412"]
    assert [r["network"] for r in rows] == ["network-1", "network-2", "network-3"]
    # Which one they were trying to join is unrecoverable once names are gone.
    assert [r["selected"] for r in rows] == [True, False, False]


def test_props_are_allowlisted_not_filtered():
    """A property nobody listed does not appear, whatever it is called."""
    d = _diag(probes={"props": _RAW_PROPS})
    props = d["probes"]["props"]
    assert props["ro.build.version.incremental"] == "272.6.8.0_user_680767620"
    assert props["ro.serialno"] == "G090LF6F7A8B9C0D"
    assert "net.hostname" not in props
    assert "dhcp.wlan0.ipaddress" not in props


def test_serials_are_kept():
    """
    Same call as the support bundle: nothing correlates without them, and
    they identify the reporter's own hardware to them.
    """
    assert "G090LF6F7A8B9C0D" in json.dumps(_diag(probes={"props": _RAW_PROPS}))


def test_an_unlisted_probe_is_dropped_whole():
    """
    The wizard posts from a browser talking to a device we know nothing about
    yet, so an unrecognised key is untrusted input, not a new feature.
    """
    d = _diag(probes={"logcat": "anything at all", "root": "uid=0(root)"})
    assert "logcat" not in d["probes"]
    assert d["probes"]["root"] == ["uid=0(root)"]


def test_missing_probes_are_named():
    """
    "The wizard did not ask" and "the device had nothing to say" need
    opposite next questions, so they must not look the same in the file.
    """
    d = _diag(probes={"root": "uid=0(root)"})
    assert "wpa_scan" in d["probes_missing"]
    assert "root" not in d["probes_missing"]


def test_a_probe_with_an_unexpected_shape_still_gets_scrubbed():
    """
    The parser is the thing most likely to be wrong about output nobody has
    seen, and these are by definition the devices behaving unusually. So the
    generic scrub runs regardless of whether a parser matched anything.
    """
    d = _diag(probes={"wpa_status": "garbage 10.99.1.188 aa:bb:cc:dd:ee:ff"})
    assert "10.99.1.188" not in json.dumps(d)
    assert "aa:bb:cc:dd:ee:ff" not in json.dumps(d)


def _wpa_ssid_txt(ssid: bytes) -> str:
    """wpa_supplicant 2.10's printf_encode, which is how it prints an SSID."""
    out = ""
    for c in ssid:
        if c == 0x22:   out += '\\"'
        elif c == 0x5c: out += "\\\\"
        elif c == 0x1b: out += "\\e"
        elif c == 0x0a: out += "\\n"
        elif c == 0x0d: out += "\\r"
        elif c == 0x09: out += "\\t"
        elif 32 <= c <= 126: out += chr(c)
        else: out += f"\\x{c:02x}"
    return out


# An SSID is 0-32 arbitrary bytes (IEEE 802.11). Each of these is a name the
# quote-matching scrub gets wrong or a form the cut has to survive.
_NET_LOG_SSIDS = [
    b"Harbour-Media",
    b"Bob's WiFi",                       # an apostrophe is NOT escaped
    b'Say "hi"',
    b"back\\slash",
    b"Caf\xc3\xa9",
    b"a' freq=2412 MHz) b",              # looks like the line's own tail
    b'x" auth_failures=1 duration=10 reason=FAKE',
    b"ssid",
    b" lead and trail ",
    b"10.99.1.188 aa:bb:cc:dd:ee:ff",
    b"W" * 32,
    b"",
]


def test_the_network_log_keeps_the_diagnosis_and_loses_every_name():
    """
    The lines are wpa_supplicant 2.10's own formats, read from its source,
    with each name printed the way it prints one.
    """
    for raw in _NET_LOG_SSIDS:
        name = _wpa_ssid_txt(raw)
        log = "\n".join([
            "[   7365] stage 11 reached",
            f"wlan0: Trying to associate with SSID '{name}'",
            f"wlan0: SME: Trying to authenticate with 02:00:00:5a:9b:22 (SSID='{name}' freq=5785 MHz)",
            f"wlan0: Trying to associate with 02:00:00:5a:9b:22 (SSID='{name}' freq=5785 MHz)",
            f'wlan0: CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="{name}" auth_failures=2 duration=20 reason=WRONG_KEY',
            f'wlan0: CTRL-EVENT-SSID-REENABLED id=0 ssid="{name}"',
            f"wlan0: connected to Access Point `{name}'",
            "wlan0: CTRL-EVENT-CONNECTED - Connection to 02:00:00:5a:9b:22 completed [id=0 id_str=]",
            "udhcpc: broadcasting discover",
            "udhcpc: lease of 10.99.1.91 obtained from 10.99.1.1, lease time 86400",
        ])
        got = _diag(probes={"net_log": log})["probes"]["net_log"]
        # The same nine lines whatever the name was: nothing of it survives,
        # and the channel, the refusal reason and the lease do.
        assert got == [
            "[   7365] stage 11 reached",
            "wlan0: Trying to associate with <network>",
            "wlan0: SME: Trying to authenticate with <mac> (<network> freq=5785 MHz)",
            "wlan0: Trying to associate with <mac> (<network> freq=5785 MHz)",
            "wlan0: CTRL-EVENT-SSID-TEMP-DISABLED id=0 <network> "
            "auth_failures=2 duration=20 reason=WRONG_KEY",
            "wlan0: CTRL-EVENT-SSID-REENABLED id=0 <network>",
            "wlan0: connected to <network>",
            "wlan0: CTRL-EVENT-CONNECTED - Connection to <mac> completed [id=0 id_str=]",
            "udhcpc: broadcasting discover",
            "udhcpc: lease of <ip> obtained from <ip>, lease time 86400",
        ], f"{raw!r}"


def test_the_network_log_is_capped():
    """The wizard tails it; the cap holds if something else posts."""
    got = _diag(probes={"net_log": "\n".join(f"line {i}" for i in range(1000))})
    assert len(got["probes"]["net_log"]) == S._NET_LOG_LINES
    assert got["probes"]["net_log"][-1] == "line 999"


def test_the_error_and_transcript_are_scrubbed_not_trusted():
    """
    Both are ours, but our error strings interpolate device output often
    enough that the distinction is not worth relying on.
    """
    d = _diag(error='Staged config does not contain ssid="Harbour-Media"',
              transcript=["Connected! IP: 10.99.1.188"])
    blob = json.dumps(d)
    assert "Harbour-Media" not in blob
    assert "10.99.1.188" not in blob


def test_the_wifi_name_leaves_every_line_the_wizard_prints_it_in():
    """
    The emOS flow prints the name bare, as `Joining X…` and `ssid=X`, so the
    quote rule missed both and the file named the reporter's network. Names
    with quotes in them end a quoted string early, so they go by value.
    """
    psk = "0123456789abcdef" * 4
    for name in ("Harbour-Media", "Bob's WiFi", 'The "Good" One', "Sams Room 2.4"):
        hexed = name.encode().hex()
        blob = json.dumps(_diag(
            error=(f'The device did not join "{name}" within 30s, and the network '
                   f"has been removed.\n\tssid={hexed}\n\tpsk={psk}\n\tscan_ssid=1"),
            transcript=[f"Joining {name}…",
                        f"  wpa_state=COMPLETED ssid={name}",
                        f"The Echo's radio saw \"{name}\" on 5 GHz",
                        f"  ssid={hexed}"],
            selected_ssid=name,
        ), ensure_ascii=False)
        for secret in (name, name.replace('"', '\\"'), hexed, psk,
                       "Bob", "Good", "Harbour", "Sams"):
            assert secret not in blob, f"{secret!r} reached the diagnostics file"
        assert "wpa_state=COMPLETED" in blob, "the diagnosis went with the name"
        assert "scan_ssid=1" in blob
        assert "within 30s" in blob


def test_a_network_the_echo_already_knew_is_removed_too():
    """It joined a saved network, not the one chosen, so only the log names it."""
    blob = json.dumps(_diag(
        error="The device associated to \"Bob's WiFi\" rather than \"Harbour-Media\"",
        transcript=["  wpa_state=COMPLETED ssid=Bob's WiFi"],
        selected_ssid="Harbour-Media"))
    assert "Bob" not in blob and "WiFi" not in blob and "Harbour" not in blob


def test_a_name_that_is_not_valid_text_still_makes_a_file():
    d = _diag(transcript=["Joining Caf\udce9 Net…"], selected_ssid="Caf\udce9 Net")
    assert d["transcript"] == ["Joining <network>…"]


def test_a_very_short_network_name_does_not_shred_the_log():
    d = _diag(transcript=["Joining a…", "a stage at a time"], selected_ssid="a")
    assert d["transcript"] == ["Joining <network>…", "a stage at a time"]


def test_the_controller_address_stays_out_of_a_bundle():
    """
    `controllerEndpoints` went out whole, for the fleet and for each Echo, in
    a file that says it holds no network identifiers. An Echo also logs the
    host it dials, bare.
    """
    eps = [{"host": "muse.samshouse.example", "port": 8767, "tls_port": 8770},
           {"host": "10.99.1.81", "port": 8767, "tls_port": 8770},
           {"host": "2001:db8::81", "port": 8767, "tls_port": 8770}]
    bundle = S.build(
        controller_version="v", devices=[Row({"device_id": "G090LF4D5E6F7A8B"})],
        fleet_config={"controllerEndpoints": eps}, schema_version=1, turns=[],
        metrics=[], counters=[],
        device_configs={"G090LF4D5E6F7A8B": {"controllerEndpoints": eps}},
        live_state={}, controller_log=["Endpoint muse.samshouse.example saved"],
        device_log=["[control] Static endpoint 1/3 (attempt 1/3): muse.samshouse.example:8767",
                    "[control] Static endpoint 3/3 (attempt 1/3): [2001:db8::81]:8767"])
    blob = json.dumps(bundle)
    for secret in ("samshouse", "10.99.1.81", "2001:db8"):
        assert secret not in blob, f"{secret!r} reached the bundle"
    kept = bundle["fleet_config"]["controllerEndpoints"]
    assert [e["host"] for e in kept] == ["<host>", "<ip>", "<ip>"]
    assert kept[0]["port"] == 8767, "the ports are the diagnosis"
    assert bundle["device_log_tail"][0].endswith("(attempt 1/3): <host>:8767")


def test_a_name_is_cut_on_every_line_of_an_entry():
    """One log entry can hold several lines, as an exception's does."""
    psk = "ab" * 32
    out = S.sanitise_log([f"Traceback\nssid=Harbour-Media\npsk={psk}\nValueError"])
    assert out == ["Traceback\nssid=<network>\npsk=<redacted>\nValueError"]


def test_quoted_strings_go_exactly_as_the_old_pattern_took_them():
    """The scan replaced a quadratic regex. Same answer, on every short mix."""
    old = re.compile(r"'(?:[^'\\]|\\.)*'" r'|"(?:[^"\\]|\\.)*"'
                     r"|'[^']*'" r'|"[^"]*"')
    for n in range(7):
        for chars in itertools.product("'\"\\a\n", repeat=n):
            ln = "".join(chars)
            assert S._redact_quoted(ln) == old.sub("<redacted>", ln), repr(ln)


def test_a_long_unclosed_string_is_scanned_once():
    ln = "'" + "\\'" * 200_000
    t0 = time.monotonic()
    S.sanitise_log([ln])
    assert time.monotonic() - t0 < 10, "quadratic: the old pattern took minutes"


def test_ipv6_goes_and_clock_times_stay():
    out = S.sanitise_log(["10:00:01 [INFO] peer fe80::1ff:fe23:4567:890a%wlan0 joined",
                          "from 2001:db8:0:1:2:3:4:5 at 23:59:59",
                          "std::string em_x::y 1:2:3"])
    assert out == ["10:00:01 [INFO] peer <ip> joined", "from <ip> at 23:59:59",
                   "std::string em_x::y 1:2:3"]


def test_no_transcripts_parameter_exists():
    """
    Same rule the support bundle has: speech must not become an opt-in,
    because a flag is a thing people tick. `transcript` here is the WIZARD's
    log, not speech, and there is no path for the latter.
    """
    params = set(inspect.signature(S.build_provision_diagnostics).parameters)
    assert "transcripts" not in params
    assert "stt_text" not in params
    assert "recordings" not in params


def test_the_wizard_probe_list_matches_the_allowlist():
    """
    `dashboard.jsx` collects the probes and `em_support` decides which survive,
    so the two lists must agree.

    Drift is silent in the direction that matters: a probe added to the wizard
    and not here is collected, posted, and dropped, so the operator waits for
    it, the file does not contain it, and nothing anywhere says so. The other
    direction just leaves a name in `probes_missing` forever.

    Parsed out of the JSX because the dashboard compiles to a single classic
    script with no module boundary to import across, the same reason
    CONFIG_SECTIONS is mirror-checked rather than shared.
    """
    jsx = (Path(__file__).resolve().parent.parent
           / "static" / "dashboard.jsx").read_text()
    in_jsx = set()
    # Two lists: one asked over ADB, one over the emOS serial console.
    for const in ("_PROVISION_PROBES", "_EMOS_PROBES"):
        block = re.search(rf"const {const} = \{{(.*?)\n  \}};", jsx, re.S)
        assert block, f"dashboard.jsx no longer defines {const}"
        in_jsx |= set(re.findall(r"^\s*([a-z_]+):", block.group(1), re.M))
    in_py = set(S._PROVISION_PROBES)

    assert not (in_jsx - in_py), (
        f"the wizard collects {sorted(in_jsx - in_py)}, which em_support drops "
        f"on arrival — add them to _PROVISION_PROBES")
    assert not (in_py - in_jsx), (
        f"em_support allows {sorted(in_py - in_jsx)}, which the wizard never "
        f"collects")


def test_home_assistant_display_names_are_redacted():
    """
    Ingress login provisions accounts from Home Assistant's user record, so
    the user table now holds names that were never typed into EchoMuse —
    and they contain spaces, unlike every local username. A multi-word name
    reaching a public issue is the same leak as #62's, from a new source.
    """
    accounts = {"Wil Bowes": "admin", "wil": "admin"}
    out = S.sanitise_log([
        "Ingress login: Wil Bowes (admin)",
        "Shell session opened by wil",
    ], accounts=accounts)
    joined = " ".join(out)
    assert "Wil Bowes" not in joined
    assert "wil" not in joined.replace("<admin>", "")
    assert joined.count("<admin>") == 2


def test_devices_carry_their_userspace_and_kernel():
    """#621: stored since schema v21/v23, but missing from the allowlist, so
    #566's bundle could not say which kernel the device booted. A device that
    never reported them (old firmware) simply has no such key."""
    reported = Row({
        "device_id": "G090LF4D5E6F7A8B", "approved": 1,
        "base_os": "emos", "kernel_arch": "armv7l",
        "kernel_release": "3.18.19-gecb8cb46060-dirty",
    })
    old = Row({"device_id": "G090LF7A8B9C0D1E", "approved": 1})
    bundle = S.build(
        controller_version="v2.24.1", devices=[reported, old],
        fleet_config={}, schema_version=26, turns=[], metrics=[], counters=[],
        device_configs={}, live_state={}, controller_log=[], device_log=[],
    )
    first, second = bundle["devices"]
    assert first["base_os"] == "emos"
    assert first["kernel_arch"] == "armv7l"
    assert first["kernel_release"] == "3.18.19-gecb8cb46060-dirty"
    for key in ("base_os", "kernel_arch", "kernel_release"):
        assert key not in second


def test_the_bundle_says_what_was_actually_being_logged():
    """
    #378: a bundle whose log tail is thin is ambiguous between "nothing
    happened" and "it was not being logged", and those want opposite
    investigations. `controller.log_levels` is the answer.

    It has to be the levels IN FORCE rather than the LOG_LEVELS string that
    was requested: a pair naming a logger that does not exist is dropped with
    a warning, and DEBUG sets the global level underneath whatever was asked
    for. A bundle quoting the request would be describing a controller that
    is not the one that wrote it.
    """
    bundle = _bundle()
    levels = bundle["controller"]["log_levels"]
    assert isinstance(levels, dict) and levels, (
        "a bundle must carry the levels in force; an empty one says nothing "
        "and the omission is the bug"
    )
    # DEBUG owns the global level and is always explicitly set, so the
    # baseline is always reportable.
    assert levels.get("root"), (
        "the root level is DEBUG's and is always set — without it a thin log "
        "tail cannot be told apart from a quiet setting"
    )
    for name, level in levels.items():
        assert "/" not in name and "\\" not in name, (
            f"{name!r} looks like a path — a bundle is attached to public "
            "issues and carries names only"
        )
        assert level in ("CRITICAL", "ERROR", "WARNING", "INFO", "DEBUG",
                         "NOTSET"), f"{name} has an unrenderable level {level!r}"


# ─── What the dashboard showed (format 3) ──────────────────────────────────

def _view():
    """merge_device's shape, with an identifier in every place one could hide."""
    return {
        "label": SECRETS["label"], "ip": SECRETS["ip"],
        "wake_word": True, "aecRef": "software", "linkTls": False,
        "linkTokenIssued": True,
        "listen": {"state": "degraded", "streams": False, "reason": "no_model"},
        "voiceSatellite": {"port": 6053, "listening": True, "haConnected": False},
        "linkQuality": {"verdict": "poor", "lossPct": 6.1, "minutes": [0.0, 6.1]},
        "linkRefused": f"token mismatch from {SECRETS['ip']}",
        "update_error": f"push failed: '{SECRETS['ssid']}' {SECRETS['bssid']}",
        "pairRequest": {"at": 1.0, "ip": SECRETS["ip"]},
        "sendspin": {"state": "playing", "synced": True, "clientId": SECRETS["token"],
                     "server": SECRETS["ip"], "group": SECRETS["label"]},
        "bleProxy": {"haConnected": True, "connections": 1, "peer": SECRETS["bssid"]},
        "wifi": {"pending": None, "last_result": {
            "ok": False, "ssid": SECRETS["ssid"], "at": 5.0,
            "error": f"could not join '{SECRETS['ssid']}'"}},
    }


def test_the_view_leaks_nothing_identifying():
    bundle = S.build(
        controller_version="v2.27.0", devices=[Row({"device_id": "G090"})],
        fleet_config={}, schema_version=33, turns=[], metrics=[], counters=[],
        device_configs={}, live_state={}, controller_log=[], device_log=[],
        views={"G090": _view()})
    text = S.to_json(bundle)
    for name in ("label", "ip", "ssid", "bssid", "token"):
        assert SECRETS[name] not in text, f"{name} leaked through the view"


def test_the_view_keeps_what_explains_a_fault():
    out = S.redact_view(_view())
    # #349: the Echo lights up and nothing answers.
    assert out["voiceSatellite"]["haConnected"] is False
    assert out["listen"] == {"state": "degraded", "streams": False, "reason": "no_model"}
    assert out["linkQuality"]["verdict"] == "poor"
    assert out["linkRefused"] == "token mismatch from <ip>"
    assert out["pairRequested"] is True
    assert out["sendspin"] == {"state": "playing", "synced": True}
    assert out["wifiChange"]["last"]["ok"] is False
    assert "join" in out["wifiChange"]["last"]["error"]


def test_a_missing_view_is_empty_not_an_error():
    assert S.redact_view(None) == {}


def test_view_fields_match_what_the_dashboard_builds():
    """An allowlisted key merge_device does not produce is dropped silently,
    the way the metric sums were."""
    import _sources
    src = _sources.def_source("merge_device")
    produced = set(re.findall(r'"(\w+)":\s', src))
    wanted = set(S._VIEW_FIELDS) | set(S._VIEW_NESTED) | set(S._VIEW_TEXT) | {"pairRequest", "wifi"}
    assert not wanted - produced, sorted(wanted - produced)


def test_ble_stats_keep_the_counters_and_lose_the_address():
    out = S.redact_stats({"cpuPct": 5, "ble": {
        "scanning": True, "advertsSeen": 40, "bdAddr": SECRETS["bssid"],
        "music": {"bursts": 3, "starvedMs": 0, "peer": SECRETS["bssid"]}}})
    assert out["ble"] == {"scanning": True, "advertsSeen": 40,
                          "music": {"bursts": 3, "starvedMs": 0}}


def test_the_owners_relay_is_not_named():
    """An Echo logs the relay's host in a failed dial, and it names the owner's
    own server."""
    out = S.sanitise_log(["[control] dial tcp: lookup my-relay.example.app: no such host"],
                         hosts=["my-relay.example.app"])
    assert "my-relay" not in out[0]
    import _sources
    assert "relay_host=" in _sources.code_only(_sources.def_source("_get_support_bundle"))
