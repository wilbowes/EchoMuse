# EchoMuse Quickstart

This guide takes you from a fresh Home Assistant to your first spoken
request answered by an Echo running EchoMuse. You'll install the EchoMuse
controller as a Home Assistant App, set up one Echo over USB with the
dashboard's wizard, approve it, add it to Home Assistant and talk to it.

EchoMuse has two parts. The **controller** runs inside Home Assistant and
manages your Echoes from a web dashboard. The **Echo** runs emOS, our small
replacement for Amazon's software, and handles its microphones, speaker and
LED ring. Home Assistant's Assist does the speech recognition, works out
what you meant and writes the spoken reply.

---

## What you need

- **An unlocked Echo:** an Echo Dot 2nd gen, an Echo 2nd gen, or an Echo Dot
  3rd gen with the model number D9N29T on its base. Unlocking isn't part of
  this guide, and EchoMuse doesn't do it. [firebreak](https://github.com/bboe/firebreak)
  does, and bboe, who wrote it, helps with it in
  [#support-device-unlocking](https://discord.gg/vAPHMDvREG) on our Discord. **You unlock at your own
  risk.** Come back here once the unlock has finished. Either firebreak
  target (`unlock`, its default, or `unlock fireos5`) works with this guide.
  Note which one you used: it decides which button gets you out of trouble
  in Stage 5.
- **Home Assistant OS** on a 64-bit machine (x86-64, or 64-bit ARM such as a
  Raspberry Pi 4 or 5 running the 64-bit image). Apps only run on Home
  Assistant OS; Home Assistant Container can't install them. If you run
  Container, the [README](../README.md#getting-started) has the Docker
  commands for the controller instead.
- **A working Assist voice assistant** in Home Assistant, with speech-to-text
  and text-to-speech set. If you can talk to Assist from the Home Assistant
  app on your phone, you're ready. If not, set that up first with
  [Home Assistant's voice guide](https://www.home-assistant.io/voice_control/).
- **A computer with Chrome or Edge.** The wizard talks to the Echo over USB
  from the browser using WebUSB, which only Chrome and Edge have. Firefox
  and Safari can't run the wizard (Firefox added Web Serial, but not
  WebUSB), and phones and tablets aren't supported for this. Use the computer you unlocked the Echo with if you can:
  the Echo trusts that one already, which saves a step in Stage 5.
- **A micro-USB cable** from that computer to the Echo. On the Dot, this
  cable is also its power, so it stays plugged in for the whole setup.
- **A WiFi network using WPA2, on 2.4 or 5 GHz** (WPA2/WPA3 mixed mode is
  fine, and so is a router that offers both bands under one name, though
  the Echo then picks a band itself and can stay on 2.4 GHz). 5 GHz is the
  better band where it reaches, because
  the Echo's Bluetooth shares its 2.4 GHz radio. It can't join a WPA3-only
  network. The wizard also
  can't set up WEP or enterprise (802.1X) networks. You don't need to check
  this in advance: the wizard greys out anything listed that it can't
  join.

One network question decides a setting later, so answer it now: **will the
Echo be on the same network as Home Assistant?** If your Echoes go on a
separate network (often called an IoT VLAN or guest network), you'll set one
extra address in [Stage 3](#stage-3--tell-the-echo-where-the-controller-is-only-if-it-cant-find-it).

---

## Stage 1 — Install the EchoMuse App

Home Assistant renamed add-ons to **Apps**. If your version still says
"Add-ons" and "Add-on Store", the steps are the same under those names.

1. Add the EchoMuse repository to Home Assistant with this button:

   [![Add the EchoMuse repository to Home Assistant](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fwilbowes%2FEchoMuse)

   Or by hand: **Settings → Apps → Install app**, then the **⋮** menu →
   **Repositories**, paste `https://github.com/wilbowes/EchoMuse` and select
   **Add**.

   **You should see:** two EchoMuse entries in the app store.

2. Select the one named **EchoMuse**. The other, **EchoMuse (Early
   Access)**, is a test channel; leave it alone.

3. Select **Install**.

   **You should see:** the App's page, with **Info**, **Configuration** and
   **Log** tabs, once the download finishes.

4. Open the **Configuration** tab and look at **Controller LAN IP address**.
   Leave it empty. The controller works out its own address, which is right
   unless the Home Assistant machine itself has more than one network
   connection (wired and WiFi, say, or a leg on several VLANs). In that
   case, type the address of the one your Echoes can reach, such as
   `192.0.2.10`, and select **Save**. Echoes living on a different VLAN
   from Home Assistant don't change this; that's Stage 3.

   The other options can stay as they are. Every new Echo waits for you to
   approve it.

5. On the **Info** tab, turn on **Start on boot** and **Show in sidebar**,
   then select **Start**.

6. Open the **Log** tab.

   **You should see** a line like
   `SERVER_IP not set — advertising detected LAN address 192.0.2.10. Set it explicitly if this host has more than one interface.`
   It reads like a complaint, but it's the normal line when the setting is
   empty: the controller is telling you which address it picked. That
   address should be your Home Assistant machine's address on your home
   network.

   **If** the address starts with `172.17.` to `172.23.`, or isn't one you
   recognise, set **Controller LAN IP address** (step 4) and restart the App.

---

## Stage 2 — Open the dashboard

1. Select **EchoMuse** in Home Assistant's sidebar (or **Open Web UI** on the
   App's Info tab).

   **You should see** the EchoMuse dashboard: a summary row (**Online**,
   **Active**, **Updates**, **Pending**), the **Settings** gear (1) at the
   top right, and a dashed **Provision Device** tile (2). There's no
   separate login: you're signed in as your Home Assistant user.

   The **Latest Release** tile shows the newest EchoMuse version for the
   Echoes themselves (not the controller's version). Its two buttons check
   for a newer one and send it to all your Echoes. A new Echo gets the
   latest during setup, so there's nothing to do there now.

   ![The empty EchoMuse dashboard, with the Settings gear and the Provision Device tile](images/quickstart/dashboard-empty.png)

The first person to open the dashboard becomes its **admin**. Anyone else in
your household who opens it later can look but not change anything until
you promote them under **Settings → Users**. Being an admin in Home
Assistant doesn't make someone an admin here.

---

## Stage 3 — Tell the Echo where the controller is (only if it can't find it)

An Echo finds the controller by itself using **mDNS**, the same "who's on
this network?" announcements that let your computer find a printer. That
works when the Echo and Home Assistant are on the same network. The
announcements don't cross from one network to another, so an Echo on a
separate network or VLAN never hears them.

**If your Echo will join the same network as Home Assistant, skip to
[Stage 4](#stage-4--check-your-browser-can-reach-the-echo).**

Otherwise, give the Echo the controller's address now. The wizard copies it
onto the Echo during setup, so it has to be set **before** you run the
wizard.

Your router's firewall rules also have to let the Echo's network reach the
Home Assistant machine on **TCP ports 8767 and 8770**, in that direction:
from the Echo's network to Home Assistant. That's all EchoMuse needs to
cross. The Echo starts every connection itself, and its updates and wake
word files come to it over those same connections. It never talks to Home
Assistant directly, and nothing needs to reach in to the Echo. (One
exception later, if you turn it on: the optional Sendspin player lets Music
Assistant connect to the Echo on TCP port 8928.)

This setting applies to your whole **fleet**, which is what the dashboard
calls all your Echoes together. Its help text says it "needs firmware
v2.16.0 or later"; an Echo set up with the wizard today has a newer version,
so you can ignore that.

1. Select **Settings** (⚙) at the top right of the dashboard.

   **You should see** the Settings window open on its **Config** tab (1).

2. Scroll down past sections 01 to 04 to section **05 Advanced**, and find
   **Controller address** inside it.

   Before you add an address, it says "none — mDNS only".

3. Select **Add address** (2).

   **You should see** what the picture below shows: a row with three boxes,
   filled in with this controller's own address and ports: the address (for example
   `192.0.2.10`), the port `8767` and the TLS port `8770`.

   ![Controller address in Settings, with one address added](images/quickstart/settings-controller-address.png)

4. Check the address (3) is one the Echo's network can reach, and change it
   if not. Leave both ports alone unless you changed them in the App's
   Configuration tab.

5. Scroll to the very bottom of the Settings window and select **Save &
   push to fleet** (1). The button only appears once you've changed
   something.

   ![The Save & push to fleet button at the foot of the Config tab](images/quickstart/settings-save.png)

   **You should see** a green ✓ message under the button.

The Echo tries the addresses in this list first and then falls back to
mDNS, so a wrong entry slows a reconnect down but can't strand the Echo for
good.

---

## Stage 4 — Check your browser can reach the Echo

The wizard uses two browser features, WebUSB and Web Serial, to talk to the
Echo over the cable. Chrome and Edge only allow them on a **secure page**,
which in practice means one whose address starts with `https://`.

1. On the computer you'll plug the Echo into, open the EchoMuse dashboard in
   Chrome or Edge.

2. Select the **Provision Device** tile.

   **You should see** the **Provision an Echo** window on step **1. Connect
   Device**, with a **Connect Device** button and no warning box above it.
   That means USB is allowed, and you can go on to Stage 5.

3. **If** a box at the top says **USB is blocked: http://… is not a secure
   address** (1), the browser has turned USB off for this page. You'll see
   this if you open Home Assistant at an `http://` address such as
   `http://homeassistant.local:8123`.

   ![The wizard's warning when the page isn't secure](images/quickstart/wizard-usb-blocked.png)

   The quickest fix is a Chrome setting that marks that one address as
   secure:

   1. Copy the address the box names, such as
      `http://homeassistant.local:8123`. It has to match exactly: the
      `http://`, the name and the port.
   2. Open `chrome://flags/#unsafely-treat-insecure-origin-as-secure`
      (in Edge, `edge://flags/#unsafely-treat-insecure-origin-as-secure`).
   3. Paste the address into the box under **Insecure origins treated as
      secure**, set it to **Enabled**, and select **Relaunch**.
   4. Open the dashboard again from that same address and select
      **Provision Device**. The warning box is gone.

   The setting only affects this browser and only that address. The risk is
   small: pages from that address get the features Chrome normally keeps
   for secure pages, although the connection is still unencrypted, so only
   add your own Home Assistant's address.

   The box also says **The controller's own address does not cover this
   one**. It means: allow Home Assistant's address, the one named in the
   box, rather than the controller's own.

   The other fix is to reach Home Assistant over `https://` (through Home
   Assistant Cloud, or your own certificate) and open the dashboard from
   that address.

   **If** the box says **USB is not available in this browser**, switch to
   Chrome or Edge on a computer.

Leave the wizard open for the next stage.

---

## Stage 5 — Set up the Echo with the wizard

The wizard has eight steps, listed down its left side with a progress bar.
The transcript at the bottom says what each step is doing; **Copy log**
copies all of it if you need to ask for help.

> **Read this before you start.** This stage writes to your Echo. Step 6
> replaces the Echo's boot partition (the part of its storage that decides
> what it starts) with emOS. On most Echoes it also keeps the original in a
> second boot slot and tells the Echo to start emOS. Step 3 saves a copy of
> the original first and downloads it to your computer, and the wizard can
> put it back in about ten seconds. **Keep that file, from your first run,
> for good.** Without it, restoring the Echo needs TWRP and a copy of stock
> FireOS from somewhere else. Keep the Echo plugged in from step 1 to the
> end: on the Dot the cable is its power, and pulling it mid-step reboots it.

**If a step fails**, the wizard shows **This step failed** (1) with the
reason and a hint underneath. On most steps there's a **Retry** button (2);
try it first. Steps where you choose something (Install EchoMuse, Build
emOS, Configure WiFi) have no Retry: fix what the hint says and use the
step's own button again. Either way, **Download diagnostics** (3) often
appears too. If a step keeps failing, the diagnostics file and the
transcript are what to attach when you ask for help.

The transcript is written for us, to read if you ask for help. You don't
need to understand it; the "You should see" lines below tell you which bits
to look for.

![A failed step, with Retry and Download diagnostics](images/quickstart/wizard-step-failed.png)

### Step 1: Connect Device

![The wizard's first step](images/quickstart/wizard-connect.png)

1. Plug the Echo into the computer with the micro-USB cable. It can be
   started normally (in FireOS) or already in TWRP.

   The wizard's header says **micro-USB data cable · unlocked Echo**.
   The cable has to carry data, not only charge; on a laptop with only
   USB-C ports, use a USB-C to micro-USB data cable or an adapter. The
   unlock is the one firebreak already did, and there's nothing else to
   install.

2. Leave **Wipe data and cache first** (2) **off**. Turning it on erases the
   Echo's saved WiFi, settings and anything installed on it, and that can't
   be undone. A first setup doesn't need it.

3. Select **Connect Device** (3), and in the browser's USB picker choose the
   Echo. It's listed as **AEOBC** (an Echo Dot) or **AEORD** (an Echo 2nd
   gen) when it has started FireOS, or **Echo** when it's in TWRP.

   **You should see** the transcript name the Echo's model and firmware, then
   either "Device is rebooting into TWRP" or "Already in TWRP". Step 1 turns
   green in the step list (1).

   **If** the transcript says **The Echo did not accept this browser's ADB
   key**, the Echo is running FireOS and only lets in the computer it was
   unlocked with. TWRP lets any computer in, so start the Echo in TWRP and
   connect again. Either:

   - on the computer you unlocked it with, run firebreak's `twrp` command
     the same way you ran `unlock` before, and use this wizard in Chrome or
     Edge on that same computer (moving the cable to another computer
     restarts the Dot out of TWRP); or
   - on an Echo Dot only: unplug it, hold **+** (volume up) if you unlocked
     with firebreak's default `unlock`, or **mute** if you used `unlock
     fireos5`, and plug it back in while still holding the button. Let go
     when the ring changes. (The action button, the one with the dot,
     starts a different mode with a green ring; if you see that, unplug and
     try again with the right button.) On an Echo 2nd gen, use the first
     option, or ask on our [Discord](https://discord.gg/Bb5GfuV7Sa).

   Then select **Retry** and pick **Echo** in the USB picker. **You should
   see** "Device is already in TWRP recovery" in the transcript, and the
   wizard goes straight through step 2 by itself.

   **If** it says the Echo **is already registered with the controller**,
   you've set this Echo up before. **Re-provision, keep its record** keeps
   its name, settings and Home Assistant entities.

### Step 2: Connect to TWRP

1. If step 1 rebooted the Echo, wait about 15 seconds. The Echo has no
   screen, so there's nothing to watch.

2. Select **Connect to TWRP** and choose **Echo** in the USB picker.

   **You should see** "TWRP confirmed." in the transcript.

   **If** the picker is empty, wait a few more seconds and try again.

### Step 3: Escrow Boot Image

This step reads the Echo's original boot partition and keeps a copy. It
starts by itself after step 2.

**You should see** a line starting with **✓ amonet 1** or **✓ amonet 2**
(on the Echo 2nd gen, **✓ Echo 2nd gen (radar) unlock**). On an Echo Dot,
note which: it tells you which button reaches TWRP if you ever need it in
step 7. Then the
transcript says "Escrowed … MB" and "A copy has been downloaded to your
computer" (1), and your browser downloads a file named
like `echomuse-stock-boot-AB12-1a2b3c4d.img`: the last four characters of
the Echo's serial, then part of the image's checksum. If the browser asks
whether to allow the download, allow it.

**Keep this file somewhere safe**, away from your Downloads folder's next
clear-out. It's your way back to the Echo's original software. If you ever
run the wizard again on this Echo, it downloads another file with a similar
name: keep the one from this first run, and don't replace it with the new
one, which may not hold the original software.

![The escrow step finished, with the backup downloaded](images/quickstart/wizard-escrow.png)

### Step 4: Install EchoMuse

1. Select **Install latest from GitHub** (1). Ignore **Check for newer
   release** and the **Choose File** box below it: they're for installing a
   build of your own, which a first setup doesn't need.

   **You should see** the transcript copy the EchoMuse program across and
   say "TLS credentials installed — device will connect over wss." Those
   credentials let the Echo prove who it is to the controller and encrypt
   the link between them. If you set a controller address in Stage 3,
   you'll also see "Controller address list installed — tried before mDNS."

   ![Install EchoMuse](images/quickstart/wizard-install.png)

### Step 5: Build emOS

This step starts by itself as soon as step 4 finishes, so there's nothing
to select. The controller downloads emOS and builds a boot image from your
Echo's own original one.

**You should see** "Working on this step…" (1) while it runs, then the step
turn green and the wizard move on to step 6.

![Build emOS, running by itself](images/quickstart/wizard-build.png)

**If** it fails, a **Build with the latest emOS release** button appears.
Select it to try again.

### Step 6: Flash and Verify

> **This is the step that changes your Echo.** It writes the built image to
> the boot partition and reads it back to check it landed. On most Echoes
> it also first copies the original into a second boot slot, and then tells
> the Echo to start emOS. If anything goes wrong here or in step 7, the
> wizard offers **Restore escrowed boot image**, which writes step 3's copy
> back over the slot emOS went into, in about ten seconds, and leaves the
> rest of the Echo's storage alone. It's only offered in the same browser
> tab that ran step 3, so don't reload or close the wizard until it's
> finished.

1. Select **Flash emOS** (1).

   **You should see** "The device is now an emOS device" in the transcript.

   ![Flash and Verify](images/quickstart/wizard-flash.png)

### Step 7: Reboot and Watch

The Echo restarts into emOS for the first time, and you follow it over the
cable. Read the **What you do** (1) and **The ring** (3) panels on screen
before you start.

1. Select **Reboot and Connect Console** (2).

2. When the browser asks for a serial port, choose **emOS**. It appears once
   the ring starts filling. (A serial port here is the text connection
   emOS opens over the same USB cable.)

   **You should see** a blue arc growing on the ring while it starts, then
   two blue segments pulsing at the bottom: emOS has started and is waiting
   for WiFi. The transcript says "emOS is running."

   ![Reboot and Watch, with the ring guide](images/quickstart/wizard-reboot.png)

**If** the serial picker is empty, the Echo is still starting. Close the
picker, wait for the ring to settle, and select the button again. After the
first press it reads **Connect Console** and only opens the picker; it
doesn't restart the Echo a second time.

> **Two red lights at the bottom of the ring are normal here.** On
> emOS versions before 2027.1.0, the two pulsing blue segments turn red when
> emOS has been waiting for WiFi for two minutes. Later
> versions stay blue. Nothing is broken, even if the wizard says red means a
> boot stage failed. Don't restore anything: carry on to step 8.
>
> **Only two ring patterns need you:** **one red light partway round the
> ring, not moving**, or **one segment that keeps orbiting a full blue ring
> for more than a minute**.
> Anything else means emOS is still starting, so leave it alone. That
> includes **solid amber**: the Echo has put back its own last good version
> and is about to restart by itself. It does that while the ring is still
> blue, and unplugging it partway through is the one way to make things
> worse. Don't keep unplugging and replugging an Echo that
> won't start either; doing that repeatedly is what turns an Echo you can
> fix over the cable into one that needs its case opened.
>
> For either of those two patterns, put the original software back.
>
> **On an Echo 2nd gen or an Echo Dot 3rd gen**, leave it plugged in and ask
> on our [Discord](https://discord.gg/Bb5GfuV7Sa) before doing anything: the
> steps below are only for the Echo Dot 2nd gen.
>
> 1. If the wizard still says "Working on this step…" (the line near the
>    top of the wizard's right-hand panel), select **Cancel step** just
>    below it. The step then shows a **Restore escrowed boot image** panel,
>    with **This step failed** below it.
> 2. Unplug the Echo Dot 2nd gen. Hold **+** (volume up) if step 3's transcript said
>    **amonet 2**, or **mute** if it said **amonet 1**, and plug the cable
>    back in while still holding it. (If you don't know which, firebreak's
>    default `unlock` gives amonet 2 and `unlock fireos5` gives amonet 1.)
>    Let go when the ring changes to TWRP's: **solid white** on amonet 2,
>    **cyan with alternate lights flashing** on amonet 1. A **green** ring
>    means you held the action button (the one with the dot) by mistake;
>    unplug and hold the right one. If the ring doesn't change after a
>    couple of tries, stop there and ask on our
>    [Discord](https://discord.gg/Bb5GfuV7Sa) rather than keep replugging.
> 3. Select **Reconnect device** and pick **Echo** in the USB picker. This
>    only reconnects the wizard to the Echo; it changes nothing on it. You
>    may see a red line saying the step "needs undefined"; that's a known
>    display fault, so carry on to the restore.
> 4. Select **Restore escrowed boot image**. It writes step 3's copy back
>    over the slot emOS went into, checks it, and leaves everything else on
>    the Echo alone. It takes about ten seconds.
>
> **You should see** "Device restored." and, in the transcript, "The device
> will boot exactly as it did before this run." The wizard's run ends there.
> The Echo is still in TWRP. The wizard's message says to reboot it from
> TWRP's menu, which you can't do on an Echo with no screen; unplug it and
> plug it back in **without** holding any button instead, and it starts its
> original software.
>
> **If** the restore says **did not verify. Do not reboot**, leave the Echo
> plugged in and ask for help before doing anything else.
>
> Either way, before trying again, ask in our
> [Discord](https://discord.gg/Bb5GfuV7Sa) or open a
> [GitHub issue](https://github.com/wilbowes/EchoMuse/issues) with the
> transcript (**Copy log**) and the **Download diagnostics** file, so we can
> see what went wrong. If the Echo won't reach TWRP at all, that's a
> question for `#support-device-unlocking` on the same Discord.

### Step 8: Configure WiFi

1. Select **Scan for networks** (1).

   **You should see** a list of networks (2) with their security and
   signal. Networks the Echo can't join are greyed out; hover over one for
   the reason.

2. Select your network. It fills the **SSID** box. You can type a hidden
   network's name there instead.

3. Type its password in **Password** (3).

4. Select **Connect** (4).

   **You should see** `wpa_state=COMPLETED` in the transcript, then "Waiting
   for the device to register with the controller", then **PROVISIONING
   COMPLETE**. The ring fills to the top and turns white.

   ![Configure WiFi](images/quickstart/wizard-wifi.png)

   **If** the Echo was already on your WiFi from an earlier setup, select
   **Skip (already connected)** (5) instead.

   **If** it says **did not join within 30s**, check the network name and
   password. A WPA3-only network never works here, however right the
   password; turn on WPA2 compatibility on your router.

   **If** it joins WiFi but says **did not register within two minutes**,
   the Echo can't find the controller. An **orange pulse** on the ring means
   it's looking and not finding it. Usually the Echo is on a different
   network from Home Assistant. The Echo itself is fine: emOS is installed
   and it's on your WiFi. It needs the controller's address, and the only
   way to hand that to an Echo that can't reach the controller is the
   wizard's step 4. So:

   1. Set the controller address
      ([Stage 3](#stage-3--tell-the-echo-where-the-controller-is-only-if-it-cant-find-it)).
   2. Put the Echo in TWRP the same way as in the step 7 box above (on an
      Echo Dot: unplug, hold **+** or **mute**, plug back in; on an Echo
      2nd gen, ask on the [Discord](https://discord.gg/Bb5GfuV7Sa) first).
   3. Close the wizard, open it again with **Provision Device**, and run it
      from step 1.

   This second run goes through all eight steps, so step 6 writes the boot
   partition again, the same write as the first time. Step 3 downloads
   another backup file; keep your first one and don't replace it. At step
   8, select **Skip (already connected)**: the Echo kept your WiFi details.

5. Select **Done** (1).

   ![The wizard finished](images/quickstart/wizard-done.png)

   The finished screen says the Echo "will discover the controller via
   mDNS". If you set a controller address in Stage 3, it uses that address
   first instead.

You can unplug the Echo from the computer now and plug it into its usual
power supply wherever it will live. It reconnects by itself over WiFi.

---

## Stage 6 — Approve the Echo

The controller knows about the Echo now, but won't use it until you say so.
While it waits, the Echo's ring shows a **slow white pulse**.

1. On the dashboard, find **Pending Approval · 1** (1) and select the Echo's
   card (2). (The wizard's transcript calls this "the Devices page"; it
   means this group on the dashboard.)

   ![The dashboard with one Echo pending approval](images/quickstart/dashboard-pending.png)

   **You should see** a window marked **Action required** (1), with the
   Echo's serial number, its address and a **Label** box.

2. Type a name in **Label** (2), such as `Kitchen`, up to 32 characters.
   Home Assistant will call it "Kitchen Voice Assistant".

3. Select **Approve & Add to Fleet** (3).

   ![Approving a new Echo](images/quickstart/approve.png)

   **You should see** the Echo move under **Devices · 1** as **Online**, and
   the white pulse on its ring stop.

Right after approval the controller sends the Echo its wake word files over
WiFi. Until they arrive, the Echo answers to its action button (the dot
button) only.

---

## Stage 7 — Add the Echo to Home Assistant

The controller presents each Echo to Home Assistant as an ESPHome voice
assistant, so Home Assistant's built-in ESPHome integration picks it up. You
don't need to install ESPHome.

1. In Home Assistant, go to **Settings → Devices & services**.

   **You should see** a discovered ESPHome device for the Echo.

2. Select **Add** on it and confirm.

   **If** nothing is discovered after a minute, add it by hand: **Add
   integration → ESPHome**, with your Home Assistant machine's address as
   the host and the port shown on the Echo's **Status** tab in the
   dashboard (the first Echo gets `16001`). One entry per Echo. No
   encryption key is involved: the Echo's voice assistant doesn't use one,
   so Home Assistant only asks for the host and port.

3. Back in the EchoMuse dashboard, select the Echo's card and look at its
   **Status** tab.

   **You should see** **Voice assistant: HA connected · port 16001** (1),
   **Status: Online** (2) and **Link: wss (TLS)** (3), which means the
   encrypted link set up in step 4 is in use.

   ![The Echo's Status tab](images/quickstart/device-status.png)

   **If** it says **Waiting for HA**, Home Assistant hasn't connected yet.
   Go back to step 1.

The Echo uses whichever Assist voice assistant is marked **preferred** under
**Settings → Voice assistants** in Home Assistant. To give it a different
one, change **Assistant** on the Echo's device page in Home Assistant.

---

## Stage 8 — Talk to it

1. In the dashboard, open the Echo's **Config** tab and find **02 Wake
   word**.

   **You should see** the **Hey Jarvis** tile selected at the top of the
   section, which is the default wake word. Further down, **Wake word
   detection** is set to **On this Echo** (1), with the line **Now: listening
   privately — nothing leaves this Echo until it hears the wake word** (2).

   ![The Echo's wake word settings](images/quickstart/device-wake-word.png)

   "On this Echo" means the Echo listens for the wake word itself and sends
   nothing to the controller until it hears it, then only what you say.

   The section looks faded, and you can't click it. That's normal: on an
   Echo's own Config tab, a section that follows your fleet-wide settings
   is dimmed. To change it for every Echo, use **Settings → Config**; to
   change it for this Echo only, switch that section's **Scope** from
   **Fleet** to **Device**. A first setup needs neither.

   The note **Needs the wake word runtime installed on this Echo (Updates
   tab)** is always shown with this option. It isn't an error, and you don't
   need to visit the Updates tab: the controller sends those files itself
   after approval. The **Now:** line is what tells you the Echo is
   listening.

   **If** it says **Now: button only — …**, the wake word files haven't
   finished arriving, and the line says why. Give it a minute.

2. Stand a couple of metres from the Echo and say **"Hey Jarvis"**, then
   something Home Assistant can answer, such as "what time is it?"

   **You should see** the ring turn **solid green** while you speak, then a
   **green spinner** while Home Assistant works on it, and **hear** the
   answer from the Echo.

   **If** the ring doesn't light, press the action button (the dot button)
   and speak your request. If that works, the wake word is the problem. On
   the Echo's **Config** tab, move **Sensitivity** in **02 Wake word** one
   step toward **Eager** (switch the section's **Scope** to **Device** to
   change it for this Echo only), then try again.
   [configuration.md](configuration.md#sensitivity-precise--eager) covers sensitivity.

   **If** the ring lights but nothing answers, check the **Voice assistant**
   row on the **Status** tab says **HA connected**, and that your Assist
   assistant answers when you type to it in Home Assistant.

## You're done

When the Echo hears "Hey Jarvis", shows a green ring and speaks Home
Assistant's answer, EchoMuse is working. Set up more Echoes from Stage 5
onwards, one at a time. A controller address from Stage 3 already applies
to all of them.

Hey Jarvis is one of four ready-made wake words (with Alexa, Hey Mycroft
and Hey Rhasspy), chosen in **02 Wake word**. To use a word of your own,
train a model with the [wake word forge](../oww_forge/README.md) and add it
with the **+ Custom model** tile; [configuration.md](configuration.md#wake-word-model)
has the details.

If something went wrong and you want help, go to **Settings → Support** in
the dashboard, select **Collect bundle**, then **Download** (the button
shows the file's size). That gives you one diagnostic file to attach to a
[GitHub issue](https://github.com/wilbowes/EchoMuse/issues). It leaves out
transcripts, recordings, network names and account names;
[support-bundle.md](support-bundle.md) lists what's in it.

## Where next

- [Talk to your Echo](talking.md): asking, interrupting, timers and
  announcements. A good page to share with everyone at home.
- [The ring and the buttons](ring-and-buttons.md): what each light means.
- [Music and speakers](music.md): playing music in one room or several.
- [Echo Device Card](device-card.md): what every tab and reading on an Echo's card means.
- [Fixing common problems](fixing-problems.md): step-by-step fixes, from missed wakes to replacing your router.
- [Configuration](configuration.md): every dashboard setting, including the
  wake word, the ring colours and the EQ.
- [Listening and privacy](listening.md): where the wake word runs and what
  leaves the Echo.
- [FAQ](faq.md): Home Assistant entities, muting, music and more.
- [The voice pipeline](voice-pipeline.md): what happens between the wake
  word and the answer, and what to tune when it mishears.
