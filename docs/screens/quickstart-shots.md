# Quickstart shot list

Screens for `docs/quickstart.md`. Each renders to
`docs/images/quickstart/<id>.png`. Callout numbers match the numbers in the
guide's step text. Targets are visible label text unless marked *(element)*.

Fixture defaults for every shot: one controller at `192.0.2.10`, plain port
8767, TLS port 8770, ESPHome base port 16001; the fake Echo is a Dot 2
(biscuit), serial ending `X0AB`, labelled `Kitchen` once approved; WiFi
networks `HomeNet` (WPA2, 2.4+5 GHz), `HomeNet-IoT` (WPA2), `Neighbour-6E`
(WPA3, greyed). Signed in as an admin through Home Assistant. Light theme.

| id | Guide step | How to reach it | Callouts |
|---|---|---|---|
| `dashboard-empty` | Stage 2, step 1 | Dashboard, no devices | 1 = ⚙ Settings button *(element)*: "Settings"; 2 = **Provision Device** tile: "Set up an Echo" |
| `settings-controller-address` | Stage 3, steps 1–4 | ⚙ → **Config** tab, scrolled to **Controller address** in **05 Advanced**; **Add address** clicked once (row prefilled 192.0.2.10 / 8767 / 8770) | 1 = **Config** tab: "Fleet settings"; 2 = **Add address**: "Add the address"; 3 = host input *(element)*: "Check this address". The 05 Advanced title is named in the text: it can't share a frame with the row. |
| `settings-save` | Stage 3, step 5 | As above, then scrolled to the foot of the Config tab | 1 = **Save & push to fleet**: "Save it" |
| `wizard-usb-blocked` | Stage 4, step 3 | Wizard step 1 with WebUSB unavailable on an `http://` origin (`navigator.usb` undefined, `isSecureContext` false, ingress mode) | 1 = the "USB is blocked" panel: "Page isn't secure" |
| `wizard-connect` | Stage 5, step 1 | Wizard opened, step 1 pending, nothing run | 1 = step list *(element)* with progress bar: "Eight steps"; 2 = **Wipe data and cache first** toggle: "Leave this off"; 3 = **Connect Device**: "Start here" |
| `wizard-step-failed` | Stage 5, intro | Step 3 Escrow Boot Image in error state with diagnostics captured (a non-input step, so Retry shows) | 1 = **This step failed** panel: "Why it failed"; 2 = **Retry**: "Try again first"; 3 = **Download diagnostics**: "For a bug report" |
| `wizard-escrow` | Stage 5, step 3 | Steps 1–3 done, step 4 current; transcript showing "Escrowed … MB" and "A copy has been downloaded…" | 1 = the "A copy has been downloaded to your computer" line: "Keep this file" |
| `wizard-install` | Stage 5, step 4 | Step 4 current, pending | 1 = **Install latest from GitHub**: "Install EchoMuse" |
| `wizard-build` | Stage 5, step 5 | Step 5 running by itself (it auto-starts when step 4 finishes; no button in a normal run) | 1 = "Working on this step…" status: "Build emOS" |
| `wizard-flash` | Stage 5, step 6 | Step 6 current, pending | 1 = **Flash emOS**: "Writes to the Echo" |
| `wizard-reboot` | Stage 5, step 7 | Step 7 current, pending, ADB still attached | 1 = **What you do** panel: "Read first"; 2 = **Reboot and Connect Console**: "Reboot into emOS"; 3 = **The ring** list: "What the ring means" |
| `wizard-wifi` | Stage 5, step 8 | Step 8 current, scan done, `HomeNet` selected, password typed (masked) | 1 = **Scan for networks**: "Scan"; 2 = network list *(element)*: "Pick your network"; 3 = **Password** input: "WiFi password"; 4 = **Connect**: "Join"; 5 = **Skip (already connected)**: "Already on WiFi" |
| `wizard-done` | Stage 5, step 8 (item 5) | All 8 steps done; transcript ends with PROVISIONING COMPLETE and the NEXT/THEN lines | 1 = **Done**: "Close the wizard" |
| `dashboard-pending` | Stage 6, step 1 | Dashboard with the fake Echo connected and unapproved | 1 = **Pending Approval · 1** heading: "Waiting for you"; 2 = the pending card *(element)*: "Open it" |
| `approve` | Stage 6, steps 1–3 | Pending card clicked; Label typed as `Kitchen` | 1 = **Action required** banner: "Needs approval"; 2 = **Label** input: "Name it"; 3 = **Approve & Add to Fleet**: "Approve" |
| `device-status` | Stage 7, step 3 | `Kitchen` approved, connected over TLS with token, HA connected on 16001; **Status** tab | 1 = **Voice assistant** row: "HA connected"; 2 = **Status** row: "Online"; 3 = **Link** row: "Encrypted link" |
| `device-wake-word` | Stage 8, step 1 | `Kitchen` → **Config** tab, scrolled to **Wake word detection** in **02 Wake word**; listen state `local`, owwOnDevice `on`, model `hey_jarvis_v0.1` | 1 = **On this Echo** option: "Listens on the Echo"; 2 = the "Now: listening privately…" line: "Private until woken". The Hey Jarvis tile is named in the text: it is a screen above. |

17 screens.
