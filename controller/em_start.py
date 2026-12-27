"""
em_start.py — Home Assistant add-on entrypoint

When running as a Home Assistant Supervisor add-on, options set in the add-on
UI land in /data/options.json rather than the environment. This translates
each option into the env var em_controller.py already reads (see
.env.example) and then execs into it directly, so em_controller.py itself
stays completely unaware of Home Assistant.

Outside the add-on (docker-compose, bare `python em_controller.py`),
/data/options.json doesn't exist and this is a no-op passthrough. Any env var
already set explicitly is left alone — options.json only fills in what's
missing.
"""

import json
import os
import sys
from pathlib import Path

import em_cacerts

OPTIONS_PATH = Path("/data/options.json")

# config.yaml's `options` keys map to env vars by uppercasing — kept as an
# explicit table rather than a blanket `.upper()`, so a renamed or removed
# add-on option is caught here rather than silently reaching em_controller.py
# under a name it does not read. options.json is generated from config.yaml's
# own schema, so a key missing from this table means those two files have
# drifted — a packaging bug, and one whose only other symptom is a setting
# that quietly does nothing.
OPTION_ENV_VARS = {
    "server_host": "SERVER_HOST",
    "server_port": "SERVER_PORT",
    "server_tls_port": "SERVER_TLS_PORT",
    "server_ip": "SERVER_IP",
    "mdns_name": "MDNS_NAME",
    "esphome_project_version": "ESPHOME_PROJECT_VERSION",
    "esphome_port_base": "EM_ESPHOME_PORT_BASE",
    "require_device_tls": "REQUIRE_DEVICE_TLS",
    "debug": "DEBUG",
    "log_levels": "LOG_LEVELS",
    "extra_ca_cert": "EM_EXTRA_CA_CERT",
    "tts_wait_timeout": "EM_TTS_WAIT_TIMEOUT",
    "follow_up_timeout": "EM_FOLLOW_UP_TIMEOUT",
}

# Options removed on 2026-12-25 because they did nothing: the database always
# holds these three, and the dashboard is where they are set. An install that
# saved them may still pass them, and that is not drift.
RETIRED_OPTIONS = {"oww_model", "oww_threshold", "device_approval"}

if OPTIONS_PATH.is_file():
    options = json.loads(OPTIONS_PATH.read_text(encoding="utf-8"))

    for key, value in options.items():
        if key in RETIRED_OPTIONS:
            continue
        env_key = OPTION_ENV_VARS.get(key)
        if env_key is None:
            # Warn rather than exit: the add-on failing to boot over one
            # stray key would be a worse outcome than the setting being
            # ignored, and this line names it in the add-on log either way.
            print(f"em_start: no env var mapped for add-on option {key!r} —"
                  " config.yaml and OPTION_ENV_VARS have drifted", flush=True)
            continue
        if value == "":
            # An unfilled required field (server_ip has no sane default) —
            # leave it unset so em_controller.py's own fallback applies
            # rather than handing it a literal empty string.
            continue
        if isinstance(value, bool):
            # em_controller.py checks `== "1"` (see REQUIRE_DEVICE_TLS in
            # .env.example) — Python's str(bool) would produce "True"/"False"
            # and silently leave every bool option permanently off.
            env_value = "1" if value else "0"
        else:
            env_value = str(value)
        os.environ.setdefault(env_key, env_value)

# Trust a private CA before starting, so BOTH TLS stacks see it — Python for
# the TTS fetch and GnuTLS-linked ffmpeg for media URLs. Done here rather than
# in em_controller because it is a property of the container, has to happen
# before anything opens a connection, and needs the root privileges this
# process still has.
#
# Failing hard is deliberate. The alternative is a controller that starts
# cleanly and then dies on every voice turn with a certificate error nobody
# connects back to this setting — the user set an option and it silently did
# not take.
_ca = os.environ.get("EM_EXTRA_CA_CERT", "").strip()
if _ca:
    try:
        print(f"em_start: {em_cacerts.install(_ca)}", flush=True)
    except em_cacerts.CATrustError as err:
        print(f"em_start: EM_EXTRA_CA_CERT — {err}", flush=True)
        sys.exit(1)

os.execvp("python3", ["python3", "-u", "em_controller.py"])
