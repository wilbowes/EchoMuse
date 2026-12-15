package board

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Hardware says where a board's parts are, by NAME (#541). The numbers the
// kernel hands out are enumeration order: event2 is the volume keys on
// biscuit and something else on every other board measured, and opening the
// wrong one succeeds and reads nothing.
//
// Each part also carries the number it has had on every unit of this board
// measured so far. It is used only when the name is not found, and says so in
// the log: a kernel build that names a part differently then behaves as the
// firmware always has, and tells us. A part with no fallback is not opened by
// number at all.
type Hardware struct {
	// Keys are the input devices the buttons arrive on, by the names
	// /proc/bus/input/devices gives them. What a key means is its code, not
	// the device it came from: biscuit splits action+mute from volume, the
	// Dot 3 splits action+volume from mute.
	Keys []Input
	// KeyCodes translates a key code the kernel sends to the one it means on
	// this board, nil for none: rook's mute button sends KEY_POWER. Applied
	// before anything reads the code, so a translated key is the button it
	// names everywhere downstream.
	KeyCodes map[uint16]uint16
	// LEDRing is the ring driver's i2c client, by its sysfs `name`.
	LEDRing I2C
	// RingLED0 is where the ring's LED 0 sits, in degrees clockwise from
	// 12 o'clock in the same frame as the microphones' angles; the other
	// eleven follow clockwise 30 degrees apart. It points the ring at a
	// talker.
	RingLED0 float64
	// MuteLEDGPIO is the sysfs GPIO number of the LED under the mute button,
	// "" when the board has none we may drive. The same number is a
	// different SoC pin on a board with another gpiochip base, so this is
	// never assumed for a board that has not stated it.
	MuteLEDGPIO string
	// Capture is the mic array's PCM and Playback the speaker's, by the id
	// /proc/asound/pcm lists. A Capture with no name is a board whose mics
	// the firmware cannot read yet: it runs without them, button-only.
	Capture  PCM
	Playback PCM
	// Mics is how Capture's frames are laid out and where each microphone
	// sits. Unused while Capture has no name.
	Mics MicArray
	// Loopback is a capture of the device's own playback that must be open
	// before Capture is, with its rate and channel count; no name when the
	// board has none. The Dot 3's amplifier loses its clock until reboot
	// when its microphones open first.
	Loopback     PCM
	LoopbackRate int
	LoopbackChs  int
	// MicMutes are the switches that silence the microphones in hardware,
	// written "1" on mute and "0" on unmute beside stopping the stream.
	MicMutes []string
	// Routes are the codec switches that must be closed for audio to flow,
	// and InputGains the mic input levels, written once before either PCM
	// opens (internal/bindings/codec).
	Routes     []Ctl
	InputGains []Ctl
	// LightSensors are the ambient light sensors the board may carry, in the
	// order to try them; empty means the board has none. More than one when
	// the part is second-sourced (#90).
	LightSensors []LightSensor
	// HCI is the Bluetooth controller's raw HCI character device, "" when
	// the board has none the firmware can drive. A node of the same name
	// can exist on a board whose driver behaves differently behind it, so
	// this is stated per board and never assumed.
	HCI string
	// HCIPollRead says HCI's driver returns 0 bytes from read() when no
	// packet is queued, blocking mode included, so the node is waited on
	// with poll(2) and a zero-byte read means "nothing yet". os.File
	// reports that read as EOF, which ended every session on the Dot 3 at
	// its first command. False for a driver that blocks in read(): there a
	// missing poll handler would call the node always readable, leave Read
	// blocked in read() holding its lock, and hold Close until the next HCI
	// event, which after the scan is disabled may never come.
	HCIPollRead bool
	// Speaker is what the playback path needs beyond the codec routes, amp
	// switch and jack table every board shares.
	Speaker Speaker
}

// Speaker is a board's playback path where it differs between boards.
type Speaker struct {
	// AmpSwitch turns the speaker amplifier on, "" when the board has none
	// to switch.
	AmpSwitch string
	// Volume is the hardware volume the speaker sits at unity on while
	// audio is live (the user's level is applied in software), and mutes
	// with around stream and amp changes.
	Volume Volume
	// Jack is what each plug position writes; the speaker reconciles the
	// same controls against Android's HAL rewriting them.
	Jack Jack
	// AmpMute is a mixer switch that silences the amplifier while On. The
	// codec driver sets it at every stream open and close, so the speaker
	// releases it once its stream runs. "" when the board has none: biscuit
	// has a control of the same name that drives nothing.
	AmpMute string
	// Filter is the codec's DSP filter, loaded from the device's own audio
	// config. Nil when the board needs none.
	Filter *CodecFilter
	// Setup is written once, before the stream opens.
	Setup []Ctl
	// BassGuard is the band the bass guard protects on this driver.
	BassGuard BassBand
	// Voicing is nil until the board's driver has been measured.
	Voicing *Voicing
}

// Volume is a hardware volume control and its silent and 0dB values.
type Volume struct {
	Control     string
	Mute, Unity string
}

// Jack is the mixer writes for a plug going in and coming out, in order. The
// speaker's amplifier goes off first on Insert and on last on Remove, so
// nothing is switched under a playing speaker.
type Jack struct {
	Insert, Remove []Ctl
}

// CodecFilter is a byte control whose values are read from the audio HAL's
// XML config on the device's own /system, never compiled in: FireOS's HAL
// loads it, emOS has none, and the codec resets to all zeros, which is
// silence (#535).
type CodecFilter struct {
	Control string // the byte control
	Bytes   int    // its size
	File    string // the HAL's config
	// Speaker and Jack are the paths whose "turnon" carries the filter for
	// each output. Jack "" keeps the speaker's filter with a plug in.
	Speaker, Jack string
}

// Ctl is one mixer write, by control name.
type Ctl struct {
	Name   string
	Values []string
}

// BassBand is band 1 of the stock MBCL.cfg on a board's own driver: what it
// removes, and from what level.
type BassBand struct {
	CrossoverHz float64
	ThresholdDb float64
}

// LightSensor is an ambient light sensor, found by its sysfs `name` on a bus.
type LightSensor struct {
	Driver string // the device's sysfs `name`
	Attr   string // the attribute, in the device's directory, that reads lux
	Bus    string // BusI2C or BusIIO
}

// Buses a light sensor is enumerated on.
const (
	BusI2C = "i2c" // /sys/bus/i2c/devices
	BusIIO = "iio" // /sys/bus/iio/devices
)

// Input is an evdev device.
type Input struct {
	Name     string // exact device name
	Fallback string // /dev/input/eventN, "" for none
}

// I2C is an i2c client.
type I2C struct {
	Driver   string // the client's sysfs `name`
	Fallback string // sysfs directory, "" for none
}

// PCM is an ALSA PCM device.
type PCM struct {
	Name     string   // stream name: the id up to the DAI name
	Fallback *PCMAddr // nil for none
}

// PCMAddr is a PCM's card and device number.
type PCMAddr struct{ Card, Device int }

// SampleFormat is how a capture frame's samples are stored. Both carry 24
// bits: S32LE holds them in the top three bytes of four.
type SampleFormat int

const (
	S24LE3 SampleFormat = iota // three bytes, little-endian
	S32LE                      // four bytes, little-endian, 24 valid bits
)

// Bytes is one sample's size.
func (f SampleFormat) Bytes() int {
	if f == S32LE {
		return 4
	}
	return 3
}

// MicArray is a capture frame's layout and the microphones in it.
//
// The microphones are channels 0 to NumMics-1 of every frame, so the
// canceller can keep one filter per microphone indexed by channel; anything
// after them is not a microphone (biscuit's loopback).
type MicArray struct {
	// Channels is the number of channels in each frame.
	Channels int
	Format   SampleFormat
	// Perimeter are the edge microphones in steering order, each with its
	// angle in degrees clockwise from 12 o'clock.
	Perimeter []Mic
	// Centre is the centre microphone's channel, the one the wake word
	// listens on by default; -1 when the board has none.
	Centre int
	// EchoRef is a channel carrying the device's own playback in the same
	// frame as the microphones, -1 when there is none.
	EchoRef int
	// EchoRefSide is which of the playback's two channels EchoRef loops
	// back: 0 left (the zero value), 1 right. The AEC's de-aliasing matches
	// the reference against that channel of the output, which only matters
	// once the two differ (stereo over the jack, #273).
	EchoRefSide int
	// AECHeadroomDb is how far under micGainDb the microphones are extracted
	// while the canceller is armed, given back after it, so the echo of loud
	// playback does not clip the S16 extraction (clipping is distortion no
	// canceller removes). 0 is the default 6dB.
	AECHeadroomDb float64
	// AECFrame is the echo canceller's frame in samples at 16kHz; it must
	// divide the 1280-sample wake chunk (160, 320, 640 or 1280). 0 is the
	// default 1280: with the 80ms hardware tail the filter is then one block,
	// speex's cheapest shape, which loses nothing on a Dot 2 (98.6% of its
	// echo arrives within 16ms). A board whose echo needs a finer split sets
	// a smaller one, measured on that board.
	AECFrame int
	// ReplyTaps is how many other microphones are scored for the wake word
	// while a reply plays, beside the one the wake stream scores. The talker
	// may be on any side, and one microphone facing away caught 4-6 of 9-11
	// barge-ins at 3 m where the best of the rest caught nearly all (41C8 and
	// 15LE, 2026-11-20). Each costs a wake scorer (~20% of a core) during
	// replies only. 0: the wake stream alone.
	ReplyTaps int
}

// Mic is a microphone's channel and its angle.
type Mic struct {
	Ch    int
	Angle float64
}

// NumMics is how many channels of each frame are microphones.
func (a MicArray) NumMics() int {
	n := len(a.Perimeter)
	if a.Centre >= 0 {
		n++
	}
	return n
}

// biscuitMics: six edge microphones at r=36mm 60 degrees apart, offset 30
// degrees from 12 o'clock, a centre one on ch6, and ch7/ch8 a stereo loopback
// of the playback of which only the right reaches the driver (measured
// 2026-08-29, SETUP.md's mic array section). Confirmed by tone injection,
// 2026-05; radar's tap test (2026-10-23) found the same order.
var biscuitMics = MicArray{
	Channels: 9,
	Perimeter: []Mic{
		{0, 330}, {1, 30}, {2, 90}, {3, 150}, {4, 210}, {5, 270},
	},
	Centre:  6,
	EchoRef: 8,
	// Three evenly spaced edge mics beside the centre's wake stream: at 3 m
	// over full-volume replies ch6 caught 4.25 of 11 barge-ins and ch0/2/4
	// 8.25 (15LE, 2026-11-20). Radar shares the array.
	ReplyTaps: 3,

	// ch8 is the RIGHT of the stereo loopback, ch7 the left: L=440Hz
	// arrived on ch7 and R=1200Hz on ch8 (SETUP.md, 2026-08-29).
	EchoRefSide: 1,
}

// BiscuitMics is biscuit's array, for tools that read biscuit's captures.
func BiscuitMics() MicArray { return biscuitMics }

// tlvMicMutes are the four codecs' ADC mutes, A: ch0/ch1 ... D: ch6. Only
// chip A was muted until 2026-07-07, which left the wake word's ch6 hot.
var tlvMicMutes = []string{
	"ADC_A Left Mute", "ADC_A Right Mute",
	"ADC_B Left Mute", "ADC_B Right Mute",
	"ADC_C Left Mute", "ADC_C Right Mute",
	"ADC_D Left Mute", "ADC_D Right Mute",
}

// donutMics: one microphone beside each of the four buttons and none in the
// centre. With the volume-up button at 12 o'clock: ch0 by volume up, ch1 by
// the action button at 3, ch2 by volume down at 6, ch3 by mute at 9 (taps on
// each hole of 41C8, 2026-10-25; each landed on one channel 10-25dB above the
// rest). No loopback in the frame: the Dot 3's is its own PCM (Loopback).
var donutMics = MicArray{
	Channels: 4,
	Format:   S32LE,
	Perimeter: []Mic{
		{Ch: 1, Angle: 90}, {Ch: 2, Angle: 180}, {Ch: 3, Angle: 270}, {Ch: 0, Angle: 0},
	},
	Centre:  -1,
	EchoRef: -1,
	// The speaker sits under these mics: during a reply 41C8's raw capture
	// peaked at -10dBFS, so at the default 6dB of headroom 1-2.5% of samples
	// clipped and the canceller left the echo only 7.5dB down; at 12dB none
	// clipped, it reached 14.5-19dB, and replayed barge-ins went from 1 to 8
	// over the same two replies (2026-11-19).
	AECHeadroomDb: 12,
	// Speex at one 80ms block left 41C8's echo 14-15dB down; at 10ms frames
	// (eight blocks) 19.4-21dB, and replayed live barge misses at 3 m went
	// from 0 of 4 to 3 of 4 with every hit kept (20ms 18.6dB, 40ms 17.2dB).
	// Live in the lounge: 11 of 12 barge-ins against 4 of 8 at 1280, for
	// +6% of one core during a reply (2026-11-21).
	AECFrame: 160,
	// Every other microphone: with four, plain mics caught as many
	// barge-ins as fixed beams (6.75 of 10 against 5.25-7.25, 2026-11-20).
	ReplyTaps: 3,
}

// rookMics: four microphones on two tlv320aic3101s (ADC_A, ADC_B) and a
// stereo loopback of the playback on ch4 (left) and ch5 (right), in one
// 6-channel S24_3LE frame. No centre microphone.
//
// The holes sit in a 2x2 grid on the top, two behind the button row and two
// in front of it by the screen. Angles are clockwise seen from above, 0 being
// the way the screen faces. Tapped one by one on 05EU (stock FireOS, 2026-12-15),
// each landed on one channel 3-24dB above the rest: front left ch0, back
// left ch1, back right ch2, front right ch3.
//
// Loopback: a -15.1dBFS tone written to the playback PCM read back at -15.3
// (2026-10-19), so unity; 440Hz left / 1200Hz right came back on ch4 / ch5
// each about 45dB over the other (2026-12-15). The speaker path plays the
// right channel only ("Right Channel Only" On), so ch5 is the reference.
var rookMics = MicArray{
	Channels: 6,
	Perimeter: []Mic{
		{0, 45}, {1, 135}, {2, 225}, {3, 315},
	},
	Centre:      -1,
	EchoRef:     5,
	EchoRefSide: 1,
	// Every other microphone, as on the Dot 3's four.
	ReplyTaps: 3,
}

// rookHardware: names read off 05EU (FireOS 5.1.1 304.6.9.0, 3.18 aarch64)
// on 2026-10-19, issue #991. The PCMs, the input devices and the codec's
// control names are biscuit's; what differs is two ADCs instead of four, the
// mute, no LED ring, the light sensor and Bluetooth. No number fallbacks:
// rook has no builds from before boards were told apart, and its volume keys
// enumerate as event4 where biscuit's fallback is event2.
var rookHardware = &Hardware{
	// keys: volume up and down. mtk-kpd: the top button, which is mute and
	// sends KEY_POWER (KEY_HELP and its KEY_VOLUMEDOWN are declared and never
	// sent). There is no action button.
	Keys:     []Input{{Name: "mtk-kpd"}, {Name: "keys"}},
	KeyCodes: map[uint16]uint16{keyPower: keyMute},
	// No ring; the screen takes its place later (#32). Not stated, so the
	// resolver reports it not available and no LED driver is written.
	// Mute is a hardware latch that lights the button red and cuts the mics
	// to bit-exact zero; gpio444 is its input (amz_mute_pin), which biscuit's
	// firmware drives as an output, so none is stated. The kernel reports it
	// in the keypad's privacy_state (internal/bindings/led/privacy.go).
	Capture:    PCM{Name: "TLV320AIC3101 Capture"},
	Playback:   PCM{Name: "TLV320AIC3204 Playback"},
	Mics:       rookMics,
	MicMutes:   rookMicMutes,
	Routes:     rookRoutes,
	InputGains: rookInputGains,
	// TI OPT3001 at i2c 0-0044, whose driver names itself alsps on i2c and
	// IIO alike (read under TWRP's 3.18.19 kernel, 2026-12-15: 4.9 lux at
	// the bench; stock's i2c name is the same, 2026-10-19).
	LightSensors: []LightSensor{{Driver: "alsps", Attr: "in_illuminance_input", Bus: BusIIO}},
	// Broadcom BCM43569A2 over the UART /dev/ttyMT1: H4 plus a firmware
	// download, which the raw-HCI path does not do. None stated.
	Speaker: Speaker{
		// Stock's initial state has it Off and only the HAL turns it on: the
		// 10-19 tone, played with mediaserver stopped, reached the loopback
		// at -18dBFS and never the room.
		AmpSwitch: tlvAmp,
		Volume:    tlvVolume,
		Jack:      rookJack,
		// Stock's ext_speaker_output path (/system/etc/audio_device.xml):
		// the driver gain starts at 0 and the speaker path raises it to 9.
		Setup: []Ctl{
			{"HP Driver Gain Volume", []string{"9", "9"}},
			{"Right Channel Only", []string{"On"}},
			{"Amp Fault Enable", []string{"On"}},
		},
		// Band 1 of rook's own MBCL (vendor/etc/audio-algorithms, the same
		// in its 1W, 1.5W and 2W Audio files): 0-200Hz, 4:1 from -30dB.
		BassGuard: BassBand{CrossoverHz: 200, ThresholdDb: -30},
	},
}

// Key codes the kernel sends (linux/input-event-codes.h).
const (
	keyMute  = 113
	keyPower = 116
)

// biscuitHardware: names read off VVV (FireOS 5.5.5.4) on 2026-10-04, numbers
// as every build before this one opened them.
var biscuitHardware = &Hardware{
	Keys: []Input{
		{Name: "mtk-kpd", Fallback: "/dev/input/event1"}, // action, mute
		{Name: "keys", Fallback: "/dev/input/event2"},    // volume
	},
	LEDRing:     I2C{Driver: "is31fl3236", Fallback: "/sys/devices/soc/11007000.i2c/i2c-0/0-003f"},
	RingLED0:    240,
	MuteLEDGPIO: "444",
	Capture:     PCM{Name: "TLV320AIC3101 Capture", Fallback: &PCMAddr{0, 24}},
	Playback:    PCM{Name: "TLV320AIC3204 Playback", Fallback: &PCMAddr{0, 23}},
	Mics:        biscuitMics,
	MicMutes:    tlvMicMutes,
	Routes:      tlvRoutes,
	InputGains:  tlvInputGains,
	// Which one is fitted differs by batch (#90). Never the 2584's
	// calibrated_lux: reading it corrupts kernel memory.
	LightSensors: []LightSensor{
		{Driver: "tsl2540", Attr: "als_lux", Bus: BusI2C},
		{Driver: "tsl2584tsv", Attr: "illuminance0_input", Bus: BusIIO},
	},
	// MediaTek's combo-chip (WMT) Bluetooth node.
	HCI: "/dev/stpbt",
	Speaker: Speaker{
		AmpSwitch: tlvAmp,
		Volume:    tlvVolume,
		Jack:      tlvJack,
		// Read off biscuit's MBCL.cfg (#229).
		BassGuard: BassBand{CrossoverHz: 115, ThresholdDb: -50},
		Voicing:   biscuitVoicing,
	},
}

// radarHardware: read off 035T (FireOS 6, NS6575) on 2026-10-23. Every name
// below and every PCM and i2c client is biscuit's, so the parts are; what
// differs is the speaker. No number fallbacks: radar has no builds from
// before boards were told apart.
var radarHardware = &Hardware{
	Keys:       []Input{{Name: "mtk-kpd"}, {Name: "keys"}},
	LEDRing:    I2C{Driver: "is31fl3236"},
	RingLED0:   240,
	Capture:    PCM{Name: "TLV320AIC3101 Capture"},
	Playback:   PCM{Name: "TLV320AIC3204 Playback"},
	Mics:       biscuitMics,
	MicMutes:   tlvMicMutes,
	Routes:     tlvRoutes,
	InputGains: tlvInputGains,
	// Only the 2540 has been seen on radar (035T, 07MU).
	LightSensors: []LightSensor{{Driver: "tsl2540", Attr: "als_lux", Bus: BusI2C}},
	HCI:          "/dev/stpbt",
	Speaker: Speaker{
		AmpSwitch: tlvAmp,
		Volume:    tlvVolume,
		Jack:      tlvJack,
		// Measured on 035T: the driver logs amp_mute=1 at every stream
		// open and close, and the speaker is silent until this is Off.
		AmpMute: "MFP Gpio Mute",
		Filter: &CodecFilter{
			Control: "biquad coefficients",
			Bytes:   117,
			File:    "/system/etc/audio_device.xml",
			Speaker: "ext_speaker_output",
			Jack:    "ext_headphone_output",
		},
		// Both of the HAL's output paths write it.
		Setup: []Ctl{{"DRC Control", []string{"Disabled"}}},
		// Radar's own MBCL.cfg band 1: 0-70Hz, 20:1 from -25dB. Biscuit's
		// band removed the woofer's bass at any normal level.
		BassGuard: BassBand{CrossoverHz: 70, ThresholdDb: -25},
		Voicing:   radarVoicing,
	},
}

// donutHardware: read off 41C8 (FireOS 6.5.7.5, NS6575) on 2026-10-24. An
// MT8167 board with its own audio layout: two tlv320aic3101 channels on a
// 4-channel TDM capture and a TAS2770 amplifier on DL1. No number fallbacks.
var donutHardware = &Hardware{
	// gpio-keys carries action (KEY_HELP) and volume; Amazon's privacy
	// driver delivers the mute button.
	Keys:    []Input{{Name: "gpio-keys"}, {Name: "gpio-privacy"}},
	LEDRing: I2C{Driver: "is31fl3236"},
	// LED 0 is the first clockwise past 6 o'clock: the LEDs straddle each
	// hour rather than sitting on it (lit one by one on 41C8, 2026-10-25).
	RingLED0: 195,
	// The mute LED is the privacy driver's (gpio 494), lit without us, and
	// gpio444 here is SoC pin 57 in its audio function: exporting it kills
	// the amplifier until reboot (@shortgame11's port). So none is stated.
	Capture:  PCM{Name: "TDM_Capture"},
	Playback: PCM{Name: "DL1_Playback"},
	Mics:     donutMics,
	// Stock's mixer opens it before the microphones, and so must we.
	Loopback:     PCM{Name: "DL1_AWB_Record"},
	LoopbackRate: 48000,
	LoopbackChs:  2,
	// Two TLV320AIC3101s carry the four microphones; ADC_C and ADC_D are
	// not fitted and refuse the write.
	MicMutes: []string{
		"ADC_A Left Mute", "ADC_A Right Mute",
		"ADC_B Left Mute", "ADC_B Right Mute",
	},
	Routes:     donutRoutes,
	InputGains: donutInputGains,
	// The i2c bus also lists an opt3001 at 0-0044 with no driver bound.
	// Never calibrated_lux, as on biscuit's tsl2584.
	LightSensors: []LightSensor{{Driver: "tsl2572", Attr: "in_illuminance0_input", Bus: BusIIO}},
	// MediaTek's combo-chip node as on biscuit, but its driver (btmtk_fops
	// in the kernel log) returns 0 bytes from read() when nothing is queued
	// (@technotiger on #527), so it is read through poll (@Starker3, #1044).
	HCI:         "/dev/stpbt",
	HCIPollRead: true,
	Speaker: Speaker{
		Volume: donutVolume,
		Jack:   donutJack,
		// Stock's speaker path, written before the stream opens.
		Setup: []Ctl{
			{"Audio Amp Playback Volume", []string{"0", "0"}},
			{"LINEOUT Mux", []string{"VOICE_AMP"}},
			{"HPOUT Mux", []string{"OPEN"}},
		},
		// A backstop under the voicing's 70Hz high-pass, from where 41C8's
		// 3rd harmonic at 63Hz starts to climb (donutVoicing). Not stock's
		// -50dB: always working, it pumped.
		BassGuard: BassBand{CrossoverHz: 70, ThresholdDb: -24},
		Voicing:   donutVoicing,
	},
}

// Layout is a board's Hardware resolved on the running device: what the
// bindings open.
type Layout struct {
	// Board is nil on a device nothing identified. Its layout is then
	// biscuit's, which is what the firmware assumed of every device before
	// boards were told apart.
	Board *Board

	// Keys are the input devices found, /dev/input/eventN, in the board's
	// order; a device not found is left out and reported.
	Keys []string
	// KeyCodes is the board's; see Hardware.
	KeyCodes map[uint16]uint16
	// Ring is whether the board has an LED ring at all, found or not: what
	// the firmware may announce, where LEDRing is what it could open.
	Ring    bool
	LEDRing string // sysfs directory, "" when not found
	// RingLED0 is the board's; see Hardware.
	RingLED0 float64
	// MuteLEDGPIO is "" when the board has no mute LED GPIO to drive.
	MuteLEDGPIO string
	Capture     *PCMAddr // nil when not found
	Playback    *PCMAddr
	Mics        MicArray
	// Loopback is nil when the board has none or it was not found;
	// LoopbackRate and LoopbackChs are the board's.
	Loopback                  *PCMAddr
	LoopbackRate, LoopbackChs int
	MicMutes                  []string
	// LightSensors and HCI are the board's own statements, not resolved here:
	// the sensor is looked for by internal/bindings/als, which retries, and
	// the HCI device is opened by internal/bluetooth only when the proxy is
	// switched on, read the way HCIPollRead says.
	LightSensors []LightSensor
	HCI          string
	HCIPollRead  bool
	// Routes, InputGains and Speaker are the board's statements too, written
	// by the codec and the speaker.
	Routes, InputGains []Ctl
	Speaker            Speaker

	// Notes has one line per part saying how it was found, for the log.
	Notes []string
	// Problems is the subset of Notes for parts NOT found by name: opened by
	// their old number, or not available. Sent to the controller, because the
	// device's own log is RAM-backed and nobody reads it on a working Echo.
	Problems []string
}

// Resolve finds each part of hw beneath root ("" on a device).
func Resolve(root string, b *Board) *Layout {
	hw := biscuitHardware
	if b != nil && b.Hardware != nil {
		hw = b.Hardware
	}
	l := &Layout{Board: b, KeyCodes: hw.KeyCodes, MuteLEDGPIO: hw.MuteLEDGPIO, LightSensors: hw.LightSensors,
		HCI: hw.HCI, HCIPollRead: hw.HCIPollRead,
		Routes: hw.Routes, InputGains: hw.InputGains, Speaker: hw.Speaker}
	note := func(part, want, got string, err error) {
		var line string
		switch {
		case err == nil:
			l.Notes = append(l.Notes, fmt.Sprintf("%s: %q at %s", part, want, got))
			return
		case got != "":
			line = fmt.Sprintf("%s: %v; using %s as on every unit measured", part, err, got)
		default:
			line = fmt.Sprintf("%s: %v; not available", part, err)
		}
		l.Notes = append(l.Notes, line)
		l.Problems = append(l.Problems, line)
	}
	input := func(part string, in Input) string {
		p, err := InputEvent(root, in.Name)
		if err != nil {
			p = in.Fallback
		}
		note(part, in.Name, p, err)
		return p
	}
	pcm := func(part string, want PCM, capture bool) *PCMAddr {
		a, err := PCMDevice(root, want.Name, capture)
		if err != nil {
			a = want.Fallback
		}
		got := ""
		if a != nil {
			got = fmt.Sprintf("card %d device %d", a.Card, a.Device)
		}
		note(part, want.Name, got, err)
		return a
	}
	for _, k := range hw.Keys {
		if p := input("keys", k); p != "" {
			l.Keys = append(l.Keys, p)
		}
	}
	dir, err := I2CDevice(root, hw.LEDRing.Driver)
	if err != nil {
		dir = hw.LEDRing.Fallback
	}
	note("led ring", hw.LEDRing.Driver, dir, err)
	l.LEDRing = dir
	l.Ring = hw.LEDRing.Driver != ""
	l.RingLED0 = hw.RingLED0
	l.Capture = pcm("capture", hw.Capture, true)
	l.Mics = hw.Mics
	l.MicMutes = hw.MicMutes
	if hw.Loopback.Name != "" {
		l.Loopback = pcm("loopback", hw.Loopback, true)
		l.LoopbackRate, l.LoopbackChs = hw.LoopbackRate, hw.LoopbackChs
		// Opening the microphones without it is what costs the Dot 3 its
		// amplifier, so a loopback the board states and nobody found means
		// no microphones at all.
		if l.Loopback == nil && l.Capture != nil {
			l.Capture = nil
			note("capture", hw.Capture.Name, "", errors.New("its loopback must open first and was not found"))
		}
	}
	l.Playback = pcm("playback", hw.Playback, false)
	return l
}

var (
	currentOnce   sync.Once
	current       *Board
	currentLayout *Layout
)

func resolveCurrent() {
	currentOnce.Do(func() {
		current = Detect("")
		currentLayout = Resolve("", current)
	})
}

// Current is the board the firmware is running on, detected once. Nil when
// nothing identified it.
func Current() *Board {
	resolveCurrent()
	return current
}

// CurrentLayout is Current's hardware as found on this device, resolved once.
func CurrentLayout() *Layout {
	resolveCurrent()
	return currentLayout
}

// MicADCs are the codec ADCs ("A", "B", ...) behind the microphones, read
// off the board's mutes ("ADC_A Left Mute"), so a gain is written only to
// ADCs that are fitted: the donut's ADC_C/D refuse it, and the failures read
// like a fault. None stated means the TLV boards' four.
func (l *Layout) MicADCs() []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range l.MicMutes {
		if !strings.HasPrefix(m, "ADC_") || len(m) < 6 || m[5] != ' ' {
			continue
		}
		if x := m[4:5]; !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return []string{"A", "B", "C", "D"}
	}
	return out
}
