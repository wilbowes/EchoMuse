# Fixing common problems

This page has short procedures for the things that go wrong with an Echo.
Each one links to [Echo Device Card](device-card.md), which explains what
the readings mean.

Words used on this page:

- **Controller**: the EchoMuse App inside Home Assistant. The controller
  manages your Echoes and serves the dashboard.
- **Fleet**: all your Echoes together. The fleet settings are under
  **Settings → Config** on the dashboard. They apply to every Echo that
  hasn't been given its own settings.
- **Firmware**: the EchoMuse program on the Echo.
- **emOS**: the small operating system EchoMuse puts on the Echo in place
  of Amazon's.
- **Boot partition**: the part of the Echo's storage that decides what the
  Echo starts. If it's damaged, the Echo can't start.
- **Section**: one of the numbered groups of settings on a Config tab,
  such as **02 Wake word**.
- **Scope**: the switch in the header of each section. With the scope set
  to **Fleet**, the section follows the fleet settings. With the scope set
  to **Device**, the section keeps this Echo's own settings, and fleet
  changes stop reaching it.
- **Push config**: the button at the foot of an Echo's Config tab. It
  sends your changes to the Echo at once, with no restart.
- **Turn**: one request to the Echo, from the wake word or a button press
  to the end of the reply.
- **Threshold**: the score, from 0 to 1, that a sound must reach to count
  as the wake word. The **Sensitivity** slider sets it.
- **Link tile**: the WiFi tile in the Resources panel on an Echo's Status
  tab. Its colour shows how much data the WiFi connection is losing.
- **Response level**: a boost that makes replies louder than the rest of
  the Echo's sound at the same volume.
- **Utterance**: what you said to the Echo after the wake word.

| I want to… | Go to |
|---|---|
| Find out why it didn't hear me | [It didn't hear me](#it-didnt-hear-me) |
| Stop it waking when nobody spoke | [It woke when nobody spoke](#it-woke-when-nobody-spoke) |
| Make one Echo quieter, or its replies louder | [Make one Echo quieter or louder](#make-one-echo-quieter-or-louder) |
| Update it, or undo an update | [Update an Echo](#update-an-echo-and-recover-if-it-goes-wrong) |
| Move it to a different WiFi network | [Move an Echo to a new WiFi network](#move-an-echo-to-a-new-wifi-network) |
| Get it back online after its WiFi changed | [New WiFi from your phone](#give-an-echo-new-wifi-from-your-phone) |
| Replace my router or mesh | [Replacing your router](#replacing-your-router-or-mesh) |
| Fix an amber or red Link tile | [Fix a weak or lossy WiFi link](#fix-a-weak-or-lossy-wifi-link) |
| Stop it listening overnight | [Quiet hours](#quiet-hours-stop-an-echo-listening-overnight) |
| Know when it's recording | [Is it recording?](#is-it-recording) |
| Work out which Echo is which | [Find which Echo is which](#find-which-echo-is-which) |
| Ask for help | [Get help with a problem](#get-help-with-a-problem) |
| Check an Echo is healthy | [Status](device-card.md#status) |
| Find out why it heard me but didn't answer | [Voice assistant row](device-card.md#device-panel), then [how the turn ended](device-card.md#activity) |
| Change a setting on one Echo only | [Scope](device-card.md#scope-fleet-or-device) |
| Remove it | [Delete an Echo](device-card.md#delete-an-echo) |

To restart an Echo, unplug it and plug it back in. Never do this during
an update.

**After any diagnosis**, put things back the way they were. Turn off
anything you turned on to investigate, such as the **Save utterances**
setting. If you set a section's scope to **Device** for the diagnosis,
set it back to **Fleet**. Then select the **Push config** button.

---

## It didn't hear me

1. **Check that it isn't muted.** A red ring on the Echo, or the word
   **MUTED** on its card, means its microphones are off. Press the Echo's
   mute button to unmute it.
2. **Check that the wake word is on in Home Assistant.** In Home
   Assistant, go to **Settings → Devices & services → ESPHome** and select
   the Echo. Find the Echo's **Wake word** setting. It has only two
   options:
   - the wake word you picked from the tiles in the dashboard's **02 Wake
     word** section
   - the option **No wake word**, which stops the Echo waking.

   Home Assistant switches the wake word on or off; the dashboard decides
   which word it is. If the setting reads **No wake word**, select the
   other option, which is your wake word.
3. **Think about what the Echo was doing.** The Echo removes its own
   sound from what its microphones pick up. This is called echo
   cancellation, and it's what lets the Echo hear you over a reply or
   music at all. The Echo's own speaker is still much closer to its
   microphones than you are, so loud playback can drown out the wake word.
   If something was playing loudly when you spoke, that may be why the
   Echo missed you.
4. **Check whether it heard you.** Open the Echo's card, select the
   **Activity** tab, and find the time you spoke. Each row in the list is
   one turn. A row shows the time in hours and minutes only, with no date.
   The list keeps the 50 most recent turns, so older ones drop off as
   newer ones come in.

   **If there's a row at that time**, the Echo woke. Read how the turn
   [ended](device-card.md#activity).

   **If there's no row**, the Echo didn't wake. With the default setting,
   the option **On this Echo** under **Wake word detection**, the Echo
   listens for its own wake word, and a missed wake leaves no record
   anywhere. The other option, **On the controller**, makes the Echo
   stream its microphone to the controller all the time.

   Next, do step 5. After that, the only setting left to change is the
   **Sensitivity** slider, one step at a time (steps 6–8).

5. **Check that it can listen.** On the Echo's card, open the **Config**
   tab and find the **02 Wake word** section. Scroll down inside that
   section to the **Wake word detection** setting, which is pictured in
   [Quick Start Stage 8](quickstart.md#stage-8--talk-to-it). The line
   under that setting should read **Now: listening privately**. With
   **On the controller**, it reads **Now: streaming continuously to the
   controller** instead, and that's fine for this check too.

   If it reads **Now: button only**, the rest of the line says why. In
   that case, open
   the **Updates** tab and check that the **On-device wake word** panel
   reads **Installed** ([details](device-card.md#on-device-wake-word)).
6. **Move the Sensitivity slider one step toward Eager.** The slider sets
   the threshold. Moving it toward the **Eager** end lowers the threshold,
   so the number beside the slider goes down.

   Open the setting in one of two places, depending on which Echoes you
   want to change:
   - **All Echoes:** open **Settings**. It's the ⚙ at the top right of the
     dashboard, marked (2) in [this picture](device-card.md#open-the-card).
     Then select the **Config** tab and find the **02 Wake word** section.
   - **This Echo only:** open the Echo's card and select the **Config**
     tab. First, set the scope of the **02 Wake word** section to
     **Device**. This Echo then stops following fleet changes to anything
     in that section, including the wake word itself, until you set the
     scope back to **Fleet**.

   <img src="images/device-card/device-config-sensitivity.png" width="720" alt="02 Wake word on Kitchen's Config tab, following the fleet">

   The **Sensitivity** slider (2) is at the top of the right-hand column,
   beside the wake word tiles (1). Its **Precise** end is at the left and
   its **Eager** end is at the right. The number beside the slider is the
   threshold. It's `0.500` unless you've changed it. In the picture, the
   section is dimmed because its scope is set to **Fleet**.

   The section's own description can be misleading: it starts
   "openwakeword scores…" and talks about the **On the controller** mode. With the default option,
   **On this Echo**, the Echo does the listening itself. The slider works
   the same way in both modes.

   To move the slider exactly one step (0.025), select its handle, then
   press the **→** key once. On a tablet, or without a keyboard, press the
   handle and drag it slightly to the right while you watch the number.

   **You should see** the number go down by 0.025, for example to
   `0.475`.
7. **Save the change.** If you changed this Echo only, select the **Push
   config** button at the foot of the card's Config tab. If you changed
   all Echoes, select the **Save & push to fleet** button in Settings.
8. **Test it** for a day. If the Echo still misses the wake word, repeat
   from step 6. Each step toward the **Eager** end also makes false wakes
   more likely.

---

## It woke when nobody spoke

1. **To stop it right now** (for example, when a TV show keeps setting it
   off), press the Echo's mute button. The ring turns red, and the Echo
   hears nothing until you press the button again.
2. **Find the turn.** Open the Echo's card and select the **Activity**
   tab. A wake that nobody made usually shows as a row whose ending reads
   **no speech**. If the TV kept talking and Home Assistant acted on what
   it heard, the ending reads **ok** instead.
3. **Compare the wake's score with the threshold.** Hover over the row to
   see its score and the threshold, which is shown as `thr`. In the
   [picture](device-card.md#activity), the Echo woke on a score just over
   the threshold: 0.520 against 0.50. One step toward the **Precise** end
   stops a wake like that. A score far above the threshold means the
   sound really was like the wake word. Moving the slider far enough
   toward the **Precise** end to stop that wake would also make the Echo
   miss you when you do say the wake word.
4. **To hear what was going on**, record the next false wake:
   1. On the card's **Config** tab, set the scope of the **03
      Microphones** section to **Device**. This change applies to this
      Echo only. The Echo then stops following fleet changes to its
      microphone settings.
   2. In the **03 Microphones** section, select **▸ Advanced**, then turn
      on the **Save utterances** setting.
   3. Select the **Push config** button.

   The recording holds what the Echo sent after it woke, so you hear what
   was playing or being said just after the false wake. The sound that
   set off the false wake came just before the recording started, so the
   recording doesn't include it. The controller keeps the recordings of
   the last ten turns, and they contain your household's speech. When
   you've found the cause, turn off the **Save utterances** setting and
   set the scope of the **03 Microphones** section back to **Fleet**.
5. **Move the Sensitivity slider one step toward Precise.** Follow
   steps 6–8 of [It didn't hear me](#it-didnt-hear-me), but press the
   **←** key or drag the handle to the left. Moving toward the **Precise**
   end raises the threshold.

   **You should see** the number go up by 0.025, for example to `0.525`.
6. **If the word itself is the problem**, choose a different wake word in
   the **02 Wake word** section. You can choose:
   - **Alexa**
   - **Hey Mycroft**
   - **Hey Rhasspy**
   - a wake word you train yourself, with the **+ Custom model** tile
     ([configuration.md](configuration.md#wake-word-model)).

---

## Make one Echo quieter or louder

First, check which response level the fleet uses. Open **Settings**,
select the **Config** tab, and find the **Response level** setting in the
**01 Playback** section. If you've seen the picture of Kitchen's Config
tab on the card page, don't go by it. It shows Kitchen's own setting, and Kitchen
doesn't follow the fleet: its **01 Playback** section is set to
**Device**, with the response level set to **Low**.

**If the fleet uses the Low (normal) level**, which is the default and the
quietest, the only way to make one Echo quieter is to lower its volume.
Lowering the volume makes everything the Echo plays quieter, music
included. To lower it, use the Echo's **−** button, or the Echo's media
player in Home Assistant. The media player has the device's name, such as
**Bedroom Voice Assistant**. The **Volume** row on the card's Status tab
shows the level.

**If the fleet uses Medium or High**, you can give one Echo quieter
replies without touching its music. For example, for Bedroom:

1. Open Bedroom's card, select the **Config** tab, and find the **01
   Playback** section.
2. Set the section's scope to **Device**.

   **You should see** the section brighten.
3. Under **Response level**, select the option **Low (normal)**.
4. Select the **Push config** button at the foot of the tab.

   **You should see** the **Push config** button disappear. The
   **Config** row on the Status tab also changes. That row counts the
   sections that have their own settings, and the count goes up by one.
   For example, the row changes from **Fleet** to **Local override (1 of
   7)**.

Bedroom now stops following fleet changes to anything in the **01
Playback** section.

**To make replies louder on one Echo**, follow the same steps, but select
**Medium (+6 dB)** or **High (+12 dB)**. Near maximum volume the boost
gets smaller, and at maximum it adds nothing.

---

## Update an Echo and recover if it goes wrong

On the dashboard, the **UPDATES** tile counts the Echoes whose firmware
is older than the latest release. The **LATEST RELEASE** tile shows that
release. Both tiles are about the Echoes' firmware. The version next to
the **EchoMuse** name at the top of the dashboard, such as `v2.28.0`,
belongs to the controller App itself. Home Assistant updates the App.

A firmware update is the low-risk kind of update. It goes into the Echo's
spare firmware slot, and the old version stays in the other slot. If the
new version fails to start three times, the Echo goes back to the old one
by itself. An emOS update rewrites the boot partition, so it needs more
care. Its steps are further down.

**To update one Echo:**

1. Open the Echo's card and select the **Updates** tab.

   **You should see** a line such as **Update v2.20.0 available** if
   there's an update.
2. Select the **Update to …** button, for example **Update to v2.20.0**. Don't unplug the Echo until
   the update finishes.

   **You should see** these lines in turn:
   - **Fetching latest release from GitHub…**
   - **Deploying v2.20.0 — waiting for reconnect…**
   - **✓ Running v2.20.0** and **✓ Update complete**

   The Echo restarts and is offline for a short time. The dashboard waits
   up to two minutes for it to come back.

The Echo's settings and wake word files stay as they were.

**To update all Echoes:**

1. On the dashboard's **Latest Release** tile, select the circular arrow
   (**Check for updates**) to ask GitHub for the latest release now.
2. Select the upload arrow (**Deploy latest firmware to all devices**).

   **You should see** a window that lists, under **Will update**, the
   Echoes it will update. Only online Echoes that need the update are
   listed.
3. Select the **Deploy v2.20.0** button. The version on the button is the
   version it installs.

**To update emOS**, read this warning first:

> [!CAUTION]
> **An emOS update writes the Echo's boot partition.** Keep the Echo
> powered the whole time. Writing the boot partition takes a second or
> so, and a power cut during that second leaves an Echo that can't start.
> Fixing it then needs TWRP, a USB cable and the setup wizard. TWRP is the
> recovery mode used during setup.
>
> If the new version can't reach the controller, the Echo gives it three
> tries of three minutes each, restarting between tries. Then the Echo
> puts the old version back, with its ring solid amber while it does, and
> restarts on the old version. **Don't unplug it for up to 15 minutes**,
> however stuck it looks.

The emOS panel says it restores the previous emOS image by itself if the
new one fails. That automatic restore covers a new version that starts but
can't reach the controller. It doesn't cover a power cut while the boot
partition is being written, either during the update or during that
restore, so the warning above still applies.

1. Open the Echo's card and select the **Updates** tab. The **emOS**
   panel appears only on Echoes running emOS.
2. In the **emOS** panel, select the **Update to …** button. It shows the
   version it will install.
3. When the confirmation appears, select **OK**.

   **You should see** each stage, ending with the line **✓ emOS …
   running and confirmed**.

### If an update goes wrong

- If you see the message **⚠ Device reconnected on … — auto-rolled
  back**, the new firmware didn't start or couldn't reach the controller,
  and the Echo went back to the old version by itself. The Echo is working.
  Report the version that failed by following
  [Get help with a problem](#get-help-with-a-problem).
- If you see the message **Timed out — check device logs**, the update
  may still have worked. To find out:
  1. Open the **Logs** tab and read the newest lines marked
     **CONTROLLER**.
  2. If you see the line **✓ Update confirmed**, the update worked. Check
     that the **Firmware** row on the Status tab shows the new version.
  3. If you see a line starting **Device auto-rolled back to**, the Echo
     went back to the old version and is working.
  4. If you see a line ending **…has not reconnected since the restart**,
     the Echo isn't back yet. Leave it plugged in for fifteen minutes, then
     check the Status tab. If the Echo still shows as **Offline**,
     [get help](#get-help-with-a-problem).
- If the Echo works worse after an update, roll back to the previous
  version, as below.

#### Roll back to the previous version

> [!WARNING]
> The Echo restarts on its previous version. Don't unplug it until the
> progress box at the foot of the Updates tab says it's running.

1. On the **Updates** tab, select the **Roll back to …** button. It
   shows the version it will go back to. Select **OK** when the
   dashboard asks you to confirm.

   **You should see** the line **Rolling back to v2.18.1…**, then
   **✓ Running v2.18.1**.

---

## Give an Echo new WiFi from your phone

Use this when an Echo can't reach its old WiFi: you moved house, replaced the
router, or changed the network's name or password. You stand next to the
Echo and send it the new network over Bluetooth. The Echo keeps its name,
its settings and its pairing with the controller.

If the Echo is still online, [move it from the
dashboard](#move-an-echo-to-a-new-wifi-network) instead.

> [!IMPORTANT]
> **Joining the WiFi is only half of it.** The Echo also has to reach your
> controller, which runs with Home Assistant. If Home Assistant stays in
> another house, the Echo joins the WiFi there but can't answer you. Don't
> open the controller's ports to the internet to get round this.

**You need:**

- **An Echo running emOS**, our own small system, that has been set up
  before. A new Echo needs the [Quick Start](quickstart.md).
- **Firmware v2027.1.0 and emOS v2027.1.0, or later.** The Early Access
  versions ending in `-ea.1` count too. With an older emOS, an Echo that has
  been unplugged can't offer this, so update it before you move.
- **The Home Assistant app on your phone**, with Bluetooth on and signed in
  as an administrator. We've tested it on an iPhone. The app has to be able
  to open your Home Assistant, so away from home you need the same remote
  access you normally use. If you don't have any, [use a
  computer](#use-a-computer-instead-of-a-phone), which doesn't need it.
- **A network that uses WPA2, or WPA2/WPA3 mixed.** An Echo can't join a
  WPA3-only network, one that asks for a username, or one with a sign-in
  page, like a hotel's.

> [!IMPORTANT]
> **Type the WiFi name exactly as it's set up, including capitals.**
> `HomeWifi` and `homewifi` are different networks, and the Echo won't guess
> which one you meant.

1. **Wait for the slow orange pulse.** It means the Echo can't reach the
   controller. After you plug an Echo in, it can take a little over two
   minutes to appear, and the blue ring empties while you wait.
2. **Start WiFi setup.** Hold the action button, the one with the dot, for
   seven seconds.

   **You should see** a white flash, then a slow blue pulse. The Echo now
   offers setup for ten minutes. Hold the button again if you need longer.
3. **Find the Echo in the app.** Stand within a metre or two of it. In the
   Home Assistant app, open **Settings → Devices & services**. Select **Add**
   on the card named **EchoMuse** and four characters, which are the end of
   the Echo's serial number.

   You may see a second card for the same Echo that shows only an address.
   Leave that one alone.
4. **Enter the new network's name and password.**
5. **Let your phone in.** When the app asks you to authorise it, press the
   action button once. The lights beside it pulse to show you where.

   **You should see** two blue lights running round the ring.
6. **Pair when your phone asks.** Pairing encrypts the connection, so
   somebody listening nearby can't read your password. Your phone doesn't keep the Echo in its
   Bluetooth list.

   **You should see** the app say that the Echo is connected. The ring goes
   dark once the Echo has found the controller, usually within half a
   minute.

### Use a computer instead of a phone

You can do the same from a browser, with no Home Assistant app. We've tested
Chrome on a Mac. Firefox and Safari can't do it.

1. Close the Home Assistant app on your phone. The Echo talks to one phone or
   computer at a time.
2. Hold the action button for seven seconds, until the ring pulses slow blue.
3. In Chrome, open [improv-wifi.com](https://www.improv-wifi.com/) and select
   the button under **Improv via BLE**. The page belongs to the setup standard
   the Echo uses, and your browser talks to the Echo directly.
4. Pick **EchoMuse** and the four characters from the list.
5. Press the action button once when the page asks you to authorise it.
6. Enter the new network's name and password. If your computer asks to pair,
   accept.

   **You should see** the ring go dark once the Echo has found the
   controller, usually within half a minute.

**Identify** on that page makes the Echo's ring pulse violet for 30 seconds, so
you can tell which one you've picked.

### If it doesn't work

#### The app says it was unable to connect

The Echo couldn't join, so it has gone back to the settings it had. The app
shows the same message whatever the cause:

1. Check the network's name first, including its capitals.
2. Then check the password.
3. If you're sure both are right, send them again. The first try after a
   wrong password can fail even when the password is right.

Close the message with the **X** in the corner before you try again. On an
iPhone, the button on the message itself can leave the app stuck on
**Connected**. Then select **Add** on the card again, and press the action
button again when asked.

#### The app says it worked, but the ring pulses orange

The Echo is on the network, but the controller isn't reachable from there.
This happens on a guest network, for example. Hold the action button for
seven seconds and send it the network Home Assistant is on. Until you do, the
Echo keeps the network you gave it. If Home Assistant is in another house, the
Echo can't work from here. If the Echo has
to stay on a separate network, it needs a
[controller address](quickstart.md#stage-3--tell-the-echo-where-the-controller-is-only-if-it-cant-find-it).

#### The Echo doesn't appear in the app

- Check that the ring is pulsing blue. If it's orange, hold the action
  button again.
- Close the app completely and open it again. Check that your phone allows
  it to use Bluetooth.
- Look for an older name. An iPhone can keep showing the first name it saw.
- Move closer, and make sure nobody else is setting up the same Echo. It
  talks to one phone at a time.

#### Holding the button doesn't turn the ring blue

- **The ring is dark.** The Echo has its controller, so there's nothing to
  fix. Change its WiFi [from the
  dashboard](#move-an-echo-to-a-new-wifi-network).
- **Orange lights take turns, or the ring pulses white.** The Echo's WiFi
  works, and it needs [pairing or
  approval](ring-and-buttons.md#orange-lights-taking-turns).
- **The ring flashes white and goes back to orange.** The Echo's firmware is
  too old for this. The way back is the setup wizard over USB, described
  [below](#replacing-your-router-or-mesh).

---

## Move an Echo to a new WiFi network

Use this section when the Echo is online now and can also pick up the new
network from where it stands. If you're replacing your router, see the [next section](#replacing-your-router-or-mesh).

The new network must use WPA2, or WPA2/WPA3 mixed, for its security. An
Echo can't join a WPA3-only network.

The Echo must also be able to reach the controller from the new network.
That works in either of two cases:

- The new network is the same network that Home Assistant is on.
- You've set a [controller address](quickstart.md#stage-3--tell-the-echo-where-the-controller-is-only-if-it-cant-find-it),
  and your router's firewall lets the Echo reach Home Assistant on TCP
  ports 8767 and 8770. TCP ports are numbered connection points on a
  machine, and the firewall has to allow these two.

> [!CAUTION]
> **Keep the old network running until the Echo shows Online on the new
> one.** If the switch fails, the Echo goes back to the old network by
> itself. If the old network is already gone, the Echo has nowhere to go
> back to and can't reach the controller.
>
> You can then [give it new WiFi from your
> phone](#give-an-echo-new-wifi-from-your-phone). If the Echo's software is
> too old for that, getting it back means running the full setup wizard
> again over USB, from step 1, with the Echo in TWRP. TWRP is the recovery mode used
> during setup. The wizard is the cure, but it carries the same risk as an
> emOS update: it writes the boot partition again, and if the boot
> partition is damaged, the Echo can't start. Keep the Echo powered while
> it runs ([Quick Start Stage 5, step
> 8](quickstart.md#step-8-configure-wifi)).
>
> Move one Echo at a time.

1. Open the Echo's card and select the **Config** tab. The WiFi settings
   are at the top.
2. Choose the new network. Under **Visible networks**, select the
   **Scan** button, then select the new network. Or type the network's
   name in the box labelled **SSID**.
3. Type the network's password in the box labelled **Passphrase**. To see
   what you typed, select the **Show** button.
4. Select the **Switch…** button, then the **Confirm switch** button.

   **You should see** a box saying that the Echo is switching and will
   drop offline.
5. Wait about two minutes.

   **You should see** the message **Switched to “…” successfully.** The
   Status tab should also show the Echo as **Online**.

   If the switch fails, the box says that the change failed and the old
   network was restored, and gives the reason. The reason can be that the
   Echo couldn't join the network, couldn't get an address from the
   router, or couldn't reach the controller.
6. Only then move the next Echo. Turn the old network off only after the
   last Echo has moved.

### Replacing your router or mesh

The plan depends on how your Echoes find the controller:

- An Echo on the same network as Home Assistant finds the controller by
  itself, whatever Home Assistant's address is. The dashboard calls this
  **mDNS**: devices announcing themselves on the local network.
- An Echo on a separate network uses the **Controller address** list you
  set in [Quick Start Stage 3](quickstart.md#stage-3--tell-the-echo-where-the-controller-is-only-if-it-cant-find-it).

To check which you have, open **Settings → Config → 05 Advanced →
Controller address**. If you never set an address, the setting reads
**none — mDNS only**.

An Echo's saved WiFi settings are just the network's name, its password
and its security type (WPA2). They aren't tied to a particular router.
The Echo joins any network with that name and password, using
WPA2 or WPA2/WPA3 mixed security. If an Echo is on WiFi but can't find
the controller, it keeps trying, with an orange pulse on its ring. It
connects as soon as the controller appears.

**Simplest: one network, with the same name and password.**

1. Set up the new router or mesh. While you set it up, keep its WiFi off
   or give it a temporary name, so that the Echoes can't move to it before
   Home Assistant is on the new network. At the swap, give it the old
   network's WiFi name and password, using WPA2 or WPA2/WPA3 mixed.
2. If you can, give Home Assistant's machine the same address on the new
   router that it had on the old one. Routers usually call this a DHCP
   reservation. If you can do this, nothing else changes.
3. Swap everything over in one go: switch the old router off, connect
   Home Assistant's machine to the new one, and switch the new one on.
4. If Home Assistant's address changed, check the **Controller LAN IP
   address** setting. It's in Home Assistant itself, on the EchoMuse
   App's **Configuration** tab under **Settings → Apps → EchoMuse**
   ([Quick Start Stage 1](quickstart.md#stage-1--install-the-echomuse-app)).
   That's a different place from the dashboard's Config tab. If you set an address
   there, change it to the new address and restart the App. If the
   setting is empty, restart the App anyway so that it picks up the new
   address.
5. Check the dashboard.

   **You should see** every Echo **Online** within a few minutes.

**If your Echoes are on a separate network** (because you set a
controller address), do this before the swap, while the Echoes are still
connected:

1. Open **Settings → Config → 05 Advanced → Controller address**.
2. Select the **Add address** button and add the address Home Assistant
   will have on the new router. Keep the old address too: the list holds
   several addresses, and the Echo tries each one in turn.
3. Select the **Save & push to fleet** button.

Also check that the new router's firewall lets the Echoes' network reach
Home Assistant on TCP ports 8767 and 8770.

If the **Voice assistant** row on an Echo's Status tab keeps reading
**Waiting for HA** after Home Assistant's address changed, the Echo's
ESPHome entry still points at the old address. ESPHome is the Home
Assistant integration that connects to the Echoes. To fix it, go to
**Settings → Devices & services → ESPHome** in Home Assistant, delete that
Echo's entry, and add it again ([Quick Start Stage
7](quickstart.md#stage-7--add-the-echo-to-home-assistant)). Home Assistant
may give the re-added Echo new entity IDs, which are the names automations
use for the Echo. So check any automation that uses the Echo, such as
[quiet hours](#quiet-hours-stop-an-echo-listening-overnight).

A general networking note: some mesh kits, when set up in router mode
behind your internet provider's box, create their own separate network.
If that puts your Echoes and Home Assistant on different networks, either
switch the mesh to bridge mode (also called access point mode), or give
the Echoes a controller address as described above.

> [!CAUTION]
> **When an Echo can't come back by itself**: in either of these cases,
> the dashboard can't reach the Echo to fix it:
>
> - the Echo can't join the new WiFi at all, because the name, password
>   or security changed
> - the Echo is on a separate network, and none of its controller
>   addresses is reachable.
>
> Switching the old router back on, with Home Assistant reachable from
> it, brings the Echo back. If the old router is gone, [give the Echo new
> WiFi from your phone](#give-an-echo-new-wifi-from-your-phone). If its
> software is too old for that, the only way back
> is the full setup wizard over USB, from step 1, with the Echo in TWRP.
> TWRP is the recovery mode used during setup. That run writes the boot
> partition again ([Quick Start Stage 5, step
> 8](quickstart.md#step-8-configure-wifi)).

If you also want to change the WiFi name or password, do it after the
router swap, as a separate move. Move one Echo at a time, with both the
old and the new network names running
([Move an Echo to a new WiFi network](#move-an-echo-to-a-new-wifi-network)).

---

## Fix a weak or lossy WiFi link

Use these steps when the Link tile is amber or red. The Link tile is the
WiFi tile in the Resources panel on the Echo's Status tab
([what it means](device-card.md#resources-panel)). Don't confuse it with
the **Link** row in the Device panel, which shows whether the connection
is encrypted.

1. **Check the signal bars.** If the tile shows only a few bars, the Echo
   is too far from your access point. Move the Echo closer, or move the
   access point (or add a mesh point) nearer the Echo.
2. **If the bars are full and the tile is still amber**, something is
   interfering with the signal. Move the Echo away from other electronics
   and try another spot.
3. **Use 5 GHz where it reaches.** The tile shows which band the Echo is
   on. If your router uses one name for both bands, the Echo picks a band
   itself, and it can end up on 2.4 GHz and stay there. To keep the Echo
   on 5 GHz, give the 5 GHz band its own name in your router, then move
   the Echo to it with [Move an Echo to a new WiFi network](#move-an-echo-to-a-new-wifi-network).
4. **Turn off the Bluetooth proxy if it's on and you don't need it.** The
   proxy is on if the Status tab shows a **Bluetooth proxy** panel, or if
   the **Bluetooth proxy** switch is on in the **06 Bluetooth** section
   of the Config tab. The proxy's scanning uses the same antenna as the
   Echo's WiFi.
5. **Check again after ten minutes.** The tile's colour covers the last
   ten minutes, and the strip of blocks under it shows each minute.

---

## Quiet hours: stop an Echo listening overnight

There are two ways to do this, and they do different things:

- **The mute button** on the Echo switches its microphones off at the
  Echo itself. The ring turns red, the Echo stays muted through restarts,
  and only the button can unmute it. Home Assistant can see whether the
  Echo is muted, through the Echo's **Microphone Muted** sensor, but
  can't change it.
- **Setting the wake word to No wake word** in Home Assistant stops the
  wake word working. The microphones stay on, so the action button still
  works. When Home Assistant asks a follow-up question, the Echo still
  listens for your answer. On an Echo that listens for its own wake word,
  nothing is sent while the wake word is off. Such an Echo needs firmware
  v2.18.0 or later for the **No wake word** setting; the **Firmware** row on the Status tab shows
  the version. With older firmware, the Echo refuses the change, and the
  **Wake word** setting in Home Assistant snaps back.

To mute by hand, press the mute button at night and again in the morning.

To schedule quiet hours, set up two Home Assistant automations that
change the Echo's **Wake word** setting. In Home Assistant, this setting
is an entity, which is what automations act on. You'll find it on the
Echo's device page under **Settings → Devices & services → ESPHome**.

1. In Home Assistant, go to **Settings → Automations & scenes** and create
   an automation.
2. Add a **Time** trigger, such as 22:00.
3. Add the action that selects an option (`select.select_option`). Point
   it at the Echo's **Wake word** entity, and choose the option **No wake
   word**.
4. Save the automation. Then make a second automation for the morning
   that selects the wake word again. The wake word is the only other
   option the setting offers. It's either a ready-made wake word in lower
   case, such as **hey jarvis**, or a custom model's own name.

**You should see** the Echo's **Wake word** setting on its device page
change at those times. Home Assistant can't mute an Echo, so a schedule
can only turn the wake word off; the microphones stay on.

---

## Is it recording?

What sound an Echo sends depends on the **Wake word detection** setting,
in the **02 Wake word** section of the [Config](device-card.md#config)
tab. The line under that setting starts with **Now:** and says what the
Echo is doing right now.

- With the option **On this Echo**, which is the default, the line reads
  **Now: listening privately**. Nothing leaves the Echo until it hears
  its wake word. Then it sends what you say, until you stop speaking. A
  false wake sends a few seconds you didn't mean to send. If the Echo's
  **Save wake clips** switch is on, it also sends the 2 seconds before
  each wake, and the **Now:** line says so.
- With the option **On the controller**, the line reads **Now: streaming
  continuously**. The Echo sends its microphone to the controller all
  the time, on your network.

While the Echo is listening to you, its ring lights up, solid green by
default.

The controller passes what you say to Home Assistant's speech-to-text.
Whether that stays in your home or goes to a cloud service depends on how
you set up your Home Assistant voice assistant. EchoMuse doesn't decide
it.

The controller keeps recordings only if one of these is turned on. All
three are off by default:

- **Save utterances** keeps the last ten requests from each Echo. It's in
  the **03 Microphones** section, under **▸ Advanced**.
- **Save wake clips** keeps the 2 seconds before each wake. It's set on one
  Echo at a time, for an Echo that listens for its own wake word.
- **Save wake-word samples** keeps short clips around each wake. It works
  when the controller listens for the wake word.

[listening.md](listening.md) has the full rules.

---

## Find which Echo is which

1. Open a card and select the **Identify** button at the top.

   **You should see** that Echo's ring flash violet for 30 seconds, and
   the button change to read **Flashing…**.

If there's no **Identify** button, the Echo is offline. If the button is
pale, the Echo needs a firmware update ([details](device-card.md#the-top-of-the-card)).
To give the Echo a clearer name, select its label and type a new one.

---

## Get help with a problem

Collect the following on the same day the problem happens. The card shows
only the last 50 turns and 50 log lines, with no dates.

1. **Note the time** the problem happened, and your time zone.
2. **Download a support bundle.** Open **Settings**: it's the ⚙ at the
   top right of the dashboard, marked (2) in [this picture](device-card.md#open-the-card).
   Then select **Support**, then **Collect bundle**, then **Download**.

   **You should see** the button show the file's size.

   The bundle covers every Echo, with roughly the last 24 hours of logs
   and turns. The bundle doesn't record your time zone, so tell the helper
   which one you're in (step 1). The bundle is built to be posted publicly.
   It leaves out:
   - what you said, and recordings
   - labels, which become `device-1`, `device-2` and so on
   - WiFi names and IP addresses
   - passwords, keys and account names.

   Before you send it, open it (it's a text file) and check that:
   - the Echoes are named `device-1` and so on
   - your room names don't appear
   - searching for your WiFi name, or for something you said, finds
     nothing.

   [support-bundle.md](support-bundle.md) lists everything in the bundle.
3. **Say which Echo it was.** The bundle keeps each Echo's serial number.
   Tell the person helping you the last four characters, which are on the
   card's info line (`X0AB` for Kitchen in the pictures). They can then
   match the Echo to its `device-N`.
4. **Take screenshots** of the Echo's **Status** tab. If the problem was
   about hearing or answering, take one of its **Activity** tab too. If
   you're not sure which Echo it was, screenshot the dashboard overview
   and the **Activity** tab of each Echo that was in use. If the same
   lines keep appearing in the Echo's **Logs** tab, screenshot those too.
5. **Attach a recording** only if the Echo misheard you and the **Save
   utterances** setting was on. To download the recording, select the
   **⤓** button on the Activity tab. A recording is your voice in your
   home, so think before posting it publicly.
6. **Post** in a [GitHub issue](https://github.com/wilbowes/EchoMuse/issues)
   or in our [Discord](https://discord.gg/Bb5GfuV7Sa)'s public channels,
   where everyone can read along. If someone sends you a command in a
   private message, ask them to post it in the channel instead, and read
   [Console](device-card.md#console) before running anything.
