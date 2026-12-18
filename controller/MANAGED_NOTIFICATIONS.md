# Managed notifications through Home Assistant

Use the existing EchoMuse Controller ESPHome device. There is no additional
pairing, signing key, client library or Home Assistant integration. In
Developer Tools → Actions look for the two actions below. Replace the example
MAC suffix with the one shown by Home Assistant.

## Register or update profiles

Send the complete catalog for one source as a JSON string.

```yaml
action: esphome.echomuse_controller_managed_profiles_02ec00000001
data:
  source: laundry
  profiles: >-
    {"finished":{"label":"Laundry finished","dots":["*"],"color":[90,20,130],"motion":"pulse","period":4000,"sound":"Silent"}}
```

Omitting a profile removes it and its activations. Use `profiles: '{}'` to
remove this source's whole catalog. EchoMuse validates settings and stores
profiles locally. Reconcile them when configuration changes or HA reconnects.

## Activate, renew or clear

Send the complete active set for that source. Keys identify individual
notifications. Values reference registered profiles and priorities.

```yaml
action: esphome.echomuse_controller_managed_active_02ec00000001
data:
  source: laundry
  active: '{"load-123":"finished/medium"}'
```

Repeat every 40 seconds while the requests remain relevant. Requests expire
after 120 seconds without renewal. Omit an ID to clear it or send
`active: '{}'` to clear all indicators for that source. No notification
text is required. After controller restart, resend the current set.

## Limits and trust

The source is a logical name such as `laundry`, not an authenticated identity.
Choose 1–48 lowercase letters, digits, hyphens or underscores starting with
a letter. Use one writer per source. Anyone able to invoke these actions can
supply any source name. Restrict access to Home Assistant and the ESPHome
listener accordingly. No notification-specific authentication is performed.
Action dispatch is one-way. Verify acceptance under **Settings → Notifications →
Managed profiles** and **Active notifications**. Each update is limited to
512 entries and 65536 characters.

- IDs are 1–96 letters, digits, underscores, dots or hyphens, starting with
  a letter, digit or underscore. Use a different ID for a new revision.
- Each profile requires a label (1–100 characters) and dots, either
  `["*"]` or a list of lowercase 12-digit MACs. Optional RGB color must
  be visible. System color overrides take precedence.
- Pending overrides include motion (solid, pulse, flash, spin or rotate),
  period (400–10000 ms per cycle), sound (a controller chime name), volume
  (0–100), and frequency (one sound per 1–12 cycles). Flash is constrained
  to 800–1800 ms. Omit a field to inherit the system setting.
- Each activation selects critical, high, medium, low or minimum. The
  controller determines the numeric rank. Equal ranks rotate. Multiple
  notifications on the same profile and priority share a visual indicator.
- **Active notifications → Clear** suppresses that ID across renewals and
  restarts until the owner omits it. It does not acknowledge a message.
  **Disable** blocks the profile. A missed lease removes that integration's
  indicators after 120 seconds. Other integrations continue independently.
