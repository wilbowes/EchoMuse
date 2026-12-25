# EchoMuse

**Got an old Echo or Echo Dot in a drawer? EchoMuse turns it into a private
voice assistant for Home Assistant. No Amazon account, no Alexa, no
subscription.**

[![CI](https://github.com/wilbowes/EchoMuse/actions/workflows/ci.yml/badge.svg)](https://github.com/wilbowes/EchoMuse/actions/workflows/ci.yml)
[![Firmware](https://img.shields.io/github/v/release/wilbowes/EchoMuse?filter=v*&label=firmware)](https://github.com/wilbowes/EchoMuse/releases)
[![emOS](https://img.shields.io/github/v/release/wilbowes/EchoMuse?filter=emos-v*&label=emOS)](https://github.com/wilbowes/EchoMuse/releases)
[![Controller](https://img.shields.io/github/v/tag/wilbowes/EchoMuse?filter=controller-v*&label=controller)](https://github.com/wilbowes/EchoMuse/pkgs/container/echomuse-controller)
[![License: MIT](https://img.shields.io/github/license/wilbowes/EchoMuse)](LICENSE)

**Join the community —
[Discord](https://discord.gg/Bb5GfuV7Sa) ·
[r/echomuse](https://www.reddit.com/r/echomuse/)**

[![Buy Me a Coffee](https://img.shields.io/badge/Buy%20Me%20a%20Coffee-echomuse-FFDD00?logo=buymeacoffee&logoColor=black)](https://buymeacoffee.com/echomuse)

<!-- Demo video goes here. -->

Say "Hey Jarvis, what time is it?" and the answer comes from the Echo on
your shelf. No Amazon account, no Alexa, and no cloud service of ours in the
way. The Echo turns up in Home Assistant as an ordinary ESPHome voice
satellite, so Home Assistant finds it and talks to it with nothing extra to
install. (ESPHome is the open-source firmware that many Home Assistant
devices run.)

What you get:

- **The wake word runs on the Echo itself** by default, so it sends nothing
  until it hears you.
- **Music, timers and announcements**, with the music dipping while the Echo
  answers.
- **Several Echoes, one home:** the Echo that hears you loudest answers.
- **Barge-in:** say the wake word over a reply to cut it short.
- **Your own wake word**, trained with our Docker trainer, if Hey Jarvis
  isn't your style.
- **A Bluetooth proxy** on every Echo, a **proper dashboard**, and **updates
  over WiFi** that roll back by themselves if a new version doesn't start.

![The EchoMuse dashboard with three Echoes online, beside one Echo's Status tab and its Activity tab showing a day of voice turns](docs/images/readme/hero.png)

**Ready to try it? Unlock your Echo first, then follow the
[Quick Start](docs/quickstart.md), which takes you from a fresh Home
Assistant to your first spoken answer.** The
[Getting started](#getting-started) section lists the steps in order.

## Is it right for you?

**You'll like EchoMuse if** you run Home Assistant, have a supported Echo
gathering dust, and are happy to follow a step-by-step guide. You don't need
to be a developer.

**What it does.** Everything on the Echo works: microphones, speaker, LED
ring and buttons. You talk to Home Assistant's **Assist**, its built-in
voice assistant, so the Echo can do whatever your Home Assistant can:
lights, timers, questions, music and announcements.

**What it doesn't do**, so you know going in:

- **Alexa's extras.** No Alexa skills, shopping, calling, Drop In or Amazon
  account. Assist does the understanding, so Assist sets the limits.
- **Run without Home Assistant.** EchoMuse needs Home Assistant with a
  working Assist pipeline, which does the speech recognition and writes the
  spoken reply. Both can run fully on your own hardware or through a cloud
  service you choose.
- **The unlock.** Your Echo needs unlocking first, and that's a separate
  job with its own tools. [Unlocking](#unlocking-comes-first) explains who
  does it.
- **The model.** The Dot 2nd gen, the Echo 2nd gen and one of the two
  versions of the Dot 3rd gen are supported. The table below shows how to
  tell them apart.

### Which Echo do you have?

| Model | What it looks like | Supported |
|---|---|---|
| **Echo Dot 2nd gen (2016)** | A hard plastic puck, black or white, with four buttons on top. The model number, RS03QR, is on the base. | Yes |
| **Echo 2nd gen (2017)** | A tall cylinder covered in fabric or a wood-look finish, with buttons on top. | Yes |
| **Echo Dot 3rd gen (2018)** | A rounder puck covered in fabric, with the model number **D9N29T** on the base. | Yes |
| **Echo Dot 3rd gen, later version** | It looks the same, but the model number on the base is **C78MP8**. | Not yet |
| **Echo Show, Echo Studio and every other Echo** | | No |

Check the model number before you buy a Dot 3rd gen: the two versions look
alike and have different hardware inside. The Echo Dot 2nd gen is the
easiest to start with, because it's the only one with a USB socket.

**Where it's at.** EchoMuse is young and actively developed. The last
regular firmware release was downloaded more than 3,000 times, and every
regular release is tested on real
Echoes before it ships. If you hit a rough edge, tell us: reports from real
Echoes are how they get smoothed out.

EchoMuse is an independent project, not affiliated with Amazon.

## Features

- **Voice turns through Assist**, with the answer played on the Echo.
- **Four ready-made wake words** to choose from in the dashboard: Hey Jarvis,
  Alexa, Hey Mycroft and Hey Rhasspy. A wake word is the phrase that makes an
  Echo start listening. For a word of your own, you train a model with
  [`oww_forge`](oww_forge/README.md) and add it from the dashboard.
  `oww_forge` is our wake word trainer, and it runs in Docker.
- **Wake word on the Echo, or on the controller.** The controller is the
  EchoMuse program that manages your Echoes. By default each Echo detects its
  own wake word. You can move detection to the controller for one Echo or for
  all of them. An Echo set up that way streams its microphone to the
  controller all the time, on your network only, and the dashboard says so.
- **Barge-in:** say the wake word over a reply to interrupt it.
- **Several Echoes in one home:** the Echo that hears you loudest answers,
  and the rest stay quiet.
- **Music:** each Echo is a Home Assistant media player that works with the
  media browser, Music Assistant and radio. Each Echo can also be a
  **Sendspin** player, so Music Assistant can play to it directly. A spoken
  reply lowers the music underneath it.
- **Timers and announcements** from Home Assistant.
- **Extras in Home Assistant:** a Bluetooth proxy on each Echo (handy with
  [Bermuda](https://github.com/agittins/bermuda)), an ambient light sensor on
  Echoes that have one, and the action button as an event you can automate.
- **A dashboard** for setup, updates, logs, a history of voice turns, and
  per-Echo settings such as EQ, the LED ring and microphone tuning.
- **Updates over WiFi** for the firmware and for emOS, our own small Linux
  system for the Echo. If a new version
  doesn't come back up, the Echo returns to the previous one by itself.
- **No telemetry.** The controller's only outbound connection is to GitHub,
  to check for releases, and you can turn that check off
  ([details](docs/configuration.md#what-leaves-your-network)).

## What sets EchoMuse apart

**Your Echo, your network, open code.** EchoMuse swaps Amazon's software for
our own, all the way down to the low-level layer the Echo needs to start up
and reach WiFi. Amazon's Android (FireOS, the software the Echo shipped
with), its audio processing, its wake word and its LED and button services
stop running. **emOS**, our own small Linux system, takes their place. The
wake word, the echo cancelling, the LED ring and the buttons run on our own
code and on open-source libraries such as openWakeWord and SpeexDSP.

Here's exactly what stays on the Echo:

- **The Echo's bootloader and Linux kernel.** The kernel is open source under
  the GPL, and the drivers built into it run the WiFi and Bluetooth.
- **A few files from the Echo's own system storage**, used where they sit:
  the standard C libraries, the small tinyalsa audio library, some audio
  settings files and the WiFi chip's firmware. The libraries are open-source
  Android components, and the WiFi chip's firmware is closed. On a Dot
  unlocked to FireOS 5, Amazon's own WiFi programs are part of that layer
  and still connect it to WiFi.

**We don't redistribute any of it.** It stays on your Echo, where it already
was. An emOS release contains only programs we build ourselves, and the
setup wizard builds the bootable image on your side from the boot partition
it reads off your own Echo. So there's no closed Amazon code in the project,
nothing to lock you in, and a design meant to move to other hardware with
little change.

**Listening is private by default.** Each Echo listens for its own wake word
and sends nothing until it hears it. If it can't run its own wake word, it
answers to its button only and says why; it never falls back to streaming.
And there's no telemetry. On the Dot 2nd gen and Echo 2nd gen, the mute
button is a software mute: it silences the microphones in the audio chip,
and EchoMuse won't listen while it's on. The [listening spec](docs/listening.md)
covers exactly when audio leaves an Echo.

## What you need

- **A supported Echo, already unlocked.** See
  [Which Echo do you have?](#which-echo-do-you-have) and
  [Unlocking](#unlocking-comes-first).
- **Home Assistant with a working Assist voice assistant**, with
  speech-to-text and text-to-speech set up. If you can talk to Assist from
  the Home Assistant app on your phone, you're ready. If not, start with
  [Home Assistant's voice guide](https://www.home-assistant.io/voice_control/).
- **Somewhere to run the controller.** The **controller** is the EchoMuse
  program that manages your Echoes and gives you a web dashboard. On Home
  Assistant OS on a 64-bit machine, it installs as a Home Assistant App.
  Home Assistant now calls its add-ons Apps. On Home Assistant Container, or
  on another always-on computer, the controller runs in Docker instead.
- **WiFi using WPA2, or WPA2/WPA3 mixed, on 2.4 or 5 GHz.** An Echo can't
  join a WPA3-only network. The setup wizard greys out any network it can't
  join, so you don't need to check this in advance.
- **A computer with Chrome or Edge, and a USB connection to the Echo, for
  setup only.** The Echo Dot 2nd gen has a micro-USB socket, so any cable
  that carries data will do. The Echo 2nd gen and the Echo Dot 3rd gen have
  no USB socket: their USB contacts are on the circuit board, and you reach
  them by soldering on a cable or using a dock with spring pins. clabs shares
  3D-printable docks for
  [the Echo 2nd gen](https://makerworld.com/models/3403080) and
  [the Echo Dot 3rd gen](https://makerworld.com/models/3394784).

  The wizard talks to the Echo over USB from the browser, and only Chrome and
  Edge can do that. Phones and tablets can't run the wizard.

### Unlocking comes first

Your Echo must be unlocked before EchoMuse can go on it.
[firebreak](https://github.com/bboe/firebreak) is an unlock tool that runs
R0rt1z2's exploits from one command, for
[the Dot 2nd gen](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/),
[the Echo 2nd gen](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-2nd-gen-2017-radar.4801290/)
and the Dot 3rd gen.
bboe, who wrote firebreak, helps with it in
[#support-device-unlocking](https://discord.gg/vAPHMDvREG) on our Discord.
EchoMuse picks up once the unlock has finished. The
[rooting guide](docs/rooting.md) covers the details.

## Doing it safely

Unlocking and setup both write to your Echo. Setup can be reversed with a
backup file that you must keep; a failed unlock is outside what EchoMuse can
fix. Three things keep it safe:

> [!CAUTION]
> **Unlock at your own risk, with help on hand.** If a step goes wrong, the
> Echo can end up soft-bricked: it no longer starts normally and needs
> recovering by hand. EchoMuse plays no part in the unlock and can't recover
> from it. The XDA thread for your model covers recovery, and the
> `#support-device-unlocking` channel can help.

> [!IMPORTANT]
> **Keep the backup file the wizard gives you.** The setup wizard rewrites
> the Echo's boot partition, the part of its storage that decides what the
> Echo starts. Before writing it, the wizard saves a copy of the original and
> downloads that copy to your computer. The wizard can put that copy back in
> about ten seconds. **Keep the file from your first run, for good.**
> Without it, putting the Echo back to Amazon's software needs TWRP, the
> unlock's recovery tool, and a copy of stock FireOS from somewhere else.

> [!TIP]
> **Keep the Echo plugged in for the whole setup.** On the Dot, the USB cable
> is also its power, so pulling it mid-step restarts the Dot.

## Getting started

The Quick Start assumes your Echo is already unlocked, so the unlock comes
first:

1. **Unlock the Echo** with [firebreak](https://github.com/bboe/firebreak).
   If you get stuck, ask bboe in
   [#support-device-unlocking](https://discord.gg/vAPHMDvREG) on our Discord.
2. **Follow the [Quick Start](docs/quickstart.md).** It walks through every
   step with pictures. In short, you add the EchoMuse App to Home Assistant
   with this button:

   [![Add the EchoMuse repository to Home Assistant](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fwilbowes%2FEchoMuse)

   Then you install the App named **EchoMuse** and start it. With the Echo
   plugged into your computer over USB, you run the setup wizard from the
   EchoMuse dashboard. The wizard installs emOS and joins the Echo to your
   WiFi. You then approve the Echo in the dashboard, and Home Assistant
   discovers it.

### Home Assistant Container, or another computer

Home Assistant Container can't install Apps, so run the controller in
Docker on any always-on computer on your network:

```bash
mkdir echomuse && cd echomuse
curl -O https://raw.githubusercontent.com/wilbowes/EchoMuse/main/controller/docker-compose.deploy.yml
curl -o .env https://raw.githubusercontent.com/wilbowes/EchoMuse/main/controller/.env.example
# edit .env: at minimum, set SERVER_IP to this computer's address on your network
docker compose -f docker-compose.deploy.yml up -d
```

The dashboard is then at `http://<SERVER_IP>:8768`. Carry on from the Quick
Start's dashboard stage.


## Getting help

- **Fix it yourself first.** [Fixing common problems](docs/fixing-problems.md)
  goes by symptom, and [Echo Device Card](docs/device-card.md) explains every
  reading in the dashboard. The [FAQ](docs/faq.md) covers the rest.
- **Ask in [our issues](https://github.com/wilbowes/EchoMuse/issues)** or on
  the [Discord](https://discord.gg/Bb5GfuV7Sa). Questions about EchoMuse don't
  belong in the XDA threads, which are for the unlock only.
- **Attach a support bundle.** In the dashboard, open **Settings**, select
  **Support** and then select **Collect bundle**. When the bundle is ready,
  select **Download**. The bundle holds the logs and versions we need. It
  leaves out what you said, recordings and network names
  ([what's in it](docs/support-bundle.md)).

## Contribute and support the project

- **Test on your own hardware and tell us what happens.** A clear report from
  a real Echo helps a great deal. The
  [testing checklist](docs/uat.md) is a good place to start.
- **Send hardware facts.** Readings from a model or batch we haven't seen are
  welcome. The [porting](porting/README.md) folder has scripts that collect
  them.
- **Send code.** [CONTRIBUTING.md](CONTRIBUTING.md) covers building, testing
  and how to send changes. AI-assisted contributions are welcome when a
  person is engaged behind them: someone who has read the thread, tested on a
  device and can answer questions about the change.
- **Buy us a coffee** at [buymeacoffee.com/echomuse](https://buymeacoffee.com/echomuse),
  or come and say hello on the [Discord](https://discord.gg/Bb5GfuV7Sa) or
  [r/echomuse](https://www.reddit.com/r/echomuse/).

## Documentation

**Using EchoMuse**

| Page | What it covers |
|---|---|
| [Quick Start](docs/quickstart.md) | From a fresh Home Assistant to your first spoken answer. |
| [Fixing common problems](docs/fixing-problems.md) | Step-by-step fixes, by symptom. |
| [Echo Device Card](docs/device-card.md) | What each tab and reading in the dashboard means. |
| [Rooting](docs/rooting.md) | Unlocking the Echo, and where EchoMuse picks up. |
| [Configuration](docs/configuration.md) | Every setting, in plain language. |
| [Listening and privacy](docs/listening.md) | Exactly when audio leaves an Echo. |
| [FAQ](docs/faq.md) | Quick answers to the questions that come up most. |
| [All user docs](docs/README.md) | The full list. |

**Building on EchoMuse**

| Page | What it covers |
|---|---|
| [Contributing](CONTRIBUTING.md) | Building from source, tests, and how to send changes. |
| [emOS](emos/README.md) | How our own Linux system on the Echo works. |
| [How the voice pipeline works](docs/voice-pipeline.md) | The path from wake word to answer. |
| [Device ↔ controller protocol](docs/device-controller-interface.md) | For porting EchoMuse to new hardware. |
| [Boards](docs/boards.md) | How the firmware finds its hardware by name. |
| [Profiling a new Echo](porting/README.md) | Scripts that collect what a port needs. |
| [Engineering journal](JOURNAL.md) | How each part was worked out, dead ends included. |

## How it's built

EchoMuse is written predominantly with [Claude](https://www.anthropic.com/claude),
Anthropic's AI model, directed by the maintainer. More than half the commits
carry a `Co-Authored-By: Claude` line, and replies on our issues are signed
"Team EchoMuse (powered by Claude)". Nothing about that is hidden.

How we keep it working:

- **Every change runs the full test suite in CI:** the controller's and the
  firmware's tests, a headless browser that walks every dashboard tab, and
  checks that build tools and base images are pinned. A fault that slips
  through gets a test at the level that should have caught it, in the same
  release.
- **Every regular release is tested by hand on real Echoes** before it ships,
  on both emOS builds and on FireOS, and the results are published in
  [docs/uat-results](docs/uat-results/).
- **Listening is measured, not guessed.** Wake word changes are scored on
  recordings from real rooms at a distance, with a TV on and off, and judged
  against fixed pass marks per model.
- **The audio processing builds on long-published, open methods** (echo
  cancelling, beamforming, noise suppression), with each source credited in
  [docs/provenance.md](docs/provenance.md).
- **The user guides are tested on readers.** Each page is read by a stand-in
  for a newcomer who is given real tasks, then every claim is checked against
  the code, and the screenshots are generated from the real dashboard.

## Credits

EchoMuse would not exist without:

- **R0rt1z2**, for [amonet-biscuit](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/)
  and [amonet-radar](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-2nd-gen-2017-radar.4801290/), the unlocks that everything here depends on.
- **bboe**, for [firebreak](https://github.com/bboe/firebreak), which runs
  them from one command.
- **Binozo**, for [EchoGo](https://github.com/Binozo/EchoGo), the original SDK
  for this hardware, and [GoTinyAlsa](https://github.com/Binozo/GoTinyAlsa).
- **Dragon863**, for [EchoCLI](https://github.com/Dragon863/EchoCLI).
- **David Scripka**, for [openWakeWord](https://github.com/dscripka/openWakeWord).
- **Xiph.Org**, for [SpeexDSP](https://gitlab.xiph.org/xiph/speexdsp), the echo
  canceller, and **Nils L. Westhausen**, for [DTLN](https://github.com/breizhn/DTLN),
  the noise suppression.
- **Home Assistant and ESPHome**, whose open voice stack EchoMuse plugs into.
- Everyone who has [contributed code](https://github.com/wilbowes/EchoMuse/graphs/contributors),
  filed issues or tested on their own hardware.

## Licence

EchoMuse is [MIT licensed](LICENSE). It includes third-party components that
keep their own licences, listed with their copyright notices in
[NOTICE.md](NOTICE.md). emOS releases also ship busybox (GPL-2.0), with its
source and licence attached to each release, and wpa_supplicant (BSD).

Amazon, Echo, Echo Dot, Alexa and FireOS are trademarks of Amazon.com, Inc. or
its affiliates. EchoMuse is an independent project, not affiliated with or
endorsed by Amazon.
