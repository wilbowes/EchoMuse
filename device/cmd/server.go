package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wilbowes/EchoMuse/internal/aec"
	"github.com/wilbowes/EchoMuse/internal/bindings/als"
	internalbuttons "github.com/wilbowes/EchoMuse/internal/bindings/buttons"
	"github.com/wilbowes/EchoMuse/internal/bindings/jack"
	"github.com/wilbowes/EchoMuse/internal/bindings/mic"
	"github.com/wilbowes/EchoMuse/internal/bindings/mixer"
	"github.com/wilbowes/EchoMuse/internal/bindings/speaker"
	"github.com/wilbowes/EchoMuse/internal/bluetooth"
	"github.com/wilbowes/EchoMuse/internal/client"
	"github.com/wilbowes/EchoMuse/internal/config"
	"github.com/wilbowes/EchoMuse/internal/cue"
	"github.com/wilbowes/EchoMuse/internal/listen"
	"github.com/wilbowes/EchoMuse/internal/platform"
	"github.com/wilbowes/EchoMuse/internal/server"
	"github.com/wilbowes/EchoMuse/internal/wakeword"
	"github.com/wilbowes/EchoMuse/internal/wakeword/shadow"
	"github.com/wilbowes/EchoMuse/internal/wifi"
	"github.com/wilbowes/EchoMuse/internal/wifisetup"
	"github.com/wilbowes/EchoMuse/pkg/board"
	pkgbuttons "github.com/wilbowes/EchoMuse/pkg/buttons"
	"github.com/wilbowes/EchoMuse/pkg/led"
	pkgmic "github.com/wilbowes/EchoMuse/pkg/mic"
)

const usage = `usage: server [command]

With no command, runs the EchoMuse device daemon (normally started by
start_server.sh, which restarts it; do not run a second copy by hand).

  version         print the firmware version and build time
  platform-init   apply the board's platform settings, for emOS's boot
  board           print the board and where each part was found; changes nothing
  help            this text
`

func main() {
	// Only a bare invocation runs the daemon. `server --version` used to
	// start a second instance in the foreground, fighting the supervised one
	// for the mic and the controller link, so anything unrecognised is
	// refused rather than ignored.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "platform-init":
			os.Exit(platformInit())
		case "board":
			// Read-only, so it is safe beside a running server: what a
			// tester on a new board pastes back (#541).
			layout := board.CurrentLayout()
			fmt.Printf("board: %s\n", board.IDOf(layout.Board))
			for _, n := range layout.Notes {
				fmt.Println(n)
			}
			fmt.Printf("mute led gpio: %q\n", layout.MuteLEDGPIO)
			for _, ls := range layout.LightSensors {
				fmt.Printf("light sensor: %q (%s, %s)\n", ls.Driver, ls.Attr, ls.Bus)
			}
			fmt.Printf("bluetooth hci: %q\n", layout.HCI)
			os.Exit(0)
		case "version", "--version", "-v":
			built := "unknown"
			if sec, err := strconv.ParseInt(client.BuildUnix, 10, 64); err == nil {
				built = time.Unix(sec, 0).UTC().Format(time.RFC3339)
			}
			fmt.Printf("EchoMuse %s (built %s)\n", client.Version, built)
			os.Exit(0)
		case "help", "--help", "-h":
			fmt.Print(usage)
			os.Exit(0)
		default:
			fmt.Fprintf(os.Stderr, "unknown argument %q\n\n%s", os.Args[1], usage)
			os.Exit(2)
		}
	}
	log.SetOutput(os.Stdout)
	log.Printf("EchoMuse %s starting", client.Version)
	// Before anything dials: emOS has no netd for bionic's resolver.
	platform.UseResolverFor(net.DefaultResolver, platform.Base())

	deviceID := client.GetSerialNo()
	log.Printf("Device ID: %s", deviceID)

	// A WiFi change that never got committed (crash/power cycle mid-switch)
	// is rolled back before anything tries to use the network — same
	// self-healing philosophy as the A/B binary slots.
	wifi.RecoverIfPending()

	// Amazon's WiFi Simple Setup daemon (BLE+WiFi provisioning of
	// neighbouring Amazon devices) is useless on a repurposed device and
	// was caught busy-looping at ~50% CPU / 40% sys on one unit (Office,
	// 2026-07-13 — likely retrying the Bluetooth transport the BLE proxy
	// takes over). Same stock-service takeover as `stop mixer` /
	// `stop acebutton` / `stop ledcontroller` in the hardware bindings.
	// Idempotent: a no-op on boots where init never starts it (Lounge).
	exec.Command("stop", "smarthomewifid").Run()

	// Keep a second CPU core online. procfs, so this has to be re-applied on
	// every start — see applyCoreFloor for why the mic pipeline's 160ms
	// deadline makes it worth doing.
	applyCoreFloor()

	// Which board this is, and where each part the bindings open was found
	// (#541). A part found by its old number instead of by name says so here.
	var boardReport sync.Once
	layout := board.CurrentLayout()
	if layout.Board == nil {
		log.Printf("[board] not identified — using biscuit's layout")
	} else {
		log.Printf("[board] %s", layout.Board.ID)
	}
	for _, n := range layout.Notes {
		log.Printf("[board] %s", n)
	}

	buttonController, err := internalbuttons.NewButtonController()
	if err != nil {
		log.Fatalf("Failed to initialize Button controller: %v", err)
	}

	// A board whose mics this firmware cannot read runs without them as a
	// speaker, rather than exiting into start_server.sh's rollback: no "mic"
	// capability, listen_state degraded with the reason, and the controller
	// starts no turn from the button (em_button.NO_MIC).
	var micIn pkgmic.Microphone
	var micSub pkgmic.Subscribable
	if microphone, err := mic.NewMicrophone(); err != nil {
		log.Printf("[mic] %v — running without microphones", err)
		client.SetMicUnavailable("no microphone this firmware can read — speaker only")
	} else {
		micIn, micSub = microphone, microphone
	}

	// AEC canceller — far end fed by the speaker's echo tap, near end run
	// by the data client on the mono mic stream. Starts disabled; armed by
	// applyAecConfig from env defaults below and on every config push.
	mics := board.CurrentLayout().Mics
	canceller := aec.NewFrame(mics.NumMics(), mics.AECFrame)
	// Before the speaker exists: its write loop feeds the de-aliasing ring
	// from the first period, on the side the loopback carries (#273).
	canceller.SetRefSide(mics.EchoRefSide)

	// The level tap drives the energy-reactive LED ring ("meter" pattern).
	// The Server doesn't exist yet when the speaker starts its pump loop,
	// so the tap goes through an atomic pointer armed just below.
	var srvPtr atomic.Pointer[server.Server]
	pcmSpeaker, err := speaker.NewPcmSpeaker(canceller.WriteFar, func(rms float64) {
		if srv := srvPtr.Load(); srv != nil {
			srv.SetAudioLevel(rms)
		}
	})
	if err != nil {
		log.Fatalf("Failed to initialize PCM Speaker: %v", err)
	}

	s := server.NewServer(buttonController, micIn, pcmSpeaker)
	srvPtr.Store(s)

	// Local duck at the device's own wake crossing, confirmed or released by
	// the controller's duck message (OnDuck below).
	localDuck = speaker.NewLocalDuck(pcmSpeaker.SetDuck, speaker.LocalDuckHold)
	if benchSpeaker != nil {
		benchSpeaker(pcmSpeaker)
	}

	buttonController.SetVolumeCallback(func(direction string) {
		// Inert without a controller: nothing is playing to be louder or
		// quieter, and showing the arc would acknowledge a device that
		// cannot act. The mute button stays live — see Server.SetLinkDown.
		if s.LinkDown() {
			log.Println("[cmd] volume button ignored — no controller session")
			return
		}
		changed := false
		if direction == "up" {
			changed = s.VolumeStepUp()
		} else {
			changed = s.VolumeStepDown()
		}
		// The cue is for the person pressing the physical button. Remote
		// volume changes stay silent, and active voice/music already provides
		// the audible reference this setting exists to supply while idle.
		const playbackTail = 100 * time.Millisecond
		if cue.VolumeButtonPreviewDue(direction, changed, s.VolumeAtMax()) &&
			config.Get().VolumeButtonSoundEnabled() &&
			!pcmSpeaker.VoiceAudible(playbackTail) &&
			!pcmSpeaker.MusicAudible(playbackTail) {
			playVolumeCue(pcmSpeaker, s.VolumeLevel())
		}
	})
	buttonController.SetMuteCallback(func() {
		s.MuteToggle()
	})

	ctx := context.Background()

	dataClient := client.NewDataClient(deviceID, micSub, pcmSpeaker, canceller)
	canceller.SetStatePath(aec.DefaultStatePath) // saved echo path: loaded on the hardware reference
	aec.RemoveLegacyState()
	applyAecConfig(canceller, dataClient) // arm from env defaults before any config push

	// Direction callback — update LED ring to show estimated source angle
	dataClient.OnDirectionChanged(func(angle float64) {
		s.SetDirectionLEDs(angle)
	})
	controlClient := client.NewControlClient(
		deviceID,
		func(leds []led.Led, listening *bool) {
			// A raw frame from the controller supersedes any running
			// device-local animation — stop it so its next tick can't
			// paint over this frame.
			s.StopAnim()
			s.SetLEDs(leds, listening)
		},
		func(lockMic bool, timeout time.Duration) {
			if s.IsMuted() {
				// Mute is device-sovereign — the physical button cannot be
				// overridden remotely. Refuse the controller's mic_start.
				log.Println("[cmd] mic_start from controller rejected — device is muted")
				return
			}
			if lockMic && dataClient.ListenState() == client.ListenWaiting {
				// Before the StopMic below: a turn that StartMic will refuse
				// must not cost the wake stream.
				log.Println("[cmd] turn rejected — no settings from the controller yet")
				return
			}
			// Under private listening the wake stream belongs to the device
			// (see the mic_stop callback), so a button turn's lock_mic must
			// REPLACE it rather than being refused as "already active".
			if lockMic && dataClient.ListenState() != client.ListenStream &&
				!dataClient.TurnStreamActive() {
				dataClient.StopMic()
			}
			dataClient.StartMicWithTimeout(lockMic, timeout)
		},
		func() {
			// Under private listening the wake stream sends nothing, and it
			// is what hears a barge-in over the reply, so the controller's
			// mic_stop ends a button or follow-up turn but never the local
			// listening. A turn's end hands straight back to it.
			//
			// Nor does it touch a SESSION: those end only by id
			// (listen_close). mic_stop carries none, so one crossing a
			// barge-in's oww_wake on the wire would close the new session
			// the controller is about to take.
			// Waiting for the first config is not private listening: whether
			// the wake stream runs is still the controller's to say.
			if st := dataClient.ListenState(); st != client.ListenStream && st != client.ListenWaiting {
				if dataClient.TurnStreamActive() {
					dataClient.StopMic()
					if !s.IsMuted() {
						dataClient.StartMic(false)
					}
				} else {
					// The data plane is down: the turn must not come back
					// with it.
					dataClient.DropTurnIntent()
				}
				return
			}
			dataClient.StopMic()
		},
	)

	// Private-listening sessions (docs/listening.md). The gate ignores any id
	// that is not the open session, so a late message cannot touch a new one.
	controlClient.OnListen(func(kind string, session uint32) {
		switch kind {
		case "listen_ack":
			// The wake sound waits for the ack: it means this Echo won
			// arbitration and has something to talk to, so one that cedes
			// (or has no HA) stays silent. Costs one RTT against playing it
			// at the crossing.
			if dataClient.AckListen(session) {
				playWakeCue(pcmSpeaker)
			}
		case "listen_close":
			// A session the controller closes before confirming a duck is a
			// wake it did not take (ceded, or refused): un-duck the music.
			localDuck.Cancel()
			if dataClient.CloseListen(session) {
				log.Printf("[listen] session %d closed by the controller", session)
			}
		}
	})
	// A turn the device ended itself (no speech) hands back to the wake
	// stream here: nothing else will, under private listening. In stream
	// mode the controller restarts the stream itself, as it always has.
	dataClient.OnTurnEnded(func() {
		if s.IsMuted() || dataClient.ListenState() == client.ListenStream {
			return
		}
		log.Println("[data] turn ended on the device — back to the wake stream")
		dataClient.StartMic(false)
	})
	dataClient.OnListenEnd(func(e listen.End) {
		localDuck.Cancel()
		s.ClearProvisional()
		controlClient.SendListenEnd(e.Session, string(e.Reason))
	})

	// Device-rendered ring animations (led_anim) — the animation engine
	// runs on the device's own ticker, immune to controller/WiFi jitter.
	controlClient.OnLEDAnim(func(raw json.RawMessage) {
		var spec server.AnimSpec
		if err := json.Unmarshal(raw, &spec); err != nil {
			log.Printf("[cmd] bad led_anim spec: %v", err)
			return
		}
		s.StartAnim(spec)
	})

	dataClient.SetPlaybackAudible(func(hold time.Duration) bool {
		return pcmSpeaker.VoiceAudible(hold) || pcmSpeaker.MusicAudible(hold)
	})
	dataClient.SetOpusTurns(func() bool {
		return controlClient.HasFeature(client.FeatureOpusTurns)
	})

	// BLE proxy scanner — passive scan over /dev/stpbt, batches forwarded to
	// the controller on the DATA plane where the controller can read them
	// there, and on the control plane otherwise (#404). Armed from env
	// defaults here and toggled live on config push (bleProxyEnabled,
	// applyBleConfig).
	//
	// The plane is chosen per batch rather than once at registration: the
	// control connection can drop and re-register against a different
	// controller without this callback being rebuilt, and a stale choice
	// would either strand the adverts or put them back on the liveness
	// channel. It is two map reads on a path that runs a few times a second.
	bleScanner := bluetooth.NewScanner(func(batch []bluetooth.Advert) {
		if controlClient.HasFeature(client.FeatureBleAdvertsData) {
			payload, err := json.Marshal(map[string]interface{}{"adverts": batch})
			if err != nil {
				log.Printf("[cmd] ble adverts: marshal failed: %v", err)
				return
			}
			// Dropped rather than falling back: see DataClient.SendBleAdverts.
			dataClient.SendBleAdverts(payload)
			return
		}
		controlClient.SendBleAdverts(batch)
	})
	// Connections for Home Assistant's active proxy (#656). Every Dot reports
	// the same public Bluetooth address, so links use a random static one
	// derived from the serial. The bridge speaks only to a controller that
	// announced ble_connect; to any other, results would be frames it ignores.
	bleScanner.Conns().SetOwnAddress(bluetooth.StaticRandomAddr(deviceID))
	bleBridge := bluetooth.NewBridge(bleScanner.Conns(), func(msg []byte) {
		if controlClient.HasFeature(client.FeatureBleConnect) {
			dataClient.SendBleGatt(msg)
		}
	})
	dataClient.OnBleGatt(func(msg []byte) {
		if controlClient.HasFeature(client.FeatureBleConnect) {
			bleBridge.Handle(msg)
		}
	})
	applyBleConfig(bleScanner, bleBridge)

	// An Echo that has lost its network takes a new one from a phone, over
	// Bluetooth (internal/wifisetup).
	hardware := "unknown board"
	if layout.Board != nil {
		hardware = layout.Board.ID
	}
	// A controller that answers without letting this Echo in (pending, or
	// credentials refused) shows the network is right: it needs pairing.
	var answered atomic.Bool
	reached := func() bool {
		return wifi.Online() && (controlClient.IsConnected() || answered.Load())
	}
	wifiSetup := newWifiSetup(deviceID, client.Version, hardware, reached, s, bleScanner, bleBridge)
	go wifiSetup.Run(ctx)

	// The BLE scan costs this device's WiFi dearly (see Scanner.Yield), so it
	// stops whenever the link carries something that cannot wait: the user's
	// words going up (a button turn, or a private-listening session), a reply
	// coming down, or a shell session (the console, OTA and asset pushes).
	// Polled rather than signalled at each edge: the answer is recomputed from
	// live state every tick, so no missed "done" can leave the proxy silent.
	// Music gets bursts rather than a yield (bluetooth.MusicDuty).
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		duty := bluetooth.NewMusicDuty()
		bleScanner.SetMusicDuty(duty)
		for now := range t.C {
			// Synced music (Sendspin) is music too: it streams for hours
			// and has its own buffer, so it gets the same bursts.
			ssOn, ssLead := sendspinMusic()
			music := duty.Yield(now, pcmSpeaker.MusicArriving() || ssOn,
				max(pcmSpeaker.MusicLead(), ssLead))
			sendspinPoll(pcmSpeaker)
			bleScanner.Yield(music ||
				dataClient.TurnStreamActive() ||
				dataClient.ListenOpen() ||
				pcmSpeaker.VoiceArriving() ||
				controlClient.ShellActive())
		}
	}()

	// A 7 s hold of the action button asks for whatever stands between this
	// Echo and a controller. With none answering, that may be the network
	// (internal/wifisetup); on a network it may as well be pairing, unless it
	// is on the encrypted link (client/pairing.go, #841). The white flash says
	// the hold registered: on a connected device nothing else changes on the
	// ring until an admin approves.
	pairHold := client.NewPairHold(func() bool {
		return controlClient.PairingNeeded() || !wifi.Online()
	}, func() {
		s.Flash(150, 150, 150, 400*time.Millisecond)
		if wifiSetup.Ask() && !wifi.Online() {
			return // nobody to pair with
		}
		controlClient.StartPairing()
	})

	// Button events — forward to controller via control plane
	_, err = buttonController.SubscribeToButton(func(event pkgbuttons.ButtonClickEvent) {
		log.Printf("Button event: clickType=%d down=%v", event.ClickType, event.Down)
		// Ahead of the link-down gate: a device that cannot connect is the one
		// that most needs to ask. The release ending a pairing hold is not
		// forwarded, so it does not also reach HA as a long press.
		if event.ClickType == pkgbuttons.DotClick && pairHold.Event(event.Down) {
			log.Println("[cmd] action button release ended a pairing hold — not forwarded")
			return
		}
		// The press that lets a phone in, on an Echo with no network. On the
		// release, so a pairing hold is not also taken for one.
		if event.ClickType == pkgbuttons.DotClick && !event.Down && wifiSetup.Press() {
			return
		}
		// Inert without a controller session: the dot cannot start a turn
		// with nothing to send it to, and the ring flash CancelVolumeDisplay
		// produces would acknowledge a press that achieves nothing. Dropped
		// here rather than at the binding — the binding is the portable
		// hardware layer and knows nothing about sessions.
		if s.LinkDown() {
			log.Println("[cmd] action button ignored — no controller session")
			return
		}
		// Muted presses are FORWARDED, with the mute state attached, and the
		// controller decides what the gesture is allowed to do. Dropping them
		// here was right while the dot button meant only "start a voice turn";
		// it became wrong when a hold started firing an HA event, because a
		// hold bound to something unrelated to speech then stopped working
		// whenever the mic was muted.
		//
		// This does not weaken mute. The mic_start rejection above is what
		// makes mute sovereign — the controller cannot open the mic while
		// muted however it reads this event, and the ADC is muted in hardware
		// regardless.
		event.Muted = s.IsMuted()
		// A press outranks the volume arc: adjusting volume and immediately
		// pressing the button used to leave the arc holding the ring for the
		// rest of its 2s window, with nothing showing that the device had
		// started listening. Release, not press, so it lines up with the
		// event the controller actually starts a turn on.
		if event.ClickType == pkgbuttons.DotClick && !event.Down {
			s.CancelVolumeDisplay()
		}
		controlClient.SendButton(event)
	})
	if err != nil {
		log.Fatalf("Button subscription failed: %v", err)
	}

	// Disconnected — orange pulse
	//
	// pulseKind is what the ring is CURRENTLY showing, and restarting a pulse
	// that is already running is the bug it exists to prevent. OnDisconnected
	// fires once per reconnect-loop iteration, not once per disconnection —
	// so every retry used to cancel the goroutine mid-cycle and start a new
	// one from phase zero, which is mid-brightness and rising. The ring ran
	// roughly two smooth cycles and then hard-cut back to the middle, at an
	// interval that is not a multiple of the pulse period, so the jump landed
	// somewhere different each time. Reported as "like a poorly repeating
	// gif" and it is exactly that: a loop being restarted, not a loop.
	var (
		pulseCancel context.CancelFunc
		pulseKind   string
	)
	// Watch the ambient light sensor for step changes (a lamp switching on)
	// and report them immediately; the steady-state value rides the ~30s
	// stats tick. No-ops on a device without the sensor.
	//
	// Started here rather than earlier because it captures controlClient,
	// which does not exist until above — and the amd64 build cannot catch
	// that, since this package is excluded from it by build constraints
	// (mic/speaker are ARM-only). Only compile.sh compiles this file.
	go als.Watch(ctx, func(lux int) {
		controlClient.SendAmbientLight(lux)
	})

	// Headphone jack. BOTH directions need work from us, and so does the
	// state the device booted into — accdet acts only on a transition, and
	// Init leaves the internal amp on regardless of what is plugged in.
	// SetJackRouting owns the whole mapping (issue #80 for the removal half,
	// measured against a stock Dot 2026-09-03 for the rest).
	go jack.Watch(ctx, func(inserted bool) {
		pcmSpeaker.SetJackRouting(inserted)
	})
	// Android's audio HAL rewrites the codec on every mediaserver restart —
	// roughly once a minute with a plug inserted — so applying the routing on
	// the jack edge alone holds for about a minute and then the jack goes
	// quiet again. Measured 2026-09-03. Nothing can stop mediaserver (the
	// framework crash-loops without it), so the routing is reconciled instead.
	go pcmSpeaker.WatchJackRouting(ctx)

	controlClient.OnDisconnected(func() {
		answered.Store(false)
		// A turn stream belongs to the controller that started it; the next
		// data connection restores the wake stream, never the turn.
		dataClient.DropTurnIntent()
		// A Bluetooth link's results have nowhere to go now, and a
		// controller that comes back starts from no links.
		bleBridge.DropAll()
		// The controller's duck went with the link: it will not send
		// `duck off` for that turn, so the local duck must not wait for it.
		localDuck.Reset()
		// Stop any device-local animation: the controller that owned it is
		// gone, and the pulse below would otherwise fight its ticker. Safe to
		// repeat — StopAnim only bumps the animator generation, and the pulse
		// paints through SetLEDs rather than the animator, so it is not what
		// this cancels.
		s.StopAnim()
		if pulseKind == "orange" {
			return // already pulsing; restarting is what breaks the cycle
		}
		if pulseCancel != nil {
			pulseCancel()
		}
		pulseCtx, cancel := context.WithCancel(ctx)
		pulseCancel = cancel
		pulseKind = "orange"
		// Ring belongs to the link state from here, and the action/volume
		// buttons go inert. Set BEFORE the pulse starts, or its first frames
		// are swallowed by the mute suppression on a muted device.
		s.SetLinkDown(true)
		sendspinLinkDown(pcmSpeaker)
		go pulseOrange(pulseCtx, s, wifiSetup.Ring, layout.RingLED0)
	})

	// Pending approval — slow white pulse
	controlClient.OnPending(func() {
		answered.Store(true)
		if pulseKind == "white" {
			return
		}
		if pulseCancel != nil {
			pulseCancel()
		}
		pulseCtx, cancel := context.WithCancel(ctx)
		pulseCancel = cancel
		pulseKind = "white"
		// Pending approval is the same condition one step earlier: there is
		// nothing above this device, so the white pulse owns the ring and the
		// buttons do nothing.
		s.SetLinkDown(true)
		sendspinLinkDown(pcmSpeaker)
		go pulseWhite(pulseCtx, s)
	})

	// Refused — a controller answered and would not accept this device's
	// credentials. Orange like disconnected, since it is a link problem, but
	// alternating odd and even LEDs, so it reads differently: this one the
	// owner can fix, by holding the action button 7 s to pair.
	controlClient.OnRefused(func() {
		answered.Store(true)
		s.StopAnim()
		if pulseKind == "refused" {
			return
		}
		if pulseCancel != nil {
			pulseCancel()
		}
		pulseCtx, cancel := context.WithCancel(ctx)
		pulseCancel = cancel
		pulseKind = "refused"
		s.SetLinkDown(true)
		sendspinLinkDown(pcmSpeaker)
		go pulseRefused(pulseCtx, s)
	})

	// Connected — stop pulse, report current mute state, restore ring or hand
	// back to direction arc depending on mute state.
	controlClient.OnConnected(func() {
		// A part opened by its old number, or not found at all, is reported
		// once per process: it is how a kernel that names something
		// differently is learned about from the field (#541).
		boardReport.Do(func() {
			if layout.Board == nil {
				controlClient.SendLog("warn", "[board] not identified — using biscuit's layout")
			}
			for _, p := range layout.Problems {
				controlClient.SendLog("warn", "[board] "+p)
			}
			for _, p := range pcmSpeaker.Problems() {
				controlClient.SendLog("warn", "[board] "+p)
			}
		})
		if pulseCancel != nil {
			pulseCancel()
			pulseCancel = nil
		}
		pulseKind = ""
		// Who runs the output chain is decided by THIS controller's ack, and
		// settled before any of its audio can arrive.
		pcmSpeaker.SetOutputChainActive(controlClient.HasFeature(client.FeatureOutputChain))
		// Session restored: the ring goes back to the controller, the mute
		// ring reasserts below if it applies, and the buttons work again.
		s.SetLinkDown(false)
		// Always report mute state on (re)connect — the controller may have
		// restarted and lost its record of our state. Volume is only
		// reported once the device holds an authoritative level (seeded
		// from config or set locally): the controller persists every
		// volume_state into startupVolume, so reporting the boot-default
		// level here is what used to clobber the saved volume on reboot.
		// On a fresh boot the config push seeds the volume, and Set()'s
		// change callback sends the report instead.
		muted := s.IsMuted()
		controlClient.SendMuteState(muted)
		// The features just arrived on the ack, and a restarted controller
		// has no record of what this device is doing — so resolve and report
		// unconditionally.
		syncListenState(dataClient, controlClient, true)
		if s.VolumeSeeded() {
			controlClient.SendVolumeState(s.VolumeLevel())
		}
		s.StopAnim() // fresh controller session owns the ring from here
		if muted {
			// Orange pulse overwrote the red ring — restore it.
			s.RestoreMuteRing()
		} else {
			s.SetLEDs(allLEDs(0, 0, 0), nil)
			s.LEDModeDirection()
		}
		// Send an immediate stats snapshot so the dashboard populates on
		// (re)connect rather than waiting up to 30s for the first tick.
		go func() {
			st := collectStats()
			st.Ble = bleScanner.Stats()
			st.OwwShadow = shadowStats(dataClient)
			st.AecRef = canceller.RefSource()
			st.Sendspin = sendspinStatus()
			controlClient.SendStats(st)
		}()
		// Deliver any unacknowledged WiFi change outcome (including the
		// "restarted before commit" result RecoverIfPending leaves
		// behind). Not cleared here — the controller's wifi_commit ack
		// does that (wifi.Commit), so a result lost in transit re-sends.
		if r := wifi.PendingResult(); r != nil {
			controlClient.SendWifiResult(r.OK, r.SSID, r.Error)
		}
	})

	// Config applied — apply hardware changes to the mixer, AEC params to
	// the canceller. AEC/BLE read the merged post-Apply snapshot rather than
	// the (partial) message so unmentioned fields keep their values.
	controlClient.OnConfigApplied(func(msg config.ConfigMessage) {
		if controlClient.HasFeature(client.FeatureNotificationCues) {
			notificationCues.Set("wake", msg.NotificationWake)
			notificationCues.Set("processing", msg.NotificationProcessing)
			notificationCues.Set("completion", msg.NotificationCompletion)
			notificationCues.Set("error", msg.NotificationError)
			notificationCues.SetEnabled("processing", msg.NotificationProcessingEnabled)
			notificationCues.SetEnabled("completion", msg.NotificationCompletionEnabled)
			notificationCues.SetEnabled("error", msg.NotificationErrorEnabled)
			notificationCues.SetVolume(msg.NotificationVolume)
		} else {
			notificationCues.Clear()
		}
		applyHardwareConfig(msg)
		s.SetRemoteVolumeArc(config.Get().RemoteVolumeArcEnabled())
		pcmSpeaker.SetResponseGainDB(config.Get().ResponseGainDB())
		// The merged config, not the partial message, for the reason given
		// above. Active is re-read from the ack on every push: a reconnect
		// can land on a controller that does not hand the chain over.
		pcmSpeaker.SetOutputChain(config.Get().OutputChain())
		pcmSpeaker.SetOutputChainActive(controlClient.HasFeature(client.FeatureOutputChain))
		// startupVolume is the controller's persisted record of this
		// device's volume (updated on every volume_state report) — restore
		// it through the Server, not a raw tinymix write: SeedVolume keeps
		// the recorded level in sync and only honours the first push per
		// run, so a reconnect's config can't stomp a live volume change.
		if msg.StartupVolume > 0 {
			s.SeedVolume(msg.StartupVolume)
		}
		applyAecConfig(canceller, dataClient)
		applyBleConfig(bleScanner, bleBridge)
		applySendspinConfig(pcmSpeaker, controlClient, s, deviceID)
		applyShadowConfig(dataClient, controlClient, pcmSpeaker, s)
		syncListenState(dataClient, controlClient, false)
	})

	// Wake sound on request (#120), for wakes outside a private-listening
	// session; the controller sends it only once the wake has won
	// arbitration. A session's wake sound plays on its listen_ack instead.
	controlClient.OnPlayCue(func(name string) {
		switch name {
		case "wake":
			playWakeCue(pcmSpeaker)
		case "processing", "completion", "error":
			if samples, ok := notificationCues.Get(name); ok && len(samples) > 0 {
				pcmSpeaker.PlayNamedCue(name, samples)
			}
		case "stop_processing":
			pcmSpeaker.StopNamedCue("processing")
		default:
			log.Printf("[cue] unknown cue %q — ignored", name)
		}
	})

	// Identify (#860): the dashboard asks which Echo this is, and the device
	// takes the whole ring for its own fixed time.
	controlClient.OnIdentify(s.Identify)

	controlClient.OnSendspinToken(sendspinToken)

	// Speaker flush — barge-in: cut buffered TTS the moment the controller
	// hears the wake word during playback.
	controlClient.OnSpeakerFlush(func() {
		pcmSpeaker.Flush()
	})

	// Music flush — the user genuinely stopped or paused. A voice turn ducks
	// instead and must never send this.
	controlClient.OnMusicFlush(func() {
		pcmSpeaker.FlushMusic()
	})

	// Duck — music is attenuated under a voice turn and restored at the end.
	// The depth is read at duck time rather than latched, so a config change
	// takes effect on the next turn without a restart.
	controlClient.OnDuck(func(on bool) {
		localDuck.Confirm(on)
		if on {
			pcmSpeaker.SetDuck(config.Get().DuckDb)
		} else {
			pcmSpeaker.SetDuck(0)
		}
	})

	// Per-stream playback stats — underrun/period counts reported upstream
	// once per completed TTS stream, persisted against the voice turn.
	pcmSpeaker.OnStreamStats(func(st speaker.StreamStats) {
		// How close the Echo came to hearing a barge-in over this stream.
		// Under private listening nothing else can say: the controller
		// hears no audio during a reply.
		var barge map[string]interface{}
		if sc := dataClient.ShadowScorer(); sc != nil {
			peak, bar, frames := sc.TakeBargeWindow()
			barge = map[string]interface{}{"peak": peak, "bar": bar, "frames": frames}
			log.Printf("[listen] over playback: %d frames at the barge bar %.2f, peak %.3f",
				frames, bar, peak)
		}
		controlClient.SendPlaybackStats(st.Periods, st.Underruns, st, barge)
	})

	// The START of that stream (#203): the first period the speaker actually
	// writes to ALSA, so the controller's Speaking tile and playback meter
	// ring key off the device rather than estimating from the first period
	// they put on the socket — an estimate that leads the speaker by up to
	// the prime window. Only firmware announcing `playback_start` sends it,
	// and the controller only listens on that capability.
	pcmSpeaker.OnPlaybackStart(controlClient.SendPlaybackStarted)

	// WiFi change — the executor owns the whole switch/rollback sequence
	// (internal/wifi); the reconnect gate wants a link made on the new
	// network (NewLink). The outcome
	// is sent as wifi_result with at-least-once delivery: retried on a
	// ticker (and by the OnConnected drain above) until the controller's
	// wifi_commit ack clears it. IsConnected can report true against a
	// half-open TCP connection the interface bounce killed, so a single
	// send is not enough — the very first hardware success vanished that
	// way while the WS looked connected the whole time.
	controlClient.OnWifiChange(func(ssid []byte, psk string) {
		go func() {
			wifi.Change(ssid, psk, controlClient.NewLink())
			for i := 0; i < 30; i++ { // ~5 min, then give up (as the dashboard does)
				r := wifi.PendingResult()
				if r == nil {
					return
				}
				if controlClient.IsConnected() {
					controlClient.SendWifiResult(r.OK, r.SSID, r.Error)
				}
				time.Sleep(10 * time.Second)
			}
		}()
	})
	controlClient.OnWifiCommit(wifi.Commit)
	controlClient.OnWifiScan(func() {
		go func() {
			nets, err := wifi.Scan()
			if err != nil {
				controlClient.SendWifiScanResult(nil, err.Error())
				return
			}
			controlClient.SendWifiScanResult(nets, "")
		}()
	})

	// Beam lock/unlock — controller locks the beamformer onto the speaker's
	// perimeter mic at wake detection (mid-stream, no restart) and releases
	// it at turn end. Requests are consumed by the mic streaming goroutine.
	controlClient.OnBeamLock(func(lock bool) {
		if lock {
			dataClient.RequestBeamLock()
		} else {
			dataClient.RequestBeamUnlock()
		}
	})

	// Mute state change — notify controller so dashboard can reflect it,
	// and stop/restart the mic stream device-side so mute is authoritative
	// regardless of controller state (C5 fix, 2026-07-05 review). Previously
	// only the *controller-initiated* mic_start was refused while muted (see
	// the mic_start callback above) — an already-running stream (e.g. the
	// permanent OWW listening stream) kept running if mute was toggled
	// mid-stream, so audio kept leaving the device while the ring showed
	// red. Note this is a partial fix: it stops audio leaving the device
	// over the network, but does not address the still-open, hardware-
	// unverified half of C5 — whether tinymix ctls 105/106 (chip A only)
	// actually silence the physical ADC path for ch6 and the perimeter
	// mics on chips B–D. That requires an on-device `tinymix -D 0` full
	// dump to confirm the sibling mute controls before touching them (see
	// review C5 fix sequence) — deliberately not guessed at here.
	s.SetMuteChangeCallback(func(muted bool) {
		controlClient.SendMuteState(muted)
		if muted {
			// Reported as muted rather than as the stream stopping, which
			// StopMic would otherwise record.
			dataClient.CloseAnyListen(listen.ReasonMuted)
			dataClient.StopMic()
		} else {
			// Restore the permanent OWW listening stream on unmute — no
			// lock_mic, matching the normal idle state. If the controller
			// also sends its own mic_start around the same time, StartMic
			// is idempotent (ignores the call while already active).
			dataClient.StartMic(false)
		}
	})

	// Volume is applied in software by the speaker; the DAC stays at unity.
	// The hardware echo reference is the bytes written to ALSA, so it is
	// post-volume by construction and the canceller needs no scalar.
	if pcmSpeaker != nil {
		s.SetVolumeApply(pcmSpeaker.SetVolume)
	}
	// Volume change — notify controller so HA entity and dashboard reflect it.
	// Fires on every Set() call: physical button press or future volume_set command.
	s.SetVolumeChangeCallback(func(level int) {
		controlClient.SendVolumeState(level)
		sendspinVolumeChanged(level)
	})

	// Volume set from controller (HA MediaPlayerCommandRequest forwarded down).
	// Calls Set() which applies the volume, updates LEDs, and fires the change
	// callback above — so SendVolumeState fires automatically, closing the loop.
	controlClient.OnVolumeSet(func(level int) {
		s.SetVolume(level)
	})

	// Heap-profile dump on SIGUSR1 — the ~1MB/h leak hunt (2026-07-17).
	// The device accepts no inbound connections, so instead of an HTTP pprof
	// endpoint the profile is written to /tmp and pulled over the shell
	// proxy: `kill -USR1 $(pidof server)` then base64 the file out. A GC
	// runs first so the profile reflects live objects, not garbage awaiting
	// collection. Fixed filenames (2 slots, alternating) so repeated dumps
	// for before/after diffing can't fill /tmp.
	usrCh := make(chan os.Signal, 1)
	signal.Notify(usrCh, syscall.SIGUSR1)
	go func() {
		slot := 0
		for range usrCh {
			runtime.GC()
			path := fmt.Sprintf("/tmp/heap-%d.pprof", slot)
			f, err := os.Create(path)
			if err != nil {
				log.Printf("[pprof] create %s: %v", path, err)
				continue
			}
			if err := pprof.WriteHeapProfile(f); err != nil {
				log.Printf("[pprof] write %s: %v", path, err)
			} else {
				log.Printf("[pprof] heap profile written to %s", path)
			}
			f.Close()
			slot = 1 - slot
		}
	}()

	log.Println("Ready")
	time.Sleep(2 * time.Second)

	go func() {
		if err := controlClient.Run(ctx, dataClient); err != nil && err != context.Canceled {
			log.Printf("Control client stopped: %v", err)
		}
	}()

	// Periodic stats reporter — every 30s. SendStats silently drops when
	// the device is not connected, so this goroutine runs unconditionally.
	// Every 10th tick (~5min) a [mem] line goes to the local log: the
	// process RSS is growing ~1.2MB/h (measured 2026-07-16) and the Go
	// runtime's own accounting is what distinguishes heap growth (leak —
	// HeapAlloc climbs), fragmentation/retained-but-free memory (HeapAlloc
	// flat, HeapSys/RSS climb), and goroutine leaks (goroutines climb).
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		tick := 0
		// Drained only here, on this one goroutine, so LinkLoss needs no lock;
		// the on-connect snapshot above simply leaves the fields unset.
		var upLoss client.LinkLoss
		for range ticker.C {
			st := collectStats()
			st.Ble = bleScanner.Stats()
			st.OwwShadow = shadowStats(dataClient)
			st.AecRef = canceller.RefSource()
			var snaps []client.TCPSnap
			if sn, ok := controlClient.TCPSnapshot(); ok {
				snaps = append(snaps, sn)
			}
			if sn, ok := dataClient.TCPSnapshot(); ok {
				snaps = append(snaps, sn)
			}
			st.TcpUpRetrans, st.TcpUpSegs = upLoss.Drain(snaps...)
			st.Sendspin = sendspinStatus()
			controlClient.SendStats(st)
			if tick%10 == 0 {
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				memLine := fmt.Sprintf("[mem] goroutines=%d heap_alloc=%dKB heap_sys=%dKB heap_idle=%dKB released=%dKB stack=%dKB rss=%dKB num_gc=%d pause_total=%dms",
					runtime.NumGoroutine(),
					ms.HeapAlloc/1024, ms.HeapSys/1024, ms.HeapIdle/1024,
					ms.HeapReleased/1024, ms.StackSys/1024, selfRSSKb(),
					ms.NumGC, ms.PauseTotalNs/1e6)
				log.Print(memLine)
				// Forward to the controller's device_logs too — the local
				// /tmp/server.log is RAM-backed and dies with every reboot,
				// and the 2026-07 leak hunt needed these lines pulled over
				// the shell proxy by hand. One message per ~5min; SendLog
				// silently drops while disconnected, same as SendStats.
				controlClient.SendLog("info", memLine)
			}
			tick++
		}
	}()

	// Graceful shutdown on SIGTERM/SIGINT — both the OTA restart
	// (`kill $PPID` from the deploy shell) and start_server.sh's trap send
	// SIGTERM, so this runs on every normal stop. The speaker Close mutes
	// and disables the amp before the PCM stream tears down: without it,
	// every stop/restart/OTA clicked (amp cut mid-stream) and the amp was
	// left driving an idle DAC while the server was down (audible hiss
	// between OTA slots). Nothing else needs orderly teardown — mic/LED/
	// WS state all reset cleanly on the next start.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	sig := <-sigCh
	log.Printf("Received %v — shutting down (muting output, amp off)", sig)
	bleScanner.SetEnabled(false) // scan off + /dev/stpbt closed so the chip idles
	// "restart", not "shutdown": this is an OTA or a supervisor restart far
	// more often than a power-off, and restart asks the server to redial.
	if c := sendspinPlayer(); c != nil {
		c.Stop("restart")
	}
	pcmSpeaker.Close()
	os.Exit(0)
}

// ─── Hardware stats collection ────────────────────────────────────────────────

// shadowStats drains the on-device wake word counters for this reporting
// window, or nil when shadow mode is off — nil marshals the field away, so the
// controller can tell "off" from "on and saw nothing", which are very different
// answers to "why were there no detections".
func shadowStats(dc *client.DataClient) interface{} {
	sc := dc.ShadowScorer()
	if sc == nil {
		return nil
	}
	st := sc.Drain()
	return map[string]interface{}{
		"frames":    st.Frames,
		"drops":     st.Drops,
		"notReady":  st.NotReady,
		"crossings": st.Crossings,
		"maxScore":  st.MaxScore,
		"threshold": st.Threshold,
		"errors":    st.Errors,
		"lastErr":   st.LastErr,
		"ready":     sc.Ready(),
		// Maxima that explain a drop: the slowest single inference (consumer
		// stalling) against the longest gap between frames arriving (producer
		// bursting). Cheap enough to send every window — two integers on a
		// message that already exists.
		"maxInferMs": st.MaxInferMs,
		"maxGapMs":   st.MaxGapMs,
	}
}

// emmcForStats is the eMMC wear for the stats tick, read at most every six
// hours. An untyped nil when unreadable, so the field is null rather than a
// typed nil the controller would have to tell apart.
func emmcForStats() interface{} {
	if e := platform.EmmcCached(6 * time.Hour); e != nil {
		return e
	}
	return nil
}

func collectStats() client.DeviceStats {
	cpuPct := cpuPercent()
	memUsed, memTotal := memStats()
	stoUsed, stoTotal := storageStats()
	rssi := wifiRSSI()
	tx, rx, txErr, txDrop, rxCrc := netDeltas()
	speed, freq, bssid := linkInfo()
	cpuC, maxC, coreLimit := thermals()
	return client.DeviceStats{
		AmbientLux:       als.Lux(),
		SSH:              client.ReadSSHStatus(),
		CPUTempC:         cpuC,
		MaxTempC:         maxC,
		CoresOnline:      coresOnline(),
		CoresTotal:       coresTotal(),
		ThermalCoreLimit: coreLimit,
		CPUPct:           cpuPct,
		MemUsedMb:        memUsed,
		MemTotalMb:       memTotal,
		StorageUsedMb:    stoUsed,
		StorageTotalMb:   stoTotal,
		WifiRssi:         rssi,
		WifiSsid:         wifi.CurrentSSID(),
		LinkSpeedMbps:    speed,
		WifiFreqMhz:      freq,
		WifiBssid:        bssid,
		TxBytes:          tx,
		RxBytes:          rx,
		TxErrors:         txErr,
		TxDropped:        txDrop,
		RxCrcErrors:      rxCrc,
		Emmc:             emmcForStats(),
	}
}

// ─── Network telemetry ────────────────────────────────────────────────────────

// netCounters holds the previous sysfs read so stats can be reported as
// per-interval deltas. Only collectStats touches it (single stats goroutine).
var netCounters struct {
	tx, rx, txErr, txDrop, rxCrc uint64
	primed                       bool
}

// netDeltas returns tx/rx bytes and error counts accumulated since the
// previous call, read from /sys/class/net/wlan0/statistics/. Plain file
// reads — no process spawn — so this is cheap enough for every stats tick.
// The first call primes the baseline and reports zeros.
func netDeltas() (tx, rx, txErr, txDrop, rxCrc uint64) {
	read := func(name string) uint64 {
		b, err := os.ReadFile("/sys/class/net/wlan0/statistics/" + name)
		if err != nil {
			return 0
		}
		v, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		return v
	}
	ctx, crx := read("tx_bytes"), read("rx_bytes")
	cErr, cDrop, cCrc := read("tx_errors"), read("tx_dropped"), read("rx_crc_errors")

	// delta guards against counter resets (interface bounce) by clamping
	// a negative difference to 0 rather than reporting a huge number.
	delta := func(cur, prev uint64) uint64 {
		if cur < prev {
			return 0
		}
		return cur - prev
	}
	if netCounters.primed {
		tx = delta(ctx, netCounters.tx)
		rx = delta(crx, netCounters.rx)
		txErr = delta(cErr, netCounters.txErr)
		txDrop = delta(cDrop, netCounters.txDrop)
		rxCrc = delta(cCrc, netCounters.rxCrc)
	}
	netCounters.tx, netCounters.rx = ctx, crx
	netCounters.txErr, netCounters.txDrop, netCounters.rxCrc = cErr, cDrop, cCrc
	netCounters.primed = true
	return
}

// linkInfoCache holds the supplicant's last answer and when it was taken.
var linkInfoCache struct {
	speed, freq int
	bssid       string
	at          time.Time
}

// linkInfoInterval — how often wpa_supplicant is asked. PHY rate, band and AP
// change on the scale of minutes, not seconds. Cached values are reused between
// refreshes so every stats message still carries the fields.
const linkInfoInterval = 2 * time.Minute

// linkInfo returns negotiated PHY rate (Mbps), frequency (MHz) and BSSID.
//
// Returns zero values if wpa_supplicant isn't reachable — the fields are
// omitempty, so the controller sees them absent rather than wrong.
func linkInfo() (speed, freq int, bssid string) {
	if time.Since(linkInfoCache.at) < linkInfoInterval {
		return linkInfoCache.speed, linkInfoCache.freq, linkInfoCache.bssid
	}
	linkInfoCache.at = time.Now()

	for _, line := range strings.Split(wifi.SignalPoll(), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			continue
		}
		switch k {
		case "LINKSPEED":
			linkInfoCache.speed = n
		case "FREQUENCY":
			linkInfoCache.freq = n
		}
	}
	for _, line := range strings.Split(wifi.Status(), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "bssid="); ok {
			linkInfoCache.bssid = v
			break
		}
	}
	return linkInfoCache.speed, linkInfoCache.freq, linkInfoCache.bssid
}

// cpuPercent samples /proc/stat twice over 500ms and returns utilisation %.
func cpuPercent() float64 {
	type snap struct{ total, idle uint64 }

	read := func() (snap, bool) {
		f, err := os.Open("/proc/stat")
		if err != nil {
			return snap{}, false
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "cpu ") {
				continue
			}
			fields := strings.Fields(line)[1:] // skip "cpu"
			var vals [8]uint64
			for i := 0; i < len(fields) && i < 8; i++ {
				vals[i], _ = strconv.ParseUint(fields[i], 10, 64)
			}
			// user nice system idle iowait irq softirq steal
			idle := vals[3] + vals[4] // idle + iowait
			total := vals[0] + vals[1] + vals[2] + vals[3] +
				vals[4] + vals[5] + vals[6] + vals[7]
			return snap{total, idle}, true
		}
		return snap{}, false
	}

	s1, ok1 := read()
	time.Sleep(500 * time.Millisecond)
	s2, ok2 := read()
	if !ok1 || !ok2 {
		return 0
	}
	dTotal := float64(s2.total - s1.total)
	if dTotal <= 0 {
		return 0
	}
	dIdle := float64(s2.idle - s1.idle)
	pct := (1 - dIdle/dTotal) * 100
	// Round to one decimal place
	return math.Round(pct*10) / 10
}

// memStats reads /proc/meminfo and returns (used MB, total MB).
func memStats() (usedMb, totalMb int) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	var totalKb, availKb uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		val, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			totalKb = val
		case "MemAvailable:":
			availKb = val
		}
	}
	if totalKb == 0 {
		return 0, 0
	}
	usedKb := totalKb - availKb
	return int(usedKb / 1024), int(totalKb / 1024)
}

// storageStats returns (used MB, total MB) for /data via statfs.
func storageStats() (usedMb, totalMb int) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/data", &st); err != nil {
		return 0, 0
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bfree * bsize
	used := total - free
	const mb = 1024 * 1024
	return int(used / mb), int(total / mb)
}

// selfRSSKb reads the process's resident set size from /proc/self/status —
// the OS's ground truth, against which the Go runtime numbers in the [mem]
// log line are compared. 0 if unreadable.
func selfRSSKb() int {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "VmRSS:" {
			kb, _ := strconv.Atoi(fields[1])
			return kb
		}
	}
	return 0
}

// wifiRSSI reads /proc/net/wireless and returns the signal level in dBm,
// or nil if the interface is not available.
//
// Some kernels encode the level field as a positive offset (0–255) rather
// than signed dBm; values > 0 are adjusted by subtracting 256 to recover
// the actual dBm reading (e.g. 206 → -50 dBm).
func wifiRSSI() *int {
	f, err := os.Open("/proc/net/wireless")
	if err != nil {
		return nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	lineNum := 0
	for sc.Scan() {
		lineNum++
		if lineNum <= 2 {
			continue // skip two header lines
		}
		fields := strings.Fields(sc.Text())
		// fields: [iface status link level noise ...]
		if len(fields) < 4 {
			continue
		}
		// level is fields[3], may have a trailing "."
		rssiStr := strings.TrimRight(fields[3], ".")
		rssi, err := strconv.Atoi(rssiStr)
		if err != nil {
			continue
		}
		// Correct offset encoding used by some kernels
		if rssi > 0 {
			rssi -= 256
		}
		// Sanity check — valid RSSI is roughly -30 to -100 dBm
		if rssi < -120 || rssi > 0 {
			continue
		}
		return &rssi
	}
	return nil
}

// ─── Hardware config ──────────────────────────────────────────────────────────

// applyHardwareConfig sets the mixer controls for fields that map to hardware.
// Called whenever the controller pushes a config message.
func applyHardwareConfig(msg config.ConfigMessage) {
	// Non-nil rather than non-zero: 0 is the bottom of each control's own
	// range and a legitimate setting. Under the old guard the dashboard
	// offered it, the config stored it, and the mic stayed where it was —
	// a control that appeared to work. Absent is still absent, so firmware
	// meeting a controller that omits the key behaves as it always did.
	if msg.AdcDigitalGain != nil {
		g := strconv.Itoa(*msg.AdcDigitalGain)
		for _, adc := range board.CurrentLayout().MicADCs() {
			mixer.Set("ADC_"+adc+" Digital Volume Control", g)
		}
	}
	if msg.AdcMicpga != nil {
		g := strconv.Itoa(*msg.AdcMicpga)
		for _, adc := range board.CurrentLayout().MicADCs() {
			mixer.Set("ADC_"+adc+" MICPGA Volume Ctrl", g)
		}
	}
}

// applyAecConfig pushes the current effective AEC config into the canceller.
// SetParams no-ops when nothing changed, so calling it on every config push
// is free; when delay/tail change it rebuilds the echo state (adaptive
// filter state is meaningless across a timing change anyway).
func applyAecConfig(canceller *aec.Canceller, dataClient *client.DataClient) {
	snap := config.Get().Snapshot()
	enabled := snap.AecEnabled != nil && *snap.AecEnabled
	delayMs := 250
	if snap.AecDelayMs != nil {
		delayMs = *snap.AecDelayMs
	}
	canceller.SetParams(enabled, delayMs, snap.AecTailMs)
	// The reference SOURCE lives on the data client, not the canceller: it
	// is the mic goroutine that extracts ch8 and decides per period whether
	// to hand it over, so that goroutine has to own the switch.
	dataClient.SetAecRefSource(snap.AecRefSource)
}

// applyBleConfig starts/stops the BLE proxy scanner from the current
// effective config. SetEnabled is idempotent, so calling it on every config
// push is free.
// shadowState remembers what the live scorer was built for, so a config push
// that changes neither the mode nor the model does not rebuild it. Rebuilding
// means reloading a 12MB runtime and starting a fresh ~1.28s not-ready window,
// and config pushes arrive on every reconnect — so "idempotent unless something
// changed" is the difference between a stable shadow run and one that is
// perpetually warming up.
var shadowState struct {
	mode    string
	lastErr string
	// built is the words and files the running scorer, its taps and the
	// wake-end templates were read from, so a file installed or replaced
	// later is noticed.
	built shadow.Built
}

// applyShadowConfig starts, stops or re-points on-device wake word scoring from
// the current effective config.
//
// Failure to load is an ordinary condition, not an error state: the runtime and
// models are installed out of band, so "not installed" is what every device
// reports until someone puts them there. It is logged once per distinct reason
// rather than on every config push, and the device carries on with
// controller-side wake word exactly as before.
func applyShadowConfig(dc *client.DataClient, cc *client.ControlClient,
	spk *speaker.PcmSpeaker, srv *server.Server) {
	snap := config.Get().Snapshot()
	mode, model := snap.OwwOnDevice, snap.OwwModel
	threshold := float32(snap.OwwThreshold)
	model2, threshold2 := "", float32(0)
	if snap.OwwModel2 != nil {
		model2 = *snap.OwwModel2
	}
	if threshold2 = float32(snap.OwwThreshold2); threshold2 <= 0 {
		threshold2 = threshold
	}

	if mode == config.OnDeviceOff {
		if dc.ShadowScorer() != nil {
			dc.SetShadowScorer(nil)
			dc.SetWakeEnd(nil)
			dc.SetWakeEnd2(nil)
			log.Printf("[shadow] on-device wake word disabled")
		}
		shadowState.mode, shadowState.lastErr = mode, ""
		return
	}

	// Already running for these words and files: thresholds and the mode
	// change live. The controller installs a file (the streaming embedding,
	// #893; a second word, #112; a re-trained model under its old name,
	// #1444) and then pushes the config, and this is where that takes effect.
	files := shadow.CurrentFiles(model, model2)
	if sc := dc.ShadowScorer(); sc != nil && !shadowState.built.Stale(files) {
		sc.SetThreshold(threshold)
		sc.SetThreshold2(threshold2)
		sc.SetMinFrames(snap.OwwMinFrames)
		if snap.BargeInEnabled != nil && *snap.BargeInEnabled && spk != nil {
			sc.SetBargeThreshold(float32(snap.BargeInThreshold), speakerPlaying(spk))
			sc.SetReplyAudible(replyAudible(spk))
		} else {
			sc.SetBargeThreshold(0, nil)
			sc.SetReplyAudible(nil)
		}
		syncReplyTaps(dc, cc, spk, srv, model, threshold, false)
		if shadowState.mode != mode {
			shadowState.mode = mode
			log.Printf("[shadow] mode now %q (%s)", mode, actsOnCrossings(mode))
		}
		return
	}

	// The mode is read at CROSSING time, not baked in here, so flipping
	// between "shadow" and "on" costs nothing: the scorer is identical in
	// both and rebuilding it would reload a 12MB runtime and open a fresh
	// ~1.28s not-ready window every time someone changed their mind.
	words := [2]string{model, model2}
	sc, err := shadow.Open(model, model2, threshold, func(word int, score, crossed float32, at time.Time) {
		onWakeCrossing(cc, dc, spk, srv, words[word], word, score, crossed, at)
	})
	if err != nil {
		if msg := err.Error(); msg != shadowState.lastErr {
			shadowState.lastErr = msg
			log.Printf("[shadow] not started: %v", err)
		}
		dc.SetShadowScorer(nil)
		dc.SetWakeEnd(nil)
		dc.SetWakeEnd2(nil)
		shadowState.mode = mode
		return
	}
	sc.SetThreshold2(threshold2)
	sc.SetMinFrames(snap.OwwMinFrames)
	// Mirror the controller's barge-in behaviour: while the speaker is
	// streaming its wake bar drops to bargeInThreshold, and a device scoring
	// against the normal threshold would disagree on every barge-in.
	if snap.BargeInEnabled != nil && *snap.BargeInEnabled && spk != nil {
		sc.SetBargeThreshold(float32(snap.BargeInThreshold), speakerPlaying(spk))
		sc.SetReplyAudible(replyAudible(spk))
	}
	if spk != nil && benchScorer != nil {
		benchScorer(sc, spk)
	}
	dc.SetShadowScorer(sc)
	dc.SetWakeEnd(openWakeEnd(model))
	if sc.HasSecond() {
		dc.SetWakeEnd2(openWakeEnd(model2))
	} else {
		dc.SetWakeEnd2(nil)
		// Not loaded, so its file arriving is a change.
		files.Classifier2 = ""
	}
	syncReplyTaps(dc, cc, spk, srv, model, threshold, true)
	shadowState.mode, shadowState.lastErr, shadowState.built = mode, "", files
	bargeNote := "barge-in off"
	if snap.BargeInEnabled != nil && *snap.BargeInEnabled {
		bargeNote = fmt.Sprintf("barge-in bar %.2f", snap.BargeInThreshold)
	}
	log.Printf("[shadow] on-device wake word scoring (%s, threshold %.2f, %s) — %s",
		sc.Info(), threshold, bargeNote, actsOnCrossings(mode))
}

// syncReplyTaps keeps the board's reply taps (MicArray.ReplyTaps) in step
// with the wake scorer: present while barge-in is on, rebuilt with it, and
// otherwise given its thresholds in place. A tap's crossing is the stream's:
// it goes to onWakeCrossing, where a second crossing inside an open session
// is refused.
func syncReplyTaps(dc *client.DataClient, cc *client.ControlClient, spk *speaker.PcmSpeaker,
	srv *server.Server, model string, threshold float32, rebuild bool) {
	snap := config.Get().Snapshot()
	n := board.CurrentLayout().Mics.ReplyTaps
	if n <= 0 || spk == nil || snap.BargeInEnabled == nil || !*snap.BargeInEnabled {
		if len(dc.TapScorers()) > 0 {
			dc.SetTapScorers(nil, nil)
			log.Printf("[taps] off")
		}
		return
	}
	bar := float32(snap.BargeInThreshold)
	tune := func(sc *shadow.Scorer) {
		sc.SetThreshold(threshold)
		sc.SetMinFrames(snap.OwwMinFrames)
		// Fed only while a reply plays, so always at the barge bar.
		sc.SetBargeThreshold(bar, func() bool { return true })
		sc.SetReplyAudible(func() bool { return true })
	}
	if have := dc.TapScorers(); !rebuild && len(have) == n {
		for _, sc := range have {
			tune(sc)
		}
		return
	}
	var scs []*shadow.Scorer
	for i := 0; i < n; i++ {
		// First word only until a second classifier per tap is measured on
		// the Dot 2's CPU (#112).
		sc, err := shadow.Open(model, "", threshold, func(_ int, score, crossed float32, at time.Time) {
			onWakeCrossing(cc, dc, spk, srv, model, 0, score, crossed, at)
		})
		if err != nil {
			log.Printf("[taps] scorer %d not started: %v", i, err)
			for _, s := range scs {
				s.Close()
			}
			dc.SetTapScorers(nil, nil)
			return
		}
		tune(sc)
		scs = append(scs, sc)
	}
	dc.SetTapScorers(scs, func() bool { return spk.VoiceAudible(wakeword.ScoreSpan) })
	log.Printf("[taps] %d more microphones scored during replies", n)
}

// replyStillHeard reports whether a voice reply is queued, arriving or still
// coming out of the speaker.
func replyStillHeard(spk *speaker.PcmSpeaker) bool {
	return spk.VoiceAudible(0) || time.Now().Before(spk.VoiceSoundingUntil())
}

// speakerPlaying is when the wake bar drops to bargeInThreshold: a response,
// an alarm (both on the voice plane) or music. The controller has always
// scored wake-over-music at the barge bar when barge-in is enabled, and this
// is only ever installed when it is; a device that listens privately has to
// apply the rule itself, since the controller no longer hears the stream.
//
// "Playing" runs until the speaker has been quiet for wakeword.ScoreSpan:
// a wake word spoken in the last second of a reply is scored in frames whose
// window still holds the reply's echo, so it needs the lower bar too.
func speakerPlaying(spk *speaker.PcmSpeaker) func() bool {
	return func() bool {
		return spk.VoiceAudible(wakeword.ScoreSpan) || spk.MusicAudible(wakeword.ScoreSpan)
	}
}

// replyAudible is when the scorer applies the reply rules whatever the two
// thresholds are: the voice plane only, never music (shadow.barsLocked).
func replyAudible(spk *speaker.PcmSpeaker) func() bool {
	return func() bool { return spk.VoiceAudible(wakeword.ScoreSpan) }
}

// benchScorer instruments a newly opened scorer; set only in bench builds
// (trace_bench.go), nil in release.
var benchScorer func(*shadow.Scorer, *speaker.PcmSpeaker)

// benchSpeaker is handed the speaker at startup; set only in bench builds
// (play_bench.go).
var benchSpeaker func(*speaker.PcmSpeaker)

// actsOnCrossings describes what a crossing will DO, for the log line. The
// distinction is the whole difference between the two live modes and is not
// otherwise visible on the device.
func actsOnCrossings(mode string) string {
	if mode == config.OnDeviceOn {
		return "triggering turns"
	}
	return "reporting only, not triggering"
}

// wakeCues holds the cue at each level, rendered once: rendering on the wake
// path would put ~12k sin() calls between hearing the wake word and
// confirming it.
var wakeCues = func() map[string][]float64 {
	m := make(map[string][]float64, len(cue.Levels))
	for _, lv := range cue.Levels {
		m[lv] = cue.WakeCue(speakerRate, cue.LevelDBFS(lv))
	}
	return m
}()

var notificationCues cue.CustomBank

// playWakeCue plays a custom sound if set, otherwise the stock tone.
// Both paths obey the existing wake sound switch.
// Anything unrecognised plays medium.
func playWakeCue(spk *speaker.PcmSpeaker) {
	on, level := config.Get().WakeSoundSetting()
	if !on || spk == nil {
		return
	}
	if samples, ok := notificationCues.Get("wake"); ok {
		if len(samples) > 0 {
			spk.PlayNamedCue("wake", samples)
		}
		return
	}
	c, ok := wakeCues[level]
	if !ok {
		c = wakeCues[cue.LevelMedium]
	}
	spk.PlayCue(c)
}

// playVolumeCue previews the newly selected device volume. PlayCue is mixed
// after software volume (so wake sounds can stay absolute), therefore these
// samples carry the device-volume gain themselves, under the law in force.
func playVolumeCue(spk *speaker.PcmSpeaker, level int) {
	if spk == nil {
		return
	}
	spk.PlayCue(cue.VolumeCue(speakerRate, spk.CueGain(level)))
}

// speakerRate mirrors the speaker binding's rate, declared here so this file
// still builds on a host, where the //go:build server binding does not.
const speakerRate = 48000

// onWakeCrossing is what a threshold crossing does, decided fresh each time
// from the current config rather than at scorer-construction time.
//
// Mute is checked HERE, on the device, and that placement is deliberate. Mute
// is device-sovereign: the device already refuses every mic_start while muted
// and the ADC is muted in hardware, so a wake sent while muted could at worst
// start a turn that captures silence. But "at worst" still means the ring
// lights up and HA runs a pipeline because a muted device thought it heard
// something, and there is nothing on the device connecting the two for the
// person watching it happen. The controller-side check stays as well — this is
// the same belt-and-braces as the button path, not a replacement for it.
// crossed is the bar this score actually cleared — the lower barge-in one
// during playback. The controller records it against the turn, and recording
// the nominal threshold instead is what once made every barge-in look like a
// wake that had fired below its own bar.
//
// Under private listening a crossing OPENS A SESSION before it is reported, so
// the audio after the wake word is already on its way when the controller
// reads the wake. A crossing while a session is open is words inside it, not a
// new wake, and is dropped.
// localDuck is set in main before any wake can cross.
var localDuck *speaker.LocalDuck

// wakeName is the word in a log line (#112): a stock name as it is, a custom
// model's file name without its directory or extension.
func wakeName(model string) string {
	return strings.TrimSuffix(filepath.Base(model), ".onnx")
}

func onWakeCrossing(cc *client.ControlClient, dc *client.DataClient,
	spk *speaker.PcmSpeaker, srv *server.Server, model string, word int,
	score, crossed float32, at time.Time) {
	ageMs := time.Since(at).Milliseconds()
	if config.Get().Snapshot().OwwOnDevice != config.OnDeviceOn {
		cc.SendOwwShadowCross(score, ageMs)
		return
	}
	if srv != nil && srv.IsMuted() {
		// Still reported, because a crossing while muted is real data about
		// the detector and shadow mode would have recorded it. It just does
		// not become a turn.
		cc.SendOwwShadowCross(score, ageMs)
		log.Printf("[shadow] wake %.3f suppressed — muted", score)
		return
	}
	if !config.Get().WakeWordOn() {
		cc.SendOwwShadowCross(score, ageMs)
		log.Printf("[shadow] wake %.3f suppressed — wake word off", score)
		return
	}
	var session uint32
	if dc.ListenState() == client.ListenLocal {
		var ok bool
		session, ok = dc.OpenListen(at, word)
		if !ok {
			log.Printf("[listen] wake %.3f (%s) inside open session %d — ignored", score, wakeName(model), session)
			return
		}
		log.Printf("[listen] wake %.3f (%s) opened session %d", score, wakeName(model), session)
	}
	// #263: light the listening ring NOW, from the one place that already
	// knows the wake happened. The crossing used to travel to the controller
	// and wait for leds_listening to come back — measured at +522ms before
	// the animation moved, on a link whose control-plane tail reaches 2s
	// (#139). The controller's own frame lands within an RTT and takes over
	// via StartAnim's generation counter; same pattern as the volume arc,
	// where the device draws immediately and the authoritative state follows.
	// No new arbitration: the LED priority system already handles a newer
	// frame superseding a local one. Only devices that have received a
	// listening spec (config push) can do this; everyone else keeps the old
	// behaviour exactly.
	if srv != nil {
		if raw := config.Get().Snapshot().ListeningAnim; len(raw) > 0 {
			var spec server.AnimSpec
			if err := json.Unmarshal(raw, &spec); err == nil && spec.Pattern != "" {
				srv.StartProvisional(spec)
			}
		}
	}
	// Duck with the ring, not a round trip later. Music only: a reply being
	// barged over is cut, not ducked.
	if spk != nil && localDuck != nil && spk.MusicAudible(0) {
		localDuck.Start(config.Get().DuckDb)
	}
	barge := spk != nil && spk.VoiceAudible(wakeword.ScoreSpan)
	// Cut only a reply still to be heard: queued, arriving or playing out.
	// barge stays true for ScoreSpan after the reply ends (the model's window
	// still holds it), and a cut there flushed a silent speaker.
	if listen.CutReplyOnBarge(spk, barge && replyStillHeard(spk), config.Get().Snapshot().BargeInEnabled) {
		log.Printf("[listen] barge %.3f over the reply — cut here", score)
	}
	level, peak, ok := dc.WakeLevel(at)
	var lv *client.WakeLevel
	if ok {
		lv = &client.WakeLevel{Level: level, Peak: peak}
	}
	cc.SendOwwWake(model, score, crossed, at, session, dc.ListenFloor(), barge, lv)
}

// syncListenState resolves what the device does with its wake stream and
// tells the controller when that changes (always, when force is set). Called
// after every config push and on every connect: those are the only moments
// the mode, the controller's features or the scorer can change.
func syncListenState(dc *client.DataClient, cc *client.ControlClient, force bool) {
	snap := config.Get().Snapshot()
	state, reason := listen.Resolve(
		client.MicUnavailable(),
		config.Get().Configured(),
		snap.OwwOnDevice == config.OnDeviceOn,
		cc.HasFeature(client.FeatureListenSession),
		dc.ShadowScorer() != nil,
		shadowState.lastErr,
	)
	changed := dc.SetListenState(state)
	clips := dc.SetWakeClips(snap.WakeClipUpload != nil && *snap.WakeClipUpload &&
		state == client.ListenLocal &&
		cc.HasFeature(client.FeatureWakeClip))
	if changed || clips || force {
		if err := cc.SendListenState(state, reason, dc.WakeClips()); err != nil {
			log.Printf("[listen] could not report state %s: %v", state, err)
		}
	}
}

func applyBleConfig(scanner *bluetooth.Scanner, bridge *bluetooth.Bridge) {
	snap := config.Get().Snapshot()
	bleOwner.mu.Lock()
	defer bleOwner.mu.Unlock()
	proxy := snap.BleProxyEnabled != nil && *snap.BleProxyEnabled && !bleOwner.setup
	scanner.SetEnabled(proxy)
	sendspinProxy(scanner.Enabled())
	// Connections live inside the scan session, so they need the proxy on.
	bridge.SetEnabled(proxy && snap.BleProxyConnections != nil && *snap.BleProxyConnections)
}

func allLEDs(r, g, b uint8) []led.Led {
	leds := make([]led.Led, 12)
	for i := range leds {
		leds[i] = led.Led{ID: i, R: r, G: g, B: b}
	}
	return leds
}

// ─── LED animations ───────────────────────────────────────────────────────────

// pulsePhase returns the current point in a cycle of `period` that began at
// `start`, as a fraction in [0,1).
//
// Elapsed time, not a step counter: a counter advances one step per tick
// whether or not the tick was on time, so a delayed tick stretches that cycle
// rather than skipping ahead within it — the ring slows down under load and
// never catches up. animator.go's runPulse already works this way.
func pulsePhase(start time.Time, period time.Duration) float64 {
	return math.Mod(float64(time.Since(start))/float64(period), 1.0)
}

// pulseOrange — sine-wave orange pulse while disconnected from server.
//
// Started ONCE per disconnection, not once per reconnect attempt — see
// pulseKind at the OnDisconnected call site. Cancelling and relaunching this
// resets the phase to mid-brightness, which is visible as a stutter.
//
// While the Echo offers WiFi setup, that is what the ring shows instead: it is
// a step on from "no controller", and the one its owner can act on.
func pulseOrange(ctx context.Context, s *server.Server, setup func() wifisetup.Ring, led0 float64) {
	const (
		minBr  = 0.05
		maxBr  = 0.6
		period = 2000 * time.Millisecond
		stepMs = 50
	)
	ticker := time.NewTicker(stepMs * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if leds := setupRing(setup(), start, led0); leds != nil {
				s.SetLEDs(leds, nil)
				continue
			}
			t := pulsePhase(start, period)
			br := minBr + (maxBr-minBr)*(0.5+0.5*math.Sin(2*math.Pi*t))
			s.SetLEDs(allLEDs(uint8(255*br), uint8(40*br), 0), nil)
		}
	}
}

// pulseRefused — orange, odd and even LEDs crossfading against each other,
// while a controller refuses this device's credentials. Same colour as
// pulseOrange (a link problem), different shape (one the owner can fix).
func pulseRefused(ctx context.Context, s *server.Server) {
	const (
		minBr  = 0.03
		maxBr  = 0.6
		period = 1200 * time.Millisecond
		stepMs = 50
	)
	ticker := time.NewTicker(stepMs * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a := 0.5 + 0.5*math.Sin(2*math.Pi*pulsePhase(start, period))
			leds := allLEDs(0, 0, 0)
			for i := range leds {
				w := a
				if i%2 == 1 {
					w = 1 - a
				}
				br := minBr + (maxBr-minBr)*w
				leds[i].R, leds[i].G = uint8(255*br), uint8(40*br)
			}
			s.SetLEDs(leds, nil)
		}
	}
}

// pulseWhite — slow white pulse while pending controller approval.
// Slower and dimmer than orange to be visually distinct.
func pulseWhite(ctx context.Context, s *server.Server) {
	const (
		minBr  = 0.02
		maxBr  = 0.35
		period = 3000 * time.Millisecond // slower than orange
		stepMs = 50
	)
	ticker := time.NewTicker(stepMs * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t := pulsePhase(start, period)
			br := minBr + (maxBr-minBr)*(0.5+0.5*math.Sin(2*math.Pi*t))
			v := uint8(255 * br)
			s.SetLEDs(allLEDs(v, v, v), nil)
		}
	}
}

// ─── Thermals and core hotplug ────────────────────────────────────────────────
//
// Two facts about this SoC make these worth reporting, and they are related.
//
// The MT8163 is a QUAD-core Cortex-A53, but MediaTek's hotplug strategy parks
// cores that are not needed: /sys/devices/system/cpu/online is usually just
// "0". A second core comes online only after utilisation holds above
// /proc/hps/up_threshold (80%) for up_times (2) samples. So a device sitting
// at 54% is not near a ceiling — it is comfortably inside one core's budget
// with three more parked.
//
// That directly undermines cpuPct, which is derived from the aggregate
// /proc/stat line and is therefore a share of ONLINE capacity: the same
// absolute work halves its reported percentage the moment a second core
// appears. Reporting coresOnline alongside it is what makes the number
// interpretable rather than merely available.
//
// Thermals matter for the opposite reason — to show there is nothing to worry
// about, or to show when there is. thermalCoreLimit is the sharpest indicator
// this SoC offers: it is how many cores the thermal governor will currently
// permit, so anything below 4 means throttling has begun, which shows up as
// capacity loss long before a temperature reading looks alarming.

// thermalZones maps a zone type ("mtktscpu") to its temp file. Resolved once —
// the names are stable for the life of the boot, and rescanning 11 sysfs
// directories every 30s to learn nothing would be silly.
var (
	thermalOnce   sync.Once
	thermalByType map[string]string
)

func resolveThermalZones() map[string]string {
	thermalOnce.Do(func() {
		thermalByType = map[string]string{}
		dirs, err := filepath.Glob("/sys/class/thermal/thermal_zone*")
		if err != nil {
			return
		}
		for _, d := range dirs {
			b, err := os.ReadFile(filepath.Join(d, "type"))
			if err != nil {
				continue
			}
			thermalByType[strings.TrimSpace(string(b))] = filepath.Join(d, "temp")
		}
		log.Printf("[thermal] %d zones: %s", len(thermalByType), strings.Join(zoneTypes(), " "))
	})
	return thermalByType
}

func zoneTypes() []string {
	out := make([]string, 0, len(thermalByType))
	for t := range thermalByType {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// readMilliC reads a sysfs temperature (millidegrees C) as degrees.
func readMilliC(path string) (float64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	// Sanity bound: a plausible reading is roughly -20..150C. Some MTK zones
	// report a sentinel (0, or a huge value) when their sensor is not wired,
	// and averaging that into a trend would quietly ruin it — the same reason
	// the RF counters are deliberately not surfaced.
	c := float64(n) / 1000.0
	if c < -20 || c > 150 {
		return 0, false
	}
	return c, true
}

// thermals returns the CPU zone temperature, the hottest zone of any kind, and
// how many cores the thermal governor currently permits.
//
// mtktscpu is the SoC/CPU zone. The hottest-of-all figure is reported too
// because the PMIC and board sensors can run warmer than the CPU, and a device
// in trouble will not necessarily show it on the zone you thought to watch.
func thermals() (cpuC *float64, maxC *float64, coreLimit int) {
	zones := resolveThermalZones()
	if c, ok := readMilliC(zones["mtktscpu"]); ok {
		cpuC = &c
	}
	var hottest float64
	var any bool
	for _, p := range zones {
		if c, ok := readMilliC(p); ok && (!any || c > hottest) {
			hottest, any = c, true
		}
	}
	if any {
		maxC = &hottest
	}
	// /proc/hps/num_limit_thermal — cores the thermal governor allows. Absent
	// on a kernel without MTK HPS, reported as 0 = unknown rather than 0 cores.
	if b, err := os.ReadFile("/proc/hps/num_limit_thermal"); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			coreLimit = n
		}
	}
	return cpuC, maxC, coreLimit
}

// coresOnline counts online CPUs from /sys/devices/system/cpu/online, whose
// format is a range list ("0", "0-3", "0,2-3").
func coresOnline() int {
	b, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		return 0
	}
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(string(b)), ",") {
		if part == "" {
			continue
		}
		lo, hi, found := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		if !found {
			if err1 == nil {
				n++
			}
			continue
		}
		z, err2 := strconv.Atoi(strings.TrimSpace(hi))
		if err1 == nil && err2 == nil && z >= a {
			n += z - a + 1
		}
	}
	return n
}

// hpsCoreFloor is the minimum number of CPU cores kept online.
//
// The MT8163 has four Cortex-A53 cores and MediaTek's hotplug strategy parks
// all but one, bringing a second up only after utilisation holds above
// /proc/hps/up_threshold (80%) for up_times (2) samples. That is a sensible
// default for an idle appliance and a poor one for this workload: the mic
// pipeline has a hard 160ms deadline (the ALSA ring's whole depth) and now
// shares a core with wake word inference that runs in ~31ms bursts. Time-
// slicing those on one core works — measured, zero stalls — but it works with
// no margin for a coincidence, and it depends on hotplug reacting in time to a
// burst that has already started.
//
// A floor of 2 lets the two actually run in parallel, and leaves up_threshold
// to scale to 3 and 4 exactly as before. The cost is one A53 core out of idle,
// which on a mains-powered device sitting at 33C is not a real cost: measured
// +0.3C at the PMIC and no change at the CPU zone.
//
// Set via num_base_perf_serv, which is HPS's core-count FLOOR (the num_limit_*
// files are its ceilings, all 4 here). Deliberately NOT done by writing
// cpu1/online directly: HPS would re-park it within down_times samples, and
// fighting the governor is how you get a setting that appears to work and
// silently stops.
const hpsCoreFloor = 2

// platformInitMarker is how start_server.sh tells a binary that has the
// platform-init mode from one that would ignore the argument and start a
// second server. It greps the binary for this string.
const platformInitMarker = "EM_PLATFORM_INIT_V1"

// platformInit applies the detected board's kernel tuning and exits. emOS only:
// on FireOS the vendor's thermal_manager owns this. An unknown board is not a
// failure — it keeps the kernel defaults, which are the stricter setting.
func platformInit() int {
	fmt.Printf("platform-init (%s) base=%s", platformInitMarker, platform.Base())
	b := board.Detect("")
	fmt.Printf(" board=%s", board.IDOf(b))
	if platform.Base() != platform.EmOS {
		fmt.Println(" — not emOS, nothing to do")
		return 0
	}
	if b == nil || b.Tuning == nil {
		fmt.Println(" — no profile, kernel defaults kept")
		return 0
	}
	lines, err := board.Apply("", b.Tuning)
	for _, l := range lines {
		fmt.Printf(" | %s", l)
	}
	if err != nil {
		fmt.Printf(" — FAILED: %v\n", err)
		return 1
	}
	fmt.Println(" — ok")
	return 0
}

// applyCoreFloor raises the hotplug floor, best-effort.
//
// procfs, so it does not survive a reboot — which is why it lives here, in the
// binary, rather than in a provisioning script: it travels with the firmware
// and re-applies on every start. Absent on a kernel without MTK HPS, in which
// case there is nothing to do and nothing to warn about.
func applyCoreFloor() {
	const path = "/proc/hps/num_base_perf_serv"
	before, err := os.ReadFile(path)
	if err != nil {
		return // not an MTK HPS kernel
	}
	if strings.TrimSpace(string(before)) == strconv.Itoa(hpsCoreFloor) {
		return
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(hpsCoreFloor)), 0o644); err != nil {
		log.Printf("[cpu] could not raise core floor to %d: %v", hpsCoreFloor, err)
		return
	}
	log.Printf("[cpu] core floor %s -> %d (online=%d, hotplug still scales above up_threshold)",
		strings.TrimSpace(string(before)), hpsCoreFloor, coresOnline())
}

// coresTotal is how many cores the SoC has, online or parked. Reported so a
// "1 of 4 online" reads as a power state rather than a one-core device — which
// is how the MT8163's hotplug behaviour gets misread.
func coresTotal() int {
	b, err := os.ReadFile("/sys/devices/system/cpu/present")
	if err != nil {
		return 0
	}
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(string(b)), ",") {
		lo, hi, found := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		if !found {
			if err1 == nil {
				n++
			}
			continue
		}
		z, err2 := strconv.Atoi(strings.TrimSpace(hi))
		if err1 == nil && err2 == nil && z >= a {
			n += z - a + 1
		}
	}
	return n
}
