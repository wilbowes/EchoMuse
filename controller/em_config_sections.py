"""
Config sections — the unit of fleet-vs-device scoping.

A device used to be all-or-nothing: `use_global_config` was one boolean, so
you either inherited the entire fleet config or overrode every key of it.
That got unwieldy as the config grew — wanting a device-specific ring scene
meant forking its mic gain, wake threshold and EQ too, and they then stopped
tracking fleet changes forever.

Scoping is now per section. A device stores the SET of sections it overrides;
its effective config is the fleet config with the device's own values layered
over it for those sections only. Everything else keeps following the fleet.

This module is the single source of truth for which key belongs to which
section. `controller/static/dashboard.jsx` carries a mirror of SECTIONS for
rendering, and tests/test_config_sections.py fails if the two drift or if any
config key ends up belonging to no section.
"""

# Section id → (display label, config keys). Ids are stored in the DB, so
# they are API surface: renaming one needs a migration. Labels are display
# only and must match the dashboard Stage titles.
SECTIONS: dict[str, dict] = {
    "playback": {
        "label": "Playback",
        "keys": ["eqBands", "eqLoudness", "duckDb", "responseLevel",
                 "limiterEnabled", "limiterThreshold", "limiterRelease",
                 "bassGuardEnabled", "bassGuardDb", "streamReply",
                 "volumeButtonSound"],
    },
    "wakeword": {
        "label": "Wake word",
        "keys": [
            "owwModel", "owwThreshold", "owwModel2", "owwThreshold2", "owwSpeexNs",
            "bargeInEnabled", "bargeInThreshold", "wakeArbitrationMs",
            "owwOnDevice", "wakeSound", "wakeSoundLevel", "followUpTimeoutS",
            "wakeClipCapture", "wakeClipMinScore", "wakeClipKeep",
        ],
    },
    "microphones": {
        "label": "Microphones",
        "keys": [
            "adcMicpga", "adcDigitalGain", "micGainDb",
            "beamformingEnabled", "beamAngle", "wakeMic",
            "aecEnabled", "aecDelayMs", "aecTailMs", "aecRefSource", "nsAsr",
            "saveUtterances",
        ],
    },
    "ring": {
        "label": "Ring",
        "keys": [
            "ledScene", "ledListenColor", "ledThinkColor",
            "ledFestive", "remoteVolumeArc",
            "meterAttack", "meterDecay", "meterFloor",
            "meterGamma", "meterRef", "meterCurve",
        ],
    },
    "advanced": {
        "label": "Advanced",
        "keys": [
            "agcEnabled", "vadThreshold", "vadSpeechMs", "vadSilenceMs",
            # Already the button-turn section; these decide whether they happen.
            "buttonSingleTapEvent", "buttonMultiTapMs",
            # Fleet-level in practice: a per-device console password would be a
            # management problem with no upside. It sits in a section like
            # every other key because the partition has to stay total.
            "consolePassword", "consoleTimeoutMin",
            # Fleet-only (FLEET_KEYS): shown here, never overridden per device.
            "controllerEndpoints",
        ],
    },
    "bluetooth": {
        "label": "Bluetooth",
        "keys": ["bleProxyEnabled", "bleProxyConnections"],
    },
    "sendspin": {
        "label": "Sendspin",
        "keys": ["sendspinEnabled", "sendspinUnpaired"],
    },
    "notifications": {
        "label": "Notification sounds",
        "keys": ["notificationWake", "notificationProcessing", "notificationCompletion",
                 "notificationError", "notificationProcessingEnabled",
                 "notificationCompletionEnabled", "notificationErrorEnabled",
                 "notificationVolume", "notificationDelayMs"],
    },
}

# Keys that live in the config dict but are NOT user-facing settings, and so
# belong to no section and are never fleet-inherited.
#
# startupVolume is persisted device STATE wearing a config key's clothes: the
# controller writes it automatically from every volume_state report, and the
# device re-applies it via SeedVolume on the first config push per run. That
# round trip is what makes volume survive a reboot, so the key has to stay —
# but it is not something you set, and it was never meaningfully editable
# (SeedVolume ignores later pushes, so the old dashboard slider did nothing
# until the device restarted and was overwritten by any real volume change).
# Fleet default 85 still does one real job: the starting point for a device
# that has never reported.
STATE_KEYS: frozenset[str] = frozenset({"startupVolume"})

# Keys that belong to a section for display but are never overridden per
# device: every device takes the fleet's value, whatever its scoping.
#
# controllerEndpoints is where Echos look for THIS controller. One device
# holding a different list is a device that goes somewhere else when its link
# drops, and nobody reading the fleet setting would know.
FLEET_KEYS: frozenset[str] = frozenset({"controllerEndpoints"})

# The opposite: keys that are ONLY ever one device's, set on that device by
# name and never inherited from the fleet, whatever the fleet holds. SSH is
# remote root on one Echo, so a fleet value must never be able to turn it on
# everywhere. Written only by POST /api/devices/{id}/ssh; a device without
# its own value gets DEVICE_KEY_DEFAULTS, which is off. wakeClipUpload sends
# audio from before each wake, so it too is one Echo's, by name
# (POST /api/devices/{id}/wake_clip).
DEVICE_KEY_DEFAULTS: dict = {"sshEnabled": False, "sshAuthorizedKeys": "",
                             "wakeClipUpload": False}
DEVICE_KEYS: frozenset[str] = frozenset(DEVICE_KEY_DEFAULTS)

SECTION_IDS: tuple[str, ...] = tuple(SECTIONS)


def keys_for(section_ids) -> set[str]:
    """Every config key a device overriding these sections may set. Unknown
    ids ignored; FLEET_KEYS are never included."""
    out: set[str] = set()
    for sid in section_ids or ():
        section = SECTIONS.get(sid)
        if section:
            out.update(section["keys"])
    return out - FLEET_KEYS


def normalise(section_ids) -> list[str]:
    """
    Filter to known section ids, in canonical SECTIONS order.

    Stored values survive a controller downgrade/upgrade, so an id we no
    longer recognise must be dropped rather than propagated — otherwise a
    stale id would silently widen or narrow an override.
    """
    if not section_ids:
        return []
    given = set(section_ids)
    return [sid for sid in SECTION_IDS if sid in given]


def merge(global_cfg: dict, device_cfg: dict, section_ids) -> dict:
    """
    Effective config: fleet, with the device's values layered over it for the
    sections it overrides.

    STATE_KEYS always come from the device when present, whatever the section
    scoping says — they are that device's own hardware state, and inheriting
    one from the fleet would mean a device coming back at another room's
    volume.
    """
    effective = dict(global_cfg)
    overridden = keys_for(section_ids)
    for key in overridden:
        if key in device_cfg:
            effective[key] = device_cfg[key]
    for key in STATE_KEYS:
        if key in device_cfg:
            effective[key] = device_cfg[key]
    for key, default in DEVICE_KEY_DEFAULTS.items():
        effective[key] = device_cfg.get(key, default)
    return effective


def summarise(section_ids) -> str:
    """Dashboard-facing one-liner for the Status panel's Config row."""
    n = len(normalise(section_ids))
    if n == 0:
        return "Fleet"
    return f"Local override ({n} of {len(SECTION_IDS)})"
