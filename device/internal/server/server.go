package server

import (
	"golang.org/x/sys/unix"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"

	internalLed "github.com/wilbowes/EchoMuse/internal/bindings/led"
	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/buttons"
	"github.com/wilbowes/EchoMuse/pkg/led"
	"github.com/wilbowes/EchoMuse/pkg/mic"
	"github.com/wilbowes/EchoMuse/pkg/speaker"
)

// ledMode controls which subsystem currently owns the LED ring.
// Higher value = higher priority.
type ledMode int

const (
	ledModeDirection ledMode = iota // beamformer arc — lowest priority
	ledModeSystem                   // controller/mute/pulse — highest priority
)

type Server struct {
	ledController    led.Controller
	ledMu            sync.Mutex
	buttonController buttons.Controller
	mic              mic.Microphone
	speaker          speaker.Speaker
	volume           *volumeController
	mute             *muteController

	ledModeMu sync.Mutex
	ledMode   ledMode

	// baseLEDs stores the controller-set ring state so direction overlay
	// can always be applied fresh on top without accumulating.
	baseLEDs   [12]led.Led
	baseLEDsMu sync.Mutex

	// listeningLEDs is true when the controller has set the solid green
	// listening ring — the only state where direction overlay is shown.
	listeningLEDs bool
	// Optional marker RGB for the current listening frame, guarded by baseLEDsMu.
	directionColor *[3]uint8

	// anim owns the device-rendered ring animation (led_anim messages).
	anim animator

	// linkDown is true while there is no controller session — disconnected
	// or pending approval. Read on the LED paint path and the button paths,
	// written from the connection callbacks; atomic rather than mutexed
	// because it is read per pulse frame (every 50ms) and never in a
	// compound decision with anything else it guards. See SetLinkDown.
	linkDown atomic.Bool

	// flash holds the ring for a one-shot acknowledgement (flash.go).
	flash   flashState
	flashMu sync.Mutex

	// identify is the ring's top layer (identify.go).
	identify   identifyState
	identifyMu sync.Mutex

	// audioLevel holds the live speaker RMS as float64 bits — written by
	// the speaker's ALSA pump via SetAudioLevel, read by the meter anim.
	audioLevel atomic.Uint64

	// volumeSeeded is true once the device has an authoritative volume this
	// run: seeded from the controller's stored startupVolume on the first
	// config push (SeedVolume), or set by any button press / volume_set
	// before that. While false, the device must not report volume_state —
	// the controller persists every report into startupVolume, and a boot-
	// default report would clobber the saved value (the reboot-reset bug).
	volumeSeeded atomic.Bool

	// remoteVolumeArc is the opt-in accessibility setting from config. It is
	// atomic because config pushes and volume commands arrive on independent
	// control callbacks. Physical buttons bypass it and always show the arc.
	remoteVolumeArc atomic.Bool
}

func NewServer(buttonController buttons.Controller, microphone mic.Microphone, speaker speaker.Speaker) *Server {
	server := &Server{
		buttonController: buttonController,
		mic:              microphone,
		speaker:          speaker,
	}

	// Volume controller uses a getter so it handles the nil-during-boot window
	// safely. Painters get the ring behind the identify gate (identify.go).
	server.volume = newVolumeController(server.gatedLED)

	// Mute controller — same LED getter pattern
	server.mute = newMuteController(server.gatedLED, nil)

	// Give volume controller access to mute state so it can restore the red ring
	server.volume.isMuted = func() bool {
		return server.mute.IsMuted()
	}

	// When the volume arc's display window ends, hand the ring back to the
	// last controller-set state (listening/thinking/playing mid-turn, all
	// off when idle). SetLEDs keeps recording frames into baseLEDs during
	// the window — it just doesn't paint them — so this repaint lands on
	// the current animation frame, not a stale one.
	server.volume.onDisplayExpire = func() {
		server.paintBaseLEDs()
	}

	// Restore persisted mute state before the persist hook is wired, so the
	// restore itself doesn't rewrite the file. Mute is device-sovereign —
	// it must come back with or without a controller.
	if st, ok := loadDeviceState(statePath); ok && st.Muted {
		server.mute.RestoreMuted() // ADC only; LEDs painted after init below
	}
	latchMuted := internalLed.PrivacyLatch() && server.mute.restoreFromLatch()
	server.mute.persist = func() {
		saveDeviceState(statePath, deviceState{Muted: server.mute.IsMuted()})
	}
	if latchMuted {
		server.mute.persist()
	}

	go func() {
		uptime, err := getUptime()
		// Reduced from 90 seconds as server is started at the end of the boot cycle anyway.
		minUptime := time.Second * 5

		if err != nil || uptime < minUptime {
			// If we start too soon the native bootup from the echo will break (LEDs will spin forever)
			stillWait := minUptime - uptime
			log.Printf("Uptime is currently at %0.2fs, waiting %0.2fs for LED setup\n", uptime.Seconds(), stillWait.Seconds())
			time.Sleep(stillWait)
		}

		ledController, err := internalLed.NewDefaultController()
		if err != nil {
			log.Fatalf("Failed to initialize LED controller: %v", err)
		}

		server.ledMu.Lock()
		server.ledController = ledController
		server.ledMu.Unlock()
		clearLeds(ledController)

		// Discrete red LED under the mic-off button (GPIO, separate from
		// the ring) — export + off. Non-fatal: an unmuted boot without a
		// button LED is cosmetic, everything else still works.
		if err := internalLed.InitMuteButtonLED(); err != nil {
			log.Printf("Mute button LED init failed: %v", err)
		}

		// A muted state restored from state.json was applied to the ADC
		// before the LED hardware was ready — paint the red ring and
		// button LED now.
		if server.mute.IsMuted() {
			server.mute.showMuteLEDs()
			setMuteButtonLED(true)
		}
		// amz_privacy boots unmuted whatever we restored; gpio-privacy may
		// have changed while we were not running.
		if internalLed.PrivacyLatch() {
			go server.mute.monitorLatch()
		} else {
			server.mute.reconcilePrivacySoon()
		}
	}()

	return server
}

// VolumeStepUp increases volume one step — called by button handler.
// A button press makes the device's level authoritative (see volumeSeeded):
// its change report updates the controller's stored value, and a config
// push arriving later this run must not override it.
func (s *Server) VolumeStepUp() bool {
	s.volumeSeeded.Store(true)
	return s.volume.StepUp()
}

// VolumeStepDown decreases volume one step — called by button handler.
func (s *Server) VolumeStepDown() bool {
	s.volumeSeeded.Store(true)
	return s.volume.StepDown()
}

// SetVolume sets volume to an explicit level (0–volumeMax) — called by a live
// remote source such as the controller, Home Assistant, or Sendspin. The
// opt-in accessibility setting shows the existing cyan arc only when the
// effective level changes to a non-zero value; mute and repeated state syncs
// remain invisible.
func (s *Server) SetVolume(level int) {
	s.volumeSeeded.Store(true)
	level = clampVolumeLevel(level)
	// HA represents mute as volume zero. Do not replace the mute indication
	// with an empty cyan arc and a two-second black hold.
	showRing := s.remoteVolumeArc.Load() && level != 0 && level != s.volume.Get()
	s.volume.Set(level, showRing)
}

// SetRemoteVolumeArc applies the runtime config controlling feedback for live
// remote volume changes. It deliberately does not affect physical buttons or
// the silent boot-time SeedVolume path.
func (s *Server) SetRemoteVolumeArc(enabled bool) {
	s.remoteVolumeArc.Store(enabled)
}

// SeedVolume restores the controller's stored startupVolume — the source of
// truth for volume, kept current by the volume_state echo — on the first
// config push of each run. Applying it on *every* push would race a live
// volume change against a stale config snapshot, and going through Set()
// (rather than the raw tinymix write this replaced) keeps the recorded
// level, HA entity, and hardware in agreement.
func (s *Server) SeedVolume(level int) {
	if s.volumeSeeded.Swap(true) {
		return
	}
	log.Printf("Seeding volume from controller startupVolume=%d", level)
	s.volume.Set(level, false)
}

// VolumeSeeded reports whether the device has an authoritative volume this
// run. Until it does, the connect-time volume_state report is suppressed —
// see the volumeSeeded field comment.
func (s *Server) VolumeSeeded() bool {
	return s.volumeSeeded.Load()
}

// VolumeLevel returns the current volume level (0–volumeMax).
func (s *Server) VolumeLevel() int {
	return s.volume.Get()
}

// VolumeAtMax reports whether a further physical Volume Up press is pinned at
// the top of the supported clean-output range. The button handler uses it to
// replay the preview cue even though the numeric level cannot change.
func (s *Server) VolumeAtMax() bool {
	return s.volume.Get() >= volumeMax
}

// SetVolumeApply wires what applies the volume to the audio (the speaker's
// software volume) and applies the current level immediately.
func (s *Server) SetVolumeApply(fn func(level int)) {
	s.volume.SetApply(fn)
}

// SetVolumeChangeCallback wires a callback invoked when volume changes.
// The callback receives the new level (0–volumeMax).
func (s *Server) SetVolumeChangeCallback(cb func(level int)) {
	s.volume.SetOnVolumeChange(cb)
}

// MuteToggle toggles mic mute state — called by button handler.
func (s *Server) MuteToggle() {
	if internalLed.PrivacyLatch() {
		s.mute.syncLatch(true) // the event reports a change, not a press
		return
	}
	s.mute.Toggle()
}

// SetMuteChangeCallback wires a callback invoked when mute state changes.
func (s *Server) SetMuteChangeCallback(cb func(muted bool)) {
	s.mute.SetOnMuteChange(cb)
}

// IsMuted returns true when the mic is muted — used to block dot button.
func (s *Server) IsMuted() bool {
	return s.mute.IsMuted()
}

// CancelVolumeDisplay releases the volume arc's 2s hold on the ring so a
// turn's listening frame can paint immediately. See volumeController.
func (s *Server) CancelVolumeDisplay() {
	s.volume.CancelDisplay()
}

// RestoreMuteRing re-applies the red mute ring IF the device is muted. Called
// on reconnect to recover the visual state that the orange pulse animation
// overwrote.
//
// The guard is the whole function. Without it this painted a full red ring on
// every reconnect regardless of mute state — and a device pending approval
// reconnects repeatedly, so the pending pulse was interrupted by a red flash
// every time, on a device whose mic was not muted. Seen on 3611NF's first emOS
// boot, 2026-09-06, and read as a fault indicator, which is exactly what a red
// ring means to anyone looking at it.
//
// Every other painter of this ring already checks: server.go's startup path
// gates on IsMuted(), and volume.go's display-expiry gates on isMuted(). This
// was the one that did not.
func (s *Server) RestoreMuteRing() {
	if !s.mute.IsMuted() {
		return
	}
	s.mute.showMuteLEDs()
}

// SetLinkDown records whether the device currently has a controller session.
// True while disconnected AND while pending approval — both mean the same
// thing to everything that reads it: there is nothing above this device.
//
// It governs two things:
//
//   - The RING belongs to the link state. The mute ring is otherwise
//     device-sovereign and suppresses every other paint, which made a muted
//     device that lost its controller sit there showing red — a state that
//     is not merely less useful than the orange pulse, it is wrong, because
//     red says "muted and working". The pulse now paints through mute.
//     RestoreMuteRing on reconnect has always expected exactly this ("orange
//     pulse overwrote the red ring — restore it"); the suppression it was
//     written against is what stopped the pulse ever painting.
//   - The action and volume BUTTONS are inert. Neither can do anything
//     without a controller — the dot cannot start a turn and volume changes
//     a level nothing is playing at — so acknowledging them with a ring
//     flash or an arc invents a working device.
//
// The MUTE button stays live, deliberately. It is the one control that
// works with no controller at all: the ADC mute is hardware and the button
// LED is a GPIO, neither needs the network. Making it inert would also mean
// a user who mutes during an outage gets a live mic back when the controller
// returns, since mute is persisted — a silent privacy surprise, which is
// worse than a ring showing the wrong colour.
func (s *Server) SetLinkDown(down bool) {
	s.linkDown.Store(down)
}

// LinkDown reports whether the device is without a controller session.
func (s *Server) LinkDown() bool {
	return s.linkDown.Load()
}

func clearLeds(ledController led.Controller) {
	numLEDs, err := ledController.GetNumLEDs()
	if err != nil {
		log.Printf("clearLeds: failed to get LED count: %v", err)
		return
	}

	leds := make([]led.Led, numLEDs)
	for i := 0; i < numLEDs; i++ {
		leds[i] = led.Led{
			ID: i,
			R:  0,
			G:  0,
			B:  0,
		}
	}
	if err = ledController.SetLEDs(leds...); err != nil {
		log.Printf("clearLeds: failed to set LEDs: %v", err)
	}
}

func getUptime() (time.Duration, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return time.Duration(0), err
	}
	return time.Second * time.Duration(info.Uptime), nil
}

// SetLEDMode sets the current LED priority mode.
func (s *Server) SetLEDMode(m ledMode) {
	s.ledModeMu.Lock()
	s.ledMode = m
	s.ledModeMu.Unlock()
}

// LEDModeSystem claims the LED ring for system use.
func (s *Server) LEDModeSystem() { s.SetLEDMode(ledModeSystem) }

// LEDModeDirection releases the LED ring back to the beamformer arc.
func (s *Server) LEDModeDirection() { s.SetLEDMode(ledModeDirection) }

// ringLEDFor is the LED nearest angleDeg on a 12-LED ring whose LED 0 sits at
// led0 degrees, both clockwise from 12 o'clock. On both Dots the LEDs straddle
// the hours (225 and 195), so 6 o'clock lands halfway and takes the LED
// clockwise of it: directionLift lights both.
func ringLEDFor(angleDeg, led0 float64) int {
	i := int(math.Floor((angleDeg-led0)/30+0.5)) % 12
	if i < 0 {
		i += 12
	}
	return i
}

// directionLift is how much each LED brightens to point at angleDeg: the LED
// there strongly and its neighbours softly, or, for a direction nearer the gap
// between two LEDs than either, those two alike and nothing else. One bright
// LED is up to 15 degrees off, which on both Dots is every hour: a talker at 6
// o'clock got the LED past it (41C8, Wil, 2026-12-29).
func directionLift(angleDeg, led0 float64) (lift [12]int) {
	near := ringLEDFor(angleDeg, led0)
	// How far past that LED's centre, -15 to 15.
	off := math.Mod(angleDeg-led0-float64(near)*30+720+180, 360) - 180
	next, prev := (near+1)%12, (near+11)%12
	switch {
	case off > 7.5:
		lift[near], lift[next] = 150, 150
	case off < -7.5:
		lift[near], lift[prev] = 150, 150
	default:
		lift[near], lift[next], lift[prev] = 150, 60, 60
	}
	return lift
}

// SetDirectionLEDs overlays a direction marker onto the current LED ring state.
func (s *Server) SetDirectionLEDs(angleDeg float64) {
	if angleDeg < 0 {
		return
	}
	// Same paint suppressions as SetLEDs: the volume arc owns the ring for
	// its display window, the mute ring is device-sovereign, and a flash
	// holds it briefly.
	if s.volume.DisplayActive() || s.mute.IsMuted() || s.flashActive() || s.identifyActive() {
		return
	}

	s.baseLEDsMu.Lock()
	listening := s.listeningLEDs
	base, color := s.baseLEDs, s.directionColor
	s.baseLEDsMu.Unlock()
	if !listening {
		return
	}

	lc := s.gatedLED()
	if lc == nil {
		return
	}

	lift := directionLift(angleDeg, board.CurrentLayout().RingLED0)

	leds := directionFrame(base, lift, color)

	if err := lc.SetLEDs(leds...); err != nil {
		log.Printf("SetDirectionLEDs error: %v", err)
	}
}

// directionFrame blends the marker into its neighbours using the same angular
// weights as the original highlight. Without an override the previous additive
// white highlight is preserved exactly, including the unchanged rest of the ring.
func directionFrame(base [12]led.Led, lift [12]int, color *[3]uint8) []led.Led {
	leds := make([]led.Led, len(base))
	for i, l := range base {
		l.ID = i
		weight := lift[i]
		if color == nil {
			l.R, l.G, l.B = clampAdd(l.R, weight), clampAdd(l.G, weight), clampAdd(l.B, weight)
		} else if weight > 0 {
			blend := func(v, target uint8) uint8 {
				return uint8((int(v)*(150-weight) + int(target)*weight + 75) / 150)
			}
			l.R, l.G, l.B = blend(l.R, color[0]), blend(l.G, color[1]), blend(l.B, color[2])
		}
		leds[i] = l
	}
	return leds
}

// clampAdd adds delta to v, clamping to 255.
func clampAdd(v uint8, delta int) uint8 {
	result := int(v) + delta
	if result > 255 {
		return 255
	}
	return uint8(result)
}

// SetLEDs applies LED state directly — called by the controller client.
//
// Two conditions suppress the hardware paint (state is still recorded in
// baseLEDs so the ring can be restored later):
//   - volume display window: the turn animations repaint continuously, so
//     without this the volume arc survives ~one frame and reads as a
//     glitch. The window's expiry repaints baseLEDs (see onDisplayExpire).
//   - muted: the red ring is device-sovereign. Turns could not previously
//     overlap mute (mic stopped), but mute-terminates-turn (2026-07-10)
//     means the cancelled turn's LED cleanup arrives after the red ring
//     is up — it must not clear it. Unmute clears the ring explicitly.
//
// listeningHint is the controller's explicit "this frame is the listening
// ring" flag (nil from pre-scene controllers). When absent, fall back to
// the historical heuristic — a 12-LED all-green frame — which only works
// for the standard scene.
func (s *Server) SetLEDs(leds []led.Led, listeningHint *bool) {
	s.setLEDsWithDirection(leds, listeningHint, nil)
}

func (s *Server) setLEDsWithDirection(leds []led.Led, listeningHint *bool, direction *[3]uint8) {
	s.LEDModeSystem()
	var listeningRing bool
	if listeningHint != nil {
		listeningRing = *listeningHint
	} else {
		listeningRing = len(leds) == 12
		if listeningRing {
			for _, l := range leds {
				if l.R != 0 || l.B != 0 || l.G == 0 {
					listeningRing = false
					break
				}
			}
		}
	}
	s.baseLEDsMu.Lock()
	for _, l := range leds {
		if l.ID >= 0 && l.ID < 12 {
			s.baseLEDs[l.ID] = l
		}
	}
	s.listeningLEDs = listeningRing
	s.directionColor = nil
	if listeningRing && direction != nil {
		color := *direction
		s.directionColor = &color
	}
	s.baseLEDsMu.Unlock()
	if s.flashActive() || suppressPaint(s.volume.DisplayActive(), s.mute.IsMuted(), s.LinkDown()) {
		return
	}
	s.paintBaseLEDs()
}

// suppressPaint decides whether a ring paint is held back. Pure, so the
// truth table can be tested without hardware — the same reason the
// controller keeps its link-auth and barge decisions out of their callers.
//
//   - volumeActive: the arc owns the ring for its 2s window against
//     animations, which repaint ~every 100ms and would stomp it in one frame.
//   - muted: the red ring is device-sovereign, so a cancelled turn's LED
//     cleanup cannot clear it.
//   - linkDown: ...unless there is no controller, in which case the ring
//     belongs to the link pulse. Red on a device with nothing above it is
//     not less informative than orange, it is false — it says "muted and
//     working". The mute BUTTON's own LED keeps reporting the mic, so
//     nothing about the mute state stops being visible.
func suppressPaint(volumeActive, muted, linkDown bool) bool {
	if volumeActive {
		return true
	}
	return muted && !linkDown
}

// paintBaseLEDs paints the ring from the stored controller state.
func (s *Server) paintBaseLEDs() {
	lc := s.gatedLED()
	if lc == nil {
		return
	}
	s.baseLEDsMu.Lock()
	base := s.baseLEDs
	s.baseLEDsMu.Unlock()
	leds := make([]led.Led, len(base))
	for i := range base {
		leds[i] = base[i]
		leds[i].ID = i
	}
	if err := lc.SetLEDs(leds...); err != nil {
		log.Printf("SetLEDs error: %v", err)
	}
}
