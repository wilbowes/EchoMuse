# Echo Device Card

Every Echo has a card in the EchoMuse dashboard. This page explains what
each part of the card shows, and when a reading means you need to act.
For step-by-step fixes, go to [Fixing common problems](fixing-problems.md).

These words come up throughout this page:

- The **controller** is the EchoMuse App running inside Home Assistant. It
  manages your Echoes, serves this dashboard and passes what you say on to
  Home Assistant.
- Your **fleet** is all your Echoes together. The examples use three:
  Kitchen, Bedroom and Lounge.
- A **section** is one of the seven numbered groups of settings on the
  Config tab, such as **02 Wake word**. Each section has a **Scope**
  switch. With the switch set to **Fleet**, the section follows the
  fleet's settings. With it set to **Device**, the section keeps this
  Echo's own settings. [Scope](#scope-fleet-or-device) has the details.
- **Link** appears twice on the Status tab. The Link row, in the Device
  panel, shows whether the connection is encrypted. The Link tile, in the
  Resources panel, shows the WiFi connection.

Times on the card are in your computer's time zone, and most of them show
no date.

---

## Open the card

On the dashboard, under **Devices · 3**, select an Echo's tile (1). The
card opens on its **Status** tab. The ⚙ at the top right opens
**Settings** (2), which holds the fleet's settings, users and support
tools.

<img src="images/device-card/dashboard-devices.png" width="720" alt="The dashboard with three Echoes">

## The top of the card

<img src="images/device-card/device-card-open.png" width="720" alt="The top of Kitchen's card">

#### Ring drawing (1)

The dashboard's own drawing of the Echo's ring, coloured by the Echo's
state. The real ring on the Echo doesn't always match the drawing. While
the Echo is thinking, the real ring shows a green spinner.

The ring drawing's colours:

- Dim, dark green: idle, as in the picture
- Green: listening
- Amber: thinking
- Blue: speaking
- Red: muted
- Orange: offline
- Flashing violet: during **Identify**.

#### Label (2)

The Echo's name. To rename the Echo, select the label, type a new name (up
to 32 characters), then press Enter or select the **Save** button.

#### Info line (3)

The Echo's IP address, serial number, firmware version, operating system
and kernel version. The firmware is the EchoMuse program running on the
Echo. emOS is the small operating system EchoMuse installs in place of
Amazon's. The kernel is the core of the operating system; its version is
only useful to whoever's helping you.

When newer firmware exists, the words **Update available** appear in amber
at the end of the line. In a narrow window they're shortened to
**Update…**, as here. When the Echo is offline, the line shows the last
address the Echo had, followed by `(last seen)`.

#### State display (4)

The Echo's current state in capitals: idle, listening, thinking, speaking,
muted or offline.

#### Identify (5)

Flashes the Echo's whole ring violet for 30 seconds, over everything else,
including the red mute ring. While it runs, the button reads
**Flashing…**. If there's no button at all, the Echo is offline. If the
button is pale, with a tooltip saying that this firmware can't flash its
ring on request, the Echo's firmware needs updating.

#### 🗑 (6)

Deletes the Echo. Read [Delete an Echo](#delete-an-echo) first.

#### × (7)

Closes the card. Selecting anywhere outside the card also closes it.

#### Tabs (8)

The card's six tabs. Each one has its own section on this page, from
Status to Logs.

This page assumes you're the dashboard's admin. The first person to open
the dashboard becomes its admin. Anyone else sees only the Status,
Activity, Config and Logs tabs, and can't change anything until you
promote them under **Settings → Users**. An Echo that's waiting for
approval shows only the approval form; see
[Quick Start Stage 6](quickstart.md#stage-6--approve-the-echo).

---

## Status

This tab answers two questions: is this Echo healthy, and can it do its
job?

<img src="images/device-card/device-status.png" width="720" alt="Kitchen's Status tab">

### Device panel

Three rows are plain facts:

- **IP**: the Echo's address on your network.
- **Firmware**: the version of the EchoMuse program.
- **WiFi network**: the network the Echo joined.

#### Voice assistant (1)

Whether Home Assistant is connected to the Echo. The row reads one of
these:

- **HA connected · port 16001** (green): Home Assistant is connected, so
  the Echo can answer.
- **Waiting for HA** (amber): the controller is ready, but Home Assistant
  hasn't connected. When you say the wake word, the ring lights up, then
  nothing happens.
- **Port down** (amber): the controller's port for this Echo isn't open,
  so Home Assistant can't reach the Echo.
- **No satellite server** (red): the controller has no port for this Echo
  at all.

The row also shows the Echo's port: the number Home Assistant uses to
reach this Echo through the controller. Each Echo has its own port. On the
standard App, the first Echo gets port 16001, the next gets 16002, and so
on. On the Early Access App, the numbers start at 16101.

#### Status (2)

Reads **Online**, or **Offline · last seen** and how long ago.

#### Volume

The Echo's current volume. This row only shows the volume; to change it,
use the Echo's buttons or Home Assistant.

#### Link (3)

Whether the connection between the Echo and the controller is encrypted.
The Link tile (WiFi), under Resources, is a different reading. The row
reads one of these:

- **wss (TLS)** (green): encrypted. The Echo also proved who it is with
  its **token**, a secret key the controller gave it during setup.
- **wss (TLS) · no token** (amber): encrypted, but the controller has no
  token on record for the Echo.
- **plain ws** (amber): not encrypted.
- **Refused:** and a reason (red): the controller is turning the Echo
  away, usually because its key doesn't match. The Echo stays offline
  until it's paired again. The tooltip says to [pair](#pairing) it first,
  and to delete it and approve it again only if no pairing prompt appears.
- **—**: the Echo is offline.

#### Flash wear

How worn the Echo's built-in storage is, as the storage chip reports it.

#### Last boot

Why the Echo last started, and how long ago. `reboot` means an ordinary
restart.

#### Config (4)

Reads **Fleet** if all the Echo's settings follow the fleet. Otherwise it
reads, for example, **Local override (1 of 7)**, which says how many of
the seven sections have their own settings on this Echo. This row
summarises the [Config tab](#config).

#### Pairing

Pairing gives an Echo a new token and an encrypted link. It works even
while the Echo can't otherwise connect. When an Echo asks to pair, or
needs pairing, a prompt appears at the bottom of the Device panel, and the
Echo's tile shows **PAIRING**. The prompt reads one of these:

- **Wants to pair. Approve only if you just held its button.** This
  prompt appears after someone holds the Echo's action button for 7
  seconds, or 5 seconds on firmware older than v2.19.0. The Echo keeps
  asking for two minutes. Select the **Approve pairing** button only if
  you held the action button yourself, just now.
- **Not paired. Its firmware cannot ask, so pair it from here.** This
  prompt appears for an unencrypted Echo with older firmware. Select the
  **Pair** button.

When pairing is done, the Link row reads **wss (TLS)** and the prompt
disappears.

### Resources panel

#### Resources (5)

The **CPU**, **RAM** and **Storage** bars show how much of each is in use.
On **CPU**, `2/4 cores` means two of the Echo's four processor cores are
switched on right now, and `27%` is how busy those two cores are.

#### Link (6)

The Link tile (WiFi). It shows:

- the WiFi signal strength in dBm (decibel-milliwatts). Numbers closer to
  zero are stronger: -50 dBm is strong, and -85 dBm is weak.
- the signal bars
- the WiFi band, `2.4GHz` or `5GHz`
- the **packet loss**: the share of data that didn't arrive and had to be
  resent.

The tile's colour follows the packet loss over the last ten minutes.
Hover over the tile to see **Link: Good**, **Fair** or **Poor**. The tile
can be amber even with full bars, if data is being lost.

#### Latency (7)

The time a message takes to go from the controller to the Echo and back.

#### Temp (8)

The CPU temperature. If another sensor in the Echo reads more than a
degree warmer, its reading appears next to the main one, marked `max`. The
`max` reading is for information only.

If the words **throttled 2/4** appear in red, the chip has limited itself
to two of its four cores to cool down, so it has less to work with. That's
a different thing from CPU's `2/4 cores`, which only says how many cores
are switched on.

#### Link quality · last 30 min (9)

One block per minute, with the newest on the right, coloured by that
minute's loss. Grey means there was no reading that minute. Hover over a
block for its figure.

### When to worry

#### Status row

- **Normal:** it reads **Online**.
- **Worry when:** it shows **Offline** for more than a few minutes.
- **What to do:** check the Echo's power. An orange pulse on the ring
  means the Echo can't find the controller.

#### Voice assistant row

- **Normal:** it reads **HA connected**.
- **Worry when:** it stays on **Waiting for HA**, **Port down** or **No
  satellite server**.
- **What to do:** for **Waiting for HA**, see below. For **Port down** or
  **No satellite server**, the Echo can't answer anyone, so
  [get help](fixing-problems.md#get-help-with-a-problem).

If it stays on **Waiting for HA**, either Home Assistant hasn't added the
Echo, or Home Assistant holds an old entry for the Echo. In Home
Assistant, go to **Settings → Devices & services**. Add the Echo if it's
offered, or delete its old entry under **ESPHome** and add it again
([Quick Start Stage 7](quickstart.md#stage-7--add-the-echo-to-home-assistant)).
ESPHome is the Home Assistant integration that connects to the Echoes.

#### Link row (encryption)

- **Normal:** it reads **wss (TLS)**.
- **Worry when:** it reads **plain ws**, ends in **no token**, or reads
  **Refused:**.
- **What to do:** [pair it](#pairing). For **Refused:**, pair it first.

Only if no pairing prompt appears for a **Refused:** Echo,
[delete](#delete-an-echo) the Echo and approve it again. Deleting may
change the Echo's entity IDs in Home Assistant, which are the names
automations use for the Echo.

#### CPU, RAM and Storage

- **Normal:** green. A steady CPU figure is normal: the Echo listens for
  its wake word all the time, which keeps the CPU working even when the
  Echo is idle.
- **Worry when:** the percentage passes 65% (amber) or 85% (red). For
  CPU, that's the percentage on the bar (27% in the picture).
- **What to do:** if a bar stays red, mention it when you ask for help.

#### Link tile (WiFi)

- **Normal:** green, which means under 1% loss.
- **Worry when:** it's amber at 1–5% loss, or red at 5% or more.
- **What to do:** [fix a weak or lossy WiFi link](fixing-problems.md#fix-a-weak-or-lossy-wifi-link).

#### Latency

- **Normal:** under 200 ms.
- **Worry when:** it's amber from 200 ms, or red from 1 s.
- **What to do:** look at the Link tile and the Link quality strip under
  it.

#### Temp

- **Normal:** green, under 70°C. An idle Echo usually reads 30–39°C; the
  picture shows 33.5°C.
- **Worry when:** the main figure (not `max`) reaches 70°C (amber) or
  85°C (red), or the words **throttled 2/4** appear in red.
- **What to do:** give the Echo room, and mention it if you ask for help.

#### Flash wear row

- **Normal:** green, for example `0–10% used · normal`.
- **Worry when:** it's amber when it reads `80–90% used`, or when it says
  `warning`. It's red when it says `urgent` or `past rated life`.
- **What to do:** nothing you can do here fixes it. The storage is near
  the end of its rated life; mention it when you ask for help.

#### Last boot row

- **Normal:** shown in green, or followed by `(clean restart)`.
- **Worry when:** the reason turns amber when it names a freeze, a crash
  or overheating. Some Echoes report every restart the same way, so an
  amber reason isn't always a fault (see the reasons below).
- **What to do:** one amber reason on its own can be a one-off. If the
  Echo keeps restarting when nobody restarted it,
  [get help](fixing-problems.md#get-help-with-a-problem).

<details>
<summary>Last boot reasons</summary>

On Echoes running emOS, and on the Echo Dot 3rd gen, an amber `wdt` can be
an ordinary restart. These Echoes report every restart as
`wdt_by_pass_pwk`, and show `(clean restart)` only when the previous run's
kernel log was saved and ended cleanly. The kernel log is the operating
system's own record of that run.

The reasons themselves: a freeze shows as `wdt` or `watchdog`, a crash as
`panic` or `crash`, and overheating as `thermal`.

</details>

The **Flash wear** and **Last boot** rows read `—` on firmware that
doesn't report them. On older storage chips, the **Flash wear** row reads
`not reported by this part`. Neither is a fault.

### Bluetooth proxy

When Bluetooth is turned on in the **06 Bluetooth** section, the Status
tab adds a **Bluetooth proxy** panel. Watch the panel's **HCI errors /
restarts** figure. HCI is the connection between the Echo's processor and
its Bluetooth radio, and this figure counts the radio's faults and
restarts. The figure turns amber above zero, because restarting the radio
also disturbs the Echo's WiFi.

---

## Activity

This tab shows the Echo's voice history. A **turn** is one request, from
the wake word or button press to the end of the reply. The tab refreshes
every ten seconds. The panel title shows the wake word and its threshold,
for example **Voice activity — Hey Jarvis @ 0.50**. The **threshold** is
the score, from 0 to 1, that a sound must reach to count as the wake word.

<img src="images/device-card/device-activity.png" width="720" alt="Kitchen's Activity tab, with six turns">

#### State (1)

The same as the state display at the top of the card.

#### Turns (last 50) (2)

The number of turns in the list, up to 50.

#### Success (3)

The share of those turns that ended **ok**.

#### Median reply (4)

For **ok** turns, the typical time from the start of the turn until Home
Assistant has its reply ready. It includes your own speaking time.

#### Near-misses (5)

When **Wake word detection** is set to **On this Echo**, as here, this
reads **—**. **On this Echo** is the default setting: the Echo listens for
its own wake word, and the controller never hears the audio. When the
setting is **On the controller**, this figure counts sounds that came
close to the threshold without reaching it. The count covers the time
since the Echo last reconnected.

#### Underruns (6)

The number of times the speaker ran out of reply audio mid-stream, which
you hear as a skip.

#### Turns (7) and how they ended (8)

Each row (7) is one turn, newest first. A row shows the time (hours and
minutes, no date), a bar, the total time, and how the turn ended (8). The
bar has three parts, each in its own colour, with a key above the list:

- **Listening** (blue): until you stopped speaking
- **Transcribe** (green): Home Assistant turning your speech into text
- **Respond** (amber): Home Assistant preparing its reply.

A missed wake leaves no row.

#### The detail line

Hover the mouse over a row to see its detail line. On a tablet, tapping a
row may or may not show the detail line, depending on the browser. If
tapping doesn't work, use a computer. The detail line starts with what
began the turn:

| Starts with | Meaning |
|---|---|
| `wakeword-dev(0.520)` | The Echo heard its wake word itself (the default), with that score. |
| `wakeword(…)` | The controller heard the wake word. |
| `button` | Someone pressed the action button. |
| `barge-in` | Someone said the wake word while the Echo was replying, to interrupt it (a **barge-in**). |
| `continuation` | Home Assistant asked a follow-up question. |
| `start_conversation` | A Home Assistant automation or script started the turn. |

Next come each part's time and the total. A second line gives the wake
word model and the score against the threshold; `thr` is short for
threshold. The second line also shows a `noise floor`, a measure of
background sound. You can ignore this number. Last, in quotes, is what Home
Assistant heard, if anything. In the picture, the mouse is over a turn
that ended with **no speech**. That turn woke on a score of 0.520 against
a threshold of 0.50. It listened for five seconds and heard nobody, so its
whole bar is the Listening part.

Every ending except **ok** shows in amber and lowers the **Success**
figure. That includes three endings that aren't faults: **silent reply**,
**answered** and **superseded**.

<details>
<summary>Every way a turn can end</summary>

- **ok** (green): the Echo answered.
- **no speech**: the Echo woke, but nobody spoke.
- **no ha**: Home Assistant wasn't connected.
- **barged**: cut off by a barge-in. The new turn is the row above it.
- **cancelled**: stopped, usually by the action button.
- **muted**: stopped by the mute button.
- **silent reply**: Home Assistant had nothing to say.
- **answered**: Home Assistant asked a question and got its answer.
- **superseded**: Home Assistant ended the turn to do something else on
  this Echo.
- **no tts**: no spoken reply came back.
- **tts error**: fetching or playing the reply failed.
- **timeout**: Home Assistant took too long.
- **stream timeout**: listening reached its 20-second limit.
- **pipeline refused**: Home Assistant ended the turn without running it.
  It does this while it's setting the Echo up as one of its voice devices.

</details>

#### Recordings

When the **Save utterances** setting is turned on, the controller keeps
the microphone audio of the last ten turns. The setting is in the advanced
settings of the **03 Microphones** section. Select the **▶** button to
play a recording, or the **⤓** button to download it as a WAV file. The
recording is what speech-to-text received.

#### Wake-word samples

When the **Save wake-word samples** setting is turned on in the **02 Wake
word** section, a list of clips appears under the turns. You label these
clips to train a custom wake word. The setting is available only when
detection is set to **On the controller**.
[configuration.md](configuration.md#wake-word-sample-capture) has more.

### When to worry

#### Success

- **Normal:** 80% or more.
- **Worry when:** the figure is under 80% (amber).
- **What to do:** first read how the failed turns ended. A run of **no
  ha** means Home Assistant isn't connected.

#### A wake you didn't make

- **Worry when:** a wake you didn't make appears in the list, often as
  **no speech**.
- **What to do:** see [It woke when nobody spoke](fixing-problems.md#it-woke-when-nobody-spoke).

#### No row for a request

- **Worry when:** there's no row for a request you made. The Echo didn't
  wake.
- **What to do:** see [It didn't hear me](fixing-problems.md#it-didnt-hear-me).

#### Underruns

- **Worry when:** there are several, and the Link tile on Status is amber
  or red.
- **What to do:** this points to WiFi trouble; see the Link tile on
  [Status](#resources-panel).

#### Median reply

- **Normal:** there's no set range.
- **Worry when:** one colour fills most of the bar on most turns, or one
  Echo is slower than the rest.
- **What to do:** all Echoes share one Home Assistant. If one Echo is
  slow, check its Link tile. If all of them are slow, check Home
  Assistant's voice settings.

---

## Config

This tab holds this Echo's settings. At the top are the Echo's WiFi
settings, then a summary of which sections follow the fleet. Then come the
seven sections:

- **01 Playback**
- **02 Wake word**
- **03 Microphones**
- **04 Ring**
- **05 Advanced**
- **06 Bluetooth**
- **07 Sendspin**

The headings under [On-screen terms](#on-screen-terms) give each term's
section number, such as (02). Every setting is explained in
[configuration.md](configuration.md). The **Config** row on the Status tab
summarises this tab, and **Settings → Config** holds the fleet's settings.

<img src="images/device-card/device-config-wifi.png" width="720" alt="Kitchen's Config tab as it opens">

### Network (WiFi)

The WiFi settings always belong to this Echo alone. The **Current
connection** area (1) shows the network, address and signal. The
**Visible networks** list (2) shows the networks the Echo can see after
you select the **Scan** button. The **Change network** area (3) moves the
Echo to another network. Areas 2 and 3 show only to an admin; anyone else
sees a note saying that changing the WiFi needs an admin account. For the
steps, see
[Move an Echo to a new WiFi network](fixing-problems.md#move-an-echo-to-a-new-wifi-network).

### Scope: fleet or device

<img src="images/device-card/device-config-scope.png" width="720" alt="Kitchen's Config tab, with Playback set to Device">

Each section has a **Scope** switch (2) in its header, with two settings:

- **Fleet**: the section follows the fleet settings in **Settings →
  Config**, now and later. The section is dimmed and can't be clicked
  here.
- **Device**: the section holds this Echo's own settings. Fleet changes
  stop reaching that section.

The summary box (1) reads **Following fleet config** when every section
follows the fleet. Otherwise it reads, for example, **Local override (1 of
7)**, and names the sections that have their own settings. The **Revert
all to fleet** button hands all sections back to the fleet.

After any change, the **Push config** button (3) and the **Cancel** button
appear at the foot of the tab. Push config sends the change to the Echo at
once, with no restart. Cancel throws away every change since the last
push. When you hand a section back to **Fleet**, the section loses its own
values. If you switch it to **Device** later, it starts from the fleet's
values.

<img src="images/device-card/device-config-push.png" width="720" alt="Push config at the foot of the Config tab">

Each section header also has badges, to the left of the **Scope** switch.
The badges (**CONTROLLER**, **SPEAKER**, **DEVICE**) say where that
section's settings take effect. They aren't buttons, and they don't set
the scope.

If a control is greyed out with the note **needs newer firmware on this
Echo**, the Echo needs a
[firmware update](fixing-problems.md#update-an-echo-and-recover-if-it-goes-wrong).

### On-screen terms

#### parametric EQ (01)

The faders that shape bass and treble.

#### Duck depth (01)

How far music drops while the Echo speaks over it.

#### Response level (01)

A boost that makes replies louder than the rest of the Echo's sound at the
same volume. The options are **Low (normal)**, which is the default and
the quietest; **Medium (+6 dB)**; and **High (+12 dB)**. Near maximum
volume the boost gets smaller, and at maximum it adds nothing.

#### Sensitivity (02)

The slider that sets the wake threshold. It's at the top of the right-hand
column, with its **Precise** end at the left and its **Eager** end at the
right. Moving it toward the Eager end lowers the threshold. The arrow keys
move it one step (0.025).
[It didn't hear me](fixing-problems.md#it-didnt-hear-me) has a picture of
it.

#### Barge-in, Barge threshold (02)

Whether the wake word can interrupt a reply, and the separate threshold
used while the Echo is speaking.

#### 02 description

The section's own description can be misleading: it starts "openwakeword
scores…" and talks about the **On the controller** mode. With the default
option, **On this Echo**, the Echo does the listening itself. Sensitivity
works the same way in both modes.

#### 05 Advanced

Holds the action button's settings, the USB console password and idle
timeout, SSH (a way to log in to the Echo over the network), the
**Controller address** list, and the speech gate. The speech gate uses a
loudness measure, shown as **RMS**. Change the speech gate only if a
helper asks you to.

The badge **BUTTON TURNS ONLY** means the processing and speech gate
settings here apply only to turns you start with the action button. The
other settings in this section (action button, console, SSH, controller
address) work as usual.

#### 06 Bluetooth

Passes nearby Bluetooth sensors to Home Assistant. The section's
description has a warning that only matters on an Echo still running
FireOS, which is Amazon's own software. The warning says the section
permanently switches the Dot's Bluetooth chip away from Android's
Bluetooth software. On a FireOS Echo, Amazon's Bluetooth is switched off,
so pairing a speaker through Amazon's software stops working. EchoMuse
doesn't use Amazon's Bluetooth, and emOS has nothing to switch off.

#### 07 Sendspin

Lets Music Assistant, a music server that works with Home Assistant, play
to the Echo in sync with other speakers.

### When to worry

#### A control doesn't respond

Its section is set to **Fleet**, or the control is greyed out because it
needs newer firmware.

#### A fleet change didn't reach this Echo

That section is set to **Device** on this Echo. The **Config** row on
Status shows this.

#### The Now: line (02)

The line under **Wake word detection** says what the Echo is doing right
now.

- **Normal:** it reads **Now: listening privately**. Nothing leaves the Echo until
  it hears the wake word.
- **Worry when:** it reads **Now: button only —**, or **Now: streaming
  continuously** while **On this Echo** is chosen.
- **What to do:** read the rest of the line, which says why. For **button
  only**, check [On-device wake word](#on-device-wake-word).

**Now: button only —** means the Echo can't run its wake word.

**Now: streaming continuously** means the Echo sends its microphone to
the controller all the time. That's what **On the controller** does. If
the Echo still streams with **On this Echo** chosen, either its firmware
is too old for private listening, so update the firmware, or it's still
switching over. [listening.md](listening.md) has the rules.

---

## Console

> [!CAUTION]
> **The Console is a root shell on the Echo**: a command line with full
> control of the Echo. Every command runs **as root**, the account that's
> allowed to do anything. Nothing asks you to confirm, and nothing can be
> undone. A wrong command can delete EchoMuse or its settings, wipe the
> Echo's saved WiFi so it can't reconnect, or damage its boot partition.
> The boot partition is the part of storage that decides what the Echo
> starts. An Echo that can't start needs TWRP, a USB cable and the setup
> wizard to recover. TWRP is the recovery mode used during setup.
>
> The Console is there so you can follow instructions from someone helping
> you. **Only type commands you've been given for this problem, and only
> if you understand what they're for.** Ask the helper to post the command
> in the GitHub issue or in one of our Discord's public channels, where
> others can check it. Don't run commands sent in a private message. Never
> paste a command from a source you don't trust, and don't experiment.

<img src="images/device-card/device-console.png" width="720" alt="Kitchen's Console tab">

The terminal (1) opens with `shell — ` followed by the serial number, then
a prompt (2). On emOS the prompt reads `root@emos:/ #`; the `#` means
you're root.

#### Judging a command

Read-only commands, which only look at things, are the usual first
request: `cat`, `ls`, `ps`, `df`, `dmesg`, `logcat`, `getprop`, `uname`,
`tail`. Stop and ask why before running anything that:

- deletes, moves or overwrites (`rm`, `mv`, `cp`, `dd`, `mkfs`, or a `>`
  anywhere, which replaces a file)
- touches storage (`mount`, `/dev/block`, `flash`)
- restarts or stops things (`reboot`, `kill`, `stop`, `setprop`)
- downloads and runs something (`wget`, `curl`, `| sh`).

#### Private output

Don't paste the contents of `/data/emos/wpa.conf` or
`/data/misc/wifi/wpa_supplicant.conf`, which hold your WiFi name and
password. Don't paste `/data/local/etc/echomuse/token` either, which holds
the Echo's key. In public posts, also leave out IP addresses and WiFi
names.

#### Copying

On any computer, select the text with the mouse, then right-click and
choose **Copy**. On a Mac, ⌘C also works. Don't press Ctrl+C in the
terminal: it stops the running command on the Echo. If copying doesn't
work, take a screenshot. The terminal keeps the last 5,000 lines; scroll
up with the mouse wheel to see earlier output. For long output, ask the
helper for a shorter form of the command, for example one ending in
`| tail -n 40`, which shows only the last 40 lines.

#### Ending a session

Leaving the Console tab or closing the card ends the session and stops
anything running in it. Every session shows in the **Logs** tab as a
line starting **Shell session opened by** or **closed by**, with the
account name.

<details>
<summary>Console messages</summary>

- **Device offline — console unavailable**: the Echo is offline.
- **connection error**: the terminal's connection failed. One cause is an
  update being sent to the Echo: wait for the update to finish, then open
  the tab again.
- **disconnected**: the session ended, for example because an update or a
  file transfer started.
- **This Echo did not open a shell.**: the Echo didn't answer the request.
  Try again. If it happens again,
  [get help](fixing-problems.md#get-help-with-a-problem).
- A line starting **[firmware has no PTY support**: the Echo has older
  firmware. You type one whole line at a time, and the arrow keys don't
  work. A firmware update gives you a full terminal.

</details>

---

## Updates

An Echo runs two pieces of software that update separately: its
**firmware** (the EchoMuse program) and **emOS** (the operating system
underneath). The tab checks for new releases when you open it, and every
30 seconds after that.

<img src="images/device-card/device-updates.png" width="720" alt="Kitchen's Updates tab with newer firmware available">

### Firmware

#### On device (1)

The version the Echo runs now; here it's v2.19.0. It's green when it's
current, and amber when an update is waiting.

#### Available (2)

The newest release; here it's v2.20.0.

#### Rollback slot

The version the Echo ran before its last update; here it's v2.18.1. The
Echo keeps two copies of its firmware (**A/B slots**): updates go into the
spare slot, and the old version stays in the other.

#### Status text (3)

Reads **Update v2.20.0 available**, **Up to date** or **No release info**.
If it says **Auto-checks off**, background checks are turned off, but the
**Check now** button still asks GitHub.

#### Update to v2.20.0 (4)

Installs the update. While the Echo is offline it's greyed out, with
**Echo offline — connect it to update.** beside it.

#### Roll back to v2.18.1

Asks you to confirm, then restarts the Echo on the rollback version.

#### What's in v2.20.0

Shows the release notes.

#### Box at the foot

Shows progress lines for whatever is running.

For the steps, and for recovery, see
[Update an Echo](fixing-problems.md#update-an-echo-and-recover-if-it-goes-wrong).

### emOS

This panel appears only on Echoes running emOS. It shows two versions,
labelled **On device** and **Available**. Here both are 0.11, so the
panel reads **Up to date** and its button is greyed out.

<details>
<summary>Other things the emOS panel can read</summary>

- **Update 0.12 available**
- **Version not read yet**
- **No release info**
- **Version not recognised**
- **installs with the wizard**, which means that release can't be
  installed over WiFi.

</details>

> [!CAUTION]
> An emOS update writes the boot partition, so read the warning in
> [Update an Echo](fixing-problems.md#update-an-echo-and-recover-if-it-goes-wrong)
> first.

The panel's **Local payload** button installs a hand-built emOS. Don't use
it unless a helper asks you to test a specific file.

### Local Build and Maintenance

These two panels are below the emOS panel. The **Local Build** panel's
**Choose file** button installs hand-built firmware; don't use it unless
a helper asks you to test a specific file. In the **Maintenance** panel,
the **Re-apply debloat** button hides Amazon's apps on an Echo still
running FireOS, Amazon's own software. "Debloat" means hiding that unwanted
software. On emOS, the button is greyed out and says there's nothing to
debloat.

### On-device wake word

<img src="images/device-card/device-updates-wakeword.png" width="720" alt="The On-device wake word panel">

The panel (1) is near the foot of the tab. It appears only when the Echo's
firmware can listen for its own wake word. It reports on the files that
listening needs, about 15 MB in total. The panel calls these files
**assets**. The assets are separate from the firmware and survive
firmware updates. The controller sends them after the Echo is approved.

The panel reads one of these:

- **Installed** (green): ready, as here. Free space (2) shows beside it,
  such as **1084MB free**.
- **Out of date** or **Not installed** (amber): select the **Update
  assets** or **Install assets** button, then restart the Echo by
  unplugging it and plugging it back in. Wake word listening starts only
  after a restart.
- **Not enough space** (red): there's no room for the files.
- **Device offline — state unknown**: wait for the Echo to come back
  online.

### When to worry

#### Error: or ✗ and a reason in the box

The update stopped, and the Echo keeps its old version. Try once more.

#### Timed out — check device logs

The dashboard stopped waiting after two minutes, but the update may still
have worked. See
[If an update goes wrong](fixing-problems.md#if-an-update-goes-wrong).

#### ⚠ … auto-rolled back

The new firmware didn't start, or couldn't reach the controller within ten
minutes. The Echo went back to its old version by itself and is working.

#### Device reconnected on X (expected Y)

The Echo came back running a different version from the one sent. Check
the **Firmware** row on Status, and try the update again.

---

## Logs

This tab shows the 50 most recent entries for this Echo, newest first.
The heading is **Device and controller logs**: the tab holds the Echo's own
lines and the controller's notes about the Echo (updates, wake word files, console sessions). The tab
loads when you open it; to refresh it, switch to another tab and back.
The controller keeps older entries, but this tab can't show them.

<img src="images/device-card/device-logs.png" width="720" alt="Kitchen's Logs tab">

#### Time (1)

Hours, minutes and seconds, in your time zone, with no date.

#### Level (2)

**INFO**, **WARN** (amber) or **ERROR** (red).

#### Source (3)

**DEVICE** (the Echo) or **CONTROLLER**.

#### Message (4)

What happened.

### When to worry

Healthy Echoes log some **WARN** and **ERROR** lines too. Compare the
problem Echo's Logs with a working Echo's. The lines that repeat only on
the problem Echo are the ones to quote when you ask for help.

---

## Delete an Echo

> [!CAUTION]
> **Deleting can't be undone.** The controller forgets the Echo's label,
> the Echo's own settings, its log, recordings, wake-word samples and
> token. If the Echo is still plugged in, it comes back under **Pending
> Approval** as a new Echo. If the **Require encrypted device
> connections** setting is turned on in the App's Configuration, the Echo
> is refused instead, and it needs setting up again over USB with the
> wizard. Home Assistant keeps its old entry for the Echo: delete that
> entry in Home Assistant before adding the Echo back. The Echo's entity
> IDs, the names automations use for it, may change; older Echoes are more
> likely to get new ones. Check any automations that use the Echo.

Select the **🗑** button and read the **Home Assistant** notice, which
names the Echo's port. Then select **Confirm** or **Cancel**.
