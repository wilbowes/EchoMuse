# Changelog

## 2027.1.0-ea.1 (Early Access)

**An Echo that has lost its WiFi can be given a new network from the Home Assistant app on your phone, or from Chrome.** Hold the action button for 7 s, and it offers setup over Bluetooth for 10 minutes; one more short press lets the phone in. It needs an Echo running emOS, with both updates below: the Echo's **Updates** tab shows an emOS panel if it does. The steps are in [Fixing problems](https://github.com/wilbowes/EchoMuse/blob/main/docs/fixing-problems.md#give-an-echo-new-wifi-from-your-phone).

**The Echo still has to reach your controller.** In a house without your Home Assistant it joins the WiFi, but it can't answer you.

**Version numbers now follow the calendar:** 2027.1.0 is January 2027's release, for the controller, the firmware and emOS alike. It comes after 2.29. The numbers aren't tied to Home Assistant's: 2027.1.0 doesn't need Home Assistant 2027.1. The three parts can also differ, because each one only changes number when it has changed.

**Update in this order:** the controller, then the firmware (v2027.1.0-ea.1), then emOS (emos-v2027.1.0-ea.1). The controller offers both on each Echo's **Updates** tab. Keep the Echo powered while emOS updates, and don't unplug it for up to 15 minutes: [read this first](https://github.com/wilbowes/EchoMuse/blob/main/docs/fixing-problems.md#update-an-echo-and-recover-if-it-goes-wrong).

**No database changes since 2.29.0.** You can go back to the 2.29.0 controller without restoring anything.

### New

- **WiFi setup over Bluetooth**, using the open Improv Wi-Fi standard. It starts only when you hold the button on an Echo that can't reach its controller, and the password is only accepted over an encrypted link (#1476).
- **Save wake clips**, off by default and set on one Echo at a time. An Echo that listens for its own wake word can also send the 2 seconds before each wake, so you can play back a false one in Activity. The clip is sent after your command, never ahead of it, and muting discards it (#1466).
- **How long the Echo waits for you to answer** when Home Assistant asks a question: 1 to 15 seconds, still 5 unless you change it (#1425).

### Improved

- **An Echo sends no audio until it has its settings.** For about a second after starting it could send some to your controller, if the controller asked, even when set to listen privately. Now it sends nothing until it's told how to listen (#1477).
- **Whispered requests get through more often**: about 8 in 10 on our test Echo, up from 2 in 10 (#1445).
- **The ring points at the person speaking**, not at the microphone in use, on the Echo Dot 2nd gen, Echo Dot 3rd gen and Echo 2nd gen (#1451, #1467, #1475).
- **Your request uses about a tenth of the WiFi it did**: 22 kbps instead of 256 (#1449).
- **"Stop" and pause act on music straight away**, even while the Echo is talking. They used to wait for the conversation to end (#1474).
- **Pressing the action button during an announcement stops it** (#1464).
- **An Echo left alone no longer writes to its flash every 30 seconds.** This affected 64-bit emOS and FireOS 5. The flash we checked showed no wear from it (#1469).
- **Pickup has an Auto preset**, which is what the default always did. Front and Rear used the microphones at the sides, and now use the front and rear ones. If you chose either before, pick it again to get the right one (#1432).

### Fixed

- **An announcement during a ringing timer** played over the ring, and the ring then went silent for 8 to 11 seconds. They now take turns, and the timer's light stays on and steady until you stop it (#373).
- **A WiFi change from the dashboard to a network without the controller never came back** on emOS. The Echo now returns to its old network after about 2 minutes and says why (#1476).
- **A long announcement could make the controller drop a healthy Echo** (#1453).
- Saying the wake word and then nothing no longer keeps the Echo listening to an empty room (#1448).
- The green ring could stay lit for up to 27 seconds after the microphone had closed (#1440).
- Cancelling a reply could make the next one end early, so the Echo listened while it was still talking (#1450, #1462).
- The speaker could lock up after 12 hours of audio with no silent moment (#1463).
- A wake word model uploaded again under the same name is used straight away, without a restart (#1455). A second word installed while an Echo reconnects is too (#1461).
- A wake word model in use as an Echo's second word can no longer be deleted (#1468).
- A saved wake sample now holds all the audio that set the wake word off. It used to stop just short of it (#1383).
- With wake word detection on the controller, two Echoes starting together could stop one listening for a second (#1441).
- The setup wizard no longer trusts a stock boot copy that was cut short, and hides Cancel while the boot partition is written, because it never stopped the write (#1433). It no longer calls two red lights a failed boot: on earlier emOS versions that was an Echo waiting for WiFi (#1431). With this emOS the ring empties while it waits, then pulses orange.

### Removed

- **Three app options that did nothing**: Wake word model, Wake word sensitivity and Device approval policy. Set them in the dashboard, as before (#1434).

### Not tested yet

- **WiFi setup over Bluetooth on an Echo Dot 3rd gen, from an Android phone, or in a browser other than Chrome on macOS.** If you try one, tell us how it went. Until you know it works on yours, make sure you could set the Echo up again over USB before you rely on this away from home.

### Known issues

- **On FireOS 5 (no emOS panel on the Echo's Updates tab), the Echo can drop off WiFi for about half a minute, or reboot by itself, within a few minutes of EchoMuse starting or after a button press.** This is not new. Echoes running emOS are not affected.
- On FireOS 5, a wrong WiFi password entered in the dashboard takes 45 seconds to be reported. The Echo goes back to its old network by itself.
- One-word commands said quietly, such as "stop", can still be missed (#1327).
- Two wake words that sound alike can be confused: the Echo wakes once, but the Activity tab may name the other word.
- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).

### Thanks

For code: @mvanhorn (#1425), @costajohnt (#1450), @Seyamalam (#1383), and @DaSonOfPoseidon (#1410, #1411, #1419) for the code checks behind this release.

For reports that led to a change: @Padde86 (#1293), @KaiPschm (#1400), @love2cad (#1424), @Elijaht-dev (#1444), @midiland (#1375), @ModulesUnraveled (#373) and @xster2 (#1327).

## 2.29.0-ea.5 (Early Access)

**The SSH switch on an Echo's Config tab works without setting Advanced to Device first.** Nothing else changes from ea.4. Firmware stays at v2.21.0-ea.4 and emOS at emos-v0.12.

**No database changes since 2.28.0.**

### Fixed

- **SSH couldn't be turned on for an Echo that follows the fleet's Advanced settings**, which every Echo does by default: the switch was locked along with the rest of the section. If you set Advanced to Device to get round it, you can set it back to Fleet and SSH stays as it is (#1415).

### Known issues

- Two wake words that sound alike can be confused: the Echo wakes once, but the Activity tab may name the other word.
- With Hey Mycroft, the end of the wake word can still reach speech-to-text in front of the command (#1173).
- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).

## 2.29.0-ea.4 (Early Access)

**An Echo can now wake to two words.** On its Config tab under Wake word, tap 2 on a second word's tile; both words go to your main Home Assistant assistant. Pair with firmware v2.21.0-ea.4, which this controller offers, and emOS emos-v0.12. An Echo on older firmware keeps to one word unless the controller listens for its wake word.

**No database changes since 2.28.0.**

### Improved

- **A second wake word per Echo**, with its own sensitivity. The Activity tab shows which word woke each turn. The same word, or two models that say the same phrase, can't be picked for both. Home Assistant's wake word picker still shows the first word only (#112).
- **A custom wake model can bring its own sensitivity.** A model trained with a recommended setting uses it until you move the slider (#112).

### Known issues

- Two wake words that sound alike can be confused: the Echo wakes once, but the Activity tab may name the other word.
- With Hey Mycroft, the end of the wake word can still reach speech-to-text in front of the command (#1173).
- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).

## 2.29.0-ea.3 (Early Access)

**Festive mode turns the idle ring into a slow, dim red and green chase.** It's off by default: switch it on under Ring, for the whole fleet or one Echo. This release also fixes an Echo that could stop hearing its wake word after a long time up, and a voice turn that could hang when Home Assistant cancelled it. Pair with firmware v2.21.0-ea.3, which this controller offers, and emOS emos-v0.12.

**No database changes since 2.28.0.**

### Improved

- **Festive mode** (Ring section): while the Echo is idle the ring shows a slow chase of dim red and green. Mute, volume and link rings still show over it. It works with any firmware (#1381).

### Fixed

- **An Echo could stop hearing its wake word for good** after enough microphone read errors, while still showing as listening. It now reopens the microphone (#1396).
- **A voice turn hung for up to 30 s when Home Assistant cancelled it mid-command**, for example to play an announcement. It now ends straight away (#1390).
- **One dashboard tab left open on a sleeping phone could freeze voice turns on every Echo.** A tab that stops reading is now dropped after 2 s (#1392).
- **After the controller restarted or the link dropped mid-turn, a button or follow-up turn could keep streaming** on an Echo set to listen privately. The Echo now stops it (#1397).
- **Deploy all could flash an older release over an Echo running newer firmware**, although the dialog said it would leave it alone. A downgrade now needs to be forced (#1394).
- **An emOS update could make an untested image the known-good one** if the link dropped between writing it and the restart. The update now stays on trial until the Echo restarts into it (#1395).
- **An Echo with a certificate file it cannot read now refuses to connect, rather than connecting without encryption.** Hold the action button for 7 s to pair it again (#1399).
- The media player plays only http and https URLs (#1398).

### Known issues

- With Hey Mycroft, the end of the wake word can still reach speech-to-text in front of the command (#1173).
- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Thanks

@MikeFez (#1390); @DaSonOfPoseidon (#1205, #1372, #1384, #1385, #1387, #1388) and @Seyamalam (#1364) for the code checks and tests behind this release.

## 2.29.0-ea.2 (Early Access)

**Sendspin music no longer turns to noise 15–30 seconds into a track.** With firmware v2.21.0-ea.1 the Echo misread Music Assistant's Opus audio once it was sent more than about 17 seconds ahead, which Music Assistant does on most tracks (#1376). Pair with firmware v2.21.0-ea.2, which this controller offers, and emOS emos-v0.12. Nothing else has changed since 2.29.0-ea.1.

**No database changes since 2.28.0.**

### Fixed

- **Sendspin music streamed as Opus turned to noise 15–30 seconds into a track** on firmware v2.21.0-ea.1. FLAC streams were not affected (#1376, #1377).

### Known issues

- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Thanks

@breakthestatic (#1376, #1377).

## 2.29.0-ea.1 (Early Access)

**Sendspin now needs Music Assistant 2.10.7 or later.** With firmware v2.21.0-ea.1 the Echo sends only what the current Sendspin spec defines, so Music Assistant stops logging it as a "non-compliant client". Music Assistant 2.10.0 to 2.10.6 still expects the older forms and can no longer pair with it.

The session now starts where your wake word ended, and an Echo that loses its wake word files gets them back by itself. Pair with firmware v2.21.0-ea.1, which this controller offers, and emOS emos-v0.12.

**No database changes since 2.28.0.**

### Improved

- **The session starts where your wake word ended**, found by the Echo on every wake, instead of a fixed 260 ms before the wake word fired. In testing the end of the wake word stopped turning up in front of the command ("Auto, play…") (#1173), and it should help commands that lost their first word (#987, #1070). This works for the built-in wake words; a wake word you trained with the forge keeps the old timing for now.
- **An Echo that cannot load its wake word files gets them reinstalled straight away** when it reports it, and starts listening again without a restart. It used to wait up to 15 minutes, and then needed a restart as well (#1355).
- **Wake word files are written to flash before they count as installed.** A restart within about 30 s of an install could leave a file empty (#1355).
- **Switching Sendspin off and on no longer loses the Echo from Music Assistant** until Music Assistant is restarted (#1360).
- The speaking meter on the ring now starts when the reply starts playing on the Echo, rather than on an estimate (#1120).
- The Echo's log says which settings each config change altered (#1334).
- The setup wizard says "unlocked Echo" in place of amonet-biscuit, and lists the Echo 2nd gen's USB id (#1340).
- The wizard's boot backups carry the Echo's last four characters, and restoring another Echo's backup is refused (#1345).
- At step 7 the wizard lists only the Echo's console, and a USB claim that fails at steps 1–2 names the adb server left running from the unlock (#1346).

### Fixed

- **An Echo with its wake threshold at or under the barge-in bar could cut off its own replies** with nobody talking, then start an empty turn (#1281).
- The wizard's unlock check could not read the boot loader on the recovery that amonet 1 installs (TWRP 3.2.3), so the check never ran there (#903).

### Known issues

- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Thanks

@danielhernik (#1281), @forming (#1120), @Seyamalam (#1209).

## 2.28.0-ea.5 (Early Access)

The fleet page now says which Echoes a fleet change will not reach, and Roll back asks before it acts. Pair with firmware v2.20.0-ea.4 and emOS emos-v0.12-ea.3, which this controller offers. Neither has changed since 2.28.0-ea.4.

**No database changes since 2.28.0-ea.2. Coming from 2.28.0-ea.1 or earlier, this release upgrades the controller's database to v34, and that cannot be undone in place.** A backup of the v33 database, `echomuse.db.pre-v33.bak`, is written beside it first. To go back you must restore that backup, losing anything recorded since; an older controller refuses to start on a v34 database.

### Improved

- **The fleet page names the Echoes that keep their own settings** for each section, and after Save & push to fleet says which Echoes it left unchanged (#1315).
- An offline Echo's greyed-out Update button says why: "Echo offline — connect it to update." (#1322)
- Wake word names are shown in title case, as in "Hey Jarvis", and the Logs heading reads "Device and controller logs" (#1322).

### Fixed

- **Roll back restarted the Echo on its previous version at one click**, right beside Update. It now asks first (#1322).
- **The Refused link status told you to delete the Echo and approve it again**, which can change its Home Assistant entity IDs. It now says to hold the action button for 7 s and select Approve pairing, and to delete only if no prompt appears (#1322).
- WiFi Scan and Switch network showed to every user but only work for admins. They now show only to admins, and everyone else sees a note (#1322).

### Known issues

- The end of the wake word can reach speech-to-text in front of the command, as in "Auto, play…" or "Remnant" (#1173).
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

## 2.28.0-ea.4 (Early Access)

A fresh install can save its fleet settings again, and the Dot 3rd gen's mute light can no longer disagree with its ring. Pair with firmware v2.20.0-ea.4 and emOS emos-v0.12-ea.3, which this controller offers.

**No database changes since 2.28.0-ea.2. Coming from 2.28.0-ea.1 or earlier, this release upgrades the controller's database to v34, and that cannot be undone in place.** A backup of the v33 database, `echomuse.db.pre-v33.bak`, is written beside it first. To go back you must restore that backup, losing anything recorded since; an older controller refuses to start on a v34 database.

### Improved

- **The Echo points its microphones at you sooner.** It now locks onto your direction as soon as you start speaking, instead of waiting for the speech gate to open (#1302).
- The wake word Sensitivity hint says which way to move the slider, and that near-misses are listed on Activity (#1306).

### Fixed

- **On a new 2.28.0-ea.2 or ea.3 install, saving Fleet Config always failed** with "would_drop_keys" (#1294).
- **An Echo's settings opened before the fleet settings had loaded could save with missing or wrong values** (#1296).
- **On the Dot 3rd gen, pressing mute twice quickly could leave the ring and the mute button light showing opposite states** until a reboot, with the Echo not answering its wake word. The mute now follows the button's own latch. Needs firmware v2.20.0-ea.4 (#1300).
- **Installing wake word files while a dashboard terminal was open on that Echo** re-sent every file and cut the terminal off. The install now waits until the terminal is closed, and says so (#896).
- **emOS on a FireOS 6 Echo: a WiFi change to a network that gave it no address could leave it offline.** emOS now puts the previous network back by itself after 3 minutes without one, and tries both DHCP reply modes. Needs emOS emos-v0.12-ea.3 (#1163, #1235).

### Known issues

- The end of the wake word can reach speech-to-text in front of the command, as in "Auto, play…" or "Remnant" (#1173).
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Thanks

@mvanhorn and @normakm (#1302), @Devily0204 (#1300, from #1224).

## 2.28.0-ea.3 (Early Access)

Voice commands work on Home Assistant 2026.12, so update before you move to it. Pair with firmware v2.20.0-ea.3 and emOS emos-v0.12-ea.2, which this controller offers. emOS is unchanged.

**No database changes since 2.28.0-ea.2. Coming from 2.28.0-ea.1 or earlier, this release upgrades the controller's database to v34, and that cannot be undone in place.** A backup of the v33 database, `echomuse.db.pre-v33.bak`, is written beside it first. To go back you must restore that backup, losing anything recorded since; an older controller refuses to start on a v34 database.

### Improved

- **The Dot 3rd gen's volume goes lower.** Its lowest step was too loud. Every setting below 100% is now quieter than before, so you may want to turn it up once; 100% is unchanged. Needs firmware v2.20.0-ea.3 (#1284).

### Fixed

- **On Home Assistant 2026.12, every voice command ended with "No text recognized".** Home Assistant now applies a microphone volume setting that voice satellites send. EchoMuse didn't send one, so Home Assistant used zero and silenced the audio. EchoMuse now asks for the audio unchanged (#1287).
- The emOS update no longer refuses every Dot 3rd gen with "the load addresses or the command line changed" (#1283).

### Known issues

- The end of the wake word can reach speech-to-text in front of the command, as in "Auto, play…" or "Remnant" (#1173).
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Thanks

@breakthestatic (#1283, #1284).

## 2.28.0-ea.2 (Early Access)

Sign in to the dashboard through your own identity provider, and find an Echo by flashing its ring. Pair with firmware v2.20.0-ea.2 and emOS emos-v0.12-ea.2, which this controller offers.

**This release upgrades the controller's database to v34, and that cannot be undone in place.** A backup of the v33 database, `echomuse.db.pre-v33.bak`, is written beside it first. To go back to 2.28.0-ea.1 you must restore that backup, losing anything recorded since; an older controller refuses to start on a v34 database. Each migration now runs in a single transaction, so one that fails leaves the database as it was (#1202).

### New

- **Sign in through an OpenID Connect provider** (Authentik, Keycloak and the like), with dashboard roles taken from the provider's groups. Password sign-in stays on unless you turn it off. With it off, a local account cannot get you in if the provider is down: unset `OIDC_PASSWORD_LOGIN` and restart the controller (#868).
- **Identify an Echo from the dashboard.** Its ring flashes violet for 30 seconds over everything else, mute included. Needs firmware v2.20.0-ea.2 (#860).
- **SSH into an Echo running emOS**, switched on per Echo from its settings (#1168).
- **Keep as many wake samples as you choose** (it was a fixed 50 per Echo), **and export an Echo's samples as one zip,** grouped by label (#1174, #962).

### Improved

- One frame at the wake threshold now barges in during a reply, as a deliberate wake word often holds the lower barge-in bar for a single frame (#1223).
- A wake word the Echo acted on during an announcement now takes the turn (#1236).
- The leftover echo of an interrupted reply no longer ends the interrupting turn early (#1226).
- An armv7 Echo's encrypted link uses ChaCha20: decrypting a reply takes 1.0% of a core instead of 3.4% (#1213).
- Uploading firmware no longer freezes the dashboard while it is processed.

### Fixed

- The setup wizard no longer stops at Connect Device with "Cannot read properties of undefined" (#1206).

### Known issues

- The end of the wake word can reach speech-to-text in front of the command, as in "Auto, play…" or "Remnant" (#1173).
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@anthony-hull (#868), @midiland (#1174, #962), @AndyVaile (#1206).

## 2.28.0-ea.1 (Early Access)

The Echo Dot 3rd gen joins the setup wizard, and Home Assistant gets each Echo's CPU temperature. Pair with firmware v2.20.0-ea.1 and emOS emos-v0.12-ea.1, which this controller offers.

**This release upgrades the controller's database to v33, and that cannot be undone in place.** A backup of the v32 database, `echomuse.db.pre-v32.bak`, is written beside it first. To go back to 2.27.0-ea.6 or 2.27.0 you must restore that backup, losing anything recorded since; an older controller refuses to start on a v33 database.

### New

- **Set up an Echo Dot 3rd gen with the setup wizard.** It installs emOS, the only option for this model, and runs through to the Echo registering (#1160).
- **Home Assistant shows each Echo's CPU temperature and its hottest thermal zone** as diagnostic sensors, disabled by default. They need firmware that reports them, and appear only on Echoes that can (#1138).

### Improved

- The setup wizard installs emOS only; the FireOS-native install is no longer offered on screen (#1183).
- A timer ringing on one Echo now wins the wake word, so "stop" reaches the Echo that is ringing (#862).
- With update checks turned off, opening the dashboard no longer contacts GitHub (#1150).

### Fixed

- The controller no longer asks a private Echo to start its microphone before that Echo has reported how it listens (#1185).
- A clean restart is no longer reported as an unplanned boot (#1135).
- Switching the wake word model in the dashboard now updates Home Assistant's wake word select (#1151).
- A reconnecting Echo's old audio connection is closed instead of left half-open (#751).
- An Echo's start script stops only its own LED controller rather than every process of that name (#1002).

### Known issues

- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@kargeor (#1138), @GreatBizarro (#1151), @DaSonOfPoseidon (#1002).

## 2.27.0-ea.6 (Early Access)

Wake word scoring on the controller uses less CPU. Controller only: pair with firmware v2.19.0-ea.4 and emOS emos-v0.11-ea.2, which this controller offers.

### Improved

- **Scoring the wake word on the controller takes about 39% less CPU per streaming Echo,** with identical scores. This helps most with Echoes set to "On the controller" or with older firmware (#176, #1108).
- The controller image moves to the current Python 3.12 base image (#1088).

### Known issues

- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@forming (#1108).

## 2.27.0-ea.5 (Early Access)

A follow-up question now plays the wake sound, and a firmware install sends the release you just saw. Controller only: pair with firmware v2.19.0-ea.4 and emOS emos-v0.11-ea.2, which this controller offers.

### Improved

- **When Home Assistant asks a follow-up question, the Echo plays the wake sound as it opens the mic for your answer,** so you can tell it is waiting. It follows the same "Wake sound" setting and needs firmware that can play it (#1095).

### Fixed

- **A firmware install straight after a controller update could send the previous firmware.** Installs now ask GitHub for the latest release first, and use the controller's cached list only if GitHub cannot answer (#1098).
- The setup wizard no longer says on-device wake word scoring is off by default. It is on by default; the wizard now says where the setting is (#1101).

### Known issues

- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@LukasScarfe (#1095).

## 2.27.0-ea.4 (Early Access)

Volume steps like stock, and Home Assistant's 1% is just audible. Pair with firmware v2.19.0-ea.4 and emOS emos-v0.11-ea.2, which this controller offers.

### Improved

- **The volume buttons step 1 dB through 36 levels, and the ring shows all of them,** with three brightnesses for each of the 12 LEDs, as stock does. Before, each press was 4 dB. Needs firmware v2.19.0-ea.4; older firmware keeps its old steps.
- **Home Assistant's 1% is now just audible.** 0% is silent, 1% is the quietest button step and 100% the loudest; before, the bottom 37% was near-silent. A percentage from HA or Sendspin lands on a button step, so the ring matches. **An HA automation that sets a volume, say 30%, will play louder than before.**
- On the Echo gen 2 (radar), the quietest step is set lower to suit its bigger speaker, and the volume button tone is 6 dB lower, where its woofer made it stand out above the music.

### Fixed

- **The wizard's Build emOS step said no emOS release existed.** The controller read only the 10 newest GitHub releases, and Early Access releases had pushed the latest emOS release off that list. It now reads 100 (#1090). Also in GA 2.26.4.

### Known issues

- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@alexwoolfson and @merlinschumacher (#1090).

## 2.27.0-ea.3 (Early Access)

The Echo gen 2 sounds like stock, Echoes find their way back after a network outage, and emOS gets its DNS from your router. Pair with firmware v2.19.0-ea.3 and emOS emos-v0.11-ea.2, which this controller offers.

### New

- **The Echo gen 2 (radar) has its own voicing.** With firmware v2.19.0-ea.3 its speaker is corrected for its driver and, like stock, gets more bass and presence as the volume goes down. It was tuned against a stock radar at 30, 60 and 90% (#1077).

### Improved

- The controller stops cleanly in about two seconds on `docker stop` or an add-on restart, and closes its database first; before, it was killed after ten (#1073).
- Support bundles include what the dashboard showed and point out common problems they find.
- The setup wizard refuses an Echo it does not recognise in the FireOS flow too, so an unsupported model is never patched as a Dot. The Echo Dot 3rd gen is not supported yet.
- The wizard names the amonet v1 layout under an amonet 2 unlock, and links to the FAQ for it (#1056).
- `EM_OWW_RUNTIME_DIR` can move the wake word runtime off `/app` (#1042).
- The "never mind" ring takes your LED scene's colour.

### Fixed

- **A WiFi change to a hidden network never joined it,** and an Echo set up before its network was hidden could not rejoin after a restart. Needs firmware v2.19.0-ea.3 and emOS emos-v0.11-ea.2 (#1068).
- **A wake word install cut off at connect was not retried,** and one started from the dashboard needed a restart (#1029).

### Known issues

- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Thanks

@wazootyman (#1077), @Majorhub (#1073), @scragnog (#1042) and @SP3NGL3R (#1056).

## 2.27.0-ea.2 (Early Access)

The Dot's new sound, the Echo gen 2 (radar), and release downloads work again. Pair with firmware v2.19.0-ea.2, which this controller offers.

**This release changes the database (schema v32), and it cannot be undone.** The first start resets the old Speech and Music EQ presets to Flat and turns Speech boost off, on every Echo and in fleet settings; a custom EQ curve is kept. Afterwards, an older controller refuses the database and does not start, so going back to 2.27.0-ea.1 means restoring a backup of the add-on taken before this update.

### New

- **The Dot plays with its own voicing.** With firmware v2.19.0-ea.2 the Echo Dot's speaker is corrected for its driver, compressed in three bands as stock is, and gets louder in even 4 dB steps per volume press. Flat, Warm and Clear in the EQ are now relative to it, and Speaker protection is no longer shown for these Echoes, since the voicing needs it on. Speech boost is gone: a filter on voice replies does that job. Tell us how it sounds, voice and music both (#229).
- **The Echo gen 2 (radar).** The setup wizard puts emOS on it, using the radar init in emOS Early Access (emOS only: the FireOS route refuses radar), and Home Assistant shows each Echo's own model instead of calling every one a Dot (#687).
- **emOS Early Access.** This controller offers emOS releases named `emos-vX.Y-ea.N`; a GA controller never does (#1018).

### Improved

- The EQ curve lines each band's point up with its fader.

### Fixed

- **Firmware updates, the wizard's firmware step and the emOS update all failed to download** with "Got more than 8190 bytes", after GitHub lengthened a header on its download redirect (#1021).
- **The wizard's emOS step failed with HTTP 413 behind a proxy** such as nginx. The boot image now goes in 512 KB pieces (#769, #800, #1001).
- **Talking over a reply let up to 250 ms more of it into your command,** so "never mind" could reach Home Assistant with the reply's last words in front of it (#688).
- **"Never mind" ended on the error sound.** A turn Home Assistant ends with nothing to say now ends on a brief green ring (#688).

### Known issues

- Radar plays through the plain output chain: its speaker has not been voiced yet.
- With the new voicing, some voice replies may sound slightly muddy, and the new sound has not yet been checked for waking its own Echo at high volume. Please report either.
- A command spoken straight on from the wake word loses its first word when the controller detects the wake word (#987).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- Updating an Echo's firmware can stall the controller for a few seconds; a reply playing at that moment may stutter (#770).
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).

### Thanks

@vithurshanselvarajah, @jcsnider, @sascha-hemi and @colin715 (#687), @volfyd (#1021), @Maximo1970 (#769), @itm1960 (#1001) and @jmealo (#688).

## 2.27.0-ea.1 (Early Access)

Lighter on a small controller, and the 5 second wake stall is fixed. Pair with firmware v2.19.0-ea.1, which this controller offers. No database changes.

### New

- **Half the memory when every Echo listens for itself.** The wake word and audio filter libraries now load only when a feature needs them: 185 MB to 88 MB on our controller with three Echoes listening privately (#952).
- **The wake word scorer does the same work for less CPU.** A streaming version of openWakeWord's embedding model gives identical scores from only the audio that is new. The controller installs it on Echoes running v2.19.0-ea.1 (#893, #894).

### Improved

- The device ports, 8767 and 8770, are add-on options, for a host where something else already holds them (#720).
- The dashboard can be used from the keyboard, its text fields match the rest of the page, and its sizes and spacing come from one scale (#947, #949, #950, #951, #955).
- The controller's code is split into modules, with tests that hold each control message to the published device interface. Nothing should look different; please report anything that does (#907–#944).
- Release images are checked on a Raspberry Pi 3/4's CPU as well as on older x86 CPUs, and a release refuses an image that failed the check (#994, #996).
- aiohttp 3.14.5 (#989).

### Fixed

- **A wake detected by the controller could be scored about 5 seconds late,** after one stall filled its audio queue. The start of the command was cut off, and a farther Echo could take the turn. Audio that has waited too long is now skipped (#946).
- **A Bluetooth proxy started twice at controller start dropped that Echo's connection** (#904).
- **Light-level changes in the first 30 seconds after an Echo connected never reached Home Assistant** (#911).
- **The dashboard read the database on the controller's main loop,** which delayed speaker audio and LED frames while a tab was open (#912).
- **An Echo that never came back from an update was reported as "auto-rolled back".** It now says it did not reconnect (#919).
- The fleet update says "restarting…", not "rebooting…": the Echo restarts its software and does not reboot (#902).

### Known issues

- A command spoken straight on from the wake word loses its first word when the controller detects the wake word (#987).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- Updating an Echo's firmware can stall the controller for a few seconds; a reply playing at that moment may stutter (#770).
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).

### Thanks

@Dutch365 (#946, #967) and @forming (#720).

## 2.29.0

An Echo can now wake to two words, and the end of the wake word stops turning up in front of your command. Pair with firmware v2.21.0, which this controller offers, and emOS v0.12.

### Before you update

**No database changes since 2.28.0.** You can go back to 2.28.0 without restoring anything.

**Sendspin now needs Music Assistant 2.10.7 or later.** The Echo now sends only what the current Sendspin spec defines. Music Assistant 2.10.0 to 2.10.6 expects the older forms and can no longer pair with an Echo on firmware v2.21.0 (#1371).

### New

- **A second wake word per Echo.** On an Echo's Config tab under Wake word, tap 2 on a second word's tile. It has its own sensitivity, and both words go to your main Home Assistant assistant. The Activity tab shows which word woke each turn. The same word, or two models that say the same phrase, can't be picked for both, and Home Assistant's wake word picker still shows the first word only. Needs firmware v2.21.0 (#112).
- **A custom wake word can bring its own sensitivity.** A model trained with a recommended setting uses it until you move the slider (#112).
- **Festive mode**, off by default, in the Ring section: while the Echo is idle its ring shows a slow chase of dim red and green. Mute, volume and link rings still show over it (#1381).

### Improved

- **The session starts where your wake word ended**, found by the Echo on every wake, instead of a fixed 260 ms before the wake word fired. In testing the end of the wake word stopped turning up in front of the command (#1173), and it should help commands that lost their first word (#987, #1070). A wake word you trained yourself keeps the old timing for now. Needs firmware v2.21.0.
- **An Echo that can't load its wake word files gets them again straight away** and starts listening without a restart. It used to wait up to 15 minutes and then needed one. The files are also written to flash before they count as installed (#1355).
- Switching Sendspin off and on no longer loses the Echo from Music Assistant until Music Assistant restarts (#1360).
- The speaking meter on the ring starts when the reply starts playing on the Echo, rather than on an estimate (#1120).
- The Echo's log says which settings each config change altered (#1334).
- The setup wizard names each boot backup for its Echo and refuses to restore another Echo's (#1345). At step 7 it lists only the Echo's console, and a USB claim that fails at steps 1–2 names the adb server left running from the unlock (#1346). It also says "unlocked Echo" in place of amonet-biscuit, and lists the Echo 2nd gen's USB id (#1340).

### Fixed

- **An Echo could stop hearing its wake word for good** after enough microphone read errors, while still showing as listening. It now reopens the microphone. Needs firmware v2.21.0 (#1396).
- **After the controller restarted or the link dropped mid-turn, a button or follow-up turn could keep streaming** on an Echo set to listen privately. The Echo now stops it. Needs firmware v2.21.0 (#1397).
- **An Echo with a certificate file it can't read now refuses to connect, rather than connecting without encryption.** Hold the action button for 7 s to pair it again. Needs firmware v2.21.0 (#1399).
- **A voice turn hung for up to 30 s when Home Assistant cancelled it mid-command**, for example to play an announcement. It now ends straight away (#1390).
- **An Echo could cut off its own replies** with nobody talking when its wake threshold was at or under the barge-in bar. Needs firmware v2.21.0 (#1281).
- **SSH couldn't be turned on for an Echo that follows the fleet's Advanced settings**, which every Echo does by default (#1415).
- **One dashboard tab left open on a sleeping phone could freeze voice turns on every Echo.** A tab that stops reading is now dropped after 2 s (#1392).
- **Deploy all could put older firmware on an Echo running a newer build**, although the dialog said it would leave it alone. A downgrade now needs to be forced (#1394).
- **An emOS update could make an untested image the known-good one** if the link dropped between writing it and the restart. It now stays on trial until the Echo restarts into it (#1395).
- The media player plays only http and https URLs (#1398).
- The wizard's unlock check couldn't read the boot loader on the recovery that amonet 1 installs, so the check never ran there (#903).

### Known issues

- **On FireOS 5, the Echo can drop off WiFi for about half a minute, or reboot by itself, within a few minutes of EchoMuse starting or after a button press.** It can also leave the mute button's light off while the Echo is still muted. Android crashes because EchoMuse stops its media service. This is not new in this release, and a fix is being tested. Echoes running emOS are not affected.
- If an Echo loses its link just as it hears the wake word, its ring can stay green for up to 30 s. It is not listening: the microphone closes after 3 s.
- Two wake words that sound alike can be confused: the Echo wakes once, but the Activity tab may name the other word.
- With Hey Mycroft, the end of the wake word can still reach speech-to-text in front of the command (#1173).
- A command spoken straight on from the wake word can still lose its first word now and then (#987, #1070).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track (#856).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Checked

UAT on six Echoes (FireOS 5; emOS on three Dot 2nd gens, one of them set up from scratch through the wizard; Dot 3rd gen; Echo 2nd gen), 2026-12-24: pass with findings, 48 dashboard controls and 24 guided steps (22 pass, 2 pass with findings). Report: docs/uat-results/2.29.0.md.

### Thanks

@MikeFez (#1390), @danielhernik (#1281), @forming (#1120), @Seyamalam (#1209, #1364), @breakthestatic (#1376, #1377), and @DaSonOfPoseidon (#1205, #1304, #1372, #1384, #1385, #1387, #1388) for the code checks behind this release.

## 2.28.0

The Echo Dot 3rd gen joins the setup wizard, barge-in listens on more of the Echo's microphones, and you can sign in through your own identity provider. Pair with firmware v2.20.0 and emOS v0.12, which this controller offers.

### Before you update

**This release changes the database (schema v34), and it cannot be undone.** A backup of your current database, `echomuse.db.pre-v32.bak`, is written beside it first, and each migration now runs in a single transaction, so one that fails leaves the database as it was (#1202). No settings are reset. An older controller refuses the migrated database and does not start, so going back to 2.27 means restoring that backup or a backup of the add-on taken before this update, losing anything recorded since.

**The setup wizard now installs emOS only.** Echoes already set up on FireOS keep working as they are (#1183).

### New

- **Set up an Echo Dot 3rd gen with the setup wizard.** It installs emOS, the only option for this model, and runs through to the Echo registering. With firmware v2.20.0 it has its own voicing, Bluetooth and echo removal against its own speaker (#1160, #1230, #1134, #1139).
- **Barge-in listens on more than one microphone.** While the Echo is replying it also scores other microphones for the wake word. On a Dot 2nd gen at 3 m over a full-volume reply, barge-ins caught went from 4.25 in 11 to 8.25 in 11. Needs firmware v2.20.0 (#1240, #1241).
- **Sign in through an OpenID Connect provider** (Authentik, Keycloak and the like), with dashboard roles taken from the provider's groups. Password sign-in stays on unless you turn it off. With it off, a local account cannot get you in if the provider is down: unset `OIDC_PASSWORD_LOGIN` and restart the controller (#868).
- **Identify an Echo from the dashboard.** Its ring flashes violet for 30 seconds over everything else, mute included. Needs firmware v2.20.0 (#860).
- **SSH into an Echo running emOS**, switched on per Echo from its settings. Needs emOS v0.12 (#1168).
- **Home Assistant shows each Echo's CPU temperature and its hottest thermal zone** as diagnostic sensors, disabled by default, on Echoes whose firmware reports them (#1138).
- **Keep as many wake samples as you choose** (it was a fixed 50 per Echo), **and export an Echo's samples as one zip,** grouped by label (#1174, #962).
- **Music Assistant can send stereo Opus,** about a third of FLAC's bytes for no more CPU. Needs firmware v2.20.0 (#1159).

### Improved

- **The Echo points its microphones at you sooner.** It locks onto your direction as soon as you start speaking, instead of waiting for the speech gate to open (#1302).
- **The fleet page names the Echoes that keep their own settings** for each section, and after Save & push to fleet says which Echoes it left unchanged (#1315).
- **The Dot 3rd gen's volume goes lower.** Every setting below 100% is quieter than before, so you may want to turn it up once; 100% is unchanged (#1284).
- One frame at the wake threshold now barges in during a reply, as a deliberate wake word often holds the lower barge-in bar for a single frame (#1223).
- A wake word the Echo acted on during an announcement now takes the turn (#1236), and the leftover echo of an interrupted reply no longer ends the interrupting turn early (#1226).
- A timer ringing on one Echo now wins the wake word, so "stop" reaches the Echo that is ringing (#862).
- The wake word Sensitivity hint says which way to move the slider, and that near-misses are listed on Activity (#1306).
- An armv7 Echo's encrypted link uses ChaCha20: decrypting a reply takes 1.0% of a core instead of 3.4% (#1213).
- emOS checks `/data` with its own e2fsck on every boot (#1182).
- With update checks turned off, opening the dashboard no longer contacts GitHub (#1150).
- Uploading firmware no longer freezes the dashboard while it is processed.
- An offline Echo's greyed-out Update button says why, wake word names are shown in title case, and the Logs heading reads "Device and controller logs" (#1322).
- Every file the controller image downloads at build time is checked against a pinned checksum (#1325).

### Fixed

- **Roll back restarted the Echo on its previous version at one click**, right beside Update. It now asks first (#1322).
- **The Refused link status told you to delete the Echo and approve it again**, which can change its Home Assistant entity IDs. It now says to hold the action button for 7 s and select Approve pairing, and to delete only if no prompt appears (#1322).
- **A fleet setting saved while an Echo had its own value for it changed nothing on that Echo,** and the fleet page did not say so. It now does (#1315).
- **An Echo's settings opened before the fleet settings had loaded could save with missing or wrong values** (#1296).
- **Installing wake word files while a dashboard terminal was open on that Echo** re-sent every file and cut the terminal off. The install now waits until the terminal is closed, and says so (#896).
- **Barging in over music let the music come back up under the interrupting reply.** It now stays ducked until that reply ends. Needs firmware v2.20.0 (#1243).
- **On the Echo 2nd gen, the speaker hissed at idle and the lowest volume step was too loud.** Needs firmware v2.20.0 (#1153, #1157).
- **emOS on a FireOS 6 Echo: a WiFi change to a network that gave it no address could leave it offline.** emOS now puts the previous network back by itself after 3 minutes without one, and tries both DHCP reply modes. Needs emOS v0.12 (#1163, #1235).
- WiFi Scan and Switch network showed to every user but only work for admins. They now show only to admins, and everyone else sees a note (#1322).
- The controller no longer asks a private Echo to start its microphone before that Echo has reported how it listens (#1185).
- A clean restart is no longer reported as an unplanned boot (#1135).
- Switching the wake word model in the dashboard now updates Home Assistant's wake word select (#1151).
- A reconnecting Echo's old audio connection is closed instead of left half-open (#751).
- An Echo's start script stops only its own LED controller rather than every process of that name (#1002).

### Known issues

- The end of the wake word can reach speech-to-text in front of the command, as in "Auto, play…" or "Remnant" (#1173).
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- An Echo that plays the wake word itself, as in a spoken message that contains it, can wake on its own playback and take the turn; its echo cancelling then removes the request, so nothing is answered.
- With music playing on one Echo, a nearer Echo of a different model can lose the wake word to it.
- Barge-in on the Dot 3rd gen can take more than one try at a distance.
- On FireOS 5, the mute button light can go out a few minutes after a reboot while the Echo stays muted.
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A Sendspin stream that Music Assistant starts within a moment of the Echo connecting can lose its first two seconds.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- A speech-to-text engine that detects the end of speech itself (Cloud STT v2, some Wyoming engines) can cut a command off at a pause.

### Checked

Full UAT on six Echoes (FireOS 5; emOS on a Dot with a 32-bit kernel, a 64-bit kernel and a fresh firebreak FireOS 6 unlock through the wizard; Dot 3rd gen; Echo 2nd gen), 2026-12-08: pass, 46 dashboard controls and 18 guided steps (15 pass, 1 pass with findings, 2 not run). Report: docs/uat-results/2.28.0.md.

### Thanks

@kargeor (#1138), @anthony-hull (#868), @midiland (#1174, #962), @mvanhorn and @normakm (#1302), @breakthestatic (#1283, #1284), @Devily0204 (#1300), @danielhernik (#1243), @chrismcneil (#1153, #1157), @Starker3 and @technotiger (#1134), @costajohnt (#1146), @GreatBizarro (#1151) and @DaSonOfPoseidon (#1002).

## 2.27.2

One fix on top of 2.27.1, needed for Home Assistant 2026.12. Pair with firmware v2.19.0 and emOS v0.11, which this controller offers. No database changes.

### Fixed

- **On Home Assistant 2026.12, every voice command ended with "No text recognized".** Home Assistant now applies a microphone volume setting that voice satellites send. EchoMuse didn't send one, so Home Assistant used zero and silenced the audio. EchoMuse now asks for the audio unchanged. Home Assistant 2026.11 is unaffected.

## 2.27.1

One fix on top of 2.27.0. Pair with firmware v2.19.0 and emOS v0.11, which this controller offers. No database changes.

### Fixed

- **The setup wizard stopped at Connect Device with "Cannot read properties of undefined (reading 'iterateKeys')".** It never gave the ADB library a place to keep the browser's key, which only mattered once an Echo asked for one, and Echoes unlocked with a current firebreak do. The wizard now keeps a key in the browser. Rooted FireOS accepts only the key of the computer that unlocked it, so if the wizard says the Echo did not accept the browser's key, start the Echo in TWRP (`firebreak twrp`) and connect again (#1206, #1208). Thanks @JamShady and @davlaw.

## 2.27.0

The Dot's own voicing, the Echo 2nd gen, volume steps like stock, and half the memory on a small controller. Pair with firmware v2.19.0 and emOS v0.11, which this controller offers.

### Before you update

**This release changes the database (schema v32), and it cannot be undone.** A backup is written beside it first. The first start resets the old Speech and Music EQ presets to Flat and turns Speech boost off, on every Echo and in fleet settings; a custom EQ curve is kept. An older controller refuses the migrated database and does not start, so going back to 2.26 means restoring that backup or a backup of the add-on taken before this update.

**An HA automation that sets a volume, say 30%, will play louder than before** (see the volume change below).

### New

- **The Dot plays with its own voicing.** With firmware v2.19.0 the Echo Dot's speaker is corrected for its driver and compressed in three bands as stock is. Flat, Warm and Clear in the EQ are now relative to it, and Speaker protection is no longer shown for these Echoes, since the voicing needs it on. Speech boost is gone: a filter on voice replies does that job (#229).
- **The Echo 2nd gen (radar).** The setup wizard puts emOS on it (emOS only: the FireOS route refuses radar), it has its own voicing, tuned against a stock radar at 30, 60 and 90%, and Home Assistant shows each Echo's own model instead of calling every one a Dot (#687, #1077).
- **Volume steps like stock.** The buttons step 1 dB through 36 levels, and the ring shows all of them, with three brightnesses for each of the 12 LEDs. Home Assistant's 1% is now just audible: 0% is silent, 1% is the quietest button step and 100% the loudest, where before the bottom 37% was near-silent. A percentage from HA or Sendspin lands on a button step, so the ring matches. On the radar the quietest step is lower and the button tone 6 dB quieter, to suit its bigger speaker. Needs firmware v2.19.0; older firmware keeps its old steps.
- **Half the memory when every Echo listens for itself.** The wake word and audio filter libraries load only when a feature needs them: 185 MB to 88 MB on our controller with three Echoes listening privately (#952).
- **Wake word scoring takes less CPU,** with identical scores: on the Echo, a streaming version of openWakeWord's embedding model works from only the new audio (#893, #894); on the controller, about 39% less per streaming Echo (#176, #1108).

### Improved

- When Home Assistant asks a follow-up question, the Echo plays the wake sound as it opens the mic for your answer. It follows the "Wake sound" setting (#1095).
- "Never mind" ends on a brief ring in your LED scene's colour, not the error sound (#688).
- The controller stops cleanly in about two seconds on `docker stop` or an add-on restart, and closes its database first; before, it was killed after ten (#1073).
- The device ports, 8767 and 8770, are add-on options, for a host where something else already holds them (#720).
- The dashboard can be used from the keyboard, its text fields match the rest of the page, and its sizes and spacing come from one scale (#947, #949, #950, #951, #955).
- The setup wizard refuses an Echo it does not recognise in the FireOS flow too, so an unsupported model is never patched as a Dot, and names the amonet v1 layout under an amonet 2 unlock (#1056). The Echo Dot 3rd gen is not supported yet.
- Support bundles include what the dashboard showed and point out common problems they find.
- `EM_OWW_RUNTIME_DIR` can move the wake word runtime off `/app` (#1042).
- The EQ curve lines each band's point up with its fader.
- The controller's code is split into modules, with tests that hold each control message to the published device interface. Nothing should look different; please report anything that does (#907–#944).
- Release images are checked on a Raspberry Pi 3/4's CPU as well as on older x86 CPUs (#994, #996). Python 3.12 base image refreshed and aiohttp 3.14.5 (#1088, #989).

### Fixed

- **A wake detected by the controller could be scored about 5 seconds late,** after one stall filled its audio queue. The start of the command was cut off, and a farther Echo could take the turn (#946).
- **A WiFi change to a hidden network never joined it,** and an Echo set up before its network was hidden could not rejoin after a restart. Needs firmware v2.19.0 and emOS v0.11 (#1068).
- **A firmware install straight after a controller update could send the previous firmware** (#1098).
- **Talking over a reply let up to 250 ms more of it into your command,** so "never mind" could reach Home Assistant with the reply's last words in front of it (#688).
- **A wake word install cut off at connect was not retried,** and one started from the dashboard needed a restart (#1029).
- A Bluetooth proxy started twice at controller start dropped that Echo's connection (#904).
- Light-level changes in the first 30 seconds after an Echo connected never reached Home Assistant (#911).
- The dashboard read the database on the controller's main loop, which delayed speaker audio and LED frames while a tab was open (#912).
- An Echo that never came back from an update was reported as "auto-rolled back"; it now says it did not reconnect (#919).
- The setup wizard said on-device wake word scoring is off by default. It is on (#1101).

### Known issues

- On the Echo Dot, a voice reply can crackle at 90% volume and above.
- With music playing on one Echo, a nearer Echo of a different model can lose the wake word to it.
- A command spoken straight on from the wake word can lose its first word (#987, #1070).
- Both 3.5 mm jack channels can be silent on emOS (#999).
- The emOS update refuses an amonet 1 Echo that boots from slot B (#973).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).

### Checked

Full UAT on four Echoes (FireOS 5, emOS 32-bit, emOS 64-bit, Echo 2nd gen), 2026-11-08: pass, 45 dashboard controls and 16 guided steps. Report: docs/uat-results/2.27.0.md.

### Thanks

@vithurshanselvarajah, @jcsnider, @sascha-hemi and @colin715 (#687), @wazootyman (#1077), @jmealo (#688), @LukasScarfe (#1095), @forming (#720, #1108), @Dutch365 (#946, #967), @Majorhub (#1073), @scragnog (#1042) and @SP3NGL3R (#1056).

## 2.26.4

One fix on top of 2.26.3. Pair with firmware v2.18.1, which this controller offers. No database changes.

### Fixed

- **The wizard's Build emOS step said no emOS release existed.** The controller read only the 10 newest GitHub releases, and newer Early Access releases had pushed the latest emOS release off that list. It now reads 100 (#1090). Thanks @alexwoolfson and @merlinschumacher.

## 2.26.3

One fix on top of 2.26.2, released from 2.26.2's own code. Pair with firmware v2.18.1, which this controller offers. No database changes.

### Fixed

- **The wizard's emOS step failed with HTTP 413 behind a reverse proxy.** The boot image went to the controller in one 9 MB request, which nginx and similar proxies refuse by default. It now goes in 512 KB pieces, so the proxy's upload limit no longer matters (#1010, #800). Thanks @Maximo1970 (#769), @itm1960 and @jfiger (#1001).

## 2.26.2

One fix on top of 2.26.1, released from 2.26.1's own code. Pair with firmware v2.18.1, which this controller offers. No database changes.

### Fixed

- **Firmware and emOS updates failed to download.** GitHub's download link now sends a header longer than the controller would accept, so "Update" did nothing and the log showed `Got more than 8190 bytes`. Release checks were unaffected, which is why the update was still offered (#1021).

## 2.26.1

Fixes on top of 2.26.0. Pair with firmware v2.18.1, which this controller offers. No database changes.

### Improved

- An uploaded wake word model is checked before it is installed, and a file that cannot run is refused with the reason (#876).
- A message the Echo listens after ends on 200 ms of quiet, whatever padding the speech engine added (#781).
- aiohttp 3.14.4 and websockets 17.2, and a refreshed base image (#775, #881, #882).

### Fixed

- **A custom wake word model could leave an Echo deaf.** A model exported with a `[batch, 1, 1]` output crashed the controller's wake listener about 30 seconds in, and it restarted in a loop (#869).
- **A question asked from inside a voice turn got no answer.** `assist_satellite.ask_question` called from the turn's own intent spoke the question, opened the answer window about 30 seconds late, and Home Assistant reported no answer (#506).
- **"No wake word" stayed stored for an Echo whose firmware cannot honour it,** so Home Assistant read "No wake word" while the Echo still woke. The controller now gives the setting up and Home Assistant shows the wake word again (#776).
- **The wizard refused an amonet 1 Echo that had once been on amonet 2.** It now tells the two apart by the bootloader that runs (#845).
- **The wizard told Firefox and Safari users on HTTPS that the address was not secure.** It now says to open the page in Chrome or Edge (#844).

### Known issues

- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- Updating several Echoes' firmware at once can stall the controller for a few seconds; a reply playing at that moment may stutter.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).

## 2.26.1-ea.1 (Early Access)

Fixes on top of 2.26.0. Pair with firmware v2.18.1-ea.1, which this controller offers. No database changes.

### Improved

- An uploaded wake word model is checked before it is installed, and a file that cannot run is refused with the reason (#876).
- A message the Echo listens after ends on 200 ms of quiet, whatever padding the speech engine added (#781).
- aiohttp 3.14.4 and websockets 17.2, and a refreshed base image (#775, #881, #882).

### Fixed

- **A custom wake word model could leave an Echo deaf.** A model exported with a `[batch, 1, 1]` output crashed the controller's wake listener about 30 seconds in, and it restarted in a loop (#869).
- **A question asked from inside a voice turn got no answer.** `assist_satellite.ask_question` called from the turn's own intent spoke the question, opened the answer window about 30 seconds late, and Home Assistant reported no answer (#506).
- **"No wake word" stayed stored for an Echo whose firmware cannot honour it,** so Home Assistant read "No wake word" while the Echo still woke. The controller now gives the setting up and Home Assistant shows the wake word again (#776).
- **The wizard refused an amonet 1 Echo that had once been on amonet 2.** It now tells the two apart by the bootloader that runs (#845).
- **The wizard told Firefox and Safari users on HTTPS that the address was not secure.** It now says to open the page in Chrome or Edge (#844).

### Known issues

- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- Updating several Echoes' firmware at once can stall the controller for a few seconds; a reply playing at that moment may stutter.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).

## 2.26.0

Bluetooth connections, Sendspin, emOS updates from the dashboard, and the nearest Echo answers. Pair with firmware v2.18.0, which this controller offers.

### New

- **Bluetooth connections through an Echo (#656).** Home Assistant can now connect to Bluetooth devices through an Echo's proxy; until now the proxy only passed on their adverts. Off by default: turn on "Allow connections" under Config → Bluetooth. Turning it on encrypts that proxy's port, so it goes offline in Home Assistant until you enter the key shown under the toggle. Three connections per Echo. Devices that need pairing are refused. Needs firmware v2.18.0.
- **Sendspin player.** Music Assistant can play to Echoes directly, in sync across rooms. Turn it on per Echo under Config → Sendspin, then pair it from Music Assistant with the token shown there. Needs firmware v2.18.0.
- **Update emOS from the dashboard (#573).** An Echo on emOS gets an emOS panel on its Updates tab. The controller rebuilds the Echo's own image around the new release, checks it at every step, and the Echo restores the previous image by itself if the new one does not reach the controller. Works on amonet 1 and 2. Needs emOS 0.10 or later as the release to install; keep the Echo powered while it updates.
- **The loudest Echo answers (#747).** When more than one Echo hears the wake word, the one that heard it loudest takes the turn. Until now it was the first to report, which is mostly chance at close range. A house with two or more Echoes waits a quarter of a second to compare; a house with one never waits. A wake word spoken over a reply is still decided by which Echo heard it first.
- **Stop a ringing timer in any language (#736).** Say the wake word and then anything at all. The wake word pauses the ring; anything spoken stops it, on whichever Echo is ringing; if nothing is said for four seconds the ring resumes. The English stop-word list is gone. A command spoken over a ringing timer stops the timer and is not sent to Home Assistant.
- **Turn the wake word off from Home Assistant (#552).** Home Assistant's wake word picker for an Echo now has "No wake word", which stops that Echo answering to it while the button still works. The mute button's state is reported to Home Assistant as well. Needs firmware v2.18.0.
- **Response level (#636).** Config → Playback → "Response level" raises spoken replies by 6 or 12 dB against the Echo's volume, for a house that keeps music low. The boost is capped so a reply is never louder than full volume. Needs firmware v2.18.0.
- **Collect labelled wake-word examples.** Config → Wake word can save score candidates above a tunable floor and every detector hit, for an Echo whose wake word is detected on the controller. Activity plays the clips and lets an admin label them as wake word, not wake word or unsure. Capture is opt-in, clips stay on the controller, and each Echo retains at most 50, except a labelled clip, which is also copied into a permanent archive on disk, organised by label.
- **Reply wait (#805).** The add-on option "Reply wait (seconds)", or `EM_TTS_WAIT_TIMEOUT` for the container, sets how long a turn waits for Home Assistant to begin answering. It stays at 30 seconds unless you change it, up to 120. Raise it if your conversation agent uses tools.

### Improved

- A finished timer rings for up to 15 minutes, as Home Assistant's Voice PE does; it was 2 minutes (#694).
- A physical volume button plays a short tone at the new level when nothing else is playing; Config → Playback → "Volume button sound" turns it off (#637). Needs firmware v2.18.0.
- "Remote volume arc" under Config → Ring shows the level on the ring when the volume is changed from Home Assistant (#713). Needs firmware v2.18.0.
- "Wake word microphone" under Config → Microphones → Advanced picks which microphone listens for the wake word, for an Echo whose centre microphone has failed (#705). Needs firmware v2.18.0.
- An announcement from Home Assistant lights the ring as a spoken reply does (#779).
- Each Echo reports its flash wear and why it last booted (#709).
- The Link row shows `wss (TLS) · no token` in amber for an Echo that is encrypted but has not been issued a token (#725).
- Deleting an Echo says what it leaves behind in Home Assistant (#726).
- `LOG_LEVELS` sets the log level per area, for example `echomuse.player=DEBUG` (#378), and the support bundle reports the levels in force (#797).
- The wizard says why a step failed, and asks for `f1r30s.zip` when it is not on the Echo instead of stopping (#850).
- Re-provisioning an Echo the controller already knows offers to keep its record or delete it, and carries on when you choose (#850).
- The wizard reads back what each step wrote before reporting it done (#267, #268).
- The wizard gives the emOS image build a deadline and says while it is waiting (#692), and a failed emOS WiFi step collects the Echo's network log (#773).
- The wizard accepts an amonet 1 Echo carrying TWRP 3.7.0_9-bboe (#768).
- The wizard and the docs say which ring states need a restore and which only need patience (#642).
- Discovery announces on the controller's own network interface only, which fixes a multi-homed host (#604).
- The image picks up Debian security fixes weekly (#802).

### Fixed

- A command said without a pause after the wake word lost its first word: "tell me a joke" arrived as "me a joke" (#829).
- After a power cut mid-stream, Home Assistant showed the Echo as playing and ignored play and pause until the controller restarted (#749).
- A container started without a `.env` kept its database, device certificates and recordings inside the container and lost them when it was recreated (#629).
- Talking over a reply while Home Assistant was unreachable gave silence, with no ring cue and nothing in Activity (#417).
- A local add-on build failed on CPUs without x86-64-v2 (#750).

### Known issues

- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.
- Updating several Echoes' firmware at once can stall the controller for a few seconds; a reply playing at that moment may stutter.
- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).
- Bluetooth connections: one connection in testing took 10 seconds to establish; the others took about one.

### Before you update

**This release migrates the database (schema v28–v31).** A backup is written beside it first. An older controller will not start on the migrated database, so going back means restoring that backup.

### Tested

Acceptance run on three Echoes (FireOS 5, emOS on the 32-bit kernel, emOS on the 64-bit kernel), 2026-10-11: `docs/uat-results/2.26.0.md`.

### Thanks

@Ahtran360 (the arbitration report, #747), @DaSonOfPoseidon (#552, and asked for Bluetooth connections, #656), @evy0311 (#699, #713, #716), @shawnsi (#705, #730), @WegoW (#805, #811), @MikeFez (wake-word samples, #696), @forming (#722, #723, #724, #725, #726, #757, #797), @sascha-hemi (#749, #750), @bboe (#768, #267), @Nils3311 (the German timer report, #736), @NicFragale (#604), @cordlessblues (#629), @bapesupreme (#642), @PipTheBirb (#767) and @rolandsteinmeyer (#496).

## 2.26.0-ea.3 (Early Access)

Fixes from release testing on top of 2.26.0-ea.2: the provisioning wizard, and mute across a power cut. Pair with firmware v2.18.0-ea.3, which this controller offers.

### Fixed

- **The provisioning wizard did not say why a step failed.** The failure box read "Click Retry first" with the reason only in the log underneath. It now gives the reason, and the box to restore a boot image appears only when there is one to restore (#850).
- **The wizard stopped at step 3 when `f1r30s.zip` was not on the Echo.** It now asks for the file, checks it and copies it over (#850).
- **Re-provisioning an Echo the controller already knows** printed an error telling you to delete it, above a button that kept it. The step now offers the two choices and carries on when you pick one (#850).
- **A muted Echo could come back unmuted after a power cut** within a few seconds of the mute press. Fixed in firmware v2.18.0-ea.3 (#849).

### Known issues

- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).
- An Echo that restarts and rejoins a playing Sendspin group can fall out of sync until the next track.
- A fleet setting saved while an Echo has its own value for it changes nothing on that Echo, and the fleet page does not say so.

## 2.26.0-ea.2 (Early Access)

With Echoes in more than one room, the one you are nearest now answers, and a command said straight after the wake word keeps its first word. Pair with firmware v2.18.0-ea.2, which this controller offers.

### New

- **The loudest Echo answers (#747).** When more than one Echo hears the wake word, the one that heard it loudest takes the turn. Until now it was the first to report, which is mostly chance at close range. A house with two or more Echoes waits a quarter of a second to compare; a house with one never waits. A wake word spoken over a reply is still decided by which Echo heard it first.
- **Turn the wake word off from Home Assistant (#552).** Home Assistant's wake word picker for an Echo now has "No wake word", which stops that Echo answering to it while the button still works. The mute button's state is reported to Home Assistant as well. Needs firmware v2.18.0-ea.2.
- **Response level (#636).** Config → Playback → "Response level" raises spoken replies by 6 or 12 dB against the Echo's volume, for a house that keeps music low. The boost is capped so a reply is never louder than full volume. Needs firmware v2.18.0-ea.2.
- **Reply wait (#805).** The add-on option "Reply wait (seconds)", or `EM_TTS_WAIT_TIMEOUT` for the container, sets how long a turn waits for Home Assistant to begin answering. It stays at 30 seconds unless you change it, up to 120. Raise it if your conversation agent uses tools.

### Improved

- "Remote volume arc" under Config → Ring shows the level on the ring when the volume is changed from Home Assistant (#713). Needs firmware v2.18.0-ea.2.
- "Wake word microphone" under Config → Microphones → Advanced picks which microphone listens for the wake word, for an Echo whose centre microphone has failed (#705). Needs firmware v2.18.0-ea.2.
- An announcement from Home Assistant lights the ring as a spoken reply does (#779).
- The support bundle reports the log levels in force (#797).
- A failed emOS WiFi step in the wizard collects the Echo's network log (#773).
- The wizard reads back what each step wrote before reporting it done (#267, #268).
- The wizard accepts an amonet 1 Echo carrying TWRP 3.7.0_9-bboe (#768).
- The wizard and the docs say which ring states need a restore and which only need patience (#642).
- Discovery announces on the controller's own network interface only, which fixes a multi-homed host (#604).
- The image picks up Debian security fixes weekly (#802).

### Fixed

- A command said without a pause after the wake word lost its first word: "tell me a joke" arrived as "me a joke" (#829).
- A container started without a `.env` kept its database, device certificates and recordings inside the container and lost them when it was recreated (#629).
- Talking over a reply while Home Assistant was unreachable gave silence, with no ring cue and nothing in Activity (#417).

### Known issues

- A turn is occasionally logged as empty although its recording holds clear speech (#815).
- An emOS Echo on the 32-bit kernel sometimes reconnects without rebooting (#816).

### Thanks

@Ahtran360 (the arbitration report, #747), @DaSonOfPoseidon (#552), @evy0311 (#713, #716), @shawnsi (#705, #730), @WegoW (#805, #811), @forming (#723, #724, #757, #797), @bboe (#768, #267), @NicFragale (#604), @cordlessblues (#629), @bapesupreme (#642) and @PipTheBirb (#767).

## 2.26.0-ea.1 (Early Access)

Bluetooth connections, emOS updates from the dashboard, and a timer you can stop in any language. Pair with firmware v2.18.0-ea.1, which this controller offers.

### New

- **Bluetooth connections through an Echo (#656).** Home Assistant can now connect to Bluetooth devices through an Echo's proxy; until now the proxy only passed on their adverts. Off by default: turn on "Allow connections" under Config → Bluetooth. Turning it on encrypts that proxy's port, so it goes offline in Home Assistant until you enter the key shown under the toggle. Three connections per Echo. Devices that need pairing are refused. Needs firmware v2.18.0-ea.1.
- **Sendspin player.** Music Assistant can play to Echoes directly, in sync across rooms. Turn it on per Echo under Config → Sendspin, then pair it from Music Assistant with the token shown there. Needs firmware v2.18.0-ea.1.
- **Update emOS from the dashboard (#573).** An Echo on emOS gets an emOS panel on its Updates tab. The controller rebuilds the Echo's own image around the new release, checks it at every step, and the Echo restores the previous image by itself if the new one does not reach the controller. Works on amonet 1 and 2. Needs emOS 0.10 or later as the release to install; keep the Echo powered while it updates. Schema v30 records each Echo's emOS version.
- **Collect labelled wake-word examples.** Config → Wake word can now save score candidates above a tunable floor and every detector hit. Activity plays the clips and lets an admin label them as wake word, not wake word or unsure. Capture is opt-in, clips stay on the controller, and each Echo retains at most 50 — except a labelled clip, which also copies into a permanent, uncapped archive on disk, organised by label. Schema v29 adds the clip review records.
- **Stop a ringing timer in any language (#736).** Say the wake word and then anything at all. The wake word pauses the ring; anything spoken stops it, on whichever Echo is ringing; if nothing is said for four seconds the ring resumes. The English stop-word list is gone. A command spoken over a ringing timer stops the timer and is not sent to Home Assistant.

### Improved

- A finished timer rings for up to 15 minutes, as Home Assistant's Voice PE does; it was 2 minutes (#694).
- A physical volume button plays a short tone at the new level when nothing else is playing; Config → Playback → "Volume button sound" turns it off (#637). Needs firmware v2.18.0-ea.1.
- `LOG_LEVELS` sets the log level per area, for example `echomuse.player=DEBUG` (#378).
- Each Echo reports its flash wear and why it last booted (#709).
- The Link row shows `wss (TLS) · no token` in amber for an Echo that is encrypted but has not been issued a token (#725).
- Deleting an Echo says what it leaves behind in Home Assistant (#726).
- The wizard gives the emOS image build a deadline and says while it is waiting (#692).

### Fixed

- After a power cut mid-stream, Home Assistant showed the Echo as playing and ignored play and pause until the controller restarted (#749).
- The Sendspin pairing token could not be reached under fleet scope (#715).
- A local add-on build failed on CPUs without x86-64-v2 (#750).

### Known issues

- With Echoes in different rooms, the one that answers is the one that heard the wake word first, which is not always the nearest (#747).
- Adopting a Dot from the Home Assistant add-on can hang at "Sending the escrowed image" (#689).
- Bluetooth connections: one connection in testing took 10 seconds to establish; the others took about one.

### Before you update

**This release migrates the database (schema v28–v31).** A backup is written beside it first. An older controller will not start on the migrated database, so going back means restoring that backup.

### Thanks

@MikeFez (wake-word samples, #696), @evy0311 (volume tone, #699), @sascha-hemi (#749, #750), @forming (#722, #725, #726), @DaSonOfPoseidon (asked for Bluetooth connections, #656), @Nils3311 (the German timer report, #736) and @rolandsteinmeyer (#496).

## 2.25.0

Private listening, pairing from the Echo, and mute that works. Pair with firmware v2.17.0, which this controller offers.

### New

- **Private listening.** An Echo can detect its own wake word and send nothing until it hears it, then only what you say. Existing installs keep listening on the controller; to switch an Echo, set Config → Wake word → Wake word detection to "On this Echo". New installs start there. Needs firmware v2.17.0. Spec: docs/listening.md.
- **Pairing replaces the Secure link button.** Hold an Echo's action button for 5 seconds and approve it on the dashboard; it gets its link credentials. Once an Echo has used them, a connection without them is refused, and the Echo's Link row says why. Older firmware is paired from the dashboard with **Pair**.
- **Mute from Home Assistant and Music Assistant** silences the Echo, and unmute brings the volume back (#641).
- **Wake sound.** An optional tone when an Echo hears its wake word, at its own level, for anyone who can't see the ring (#120). Needs firmware v2.17.0.
- **One controller address for the whole fleet.** Config → Advanced sets an ordered list that the wizard writes and every Echo tries before mDNS (#647).

### Improved

- With several Echoes, the one that heard you first answers, judged by when each captured the wake word rather than when its message arrived (#639).
- EQ, bass guard and limiter move onto the Echo when its firmware supports it, so a change is heard at once (#243).
- "Speak while the reply is written" starts the answer at its first words instead of its last; off by default (#606).
- Long answers no longer go silent for up to 2 seconds between sentences.
- A wake with nobody speaking after it no longer sends background music to Home Assistant, which answered questions nobody asked.
- Music Assistant resumes in about 2 seconds, down from 7.
- Settings → System holds update checks, device approval, session expiry and the release repository, which had no controls before.
- The dashboard's colours meet WCAG 2.2 AA in both themes (#652).
- Before building emOS the wizard checks that the Echo's unlock, recovery, systems and kernels agree on one FireOS generation (#619).
- Support bundles include each Echo's userspace and kernel (#626) and keep the line that records an announcement (#565).
- Link loss is recorded per Echo from the kernel's TCP counters.

### Fixed

- The controller stalled every Echo's audio for up to 400ms on each wake it scored and on database writes (#658).
- Two dashboard routes answered without signing in; they now require a session (#657).
- Volume up on a muted Echo jumped to the button's floor; it now unmutes a step above where it was (#678).
- Two Echoes could share a name, and names could hold control characters or no letter or number (#649, #650).
- A device credentialed by the wizard showed as waiting for approval before it had ever connected (#453).
- The Bluetooth proxy's seen and forwarded counts started from different moments (#410).
- An Echo missing its wake word model moved to the controller's wake word; it now keeps its mode and answers the button.
- Wizard steps could hide their own buttons (#676).
- Playback helpers were left running after a turn (#659).

### Known issues

- Music can drop out when a voice turn ducks it (#671).
- "Hey jarvis" wakes falsely over music.
- A follow-up question can start with a pop in the recording (#682).

### Thanks

- @MikeFez for "Speak while the reply is written" (#606).
- @costajohnt for keeping announcements in support bundles (#565).
- @remy for asking for mute (#641), and @tvories for the wake sound (#120).
- @evy0311 for the boot-loop report behind the wizard's new checks (#619).
- @NicFragale, whose static endpoints (#166) the fleet address list builds on.

**This release migrates the database (schema v25–v27).** A backup is written beside it first. An older controller will not start on the migrated database, so going back means restoring that backup.

Soaked for 24 hours on four Echoes with no errors logged. [UAT report](https://github.com/wilbowes/EchoMuse/blob/main/docs/uat-results/2.25.0-ea.1.md).

## 2.25.0-ea.1 (Early Access)

**Pairing replaces the Secure link button.** Hold an Echo's action button for
5 seconds and approve it on the dashboard; it gets its link credentials. Once an
Echo has used them, a connection without them is refused. A refused Echo shows
orange with alternating lights: hold the button and approve it again. The hold
needs firmware v2.17.0-ea.1; older firmware is approved from the dashboard.

**Music keeps playing with the Bluetooth proxy on.** The proxy's scan stalled
the Echo's WiFi and music dropped out. It now scans in short bursts while music
plays, and Bermuda still sees your devices. Needs firmware v2.17.0-ea.1.

**Home Assistant's mute button works.** Mute silences the Echo and unmute brings
the volume back. Volume up on the Echo while muted unmutes a step above where it
was.

**Music Assistant resumes in about 2 seconds**, down from 7.

**On FireOS 6 kernels the mute light stays in step with the mute**, including
after a reboot.

**Early Access firmware.** An Early Access controller offers Early Access
firmware (vX.Y.Z-ea.N). A GA controller never offers it.

Also: the controller no longer waits on database writes; a setting changed
while a save is still going is no longer lost; the provisioning wizard's
buttons stay on screen.

Known issues: music can drop out when a voice turn ducks it (the fix is in the
next Early Access); "hey jarvis" wakes falsely over music; re-running the
wizard to upgrade emOS also reinstalls GA firmware.

**This release migrates the database (schema v27).** A backup is written beside
it first. An older controller will not start on the migrated database, so going
back means restoring that backup.

Tested on three Echoes before release: [UAT report](https://github.com/wilbowes/EchoMuse/blob/main/docs/uat-results/2.25.0-ea.1.md).

## 2.24.1

**Re-provision a device without losing it.** The wizard recognised a device the
controller already knew and offered one way forward: delete it. That reassigned
its ESPHome port, so every satellite had to be re-added in Home Assistant, and
the device's config and history went with it. There is now a second choice —
keep the record — and the device comes back with its port, config and entities
intact. It matters because re-running the wizard is currently the only way to
move an existing device onto a newer emOS.

**An emOS device is no longer patched as if it were FireOS.** The FireOS flow
patched whatever was in the boot slot, which on a device already running emOS
produces a bootloop. It now reads the slot first and refuses, before anything
is written, naming both ways on. The FireOS 5 check could not catch this: emOS
mounts FireOS's /system, so the device reports 5.1.1 exactly as a stock one
does.

The device's own storage is still wiped by a re-provision, and its console
password record still cleared. It is the controller's record that survives.

## 2.24.1-ea.1 (Early Access)

**Re-provision a device without losing it.** The wizard recognised a device the
controller already knew and offered one way forward: delete it. That reassigned
its ESPHome port, so every satellite had to be re-added in Home Assistant, and
its config and history went with it. There is now a second choice — keep the
record — and the device comes back with its port, config and entities intact.

Worth having because re-running the wizard is currently the only way to move an
existing device onto a newer emOS. The device's own storage is still wiped, and
its console password record is still cleared; it is the controller's record
that survives.

## 2.24.0

The Early Access line since 2.23.1, now general. The headline changes:

**Any WiFi network name works** (#586). Names carrying quotes, backslashes,
leading or trailing spaces, or characters outside plain ASCII were refused,
trimmed or written back mangled, on every path that took one. An apostrophe
broke the emOS WiFi step outright. Every name the standard allows now works,
tested against the IEEE 802.11i vectors and confirmed on hardware.

**emOS runs on FireOS 6**, with its own WiFi bring-up, supplicant and DHCP,
and the wizard provisions it end to end. emOS is the default; FireOS stays a
labelled choice.

**The provisioning wizard** reports the kernel architecture and version per
device, shows the OS each device booted, and adds a Connect Console step.

Note for anyone re-provisioning an existing device: it comes back with a new
ESPHome port, so its satellite has to be re-added in Home Assistant. Ports are
never reused, deliberately — a stale config entry cannot then point at a
different device.

## 2.24.0-ea.10 (Early Access)

**Any WiFi network name works** (#586). The wizard refused names or passwords
containing `"` or `\`, dropped spaces at the start or end of a name, and wrote
names like "Café" back wrongly. On emOS an apostrophe in the name or password,
as in "Bob's WiFi", broke the WiFi step outright. Every name the WiFi standard
allows now works, and every valid WPA2 password. Changing a device's network
from the dashboard gets the same fix with the next firmware.

**The wake word sensitivity slider can no longer be set to a value that never
fires** (#543, thanks @scragnog). Its strictest notch set a threshold nothing
can reach, which looked like a device that had stopped responding. The slider
now runs 0.1–0.975 in finer steps, and a device already stored at the old
value is corrected on upgrade (#585).

**The barge-in slider runs the same way as Sensitivity** (#585): precise on the
left, eager on the right.

The database moves to schema v24 on first start, and a backup is taken first.

## 2.24.0-ea.9 (Early Access)

**FireOS 5 emOS devices are labelled 64-bit** (#581). They showed "emOS
(32-bit)": the server is a 32-bit program, and a 64-bit kernel identifies
itself to it as armv8l, which the dashboard read the wrong way round.

## 2.24.0-ea.8 (Early Access)

Release candidate 2 for the next GA. Everything below ran on real devices
before it was cut.

**The wizard can wipe the device first, on emOS** (#577). A new "Wipe data and
cache first" switch, off by default, erases /data and /cache in TWRP before
anything is installed, then checks that it happened. It is not offered for
FireOS: a wipe there also removes f1r30s, which the wizard does not reinstall.

**emOS devices get stock FireOS's WiFi settings file** (#577). FireOS writes it
at every boot and emOS never does, so a wiped emOS device ran on the WiFi
driver's built-in defaults. The wizard now writes it from the device's own
/system if it is missing. Nothing unique to the device lives there on the Echo
Dot 2: its MAC addresses and calibration are elsewhere and survive a wipe.

**Each device shows which OS it runs** (#576, #579). "emOS" or "FireOS 5" on
the tile and device page, and for emOS whether its kernel is 32-bit (FireOS 6)
or 64-bit (FireOS 5). The kernel needs the next firmware release to report it.
Long device names and firmware versions now fit their rows, and new names are
limited to 32 characters; existing names are unchanged.

**Smaller fixes.** Device log rows line up before 10am (#578). If the serial
port picker times out while emOS boots, the button now reads Connect Console
rather than suggesting another reboot (#580).

## 2.24.0-ea.7 (Early Access)

This is the release candidate for the next GA. Before it was cut, every
provisioning path ran end to end on real devices: FireOS 5, emOS on FireOS 5,
and emOS on FireOS 6.

**emOS now always goes in slot A on amonet v2** (#544). v2's bootloader only
ever starts slot A; setting the other slot active changes nothing. The wizard
wrote emOS to whichever slot did not hold stock FireOS, so on a device with
stock in A it went to B and never ran, and the device quietly booted FireOS.
When A holds the only stock image, it is now copied to B and verified first,
and A is not touched unless that copy verified. Reported by @jthoward64.

**The FireOS flow saves your boot image before patching it** (#468). The emOS
flow always did; the FireOS flow patched with no way back. The original now
downloads before anything is written, and a failed recovery step offers
Restore. After a restore the wizard stops and asks you to start again.

**The boot image patch keeps FireOS's own arguments** (#463, thanks
@be-student). It used to replace the whole cmdline; it now adds the SELinux
setting to what is there. On stock FireOS 5.5.5.4 the result is identical.

**Devices on TWRP 3.7 (amonet v2) are identified again** (#564). The wizard
read no FireOS build on them and silently skipped its release and board checks.

**Smaller wizard fixes.** A custom server file must be an EchoMuse server:
a boot image picked by mistake used to install and report success. A device
that never finished registering no longer blocks a re-run. An early WiFi scan
on emOS waits for the radio instead of failing.

**An emOS device's kernel crash reaches the support bundle** (#559). When a
device reconnects after a crash, the controller collects the end of its kernel
log.

**The startup script sent to devices changes** (#557, #558). It sets audio
controls by name rather than by number: on the FireOS 6 kernel the numbers
point two controls early, which left audio silent. On emOS, with the next
firmware, it also applies stock FireOS's thermal and CPU policy. Devices pick
the script up when they
connect, and it takes effect on their next reboot. The same fix inside the
server itself ships with the next firmware release.

## 2.24.0-ea.6 (Early Access)

**The emOS image now carries the `/system` it was built beside** (#545). The
wizard resolved the right partition and logged which one it had chosen, and
the build endpoint then dropped the value: its multipart parser had no branch
for that field, so it was discarded without an error. Every emOS image was
built with no `emos.system=` stamp, and emOS fell back to the partition it
hardcoded before the stamp existed — the right one about half the time. On a
device whose stock FireOS sits in slot B it mounts the wrong userspace, and
boots anyway. Reported by @jthoward64.

An image provisioned since emOS 0.6 carries no stamp. Rebuild and reflash from
the wizard to get one.

**The connect step reads what the device can actually tell it** (#517). On a
device unlocked with amonet v2 the wizard could not read the FireOS build, the
Android release or the device identity at all — it looked for the by-name map
in one location and v2 lays it out in another. Step 1 reported "Could not read
/system/build.prop" and offered no diagnostics download. All three now work,
and an unreadable release skips the version check rather than guessing at it.

**A wake sensitivity that can never fire is no longer stored.** openwakeword's
score approaches 1.0 without reaching it and the comparison is
greater-than-or-equal, so a threshold of exactly 1.0 is a bar nothing clears:
the device scores perfectly and never wakes, which reads as one that has
stopped responding. Values above 0.975 are held at 0.975 on save.

## 2.24.0-ea.5 (Early Access)

**Provisioning a FireOS 6 device no longer overwrites the stock boot image**
(#525). The wizard wrote emOS over the slot the device had booted from, which
on a stock device is the slot holding the only copy of Amazon's boot image.
That image is the reference any future emOS build is made from, and the only
way back to FireOS. EchoMuse ships neither a kernel nor a userspace, so once
both slots held emOS there was nothing left on the device to rebuild from.

The wizard now reads both slots, keeps the stock one, writes emOS to the other
and points the bootloader at it.

**If your device was provisioned before this release, both slots already hold
emOS and the wizard will refuse to provision it again.** It names the boot
image you escrowed during provisioning as the way out. Keep that file — on this
hardware it cannot be recovered from anywhere else. Restoring it to one slot
puts the device back in a state the wizard can work with.

**emOS ships its own busybox** (#524), so a device no longer depends on tools a
third-party root happened to leave behind. A plain stock FireOS 6 install has
none, which is why some devices booted emOS, joined the WiFi and then never got
an IP address. DHCP, the system log and the console all use our own copy now.

Requires emOS 0.6 or later. The wizard fetches it automatically.

**Fixes the controller's memory growing by roughly a gigabyte a day on a busy
fleet** (#512, @scragnog). Every time a device reconnected, the controller
built a fresh copy of the wake word model and never released the old one — 50
copies and about 2.5 GB over three days. Models are now kept per device and
reused across reconnects.

## 2.24.0-ea.4 (Early Access)

**Fixes the flash step reporting that a write did not take, on a device where
nothing had been written at all** (#520).

The wizard asked the device to copy the image with an option its recovery does
not support, so the copy never happened. What you saw was an impossible write
speed, then a partition that still held the old image, then an automatic retry
doing exactly the same thing. Your device was never modified.

The wizard now asks whether that option is available and leaves it out where it
is not. Every write is still followed by a flush and checked by reading the
partition back, which is what actually proves an image landed.

**It also now tells the two cases apart.** A copy that never ran and a copy
that failed looked identical, and only one of them means anything is wrong with
your device. If the tool refuses to run, the wizard says so in its own words
and tells you the partition is untouched, instead of reporting a mismatch.

## 2.24.0-ea.3 (Early Access)

**Fixes the wizard stopping at the Install EchoMuse step with "start_server.sh
reads unreadable"** (#516). The file was installed correctly. Only the check
that confirms it could not run.

The wizard was asking the device to hash files with busybox, and a recovery
does not always have it — a stock FireOS 6 install carries a different set of
tools. It now asks the device which tools it has and uses those, so both kinds
of recovery work.

This also affected the flash step, which verifies the image on the device
before writing it and reads the partition back afterwards. Both used the same
missing tool, so a device that got past the install step would have stopped
there instead. Neither could ever have written something unverified — they
refuse rather than continue — but the run could not finish.

If the recovery turns out to have no usable tool at all, the wizard now says
which one is missing and stops before writing anything, rather than reporting
the file as corrupt.

## 2.24.0-ea.2 (Early Access)

**Fixes the wizard stopping at the Escrow Boot Image step on a device unlocked
with amonet-biscuit v2.0.0** (#513). It refused with a message about
`/dev/block/other-boot` not being a block device, and nothing was read or
written.

That unlock arranges the partitions differently from the older one, and the
wizard assumed the older layout everywhere. It now recognises both, and reads
which of the two boot slots your device actually started from rather than
assuming — v2 devices switch slots when you install a FireOS update, so
guessing would write to the slot the device is not using and look like the
flash had done nothing.

If it cannot tell which slot booted, it refuses rather than picking one.

This has been through the test suite against the partition layout read off a
real v2 device, and has not yet run on hardware.

## 2.24.0-ea.1 (Early Access)

**The setup wizard can now install emOS on a device unlocked with
amonet-biscuit v2.0.0.** That unlock only boots FireOS 6, and until now those
devices had no path through the wizard at all.

This needs emOS 0.5 or newer. On an older emOS release the build refuses with a
message naming the problem, rather than producing an image that will not boot.

The FireOS 6 path has been through CI and host tests. It has not yet run on
hardware, which is what Early Access is for.

**The wizard picks the init to match your device's kernel.** It reads the
architecture out of the boot image you escrowed, so a 32-bit device gets the
32-bit init. An init of the wrong architecture boots to nothing at all, with no
output, so this is detected rather than left as a setting you could get wrong.
If the architecture cannot be read, the build refuses instead of guessing.

**amonet v2.0.0 devices are accepted by the emOS flow.** 2.23.1 refused them at
the first step, because the FireOS path genuinely cannot work on FireOS 6. That
refusal stays for the FireOS flow. Only the emOS flow accepts them.

**Changing WiFi and scanning for networks now work on emOS.** Those went
through an Android command that emOS does not have, so the controller writes the
network and restarts the supplicant instead.

Also in this release: the dashboard tells you when a tab has gone stale against
a newer controller, and the init is now fetched by the controller rather than
uploaded by your browser, which takes about 3.5MB out of a request that has hit
Home Assistant's ingress size limit before.

No database migration. No firmware update.

## 2.23.1-ea.1 (Early Access)

**Brings Early Access level with 2.23.1.** That's the fix for the add-on not
starting on Proxmox VMs using the `kvm64` CPU type (see 2.23.1 below), plus one
change that was in 2.23.0 but never had an Early Access build: the USB console
idle timeout is now a number box rather than a slider, so any whole number of
minutes can be entered.

No database migration, no firmware update.

## 2.23.1

**Fixed: the add-on would not start on Proxmox VMs using the `kvm64` CPU
type** (#496). It stopped at startup with `NumPy was built with baseline
optimizations: (X86_V2) but your machine doesn't support: (X86_V2)`.

NumPy 2.4 needs a newer CPU than `kvm64` provides, which is why Home
Assistant's other add-ons ran fine and this one did not. EchoMuse now uses
NumPy 2.3.5, which runs the whole controller on `kvm64` at the same speed and
with the same wake word scores. A new build check runs every image on an
emulated `kvm64` CPU, so a later update cannot bring this back unnoticed.

If you switched your VM's CPU type to work around this, you can leave it as it
is. No database migration, no firmware update, and nothing to do on your
devices.

## 2.23.0

The Early Access work from ea.1 to ea.15, in one release. The headline is that
**an Echo can now run without any of Amazon's software on it**, but most of
this is voice turns behaving the way you expected them to already.

### Your Echo can run without Amazon's software

**emOS replaces Android on the device entirely**, keeping Amazon's kernel and
nothing above it. The setup wizard installs it, and it is now the option the
wizard offers first — FireOS is still there, one click away, labelled, and is
what every device in the field is running today.

Two reasons it is the default rather than the adventurous choice. Amazon's
audio layer cannot be evicted while Android is running, which is why the 3.5mm
jack behaves properly on emOS and imperfectly on FireOS. And FireOS is not the
safe option so much as the known-bad one we understand.

**Before you choose it**, two things are worth knowing. The wizard escrows your
original boot image before it writes anything, and restoring that takes about
ten seconds and leaves everything on the device alone — this has been used in
anger and it works. And a device already running emOS cannot be re-run through
the wizard; getting back means going through TWRP, which is a cable and a
button press rather than a dead end.

### Voice turns

**Fixed: some commands took fifteen seconds to answer.** Speaking immediately
after the wake word, or saying something short like "stop", could leave the
Echo silent for about fifteen seconds while the same words after a pause came
back in three. The cause is in Home Assistant's end-of-speech detection rather
than here — it is reported upstream as home-assistant/core#181747 — and the
controller now stops waiting on it instead of sitting out the full fifteen
seconds. Reported by **@maxwellh**.

**Fixed: long spoken answers were cut off part-way through.** The controller
sent audio faster than the Echo could play it, which eventually broke the
connection mid-sentence. Short answers never showed it, which is why this
looked intermittent for so long.

**Fixed: interrupting your Echo mid-response.** Barge-in never actually worked
— the interrupting turn died in milliseconds every time. It also used to fire
on its own voice during long answers, cutting them off and then ignoring you.

**Fixed: the Echo threw away the question you had just asked**, in three
separate ways, and stopped answering after a timer was dismissed mid-chime.

**Timers ring on the Echo itself**, with the chime coming from the device, and
stopping one no longer leaves it deaf.

**Home Assistant can ask your Echo a question** and wait for the answer —
`assist_satellite.ask_question` and `start_conversation` both work, including
the attention chime.

**Fixed: noise suppression could cut speech to complete silence** rather than
merely cleaning it up.

### The light ring tells you more

An Echo with no Home Assistant behind it now says so **every time** you speak
to it, rather than lighting up and going dark as though it were thinking. The
ring also stops listening visibly whichever way the turn started, and says when
there is nothing available to answer you.

### Sound

**The headphone jack works properly.** Plugging in during playback, unplugging,
and booting with something already plugged in all behave.

**The Bluetooth proxy no longer crowds out the device running it.** Advertisements
were sharing a connection with the keepalive traffic, so the Echo doing proxy
duty had a measurably worse link than the others.

### Setup

**The wizard is considerably easier to follow** — a progress bar, numbered
steps, a visible indicator while it waits on the Echo, and a failure panel that
puts the useful action in front of you. Thanks to **@Mr-Neutr0n** for this and
for the WiFi fix below.

**Fixed: WiFi stopped reconnecting after a reboot on a network with no internet
access.** Android decides such a network is bad and eventually refuses to
auto-join it.

**If your browser cannot do USB, the wizard says so on the first step**, naming
your exact address, rather than at the first click with an Echo already
unboxed.

**Fixed: setting up a device that already had a console password could not
finish.** The password survives a reinstall, so a device set up again — or
moved from somebody else's EchoMuse — arrived still holding it. Provisioning
now clears it and the controller puts it back when the device connects. If you
are taking on an Echo from someone else, their password should not follow the
hardware to you.

### Smaller things

- **Your Echoes know what time it is.** An Echo has no clock that survives a
  power cut, and under emOS nothing was correcting it.
- **Custom wake word models carry their own name and language**, instead of
  being renamed by the file they arrived in.
- **Deleting an Echo actually removes it.** It used to keep serving turns.
- **An Echo running emOS can have a password on its USB console**, with an idle
  timeout.
- **Updates no longer stall** pushing Android-only payloads at a device with no
  Android on it.
- Two announcements or timers playing at once no longer collide.
- Config → Microphones → Advanced gains an echo-reference control, for testing
  echo cancellation on hardware that supports it.

### Before you update

Nothing to do — the database migrates itself, and there is no manual step.

**Some of this needs device firmware v2.15.0**, released alongside this. The
jack fixes, the clock and the echo reference are device changes, so update the
controller first and then your Echoes from the Updates tab — until you do,
those settings are stored and ignored. Everything else here is controller-side
and works as soon as you update.

**emOS devices want emOS 0.4**, also released alongside this, which is what
the wizard installs from now on. A device already on 0.3 keeps working; it
just has no `/init recovery` and no console idle timeout.

## 2.23.0-ea.15 (Early Access)

**Fixed: some commands took fifteen seconds to answer.** If you spoke
immediately after the wake word, or said something short like "stop", the Echo
would sit there for about fifteen seconds before replying — while the same
words, said after a half-second pause, came back in three. Reported by
**@maxwellh**, with a support bundle that made it findable.

The wait was not ours. Home Assistant decides when you have stopped speaking,
and before it can do that it has to decide you STARTED — which needs about a
third of a second of speech it is confident about. A short command, or one that
begins before its microphone analysis has warmed up, never clears that bar, so
Home Assistant stops waiting only when its own fifteen-second limit runs out,
and reports that as though you had simply finished talking. Nothing in the
message it sends says otherwise, which is why this looked for months like the
Echo being slow.

The controller now notices when that has happened and ends the turn itself,
about a second after you stop speaking. While Home Assistant's own detection is
working — the ordinary case — nothing changes: its judgement is better than
ours and it still decides. This was firing on roughly one wake in thirty here,
and about half of those came back with no answer at all.

Each turn now also records whether Home Assistant's detection ever engaged, so
this is countable rather than something you notice and doubt. If a command
still takes fifteen seconds, that is worth reporting with a support bundle.

**Fixed: provisioning a device that already had a console password set could
not finish.** The password lives in a part of the device that a reinstall
deliberately leaves alone, so a device moved between EchoMuse setups — or
simply set up again — arrived still holding it, and the setup wizard had no way
past the prompt. It reported that the device's console "did not answer", which
pointed at the boot, the flash and the image rather than at a login, and the
device itself was fine throughout.

Provisioning now clears the console password along with the old install, and
the controller puts it back when the device next connects. If you are moving an
Echo from somebody else's EchoMuse, this is also the right behaviour on its own
account: their password should not follow the hardware to you.

## 2.23.0-ea.14 (Early Access)

**You can now choose which operating system the wizard installs.** The first
step offers emOS or FireOS side by side, each with the one line that actually
separates them, and emOS stays the default. FireOS keeps Android underneath and
is what every device in the field runs; emOS removes Amazon's software
entirely, which is also why the 3.5mm jack behaves properly on it. Setting
`?flow=fireos` on the dashboard URL still works and still wins.

**The wizard now says what to watch on an emOS device's first boot, before it
reboots rather than after something goes wrong.** The light ring already told
you which of five states you were in; that table was only in a file written for
people building emOS. Four of the five need nothing from you — including solid
amber, which means the Echo is restoring its own last known-good image and
should be left alone. The fifth, a single segment orbiting a full blue ring,
means emOS never started, and it is the only one that needs you.

If that happens, **do not keep power cycling it** — that is what turns an Echo
you can fix with a cable into one that needs the case opened. Unplug the power,
hold the mute button, apply power still holding it, and wait for the
alternating cyan ring; you are in TWRP, and restoring the boot image the wizard
escrowed for you takes about ten seconds and leaves everything on the device
alone. This is written out properly in the rooting guide now too.

**If your browser cannot do USB, the wizard says so on the first step** rather
than at the first click with an Echo already unboxed and plugged in. It names
your exact address, which matters because the browser flag matches it exactly —
an entry added for a different address silently does nothing.

**The wizard is easier to follow.** A progress bar and numbered steps, a
visible indicator while it is waiting on the Echo rather than a silent pause, a
preview of what is coming next, and a failure panel that puts the action you
want in front of you instead of a row of equal buttons. Thanks to
**@Mr-Neutr0n** for this and for the WiFi fix below.

**Fixed: WiFi stops reconnecting after a reboot on a network with no internet
access.** Android counts the network as bad and eventually refuses to auto-join
it. The wizard now turns that check off during setup and clears the counter
that had already built up, so a device provisioned onto a network it used under
Alexa recovers too.

**Custom wake word models now carry their own name and language.** A model
trained in the wake word trainer is stamped with the phrase it was actually
trained on, so Home Assistant shows that rather than a name guessed from the
filename — which could only ever be one phrase, even for a model trained on
several, and was always English. Models without that stamp, including every
stock one, keep the existing behaviour. Thanks to **@be-student**.

One thing to expect the first time you update: stamping changes each model's
checksum, so every custom model is pushed to its devices once more. They are
about 1.2MB and the push is verified, so it costs a few seconds and nothing
else.

**Fixed: repacking an emOS image added a second copy of its own boot
parameters** each time, so an Echo updated in place three times would refuse to
build a fourth image. **The emOS console now carries a banner** with the
device's name, address, controller and uptime, and its network log stays in
memory rather than writing to the Echo's flash every five seconds.

## 2.23.0-ea.13 (Early Access)

**The setup wizard now tells you when it has finished.** Setup flow only.

A completed run left the last step waiting for ever, because it watched for the
Echo to be *connected* — and a device waiting for your approval is deliberately
disconnected until you approve it. So it waited for the very thing it was there
to ask you to do.

It now waits for the Echo to reach the controller, which happens whether or not
it has been approved, and finishes with what to do next: nothing if the device
was approved automatically, or a single instruction to approve it if not.

The console transcript is also readable again — the Echo's own echo of each
command was being written into the log alongside its answer — and while waiting
it reports the Echo's network address rather than repeating that it is
associated, which it had already said.

## 2.23.0-ea.12 (Early Access)

**The end of the emOS setup flow, from the first run that got there.** Setup
flow only.

### The last step could not tell whether it had worked

It watched for a new device to appear in your device list — but setting up a
device adds it to that list partway through, before it has ever connected. So
the wizard sat waiting while the Echo was on the network and working. It now
asks the question it meant to: is *this* device connected?

### A mistyped network is no longer permanent

The network was saved before anything checked it worked, so a wrong name or
password was written to the Echo and retried for ever — fixable only over a
serial cable. It now waits for the connection to come up first, and removes the
network again if it does not, telling you what to check. It also says outright
that this Echo cannot join a WPA3-only network, whatever the password is.

### Pick your network instead of typing it

The WiFi step now scans and shows what the Echo's own radio can actually see,
with signal, band and security. Typing a name from memory made a typo look
exactly like a network the device cannot reach — and this hardware genuinely
cannot see 5GHz or join WPA3, which are now visible before you choose rather
than after it fails.

### Smaller things

The wizard says when it has finished, and whether the device still needs
approving. Starting with the Echo already in recovery no longer asks you to
click a button confirming what it just told you. And the network you set is
flushed to disk immediately, so unplugging the Echo cannot undo it.

## 2.23.0-ea.11 (Early Access)

**Second fix to the emOS build refusing a stock, freshly-rooted Echo.** Setup
flow only.

Part of your Echo's boot image is a small header the bootloader checks, and it
ends with padding. Amazon's own images use one filler byte and images that have
been repacked by rooting tools use another — both are perfectly normal, and the
builder assumed whichever one it was written against. So it accepted a device
that had been through the older setup flow and refused one restored to stock.

It no longer assumes. Your image's own header is carried straight through,
whatever it contains, which is correct by construction — the build replaces
only the part of the image it needs to and leaves the rest exactly as it found
it.

## 2.23.0-ea.10 (Early Access)

**The emOS build no longer refuses a stock, freshly-rooted Echo.** Setup flow
only.

Before building, the controller takes your Echo's boot image apart and puts it
back together, and refuses if the result is not identical — a check worth
keeping, since it stops a misread image reaching a partition.

One part of that image is a checksum of its own contents, and the tool that
roots the device rewrites the contents without updating it. Reproducing a
checksum that was already wrong is impossible, so a correctly-rooted device was
refused. That checksum is no longer required to match: it describes the parts
being replaced, and the image the wizard builds carries a correct one of its
own. Everything else must still reproduce exactly.

The check was also quietly confirming your escrowed image had not been
corrupted on its way to the controller. That is now done directly, by comparing
the image against the fingerprint the wizard took when it read it off the
device — covering the whole file rather than part of it.

## 2.23.0-ea.9 (Early Access)

**When the emOS build refuses an image, it now says which part it could not
read.** Setup flow only.

Before flashing anything, the controller takes your Echo's boot image apart and
puts it back together, and refuses to build if the result is not identical.
That check is worth keeping — it has caught three real problems — but all it
said was "could not reproduce this boot image byte for byte", which leaves
nothing to act on.

It now names the field that differs and shows both values, so a refusal points
somewhere instead of stopping the conversation.

Also picks up the emOS 0.2 init, which names the USB console after the device
instead of leaving your computer to guess. That needs the boot image rebuilding
to take effect.

## 2.23.0-ea.8 (Early Access)

**Everything found on the first provisioning run to reach the end of the emOS
flow.** Setup flow only; nothing changes on running devices.

### The first-boot console could not be read

Watching the first emOS boot reported that the device was not running emOS. It
was — the console was reading its own echo back as the device's answer, so
every command "replied" with the text of the request. Commands now carry a
completion marker the device assembles itself, which the echo cannot
accidentally produce, so the console is readable whether echo is on or not.

A failed attempt also left the serial port open, so every retry failed with
"the port is already open" — an error that no amount of retrying can clear, and
which also blocked terminal programs outside the browser. The port is now
released on failure.

### WiFi could never have worked

Every `wpa_cli` command in the WiFi step was missing the path to emOS's control
socket, so all of them would have failed. And emOS had no supplicant
configuration to start from, so there was no socket to talk to in the first
place — a device that went straight to emOS sat for ever with the ring
throbbing, associating and never finishing.

The wizard now writes a minimal supplicant config while installing, before the
flash, so the first emOS boot can be configured. **An existing configuration is
never touched** — a device that has been on WiFi under FireOS keeps its
networks.

### A red flash on a device that was not muted

The red ring means the microphone is muted. It was being repainted on every
reconnect regardless, and a device waiting for approval reconnects repeatedly —
so a working device showed a red flash through its pending animation, over and
over.

### emOS devices now say what they are

The USB console showed up under whatever name the computer had cached for that
port, which on a Mac was a leftover from the device's Amazon firmware. It now
identifies itself as EchoMuse, with the device's serial. The console prompt says
`em-<serial>` rather than `root@android`.

**These two need an emOS image built from this release to take effect.**

## 2.23.0-ea.7 (Early Access)

**The emOS flash step could never succeed, and the fault was in the check
rather than the write.** Setup flow only; nothing changes on running devices.

### "Flash and Verify" failed on a write that was correct

After writing the image, the wizard read the partition back and compared it
against what it had sent. The read covered whole megabytes while the image is
not a whole number of megabytes, so roughly 400KB of the *previous* boot image
was being compared against empty space that had never been written. The write
was complete every time; the comparison was not.

It went unnoticed because the only version of this that had ever run on a real
device was the restore, whose image is the entire boot partition and therefore
an exact number of megabytes — so the mistake cancelled out and the check
happened to be right.

The wizard now reads back exactly as many bytes as it wrote.

### Reconnecting when already in TWRP

Starting the wizard with the device already in recovery kept the connection, as
of ea.6 — but the next step then asked the browser for the same USB device a
second time and failed until the third attempt. It now reuses the connection it
already has.

## 2.23.0-ea.6 (Early Access)

**Follow-up to ea.5, from the first emOS provisioning run that got past the
install steps.** Two things that only showed up on hardware.

### "Build emOS" failed with HTTP 413

The wizard sends your escrowed boot partition to the controller to be repacked,
and Home Assistant's ingress proxy refused the request before it ever reached
the add-on. The escrow is a read of the whole 16MB partition, most of which is
empty padding — the boot image itself is under 8MB on this hardware — so the
wizard now sends the image rather than the partition. If the header cannot be
read for any reason it falls back to sending everything, because a size
optimisation should never be why a build cannot happen.

### Connecting while already in TWRP

Starting the wizard with the device already in recovery used to report "FireOS 5
confirmed", warn about an untested firmware it had read off the recovery
ramdisk, and reboot recovery into recovery. Nothing it checked could tell the
two apart — TWRP reports Android 5.1.1 and answers every property with its own
values.

It now recognises recovery, reads the real FireOS build and device identity from
`/system` instead of the ramdisk, and keeps the connection rather than
rebooting — so you continue straight to "Connect to TWRP". Connecting in
recovery is a normal thing to do on a retry, so it is handled rather than
refused.

## 2.23.0-ea.5 (Early Access)

**Fixes a provisioning wizard that could not install emOS at all, and adds a
one-click undo if the flash goes wrong.** Nothing changes on devices already
running; this is entirely the setup flow.

### The emOS install steps now work

Provisioning stopped at "Install EchoMuse" with every command reporting
`su: not found`, having said the recovery environment was ready a step
earlier. TWRP is already root, so the wizard installs a small `su` stand-in to
let the shared install steps run unchanged — and it was written pointing at a
shell path that does not exist in recovery, so it could never run. Worse, a
retry then *skipped* the check that had just caught it, which is why step 3
turned green and step 4 failed anyway.

The stand-in is now built against the shell the device actually has, it is
tested by running it rather than by looking for the file, and each step that
needs it sets it up itself — reconnecting between steps used to quietly remove
it.

### If a flash fails, the wizard puts your image back

A failed boot-partition write used to end with a warning and a command to type
yourself. There is now a **Restore escrowed boot image** button on the flash
and first-boot steps: it writes back the image the wizard escrowed before it
changed anything, verifies it against the partition, and leaves everything on
`/data` untouched. If the page has been reloaded, it accepts the `.img` file
you downloaded at the escrow step.

The flash itself also retries once automatically before giving up, refuses an
image too large for the partition instead of writing a truncated one, and can
now tell a short write from a corrupt one and a bad partition from an
unreliable read.

### Steps that said they worked when they had not

Four places reported success having achieved nothing: the install step logged
"Cleared." after every command failed, wake word assets were checked where they
were uploaded rather than where they were installed, the startup script was
copied without verification while the binary beside it was checked byte for
byte, and WiFi's "Skip (already connected)" marked itself done without asking
the device anything. All four now check.

### Safer partition handling

The wizard's one partition write now goes to the partition it ran its safety
check against, rather than re-resolving a symlink that could answer
differently. And every step confirms the device is in the mode it needs —
unplugging an Echo powers it off, so a replug comes back in Android, and a
recovery step run there had nothing but one guard in front of it.

## 2.23.0-ea.4 (Early Access)

**Your Echo can now run without any of Amazon's software on it, and the
provisioning wizard installs it that way by default.** This release migrates
the database (schema 21) — a backup is taken automatically before it does.
Nothing to change on your devices.

### emOS: an Echo with no Android on it at all

emOS replaces the Echo Dot's entire Amazon userspace — no Android init, no
system_server, no mediaserver, no audio HAL — while keeping the device's own
kernel. A complete voice turn runs on it: wake word, Home Assistant, spoken
answer, along with WiFi, the microphone array, the Bluetooth proxy, the buttons
and the light ring.

**It is proven on one device over two days, and it is not a finished product.**
Nothing about your existing Echoes changes, and nothing here reaches a device
unless you deliberately install it.

### The provisioning wizard now installs emOS

Setting up a new Echo takes nine steps instead of thirteen, and all of them
happen in TWRP recovery — Magisk, the boot image patch and the root checks are
gone, because none of them are needed when Android is never started. The most
dangerous step in the old wizard went with them.

Before it changes anything, the wizard reads your Echo's existing boot
partition and hands you the file. That one file puts the device back exactly as
it was, in about ten seconds, and leaves everything installed on it untouched.

**It has not been tested on hardware end to end.** The last two steps, which
watch the first boot and set up WiFi over the USB console, have never talked to
a real device. Treat this as something to try on a spare Echo rather than on
one you rely on — and keep the boot image it gives you at step 2.

**Once an Echo is on emOS the wizard cannot be run against it again.** Setup
needs Android's debug bridge and emOS does not have one, so the first step will
not find the device.

Going back is the same four steps that prepare a Dot for EchoMuse in the first
place, done by hand: reach TWRP recovery with the button combo, wipe cache,
wipe data, sideload a FireOS 5 image, **then flash `f1r30s.zip`**. Do not skip
that last one — a stock flash restores dm-verity against a partition table the
unlock modified, and the device will not boot without it. The sequence erases
the Echo, so it is a real undo rather than a convenient one. Re-provisioning an
emOS Echo properly, over the network, is not built yet.

The old FireOS install is unchanged and still available at `?flow=fireos` on
the dashboard URL.

### A password for the emOS console

emOS puts a root shell on the USB port, which anyone with a cable could reach.
You can now set a password for it under Config → Advanced → USB console, and it
applies to every device at once. The password is hashed before it is stored or
sent, so the plain text is never written down anywhere.

This is a nod to security rather than a lock: anyone holding the device can
delete the password from recovery. What it protects is the password itself,
which people tend to reuse somewhere that matters. Forgetting it costs a
reflash, not a device. FireOS devices are unaffected.

### Smaller things

- An Echo running emOS started EchoMuse **122 seconds late on every boot**,
  waiting for an Amazon service that cannot exist there. It now starts in about
  35 seconds.
- Support bundles no longer include a console password record if one is quoted
  in a log line.

## 2.23.0-ea.3 (Early Access)

**Your Echoes will know what time it is, and updates stop stalling on things
they cannot do.** Nothing to do before updating: no database migration, nothing
to change on your devices. The clock needs firmware newer than v2.14.0 at both
ends.

### Echoes now know the time

An Echo has no clock that survives being unplugged, so it starts up believing
it is 2010 and only corrects itself if it can reach a time server. The
controller now simply tells it, over the connection it already has. Device log
timestamps line up with the controller's from the first moment, which is the
difference between a readable support bundle and a puzzle.

**Needs firmware newer than v2.14.0.**

### Updates no longer stall for two minutes at a time

A file transfer to a folder that does not exist on the device used to wait out
its full two-minute timeout instead of failing immediately — and it held that
device's connection for the whole time, so whatever came next failed too. One
firmware update could lose four minutes to this and report a confusing error
about something unrelated. Transfers now check first and fail straight away.

A related fault could make the controller close a connection belonging to a
transfer that was still using it, which is what turned a stalled transfer into
an error message pointing somewhere else entirely.

### Maintenance actions that do not apply are now greyed out

The Re-apply debloat button is disabled, with the reason shown, on an Echo that
is not running Android — there are no Amazon packages to hide there, and
pressing it achieved nothing while tying the device up.

### Smaller things

- The ambient light sensor is read less often. Its driver logs a line every
  time it reads in a dark room, which was filling the small area the Echo keeps
  crash reports in — so a crash overnight could no longer be explained. Nothing
  visible changes.

## 2.23.0-ea.2 (Early Access)

**Sound through the headphone jack works properly, and the controller stops
spending minutes sending maintenance files an Echo cannot use.** Nothing to do
before updating: no database migration, nothing to change on your devices. The
jack fixes need firmware newer than v2.14.0 and do nothing until you have it.

### The headphone and line-out jack

Plugging a speaker or headphones into the Echo produced almost no sound. The
jack has its own output stage, and inserting a cable drops it to the bottom of
its range — nothing on our side ever raised it again, so the audio was present
and inaudible. It is now set whenever a cable is detected.

Booting with a cable already plugged in was the same gap from the other
direction. The Echo only corrected its audio routing when a cable was inserted
or removed, and a device that started up with one connected never had such a
moment — so it played to the room with a cable attached. Unplugging and
replugging was the folk remedy for both, and is no longer needed.

**Needs firmware newer than v2.14.0.**

### The controller knows what each Echo is running

Echoes now report which base system they booted, and the controller sends
Android-specific maintenance files only to the ones actually running Android.
Elsewhere each attempt sat for two minutes before giving up, which made an
ordinary firmware update look as though it had stalled when the update itself
had already finished.

### Smaller things

- The Local Build file picker clears itself once a deploy starts, rather than
  leaving a filename sitting there as though something were still pending.

## 2.23.0-ea.1 (Early Access)

**The Bluetooth proxy stops crowding out the device it runs on, and the
controller stops trusting a device to be up to date.** Nothing to do before
updating: no database migration, nothing to change on your devices. Two of the
changes below need firmware newer than v2.14.0 and do nothing until you have
it — they are harmless without it.

### The Bluetooth proxy no longer competes with its own device's health

An Echo running the Bluetooth proxy sent every advertisement it heard over the
same connection the controller uses to check the device is alive. Bulk
telemetry and the liveness check took turns on one channel, so a busy room made
the device look unwell — measured at 3615 round-trip delays in a day against 2
on the Echo beside it, and the fault followed the proxy when it was moved.

Advertisements now ride the data connection instead. **This needs firmware past
v2.14.0 at both ends**, and the two halves agree before either uses the new
path, so an older device keeps working exactly as before rather than silently
dropping advertisements.

### Firmware updates no longer slow down whoever is talking

Updating several Echoes at once stalled the controller for as long as eleven
seconds, and that is the same loop that sends audio and ring animations — so an
Echo answering someone paid for an Echo being updated. Updates now run one at a
time across the whole controller, queued rather than refused.

### Only one Echo answers when you interrupt

Interrupting a response in a room with more than one Echo could start a turn on
each of them. The same arbitration that already decides which Echo answers a
wake word now decides which one takes an interruption.

### The ring shows whether the Echo can reach the controller

An Echo that has lost the controller now says so on its ring rather than
looking idle, and its buttons stand down instead of appearing to work. **Needs
firmware past v2.14.0.**

### Devices are checked against what they actually have

The controller assumed a device already held its wake word models, its startup
script and its debloat list, and only ever verified the first — and only when
the device was scoring wake words itself. One of our own Echoes ran for a
fortnight missing three of its four wake word models while every panel called
it healthy. All three are now checked when a device connects.

### Installing firmware an Echo already has

Pushing a build an Echo is already running cost it a reboot and a slot for no
change, and nothing stopped it. Updating one Echo now says so and refuses;
updating the whole fleet skips the ones already on that version, which it did
for published releases but never for a binary you uploaded yourself. You can
still force it — writing the same version again is how a damaged slot gets
repaired.

### Smaller things

Request logging is quiet by default, so the log is about your devices rather
than about the dashboard polling itself — thank you to @DennisGaida. Security
and dependency updates for websockets, cryptography and protobuf.

## 2.22.0

**Timers, and your Echoes can now be asked a question.** Everything from the ten
2.22.0 Early Access builds.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### Timers ring on the Echo

Ask an Echo to set a timer and it rings on that Echo, with the same alert sound
Home Assistant's own Voice PE hardware uses. Say "stop" — or press the button on
top — and it stops. Saying something that merely contains the word "stop", like
"stop the music", still does what you asked and still gets its answer.

Stopping a ringing timer used to leave the Echo deaf. Dismiss it while the alarm
was actually sounding, rather than in the pause between chimes, and the Echo
went quiet as it should and then stopped responding to its wake word entirely,
until the controller was restarted. The chime sounds for most of each cycle, so
this caught roughly three dismissals in four.

### Home Assistant can ask a question and wait for the answer

`assist_satellite.start_conversation` ("the garage door is open, want me to close
it?") and `assist_satellite.ask_question` now work. EchoMuse devices never
appeared as eligible targets for either, so those actions could not be pointed at
them at all.

The Echo plays the message, then its ring lights and it listens, exactly as after
a wake word. An attention chime plays first — Home Assistant sends one and we
were discarding it, and it matters more here, since an unprompted question
otherwise arrives with no warning.

A muted Echo will not open its microphone, and nothing here weakens that. The
question is still spoken; the answer is simply never heard.

Reported by @pollocluck (#396), with the root cause found by @vbtheory (#335).

### Long answers no longer cut off part-way through

Ask for something that takes a minute to say and the Echo would go quiet
mid-sentence, then sit there looking like it was still speaking. Short answers
were always fine, which made it look like a network problem that came and went.

It was not the network. The controller was sending the whole answer as fast as
the connection would carry it — around 35 seconds of speech pushed across in 21 —
and the Echo can only hold about five and a half seconds ahead of what it is
playing. While it worked through the backlog it stopped answering the
controller's "are you still there?" checks, and after ten seconds the controller
hung up. The answer is now sent four seconds ahead of what is playing and no
further. Nothing is lost by slowing down; everything beyond that was queueing on
the network rather than reaching the speaker.

### An Echo with nothing behind it now says so

Say the wake word while Home Assistant is not connected to that Echo and the ring
lit for a fraction of a second and went out. The Echo had heard you perfectly and
had nowhere to send it, but from across the room it looked like a device that had
failed to notice you.

It now holds the listening ring briefly and flashes orange twice — the colour it
already uses when it cannot find its controller, read one step further along. The
button does the same, being the control people reach for when the wake word seems
to have done nothing.

This happens more often than it sounds: an Echo comes back from a restart in well
under a minute and Home Assistant can take another minute to reconnect to it.
Measured on our own hardware, fifty-six seconds.

With several Echoes, one with no Home Assistant behind it could also win the
utterance, silence the one that was ready and then fail. It now steps aside as
soon as it hears the wake word, before deciding which Echo answers. The wake
still appears in the device's activity history, so an outage remains visible
afterwards.

### The ring says it has stopped listening

Start a turn with the button and the ring kept its listening animation from the
press until the answer began — often ten seconds — with nothing to say the Echo
had heard you stop. It made the Echo feel slow to react when it had finished
listening at the usual time. A turn can end two ways, and only one of them
switched the ring to its thinking spinner. Both do now.

### Deleting an Echo removes it

A deleted Echo carried on working. It vanished from the dashboard and kept
serving conversations, kept its Home Assistant port and kept listening, only
coming back as a new device when something else interrupted its connection. So
"delete it and add it again" worked eventually, or never, depending on the
weather. Adding it back had a second fault behind the first: the new entry
inherited the port the old one had been deleted to move off, so the Status panel
showed no voice port and the Bluetooth proxy panel disappeared with it.

### Music, announcements and network blips

- Music no longer comes back to full volume mid-answer when an announcement lands
  while the Echo is already speaking.
- Music asked for during a reply no longer plays over the reply, and a request
  made during a turn survives instead of being dropped.
- A four-second network interruption — a controller restart, an add-on update, a
  moment of bad wifi — no longer deregisters the Echo's entities, drops its
  Bluetooth proxy and stops what it was playing. It now waits to see whether the
  device comes back first.
- A struggling connection no longer makes the controller rebuild a microphone
  that was working.
- Interrupting the Echo mid-response no longer leaves an error and a traceback in
  the log, and can no longer leave the turn open.

### Dashboard and support

- The Status panel has a **Voice assistant** row, so an Echo Home Assistant has
  never connected to no longer looks exactly like one that works.
- An expired dashboard session returns you to the sign-in page instead of quietly
  asking for the device list forever. One tab left open overnight made 1262
  refused requests.
- Announcements no longer raise an error inside Home Assistant.
- Support bundles reach substantially further back, by summarising the network
  timing blips that made up half of one.
- The approval step for a newly connected device is now a labelled prompt rather
  than a tab that did not look like one.

### One setting for newer firmware

**Config → Microphones → Advanced** gains an **Echo reference** control, for
choosing where echo cancellation takes its copy of what the Echo is playing.
Leave it on **Auto** unless you are deliberately measuring the difference.

It needs firmware newer than v2.13.0, **which is not published yet** — v2.13.0 is
the current release. Older Echoes ignore the setting entirely and carry on as
they always have.

### Known issue: the Bluetooth proxy

An Echo running the Bluetooth proxy sees brief reconnects — a few a day on our
own hardware — because the advertisements it forwards share a connection with the
messages that check the Echo is still there. Home Assistant shows the satellite
drop out and come back within seconds. It is being worked on and tracked in #404;
nothing in this release makes it worse, and turning the proxy off removes it
entirely.

## 2.22.0-ea.10 (Early Access)

**A fix for interrupting your Echo mid-response.** Nothing to do before
updating: no database migration, no firmware requirement, nothing to change on
your devices.

### Talking over a response cleaned up badly

When you interrupt an Echo while it is speaking, the controller stops decoding
the rest of the response and tears down the audio pipeline. It was doing that
in the wrong order, and two things followed.

The visible one was noise in the log: an unhandled error with a full traceback,
printed on every interruption. Harmless in itself, but it sat next to whatever
someone was actually investigating and cost them time — and it goes into support
bundles.

The other was not visible and matters more. In the right conditions the teardown
could stop making progress rather than finish, holding the turn open. We have
not seen this happen on a real device, so this is a fault found by measurement
rather than one reported from the field; the fix removes the possibility either
way.

Nothing about interrupting changes from your side — it behaves as it did, minus
the error.

## 2.22.0-ea.9 (Early Access)

**Your Echoes can now be asked a question by Home Assistant, and will listen for
the answer.** Nothing to do before updating: no database migration, no firmware
requirement, nothing to change on your devices.

### Announce, then listen

Home Assistant has two actions that speak to a satellite and then wait for a
spoken reply — `assist_satellite.start_conversation` ("the garage door is open,
want me to close it?") and `assist_satellite.ask_question`, which matches what
you say against a list of answers you supply. EchoMuse devices never appeared as
eligible targets for either, so the actions could not be pointed at them at all.

They do now. Both work the same way from your side: the Echo plays the message,
then its ring lights and it listens, exactly as it does after a wake word. An
attention chime plays before the message — Home Assistant sends one, and we were
discarding it. It matters more here than for an ordinary announcement, since an
unprompted question otherwise arrives with no warning.

Two things worth knowing:

- **The Echo must have a microphone and be connected.** A device Home Assistant
  cannot reach is not offered as a target.
- **A muted Echo will not open its microphone**, and nothing in this change
  weakens that. The question is still spoken; the answer is simply never heard,
  and the action reports back that it got no answer.

Reported by @pollocluck (#396), with the root cause found by @vbtheory (#335) —
both halves of it, correctly, before either had been looked at here.

## 2.22.0-ea.8 (Early Access)

**Adds one setting, for testing echo cancellation.** Nothing else changes, and
there is nothing to do before updating.

### Echo reference (Config → Microphones → Advanced)

Echo cancellation needs a copy of what the Echo is playing, so it can subtract
it from what the microphones hear. There are two places that copy can come
from, and newer firmware can use either:

- **Auto** (default, and what you already have) — use the copy the audio chip
  provides, and fall back to the software one if the chip does not offer it
- **Hardware** / **Software tap** — pin one, to compare them

Leave it on **Auto** unless you are deliberately measuring the difference.
Pinning **Hardware** on an Echo whose chip does not provide that copy means no
echo cancellation at all.

**Needs firmware newer than v2.13.0.** Older Echoes ignore this setting
entirely and carry on as they always have — nothing breaks, the setting simply
has no effect.

## 2.22.0-ea.7 (Early Access)

**Long spoken answers no longer cut off part-way through.** That is the whole
release, and it has been happening for weeks.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### Why a long answer stopped mid-sentence

Ask for something that takes a minute to say and the Echo would go quiet
part-way through, then sit there looking like it was still speaking. Short
answers were always fine, which made it look like a network problem that came
and went.

It was not the network. The controller was sending the whole answer to the Echo
as fast as the connection would carry it — around 35 seconds of speech pushed
across in 21. The Echo can only hold about five and a half seconds of audio
ahead of what it is playing, so the rest piled up, and while the Echo was busy
working through the backlog it stopped answering the controller's "are you
still there?" checks. After ten seconds without an answer the controller
assumed it had lost the Echo and hung up — mid-sentence.

The controller now sends the answer four seconds ahead of what is playing and
no further. Nothing is lost by slowing down: the Echo could never hold more
than five and a half seconds anyway, so everything sent beyond that was
queueing on the network rather than reaching the speaker. Music has worked this
way since July; spoken answers simply never got the same treatment.

You should notice nothing except that long answers now finish.

### An Echo stopped listening for up to 40 seconds after a network blip

If the audio connection dropped while the main connection stayed up, the Echo
would stop listening and not start again until the controller eventually
noticed — measured at 34 and 41 seconds on our own test device. It is now about
five, because the Echo restarts listening itself as soon as it reconnects
instead of waiting to be told. The same fix closes a gap at start-up where an
Echo could sit not listening for around 40 seconds after booting.

**This part needs firmware.** It is a device change, and device firmware ships
separately from the controller — an Echo running v2.13.0 or earlier still has
the old behaviour.

### Better answers when something does go wrong

Two diagnostic changes, both invisible unless you go looking:

- When a connection to an Echo closes, the log now says **why**, and which side
  hung up. Every drop used to log "connection closed" and nothing else, which
  is what made the problem above take so long to find.
- Bluetooth proxy resets are now recorded. On these Echos, Bluetooth and Wi-Fi
  share one radio, so a Bluetooth hiccup can take the network with it. If you
  use the Bluetooth proxy and see an Echo drop off, the Bluetooth panel now
  shows whether the radio restarted around then.

## 2.22.0-ea.6 (Early Access)

**An Echo with no Home Assistant connection now says so every time you speak to
it.** One fix, correcting ea.5.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### The orange flash did not appear if another Echo answered

ea.5 added an orange double flash for an Echo that hears you with no Home
Assistant behind it. It only appeared when that Echo was the one running the
turn — so on a house with more than one, the flash vanished exactly when it was
most needed. Stand in front of the disconnected Echo, say the wake word, and if
a second Echo elsewhere took the utterance, the one in front of you lit its ring
and went dark with no explanation, while a different room answered.

The flash is not a report on the turn. It is the Echo telling you three things
about itself: the wake word is working, the controller is connected, and Home
Assistant is not. None of that depends on what any other Echo did, so it now
shows every time, and still clears itself after a second rather than sitting
there lit.

The button does the same. It is the control people reach for when the wake word
seems to have done nothing, so it was the worst one to answer with silence.

### An Echo without Home Assistant no longer takes the turn at all

It now steps aside as soon as it hears the wake word, before deciding which Echo
answers, rather than claiming the utterance and failing a moment later. On a
single-Echo setup you will see no difference beyond the flash. On several, it
means a disconnected Echo can no longer take an answer away from one that was
ready — including when it is the nearer of the two, which is the case that used
to lose you the reply entirely.

The wake still appears in the device's activity history, so an outage remains
visible afterwards rather than looking like an Echo that never heard anything.

## 2.22.0-ea.5 (Early Access)

**The Echo now tells you when there is nothing to answer you.** Two fixes, both
about what happens when Home Assistant is not connected.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### The ring went dark instead of saying Home Assistant was missing

Say the wake word — or press the button — while Home Assistant is not connected
to that Echo, and the ring lit for a fraction of a second and went out. The Echo
had heard you perfectly and had nowhere to send it, but from across the room it
looked like a device that had failed to notice you at all.

It now holds the listening ring briefly, to say it heard you, and then flashes
orange twice. Orange is the colour the Echo already uses when it cannot find its
controller, so it reads the same way one step further along: the problem is not
this device, it is what sits above it.

This happens more often than it sounds. An Echo comes back from a restart or a
power cut in well under a minute, but Home Assistant can take another minute to
reconnect to it — and in that gap the wake word works, the microphone works, and
nothing can answer. Measured on our own hardware this week: fifty-six seconds
between the Echo being ready and Home Assistant arriving.

### With several Echoes, the one that could answer stood down

When one utterance wakes more than one Echo, the first to hear it answers and
the others stay quiet — otherwise they all reply at once. But "first to hear it"
is about which one you are standing nearest, and that has nothing to do with
whether Home Assistant is connected to it. So an Echo with no Home Assistant
behind it could win, silence the one that was ready, and then fail.

The Echoes Home Assistant is not connected to no longer take that decision away
from the ones it is.

## 2.22.0-ea.4 (Early Access)

**The ring now tells you it has stopped listening, whichever way you started
the turn.** One fix.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### The ring stays on "listening" after you have finished speaking

Start a turn with the button rather than the wake word and the ring kept its
listening animation from the moment you pressed it until the answer began —
often ten seconds or more — with nothing to say the Echo had heard you stop.
It made the Echo feel slow to react when it had in fact finished listening at
the usual time, within about three seconds.

A turn can finish in two ways: Home Assistant deciding you have stopped
speaking, or the Echo deciding it for itself. Only the first switched the ring
to its thinking spinner. Both do now.

**This was never really about the button.** Which of the two gets there first
is a matter of timing, and a wake word turn on a slow network could lose the
same feedback. The fix applies to both, so it cannot come back on the other
one.

The time between finishing speaking and hearing a reply is unchanged — that is
mostly speech-to-text, and it depends on the machine running Home Assistant.

## 2.22.0-ea.3 (Early Access)

**Stopping a ringing timer no longer leaves the Echo deaf.** One fix, and it
is worth taking straight away if you use timers at all.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### Stopping a timer while it is chiming

Press the button, or say stop, while the alarm was actually sounding — rather
than in the pause between chimes — and the Echo went quiet as it should, but
then stopped responding to its wake word entirely. Saying the wake word lit the
ring for a while and did nothing else. The dashboard went on showing the Echo
as **Speaking** the whole time. It stayed that way until the controller was
restarted.

The chime sounds for most of each cycle, so this caught roughly three
dismissals in four, which is why it looked occasional rather than reliable.

If you are on an affected version and it happens, pressing the button once more
recovers the Echo — that takes a different path and clears the stuck state.

## 2.22.0-ea.2 (Early Access)

**Deleting an Echo now actually removes it, and the dashboard stops claiming
things are fine when they are not.** Everything here was found on a running
Early Access controller rather than in testing, which is the point of the
channel.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices. Your Echoes keep their Home
Assistant entities.

### Deleting an Echo removes it

A deleted Echo carried on working. It vanished from the dashboard and kept
serving conversations, kept its Home Assistant port and kept listening for the
wake word, only coming back as a new device when something else interrupted
its connection — a reboot, a controller restart, a moment of bad wifi. So
"delete it and add it again" worked eventually, or never, depending on the
weather.

Adding it back had a second fault behind the first. The new entry inherited
the port the old one had been deleted to move off, so the Status panel showed
no voice port at all and the Bluetooth proxy panel disappeared with it. One
cause, two panels, neither pointing at it.

### The dashboard says whether Home Assistant is connected

An Echo that Home Assistant has never connected to looked exactly like one
that works: **Online, idle**. Nothing on the page distinguished them, so the
usual cause — a stale Home Assistant entry after a device was re-added —
looked like the Echo was broken.

The Status panel now has a **Voice assistant** row that reads the same thing
the conversation itself reads, so it cannot disagree with what actually
happens:

```
Voice assistant     HA connected · port 16003
Voice assistant     Waiting for HA · port 16003
```

### Announcements no longer throw an error in Home Assistant

Every announcement the Echo made raised an error inside Home Assistant, with
nothing visible to show for it. The Echo was reporting a playback state Home
Assistant's ESPHome integration has no name for. It now reports one it does.

### A dashboard tab left open no longer asks forever

When a dashboard session expired, the page kept asking for the device list
every five seconds and quietly discarding the refusal. The list simply stopped
updating, which reads as a controller that has stopped responding, and there
was no way to tell from the page that you had been signed out. One tab left
open overnight made 1262 refused requests.

An expired session now returns you to the sign-in page.

### Support bundles reach back further

Roughly half of a support bundle's log was one measurement, repeated: a line
for every network timing blip on every Echo, thousands of them, when the same
figures are already recorded properly with a total to compare them against.
Blips that actually delayed audio are still logged one by one; the rest are
summarised.

Combined with the fix above, a bundle now covers substantially more of the
period before the problem you are reporting.

## 2.22.0-ea.1 (Early Access)

**Timers.** Ask the Echo to set one and it rings on the Echo itself, with the
same alert sound Home Assistant's own Voice PE hardware uses. Say "stop" — or
press the button on top — and it stops. Saying something that merely contains
the word "stop", like "stop the music", still does what you asked and still
gets its answer.

Alongside it, four fixes for things that went wrong when two parts of the
Echo wanted the speaker at once, or when your network hiccuped.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices.

### Music no longer comes back to full volume mid-answer

Music ducks under the Echo's voice and lifts again when it has finished. If
two things were speaking — an announcement arriving while the Echo was already
answering you — whichever finished first put the music back up, and the rest of
the answer competed with it.

### Music asked for during a reply no longer plays over the reply

"Play some jazz" gets acted on by Home Assistant before the spoken confirmation
has been generated, so the music can arrive while the Echo is still talking.
That was already handled — but an announcement landing in the middle released
the hold early, and the music started underneath the answer. A request you made
during a turn also survives now, instead of being quietly dropped if an
announcement happened to land after it.

### A brief network blip no longer removes the Echo from Home Assistant

A four-second interruption — a controller restart, an add-on update, a moment
of bad wifi — used to deregister the Echo's entities, drop its Bluetooth proxy
and stop whatever it was playing, then rebuild all of it when the device came
back seconds later. It now waits to see whether the device returns first.

### A struggling connection no longer makes the Echo restart its microphone

When no audio arrived, the controller assumed the microphone had stopped and
began rebuilding it — even when the reason was simply that the connection
carrying the audio had dropped. It now checks. A microphone that really has
stopped is still repaired, exactly as before.

### The Echo stops listening once Home Assistant has heard you

In a room with background noise the Echo could keep listening well after you
had finished, holding back an answer that was already written. It now stops as
soon as Home Assistant has the words.

### Setting up a new Echo is clearer

The approval step for a newly connected device was a single tab that did not
look like one, so it was easy to miss entirely. It is now a labelled prompt.

### Two quieter ones

Two media requests arriving within a second of each other could kill playback
for both. And a device that dropped off mid-stream wrote one warning per audio
frame — thousands of identical lines that pushed everything explaining the
fault out of the support bundle.

## 2.21.0

**The Echo stops throwing away the question you just asked.** Three separate
faults could each lose a turn, and the worst of them made asking again the one
thing guaranteed not to work. Alongside them: every Echo now knows all four
wake words, noise suppression no longer deletes quiet speech, a single bad
message can no longer drop a device off Home Assistant, and the Activity tab
tells you how a turn ended rather than lumping every interruption together.

**There is nothing to do before updating.** No database migration, no firmware
requirement, nothing to change on your devices. One improvement waits on a
firmware release that is not out yet, and says so where it appears.

### Asking again after a turn that went nowhere no longer gets ignored

If Home Assistant took too long to answer, the turn gave up after 30 seconds —
and then so did the next one, and the one after that, each in about three
milliseconds with nothing recorded but a refusal.

Giving up left Home Assistant's side of the conversation still running. Its
eventual "run finished" message arrived while the *next* question was
starting, and that question was thrown away as though it had already ended.
The natural thing to do — ask again — was the one thing that could not work.
Every refusal in a 15-hour sample followed a slow answer; none followed a
successful one.

The same applies to the quieter version: saying the wake word and then not
speaking left the conversation open in the same way. Any turn that ends
without Home Assistant finishing its side now closes that side properly,
whatever the reason it ended.

**The slow answers themselves are a Home Assistant problem and are not fixed
here.** What changes is that one slow answer now costs one turn instead of
three.

### The Echo no longer interrupts itself while it is thinking

Ask for something, and while the Echo was working out what you meant it could
decide you had spoken again — cancel what you actually asked for and reopen
the microphone at you. Nothing you said was sent anywhere. It looked like the
Echo had lost interest and started listening for no reason.

It was reacting to room noise. While thinking, the bar for "they're talking
over me" sat low enough that ordinary background sound could clear it twice in
a row, and twice in a row was enough. That low bar was added to catch a real
case, and the reason it was needed has since been fixed independently.

Interrupting the Echo while it thinks still works exactly as before, because
saying the wake word out loud scores far above anything a room does.

### Responses no longer cut off at the last word

About one response in nine ended a fraction of a second early and was recorded
as a failure, having played almost to the end. Short replies lost their last
syllable, and nothing in the log said why.

The final fragment of audio is padded out to a whole block before it is sent.
The loudness limiter holds a few milliseconds back, and when that held audio
was handed over it could push the fragment past a whole block — at which point
the padding was a negative length and the response stopped there.

### The Echo that did not answer stops sitting there lit

With more than one Echo in earshot, both wake up and one answers. The other
now goes dark immediately instead of holding its ring lit for up to 30
seconds.

Each Echo lights its own ring the instant it hears the wake word, which is
what makes the response feel immediate — and it means a device lights up
before it can know whether it is the one answering. Nothing told the losing
device to stop, so it sat lit until an unrelated timeout expired.

### Every Echo now knows all four wake words

Your Dot was given the recogniser for whichever wake word was selected when it
was provisioned. Choose a different one later and it needed that recogniser
copied across first — which normally happened, but left a gap: a device that
was **offline** when you changed the wake word was told to listen for a word it
did not have. On a device doing its own wake word detection, that is a Dot that
hears nothing. Nothing warned, and the dashboard showed it as healthy.

All four stock wake words (Hey Jarvis, Alexa, Hey Mycroft, Hey Rhasspy) are now
installed on every device — 3 MB in total — so switching between them is
instant and cannot fail. Devices you provisioned earlier collect the missing
ones automatically the next time they connect, and any device found without the
recogniser it was told to use falls back to the controller listening on its
behalf, rather than going quietly deaf.

Custom wake words you have trained yourself are untouched and are still copied
across on selection.

### Noise suppression no longer swallows quiet words

**Noise suppression** could cut speech to complete silence rather than just
turning it down. Measured on real turns: with it on, 8–15% of samples at a
healthy speaking level were digital silence, against 0.3% with it off. That is
the difference between a word sounding muffled and a word not being there at
all, and it lands hardest on exactly the quiet speech the setting is meant to
rescue.

Suppression is now limited to 20 dB. A passage the denoiser judges to be noise
is pushed well down instead of removed, and where it judges speech to be clean
it passes through untouched — so nothing that was working gets quieter. Speech
recognition stops improving well before 20 dB of noise reduction, so the limit
costs nothing that was being collected.

If you turned **Noise suppression** off because transcripts came back with
words missing, it is worth another try.

### A single bad message no longer drops the device

One malformed or unexpected control message could take a device's whole
connection down with it — the voice satellite, the Bluetooth proxy and the
audio channel together — and it reconnected every time it happened. The
message that triggered it in practice was a **playback statistics report**,
which is pure telemetry: the least important thing the device sends was able
to disconnect it.

Each message is now handled on its own. One that fails is logged with what it
was, and everything else carries on.

### The Activity tab says how a turn ended

Three different things stop a response, and until now they all recorded the
same way. They are now distinct:

| Outcome | What happened |
|---|---|
| **barged** | You said the wake word over it — a new turn followed |
| **cancelled** | You pressed the action button |
| **muted** | You muted the device, which also turns the microphone off |

Before this, a response you cut off mid-sentence was recorded as a *completed
answer*. A fleet interrupting a third of its responses read as a fleet
answering everything, which is how a real fault stayed hidden for two days.

**Expect your numbers to move.** Turns you interrupted on earlier builds were
counted as answered, and mutes during a response were counted as cancels.
Nothing about the fleet changed — only the counting. Older rows keep whatever
they were recorded as; nothing is rewritten, because a cause that was never
captured should not be invented later.

### Promoting a user no longer needs the API

The first person to sign in becomes admin and everyone after is read-only,
which was correct and had no way to change it short of a hand-written API
call. **Settings → Users** now lists every account with its role, shows which
are linked to a Home Assistant login, and promotes or demotes per row. Where
the server refuses — the last admin cannot be demoted — it says why.

Contributed by @chr-braun.

### Turning update checks off turns them off, and says so

Setting **Update check interval** to `0` was the obvious way to stop the
controller contacting GitHub, and it did the opposite: it removed the wait
between checks entirely, so the controller polled continuously until GitHub
rate-limited it. `0` now means off, and a value that is not a number falls back
to the hourly default rather than silently killing update checking altogether.

The Updates tab used to show "No release info" in that state, which looks
exactly like GitHub being unreachable — so the tab you would open to find out
what was wrong could not tell you. It now reads **Auto-checks off**. **Check
now** still works either way: pressing it is a deliberate request, not
background traffic.

### If you build your own firmware

Uploading your own compiled binary from **Updates → Local Build** failed with
"an internal error occurred" — the controller was capping uploads at 1 MB
against a firmware roughly ten times that, so the file never reached the code
meant to handle it. This broke on 2026-08-18 in 2.20.2 when a routine
dependency update changed how the web framework applies its size limit.
Updating from a published release was never affected. The limit is now 50 MB,
and a file over it says so, with its size.

A successful upload also used to report a rollback that had not happened
(`⚠ Device reconnected on v2.12.0-63-g99628d3 — auto-rolled back`). The
controller now recognises the version string a clean checkout produces, and a
mismatch reports what the device came back on and what was expected instead of
guessing. A genuine rollback still says so.

### Music playback

A Music Assistant stream that stopped producing audio — an upstream failure
rather than the end of a track — used to wait indefinitely, with Home Assistant
showing **playing** against silence and nothing in the log to say otherwise. A
source that produces nothing for 30 seconds now ends the stream, reports idle,
and logs what happened. A stream that is merely slow still recovers; the clock
resets on every chunk that arrives.

Audio fetched over `https` did not verify the server's certificate. It does
now. If you stream from a server with a private or self-signed certificate,
point `EM_EXTRA_CA_CERT` at your CA and it works as before. Playback failures
now include the decoder's own error message, which previously went nowhere.

### The listening ring lights immediately — needs firmware v2.13.0

On an Echo doing its own wake word detection, the ring waited for a round trip
to the controller before lighting: measured at half a second, and longer on a
busy network. It now lights the moment the device hears you.

**That firmware is not published yet.** On the firmware you are running today
everything behaves exactly as it does now, and the dashboard will offer the
update when it is released.

### Also

- Clipping caught while the limiter is switched off is the backstop doing its
  job on a boosted EQ, not a fault. It was counted alongside genuine faults, so
  a working setup looked broken. The two are now counted separately.
- The command-line tools in `controller/tools/` find the database under the
  Home Assistant add-on as well as the standalone container.
- The controller's event-loop stall figure read zero under the add-on however
  busy it got. The warnings in the log were always correct; the number beside
  them now agrees. Contributed by @chr-braun.

## 2.21.0-ea.7 (Early Access)

One fix on ea.6, for a fault that could throw your question away before
anything had heard it.

### The Echo no longer interrupts itself while it is thinking

Say the wake word, ask for something, and while the Echo was working out what
you meant it could decide you had spoken again — cancel what you actually
asked for, and reopen the microphone at you. Nothing you said was ever sent
anywhere. It simply looked like the Echo had lost interest and started
listening for no reason.

It was reacting to room noise. While thinking, the bar for "they're talking
over me" sat low enough that ordinary background sound could clear it twice in
a row, and twice in a row was enough.

That low bar was added to catch a real case, and the reason it was needed has
since been fixed independently. Nothing needed it any more, and what it caught
instead was the room. Interrupting the Echo while it thinks still works
exactly as before, because saying the wake word out loud scores far above
anything a room does.

## 2.21.0-ea.6 (Early Access)

Three fixes on ea.5, all found by reading a night of ea.5's own logs rather
than by anyone reporting them.

### Asking again after a turn that went nowhere no longer gets ignored

If Home Assistant took too long to answer, the turn gave up after 30 seconds —
and then so did the next one, and the one after that, each in about three
milliseconds with nothing recorded but a refusal.

Giving up left Home Assistant's side of the conversation still running. Its
eventual "run finished" message arrived while the *next* question was
starting, and that question was thrown away as though it had already ended.
The natural thing to do — ask again — was the one thing guaranteed not to
work.

Every refusal in a 15-hour sample followed a slow answer. None followed a
successful one.

This also covers the quieter version of the same thing: saying the wake word
and then not speaking left the conversation open in the same way, so the next
question could be swallowed by a turn you had already abandoned. Any turn that
ends without Home Assistant finishing its side now closes that side properly,
whatever the reason it ended.

**The slow answers themselves are a Home Assistant problem and are not fixed
here.** Each one was a request to play music on a named device where speech
recognition worked and no reply ever came back. What changes is that one slow
answer now costs one turn instead of three.

### Responses no longer occasionally cut off at the last word

About one response in nine ended a fraction of a second early and was recorded
as a failure, having played almost to the end.

The final fragment of audio is padded out to a whole block before it is sent.
The loudness limiter holds a few milliseconds of audio back, and when that
held audio was handed over it could push the fragment past a whole block —
at which point the padding was a negative length and the response stopped
there.

Short replies lost their last syllable. Nothing in the log said why, and the
turn was filed under errors.

### The Echo that did not answer stops sitting there lit

With more than one Echo in earshot, both wake up and one answers. The other
now goes dark immediately instead of holding its ring lit for up to 30
seconds.

Each Echo lights its own ring the instant it hears the wake word, which is
what makes the response feel immediate — but it means a device lights up
before it can know whether it is the one answering. Nothing told the losing
device to stop, so it sat lit until an unrelated timeout expired.

## 2.21.0-ea.5 (Early Access)

One change on ea.4, to what the Activity tab tells you.

### An interrupted answer now says how it was interrupted

Three different things stop a response, and until now they all recorded the
same way. They are now distinct:

| Outcome | What happened |
|---|---|
| **barged** | You said the wake word over it — a new turn followed |
| **cancelled** | You pressed the action button |
| **muted** | You muted the device, which also turns the microphone off |

ea.4 already recorded a wake word spoken over a *response* as **barged**. One
spoken while the Echo was still thinking recorded as **cancelled**, because
the two travel different paths internally and only one had been covered. Both
are barges and both now say so.

Recording all three the same way made a person talking over the assistant
indistinguishable from a button press. It also hid the fault this was built to
find: a device triggering on its own speech shows up as a barge followed by a
turn the barge started, and half of those were invisible.

**Expect your numbers to move.** Turns you interrupted on earlier builds were
counted as answered, and mutes during a response were counted as cancels.
Nothing about the fleet changed — only the counting. Older rows keep whatever
they were recorded as; nothing is rewritten, because a cause that was never
captured should not be invented later.

## 2.21.0-ea.4 (Early Access)

One fix on ea.3, for anyone who builds their own firmware.

### Deploying your own build no longer reports a rollback that did not happen

Uploading a locally compiled binary from **Updates → Local Build** worked, and
then said it had not:

```
⚠ Device reconnected on v2.12.0-63-g99628d3 — auto-rolled back
```

The device in that message is running exactly what was pushed. Nothing rolled
back.

Two causes. The controller reads the version out of the uploaded binary to
know what to expect on reboot, and it only recognised the older date-style
version string — so a build made from a clean checkout was labelled with a
placeholder the device could never report. And the dashboard treated any
mismatch as a rollback, when a rollback specifically means the device came
back on the firmware it had **before**.

Both fixed. A genuine rollback still says so. Anything else reports what the
device came back on and what was expected, without guessing, and explains the
placeholder when that was the cause.

Nothing here affects updating from a published release, which reads its
version from the release rather than from the binary.

## 2.21.0-ea.3 (Early Access)

One fix on ea.2, to a number you would otherwise have trusted.

### An answer you interrupt is recorded as interrupted

Cutting a response off mid-sentence — by saying the wake word over it — was
still recorded in the activity statistics as a completed answer.

2.21.0-ea.1 fixed this for an interruption during **thinking**, before the Echo
had started speaking. It missed the case it was actually written for: an
interruption during **playback**, once a response had begun. The two travel
different paths internally and only one was covered.

Measured here today: a response cut off mid-sentence, recorded as answered.

Both now record as **barged**. If you were reading the Activity tab across
earlier builds, turns you interrupted while the Echo was speaking were counted
as successful, and the totals will change once this is running — the fleet did
not change, the counting did.

## 2.21.0-ea.2 (Early Access)

Two fixes on top of 2.21.0-ea.1.

### Deploying a locally built firmware works again

Uploading your own compiled binary from the Updates tab failed with "an
internal error occurred". The controller was capping uploads at 1 MB against
a firmware roughly ten times that, so the file never reached the code meant
to handle it.

This broke on 2026-08-18 in 2.20.2, when a routine dependency update changed
how the web framework applies its size limit. Nothing else was affected —
updating from a published release goes by a different path and has worked
throughout. Only a locally built binary was blocked.

The limit is now 50 MB, and a file over it says so, with its size, instead of
reporting an internal error.

### Automatic update checks say when they are off

Setting `update_check_interval` to `0` stops the controller contacting GitHub
in the background. The Updates tab showed "No release info", which looks
exactly like GitHub being unreachable — so the tab you would open to find out
what was wrong could not tell you.

It now reads **Auto-checks off** beside the release line. **Check now** still
works and is unaffected: pressing it is a deliberate request, not background
traffic, and the result stays on screen until you press it again.

## 2.21.0-ea.1 (Early Access)

An Early Access build on top of 2.20.2. It supersedes 2.20.3-ea.1 and includes
everything in it — those notes are below.

Seven fixes, almost all of them things that failed quietly rather than
visibly. No database migration. One change needs new firmware and says so.

### A single bad message no longer drops the device

One malformed or unexpected control message could take a device's whole
connection down with it — the voice satellite, the Bluetooth proxy and the
audio channel together — and it reconnected every time it happened. The
message that triggered it in practice was a **playback statistics report**,
which is pure telemetry: the least important thing the device sends was able
to disconnect it.

Each message is now handled on its own. One that fails is logged with what it
was, and everything else carries on.

### Turning update checks off actually turns them off

Setting **Update check interval** to `0` was the obvious way to stop the
controller contacting GitHub, and it did the opposite: it removed the wait
between checks entirely, so the controller polled continuously until GitHub
rate-limited it. `0` now means off. A value that is not a number falls back to
the hourly default instead of silently killing update checking altogether.

### A dead music stream ends instead of hanging forever

If a Music Assistant stream stopped producing audio — an upstream failure
rather than the end of a track — playback waited indefinitely. Home Assistant
kept showing **playing** against silence, and nothing in the log said
otherwise.

A source that produces nothing for 30 seconds now ends the stream, tells Home
Assistant it is idle, and logs what happened. A stream that is merely slow
still recovers; the clock resets on every chunk that arrives.

### Media URLs are checked over HTTPS

Audio fetched over `https` did not verify the server's certificate. It does
now. If you stream from a server with a private or self-signed certificate,
point `EM_EXTRA_CA_CERT` at your CA and it will work as before. Playback
failures also now include the decoder's own error message, which previously
went nowhere.

### Interrupted answers are recorded as interrupted

A response cut off partway — by the button, or by the Echo hearing a wake word
mid-sentence — was recorded in the activity statistics as a completed answer.
A fleet interrupting a third of its responses read as a fleet answering
everything, which is how a real fault stayed hidden for two days. Those turns
now show as **barged**.

### The limiter's clipping counter reads correctly when it is off

Clipping caught while the limiter is switched off is the backstop doing its
job on a boosted EQ, not a fault. It was counted alongside genuine faults, so
a working setup looked broken. The two are now counted separately.

### The listening ring lights immediately — needs firmware v2.13.0

On an Echo doing its own wake word detection, the ring waited for a round trip
to the controller before lighting: measured at half a second, and longer on a
busy network. It now lights the moment the device hears you.

This one needs device firmware **v2.13.0** or later. On earlier firmware
everything behaves exactly as it does today, and the dashboard will offer the
update when it is published.

### Also

The command-line tools in `controller/tools/` now find the database under the
Home Assistant add-on as well as the standalone container.

## 2.20.3-ea.1 (Early Access)

An Early Access build on top of 2.20.2. The 2.20.2 notes below are the release
this builds on — you already have them if you were running an earlier build.

Two changes, both about the Echo hearing you. No database migration, no
firmware requirement, and nothing to do on your devices.

### Noise suppression no longer swallows quiet words

**Noise suppression** could cut speech to complete silence rather than just
turning it down. Measured on real turns: with it on, 8–15% of samples at a
healthy speaking level were digital silence, against 0.3% with it off. That is
the difference between a word sounding muffled and a word not being there at
all, and it lands hardest on exactly the quiet speech the setting is meant to
rescue.

Suppression is now limited to 20 dB. A passage the denoiser judges to be noise
is pushed well down instead of removed, and where it judges speech to be clean
it passes through completely untouched — so nothing that was working gets
quieter. Speech recognition stops improving well before 20 dB of noise
reduction, so the limit costs nothing that was being collected.

If you turned **Noise suppression** off because transcripts came back with
words missing, it is worth another try.

### Every Echo now knows all four wake words

Your Dot was given the recogniser for whichever wake word was selected when it
was provisioned. Choose a different one later and it needed that recogniser
copied across first — which normally happened, but left a gap: a device that
was **offline** when you changed the wake word was told to listen for a word it
did not have.

On a device doing its own wake word detection, that is a Dot that hears
nothing. Nothing warned, and the dashboard showed it as healthy.

All four stock wake words (Hey Jarvis, Alexa, Hey Mycroft, Hey Rhasspy) are now
installed on every device — 3 MB in total — so switching between them is
instant and cannot fail. Devices you provisioned earlier collect the missing
ones automatically the next time they connect, and any device found without the
recogniser it was told to use falls back to the controller listening on its
behalf, rather than going quietly deaf.

Custom wake words you have trained yourself are untouched and are still copied
across on selection.

## 2.20.2

**Better sound, and a long run of fixes.** Your Echo gets a speaker protection
stage that clears up the midrange and stops the equaliser distorting what it
boosts. Long answers no longer cut themselves off, wake words no longer fire at
nobody, interrupting a response no longer disconnects the device, Home
Assistant sidebar sign-in works again, and adding a second Echo no longer
overwrites the first.

**Two things to know before updating.** Your speaker will sound different —
the new protection stage is on by default. And the database migrates on first
start (a backup is taken automatically); for a small number of people that also
gives a device a new identity in Home Assistant, which is the last item here.
No firmware update is required and there is nothing to do on your devices.

### Your Echo sounds different, and it should sound better

Turning any equaliser band up used to push the audio past full scale, where it
was hard-clipped — measured at 4.7% of samples on a normal signal with a modest
bass boost, and 18% at the top of the sliders. A flat equaliser was unaffected,
so this only ever hit people who reached for the controls to improve their
sound.

There is now a limiter on the output, and a dynamic bass guard in front of it
that drops the low frequencies this driver physically cannot produce. The
second sounds backwards and is the bigger of the two: frequencies below about
115 Hz still move the cone even though you cannot hear them, and that movement
muddies everything above it — which is what "tin-can" actually is. Removing
them makes the midrange clearer and measurably *louder*, because the limiter no
longer has to hold the whole signal down to contain bass peaks nobody was going
to hear.

Both are on by default, as a single **Speaker protection** toggle under
Advanced → Playback. Leave it on. It was five separate controls during Early
Access and is now one, because none of the five could be judged by ear: the two
stages cancel out each other's most obvious effect, and the depth slider moves
the overall level by 0.14 dB across its entire range. Nothing was lost —
every setting still exists and still applies, and any value you had set is
still in force; the controls to change them again have gone from the dashboard.

Speaker settings also now take effect the moment you save them, mid-track,
rather than at the next track or the next restart.

### Long answers no longer cut themselves off

Ask for something lengthy — a story, a detailed explanation — and EchoMuse
would stop partway, sit with the ring lit, and end without finishing. It was
hearing its own voice as a wake word and cancelling itself. Measured on a real
device, a short reply peaked at 0.03 against the bar while a story reached
0.18 against a bar of 0.05.

Interrupting now needs two consecutive frames, and the default bar has moved
from 0.05 to 0.25. Talking over a response still works — real speech scores far
higher than the response does. **If you raised this setting yourself to stop
responses cutting out, you can put it back to the default.**

### Wake words no longer fire at nobody

The wake-word engine fills its buffer with random noise whenever it is reset,
and we scored that noise as if it were sound for the next 1.28 seconds. On one
device in one day that produced 19 wake events with nobody speaking, some
scoring higher than real speech. Raising your threshold would not have helped —
two of them cleared 0.80. Found, measured and fixed by @dmndru.

One consequence: interrupting a response is ignored for its first 1.28 seconds.

### Interrupting a response no longer disconnects the Echo

Saying the wake word mid-answer dropped the device off Home Assistant and
reconnected it a few seconds later — so the media player and voice assistant
flicked to unavailable each time. The cause was two lines of bookkeeping
sitting in an unreachable spot in the code, which only mattered when playback
was interrupted rather than finishing normally.

Also here: if the wake-word listener ever fails, it now restarts itself and
writes a loud error first, rather than leaving a device that hears you, lights
its ring, and never answers. A stuck "turn in progress" flag recovers the same
way. **We do not yet know what triggers that**, so if you see a device go deaf,
the log now contains the answer and we would like it.

### Home Assistant sign-in and admin rights

Opening EchoMuse from the Home Assistant sidebar failed and fell back to the
setup-token page — the lookup matching your HA account to an EchoMuse one
crashed on every request. Reported and diagnosed by @lennart24, fixed by
@finik.

Separately, if you had created a local EchoMuse account before ever opening the
panel through Home Assistant — including by copying `/data` across when moving
from the container, which the migration guide tells you to do — every Home
Assistant user was made read-only, permanently, with no way back but editing
the database by hand. Fixed, and existing installs in that state recover.

### Home Assistant behind your own certificate authority

If Home Assistant is served over HTTPS with a certificate from your own
internal CA, EchoMuse could not fetch the spoken response: the Echo woke up and
every turn ended silently. There is a new **Private CA certificate** option —
put the certificate (PEM) in Home Assistant's `ssl` folder and set the option
to `/ssl/<filename>`. On the standalone container, mount it and set
`EM_EXTRA_CA_CERT`. A missing or malformed file now stops the add-on starting
and says why.

Worth trying first, because it needs no certificate at all: if Home Assistant
itself still listens on plain HTTP behind something that terminates TLS, set
its *internal URL* to `http://<its-address>:8123`.

### Adding a second Echo no longer overwrites the first

Home Assistant identifies each satellite by a MAC address we derive from the
Echo's serial number. That derivation stripped letters out of the serial, so
two Echoes from the same batch differing only in their trailing characters
collapsed onto the same address and Home Assistant concluded they were one
device. Found and diagnosed by @lennart24.

That identity is now assigned once and stored, so a fix reaches only the
devices that need it. **On upgrade, every device keeps the identity it has
today unless it is in a colliding pair** — in which case the older device keeps
it and the other takes a new one, appearing in Home Assistant as a new device.
That device's entity IDs change and any automation naming them needs
repointing; it is the device that was being overwritten, so it had no working
entities to lose.

Also in this release: EchoMuse now carries a LICENSE and a contributing guide.

## 2.20.2-ea.7 (Early Access)

One addition, for people running Home Assistant over HTTPS with their own
certificate authority.

### Private certificate authorities are now supported

If Home Assistant is served over HTTPS using a certificate from your own
internal CA, EchoMuse could not fetch the spoken response. The controller
started normally and the Echo woke up, but every turn ended silently — the
audio fetch failed certificate verification, and nothing on screen said so.

There is a new **Private CA certificate** option. Put your CA certificate (PEM
format) in Home Assistant's `ssl` folder and set the option to
`/ssl/<filename>`. On the standalone container, mount the certificate and set
`EM_EXTRA_CA_CERT` to its path inside the container.

If the file is missing, unreadable, or not in PEM format, the add-on now
**fails to start and says why**, rather than starting and failing on every
voice turn afterwards with an error nothing connects back to the setting.

**Worth trying first, because it needs no certificate at all:** if Home
Assistant itself still listens on plain HTTP and something in front of it
handles TLS, setting Home Assistant's *internal URL* to
`http://<its-address>:8123` avoids the problem entirely — EchoMuse is on your
network, and the audio fetch is a local hop.

Nothing else changed, and nobody who is not using a private CA is affected. No
database migration, no firmware requirement, nothing to do on your devices.

## 2.20.2-ea.6 (Early Access)

One fix: interrupting a long answer dropped the device off Home Assistant.

### Barging in during a response disconnected the Echo

Say the wake word while EchoMuse is answering and the device would drop its
connection and reconnect a few seconds later. Everything came back on its own,
but Home Assistant lost the satellite briefly each time — so the media player
and the voice assistant flicked to unavailable, and anything mid-flight was
lost.

The cause was two lines of internal bookkeeping that had been sitting in an
unreachable spot in the code for months, so a value the controller expected
after playback was never set up. It only mattered when playback was
*interrupted* rather than finishing normally, which is why it surfaced now that
interrupting works properly.

Interrupting a response is now what it should be: the answer stops, your new
request is heard, and the device stays connected throughout.

Also in this release, a guard against the same class of mistake anywhere in the
controller, and a limit on how fast the wake-word listener may restart itself
if it ever fails repeatedly — that recovery was added in 2.20.2-ea.5 and could
have monopolised the controller in the worst case.

Nothing required of you: no database migration, no firmware requirement, and
nothing to do on your devices.

## 2.20.2-ea.5 (Early Access)

One fix, and it is for the fault that showed up while testing 2.20.2-ea.4.

### A device could stop responding to the wake word until the add-on restarted

It went quiet with nothing in the log to say so, and — the confusing part —
the Echo itself carried on detecting the wake word perfectly. On devices doing
their own wake word detection, the Echo hears you, decides it heard you, and
tells the controller; the part of the controller that acts on that had stopped
running. So the device looked healthy from every angle and simply never
answered.

Two things could leave it in that state and neither said anything. The loop
that listens for wake words could end on an unexpected error and nothing
restarted it or noticed. Separately, the flag that says "a voice turn is in
progress" could be left on after something went wrong mid-turn, and while it
is on the device deliberately ignores the microphone.

Both now recover on their own, and both write a loud error to the log first,
so a recurrence explains itself instead of looking like the device has gone
deaf for no reason. **If you saw this on 2.20.2-ea.4, please still send the
log if you have it** — the fix makes it survivable, but we do not yet know
what triggered it.

Nothing else changed. No database migration, no firmware requirement, nothing
to do on your devices.

## 2.20.2-ea.4 (Early Access)

Four fixes. Two change what you hear, one unblocks Home Assistant users who
could not administer the add-on, and one is a change to the dashboard's
speaker controls.

### Long answers no longer interrupt themselves

Ask for something lengthy — a story, a detailed explanation — and EchoMuse
would stop partway, sit with the ring lit, and then end without finishing.
It was hearing its own voice as a wake word and cancelling itself.

The detector that listens for you interrupting a response used to act on a
single 80ms fragment, at a deliberately low confidence bar. That was fine for
short replies, which never got near it, and wrong for long ones: continuous
speech offers far more chances to sound briefly like a wake word. Measured on
a real device, a short reply peaked at 0.03 while a story reached 0.18 against
a 0.05 bar.

Two frames in a row are now required, and the default bar has moved from 0.05
to 0.25. Interrupting still works — talking over a response scores far higher
than the response itself does. **If you had raised this setting yourself to
stop responses cutting out, you can put it back to the default.**

### The speaker settings are now one switch

The bass guard and limiter were five controls. None of them could be judged by
ear: the two stages cancel out each other's most obvious effect, and the depth
slider moves the overall level by 0.14dB across its entire range. They are now
a single **Speaker protection** toggle under Advanced, in the Playback section,
and it should be left on.

Nothing is lost — every setting still exists and still applies, and anything
you had set is still in force. If you tuned the limiter ceiling or the guard
depth, those values are unchanged; the controls to change them again have gone
from the dashboard.

The bass guard's default depth also moved from −20dB to −30dB. You will not
hear the difference, and it is not meant to be heard: it puts the default in
the middle of the range so there is room to adjust either way.

### Home Assistant users could be locked out of administering the add-on

If you set up a local EchoMuse account before opening the panel through Home
Assistant — including by copying your existing `/data` across when moving from
the container, which the migration guide tells you to do — every Home
Assistant user was created read-only, permanently. The only way back was
editing the database by hand.

The rule was counting accounts rather than accounts that can actually sign in
through Home Assistant, and a local password account cannot: the panel signs
you in through Home Assistant before it ever offers a login form. Fixed, and
the dashboard now takes your role from the server on load rather than
remembering it, so a role that is corrected or promoted takes effect on the
next page load instead of the next sign-in.

**If you are currently stuck read-only, updating should be enough.** No
database editing and no cache clearing.

### Speaker processing now says what it is doing

The add-on log records what the output chain is set to, whenever a stream
starts and whenever you change a setting, and how much work each stage
actually did. This is diagnostic only and changes nothing about playback — it
exists because "is this setting doing anything?" was not answerable from
outside, which cost four separate listening tests.

## 2.20.2-ea.3 (Early Access)

One fix, and it is the one that makes the previous release's headline feature
actually work.

### Speaker settings now take effect when you save them

Saving a limiter or bass guard setting updated the stored configuration but
never reached the running controller — those settings are applied by the
controller rather than by the Echo, and only a device reconnect picked them
up. So they appeared to do nothing, and would then quietly start working after
a restart, which is the point at which most people would stop investigating.

If you tried tuning the speaker and heard no difference, that was correct: the
settings were not reaching the audio. Together with the live updating added in
2.20.2-ea.2, moving the bass guard depth or the limiter ceiling is now audible
immediately, on the track you are already playing.

Worth re-doing any tuning you did before this release — you were listening to
unchanged sound.

## 2.20.2-ea.2 (Early Access)

Two changes, both about being able to tell what your system is doing. No new
database migration, no firmware requirement.

### Speaker settings now change while the music is playing

The limiter and bass guard settings only took effect when the next track
started, so changing one while listening appeared to do nothing at all. That
made them very hard to judge: by the time a new track began, the sound you
were comparing against was gone.

They now apply immediately, mid-track. Turning the bass guard on or off, or
moving its depth, is audible straight away and does not click or interrupt
playback. The equaliser behaves the same way.

If you have been trying to tune the speaker and concluded the settings made no
difference, this is why — it is worth another listen.

### Early Access uses its own ports

The Early Access and stable add-ons keep completely separate data, including
their own list of devices — but both handed out the same port numbers to the
Home Assistant satellites they create. Switching between them could therefore
leave Home Assistant talking to the wrong device, which showed up as devices
sitting unavailable, wake words lighting the ring, and every request ending
immediately with no answer.

Early Access now uses a separate range, so a leftover Home Assistant entry
from the other channel simply shows as unavailable instead of reaching
something unexpected. Existing devices keep the ports they already have;
nothing is renumbered.

**Switching channels is still a migration.** Each add-on has its own database
and its own certificate authority, so your devices will not connect to the
other channel until you copy `/data` across — see the Documentation tab.

## 2.20.2-ea.1 (Early Access)

Two fixes that stop the controller doing something wrong, and the first two
steps of making the speaker sound better. No new database migration, no
firmware requirement.

### Home Assistant sign-in through the sidebar works again

Opening EchoMuse from the Home Assistant sidebar failed and fell back to the
setup-token page. The lookup that matches your Home Assistant account to an
EchoMuse one crashed on every request, so automatic sign-in — the main reason
to run the add-on rather than the standalone container — has been unusable for
several releases. Reported and diagnosed by @lennart24, fixed by @finik.

### Wake words no longer fire at nobody

The wake-word engine fills its buffer with random noise whenever it is reset,
and we scored that noise as if it were sound for the next 1.28 seconds. On one
device in one day that produced **19 wake events with nobody speaking**, all of
them just under a second after a turn ended, some scoring higher than real
speech does. Worse, it could fire the barge-in detector and cancel an answer
you were waiting for.

Raising the wake-word threshold would not have helped — these score higher than
real speech, and two of the recorded events cleared 0.80. Found, measured and
fixed by @dmndru.

One consequence worth knowing: interrupting a response is now ignored for the
first 1.28 seconds of it. That is the right trade against turns being cancelled
by nobody.

### The equalizer no longer distorts what it boosts

Turning any EQ band up could push the audio past full scale, and it was being
hard-clipped — measured at **4.7% of samples** on a normal signal with a modest
bass boost, and 18% at the top of the sliders. Flat EQ was unaffected, so this
only ever hit people who reached for the controls to improve their sound.

There is now a limiter on the output. Same test signal, same settings, no
clipping at all, for 1–6 dB of gain reduction rather than the 12 dB a simple
volume trim would have cost. **Limiter** and its ceiling and release are in
Playback; leave it on.

### New: Bass guard

A dynamic control that drops bass the speaker physically cannot produce.

It sounds backwards, and it is the single biggest thing available for a driver
this size. Frequencies below about 115 Hz still move the cone even though you
cannot hear them, and that movement muddies everything above — which is what
"tin-can" actually is. Removing them makes the midrange clearer, and measurably
*louder*, because the limiter no longer has to hold the whole signal down to
contain bass peaks nobody was going to hear. Quiet passages keep their low end;
only loud content is affected.

The parameters come from measurements of the stock Amazon firmware on the same
speaker. **Bass guard depth** is in Playback, defaulting to −20 dB where stock
uses −40 dB — deliberately gentler, because stock pairs its setting with an
equalizer curve we have not measured.

**This one wants your ears.** Play something with real low end and try the depth
from 0 to −40. Expect it to sound thinner at first and then clearer; the best
setting is probably deeper than feels right.

### Also

- Every device now carries all four stock wake word models, so changing wake
  word no longer requires a device to have been provisioned with it.
- Security updates to the web server, TLS and mDNS libraries.
- The rooting guide now says the unlock needs Linux, not macOS. Thanks
  @StefanOltmann.

## 2.20.1

Everything from the 2.20.1 Early Access builds. All fixes — no new settings,
no database migration, no firmware requirement, and nothing to do on your
devices.

### Interrupting a response now works

Saying the wake word while EchoMuse was answering stopped it — and then
nothing happened. Whatever you said next was never heard, so you had to wait
and ask again. The interrupting turn was ending a few milliseconds after it
began, before any audio reached it.

Home Assistant runs one voice pipeline at a time for each device, and EchoMuse
was starting a second one without telling it to stop the first; the abandoned
pipeline's ending then arrived and closed the new turn. Fixed for both cases —
interrupting while it is thinking, and while it is speaking.

Interrupting is still a one-way door: say the wake word and then stay quiet,
and the original answer is gone rather than resumed.

### Announcements

- **They now finish before Home Assistant is told they have.**
  `assist_satellite.announce` returned the moment the request arrived rather
  than when the audio stopped, so an automation playing two announcements in a
  row could have them talk over each other, and the satellite dropped out of
  its "responding" state early. An announcement now also reports whether the
  audio actually reached the speaker.
- **A cancelled voice turn no longer silences every announcement after it.**
  Press the action button to stop a turn, or mute the device, and
  announcements stopped playing there — no error, nothing in the dashboard,
  and it stayed that way until a voice turn happened to run. With more than
  one device this looked like announcements moving to the wrong device.
  Long-standing, and only found by trying enough announcements in a row.

### Wake words

- **Changing a wake word installs it before switching the device onto it.**
  If you picked a wake word a device had never been given, and that device was
  doing its own wake word detection, it stopped answering entirely — it had no
  model to listen with, and nothing said so while the dashboard showed the
  device as healthy. The device now keeps listening for its current wake word
  until the new model has arrived, then switches. If the model cannot be
  installed it stays where it is and the device log says why.

  Devices using controller-side detection are unaffected — the model file
  means nothing to them, so the change stays immediate.

  Note that changing a wake word briefly reconnects the device in Home
  Assistant, which makes every entity for it flicker unavailable and back. If
  you have an automation with a **state trigger** on one of them it will fire.
  See the configuration guide under *Wake word model*.

### Elsewhere

- **The dashboard shows Speaking again.** A device tile sat on "Thinking" for
  the whole spoken response. It now follows the device's own report that the
  audio has stopped, rather than the moment the controller finished sending it
  — which happens almost instantly and left several seconds of audio still to
  play. The start of a response is still estimated and can lead the speaker by
  about a second.
- **Firmware is downloaded once per release, not once per device.** Updating
  several devices, or setting up several through the provisioning wizard,
  re-downloaded the same ~10MB every time. It is now kept beside your database
  and checked against its fingerprint before use.
- **A guide for moving from the Docker container to the Home Assistant
  add-on**, in `docs/migrate-to-addon.md`. Read the part about `tls/` before
  you start.

## 2.20.1-ea.5 — Early Access

- **Changing a wake word now installs it before switching the device onto
  it.** In ea.3 and ea.4, picking a wake word a device did not have made the
  controller take over the listening for that device while it installed the
  model — even if you had deliberately chosen on-device detection. It worked,
  but it quietly changed a setting you had chosen and the dashboard carried on
  showing the setting you asked for.

  The device now keeps listening for its current wake word, on the device,
  until the new model has actually arrived — then it switches. If the model
  cannot be installed, the device stays on the wake word it already has and
  the device log says so. Nothing you chose gets overridden.

  Devices that use controller-side wake word detection are unaffected: the
  model file means nothing to them, so the change applies immediately as
  before.

## 2.20.1-ea.4 — Early Access

- **The dashboard's Speaking state now follows the device.** In ea.3 the tile
  showed Speaking slightly early, dropped back to Thinking while the device
  was still talking, then went idle. It was following when the controller
  finished *sending* audio, which happens almost instantly — the device still
  had several seconds of it left to play. It now waits for the device to
  report that the audio has actually stopped.

  The start of a response is still estimated and can lead the speaker by about
  a second: the device deliberately holds audio until it has enough buffered,
  and it only tells the controller when playback *ends*. Reporting the start
  too needs a firmware change.

## 2.20.1-ea.3 — Early Access

- **Changing a device's wake word can no longer leave it deaf.** If you picked
  a wake word a device had never been given, and that device was doing its own
  wake word detection, it stopped answering entirely — it had no model to
  listen with, and the controller had already stepped back from listening on
  its behalf. Nothing said so, and the dashboard showed the device as healthy.
  The controller now keeps listening for that device while it installs the
  model, and stays listening if the install fails.

- **The dashboard shows Speaking again.** A device tile sat on "Thinking" for
  the whole spoken response. The tile was only ever told about listening,
  thinking and the end of the turn, so it never heard about the bit in
  between.

- **Firmware is downloaded once per release, not once per device.** Updating
  several devices, or setting up several through the wizard, re-downloaded the
  same ~10MB every time. It is now kept on disk beside your database and
  checked against its fingerprint before use.

## 2.20.1-ea.2 — Early Access

Two announcement faults found while testing ea.1.

- **A cancelled voice turn used to silence every announcement after it.**
  Press the action button to stop a turn — or mute the device — and
  announcements stopped playing on that device, with no error and nothing in
  the dashboard to show for it. It stayed that way until a voice turn happened
  to run. Long-standing; ea.1's announcement changes are simply what made
  anyone try enough announcements in a row to find it. If you have more than
  one device, this looked like announcements moving to the wrong device: the
  others were fine, because only the cancelled one was affected.

- **`media_player.play_media` with announce turned on failed outright in
  ea.1.** A rename in that release missed this second announcement path, so
  every call raised an internal error and nothing played.
  `assist_satellite.announce` was unaffected.

An announcement now also tells Home Assistant whether the audio actually
reached the speaker, rather than always reporting success.

## 2.20.1-ea.1 — Early Access

- **Talking over a response now works.** Saying the wake word while EchoMuse
  was answering did stop it — and then nothing happened. Whatever you said
  next was never heard: the interrupting turn ended a few milliseconds after
  it began, before any audio was captured, so you had to wait and start again.
  Home Assistant runs one voice pipeline at a time per device, and EchoMuse
  was starting a second without telling it to stop the first; the old
  pipeline's ending then arrived and closed the new turn. Fixed for both
  cases — interrupting while it is thinking, and while it is speaking.

  Note that interrupting is still a one-way door. If you say the wake word and
  then stay quiet, the original answer is gone rather than resumed.

- **Announcements now finish before Home Assistant is told they have.** The
  `assist_satellite.announce` service returned the moment the request
  arrived rather than when the audio stopped. An automation that plays two
  announcements in a row could have them talk over each other on the device,
  and the satellite dropped out of its "responding" state early. It now waits
  for playback, and says whether the audio actually reached the speaker.

## 2.20.0-ea.6 — Early Access

An Early Access build on top of 2.20.0. The 2.20.0 notes below are the
release this builds on — you already have them if you were running an
earlier Early Access build.

- **Installing wake word models on a device works again.** Sending a wake
  word model to an Echo failed with an internal error, every time. If you
  changed a device's wake word to one it had not been given during setup, it
  simply stopped responding — it had no model to listen with, and nothing
  said so. Fixed, with a test so it cannot come back quietly.

## 2.20.0

Everything since 2.19.0. Two changes need a moment of your attention — the
wake word name and the volume range — and both are called out below.

### Adding a device in Home Assistant now works

Adding an EchoMuse device opened a dialog asking you to say the wake word,
and it never advanced: the ring lit, the device answered, and **Skip** was
the only way on. Home Assistant listens for the *name* of the wake word that
fired and the controller never sent one. Every ordinary voice turn already
worked, which is why this went unnoticed for so long — the setup dialog is
the only thing that reads it.

Two follow-on fixes came out of the same flow. The device now stops
listening the moment Home Assistant is finished, instead of holding the
microphone until a timeout — which is what made the dialog's second prompt
land on a device still busy with the first, and what caused the occasional
"device not found, press Retry". And the ring holds briefly so you can see
it heard you, rather than flashing for a tenth of a second.

### ⚠️ Your wake word may need selecting again

The wake word reported to Home Assistant loses its version suffix: **"hey
jarvis v0.1" becomes "hey jarvis"**. The `_v0.1` is an openWakeWord filename
convention that was never meant to be read by a person, and it had been
reaching Home Assistant's own device registry.

Home Assistant restores a wake word choice **by name**, so after updating, a
device may show none selected. Set it again under Settings → Devices &
Services. One dropdown, once per device.

### ⚠️ Volume distorted above about three-quarters, and no longer does

EchoMuse was driving the codec's digital volume past the point where it can
only clip — measured at **65% distortion three button presses above the
midpoint, and 89% at the maximum**, with the output no longer getting any
louder. Stock Alexa never touches that control. This is the substance of
every report that EchoMuse sounded worse than stock when turned up. Found
and measured by @kdkavanagh.

Two things you will notice:

- **The volume percentage in Home Assistant will read higher** for a device
  sitting at the same physical level, because the scale no longer includes a
  stretch that only distorted. Nothing got louder or quieter. **If you have
  an automation with a volume threshold in it, check that threshold.**
- **The top of the range is quieter than it was.** What used to be above it
  was a square wave, so this is the fix rather than a regression — but if
  you regularly ran a device near maximum you will hear it. Cleaner, and not
  as loud.

The physical buttons now step about 4dB per press across the audible range,
instead of spending presses near the bottom of a scale where nothing is
audible — silencing a device is the mute button's job. The volume ring spans
that same range, so a press always moves it.

### Home Assistant add-on

- **Leaving "Server IP" empty now detects this host's LAN address.** The old
  fallback was a hardcoded address, so a fresh install with the field blank
  advertised it to every device over mDNS: the controller ran perfectly and
  no device could reach it, with nothing reporting an error anywhere. If you
  set the field by hand to work around that, you can clear it.
- **No separate dashboard login under Home Assistant.** HA has already
  authenticated you, so the panel signs you in as your HA user and the
  first-run setup token is gone. The first person through becomes admin;
  everyone after is read-only until promoted. There is no Sign out on an HA
  session — sign out of Home Assistant instead.
- **Recordings and transcripts are admin-only.** Saved utterances are
  recognisable speech from inside your home, and every household HA user can
  reach the panel, so read-only accounts no longer see the audio player or
  the transcript text. Enforced on the server, not hidden in the page.
- **A Debug logging option.** The controller could always do this, but only
  if you ran it as a container and knew the environment variable. Leave it
  off unless you are chasing something; it is verbose.
- **An Early Access channel**, installed as a separate add-on for anyone who
  wants the next release before it is general. It has its own storage, so
  switching channels is a migration rather than a toggle — see its
  documentation before installing.
- The provisioning wizard's WebUSB error now names the exact origin the
  browser needs allowed, instead of suggesting an address the add-on refuses.

### Elsewhere

- **Entity names no longer repeat the device name.** Home Assistant already
  puts the device name in front of every entity and we were adding it again,
  so a sensor read "Kitchen Voice Assistant Kitchen Ambient Light". Only the
  displayed name changes: entity IDs stay as they are, so automations keep
  working, and an entity you renamed yourself keeps your name.
- **Greyed-out switches no longer do the opposite of what they show.** A
  disabled toggle could still be clicked, and stored the inverted value.
  Thanks to @kdkavanagh.
- Roles can be changed via `PATCH /api/users/{id}`; the last admin cannot be
  demoted.
- A voice turn that Home Assistant ends before it starts listening is no
  longer recorded as "no speech" — it was blaming the speaker for something
  at the other end, in a figure the activity statistics report.
### Early Access prereleases

This release was published to the Early Access channel first, as
`2.20.0-ea.1` through `2.20.0-ea.5`. Each carried a subset of the above;
`2.20.0-ea.5` is the same set of changes as this release. Nothing further is
needed if you were running one of them.


## 2.19.0

- **EchoMuse can be installed as a Home Assistant add-on** rather than run
  with docker compose by hand. The dashboard appears as a sidebar panel
  through ingress, so it is reachable wherever Home Assistant is without
  exposing another port. Thanks to @natecj for building it, and @Pinball3D
  whose earlier attempt worked out the approach.
- Existing docker compose installs are unaffected.
- **Six shipped defaults corrected — new installs only.** Wake threshold
  0.3 → 0.5, beamforming, echo cancellation and barge-in on by default,
  barge-in threshold 0.10 → 0.05. Stored configuration always wins over a
  shipped default, so an existing controller keeps every value it has.

## 1.0.1

- Initial Home Assistant Supervisor add-on packaging: install and run the
  controller from Settings → Add-ons instead of hand-run docker-compose.
- Ingress support for the dashboard (no separate port to expose).
- Add-on config UI labels, icon, and logo.
