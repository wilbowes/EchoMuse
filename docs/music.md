# Music and speakers

You can play music to an Echo from Home Assistant, or from Music Assistant, a
separate app that brings your music services and files together. This page covers
both, along with volume, the 3.5 mm socket and playing to several Echoes at once.

You need an Echo that's already set up and working in Home Assistant. Its player
there is named after the Echo, so the player for an Echo called Kitchen is
**Kitchen Voice Assistant**.

| I want to… | Go to |
|---|---|
| Play music on one Echo | [Play something](#play-something-from-home-assistant) |
| Play the same music in several rooms | [Several Echoes](#play-on-several-echoes-together) |
| Be heard over the music | [Talk while music plays](#talk-while-music-is-playing) |
| Use my own speakers | [Connect a bigger speaker](#connect-a-bigger-speaker) |

## Play something from Home Assistant

1. In Home Assistant, open **Media** from the sidebar.
2. At the bottom of the page, choose the Echo as the player, such as **Kitchen
   Voice Assistant**.
3. Pick something to play, such as a radio station.

   **You should hear** it from the Echo within a few seconds.

You can pause, resume, stop and change the volume from the Echo's media player
in Home Assistant. When you resume, music carries on from about where it
stopped, and live radio from what's being broadcast now.

If the Echo loses its connection, its ring pulses orange and the music stops.
Start it again once the orange has gone.

**Can you ask for music by voice?** That depends on your assistant, which is
whatever answers you in Home Assistant, and on what it can play. If "Hey
Jarvis, pause the music" doesn't work, pause it from the media player. If you
can't open Home Assistant, turn the music down with **−** on the Echo.

## Use Music Assistant

Music Assistant also gives you a queue and a skip button. It can play to an Echo
in two ways:

- **Through Home Assistant.** Music Assistant uses the Echo's Home Assistant
  media player. This is fine for playing to one Echo at a time.
- **With Sendspin.** Music Assistant plays straight to the Echo. Use this to play
  on several Echoes in time with each other.

## Play on several Echoes together

Music Assistant can play the same music on several Echoes at once, in time with
each other. Each Echo has to be set up for this once. If yours haven't been,
start with [First-time setup](#first-time-setup-for-several-echoes).

1. Open Music Assistant. If it runs as part of Home Assistant, it's usually in
   the menu on the left.
2. Find the list of players and choose one Echo, such as Kitchen. If Kitchen is
   listed twice, choose the one that isn't marked as coming from Home Assistant.
3. Add the other Echoes to it as a group.
4. Play something.

   **You should hear** the same music from every Echo, in time.

While Echoes play as a group:

- **Pause, skip and stop in Music Assistant.** In Home Assistant, the Echo's
  player shows as idle, and its controls don't affect the group.
- **If you play something else to one Echo, it leaves the group.** Add it again
  in Music Assistant.
- **If an Echo loses its connection, it stops and leaves the group.** Once its
  ring stops pulsing orange, add it to the group again.

### First-time setup for several Echoes

This part is for whoever looks after your Echoes. You need to be an admin in the
EchoMuse dashboard and to have **Music Assistant 2.10.7 or later**, because older
versions can't connect to an Echo with current firmware.

These steps turn on Sendspin, the part of EchoMuse that lets Music Assistant play
straight to an Echo. Follow them for each Echo:

1. In the dashboard, open the Echo's card and select the **Config** tab.
2. Find the **07 Sendspin** section. If it's dimmed, set its
   [scope](device-card.md#scope-fleet-or-device) to **Device**, so that you can
   change the section for this Echo.
3. Turn on **Sendspin player**.
4. Select **Push config**.

   **You should see** the Echo appear in Music Assistant's list of players
   within a few seconds.

5. Back in the dashboard, select **Show pairing token**, then **Copy**. The
   token works like a password, so don't share it.
6. In Music Assistant, open the Echo's player and pair it using the token.

You may now see each Echo twice in Music Assistant: once for Sendspin and once
for Home Assistant. Hide the Home Assistant one, so nobody chooses it by
mistake.

[Sendspin settings](configuration.md#07--sendspin) covers the other options.

## Talk while music is playing

Say "Hey Jarvis" as usual. The music gets quieter as soon as the Echo hears you,
keeps playing softly while you talk, and comes back up when the reply ends. It also gets quieter for a ringing timer
or an announcement.

In a Sendspin group, only the Echo you're talking to gets quieter.

If you ask for new music, it starts after the Echo has finished replying.

**If the Echo doesn't hear you over the music,** press **−** on the Echo a few
times and try again, or tap the action button, the one with a dot on it. The
Echo filters its own music out of what its microphones pick up, but loud music
can still drown you out.

**If the music is too loud behind the reply,** change the
[Duck depth](configuration.md#duck-depth) setting, which controls how far the
music drops.

## Change the volume

Use the **+** and **−** buttons on the Echo, or the volume slider on its media
player in Home Assistant. If the Echo plays through Sendspin, you can also use
the slider in Music Assistant.

They all change the same volume, which covers music, replies, announcements and
timers. The Echo remembers it after a restart. To make replies louder than the
music, change the [Response level](configuration.md#response-level) setting.

The buttons on the Echo never turn it completely silent. Setting the volume to
0% in Home Assistant does silence it, and then you won't hear timers either.

If you muted the speaker in Home Assistant, changing the volume there turns the
sound back on. The mute button on the Echo is only for the microphones, and
doesn't silence music.

## Connect a bigger speaker

The Echo has a 3.5 mm socket, the size of a small headphone plug, next to where
the power cable goes in. What you need depends on what you're connecting:

- **Headphones, or speakers with their own power**: a cable with a 3.5 mm plug
  on both ends, or the plug the headphones already have.
- **A stereo or amplifier**: a cable with a 3.5 mm plug on one end and two round
  plugs, usually red and white, on the other. Plug those into an input marked
  AUX.
- **Speakers with bare wires**: an amplifier in between.

**With a cable plugged in, everything comes out of the connected speaker,**
including replies, timers and announcements. If that speaker is off, you won't
hear any of them.

1. Turn the Echo's volume down, so the first sound isn't a shock.
2. Connect the cable to the Echo and to your speaker or stereo.
3. Play something, then turn the volume up slowly.

   **You should hear** the music from the connected speaker. The Echo's own
   speaker goes quiet.

Leave some space between the speaker and the Echo, because a loud speaker close
by makes it harder for the Echo to hear you. To use the Echo's own speaker again,
unplug the cable from the Echo.

We've confirmed the socket works on the Echo Dot 2nd gen and the Echo Dot
3rd gen. We haven't tested it on the Echo 2nd gen, the tall one.

## What it can't do

- **Bluetooth.** The Echo can't play to a Bluetooth speaker, and your phone can't
  use the Echo as one.
- **Stereo from one Echo.** Each Echo plays a single channel, so the 3.5 mm
  socket carries the same sound on the left and the right.
- **Replies in one place and music in another.** With a cable plugged in, both
  go to the connected speaker.
- **Pausing or skipping with the buttons.** Tapping the action button starts a
  request. A Home Assistant automation can pause music when you hold the
  button, or [when you tap it](configuration.md#make-the-tap-an-event-instead),
  but then a tap no longer starts a request.
- **Casting straight from a music app.** The Echo doesn't appear as a speaker
  in the Spotify app, in AirPlay or in Google Cast. Play through Home Assistant
  or Music Assistant instead.

## Where next

- [Talk to your Echo](talking.md): interrupting, timers and announcements.
- [Make one Echo quieter or louder](fixing-problems.md#make-one-echo-quieter-or-louder):
  when one room doesn't match the others.
- [Playback settings](configuration.md#01--playback): the equalizer and other
  sound settings.
