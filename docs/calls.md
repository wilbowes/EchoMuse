# Telephone calls

An Echo can ring like a phone and carry a two-way call. The call itself comes
from your own telephone system: EchoMuse gives Asterisk a way to use the Echo's
speaker and microphones as one end of a call, and Asterisk connects that end to
a SIP phone, a softphone app or another Echo.

Calls are off until you set a login for them. An install that never sets one is
unchanged: nothing can ring an Echo or open its microphone this way.

## What you need

- **Asterisk with `chan_websocket`**, on your own network. This was written and
  tested against Asterisk 22.12. EchoMuse does not register with a SIP provider
  and is not a SIP phone itself.
- **An Echo that has a microphone and a speaker.** It was tested on an Echo Dot
  2nd generation.

## Turn calls on

1. Choose a username and a long random password for your telephone system.
2. Give them to the controller. In the Home Assistant add-on, set **Call
   username** and **Call password** on the add-on's Configuration tab. In a
   container, set `EM_CALL_USERNAME` and `EM_CALL_PASSWORD`.
3. Restart the controller.

> [!WARNING]
> Whoever holds this login can ring an Echo. On a call the Echo places, they can
> also hear the room without anyone pressing a button, because Asterisk answers
> that kind of call by itself. Give the login only to your own telephone system.
> On the plain device port the login travels unencrypted, so keep Asterisk on
> the controller's machine or on a network you trust.

## Connect Asterisk

Asterisk reaches an Echo at `/call/<device ID>` on the controller's device
port. Declare that address once, in `websocket_client.conf`:

```ini
[echo-kitchen]
type=websocket_client
connection_type=per_call_config
uri=ws://192.0.2.10:8767/call/<device ID>
username=<call username>
password=<call password>
```

Then dial it like any other channel. For a call **to** the Echo, the `n` option
makes Asterisk wait for the Echo to answer:

```ini
exten => 101,1,Dial(WebSocket/echo-kitchen/c(slin16)f(json)nv(dir=in),45)
```

For a call **from** the Echo, originate the same channel with `v(dir=out)` and
without `n`, and send it to the extension that dials the other end:

```
channel originate WebSocket/echo-kitchen/c(slin16)f(json)v(dir=out) extension 201@phones
```

The audio format has to be `slin16`, and `f(json)` is required: the controller
reads Asterisk's control messages as JSON.

## At the Echo

| When | What the Echo does | The action button |
|---|---|---|
| A call arrives | Rings, and the ring pulses green | A tap answers. A hold declines |
| The Echo placed the call | Plays Asterisk's ringback, ring solid green | A tap hangs up |
| The call is connected | Ring solid green | A tap hangs up |

Asterisk can also answer a ringing Echo for you, by sending the DTMF digit `A`
to the Echo's channel. That is how a button in Home Assistant answers. The digit
does nothing once the call is connected, so the person on the phone cannot
steer the Echo from their keypad.

## What a call does to listening

A call is the third thing that opens an Echo's microphone without its wake
word, after the action button and a follow-up question. [Listening and
privacy](listening.md#calls) has the exact rules. In short:

- **While it rings, nothing leaves the Echo.** The microphone opens when the
  call is answered.
- **During the call the Echo streams continuously**, to the controller and on to
  Asterisk, and its status shows it streaming.
- **When the call ends, the Echo's own listening mode is put back.**
- **A muted Echo stays muted.** The call connects and the other end hears
  nothing.

## Limits

#### The other end can hear its own voice

An Echo Dot's speaker and microphones sit a few centimetres apart. The Echo
removes most of the caller's voice from what it sends back, and how much depends
on the volume: about 12 dB at volume 55% on a Dot 2, about 22 dB at 30%. A
comfortable two-way call needs more than that, so the controller runs a second
echo canceller on the Echo's microphone during a call. With it, the same Dot 2
at volume 55% removes about 24 dB. Some echo remains at high volume, so a
lower volume still helps. **Call echo filter** turns the second canceller off.

#### The Echo does one thing at a time

During a call the wake word and the action button do not start a voice turn,
and music is turned down, or paused on older firmware, until the call ends. A timer that finishes during a call
rings when the call ends, and one that is already ringing is silent for the
call and rings on after it. An Echo that is already in a voice turn or a call
refuses a new call, and Asterisk sees the channel hang up.

An announcement Home Assistant sends during a call is not played, and Home
Assistant is told so. A question it asks is listened for when the call ends. A
call that arrives while an announcement is playing waits up to five seconds for
it to finish before it rings.

#### An Echo that drops off ends the call

If the Echo loses its connection to the controller, the controller hangs the
call up as soon as it notices.
