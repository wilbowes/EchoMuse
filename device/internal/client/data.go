package client

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wilbowes/EchoMuse/internal/aec"
	"github.com/wilbowes/EchoMuse/internal/beamformer"
	"github.com/wilbowes/EchoMuse/internal/config"
	"github.com/wilbowes/EchoMuse/internal/listen"
	"github.com/wilbowes/EchoMuse/internal/processor"
	"github.com/wilbowes/EchoMuse/internal/wakeend"
	"github.com/wilbowes/EchoMuse/internal/wakeword/ort"
	"github.com/wilbowes/EchoMuse/internal/wakeword/shadow"
	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/mic"
	"github.com/wilbowes/EchoMuse/pkg/speaker"
)

// ─── Binary frame types ───────────────────────────────────────────────────────

const (
	frameTypeMic     = byte(0x01)
	frameTypeSpeaker = byte(0x02)
	frameTypeEOS     = byte(0x03)
	// Music rides its own frame types so the device can hold it on a second
	// plane and mix it under voice rather than pausing it. An older
	// controller simply never sends these; a newer one only sends them to a
	// device announcing "audio_mix".
	frameTypeMusic    = byte(0x04)
	frameTypeMusicEOS = byte(0x05)
	frameTypeVADEnd   = byte(0x04)
	// frameTypeNoSpeechTimeout signals that the turn ended because no speech
	// was ever detected — distinct from frameTypeVADEnd (speech detected,
	// then ended). Sent when noSpeechTimeout elapses with active==false the
	// entire time. Distinguishing the two lets the controller treat "wake
	// word then silence" (Alexa-equivalent: quietly give up) differently
	// from "spoke, pipeline processed it, HA had nothing to say" — the two
	// cases were previously indistinguishable on the wire, which is also
	// why the controller had no way to short-circuit the former without
	// risking mishandling the latter.
	frameTypeNoSpeechTimeout = byte(0x05)
	// frameTypeBleAdverts carries a batch of scanned BLE advertisements to
	// the controller, as the same JSON body the control plane used to take
	// (#404). It is here rather than there because the control WebSocket is
	// where liveness is measured: SendBleAdverts wrote through connMu on the
	// control connection, the same mutex and TCP stream as the RTT echo and
	// the keepalive pong, so bulk telemetry head-of-line-blocked the channel
	// we judge a device's health on. Measured by crossover on 2026-09-01 —
	// the proxy moved between two Dots on one desk and took the excursions
	// with it, 2.64/min against 2.49/min on different hardware.
	//
	// Only sent when the controller announced `ble_adverts_data` on the ack.
	// An older controller ignores unknown frame types, so sending it
	// unnegotiated would drop every advertisement in silence — a worse fault
	// than the one being fixed.
	frameTypeBleAdverts = byte(0x06)
	// frameTypeListen carries private-listening session audio:
	// [0x07][session u32 BE][seq u16 BE][PCM]. Tagged so the controller can
	// hold audio that beats its session's oww_wake across the two sockets, and
	// drop audio for a session it has already closed. Only sent against a
	// controller announcing listen_session; see docs/listening.md.
	frameTypeListen = byte(0x07)
	// frameTypeBleGatt carries one JSON message of the Bluetooth connection
	// bridge (#656, internal/bluetooth/bridge.go), in EITHER direction:
	// requests down, results and events up. On this plane for the reason the
	// adverts are — the control plane is where liveness is measured, and a
	// notifying peripheral can be chatty. Only used when the device announces
	// `ble_connect` and the controller announces it back.
	frameTypeBleGatt = byte(0x08)
	// frameTypeOpus carries one 80 ms frame of turn audio as one Opus packet:
	// [0x09][session u32 BE][seq u16 BE][speech u8][packet]. speech is this
	// Echo's own score for the frame (turnscore.go). Session 0 is a bounded turn
	// (a button press or a follow-up), which frameTypeMic carries raw; any
	// other is the private-listening session frameTypeListen carries raw. The
	// sequence number is the one that raw frame would have had. Only sent
	// against a controller announcing opus_turns; the always-on wake stream
	// is never encoded, because the controller scores it.
	frameTypeOpus = byte(0x09)
	// frameTypeVoiceOpus is one Opus packet of a voice reply (48 kHz mono),
	// in place of frameTypeSpeaker. Sent only to a device announcing
	// "voice_opus"; the stream still ends with frameTypeEOS.
	frameTypeVoiceOpus = byte(0x09)
	// frameTypeMusicOpus is the same for frameTypeMusic, sent to a device
	// announcing "music_opus".
	frameTypeMusicOpus = byte(0x0A)
	// frameTypeWakeClip is one frame of a wake clip (wakeclip.go):
	// [0x0B][session u32 BE][seq u16 BE][flags][PCM]. Sent only to a
	// controller announcing FeatureWakeClip, with wakeClipUpload on.
	frameTypeWakeClip = byte(0x0B)
)

// Listen states, reported to the controller as listen_state. See
// docs/listening.md, "States an Echo can be in".
const (
	// ListenStream is the always-on wake stream: every frame goes upstream.
	// Controller mode, shadow, and any device that cannot listen privately
	// against this controller.
	ListenStream = listen.StateStream
	// ListenLocal: scored here, nothing sent until a session opens.
	ListenLocal = listen.StateLocal
	// ListenDegraded: private listening was asked for and cannot run (no
	// scorer). Nothing is sent; the button still works. Never falls back to
	// streaming.
	ListenDegraded = listen.StateDegraded
	// ListenWaiting: no config has arrived since the firmware started, so
	// nothing is sent and no turn stream starts. The state at boot.
	ListenWaiting = listen.StateWaiting
)

// ─── WebSocket keepalive (data + control) ─────────────────────────────────────
//
// Neither long-lived socket had transport-level liveness before v2.8.4. The
// data client blocked in ReadMessage with no read deadline and sent no pings,
// so a silently dropped TCP connection (WiFi blip / AP roam — no FIN or RST
// ever delivered) left it half-open forever: connect() never returned, Run()'s
// redial loop never started, and the device kept a zombie data channel — deaf
// and mute — while the control socket kept it looking healthy. Observed
// 2026-07-14: Office wedged this way for 7h; the controller's defensive
// mic_start fired every 10s against a stream writing into the dead socket.
// The control client's app-level pong ticker had the write-side half of the
// same bug: on write error it returned without closing the conn, leaving its
// read loop wedged identically.
//
// Pings prove the full round trip (device → controller → device); the pong
// handler refreshes the read deadline, so a dead path errors the read loop
// out within wsPongWait and the redial loop takes over. Write deadlines bound
// every write so a full kernel send buffer can't hold connMu forever.
const (
	wsPingInterval = 20 * time.Second // WS ping cadence
	wsPongWait     = 45 * time.Second // read deadline; > 2× ping interval
	wsWriteWait    = 10 * time.Second // per-write deadline (frames, identify, pings)
)

// ─── VAD constants ────────────────────────────────────────────────────────────

const (
	vadOwwChunkBytes = 1280 * 2 // 2560 bytes = 80ms

	// prerollBudgetMs is how much pre-gate audio is retained while the VAD
	// gate is closed and flushed upstream the moment it opens. The ring is
	// sized in wall-clock terms because the mic delivers whole ALSA-buffer
	// batches (160ms), not 32ms periods — a fixed batch count would drift
	// with the batch size (the old prerollPeriods=16 was meant as ~512ms of
	// periods but actually held 2.5s of batches). Only applies to lockMic
	// (bounded turn) streams — the always-on wake stream is ungated and
	// sends everything, so OWW always sees a continuous stream. For turns,
	// preroll gives STT the true first phoneme instead of a hard splice at
	// gate-open.
	prerollBudgetMs = 512

	// noSpeechTimeout bounds how long streamMic will wait for speech to
	// ever be detected after a turn starts. If active never becomes true
	// within this window, the turn ends via frameTypeNoSpeechTimeout rather
	// than sitting open indefinitely — mirrors Alexa's behaviour of giving
	// up quickly on a wake word followed by silence, rather than depending
	// on the upstream pipeline's own (much longer, HA VAD-driven) timeout.
	// Only guards the "never spoke" case; once active==true this deadline
	// no longer applies — the existing silenceMax hysteresis owns speech
	// end-of-turn detection from that point on.
	noSpeechTimeout = 5 * time.Second
)

// noSpeechTimeoutForTest overrides noSpeechTimeout when non-zero — set only
// from tests, to avoid needing a real 5s wait per test run. Left at its
// zero value in production; streamMic falls back to the real constant.
var noSpeechTimeoutForTest time.Duration

func effectiveNoSpeechTimeout(timeout time.Duration) time.Duration {
	if noSpeechTimeoutForTest > 0 {
		return noSpeechTimeoutForTest
	}
	if timeout < time.Second || timeout > 15*time.Second {
		return noSpeechTimeout
	}
	return timeout
}

func vadPeriodRMS(mono []byte) float64 {
	n := len(mono) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(mono[i*2:]))
		f := float64(s) / 32768.0
		sum += f * f
	}
	return math.Sqrt(sum / float64(n))
}

// ─── DataClient ───────────────────────────────────────────────────────────────

// Beam lock request states — see DataClient.beamReq.
const (
	beamReqNone   int32 = 0
	beamReqLock   int32 = 1
	beamReqUnlock int32 = 2
)

type DataClient struct {
	lastAudio atomic.Int64 // UnixNano of the last sound the controller sent

	deviceID string
	mic      mic.Subscribable
	spk      speaker.Speaker

	bleGattCallback func([]byte)

	readyCh chan string

	micMu     sync.Mutex
	micActive bool
	micStopCh chan struct{}
	// micConn is the connection the active stream writes to — connect()'s
	// exit cleanup only stops the mic if the stream is its own (see the
	// defer in connect for the zombie-stream incident this guards against).
	micConn *websocket.Conn

	// micWanted is the controller's INTENT, which outlives any one data
	// connection: true from mic_start until mic_stop, across however many
	// drops happen in between. micActive above is the stream's STATE, and
	// the two coming apart is the whole point.
	//
	// Without this the device goes deaf on any data-plane drop that the
	// control plane survives. StartMic has exactly two callers — the
	// controller's mic_start and unmute — so nothing restarted a stream
	// that died with its socket, and the controller had no reconnect event
	// to fire a fresh mic_start from because ITS connection never dropped.
	// Measured twice on Test Echo 1: 34s deaf on 2026-08-29, 41s+ on
	// 2026-08-30, both from a data-plane reset alone. The controller's
	// zombie ladder does eventually repair it, which is why this reads as a
	// slow recovery rather than a dead device — but the device knows it
	// reconnected and can fix it in zero.
	//
	// Mute needs no special case here: muting calls StopMic, which clears
	// this, and a mic_start arriving while muted is refused in cmd/server.go
	// before it ever reaches StartMic.
	micWanted        bool
	micWantedLock    bool
	micWantedTimeout time.Duration
	// micActiveLock is the RUNNING stream's mode, which micWantedLock is
	// not: a bare mic_start landing on a running turn stream records an
	// unlocked intent but leaves the stream locked, and reading the intent
	// as the mode made that stream unstoppable by the private mic_stop.
	micActiveLock bool

	// onTurnEnded is told when a bounded (lockMic) turn stream ENDS ITSELF —
	// the no-speech timeout — rather than being stopped. See turnEndedItself.
	onTurnEnded func()

	// beamReq carries a pending beam lock/unlock request from the control
	// plane to the mic streaming goroutine. Beamformer methods are not safe
	// to call from other goroutines (same reason beam.Unlock is deferred
	// inside streamMic rather than called from StopMic), so the control
	// handler only sets this flag; streamMic consumes it with Swap at the
	// top of each period. Lets the controller lock the beamformer onto the
	// speaker's perimeter mic mid-stream at wake detection — wake-triggered
	// turns don't restart the stream (P0-1), so without this they ran the
	// entire turn on ch6 omni and the mic array did nothing for them.
	beamReq int32

	conn   *websocket.Conn
	connMu sync.Mutex

	beam              *beamformer.Beamformer
	proc              *processor.Processor
	aec               *aec.Canceller
	onDirectionChange func(angle float64)
	directionMu       sync.Mutex

	// shadowScorer scores the always-on wake stream on the device without
	// acting on it (internal/wakeword/shadow), nil when off. Guarded because
	// a config push swaps it from the control goroutine while the mic
	// goroutine is pushing frames into it.
	shadowMu     sync.Mutex
	shadowScorer *shadow.Scorer
	taps         tapScoring // the other mics' scorers during a reply (taps.go)

	// listenGate decides what of the wake stream may leave the device when
	// listenState is ListenLocal. Always present; idle in the other states.
	listenGate *listen.Gate
	// wakeClip is the audio before the last wake, when clips are on.
	wakeClip wakeClip
	// wakeEnd finds where this wake's wake word ended, so the session starts
	// there instead of the fixed listen.WakeLead; nil without templates for
	// the model. Swapped by SetWakeEnd from the config goroutine.
	wakeEnd atomic.Pointer[wakeend.Finder]
	// wakeEnd2 is the second wake word's (#112): its templates are its own.
	wakeEnd2 atomic.Pointer[wakeend.Finder]
	// wakeLevels holds the wake stream's recent frame levels, for the level
	// sent on oww_wake (wakelevel.go).
	wakeLevels  levelRing
	listenState atomic.Value // string
	// onListenEnd reports a session the device closed on its own (deadline,
	// mute, link). Set once at wiring time.
	onListenEnd func(listen.End)
	// canOpusTurns: can the controller decode turn audio as Opus? nil is no.
	canOpusTurns func() bool

	// playbackAudible: has this Echo made a sound of its own within hold?
	// nil is not known. See turnScorer.
	playbackAudible func(hold time.Duration) bool

	// Hardware echo reference detection (#385). Ch8 of the mic capture is a
	// loopback of the device's own playback on biscuit, arriving in the same
	// TDM frame as the mic samples, which makes it a far-end reference that
	// needs no alignment. Touched only from the mic goroutine.
	//
	// DETECTED, NEVER ASSUMED, and the discriminator is deliberately narrow:
	// a reference channel is BIT-EXACT ZERO when nothing is playing and
	// carries audio when something is, and only both facts together confirm
	// it. "Has energy" alone would promote a genuine microphone on a board
	// that wires ch8 differently, and cancelling the near-end against
	// another mic is far worse than not cancelling at all. A board that
	// fails either test simply keeps the software tap.
	// headroom is the board's aecHeadroomFor, fixed at construction.
	headroom float64
	// makeupClipped counts samples clamped giving aecHeadroom back after
	// the canceller; reported with the extraction's own clipping.
	makeupClipped uint64

	hwRefSeenSilent bool
	hwRefSeenAudio  bool
	hwRefOn         bool
	refGaps         int       // locked batches with no reference, given silence
	refLogged       [4]int    // moves, losses, late, gaps at the last [echoref] line
	refLogAt        time.Time // when that line was

	// hwRefMode is the operator's override, config.AecRef{Auto,HW,SW}. It
	// is the ONE field here written from another goroutine — the control
	// plane, on every config push — so it is atomic while the rest stay
	// plain: they are the detector's own state and never leave the mic
	// goroutine.
	hwRefMode atomic.Int32

	// pipeMu serialises access to beam and proc, which hold unsynchronised
	// per-period state (reused analysis buffers, EWMA smoothers, AGC gain).
	// Both are normally touched by a single streamMic goroutine, but a
	// StopMic→StartMic pair (sent after every voice turn) spawns the
	// replacement while the old goroutine may still be draining a period or
	// two — the select on a closed stopCh vs a ready mic channel picks
	// randomly, so the old goroutine can run Process() concurrently with
	// the new one's Lock()/Process(). Uncontended outside that brief
	// overlap, so the cost is a no-op lock per 160ms batch.
	pipeMu sync.Mutex

	// The turn stream's speech gate (speechgate.go). newSpeechStream returns
	// a scorer for one turn, or nil for the RMS threshold; a field so tests
	// can substitute one. vad is the shared Silero session, loaded on first
	// success; vadErr de-duplicates the "not loaded" log line.
	newSpeechStream func() speechScorer
	vadMu           sync.Mutex
	vad             *ort.VAD
	vadErr          string
}

// NewDataClient wires the mic/speaker pipeline. canceller is the shared AEC
// instance — its far-end side is fed by the speaker's echo tap; this client
// runs its near-end side on the mono mic stream. Disabled cancellers pass
// audio through untouched.
func NewDataClient(deviceID string, microphone mic.Subscribable, spk speaker.Speaker, canceller *aec.Canceller) *DataClient {
	d := &DataClient{
		deviceID:   deviceID,
		mic:        microphone,
		spk:        spk,
		readyCh:    make(chan string, 1),
		beam:       beamformer.New(board.CurrentLayout().Mics),
		headroom:   aecHeadroomFor(board.CurrentLayout().Mics),
		proc:       processor.New(),
		aec:        canceller,
		listenGate: listen.New(0, 0, 0),
	}
	d.newSpeechStream = d.sileroStream
	d.listenState.Store(ListenWaiting)
	// Seeded from the env default so a device that never reaches a
	// controller still honours EM_AEC_HW_REF; the first config push
	// supersedes it (SetAecRefSource).
	d.hwRefMode.Store(aecRefModeOf(config.Get().Snapshot().AecRefSource))
	return d
}

// Far-end reference override, as an int so it can be atomic. Mirrors
// config.AecRef{Auto,HW,SW} — converted once on the control goroutine rather
// than string-compared per period on the mic goroutine.
const (
	hwRefAuto int32 = iota
	hwRefForceHW
	hwRefForceSW
)

func aecRefModeOf(v string) int32 {
	switch v {
	case config.AecRefHW:
		return hwRefForceHW
	case config.AecRefSW:
		return hwRefForceSW
	default:
		return hwRefAuto
	}
}

// SetAecRefSource applies the operator's far-end reference override. Called
// from the control goroutine on every config push; a no-op when unchanged.
//
// The SWITCH itself is left to the mic goroutine (noteEchoRef), which owns
// the canceller's source. Flipping it here would race a period already
// mid-flight: ProcessWithRef checks the canceller's own hwRef flag, and
// changing that between the caller's extraction and the call turns a
// perfectly good reference into a "missing or mismatched" pass-through.
func (d *DataClient) SetAecRefSource(v string) {
	mode := aecRefModeOf(v)
	if d.hwRefMode.Swap(mode) == mode {
		return
	}
	log.Printf("[aec] far-end reference source: %s", v)
}

// aecHeadroom is the gain (6dB) the mics are extracted without while the
// canceller is armed, and applyMakeup gives back after it, unless the board
// states its own (board.MicArray.AECHeadroomDb).
const aecHeadroom = 2.0

// aecHeadroomGain is d.headroom, or the default for a client built without
// NewDataClient (a zero would divide the extraction by nothing).
func (d *DataClient) aecHeadroomGain() float64 {
	if d.headroom <= 0 {
		return aecHeadroom
	}
	return d.headroom
}

// aecHeadroomFor is the board's headroom as a linear gain.
func aecHeadroomFor(a board.MicArray) float64 {
	if a.AECHeadroomDb <= 0 {
		return aecHeadroom
	}
	return math.Pow(10, a.AECHeadroomDb/20)
}

// applyMakeup scales S16LE mono in place by g, clamping, and returns how
// many samples it clamped.
func applyMakeup(b []byte, g float64) (clipped uint64) {
	for i := 0; i+1 < len(b); i += 2 {
		v := math.Round(float64(int16(binary.LittleEndian.Uint16(b[i:]))) * g)
		if v > 32767 {
			v = 32767
			clipped++
		} else if v < -32768 {
			v = -32768
			clipped++
		}
		binary.LittleEndian.PutUint16(b[i:], uint16(int16(v)))
	}
	return clipped
}

// noteEchoRef feeds one period of the candidate reference channel to the
// detector and reports whether the hardware path should be used for it.
//
// Confirmation is one-way. Once ch8 has been seen both bit-exact silent and
// carrying audio, it is a reference and stays one: the alternative is a
// device that flips sources mid-stream every time the room goes quiet, which
// throws away a converged filter for nothing.
func (d *DataClient) noteEchoRef(ref []byte) bool {
	switch d.hwRefMode.Load() {
	case hwRefForceSW:
		// Reversible, unlike the auto latch below: this is somebody running
		// an A/B, and a pin that could not be undone without a reboot would
		// make the comparison a one-way trip.
		if d.hwRefOn {
			d.hwRefOn = false
			d.aec.SetHardwareRef(false)
		}
		return false
	case hwRefForceHW:
		if !d.hwRefOn {
			d.hwRefOn = true
			d.aec.SetHardwareRef(true)
		}
		return true
	}
	if d.hwRefOn {
		return true
	}
	if ref == nil {
		return false
	}
	silent := true
	for _, b := range ref {
		if b != 0 {
			silent = false
			break
		}
	}
	if silent {
		d.hwRefSeenSilent = true
	} else {
		d.hwRefSeenAudio = true
	}
	if d.hwRefSeenSilent && d.hwRefSeenAudio {
		d.hwRefOn = true
		d.aec.SetHardwareRef(true)
		log.Printf("[aec] ch8 confirmed as the playback loopback " +
			"(bit-exact silent when idle, audio when playing) — " +
			"using the frame-aligned hardware reference")
		return true
	}
	return false
}

// playbackHold is how long after its loopback goes quiet a Dot 3 still counts
// as playing, for the ring's direction: a microphone batch is up to 160ms old
// when it arrives, and the room rings on after the speaker stops.
const playbackHold = 500 * time.Millisecond

// loopbackRef is the aligned reference for this batch from a microphone
// whose board has a separate loopback (mic.EchoAligned), or (nil, false) on
// every other board. A nil reference with true means the aligner has not
// found the delay (the capture loop feeds its search, so it is warm before a
// turn starts); mono is only measured for its length.
func (d *DataClient) loopbackRef(raw, mono []byte) ([]byte, bool) {
	ea, ok := d.mic.(mic.EchoAligned)
	if !ok || ea.EchoAligner() == nil {
		return nil, false
	}
	if d.hwRefMode.Load() == hwRefForceSW {
		return nil, true
	}
	idx, ok := ea.BatchIndex(raw)
	if !ok {
		return nil, true
	}
	al := ea.EchoAligner()
	ref := al.Take(idx, len(mono)/2)
	ref, filled := fillRefGap(ref, al.Locked(), len(mono))
	if filled {
		d.refGaps++
	}
	if al.Locked() && time.Since(d.refLogAt) > time.Minute {
		g := [4]int{al.Moves, al.Losses, al.Late, d.refGaps}
		if g != d.refLogged {
			d.refLogged, d.refLogAt = g, time.Now()
			log.Printf("[echoref] offset %d, moves %d, losses %d, late %d, gaps filled %d",
				al.Offset(), g[0], g[1], g[2], g[3])
		}
	}
	return ref, true
}

// fillRefGap gives a locked aligner's missing reference (late, or gone from
// the ring) as n bytes of silence, so the canceller stays on the loopback.
// Returning nil there dropped to the software tap and back, rebuilding the
// canceller each time: hundreds of times an hour on 41C8 at idle, so every
// reply began from the saved path and took ~10s to converge (2026-11-19).
// Unlocked stays nil: no delay, no reference.
func fillRefGap(ref []byte, locked bool, n int) ([]byte, bool) {
	if ref != nil || !locked {
		return ref, false
	}
	return make([]byte, n), true
}

// useLoopbackRef moves the canceller between the aligned loopback and the
// software tap. Reversible both ways, unlike noteEchoRef's latch: the
// aligner lets go when it loses the delay, and a rebuilt filter costs a
// few seconds of playback, where an unaligned one cancels nothing.
func (d *DataClient) useLoopbackRef(on bool) {
	if on == d.hwRefOn {
		return
	}
	d.hwRefOn = on
	d.aec.SetRefClean(on) // echoref low-passes it; nothing for dealias to repair
	d.aec.SetHardwareRef(on)
	if on {
		log.Printf("[aec] loopback aligned (offset %d samples) — using it as the reference",
			d.mic.(mic.EchoAligned).EchoAligner().Offset())
	} else {
		log.Printf("[aec] loopback not aligned — software tap until it is")
	}
}

// OnDirectionChanged registers a callback invoked when the estimated dominant
// source direction changes. Called from the mic streaming goroutine — keep it fast.
// SetShadowScorer installs (or removes, with nil) the on-device wake word
// scorer. Any previous scorer is closed, which releases its ONNX Runtime
// sessions — a config push that changes the wake model rebuilds it, and
// leaking a set of sessions per change would be a slow death on a device with
// 1GB of storage and less RAM.
//
// Returns the scorer it replaced, already closed, purely so callers can log the
// transition.
func (d *DataClient) SetShadowScorer(s *shadow.Scorer) {
	d.shadowMu.Lock()
	old := d.shadowScorer
	d.shadowScorer = s
	d.shadowMu.Unlock()
	if old != nil {
		old.Close()
	}
	if s == nil {
		d.SetTapScorers(nil, nil)
	}
}

// ShadowScorer returns the active scorer, or nil.
func (d *DataClient) ShadowScorer() *shadow.Scorer {
	d.shadowMu.Lock()
	defer d.shadowMu.Unlock()
	return d.shadowScorer
}

// SetListenState switches between streaming, private listening and degraded.
// Leaving ListenLocal closes any open session. Returns whether it changed.
func (d *DataClient) SetListenState(state string) bool {
	old, _ := d.listenState.Swap(state).(string)
	if old == state {
		return false
	}
	if old == ListenLocal {
		d.endListen(d.listenGate.CloseAny(listen.ReasonStopped))
		d.wakeClip.drop()
	}
	log.Printf("[listen] state %s -> %s", old, state)
	return true
}

// ListenState is the state currently in force.
func (d *DataClient) ListenState() string {
	s, _ := d.listenState.Load().(string)
	return s
}

// OnTurnEnded registers the callback for a turn stream that ended itself.
// It runs on its own goroutine, after the stream is marked inactive.
func (d *DataClient) OnTurnEnded(cb func()) { d.onTurnEnded = cb }

// turnEndedItself retires a turn the DEVICE ended, and hands the mic back.
//
// The controller's instruction was "stream this turn", and the turn is over,
// so the instruction is spent: left standing, the next reconnect's resumeMic
// restores a turn stream nobody asked for, which times out in turn. And under
// private listening nothing else hands back to the wake stream — the mic_stop
// handler does so only while a turn stream is still running, which by the
// time it arrives it is not. Both together left VVV deaf from a follow-up
// turn nobody answered until the process restarted (2026-09-22 06:29:28).
//
// Called with the stream already inactive, so a StartMic from the callback
// cannot be refused as "already active".
func (d *DataClient) turnEndedItself() {
	d.micMu.Lock()
	d.micWanted, d.micWantedLock = false, false
	d.micWantedTimeout = 0
	d.micMu.Unlock()
	if cb := d.onTurnEnded; cb != nil {
		go cb()
	}
}

// OnListenEnd registers the callback for sessions the device closes itself.
func (d *DataClient) OnListenEnd(cb func(listen.End)) { d.onListenEnd = cb }

// OpenListen opens a session for a wake whose crossing frame was captured at
// crossAt. ok is false when not listening privately or a session is already
// open — in the second case the wake is words inside an open session.
//
// With a wake-end finder the session starts where the wake word ended; the
// search runs here, on the scorer's goroutine and outside the gate's lock,
// before the session exists. Without one, or when it has no answer, the fixed
// WakeLead.
func (d *DataClient) OpenListen(crossAt time.Time, word int) (session uint32, ok bool) {
	if d.ListenState() != ListenLocal {
		return 0, false
	}
	lead, how := listen.WakeLead, "fixed"
	finder := d.wakeEnd.Load()
	if word == 1 {
		finder = d.wakeEnd2.Load()
	}
	if f := finder; f != nil {
		l, cost, found := f.Lead(d.listenGate.Recent(crossAt))
		if found {
			lead, how = l, "found"
		} else {
			how = "fixed, no wake end found"
		}
		if cost >= 0 {
			how += fmt.Sprintf(", match cost %.3f", cost)
		}
	}
	// Taken before the session empties the ring.
	var clip []byte
	if d.wakeClip.enabled() {
		clip = d.listenGate.Before(crossAt, listen.DefaultRing)
	}
	session, ok = d.listenGate.OpenLead(crossAt, time.Now(), lead)
	if ok {
		d.wakeClip.offer(session, clip)
		log.Printf("[listen] session %d starts %dms before the crossing frame's end (%s)", session, lead.Milliseconds(), how)
	}
	return session, ok
}

// SetWakeEnd installs (or removes, with nil) the wake-end finder for the
// current wake word model, closing the one it replaces.
func (d *DataClient) SetWakeEnd(f *wakeend.Finder) {
	if old := d.wakeEnd.Swap(f); old != nil && old != f {
		old.Close()
	}
}

// SetWakeEnd2 is SetWakeEnd for the second wake word (#112).
func (d *DataClient) SetWakeEnd2(f *wakeend.Finder) {
	if old := d.wakeEnd2.Swap(f); old != nil && old != f {
		old.Close()
	}
}

// routeWakeFrame decides what of one wake-stream frame leaves the device
// (docs/listening.md): in ListenStream every frame is sent; in ListenLocal
// only an open session's audio, through the gate; in ListenDegraded,
// ListenWaiting or any unknown state, nothing, though the gate still sees the frame so its noise
// floor stays current. Only ListenStream sends unconditionally.
// Split out of streamMic so the privacy rules are testable without a mic or
// a socket (listen_routing_test.go): "nothing ever falls back to streaming"
// was enforced by review alone until then.
func (d *DataClient) routeWakeFrame(state string, chunk []byte, at time.Time,
	send func([]byte), sendListen func(uint32, []byte)) {
	switch state {
	case ListenLocal:
		out, session, end := d.listenGate.Push(chunk, at)
		d.endListen(end)
		for _, f := range out {
			sendListen(session, f)
		}
	case ListenStream:
		send(chunk)
	default:
		// ListenDegraded, ListenWaiting, or any state this build does not
		// know: nothing leaves (fail closed). The gate still tracks the floor.
		d.listenGate.Push(chunk, at)
	}
}

// ListenOpen reports whether a private-listening session is streaming the
// user's words to the controller.
// quietFor is long enough for anything already sent here to have been heard:
// music is fed up to about 5 s ahead.
const quietFor = 30 * time.Second

// Quiet reports whether nobody is talking to this Echo or listening to it.
func (d *DataClient) Quiet() bool {
	return !d.ListenOpen() && !d.advertsYieldToTurn() && time.Since(time.Unix(0, d.lastAudio.Load())) >= quietFor
}

func (d *DataClient) ListenOpen() bool {
	_, open := d.listenGate.IsOpen()
	return open
}

// AckListen and CloseListen apply the controller's listen_ack / listen_close.
// Both ignore a session that is not the open one.
func (d *DataClient) AckListen(session uint32) bool   { return d.listenGate.Ack(session) }
func (d *DataClient) CloseListen(session uint32) bool { return d.listenGate.Close(session) }

// CloseAnyListen ends whatever session is open, reporting it.
func (d *DataClient) CloseAnyListen(r listen.Reason) {
	// Muted, link lost or stopped: a waiting wake clip goes with it, session
	// open or not.
	d.wakeClip.drop()
	d.endListen(d.listenGate.CloseAny(r))
}

// ListenFloor is the room noise floor tracked by the gate (RMS, 0..1).
func (d *DataClient) ListenFloor() float64 { return d.listenGate.Floor() }

// WakeLevel is the level and peak (dBFS, mic gain removed) of the wake word
// whose last frame was stamped at; ok is false once that frame is gone.
func (d *DataClient) WakeLevel(at time.Time) (level, peak float64, ok bool) {
	return d.wakeLevels.measure(at)
}

func (d *DataClient) endListen(e *listen.End) {
	if e == nil {
		return
	}
	log.Printf("[listen] session %d closed on the device: %s", e.Session, e.Reason)
	if e.Reason == listen.ReasonAckTimeout {
		d.wakeClip.drop() // the controller never took this wake
	}
	if d.onListenEnd != nil {
		d.onListenEnd(*e)
	}
}

func (d *DataClient) OnDirectionChanged(cb func(angle float64)) {
	d.directionMu.Lock()
	d.onDirectionChange = cb
	d.directionMu.Unlock()
}

func (d *DataClient) NotifyReady(serverAddr string) {
	select {
	case d.readyCh <- serverAddr:
	default:
		select {
		case <-d.readyCh:
		default:
		}
		d.readyCh <- serverAddr
	}
}

// beamStep decides one batch's beam lock from the pending request. local is
// a wake stream listening locally, where the lock follows the listen session:
// a lock with no session open is ignored, and the session closing unlocks.
func beamStep(req int32, local, open, wasOpen bool) (lock, unlock bool) {
	switch req {
	case beamReqLock:
		lock = !local || open
	case beamReqUnlock:
		unlock = true
	}
	if local && wasOpen && !open {
		lock, unlock = false, true
	}
	return lock, unlock
}

// RequestBeamLock asks the running mic stream to lock the beamformer onto
// the best perimeter mic (respecting BeamformingEnabled config). Safe to call
// from any goroutine; consumed by streamMic on its next period. A later
// request overwrites an unconsumed earlier one.
func (d *DataClient) RequestBeamLock() {
	atomic.StoreInt32(&d.beamReq, beamReqLock)
}

// RequestBeamUnlock asks the running mic stream to release the beam lock and
// return to ch6 omni. Safe to call from any goroutine.
func (d *DataClient) RequestBeamUnlock() {
	atomic.StoreInt32(&d.beamReq, beamReqUnlock)
}

// SendBleAdverts writes one batch of scanned advertisements to the data plane
// as a frameTypeBleAdverts frame. Returns false when the batch was not sent,
// which the caller uses to decide nothing further — adverts are ephemeral and
// there is no retry worth building for them.
//
// Two refusals, both deliberate:
//
//   - No connection. The batch is DROPPED, never failed back to the control
//     plane. Falling back would put bulk telemetry onto the liveness channel
//     exactly when the link is already struggling, which is the fault this
//     moved to avoid. The device's own scanner will not go quiet for longer
//     than emitGlobalMaxSilence (30s) and Home Assistant retires a scanner
//     after 90s of silence, against a data reconnect measured in seconds.
//   - A BOUNDED TURN is streaming (lockMic). A turn's audio is worth more
//     than a beacon refresh Home Assistant tolerates for 195 seconds, and a
//     turn lasts seconds, so nothing downstream notices.
//
// The second one must test lockMic and NOT micActive, and the difference is
// the whole proxy. The always-on wake stream is exactly that — always on, for
// every device scoring its wake word controller-side — so `micActive` is true
// essentially permanently and gating on it drops every batch forever, with no
// error at either end. That is the silent failure the ack negotiation exists
// to prevent, one branch below it.
//
// It is a narrow rule on purpose. An advert batch is a few hundred bytes
// against ~32KB/s of mic audio, so the yield buys little; the control plane
// suffered because adverts contended for `connMu` with the keepalive pong and
// because RTT is MEASURED on that stream, and neither is true here. This is
// admission control, not a scheduler: within one TCP stream a frame already
// written cannot be preempted, so the only real choice is what to write and
// when.
// advertsYieldToTurn reports whether a BOUNDED turn is streaming, in which
// case adverts wait. Split out so the decision can be tested without a
// socket — and because testing a copy of it in the test file would pass
// while this one said something else.
func (d *DataClient) advertsYieldToTurn() bool {
	d.micMu.Lock()
	defer d.micMu.Unlock()
	// micActive alone is NOT the question: the always-on wake stream keeps it
	// true permanently on any device scoring controller-side.
	return d.micActive && d.micActiveLock
}

func (d *DataClient) SendBleAdverts(payload []byte) bool {
	if d.advertsYieldToTurn() {
		return false
	}

	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.conn == nil {
		return false
	}
	frame := make([]byte, 1+len(payload))
	frame[0] = frameTypeBleAdverts
	copy(frame[1:], payload)
	d.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	if err := d.conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		log.Printf("[data] ble adverts: send error: %v", err)
		// Same reasoning as streamMic's sendFrame: a write error leaves the
		// gorilla conn permanently broken, so close it and let Run() redial
		// rather than waiting out the read deadline.
		d.conn.Close()
		return false
	}
	return true
}

// OnBleGatt registers the receiver for ble-gatt frames from the controller.
// It is called on the data plane's read loop and must not block.
func (d *DataClient) OnBleGatt(cb func([]byte)) { d.bleGattCallback = cb }

// SendBleGatt writes one bridge message to the controller. Unlike an advert
// batch it never yields to a turn: a result is owed to a request, and a
// dropped one leaves Home Assistant waiting out its own timeout. It is a few
// hundred bytes.
func (d *DataClient) SendBleGatt(payload []byte) bool {
	d.connMu.Lock()
	defer d.connMu.Unlock()
	if d.conn == nil {
		return false
	}
	frame := make([]byte, 1+len(payload))
	frame[0] = frameTypeBleGatt
	copy(frame[1:], payload)
	d.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	if err := d.conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
		log.Printf("[data] ble gatt: send error: %v", err)
		d.conn.Close()
		return false
	}
	return true
}

// StartMic starts the wake stream, or with lockMic a turn stream.
//
// Before the first config (ListenWaiting) a turn stream is refused: it sends
// whatever the listen state is. The wake stream may start, because
// routeWakeFrame sends none of it, and it must be remembered: a controller in
// streaming mode can ask before its config lands and does not ask again.
func (d *DataClient) StartMic(lockMic bool) {
	d.StartMicWithTimeout(lockMic, 0)
}

func (d *DataClient) StartMicWithTimeout(lockMic bool, timeout time.Duration) {
	// Here rather than in StartMic: every start comes through this one.
	if lockMic && d.ListenState() == ListenWaiting {
		log.Println("[data] StartMic: turn refused — no settings from the controller yet")
		return
	}
	d.micMu.Lock()
	defer d.micMu.Unlock()
	// Recorded BEFORE either early return, so an instruction that cannot be
	// carried out right now is carried out when it can be. That covers the
	// boot race as well as reconnects: the controller's first mic_start can
	// beat the data connection into existence, which logs "no connection
	// yet" and then waits for the controller to ask again — 39 seconds on
	// 2026-08-30's boot.
	d.micWanted, d.micWantedLock = true, lockMic
	d.micWantedTimeout = timeout
	if d.micActive {
		log.Println("[data] StartMic: already active — ignoring")
		return
	}
	d.connMu.Lock()
	conn := d.conn
	d.connMu.Unlock()
	if conn == nil {
		log.Println("[data] StartMic: no connection yet — will start on connect")
		return
	}
	d.micActive = true
	d.micActiveLock = lockMic
	d.micStopCh = make(chan struct{})
	d.micConn = conn
	go d.streamMic(conn, d.micStopCh, lockMic, timeout)
	log.Println("[data] Mic streaming started")
}

// resumeMic restores the stream on a new data connection when the
// controller's standing instruction is to stream.
//
// Reads the intent under micMu and releases it before calling StartMic,
// which takes the same lock — the alternative is a StartMic variant that
// assumes the lock is held, and two entry points into the stream-start path
// is how the ownership guards around micConn got subtle in the first place.
// The window between the two acquisitions is harmless: a StopMic landing in
// it clears micWanted and StartMic's own micActive check makes a double
// start a no-op.
func (d *DataClient) resumeMic() {
	d.micMu.Lock()
	want, lockMic, active := d.micWanted, d.micWantedLock, d.micActive
	timeout := d.micWantedTimeout
	d.micMu.Unlock()
	if !want || active {
		return
	}
	log.Println("[data] restoring mic stream on the new connection")
	d.StartMicWithTimeout(lockMic, timeout)
}

func (d *DataClient) StopMic() {
	d.stopMic()
	// A session cannot outlive the stream carrying it. After the unlock:
	// reporting it writes to the control plane.
	d.CloseAnyListen(listen.ReasonStopped)
}

// DropTurnIntent forgets that a bounded (lockMic) turn was wanted, keeping
// whether a stream is wanted at all. A turn belongs to the controller that
// started it: once that controller or its mic_stop is gone, restoring the turn
// stream on the next connection streamed speech with nothing left to stop it
// (persona review 2026-12-19). Called when the control link drops and when a
// private-mode mic_stop finds no turn stream running.
func (d *DataClient) DropTurnIntent() {
	d.micMu.Lock()
	d.micWantedLock = false
	d.micWantedTimeout = 0
	d.micMu.Unlock()
}

// TurnStreamActive reports whether a bounded (lockMic) turn is streaming.
func (d *DataClient) TurnStreamActive() bool {
	d.micMu.Lock()
	defer d.micMu.Unlock()
	return d.micActive && d.micActiveLock
}

func (d *DataClient) stopMic() {
	d.micMu.Lock()
	defer d.micMu.Unlock()
	// Cleared even when no stream is running, and that is the point: a
	// mic_stop (or a mute) arriving while the data plane is down must
	// cancel the intent, or the next connect would restore a stream the
	// controller has already asked to end.
	d.micWanted = false
	if !d.micActive {
		return
	}
	close(d.micStopCh)
	d.micActive = false
	// beam.Unlock() is deferred inside streamMic — always runs on the mic
	// goroutine, eliminating the data race with Process() and Lock().
	log.Println("[data] Mic streaming stopped")
}

func (d *DataClient) Run(ctx context.Context) error {
	var lastAddr string
	for {
		var addr string
		if lastAddr == "" {
			// No previous address — block until control signals us.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case addr = <-d.readyCh:
			}
		} else {
			// Lost connection — retry same addr after 5s, or use new addr
			// immediately if control signals one (e.g. controller moved).
			select {
			case <-ctx.Done():
				return ctx.Err()
			case addr = <-d.readyCh:
			case <-time.After(5 * time.Second):
				addr = lastAddr
			}
		}
		// Drain any stale addr queued while we were connected.
		select {
		case addr = <-d.readyCh:
		default:
		}
		lastAddr = addr
		log.Printf("[data] Connecting to %s", addr)
		if err := d.connect(ctx, addr); err != nil && err != context.Canceled {
			log.Printf("[data] Connection lost: %v — retrying", err)
		}
	}
}

// connect dials baseURL+"/data" — baseURL ("ws://…" or "wss://…") comes
// from the control client via NotifyReady, so both planes always ride the
// same listener. Credentials are re-read per dial (see tlscreds.go).
func (d *DataClient) connect(ctx context.Context, baseURL string) error {
	creds := loadLinkCreds()
	dialer, err := creds.dialerFor(baseURL)
	if err != nil {
		return err
	}
	conn, _, err := dialer.DialContext(ctx, baseURL+"/data", creds.headerFor(baseURL))
	if err != nil {
		return err
	}
	defer conn.Close()

	identifyBytes, _ := json.Marshal(map[string]string{
		"type":      "identify",
		"device_id": d.deviceID,
	})
	// Send identify BEFORE publishing conn — same ordering fix as the control
	// client's register message. StartMic can fire independently of controller
	// timing (unmute calls StartMic(false) from the button goroutine); once
	// d.conn is visible, streamMic's sendFrame writes under connMu, and this
	// unlocked write racing it would be a concurrent write on the same
	// gorilla conn (panics).
	conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	if err := conn.WriteMessage(websocket.TextMessage, identifyBytes); err != nil {
		return err
	}
	log.Printf("[data] Identified as %s", d.deviceID)

	d.connMu.Lock()
	d.conn = conn
	d.connMu.Unlock()

	// Exit cleanup is ownership-guarded (2026-07-16): the control client
	// cancels this connection's context and spawns a replacement data.Run on
	// every control reconnect, so by the time this defer runs a replacement
	// connection may already be live with its own mic stream — an unguarded
	// close(micStopCh)/conn=nil here would kill the *new* stream / unpublish
	// the *new* conn. (Observed as the Office zombie-stream incident: the
	// unguarded half of this bug was the reverse case — see the ctx watcher
	// below.)
	defer func() {
		d.micMu.Lock()
		owned := d.micActive && d.micConn == conn
		if owned {
			close(d.micStopCh)
			d.micActive = false
		}
		d.micMu.Unlock()
		// A session's audio rode this connection; it cannot continue on the
		// next one, whose first frames the controller would read as new.
		if owned {
			d.CloseAnyListen(listen.ReasonLink)
		}
		// The same holds for playback: a stream's EOS cannot arrive on the
		// next connection, and one left open holds the wake bar down and
		// makes a later stop swallow the next stream (2026-10-23).
		if d.spk != nil {
			d.spk.AbandonStreams(time.Now())
		}

		d.connMu.Lock()
		if d.conn == conn {
			d.conn = nil
		}
		d.connMu.Unlock()
	}()

	// Restore the stream the previous connection took with it. Placed after
	// the publish above because StartMic reads d.conn, and after the defer
	// so a connection that dies immediately still cleans up.
	//
	// Deliberately NOT conditional on this being a reconnect: on a first
	// connect micWanted is false unless a mic_start already arrived and
	// could not be served, which is exactly the case worth serving.
	d.resumeMic()

	// Keepalive — see the wsPingInterval block comment. Deadline refreshes
	// all happen on this (the read) goroutine: the pong handler runs inside
	// ReadMessage, and the per-message refresh below covers connections busy
	// with speaker traffic.
	conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})
	done := make(chan struct{})
	defer close(done)

	// Context watcher — cancellation must tear down an ESTABLISHED
	// connection, not just abort a dial. The control client cancels this
	// context on every control-WS reconnect; before this watcher existed,
	// a control-only drop (data TCP path still healthy) left this
	// connection — and its mic stream — alive as a zombie: the stream held
	// micActive against a socket the controller had already superseded, so
	// every subsequent mic_start was refused with "already active" and the
	// device was deaf to wake words until something sent mic_stop (Office,
	// 2026-07-16, 4.7h). Closing conn errors the read loop out; the exit
	// defer then releases the mic stream for the replacement connection.
	go func() {
		select {
		case <-done:
		case <-ctx.Done():
			log.Println("[data] context cancelled — closing connection")
			conn.Close()
		}
	}()

	go func() {
		ticker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				// WriteControl is safe concurrently with WriteMessage
				// (gorilla's documented exception), so no connMu here — a
				// mic-frame write wedged on a full send buffer can't block
				// the ping that would detect the dead path.
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait)); err != nil {
					log.Printf("[data] keepalive ping failed: %v — closing connection", err)
					conn.Close() // unblock the read loop now, not at the read deadline
					return
				}
			}
		}
	}()

	var voice, music *voiceOpus
	if d.spk != nil {
		voice = newVoiceOpus(d.spk.PumpDecoded)
		defer voice.close()
		music = newVoiceOpus(d.spk.PumpMusicDecoded)
		defer music.close()
	}

	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(wsPongWait))
		if msgType != websocket.BinaryMessage || len(data) == 0 {
			continue
		}
		if data[0] != frameTypeBleGatt {
			d.lastAudio.Store(time.Now().UnixNano())
		}
		switch data[0] {
		case frameTypeSpeaker:
			if len(data) > 1 && d.spk != nil {
				if err := d.spk.PumpPeriod(data[1:]); err != nil {
					log.Printf("[data] PumpPeriod error: %v", err)
				}
			}
		case frameTypeVoiceOpus:
			if voice != nil {
				if err := voice.packet(data[1:]); err != nil {
					log.Printf("[data] reply audio error: %v", err)
				}
			}
		case frameTypeEOS:
			log.Println("[data] Speaker: end of stream")
			if d.spk != nil {
				if err := voice.end(); err != nil {
					log.Printf("[data] reply audio error: %v", err)
				}
				d.spk.EndStream()
			}
		case frameTypeMusic:
			if len(data) > 1 && d.spk != nil {
				if err := d.spk.PumpMusic(data[1:]); err != nil {
					log.Printf("[data] PumpMusic error: %v", err)
				}
			}
		case frameTypeMusicOpus:
			if music != nil {
				if err := music.packet(data[1:]); err != nil {
					log.Printf("[data] music error: %v", err)
				}
			}
		case frameTypeMusicEOS:
			log.Println("[data] Music: end of stream")
			if d.spk != nil {
				if err := music.end(); err != nil {
					log.Printf("[data] music error: %v", err)
				}
				d.spk.EndMusicStream()
			}
		case frameTypeBleGatt:
			if cb := d.bleGattCallback; cb != nil && len(data) > 1 {
				cb(append([]byte(nil), data[1:]...))
			}
		default:
			log.Printf("[data] Unknown binary frame type: 0x%02x", data[0])
		}
	}
}

// streamMic subscribes to the mic, runs the processing pipeline, and streams
// binary frames to the controller. The always-on wake stream (!lockMic) is
// ungated and AGC-free: every period is sent, continuously. Bounded turn
// streams (lockMic) keep the VAD gate, preroll ring, end-of-speech sentinels,
// and no-speech timer.
func (d *DataClient) streamMic(conn *websocket.Conn, stopCh <-chan struct{}, lockMic bool, timeout time.Duration) {
	if d.mic == nil {
		log.Println("[data] streamMic: no mic")
		return
	}

	// Clear micActive on exit regardless of why we stopped — StopMic, stopCh
	// signal, or ALSA stream death. Without this, a mic death leaves micActive=true
	// and StartMic silently refuses to restart.
	//
	// Ownership check (2026-07-06): only clear micActive if this goroutine is
	// still the current stream. StopMic→StartMic in quick succession (the
	// controller sends that pair after every voice turn) spawns a replacement
	// goroutine while this one is still draining its last few periods;
	// without the check, this defer then stamped micActive=false over the
	// replacement's true, and the NEXT mic_start spawned a second concurrent
	// stream that no StopMic could ever reach (micStopCh no longer points at
	// it). Leaked gated streams are silent while idle but transmit during
	// speech — every utterance reached the controller twice (STT heard
	// "turn on on the on the office…") and their VADEnd sentinels cleared
	// the OWW chunk buffer, progressively killing wake detection until the
	// process restarted. d.micStopCh is compared against our own stopCh as
	// the identity token: they're equal only if no StartMic ran after us.
	endedItself := false
	defer func() {
		d.micMu.Lock()
		owner := d.micStopCh == stopCh
		if owner {
			d.micActive = false
		}
		d.micMu.Unlock()
		if owner && endedItself {
			d.turnEndedItself()
		}
		// Unlock the beam only while still the current stream: if a
		// replacement stream has already started (StopMic→StartMic pair),
		// the beam belongs to it — this goroutine's late Unlock would
		// otherwise land after the replacement's Lock() and silently drop
		// the new turn onto ch6 omni. The replacement's own exit unlocks
		// instead (Unlock on an unlocked beam is a no-op, so the wake
		// stream's unconditional unlock stays harmless).
		if owner {
			d.pipeMu.Lock()
			d.beam.Unlock()
			d.pipeMu.Unlock()
		}
		log.Println("[data] streamMic: exited")
	}()

	// Claim a clean beam: a superseded stream skips its unlock (see the
	// exit defer), so a lock left behind by the previous turn is released
	// here — otherwise a lockMic turn replaced by the wake stream would
	// leave the wake stream on the old turn's perimeter mic with the
	// baseline frozen. Fresh stream = fresh gain, same reasoning
	// (Processor.ResetAGC — without it, a gain crushed by TTS echo
	// persists into the next listening stream).
	d.pipeMu.Lock()
	d.beam.Unlock()
	if lockMic {
		lockSnap := config.Get().Snapshot()
		turnBeamEnabled := lockSnap.BeamformingEnabled != nil && *lockSnap.BeamformingEnabled
		d.beam.Lock(turnBeamEnabled)
		// No wake word, so nobody has spoken yet: nothing to point at.
		d.beam.DropDirection()
	}
	d.proc.ResetAGC()
	d.pipeMu.Unlock()

	// Speech gate for a bounded turn: Silero when loaded, else the RMS
	// threshold. The wake stream warms the session in the background so the
	// first turn does not pay for loading it.
	var speechDet speechScorer
	var speechPeak float32
	if lockMic {
		speechDet = d.newSpeechStream()
	} else {
		go d.loadSilero()
	}

	ch := d.mic.Subscribe()
	defer d.mic.Unsubscribe(ch)

	cfg := config.Get()

	speechCount := 0
	silenceCount := 0
	active := false
	everActive := false // true once active has been true at least once this turn
	buf := make([]byte, 0, vadOwwChunkBytes*4)
	// preroll ring — processed mono periods captured while the gate is
	// closed, oldest first. Flushed into buf at gate open, cleared while
	// active. Slices are retained (not copied): Process() returns a fresh
	// allocation each period, so nothing aliases them.
	preroll := make([][]byte, 0, prerollBudgetMs/160+1) // capacity hint at the real batch cadence
	var seqNum uint16
	var periodCount uint64  // periodic RMS diagnostic
	var sessionWasOpen bool // listen session open at the previous batch (beam lock rule below)
	var lastClipped uint64  // clip count at last diag line

	// Memoized linear mic gain — recomputed only when the config dB value
	// changes (config push mid-stream). Sentinel forces computation on the
	// first period.
	gainDb := -1
	gainLin := 1.0

	// On-device shadow scoring. Reset at stream start because a
	// StopMic/StartMic pair happens after every voice turn and the detector
	// must not splice across the gap.
	//
	// The pointer is re-read PER FRAME below, not captured here. It used to be
	// captured, on the reasoning that a stream which began before a config
	// change could keep using the scorer it started with — but a config change
	// CLOSES that scorer, so the stream went on feeding a dead one and the
	// newly installed scorer never saw a single frame. Wake word detection
	// then stayed dead until the next StartMic, which only follows a voice
	// turn, which could not happen because the wake word was dead.
	if sc := d.ShadowScorer(); sc != nil {
		sc.Reset()
	}

	writeFrame := func(frame []byte) {
		d.connMu.Lock()
		conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
		err := conn.WriteMessage(websocket.BinaryMessage, frame)
		d.connMu.Unlock()
		if err != nil {
			log.Printf("[data] streamMic: send error: %v", err)
			// Any write error leaves a gorilla conn permanently broken —
			// close it so connect()'s read loop unblocks and Run() redials
			// immediately instead of waiting out the read deadline.
			conn.Close()
		}
	}
	// Turn audio as Opus where the controller can decode it (turnopus.go).
	turnOpus := &turnEncoder{newScorer: d.turnScorer}
	defer turnOpus.close()
	sendFrame := func(payload []byte) {
		frame := make([]byte, 3+len(payload))
		frame[0] = frameTypeMic
		binary.BigEndian.PutUint16(frame[1:3], seqNum)
		seqNum++
		copy(frame[3:], payload)
		writeFrame(frame)
	}
	// Session audio numbers its frames per session, from 0, so a gap inside
	// one session is visible to the controller.
	var listenSession uint32
	var listenSeq uint16
	sendListenFrame := func(session uint32, payload []byte) {
		if session != listenSession {
			listenSession, listenSeq = session, 0
		}
		if frame := turnOpus.frame(d.opusTurns(), session, listenSeq, payload); frame != nil {
			listenSeq++
			writeFrame(frame)
			return
		}
		frame := make([]byte, 7+len(payload))
		frame[0] = frameTypeListen
		binary.BigEndian.PutUint32(frame[1:5], session)
		binary.BigEndian.PutUint16(frame[5:7], listenSeq)
		listenSeq++
		copy(frame[7:], payload)
		writeFrame(frame)
	}

	// sendTurnFrame is sendFrame for the audio of a bounded turn.
	sendTurnFrame := func(payload []byte) {
		if frame := turnOpus.frame(d.opusTurns(), 0, seqNum, payload); frame != nil {
			seqNum++
			writeFrame(frame)
			return
		}
		sendFrame(payload)
	}

	// noSpeechTimer fires if speech is never detected within noSpeechTimeout
	// of turn start. Stopped (and its channel drained) the instant active
	// first becomes true — from that point on, end-of-turn is entirely
	// owned by the existing silenceMax hysteresis below, same as before
	// this change.
	//
	// Only armed when lockMic is true. Per SETUP.md's mic_start semantics:
	// mic_start with no lock_mic is the permanent, always-on ch6/omni
	// wake-word listening stream (started once at connect, meant to run
	// indefinitely) — mic_start with lock_mic:true is a bounded voice turn
	// (post-wake-word or button press, perimeter mic locked for the turn's
	// duration). The no-speech timeout is only meaningful for the latter;
	// arming it unconditionally silently killed the permanent listening
	// stream after 5s of ordinary silence, with nothing to restart it,
	// breaking wake-word detection entirely until a button press happened
	// to re-enter streamMic fresh. Confirmed against real device logs
	// before this fix: "no speech detected within timeout" fired 5s after
	// every idle-listening Mic streaming started, with no corresponding
	// StartMic call to bring it back.
	//
	// When not armed, noSpeechTimerC stays nil — a nil channel blocks
	// forever in a select, which is the idiomatic Go way to permanently
	// disable a select case at zero runtime cost.
	var noSpeechTimer *time.Timer
	var noSpeechTimerC <-chan time.Time
	if lockMic {
		noSpeechTimer = time.NewTimer(effectiveNoSpeechTimeout(timeout))
		defer noSpeechTimer.Stop()
		noSpeechTimerC = noSpeechTimer.C
	}

	for {
		select {
		case <-stopCh:
			return

		case <-noSpeechTimerC:
			// Timer firing implies active was never true — if it had been,
			// this case would already be unreachable (timer stopped below).
			// Unreachable entirely when !lockMic, since noSpeechTimerC is
			// nil in that case and a nil channel never becomes ready.
			if speechDet != nil {
				log.Printf("[data] streamMic: no speech detected within timeout (Silero peak %.2f) — ending turn", speechPeak)
			} else {
				log.Println("[data] streamMic: no speech detected within timeout — ending turn")
			}
			sendFrame([]byte{frameTypeNoSpeechTimeout})
			endedItself = true
			return

		case raw, ok := <-ch:
			if !ok {
				return
			}
			// Stop has priority: select picks randomly among ready cases,
			// so without this a closed stopCh racing a ready mic channel
			// keeps this goroutine draining periods alongside its
			// replacement stream.
			select {
			case <-stopCh:
				return
			default:
			}

			snap := cfg.Snapshot()
			threshold := snap.VadThreshold

			beamAngle := float64(-1)
			if snap.BeamAngle != nil {
				beamAngle = *snap.BeamAngle
			}
			// AGC is forced off on the always-on wake stream (!lockMic).
			// Adaptive gain with persistent state on a stream that never
			// restarts is a rebaselining mechanism by construction: in a
			// room with steady background noise above vadThreshold, the
			// RMS gate calls every noisy period "speech", the release path
			// walks the gain up toward amplifying the noise floor, and the
			// fast attack then compresses the wake word's envelope
			// mid-utterance — depressing OWW scores. Wake word models
			// are trained level-diverse and don't need AGC. The config
			// toggle still governs bounded lockMic turns, which get a fresh
			// ResetAGC each stream.
			agcEnabled := lockMic && (snap.AgcEnabled == nil || *snap.AgcEnabled)

			if snap.MicGainDb != nil && *snap.MicGainDb != gainDb {
				gainDb = *snap.MicGainDb
				gainLin = math.Pow(10, float64(gainDb)/20.0)
				log.Printf("[data] mic gain: %ddB (linear %.2f)", gainDb, gainLin)
			}

			d.pipeMu.Lock()
			// Consume any pending beam lock/unlock request from the control
			// plane (wake detection → lock, turn end → unlock). Handled on
			// this goroutine because Beamformer methods aren't safe to call
			// from the control handler. Lock() no-ops if already locked or
			// if beamforming is disabled in config.
			//
			// Listening locally, the lock lasts only as long as the session:
			// it is there to capture the command. Held through the reply, the
			// wake stream heard barge-ins through whichever edge mic the turn
			// had picked, and one on the far side left the voice under the
			// echo (0/4 against 4/4 near side, 15LE, 2026-11-06). Streaming
			// never had this: the reply's mic restart released the lock. A
			// lock asked for with no session open is late, and ignored.
			_, sessionOpen := d.listenGate.IsOpen()
			lock, unlock := beamStep(atomic.SwapInt32(&d.beamReq, beamReqNone),
				!lockMic && d.ListenState() == ListenLocal, sessionOpen, sessionWasOpen)
			sessionWasOpen = sessionOpen
			if lock {
				d.beam.Lock(snap.BeamformingEnabled != nil && *snap.BeamformingEnabled)
			}
			if unlock {
				d.beam.Unlock()
			}

			if snap.WakeMic != nil {
				d.beam.SetWakeMic(*snap.WakeMic)
			}
			// With the canceller armed the mics are extracted with
			// aecHeadroom in hand and it is given back after cancellation:
			// at 24dB the echo of loud playback clipped the S16 extraction
			// (943 samples in a minute on VVV, 2026-10-18), clipping is
			// distortion no canceller removes, and barge-in fell from 4/5 to
			// 3/5. After cancellation the echo is 15-25dB down, so the
			// make-up cannot clip it; the overall gain is micGainDb either
			// way, so nothing downstream sees a change.
			aecArmed := d.aec.Enabled()
			extractGain := gainLin
			if aecArmed {
				extractGain = gainLin / d.aecHeadroomGain()
			}
			if ea, ok := d.mic.(mic.EchoAligned); ok && ea.EchoAligner() != nil {
				d.beam.NotePlaying(ea.EchoAligner().PlayedWithin(playbackHold))
			}
			mono, angle := d.beam.Process(raw, beamAngle, extractGain)

			// AEC — subtract the speaker's own output before anything
			// measures or gates the signal. No-op while aecEnabled=false.
			// (Has its own mutex — inside pipeMu only for lock ordering
			// simplicity; aec.mu is a leaf lock, no inversion possible.)
			//
			// Two far-end sources (#385). The hardware reference is ch8 of
			// THIS SAME PERIOD — the device's own playback, looped back in
			// the same TDM frame — so near and far end are aligned by
			// construction and aecDelayMs, the ring and the occupancy
			// governor are all bypassed. The software tap at the speaker
			// ALSA write remains the fallback for any board where ch8 does
			// not prove itself; see noteEchoRef for what counts as proof.
			// Only extract when cancellation is actually armed: the AEC
			// defaults to off, and this is an allocation and a copy per
			// period on the deadline-bound mic goroutine.
			var echoRef []byte
			loopRef := false
			if d.aec.Enabled() {
				echoRef = d.beam.EchoRef(raw)
				if echoRef == nil {
					echoRef, loopRef = d.loopbackRef(raw, mono)
				}
			}
			if loopRef {
				// The Dot 3's loopback, aligned by echoref: the hardware path
				// only while it is locked, never the one-way latch below,
				// since a hardware path with no reference passes audio
				// through uncancelled.
				d.useLoopbackRef(echoRef != nil)
			}
			if echoRef != nil && (loopRef || d.noteEchoRef(echoRef)) {
				// Every microphone is cancelled, not only the one in use:
				// the echo path differs per microphone and a turn locks to
				// a different one each time (#814).
				sel := d.beam.OutputChannel(beamAngle)
				if taps := d.tapPlan(sel); taps != nil {
					var tapped [][]byte
					mono, tapped = d.aec.ProcessMicsWithRefTaps(d.beam.MicChannels(raw, extractGain, sel, mono), sel, echoRef, taps)
					for _, t := range tapped {
						if t != nil && aecArmed {
							applyMakeup(t, d.aecHeadroomGain())
						}
					}
					d.pushTaps(tapped)
				} else {
					mono = d.aec.ProcessMicsWithRef(d.beam.MicChannels(raw, extractGain, sel, mono), sel, echoRef)
				}
			} else {
				mono = d.aec.Process(mono)
			}
			if aecArmed {
				d.makeupClipped += applyMakeup(mono, d.aecHeadroomGain())
			}
			clipped := d.beam.ClippedSamples() + d.makeupClipped

			// ── Processing pipeline ──────────────────────────────────────
			// VAD on raw beamformed output — pre-NS/AGC so threshold is
			// consistent regardless of gain state.
			//
			// vadThreshold is calibrated in pre-gain (acoustic) units —
			// the values validated in the v2.6.3 session predate the fixed
			// mic gain and stay meaningful across gain changes. mono is
			// post-gain, so scale the threshold up by the same factor
			// rather than requiring every stored config to be retuned in
			// lockstep with micGainDb.
			rms := vadPeriodRMS(mono)
			speech := rms >= threshold*gainLin
			if speechDet != nil {
				if p, err := speechDet.Prob(monoFloat(mono)); err != nil {
					log.Printf("[data] speech gate: %v — RMS threshold for the rest of this turn", err)
					speechDet = nil
				} else {
					speech = p >= speechProb
					if p > speechPeak {
						speechPeak = p
					}
				}
			}

			// Gate windows in units of actual iterations: the mic delivers
			// whole ALSA-buffer batches (160ms/2560 samples — see the
			// pipeline note in CLAUDE.md), so divide the configured ms by
			// the real batch duration. The old /32 assumed 32ms periods and
			// silently made both windows 5× longer than configured (80ms
			// speech-to-open was really 320ms; 600ms silence-to-close was
			// really 2.9s).
			batchMs := len(mono) / 32 // S16 mono @16kHz: 32 bytes per ms
			if batchMs < 1 {
				batchMs = 1
			}
			speechNeeded := (snap.VadSpeechMs + batchMs - 1) / batchMs
			if speechNeeded < 1 {
				speechNeeded = 1
			}
			silenceMax := (snap.VadSilenceMs + batchMs - 1) / batchMs
			if silenceMax < 1 {
				silenceMax = 1
			}

			// Periodic RMS diagnostic — every ~10 min, or within ~16s of
			// the mic gain clamping a sample (clipping is the one signal
			// that says micGainDb is too hot for the room, so it's
			// reported promptly; the %100 bound stops sustained clipping
			// becoming its own log flood). Was every 100 counts (~16s
			// measured on-device) while idle capture levels were being
			// characterised — that job is done (2026-07-07 fleet
			// analysis) and /tmp/server.log is RAM-backed and unrotated.
			if periodCount%3750 == 0 || (clipped != lastClipped && periodCount%100 == 0) {
				log.Printf("[data] VAD diag: rms=%.5f threshold=%.5f gain=%ddB clipped=%d gate=%v active=%v agc=%v",
					rms, threshold*gainLin, gainDb, clipped, speech, active, agcEnabled)
				lastClipped = clipped
			}
			periodCount++

			// AGC — lockMic turn streams only (see agcEnabled above). Pass
			// the speech flag so AGC release freezes during silence,
			// preventing noise floor amplification. When agcEnabled is
			// false Process passes mono through untouched and gain state is
			// frozen at whatever it last was. (RNNoise NS removed
			// 2026-07-12 — see internal/processor package comment.)
			mono = d.proc.Process(mono, agcEnabled, speech)
			d.pipeMu.Unlock()
			// ─────────────────────────────────────────────────────────────

			// Notify direction listener — non-blocking, keep it fast.
			// Only fire when angle is valid (beam locked).
			if angle >= 0 {
				d.directionMu.Lock()
				cb := d.onDirectionChange
				d.directionMu.Unlock()
				if cb != nil {
					cb(angle)
				}
			}

			// The always-on (!lockMic) wake stream. Every processed period,
			// batched into 80ms chunks, is scored locally when a scorer is
			// loaded; what then leaves the device depends on listenState
			// (docs/listening.md): in ListenStream every chunk is sent, in
			// ListenLocal only an open session's audio, in ListenDegraded
			// nothing. The scorer always sees the continuous stream — no VAD
			// gate, no preroll, no end-of-speech sentinels. openwakeword
			// is a streaming model whose internal mel-spectrogram buffer
			// assumes continuous audio; feeding it VAD-gated bursts spliced
			// together (even with preroll) measurably depresses scores, and
			// an absolute RMS threshold is wrong in at least one room of
			// every home. Bandwidth is a non-issue: 16kHz mono S16 is
			// 32KB/s, ~12.5 frames/s at this chunk size — 6× smaller than
			// the TTS playback stream. Turn endpointing for wake-triggered
			// turns is owned controller-side (HA STT_VAD_END in esphome
			// mode, plus the controller's own no-speech timeout); the RMS
			// gate below now serves only bounded lockMic turns.
			if !lockMic {
				buf = append(buf, mono...)
				state := d.ListenState()
				for len(buf) >= vadOwwChunkBytes {
					// One copy per frame, stamped once, shared by the scorer
					// and the listen gate: the gate keeps frames in its ring,
					// and a wake's session starts after the frame the scorer
					// crossed on, which only works if both saw the same time.
					chunk := make([]byte, vadOwwChunkBytes)
					copy(chunk, buf[:vadOwwChunkBytes])
					buf = buf[vadOwwChunkBytes:]
					at := time.Now()
					d.wakeLevels.push(at, vadPeriodRMS(chunk), gainLin)
					// Score the SAME bytes on the SAME 80ms boundaries the
					// controller receives in stream mode, so a device/controller
					// score difference can only be the engine, not the framing.
					// Never blocks: it drops when the scorer is behind rather
					// than delaying this loop, which reads 160ms ALSA batches
					// out of a 160ms-deep ring. Re-read per frame: a config
					// push can swap the scorer mid-stream and close the old one.
					if sc := d.ShadowScorer(); sc != nil {
						if ScorerTap != nil {
							ScorerTap("s", chunk)
						}
						sc.PushBytesAt(chunk, at)
						d.noteStream(chunk)
					}
					d.routeWakeFrame(state, chunk, at, sendFrame, sendListenFrame)
					d.sendWakeClip(state, writeFrame)
				}
				continue
			}

			if speech {
				silenceCount = 0
				if !active {
					speechCount++
					if speechCount >= speechNeeded {
						active = true
						// Gate open — flush the preroll ring ahead of the
						// current period so the controller receives ~500ms of
						// pre-onset context (and the true start of speech,
						// including periods consumed by the speechNeeded
						// count-up) instead of a hard splice at onset.
						for _, p := range preroll {
							buf = append(buf, p...)
						}
						preroll = preroll[:0]
						if !everActive {
							everActive = true
							// Speech has genuinely started — the no-speech
							// grace period no longer applies (if it was ever
							// armed; nil when !lockMic — see construction
							// above). Stop the timer; drain per
							// time.Timer.Stop's documented pattern in case
							// it raced and already fired.
							if noSpeechTimer != nil {
								if !noSpeechTimer.Stop() {
									select {
									case <-noSpeechTimerC:
									default:
									}
								}
							}
						}
					}
				}
			} else {
				speechCount = 0
				if active {
					silenceCount++
					if silenceCount >= silenceMax {
						active = false
						silenceCount = 0
						if len(buf) > 0 {
							pad := make([]byte, vadOwwChunkBytes-len(buf)%vadOwwChunkBytes)
							buf = append(buf, pad...)
							for len(buf) >= vadOwwChunkBytes {
								sendTurnFrame(buf[:vadOwwChunkBytes])
								buf = buf[vadOwwChunkBytes:]
							}
							buf = buf[:0]
						}
						sendFrame([]byte{frameTypeVADEnd})
					}
				}
			}

			if active {
				buf = append(buf, mono...)
				for len(buf) >= vadOwwChunkBytes {
					sendTurnFrame(buf[:vadOwwChunkBytes])
					buf = buf[vadOwwChunkBytes:]
				}
			} else {
				// Gate closed — keep the most recent batches for the next
				// gate open, capped by duration rather than count.
				prerollMax := prerollBudgetMs / batchMs
				if prerollMax < 1 {
					prerollMax = 1
				}
				for len(preroll) >= prerollMax {
					copy(preroll, preroll[1:])
					preroll = preroll[:len(preroll)-1]
				}
				preroll = append(preroll, mono)
			}
		}
	}
}
