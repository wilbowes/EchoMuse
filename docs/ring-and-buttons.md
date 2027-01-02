# The ring and the buttons

This page is for anyone who lives with an Echo. The ring is the circle of lights
on top of it. Here you'll find what each pattern means, what to do about it, and
what each button does. A few fixes need the person who set up your Echoes, and
the page says when.

## What you see, and what to do

<img src="images/ring/patterns.svg" width="720" alt="Twelve ring patterns: listening, working on it, speaking, muted, volume, timer, can't connect, needs pairing again, starting up, joining the WiFi, connected, and ready for new WiFi">

In the pictures, circles in the middle mean the lights are pulsing, and an arrow
shows which way the light is moving.

**If your Echo's colours have been changed,** go by the pattern. Only the green
ones change.

| The ring shows | It means | What to do |
|---|---|---|
| Nothing | Ready and waiting, or not plugged in | Nothing |
| Solid green | [Listening](#green-its-listening-or-answering) | Speak |
| Green light running round | [Working on it](#green-its-listening-or-answering) | Wait |
| Green, moving with the voice | [Speaking](#green-its-listening-or-answering) | Listen |
| One slow green pulse | [It didn't hear you say anything](#how-it-finishes) | Try again |
| Several quick green blinks | [Something went wrong](#how-it-finishes) | Try once more |
| All green for a second, then dark | [Finished, with nothing to say](#how-it-finishes) | Nothing |
| Two orange pulses, then dark | [Home Assistant isn't connected](#how-it-finishes) | Wait a few minutes |
| Solid red, all the way round | [Muted](#red-its-muted) | Press the mute button |
| Part of the ring in blue-green | [Volume level](#blue-green-the-volume) | Nothing |
| Fast yellow-orange pulse, and an alarm | [A timer is ringing](#an-alarm-and-a-fast-pulse-a-timer) | Tap the action button |
| Slow orange pulse that doesn't stop | [Can't connect](#slow-orange-it-cant-connect) | Wait ten minutes |
| Orange lights taking turns | [Needs pairing again](#orange-lights-taking-turns) | Ask whoever set it up |
| Slow blue pulse, all the way round | [Ready for new WiFi](#blue-after-you-hold-the-button-new-wifi) | Open the Home Assistant app |
| Two blue lights running round | [Taking new WiFi](#blue-after-you-hold-the-button-new-wifi) | Wait |
| Blue, moving or filling up | [Starting up](#blue-its-starting-up) | Wait, and don't unplug it |
| Blue, with the two bottom lights pulsing | [Joining the WiFi](#blue-its-starting-up) | Wait two minutes |
| One red light, not moving (rare) | [Didn't start](#if-it-gets-stuck) | Ask whoever set it up |
| Solid orange, all the way round (rare) | [About to restart](#if-the-ring-turns-solid-orange) | Wait, and don't unplug it |
| Slow white pulse | [Waiting for approval](#white-or-violet-someone-is-setting-it-up) | Ask whoever set it up |
| Violet pulse | [Someone is finding this Echo](#white-or-violet-someone-is-setting-it-up) | Nothing |
| Dim red and green, moving slowly | [Festive mode](#festive-mode) | Nothing |

## Green: it's listening or answering

Green covers a whole request, from the wake word to the end of the reply:

- **Solid green**: the Echo is listening, so speak now. One part of the ring may
  be brighter, to show the direction it's hearing you from. If no part is, the
  Echo couldn't tell, but it still heard you.
- **A green light running round**: it's working on your request.
- **Green that moves with the voice**: it's replying, or speaking an
  announcement.

Whoever looks after your Echoes can replace the green with another set of
colours, called a scene. The patterns stay the same.
[Ring settings](configuration.md#04--ring) lists the scenes.

### How it finishes

When a reply ends normally, the ring goes dark. If something else happened, you
see a short signal first:

- **One slow pulse**: the Echo was listening, but didn't hear you say anything.
- **Several quick blinks**: something went wrong and there's no reply.
- **All lit for about a second, then dark**: your assistant, which is whatever
  answers you in Home Assistant, finished but had nothing to say.
- **Two orange pulses**: the Echo heard you, but Home Assistant isn't connected
  to it, so nothing could answer.

[When it doesn't answer](talking.md#when-it-doesnt-answer) says what to do about
each one.

## Red: it's muted

A solid red ring means the microphones are off, so nobody is being heard or
recorded. Press the [mute button](#mute-the-microphones) to turn them back on.

Even when it isn't muted, the Echo keeps what it hears to itself until you say
the wake word, unless someone has changed that setting.
[Is it recording?](fixing-problems.md#is-it-recording) shows how to check.

One scene, **Malevolent**, uses a dark crimson for listening. If you're not sure
whether your Echo is muted, say the wake word. A muted Echo doesn't react.

## Blue-green: the volume

When you press a volume button, part of the ring lights up blue-green for about
two seconds. The louder the Echo is, the more of the ring lights up.

Changing the volume from Home Assistant doesn't light the ring, unless someone
has turned on the [Remote volume arc](configuration.md#remote-volume-arc)
setting.

## An alarm and a fast pulse: a timer

A timer has finished. Tap the action button, or say "Hey Jarvis, stop".
[Stop a ringing timer](talking.md#stop-a-ringing-timer) has the other ways.

A muted Echo still sounds the alarm, but its ring stays red. The action button
still stops it.

## Slow orange: it can't connect

The Echo itself is fine, but it can't reach the controller, the program in your
home that links your Echoes to Home Assistant. Until the Echo connects, it can't
answer you, and only its mute button does anything.

**Wait ten minutes first.** This is normal when the Echo has just started, or
when Home Assistant is restarting or being updated. The Echo keeps trying, and
the orange stops by itself when it connects.

If it's still pulsing orange after that, look at your other Echoes:

- **They're all orange.** Check that your WiFi is working. If it is, ask whoever
  set them up to check that Home Assistant and EchoMuse are running.
- **Only this one is orange.** Ask whoever set it up whether they're updating
  it, and if so, wait for them to finish. Otherwise, unplug the Echo, wait a few
  seconds and plug it back in. If it goes orange again,
  [check its WiFi](fixing-problems.md#fix-a-weak-or-lossy-wifi-link).

> [!CAUTION]
> Only unplug the Echo like this when the orange is **pulsing slowly**. If the
> ring is blue, or solid orange all the way round, leave the Echo plugged in and
> see [Blue: it's starting up](#blue-its-starting-up).

- **Its WiFi has changed.** If you moved house, or changed the network's name
  or password, [give it new WiFi from your
  phone](fixing-problems.md#give-an-echo-new-wifi-from-your-phone).

### Orange lights taking turns

If half the lights fade up while the other half fade down, the Echo needs to be
paired with the controller again. This can happen after EchoMuse has been
reinstalled or moved, and it doesn't mean anything is wrong with the Echo.

Pairing takes two people, or one with a phone or laptop. Someone has to sign in
as an admin to the EchoMuse dashboard, the web page that manages your Echoes.

1. Hold the action button for seven seconds.

   **You should see** a short white flash.

2. In the dashboard, open this Echo's card and select **Approve pairing**
   within two minutes.

   **You should see** the orange lights stop.

[Pairing](device-card.md#pairing) has the details.

## White or violet: someone is setting it up

- **A slow white pulse**: the Echo is waiting for an admin to
  [approve it](quickstart.md#stage-6--approve-the-echo) in the dashboard. Every
  new Echo does this.
- **A violet pulse**: someone selected **Identify** in the dashboard to find out
  which Echo this is. It stops after 30 seconds. Until then, the ring shows
  nothing else, not even that the Echo is muted.

## Blue after you hold the button: new WiFi

When an Echo can't reach the controller, holding the action button for seven
seconds makes it ready to take new WiFi from your phone:

- **A slow blue pulse**: it's waiting for a phone. This lasts ten minutes.
- **The lights beside the action button pulse**: a phone has connected. Press
  the action button to let it in.
- **Two blue lights running round**: you've pressed the action button to let
  your phone in, or the Echo is joining the network.

[New WiFi from your phone](fixing-problems.md#give-an-echo-new-wifi-from-your-phone)
has the steps.

## Blue: it's starting up

An Echo usually takes about a minute to start. After you plug it in:

1. The ring fills with blue, clockwise from the bottom. For the first few seconds
   you may see a light running round a blue ring instead.
2. The two lights at the bottom pulse while the Echo joins your WiFi. This is
   usually the longest part. The rest of the ring empties from the top while
   it waits, and fills again when the Echo joins.
3. A burst of light runs up both sides of the ring, flashes white at the top and
   fades out. The Echo has joined your WiFi.

It may then pulse orange for a moment while it finds the controller.

When the ring stays dark, say "Hey Jarvis, what time is it?" to check that the
Echo is ready.

An Echo keeps its name and settings when you move it to another room. If your
home has more than one WiFi access point, the Echo looks for the best one each
time it starts.

> [!CAUTION]
> **Don't unplug an Echo while the ring is blue or solid orange.** Now and then,
> an Echo has to undo an update that went wrong, and it does that while the ring
> is blue. If the power goes off partway through, the Echo may not start again.

### If the ring turns solid orange

An update didn't work, so the Echo has just gone back to the earlier version of
its software. You haven't done anything wrong. After a couple of seconds the
Echo restarts by itself, the ring goes blue again, and it starts as usual. Give
it another few minutes, then tell whoever set it up that an update failed.

### If it gets stuck

- **The two bottom lights keep pulsing in a full blue ring.** The Echo
  doesn't know your WiFi's details, and waits like this until someone
  [adds them](quickstart.md#step-8-configure-wifi).
- **The ring empties over two minutes and then pulses orange.** The Echo
  can't join the WiFi. It keeps trying, so check that the WiFi is on. If the
  WiFi's name or password has changed,
  [give the Echo new WiFi from your phone](fixing-problems.md#give-an-echo-new-wifi-from-your-phone).
- **One light turns red partway round and stops, or a light keeps running round
  a blue ring for more than a minute.** Something on the Echo didn't start. Don't
  keep unplugging it and plugging it back in, because that can make it harder to
  repair. Ask whoever set it up to follow
  [the recovery steps](rooting.md#recovery).

If none of this helps, [ask for help](fixing-problems.md#get-help-with-a-problem).

This is how an Echo starts when it runs emOS, our own small system. An Echo that
still runs Amazon's FireOS may look different while it starts.

## Know what each button does

<img src="images/ring/buttons.svg" width="600" alt="An Echo from above: volume up at the top, the action button on the right, volume down at the bottom and mute on the left">

#### Action button (the dot)

- **Tap** to talk without the wake word.
- **Tap while it's listening, working or replying** to cancel. A tap won't stop
  [an announcement](talking.md#hear-an-announcement).
- **Tap while a timer rings** to stop the alarm.
- **Hold for about a second** to run a Home Assistant automation. If nobody has
  set one up for the button, nothing happens.
- **Hold for seven seconds** when the Echo can't reach the controller. It then
  asks to be paired, or takes
  [new WiFi from your phone](fixing-problems.md#give-an-echo-new-wifi-from-your-phone).
  At any other time, this is the same as any other hold.

A tap can [run an automation too](configuration.md#make-the-tap-an-event-instead),
but then it no longer starts a request.

#### Volume buttons (+ and −)

Each press changes the volume by one small step, and there are 35 steps from
quietest to loudest. Holding the button down doesn't repeat the step, so for a
big change the Echo's volume slider in Home Assistant is quicker. The buttons
never turn the Echo completely silent.

If nothing is playing, you hear a short beep at the new volume. You can turn the
beep off with the **Volume button sound** setting, described under
[Volume](configuration.md#volume).

#### Mute button (the crossed-out microphone)

Press once to mute the microphones, and again to unmute them.

## Mute the microphones

Press the mute button.

**You should see** the ring turn solid red. On an Echo Dot, the mute button
lights up as well.

While the Echo is muted:

- **It can't hear anything.** The microphones are switched off inside the Echo,
  so the wake word doesn't work and no sound is sent anywhere.
- **Tapping the action button doesn't start a request,** though it still stops
  a ringing timer.
- **It can still make sound.** Music, announcements and timers all play. To
  make it quiet, turn the volume down.

Muting the Echo in the middle of a request or a reply cancels that request.

Only the button on the Echo can unmute it. Home Assistant can see that the Echo
is muted, but can't change that. The Echo stays muted if you unplug it or update
it.

The mute control on the Echo's media player in Home Assistant is different: it
silences the speaker and leaves the microphones on.

On an Echo that still runs FireOS, the light in the mute button can go out while
the Echo is muted. Go by the ring: if it's solid red, the Echo is muted.

To stop an Echo listening at certain hours, see
[Quiet hours](fixing-problems.md#quiet-hours-stop-an-echo-listening-overnight).

## Festive mode

Festive mode fills the ring with dim red and green lights that move slowly
round while the Echo is idle. It's off unless an admin turns it on:

1. In the dashboard, open **Settings**, then select the **Config** tab.
2. Find the **04 Ring** section and turn on **Festive mode**.
3. Select **Save & push to fleet**. The fleet is all your Echoes.

To change only one Echo, use the same section on that Echo's own **Config** tab.
[Scope](device-card.md#scope-fleet-or-device) explains how.

You can still tell when the Echo is muted, because the whole ring turns bright
red and doesn't move.

## Where next

- [Talk to your Echo](talking.md): asking, interrupting and timers.
- [Is it recording?](fixing-problems.md#is-it-recording): when sound leaves the
  Echo, and where it goes.
- [Ring settings](configuration.md#04--ring): change the colours.
