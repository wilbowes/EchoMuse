# Talk to your Echo

This page is for anyone who lives with an Echo. It covers asking for things,
interrupting a reply, and using timers and announcements. All you need is an
Echo that's already set up.

The wake word is the phrase that makes the Echo start listening. The examples
use **"Hey Jarvis"**, which a new Echo starts with. If someone in your home
chose a different one, say that instead.

| I want to… | Go to |
|---|---|
| Ask for something | [Ask for something](#ask-for-something) |
| Talk without the wake word | [Use the button](#use-the-button-instead-of-the-wake-word) |
| Answer a question it asked me | [Answer a question](#answer-when-it-asks-you-a-question) |
| Stop it talking | [Stop it talking](#stop-it-talking) |
| Set or silence a timer | [Use a timer](#use-a-timer) |
| Say something on every Echo | [Broadcast a message](#broadcast-a-message) |
| Find out why it didn't answer | [It doesn't answer](#when-it-doesnt-answer) |
| Stop two Echoes answering | [Two Echoes](#when-two-echoes-hear-you) |

## Ask for something

1. Say **"Hey Jarvis"**.

   **You should see** the ring, which is the circle of lights on top of the
   Echo, turn solid green.

2. Ask for what you want in the same breath, or straight afterwards. For
   example: "Hey Jarvis, what time is it?"

   **You should see** a green light run round the ring while the Echo works on
   your request. Then the ring pulses in time with the voice as it replies.

The Echo knows you've finished when you stop speaking. If you say nothing after
the wake word, it stops listening after about five seconds.

Your ring may use a colour other than green, because the colours can be
changed. [The ring and the buttons](ring-and-buttons.md) explains the rest.

**What can it answer?** That depends on your assistant, which is whatever
answers you in Home Assistant. The examples on this page work with its built-in
assistant. You could also try "turn on the kitchen lights".

## Use the button instead of the wake word

The action button is the one on top of the Echo with a dot on it. Use it when
the room is noisy, or when you'd rather not say the wake word.

1. Tap the action button and let go.

   **You should see** the ring turn solid green.

2. Ask for what you want, without saying "Hey Jarvis" first.

If the ring stays red, the Echo is muted. Press the mute button, the one with
the crossed-out microphone, then try again.

If a tap does something else in your home, such as switching on a lamp,
someone has changed what the button does.

## Answer when it asks you a question

Your assistant sometimes ends a reply with a question, such as "Which light?"
Home Assistant can also start a conversation with a question of its own.

Wait for the ring to turn solid green, then answer without the wake word.

If you don't answer, the ring gives one slow pulse after about five seconds
and goes dark. The Echo has then stopped listening, so say "Hey Jarvis" to
start again.

## Stop it talking

There are two quick ways to cut a reply short:

- **Tap the action button**, the one with a dot, on the Echo that's talking. The
  Echo goes quiet and the ring goes dark.
- **Say "Hey Jarvis".** The Echo stops talking and listens for a new request.
  You can ask in the same breath: "Hey Jarvis, turn off the lights". If you
  only wanted it to be quiet, say nothing more.

To hear the rest of the reply, you'll have to ask again.

If a tap doesn't stop it, you're probably hearing
[an announcement](#hear-an-announcement), which only the wake word stops.

Both ways also work while the Echo is still working on your request. A tap
stops the reply, but your assistant may already have the request. If you asked
for the lights to go off, they may still go off.

If saying the wake word doesn't interrupt the Echo, move closer or tap the
button. When the Echo is talking loudly, its own voice can drown yours out.

## Use a timer

Say "Hey Jarvis, set a timer for ten minutes". The timer rings on the Echo you
asked, so ask the one in the room where you'll be.

To cancel a timer before it rings, say "Hey Jarvis, cancel the timer".

### Stop a ringing timer

When a timer finishes, the Echo sounds an alarm and its ring pulses quickly,
or stays red if it's muted. You can stop the alarm in any of these ways:

- **Tap the action button on the Echo that's ringing.** This works even when
  the Echo is muted.
- **Say "Hey Jarvis, stop".** The alarm pauses when you say "Hey Jarvis",
  and stops for good when you say anything after it. If you say nothing more,
  the alarm starts again after about four seconds.
- **Speak to a different Echo.** If the timer is ringing in the Kitchen and
  you're in the Lounge, say "Hey Jarvis, stop" to the Lounge Echo. This stops
  every ringing timer in the house.

Tapping the button on any other Echo starts an ordinary request.

Until the alarm stops, anything you say after "Hey Jarvis" only stops the
alarm, whichever Echo you say it to. If you say "Hey Jarvis, turn on the
lights", the alarm stops and the lights stay as they were. Ask again once it's
quiet.

If nobody stops the alarm, it rings for 15 minutes and then gives up. It follows
the Echo's volume, so an Echo that's turned down low has a quiet alarm.

## Broadcast a message

Say "Hey Jarvis, broadcast dinner is ready". Home Assistant's own assistant
speaks your message on the other Echoes, and on any other voice devices it
knows about. The Echo you spoke to doesn't repeat it.

If your assistant doesn't understand "broadcast", someone can
[set up a message in Home Assistant](#for-whoever-set-it-up) instead.

### Hear an announcement

Home Assistant can also speak messages by itself, such as "The washing is
done". The ring moves with the voice, as it does for a reply, and any music gets
quieter until the message ends.

- **To cut it short,** say "Hey Jarvis". Tapping the action button won't stop
  it.
- **If the Echo is muted,** it still speaks announcements, because muting only
  turns off the microphones. It can't hear you, so turn it down with the **−**
  button, or press the mute button to unmute it and then say "Hey Jarvis".

To send a message to one room, or at a certain time, someone needs to
[set up an automation in Home Assistant](#for-whoever-set-it-up).

## When two Echoes hear you

Only one Echo should answer. The Echo that heard you loudest takes your
request, which is normally the nearest one. The others may light up for a
moment, then go dark.

The one exception is a ringing timer. The Echo that's ringing takes your
request, so that it hears you say "stop". If it's too far away to hear you,
any other Echo can stop it.

**If two Echoes both answer, or the wrong one does,** move closer to the one you
want, or tap its action button. If it keeps happening, tell whoever set up your
Echoes: there's a setting for it.

## When it doesn't answer

Look at the ring straight after you speak:

- **Solid red**: the Echo is muted. Press the mute button, the one with the
  crossed-out microphone.
- **No light at all**: the Echo didn't hear the wake word. Check that it's
  plugged in, and that you're using the right wake word for your home. Then move
  closer and try again, or tap the action button. If the button does nothing
  either, unplug the Echo, plug it back in and give it a couple of minutes. If
  the button works but the Echo keeps missing your voice, follow
  [It didn't hear me](fixing-problems.md#it-didnt-hear-me).
- **One slow pulse**: the Echo was listening but didn't hear you say anything.
  Try again, and speak soon after the wake word.
- **Pulsing as if it's talking, but with no sound**: the volume is very low.
  Press **+** a few times.
- **Several quick blinks**: something went wrong while your assistant was
  working. Try once more. If it keeps happening, tell whoever set
  up your Echoes.
- **Orange that keeps pulsing**: the Echo
  [can't connect](ring-and-buttons.md#slow-orange-it-cant-connect).
- **Two orange pulses, then dark**: Home Assistant isn't connected to this Echo.
  This is normal for a few minutes while Home Assistant restarts.
- **All lit for a second, then dark**: your assistant finished, but had nothing
  to say. It may still have done what you asked.

For any other pattern, see
[the full list](ring-and-buttons.md#what-you-see-and-what-to-do).

## For whoever set it up

You'll need Home Assistant or the EchoMuse dashboard for these.

#### Announce something in one room

1. In Home Assistant, add the action **Announce**
   (`assist_satellite.announce`) to an automation or a script.
2. Choose the Echo that should speak. An Echo named Kitchen appears as
   **Kitchen Voice Assistant**.
3. Type the message, then run the automation or script to test it.

   **You should hear** the Echo speak the message.

#### Settings that change what this page describes

- **The action button does something else:**
  [Make the tap an event instead](configuration.md#make-the-tap-an-event-instead).
- **The wake word doesn't interrupt a reply:** check that
  [Barge-in](configuration.md#barge-in) is on, as it is by default.
- **The wake word doesn't interrupt an announcement:** check that Barge-in is on
  and that [Wake word detection](configuration.md#wake-word-detection) is set to
  **On this Echo**. Both are the defaults.
- **Two Echoes both answer:** check that the
  [Arbitration window](configuration.md#arbitration-window) isn't set to 0. When
  several Echoes hear you within that length of time, only one answers.
- **Quick blinks keep happening:** ask your assistant the same thing by typing
  it into Assist in Home Assistant. If that fails too, the fault is in your
  assistant. If it works, look at the Echo's
  [Activity tab](device-card.md#activity).

## Where next

- [The ring and the buttons](ring-and-buttons.md): what every colour means,
  and how to mute an Echo.
- [Music and speakers](music.md): playing music, and talking over it.
- [Fixing common problems](fixing-problems.md): when it doesn't hear you, or
  wakes by itself.
