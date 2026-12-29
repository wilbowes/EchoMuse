# Glossary

What the words in this manual mean, in alphabetical order.

#### Action button

The button on top of the Echo with a dot on it. Tap it to talk without the wake
word. You can also have it do something else in Home Assistant.

#### Activity

The tab on an Echo's card that lists what was said to it and how it went.

#### Admin

A dashboard user who can change settings and approve Echoes.

#### Announcement

A spoken message that Home Assistant sends to an Echo, such as "The washing
is done".

#### Arbitration window

A short length of time. If several Echoes hear you within it, only one answers.

#### Barge-in

Saying the wake word while the Echo is speaking, to interrupt it.

#### Bluetooth proxy

An option that lets an Echo pass on what nearby Bluetooth devices broadcast, so
Home Assistant can hear them from more rooms.

#### Broadcast

To send a spoken message to all your other Echoes, by asking one of them.

#### Card

The window that opens when you select an Echo in the dashboard.
[Echo Device Card](device-card.md) explains everything on it.

#### Controller

The program that manages your Echoes and connects them to Home Assistant. It
runs on the same computer as Home Assistant, or on another one that's always on.

#### Dashboard

The EchoMuse web page, where you add Echoes and change their settings.

#### Duck

To turn music down while the Echo listens or speaks, then bring it back up.

#### Echo

The Amazon device itself. This manual names the model only when models differ.

#### EchoMuse

This project: the software that turns an old Echo into a voice assistant for
Home Assistant. It has two halves, the controller and the software on each Echo.

#### EchoMuse app

The easiest way to install the controller, with a few clicks in Home Assistant's
own app store. Home Assistant used to call its apps add-ons.

#### emOS

The small Linux system we build to replace Amazon's on the Echo. The setup
wizard installs it.

#### FireOS

Amazon's own system for the Echo. Echoes set up with older versions of EchoMuse
may still run it.

#### Firmware

The EchoMuse program that runs on the Echo. Firmware and emOS are separate, and
each has its own updates.

#### Fleet

All your Echoes together. A fleet setting applies to every Echo that doesn't
have its own.

#### Home Assistant

The free smart-home program that EchoMuse works with. It runs on a computer in
your home, controls your lights and other devices, and answers what you ask.

#### Link

The connection between an Echo and the controller, over your WiFi.

#### Music Assistant

A separate app that brings your music services and files together and plays
them on your speakers.

#### Mute

To turn off the Echo's microphones with its mute button. The mute on the Echo's
media player in Home Assistant silences the speaker instead.

#### Pairing

Introducing two things so that they trust each other. An Echo is paired with your
controller, and can also be paired with Music Assistant.

#### Reply

What the Echo says back to you.

#### Ring

The circle of lights on top of the Echo.

#### Scene

A set of colours for the ring.

#### Scope

Whether a group of settings applies to all your Echoes or just one.

#### Sendspin

A way for Music Assistant to play straight to an Echo, in time with other
speakers.

#### Sensitivity

How easily an Echo wakes. With higher sensitivity it hears you more often, but
also wakes by mistake more often.

#### Speech-to-text

The part of Home Assistant that turns what you said into text. You choose which
one to use in Home Assistant.

#### Support bundle

A file of logs and settings that helps us find a fault. It leaves out what you
said. [What's in it](support-bundle.md) has the full list.

#### Text-to-speech

The part of Home Assistant that turns the reply into a voice.

#### Unlock

To let an Echo run something other than Amazon's software. You do this before
installing EchoMuse, with a separate tool called firebreak.

#### Version number

The year, the month and a count: 2027.1.0 is the January 2027 release, and
2027.1.1 is the first fix to it. A version ending in `-ea` and a number is Early
Access. The EchoMuse app, the firmware and emOS each keep their number until
they change, so the three can differ. Versions before 2027 look like 2.29.0. The
numbers look like Home Assistant's, but the two aren't linked.

#### Wake word

The phrase that makes an Echo start listening, such as "Hey Jarvis".

#### Your assistant

Whatever answers you in Home Assistant, whose own screens call it Assist, and
call each setup of it a pipeline.
