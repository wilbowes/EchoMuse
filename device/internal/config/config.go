// Package config provides a shared, concurrency-safe device configuration
// that can be updated at runtime when the controller pushes a config message.
//
// Both the control client (OWW threshold) and the data client (VAD params)
// read from this struct so changes take effect immediately without a restart.
package config

import (
	"encoding/json"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/wilbowes/EchoMuse/internal/outchain"
)

// Device holds all runtime-tunable parameters for this device.
// Zero values are replaced by defaults on first access via Get().
type Device struct {
	mu sync.RWMutex

	// Microphone / VAD
	VadChannel   int
	VadThreshold float64
	VadSpeechMs  int
	VadSilenceMs int

	// Speaker
	StartupVolume     int
	VolumeButtonSound bool

	// Wake word
	OwwThreshold float64
	OwwModel     string
	// OwwModel2 / OwwThreshold2: a second wake word on the same Echo (#112),
	// scored beside the first on shared features. Empty is one word.
	OwwModel2     string
	OwwThreshold2 float64
	// OwwMinFrames is how many consecutive 80ms frames must clear the wake bar
	// before on-device scoring reports a wake. 1 is the single-frame rule.
	OwwMinFrames int
	// BargeInEnabled / BargeInThreshold mirror the controller's barge-in
	// settings. The device needs them for on-device scoring: while the speaker
	// is streaming, the controller lowers its wake bar to BargeInThreshold
	// (echo at the mic is ~25dB louder than the person, so speech-over-TTS
	// scores are depressed). A device scoring against the normal threshold
	// during playback is not answering the same question, which made every
	// barge-in look like an on-device miss.
	BargeInEnabled   bool
	BargeInThreshold float64
	// WakeWordEnabled is Home Assistant's wake word picker (#286): false is
	// "No wake word". A crossing then never opens a session or starts a
	// turn, so a privately listening Echo sends nothing; the button still
	// works. Not stored: the controller pushes it on every connect.
	WakeWordEnabled bool
	// WakeClipUpload also sends the ~2 s before each wake, for finding out
	// what set it off. Off unless this Echo's own setting turns it on.
	WakeClipUpload bool
	// DuckDb is how far MUSIC is attenuated while a voice turn plays over
	// it, in dB (negative = quieter). Config rather than a constant because
	// it is a taste parameter that needs iterating in a real room, the same
	// reasoning as the LED meter response curve — not something to discover
	// via a firmware OTA per attempt.
	DuckDb float64
	// ResponseLevel is the relative gain for the voice stream: low (0dB),
	// medium (+6dB), or high (+12dB). The speaker caps it against the device
	// volume so their combined gain never exceeds unity.
	ResponseLevel string

	// WakeSound plays a short rising two-tone when the wake word is
	// recognised (#120). Off by default: it interrupts "<wakeword>, do this".
	// An accessibility option first — the ring is the only other sign the
	// device is listening, and no use to someone who cannot see it.
	WakeSound bool
	// WakeSoundLevel is "quiet", "medium" or "loud" (internal/cue).
	WakeSoundLevel string

	// RemoteVolumeArc shows the cyan volume arc when a live remote command
	// changes the volume. Physical buttons always show it; the boot-time
	// volume restore never does. Off by default because an unprompted ring was
	// found distracting, but useful as an opt-in accessibility setting (#634).
	RemoteVolumeArc bool

	// OwwOnDevice selects on-device wake word scoring: "off", "shadow" or
	// "on".
	//
	// Shadow scores the wake stream locally and reports what it would have
	// detected, without acting on it, so device and controller can be
	// compared on the same audio. "on" additionally lets the device TRIGGER
	// the turn: the crossing is sent as an oww_wake message and the
	// controller starts the turn on the device's word rather than its own.
	//
	// The controller keeps scoring in "on" mode — its detections no longer
	// trigger, but they still record whether it agreed, so the comparison
	// that justified shipping this keeps running with the roles inverted.
	// It is also what keeps barge-in working unchanged, since that is
	// scored controller-side over the turn's own audio.
	OwwOnDevice string

	// ADC gain — applied via tinymix when config is pushed
	AdcDigitalGain int
	AdcMicpga      int

	// MicGainDb is a fixed digital gain (dB) applied to the full 24-bit
	// capture before quantising to the 16-bit stream (see beamformer
	// extractChannel). Measured speech at normal levels sits at 0.0001–
	// 0.0006 FS RMS — only ~3–20 LSB in 16-bit terms — so gain must be
	// applied pre-truncation to recover real captured resolution rather
	// than amplify 16-bit quantisation noise. Fixed by design: this is
	// the "fixed gain" stage of the dumb-transducer architecture — all
	// adaptation lives controller-side as measurement. 0 = unity.
	MicGainDb int

	// BeamAngle fixes the beamformer steering direction in degrees
	// (0–360, clockwise from 12 o'clock). -1 = auto (track loudest source).
	BeamAngle          float64
	BeamformingEnabled bool

	// WakeMic picks the mic the unlocked path (wake word listening, and
	// turns with beamforming off) reads. 0 = the centre mic, the default and
	// right for nearly every unit; 1-6 = perimeter mic MK1-MK6. An escape
	// hatch for a dead centre mic (#705), not a tuning knob.
	WakeMic int

	// AGC toggle — pointer typed so false is expressible over the wire.
	// Defaults true; applies to bounded lockMic turn streams only (forced
	// off on the always-on wake stream). RNNoise NS was removed 2026-07-12 —
	// noise suppression lives controller-side (em_ns.py) on the ASR path.
	AgcEnabled *bool

	// Acoustic echo cancellation (speexdsp, internal/aec). Applies to the
	// whole mic path (wake stream included) — defaults off until validated
	// per deployment. AecDelayMs is the bulk write-to-ear latency the
	// reference stream is shifted by; measured on hardware (2026-07-08)
	// the right value is 0 — the mic side then read whole 160ms ALSA batches,
	// which ate most of the speaker's ≈340ms output buffering, and the filter
	// tail absorbed the remainder. Not re-measured since reads got shorter
	// (#1238); it matters only on the software tap. Values ≥100
	// made the echo arrive before its reference (non-causal → zero
	// cancellation). AecTailMs is the adaptive filter length, which must
	// cover residual delay error plus room reverb. Device clamps: delay
	// 0–1000ms, tail 50–500ms.
	AecEnabled *bool
	AecDelayMs int
	AecTailMs  int

	// AecRefSource picks where the far-end reference comes from: "auto",
	// "hw" or "sw".
	//
	// It is an OVERRIDE for the detection, not a statement about the board
	// — the same shape as OwwOnDevice, and config rather than an env var
	// for the same reason. "auto" detects the hardware loopback and falls
	// back to the software tap on a board without one, which is right
	// almost always; "hw" and "sw" pin it, so the two paths can be
	// A/B'd from the dashboard.
	//
	// This started as EM_AEC_HW_REF, on the argument that the reference is
	// a property of the board rather than a user preference. That was
	// wrong: the board property is already DETECTED, and what a person
	// needs to set is which answer to trust — which cannot be a device
	// env var, because changing one means an edit to start_server.sh on
	// the device and a server restart. Making the measurement expensive is
	// how it stays unmeasured.
	AecRefSource string

	// BLE proxy (passive scan over /dev/stpbt, internal/bluetooth) —
	// pointer typed so false is expressible over the wire. Default off.
	BleProxyEnabled *bool
	// Whether Home Assistant may open connections through the proxy (#656).
	// Separate from the scan, and default off: a connection can operate the
	// device at the other end.
	BleProxyConnections *bool

	// Sendspin player (internal/sendspin, #89). Both default off: the player
	// opens a listening port and an mDNS record, so it runs only where
	// someone asked for it. Unpaired lets an approved but unpaired server
	// play; pairing needs only the device's token pasted into the server.
	SendspinEnabled  *bool
	SendspinUnpaired *bool
	// SendspinName is what Music Assistant lists the player as: the
	// device's label on the dashboard, which the firmware does not otherwise
	// know. Empty falls back to one built from the serial.
	SendspinName string

	// ListeningAnim carries the controller's current listening-ring
	// animation spec, raw JSON in the led_anim shape, so the device can
	// light it locally at its OWN wake crossing (#263) instead of waiting
	// a controller round trip for the authoritative frame. Nil until the
	// controller sends one; a device that has never received it simply
	// keeps the old behaviour.
	ListeningAnim json.RawMessage

	// Output is the speaker output chain's configuration (eqBands,
	// eqLoudness, bassGuard*, limiter*). Held here whether or not the
	// controller has handed the chain to this device, so the values are
	// already correct the moment it does. Read with OutputChain().
	Output outchain.Params

	initialised bool
	configured  bool // a controller has pushed config in this run
}

var global = &Device{}

// Get returns the global device config, initialised from environment
// variables on first call.
func Get() *Device {
	global.mu.Lock()
	defer global.mu.Unlock()
	if !global.initialised {
		global.loadDefaults()
		global.initialised = true
	}
	return global
}

// loadDefaults populates from environment variables, falling back to
// hard-coded defaults. Must be called with mu held.
func (d *Device) loadDefaults() {
	d.VadChannel = envInt("VAD_CHANNEL", 0)
	d.VadThreshold = envFloat("VAD_THRESHOLD", 0.004)
	d.VadSpeechMs = envInt("VAD_SPEECH_MS", 80)
	d.VadSilenceMs = envInt("VAD_SILENCE_MS", 600)
	d.StartupVolume = envInt("STARTUP_VOLUME", 85)
	d.VolumeButtonSound = envBool("VOLUME_BUTTON_SOUND", true)
	d.OwwThreshold = envFloat("OWW_THRESHOLD", 0.5)
	d.OwwMinFrames = envInt("OWW_MIN_FRAMES", 1)
	d.OwwModel = envStr("OWW_MODEL", "hey_jarvis_v0.1")
	d.OwwOnDevice = normaliseOnDevice(envStr("OWW_ON_DEVICE", OnDeviceOff))
	d.BargeInThreshold = envFloat("BARGE_IN_THRESHOLD", 0.05)
	d.WakeWordEnabled = true
	d.DuckDb = envFloat("DUCK_DB", -18)
	d.ResponseLevel = normaliseResponseLevel(envStr("RESPONSE_LEVEL", ResponseLevelLow))
	d.WakeSound = envBool("WAKE_SOUND", false)
	d.WakeSoundLevel = envStr("WAKE_SOUND_LEVEL", "medium")
	d.RemoteVolumeArc = envBool("REMOTE_VOLUME_ARC", false)
	d.AdcDigitalGain = envInt("ADC_DIGITAL_GAIN", 88)
	d.AdcMicpga = envInt("ADC_MICPGA", 40)
	d.MicGainDb = clampMicGainDb(envInt("MIC_GAIN_DB", 24))
	d.BeamAngle = envFloat("BEAM_ANGLE", -1)
	d.BeamformingEnabled = envBool("BEAMFORMING_ENABLED", true)
	d.WakeMic = clampWakeMic(envInt("WAKE_MIC", 0))
	agcEnabled := envBool("AGC_ENABLED", true)
	d.AgcEnabled = &agcEnabled
	// true to match em_db.DEFAULT_DEVICE_CONFIG, which now defaults AEC on
	// because barge-in does. The controller's value reaches us on the first
	// config push either way; this only governs the window before it.
	aecEnabled := envBool("AEC_ENABLED", true)
	d.AecEnabled = &aecEnabled
	d.AecDelayMs = envInt("AEC_DELAY_MS", 0)
	d.AecTailMs = envInt("AEC_TAIL_MS", 300)
	// EM_AEC_HW_REF keeps working as the boot default for a device with no
	// controller to push config, and is superseded the moment one does.
	d.AecRefSource = normaliseAecRef(envStr("EM_AEC_HW_REF", AecRefAuto))
	bleProxyEnabled := envBool("BLE_PROXY_ENABLED", false)
	d.BleProxyEnabled = &bleProxyEnabled
	sendspinEnabled, sendspinUnpaired := false, false
	d.SendspinEnabled, d.SendspinUnpaired = &sendspinEnabled, &sendspinUnpaired
	d.Output = outchain.DefaultParams()
}

// Configured reports whether a controller has pushed config since the firmware
// started. Until it has, the values here are built-in defaults, and those must
// not decide what the microphone does (listen.Resolve).
func (d *Device) Configured() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.configured
}

// Apply updates the config from a controller-pushed config message.
// Only non-zero / non-empty values from the message are applied so that
// a partial config push doesn't zero out unmentioned fields.
func (d *Device) Apply(msg ConfigMessage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.configured = true

	if !d.initialised {
		d.loadDefaults()
		d.initialised = true
	}

	if msg.VadThreshold > 0 {
		d.VadThreshold = msg.VadThreshold
	}
	if msg.VadSpeechMs > 0 {
		d.VadSpeechMs = msg.VadSpeechMs
	}
	if msg.VadSilenceMs > 0 {
		d.VadSilenceMs = msg.VadSilenceMs
	}
	if msg.OwwThreshold > 0 {
		d.OwwThreshold = msg.OwwThreshold
	}
	if msg.OwwMinFrames > 0 {
		d.OwwMinFrames = msg.OwwMinFrames
	}
	if msg.OwwModel != "" {
		d.OwwModel = msg.OwwModel
	}
	// A pointer: "" is meaningful, it takes the Echo back to one word.
	if msg.OwwModel2 != nil {
		d.OwwModel2 = *msg.OwwModel2
	}
	if msg.OwwThreshold2 > 0 {
		d.OwwThreshold2 = msg.OwwThreshold2
	}
	if msg.OwwOnDevice != "" {
		d.OwwOnDevice = normaliseOnDevice(msg.OwwOnDevice)
	}
	if msg.BargeInEnabled != nil {
		d.BargeInEnabled = *msg.BargeInEnabled
	}
	if msg.WakeWordEnabled != nil {
		d.WakeWordEnabled = *msg.WakeWordEnabled
	}
	if msg.WakeClipUpload != nil {
		d.WakeClipUpload = *msg.WakeClipUpload
	}
	if msg.BargeInThreshold > 0 {
		d.BargeInThreshold = msg.BargeInThreshold
	}
	// Negative-going, so the usual "non-zero means set" rule is inverted:
	// a duck of 0dB is a legitimate setting ("do not duck at all") and must
	// be distinguishable from an absent field, hence the pointer.
	if msg.DuckDb != nil {
		d.DuckDb = *msg.DuckDb
	}
	if msg.ResponseLevel != "" {
		d.ResponseLevel = normaliseResponseLevel(msg.ResponseLevel)
	}
	if msg.WakeSound != nil {
		d.WakeSound = *msg.WakeSound
	}
	if msg.WakeSoundLevel != "" {
		d.WakeSoundLevel = msg.WakeSoundLevel
	}
	if msg.VolumeButtonSound != nil {
		d.VolumeButtonSound = *msg.VolumeButtonSound
	}
	if msg.RemoteVolumeArc != nil {
		d.RemoteVolumeArc = *msg.RemoteVolumeArc
	}
	if msg.StartupVolume > 0 {
		d.StartupVolume = msg.StartupVolume
	}
	if msg.AdcDigitalGain != nil {
		d.AdcDigitalGain = *msg.AdcDigitalGain
	}
	if msg.AdcMicpga != nil {
		d.AdcMicpga = *msg.AdcMicpga
	}
	if msg.MicGainDb != nil {
		d.MicGainDb = clampMicGainDb(*msg.MicGainDb)
	}
	if msg.BeamAngle != nil {
		d.BeamAngle = *msg.BeamAngle
	}
	if msg.BeamformingEnabled != nil {
		d.BeamformingEnabled = *msg.BeamformingEnabled
	}
	if msg.WakeMic != nil {
		d.WakeMic = clampWakeMic(*msg.WakeMic)
	}
	if msg.AgcEnabled != nil {
		d.AgcEnabled = msg.AgcEnabled
	}
	if msg.AecEnabled != nil {
		d.AecEnabled = msg.AecEnabled
	}
	if msg.AecDelayMs != nil {
		d.AecDelayMs = *msg.AecDelayMs
	}
	if msg.AecTailMs > 0 {
		d.AecTailMs = msg.AecTailMs
	}
	if msg.AecRefSource != "" {
		d.AecRefSource = normaliseAecRef(msg.AecRefSource)
	}
	if msg.BleProxyEnabled != nil {
		d.BleProxyEnabled = msg.BleProxyEnabled
	}
	if msg.BleProxyConnections != nil {
		d.BleProxyConnections = msg.BleProxyConnections
	}
	if msg.SendspinEnabled != nil {
		d.SendspinEnabled = msg.SendspinEnabled
	}
	if msg.SendspinUnpaired != nil {
		d.SendspinUnpaired = msg.SendspinUnpaired
	}
	if msg.SendspinName != "" {
		d.SendspinName = msg.SendspinName
	}
	if msg.ListeningAnim != nil {
		d.ListeningAnim = msg.ListeningAnim
	}
	applyOutput(&d.Output, msg)
}

// WakeWordOn reports whether a wake word crossing may start a turn (#286).
func (d *Device) WakeWordOn() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.WakeWordEnabled
}

// WakeSoundSetting reports whether the wake sound is on, and at what level.
func (d *Device) WakeSoundSetting() (on bool, level string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.WakeSound, d.WakeSoundLevel
}

// VolumeButtonSoundEnabled reports whether physical volume changes should
// play their audible preview. The caller still decides whether playback is
// idle; config owns only the preference.
func (d *Device) VolumeButtonSoundEnabled() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.VolumeButtonSound
}

// RemoteVolumeArcEnabled reports whether live remote volume changes should
// show the same cyan level arc as the physical buttons.
func (d *Device) RemoteVolumeArcEnabled() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.RemoteVolumeArc
}

const (
	ResponseLevelLow    = "low"
	ResponseLevelMedium = "medium"
	ResponseLevelHigh   = "high"
)

func normaliseResponseLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case ResponseLevelMedium:
		return ResponseLevelMedium
	case ResponseLevelHigh:
		return ResponseLevelHigh
	default:
		return ResponseLevelLow
	}
}

// ResponseGainDB returns the configured relative voice-stream gain. Unknown
// values fail safely to today's 0dB behaviour.
func (d *Device) ResponseGainDB() float64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	switch d.ResponseLevel {
	case ResponseLevelMedium:
		return 6
	case ResponseLevelHigh:
		return 12
	default:
		return 0
	}
}

// applyOutput merges the output-chain keys. Every one of them has a
// legitimate zero — a flat band, a 0dBFS threshold, "off" — so each is a
// pointer (or a slice) and absent means untouched. eqBands shorter than
// NumBands pads with 0, as em_eq does; longer is truncated.
func applyOutput(p *outchain.Params, msg ConfigMessage) {
	if msg.EqBands != nil {
		var b [outchain.NumBands]float64
		copy(b[:], msg.EqBands)
		p.Bands = b
	}
	if msg.EqLoudness != nil {
		p.Loudness = *msg.EqLoudness
	}
	if msg.BassGuardEnabled != nil {
		p.GuardEnabled = *msg.BassGuardEnabled
	}
	if msg.BassGuardDb != nil {
		p.GuardDb = *msg.BassGuardDb
	}
	if msg.LimiterEnabled != nil {
		p.LimiterEnabled = *msg.LimiterEnabled
	}
	if msg.LimiterThreshold != nil {
		p.LimiterThresholdDb = *msg.LimiterThreshold
	}
	if msg.LimiterRelease != nil {
		p.LimiterReleaseMs = *msg.LimiterRelease
	}
}

// OutputChain returns the output chain's current configuration.
func (d *Device) OutputChain() outchain.Params {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.Output
}

// Snapshot returns a consistent copy of all config values.
func (d *Device) Snapshot() ConfigMessage {
	d.mu.RLock()
	defer d.mu.RUnlock()
	beamAngle := d.BeamAngle
	wakeMic := d.WakeMic
	// C4 fix (2026-07-05 review): previously &d.BeamformingEnabled leaked a
	// pointer into the live mutex-guarded struct — the caller (streamMic,
	// every period) dereferences it after RUnlock, racing with Apply()
	// writing the same bool on a config push. Copy to a local like
	// beamAngle/agcEnabled above.
	beamformingEnabled := d.BeamformingEnabled
	// Same reason as beamformingEnabled above: copy, never point into the
	// mutex-guarded struct.
	bargeInEnabled := d.BargeInEnabled
	wakeWordEnabled := d.WakeWordEnabled
	wakeClipUpload := d.WakeClipUpload
	owwModel2 := d.OwwModel2
	agcEnabled := true
	if d.AgcEnabled != nil {
		agcEnabled = *d.AgcEnabled
	}
	micGainDb := d.MicGainDb
	adcDigitalGain := d.AdcDigitalGain
	adcMicpga := d.AdcMicpga
	aecEnabled := false
	if d.AecEnabled != nil {
		aecEnabled = *d.AecEnabled
	}
	aecDelayMs := d.AecDelayMs
	bleProxyEnabled := false
	if d.BleProxyEnabled != nil {
		bleProxyEnabled = *d.BleProxyEnabled
	}
	bleProxyConnections := d.BleProxyConnections != nil && *d.BleProxyConnections
	volumeButtonSound := d.VolumeButtonSound
	sendspinEnabled := d.SendspinEnabled != nil && *d.SendspinEnabled
	sendspinUnpaired := d.SendspinUnpaired != nil && *d.SendspinUnpaired
	remoteVolumeArc := d.RemoteVolumeArc
	return ConfigMessage{
		VadThreshold:        d.VadThreshold,
		VadSpeechMs:         d.VadSpeechMs,
		VadSilenceMs:        d.VadSilenceMs,
		OwwThreshold:        d.OwwThreshold,
		OwwMinFrames:        d.OwwMinFrames,
		OwwModel:            d.OwwModel,
		OwwModel2:           &owwModel2,
		OwwThreshold2:       d.OwwThreshold2,
		OwwOnDevice:         d.OwwOnDevice,
		BargeInEnabled:      &bargeInEnabled,
		BargeInThreshold:    d.BargeInThreshold,
		ResponseLevel:       d.ResponseLevel,
		WakeWordEnabled:     &wakeWordEnabled,
		WakeClipUpload:      &wakeClipUpload,
		StartupVolume:       d.StartupVolume,
		VolumeButtonSound:   &volumeButtonSound,
		AdcDigitalGain:      &adcDigitalGain,
		AdcMicpga:           &adcMicpga,
		MicGainDb:           &micGainDb,
		BeamAngle:           &beamAngle,
		WakeMic:             &wakeMic,
		BeamformingEnabled:  &beamformingEnabled,
		AgcEnabled:          &agcEnabled,
		AecEnabled:          &aecEnabled,
		AecDelayMs:          &aecDelayMs,
		AecTailMs:           d.AecTailMs,
		AecRefSource:        d.AecRefSource,
		BleProxyEnabled:     &bleProxyEnabled,
		BleProxyConnections: &bleProxyConnections,
		SendspinEnabled:     &sendspinEnabled,
		SendspinUnpaired:    &sendspinUnpaired,
		SendspinName:        d.SendspinName,
		RemoteVolumeArc:     &remoteVolumeArc,
		ListeningAnim:       d.ListeningAnim,
	}
}

// ConfigMessage mirrors the JSON shape of the config control message
// sent by the controller. JSON tags must match em_controller.py exactly.
type ConfigMessage struct {
	Type string `json:"type,omitempty"`
	// Pointer typed so 0 is expressible. Both are raw tinymix control
	// values and 0 is the bottom of each control's own range — a legitimate
	// setting, and the one somebody reaches for in a loud room. Under the
	// "non-zero means set" rule they were silently ignored: the dashboard
	// slider offers 0, the config stored 0, and the device carried on at
	// whatever gain it already had.
	AdcDigitalGain *int    `json:"adcDigitalGain,omitempty"`
	AdcMicpga      *int    `json:"adcMicpga,omitempty"`
	MicGainDb      *int    `json:"micGainDb,omitempty"`
	StartupVolume  int     `json:"startupVolume,omitempty"`
	VadThreshold   float64 `json:"vadThreshold,omitempty"`
	VadSpeechMs    int     `json:"vadSpeechMs,omitempty"`
	VadSilenceMs   int     `json:"vadSilenceMs,omitempty"`
	OwwThreshold   float64 `json:"owwThreshold,omitempty"`
	OwwMinFrames   int     `json:"owwMinFrames,omitempty"`
	OwwModel       string  `json:"owwModel,omitempty"`
	OwwModel2      *string `json:"owwModel2,omitempty"`
	OwwThreshold2  float64 `json:"owwThreshold2,omitempty"`
	OwwOnDevice    string  `json:"owwOnDevice,omitempty"`
	// ConsolePassword is the hashed record emOS's init checks before handing
	// over a shell on the USB serial console. A POINTER, and it has to be: an
	// EMPTY record is the legitimate "no password" setting, so with a plain
	// string plus omitempty a removal would be indistinguishable from a field
	// nobody sent, and clearing the password could never reach a device.
	// Same reason DuckDb below is a pointer.
	//
	// Consumed by the firmware only to write it to disk for init — the
	// firmware never checks it, because the console must work when the
	// firmware is not running. Ignored on FireOS, which uses adbd.
	ConsolePassword *string `json:"consolePassword,omitempty"`
	// ConsoleTimeoutMin is the emOS console idle timeout in MINUTES: 0 for no
	// timeout, otherwise 1-90. A POINTER for ConsolePassword's reason — zero
	// is the legitimate "no timeout" setting, so with omitempty it would be
	// indistinguishable from a field nobody sent and could never be turned
	// off once on.
	//
	// Minutes because that is the unit it is chosen in. `TMOUT` is seconds;
	// init multiplies when it builds the shell's environment, so the stored
	// value, the pushed value and the number on screen all agree.
	//
	// Written to disk for init like the password above, and ignored on
	// FireOS, which uses adbd.
	ConsoleTimeoutMin *int `json:"consoleTimeoutMin,omitempty"`
	// SSHEnabled and SSHAuthorizedKeys turn on emOS's SSH server for this
	// Echo and say who may log in (Ed25519 public keys, authorized_keys
	// form). POINTERS for ConsolePassword's reason: false and "" are the
	// settings that matter. Written to disk for init (WriteSSHEnabled,
	// WriteSSHKeys), never acted on here, because SSH must work when the
	// firmware does not. Ignored on FireOS.
	SSHEnabled        *bool   `json:"sshEnabled,omitempty"`
	SSHAuthorizedKeys *string `json:"sshAuthorizedKeys,omitempty"`
	BargeInEnabled    *bool   `json:"bargeInEnabled,omitempty"`
	// A pointer because false ("No wake word") is the value that matters.
	WakeWordEnabled *bool `json:"wakeWordEnabled,omitempty"`
	// A pointer because false must turn it off again.
	WakeClipUpload      *bool    `json:"wakeClipUpload,omitempty"`
	BargeInThreshold    float64  `json:"bargeInThreshold,omitempty"`
	DuckDb              *float64 `json:"duckDb,omitempty"`
	ResponseLevel       string   `json:"responseLevel,omitempty"`
	BeamAngle           *float64 `json:"beamAngle,omitempty"`
	BeamformingEnabled  *bool    `json:"beamformingEnabled,omitempty"`
	HasBeamforming      bool     `json:"hasBeamforming,omitempty"`
	WakeMic             *int     `json:"wakeMic,omitempty"`
	AgcEnabled          *bool    `json:"agcEnabled,omitempty"`
	AecEnabled          *bool    `json:"aecEnabled,omitempty"`
	AecDelayMs          *int     `json:"aecDelayMs,omitempty"`
	AecTailMs           int      `json:"aecTailMs,omitempty"`
	AecRefSource        string   `json:"aecRefSource,omitempty"`
	BleProxyEnabled     *bool    `json:"bleProxyEnabled,omitempty"`
	BleProxyConnections *bool    `json:"bleProxyConnections,omitempty"`
	SendspinEnabled     *bool    `json:"sendspinEnabled,omitempty"`
	SendspinUnpaired    *bool    `json:"sendspinUnpaired,omitempty"`
	SendspinName        string   `json:"sendspinName,omitempty"`
	// WakeSound: a pointer so "off" is distinguishable from absent.
	WakeSound      *bool  `json:"wakeSound,omitempty"`
	WakeSoundLevel string `json:"wakeSoundLevel,omitempty"`
	// Custom notification PCM is optional; an explicit empty string clears a clip.
	NotificationWake              *string `json:"notificationWake,omitempty"`
	NotificationProcessing        *string `json:"notificationProcessing,omitempty"`
	NotificationCompletion        *string `json:"notificationCompletion,omitempty"`
	NotificationError             *string `json:"notificationError,omitempty"`
	NotificationProcessingEnabled *bool   `json:"notificationProcessingEnabled,omitempty"`
	NotificationCompletionEnabled *bool   `json:"notificationCompletionEnabled,omitempty"`
	NotificationErrorEnabled      *bool   `json:"notificationErrorEnabled,omitempty"`
	NotificationVolume            *int    `json:"notificationVolume,omitempty"`
	// VolumeButtonSound: a pointer so "off" is distinguishable from absent.
	VolumeButtonSound *bool `json:"volumeButtonSound,omitempty"`
	// RemoteVolumeArc: a pointer so "off" is distinguishable from absent.
	RemoteVolumeArc *bool `json:"remoteVolumeArc,omitempty"`

	// Output chain (internal/outchain). Pointers because zero is a real
	// setting for every one of them; see applyOutput.
	EqBands          []float64 `json:"eqBands,omitempty"`
	EqLoudness       *bool     `json:"eqLoudness,omitempty"`
	BassGuardEnabled *bool     `json:"bassGuardEnabled,omitempty"`
	BassGuardDb      *float64  `json:"bassGuardDb,omitempty"`
	LimiterEnabled   *bool     `json:"limiterEnabled,omitempty"`
	LimiterThreshold *float64  `json:"limiterThreshold,omitempty"`
	LimiterRelease   *float64  `json:"limiterRelease,omitempty"`

	// ListeningAnim: raw led_anim spec for the listening ring (#263).
	// Carried as raw JSON so this package does not depend on the
	// animation renderer's types.
	ListeningAnim json.RawMessage `json:"listeningAnim,omitempty"`
}

// clampMicGainDb bounds the fixed mic gain to a sane range: 0dB (unity —
// the pre-gain behaviour, bit-exact) up to +42dB. The 24-bit capture holds
// 8 bits (48dB) below the old 16-bit truncation point; beyond +42dB the
// gain is amplifying the capture's own noise floor with no headroom left.
func clampMicGainDb(db int) int {
	if db < 0 {
		return 0
	}
	if db > 42 {
		return 42
	}
	return db
}

// On-device wake word modes.
const (
	OnDeviceOff    = "off"
	OnDeviceShadow = "shadow"
	OnDeviceOn     = "on"

	// AecRefSource values. "auto" detects the hardware loopback and falls
	// back to the software tap; the other two pin it for an A/B.
	AecRefAuto = "auto"
	AecRefHW   = "hw"
	AecRefSW   = "sw"
)

// normaliseOnDevice maps a pushed value onto a known mode. Anything
// unrecognised becomes "off": a device receiving a mode it cannot honour must
// not guess, because the two plausible guesses are "score but do nothing" and
// "start triggering turns", and one of those is a live behaviour change on a
// device that cannot deliver it.
//
// That rule is why firmware predating "on" is safe to leave in the field: it
// normalises the value away and keeps scoring in shadow. The controller does
// not rely on that — it gates the setting on the oww_trigger capability — but
// the device must not depend on the controller being careful.
func normaliseOnDevice(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case OnDeviceShadow:
		return OnDeviceShadow
	case OnDeviceOn:
		return OnDeviceOn
	case "", OnDeviceOff:
		return OnDeviceOff
	default:
		log.Printf("[config] unknown owwOnDevice %q — treating as %q", v, OnDeviceOff)
		return OnDeviceOff
	}
}

// normaliseAecRef keeps an unknown value on the DETECTING path rather than
// pinning one. A typo that pinned "sw" would silently disable the hardware
// reference on every device it reached, and read as the feature not working.
func normaliseAecRef(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case AecRefHW, "on", "true", "1":
		return AecRefHW
	case AecRefSW, "off", "false", "0":
		return AecRefSW
	case "", AecRefAuto:
		return AecRefAuto
	default:
		log.Printf("[config] unknown aecRefSource %q — detecting", v)
		return AecRefAuto
	}
}

// ─── env helpers ──────────────────────────────────────────────────────────────

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		return v == "1" || v == "true" || v == "True"
	}
	return def
}

func envStr(key string, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// clampWakeMic keeps an out-of-range value on the centre mic (0) rather than
// guessing a perimeter mic: the centre is the default for a reason, and a
// typo should land there.
func clampWakeMic(v int) int {
	if v < 0 || v > 6 {
		return 0
	}
	return v
}
