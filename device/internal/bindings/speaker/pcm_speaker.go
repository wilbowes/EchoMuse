//go:build server

package speaker

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bindings/codec"
	"github.com/wilbowes/EchoMuse/internal/bindings/mixer"
	"github.com/wilbowes/EchoMuse/internal/outchain"
	"github.com/wilbowes/EchoMuse/pkg/board"

	"github.com/Binozo/GoTinyAlsa/pkg/pcm"
	"github.com/Binozo/GoTinyAlsa/pkg/tinyalsa"
)

const periodSize = 2048

// The hardware tier: what ALSA holds ahead of the DAC. It is sized ONLY for
// this loop's scheduling lateness — WiFi is the deep queue's job — and every
// frame of it is latency a duck cannot touch, since ducking happens as audio
// leaves the deep queue.
//
// 4 x 2048 (171ms). It was cut to 4 x 1024 (85ms) on 2026-09-22, after the
// loop was measured never more than 19ms late on VVV (worst gap 61.7ms
// against a 42.7ms period). The same worst gaps (51-62ms) still underflowed
// it: on a Radar, 2026-10-11, the kernel logged mtk_pcm_I2S0dl1_pointer
// underflow and the stream restarted (an audible dropout) five times in
// ~13 minutes of music, in minutes whose worst gap was well under 85ms.
// The usable margin is smaller than the ring; why is not established. On
// 4 x 2048, 9 minutes with gaps up to 66.5ms and no underflow. 6 x 1024 is
// refused by the Radar's driver (cannot prepare channel).
const alsaPeriodSize = 2048
const alsaPeriodCount = 4
const alsaBufferFrames = alsaPeriodSize * alsaPeriodCount
const periodBytes = periodSize * 2 * 2 // 2 channels * 2 bytes = 8192

// The wire carries MONO 48kHz — PumpPeriod duplicates L=R before queueing.
// The stereo ALSA config is an I2S/codec-path constraint, not a wire
// requirement, and shipping two identical channels to a mono speaker
// doubled TTS bandwidth (~1.5Mbps → ~770kbps saved) for nothing — which
// matters on marginal 2.4GHz links (Lounge stutter).
const monoPeriodBytes = periodSize * 2 // 4096

// audioCh depth — the WS sender delivers at ~2× realtime, so its lead over
// playback grows ~1s per second played until it hits this cap. At 32
// (~1.3s) any WiFi stall longer than the accumulated lead drained the
// channel mid-stream (audible stutter on the far-AP device). 128 periods
// ≈ 5.5s (~1MB queued as stereo): most responses land on-device entirely
// within the first half of playback.
const audioChanDepth = 128

// primePeriods — playback holds on silence until this many periods are
// queued (or the stream's EOS has arrived, for clips shorter than the
// prime). Protects the opening seconds of playback, when the sender's
// lead is still ~zero and a single WiFi stall used to stutter. 24 periods
// ≈ 1s of audio ≈ ~0.5s added start latency at 2× realtime delivery
// (accepted trade, 2026-07-14). The controller's post-playback drain
// sleep allows for the delayed start (SPEAKER_PRIME_SECONDS).
const primePeriods = 24

var silencePeriod = make([]byte, periodBytes)

type PcmSpeaker struct {
	// pcm is the playback device, found by name (pkg/board) in Init, and
	// statusFile its substream's status in procfs.
	pcm board.PCMAddr
	// out is the board's own playback needs, and problems what of them
	// could not be met, reported to the controller.
	out output
	// idle re-asserts the board's AmpMute while nothing plays; nil on a
	// board without one.
	idle       *idleMute
	problems   []string
	statusFile string
	session    *tinyalsa.AudioSession
	stopCh     chan struct{}
	// jackInserted is the plug position last applied by SetJackRouting, and
	// jackKnown says whether one has been applied at all. The reconcile loop
	// needs a DESIRED state to compare against, and before jack.Watch has run
	// there is none — acting on a default would fight whatever Init set up.
	//
	// chainParams is the output chain configuration last pushed by the
	// controller, kept so a plug change can re-derive the chain from it
	// (chainForJack). Under jackMu, since both inputs to that derivation are.
	jackMu       sync.Mutex
	jackInserted bool
	jackKnown    bool
	chainParams  outchain.Params

	// jack serialises the jack's mixer writes and owns `plugged`, which the
	// write loop reads without a lock (#273): true only once an Insert set
	// has been written without error, cleared before anything that can turn
	// the internal speaker on. See jackGate for the whole contract.
	// stereoJack is the board's word that its jack takes stereo
	// (board.Speaker.StereoJack); without it a plug changes nothing here.
	jack       jackGate
	stereoJack bool

	// deadCh is closed by silenceLoop on any exit so a pump call can return
	// an error rather than block indefinitely waiting for a dead consumer.
	deadCh chan struct{}

	// Two independent playback planes, mixed at the ALSA write.
	//
	// voice carries TTS and announcements (0x02/0x03); music carries the
	// media player (0x04/0x05). They are separate so a voice turn can duck
	// the music instead of pausing it: the music feed runs LEAD_S=4s ahead
	// of realtime, so by the time a wake word fires the next four seconds
	// are already in this buffer, and audio that has left the controller
	// cannot be ducked by the controller. Holding both here means the music
	// keeps its full ~5.5s of link-stall protection AND the duck is instant.
	//
	// All the per-stream machinery — prime gate, discard-until-EOS,
	// underrun accounting, delivery instrumentation — lives in audioStream,
	// so both planes get the behaviour that was worked out on the single
	// one rather than a simplified copy.
	voice *audioStream
	music *audioStream

	// duckTarget is the gain applied to MUSIC while it plays under a voice
	// turn, Q15. Written from the control plane (SetDuck) and read by the
	// ALSA goroutine every period, hence atomic; the ramp toward it lives in
	// the Mixer, which is single-consumer and needs no synchronisation.
	duckTarget atomic.Int32
	mixer      Mixer

	// chain is the output chain (EQ, bass guard, limiter), run on the MIX,
	// after the duck and before the taps and the DAC. Inactive until the
	// controller says it has stopped processing (SetOutputChainActive), so
	// the chain never runs twice. chainBuf is where a silent period is
	// processed while filter tails decay: silencePeriod is shared and must
	// never be written.
	chain    *outchain.Chain
	chainBuf []byte

	// echoTap, when non-nil, receives every period pumped to ALSA — real
	// audio and silence alike — so an AEC reference stream advances in
	// lockstep with the playback clock. Fixed at construction (silenceLoop
	// starts inside New, so it can't be set later without a race). Must be
	// fast and non-blocking: it runs on the ALSA pump goroutine.
	echoTap func([]byte)

	// levelTap, when non-nil, receives the RMS level (0..1, normalized
	// int16 full-scale) of every period as it is pumped to ALSA — real
	// audio carries its measured level, silence reports 0. Drives the
	// energy-reactive LED ring ("meter" led_anim pattern): tapping at the
	// ALSA write means the throb tracks what is audible right now, not
	// what PumpPeriod queued ~5.5s of buffer ago. Fixed at construction
	// like echoTap (silenceLoop races any later setter) and must be fast
	// and non-blocking: it runs on the ALSA pump goroutine.
	levelTap func(rms float64)

	// statsCb, when set, receives one StreamStats once per completed
	// stream — at EOS consume in silenceLoop, flush included. Unlike echoTap
	// it fires at most once per response, so a setter (OnStreamStats) is
	// fine: silenceLoop reads it under statsMu only on that cold path.
	//
	// startCb, when set, receives the start of a VOICE stream, once, at the
	// first period written to ALSA (#203). A controller can only see when
	// audio was SENT, so it estimates this moment from its own first period
	// and leads the speaker by up to the prime window. Under statsMu for the
	// same reason statsCb is: read by silenceLoop only on that cold path.
	statsMu sync.Mutex
	statsCb func(StreamStats)
	startCb func()

	// vol is the user's volume, applied to the PCM (swvolume.go); the DAC
	// is held at unity. cue is a one-shot the device plays itself — the wake
	// sound (#120), see cue.go — mixed in AFTER vol, so it plays at its own
	// level whatever the volume.
	vol softVolume
	cue cueState
	// volLevel is the last level SetVolume was given, and stock says which
	// law turns it into vol's gain: the stock-sound profile's (applied BEFORE
	// the chain, exceeding unity from level 107) while it is in force, else the
	// 0.5dB-per-level one. See refreshStock.
	volLevel  atomic.Int64
	stock     atomic.Bool
	stockWide []float64
	// voicing is the board's (nil for none); the chain never puts the
	// stock-sound law in force without one.
	voicing *board.Voicing
	// voiceFilter: the stock-sound profile's voice plane (stockPeriod).
	voiceFilter *outchain.VoiceFilter
	// response is a relative gain on the voice plane before it is mixed with
	// music. The device volume still runs on the completed mix below, so the
	// buttons remain authoritative; response caps itself against vol so their
	// combined gain never exceeds unity (#636).
	response      responseGain
	responseMix   []float64
	responseGains []float64

	// src is a second producer for the music plane (Sendspin, #89): a pull
	// source, consulted only while the 0x04 plane has nothing, so Home
	// Assistant's music always wins the plane (decided 2026-08-22). It is
	// pulled rather than pushed because it must place audio in TIME, and
	// only this loop knows when the period it is building reaches the DAC.
	src       atomic.Pointer[sourceBox]
	srcBuf    []byte
	srcLastNs atomic.Int64 // last period the source played
	dacStep   dacStepLog   // pullSource's alone
}

// MusicSource is a pull producer for the music plane. Fill writes one stereo
// S16LE period whose first frame reaches the DAC at playAt (as measured;
// the source smooths it), reporting false when it has nothing due. uncertain
// is how far playAt may be off from the measurement itself — half the time
// the status read took — so a source can decline to learn from a reading
// the scheduler interrupted. stereo says whether the period may carry
// L != R; false, the source writes L == R in every frame, since the internal
// speaker plays the right channel alone (#273). Active says whether it has
// anything queued at all, so an idle source costs no status read.
type MusicSource interface {
	Active() bool
	Fill(out []byte, playAt time.Time, uncertain time.Duration, stereo bool) bool
}

type sourceBox struct{ s MusicSource }

// SetMusicSource installs (or, with nil, removes) the music plane's pull
// producer.
func (p *PcmSpeaker) SetMusicSource(s MusicSource) {
	if s == nil {
		p.src.Store(nil)
		return
	}
	p.src.Store(&sourceBox{s})
}

// pullSource asks the source for this period. The DAC time is measured
// here: the frames ALSA holds ahead of the DAC, read the instant before the
// period is built, since every one of them plays before its first frame.
//
// The clock is read on BOTH sides of the status read and the midpoint used,
// as NTP brackets an exchange. Reading it only after, as this did, made any
// pause between the two (scheduler, GC) a late measurement: +4–10ms
// readings every minute on C95, 2026-10-01 (#707). The bracket's width says
// how much to trust the reading, and the source is told.
//
// stereo is the period's stereoOut, passed on: false, the source writes
// L == R (#273).
func (p *PcmSpeaker) pullSource(stereo bool) []byte {
	box := p.src.Load()
	if box == nil || !box.s.Active() {
		return nil
	}
	before := time.Now()
	b, err := os.ReadFile(p.statusFile)
	read := time.Since(before)
	if err != nil {
		return nil
	}
	now := before.Add(read / 2)
	d, ok := pcmDelay(string(b))
	if !ok {
		return nil
	}
	playAt := now.Add(time.Duration(d) * time.Second / 48000)
	p.dacStep.note(playAt, read, string(b), time.Duration(len(p.srcBuf)/4)*time.Second/48000)
	if !box.s.Fill(p.srcBuf, playAt, read/2, stereo) {
		return nil
	}
	p.srcLastNs.Store(now.UnixNano())
	return p.srcBuf
}

// SourceAudible is MusicAudible for the pull source alone.
func (p *PcmSpeaker) SourceAudible(hold time.Duration) bool {
	last := p.srcLastNs.Load()
	return last > 0 && time.Now().UnixNano()-last < int64(hold)
}

// MusicPlaneBusy reports whether the 0x04 plane has music in it at all —
// arriving, queued or playing. While it does, the pull source must stand
// aside: Home Assistant wins.
func (p *PcmSpeaker) MusicPlaneBusy() bool {
	return p.music.isActive() || len(p.music.ch) > 0 || p.MusicArriving()
}

// OnStreamStats registers a per-stream stats callback, reported once when a
// stream reaches its EOS. Invoked on its own goroutine so a slow consumer
// (network send) can never stall the ALSA pump. Safe to call any time
// after New.
func (p *PcmSpeaker) OnStreamStats(cb func(StreamStats)) {
	p.statsMu.Lock()
	p.statsCb = cb
	p.statsMu.Unlock()
}

// OnPlaybackStart registers a callback for the moment a VOICE stream begins
// playing — its first period written to ALSA (#203). Invoked once per stream,
// on its own goroutine so the network send can never stall the ALSA pump. Safe
// to call any time after New.
//
// Only the voice plane reports: a music stream starting is not a response
// starting, and the controller keys the Speaking tile and the meter ring on
// this.
func (p *PcmSpeaker) OnPlaybackStart(cb func()) {
	p.statsMu.Lock()
	p.startCb = cb
	p.statsMu.Unlock()
}

func NewPcmSpeaker(echoTap func([]byte), levelTap func(rms float64)) (*PcmSpeaker, error) {
	s := &PcmSpeaker{
		stopCh:        make(chan struct{}),
		deadCh:        make(chan struct{}),
		echoTap:       echoTap,
		levelTap:      levelTap,
		voicing:       board.CurrentLayout().Speaker.Voicing,
		chain:         outchain.NewFor(48000, guardBand(board.CurrentLayout().Speaker.BassGuard), board.CurrentLayout().Speaker.Voicing),
		chainParams:   outchain.DefaultParams(),
		chainBuf:      make([]byte, periodBytes),
		srcBuf:        make([]byte, periodBytes),
		responseMix:   make([]float64, periodSize*2),
		stockWide:     make([]float64, periodSize*2),
		voiceFilter:   outchain.NewVoiceFilter(48000, board.CurrentLayout().Speaker.Voicing),
		responseGains: make([]float64, periodSize),
		stereoJack:    board.CurrentLayout().Speaker.StereoJack,
	}
	s.jack.write = func(w mixerWrite) error { return mixer.Set(w.Ctl, w.Args...) }
	s.jack.read = mixer.Get
	s.voice = newAudioStream(audioChanDepth, s.deadCh)
	s.music = newAudioStream(audioChanDepth, s.deadCh)
	s.duckTarget.Store(unityGain)
	s.mixer.SetGainImmediate(unityGain)
	s.response.setDB(0)
	s.response.cur = 1
	if err := s.Init(); err != nil {
		return nil, err
	}
	return s, nil
}

func (p *PcmSpeaker) Init() error {
	layout := board.CurrentLayout()
	pb := layout.Playback
	if pb == nil {
		return errors.New("speaker: playback PCM not found on this board")
	}
	p.pcm = *pb
	p.statusFile = statusPath(pb.Card, pb.Device)
	out, err := loadOutput(layout.Speaker, os.ReadFile)
	if err != nil {
		log.Printf("[speaker] %v", err)
		p.problems = append(p.problems, err.Error())
	}
	p.out = out
	// Silent in hardware before a stock service lets go of the codec.
	p.out.holdMute()
	// Startup order matters for the audible click (2026-07-10): the amp
	// must come up onto a DAC that is already clocking silence, and the
	// unmute must come last. The old order (amp on → unmute → open PCM)
	// unmuted a floating DAC and then hit it with the stream-open
	// transient — the "click" on every service start.
	exec.Command("stop", "mixer").Run()
	// Android's media stack takes the speaker for itself when a headphone
	// plug is present at boot, and ALSA parks a blocking open behind it with
	// no timeout — stranding the whole device, since everything else in
	// main() is initialised after the speaker (issue #80). Same stock-service
	// takeover as `stop mixer` above and `stop smarthomewifid` in main: on a
	// device where EchoMuse drives the codec directly, mediaserver has no
	// work to do and is only ever in the way.
	exec.Command("stop", "media").Run()
	waitForFreePcm(p.pcm.Card, p.pcm.Device, pcmFreeTimeout)
	// Connect the DAC to the output mixer before opening the stream: DAPM
	// decides what to power at stream open, and an unrouted DAC is powered
	// down, which presents as a clean "voice stream complete, underruns=0"
	// into silence. See the codec package.
	codec.EnsureRoutes()
	p.applyJackWrites(p.out.setup())
	p.applyJackWrites([]mixerWrite{p.out.mute()}) // before touching amp or stream

	device := tinyalsa.NewDevice(p.pcm.Card, p.pcm.Device, pcm.Config{
		Channels:         2,
		SampleRate:       48000,
		PeriodSize:       alsaPeriodSize,
		PeriodCount:      alsaPeriodCount,
		Format:           tinyalsa.PCM_FORMAT_S16_LE,
		StartThreshold:   alsaPeriodSize,
		StopThreshold:    alsaBufferFrames,
		SilenceThreshold: alsaBufferFrames,
	})

	session, err := device.NewAudioSession()
	if err != nil {
		return err
	}
	p.session = &session

	go p.silenceLoop()

	p.waitRunning(pcmRunTimeout)
	time.Sleep(100 * time.Millisecond)             // silence reaches the DAC (~2 periods)
	p.jack.speakerOn(p.out.amp(true))              // enable amp onto a clocked, silent DAC
	time.Sleep(50 * time.Millisecond)              // let amp settle
	p.applyJackWrites([]mixerWrite{p.out.unity()}) // unmute: volume is applied in software
	// Last, so the DAC's step happens behind it: the quietest order of the
	// ones measured on radar's mics (2026-10-23).
	if err := p.out.releaseMute(); err != nil {
		p.problems = append(p.problems, err.Error())
	} else if p.out.spec.AmpMute != "" {
		p.idle = newIdleMute(idleMuteAfter)
	}

	log.Println("PcmSpeaker initialised — silence stream running")
	return nil
}

// pcmRunTimeout bounds the wait for the stream to start. Radar's codec
// driver ramps its own gain for ~1.3s before the stream runs (measured on
// 035T, 2026-10-23); biscuit's starts at once.
const pcmRunTimeout = 3 * time.Second

// waitRunning blocks until the playback stream is running, or the timeout
// expires, and logs which. Releasing a hardware mute before then is undone
// by the driver as the stream starts.
func (p *PcmSpeaker) waitRunning(timeout time.Duration) {
	start := time.Now()
	for time.Since(start) < timeout {
		if b, err := os.ReadFile(p.statusFile); err == nil {
			if _, ok := pcmDelay(string(b)); ok {
				log.Printf("[speaker] stream running after %dms", time.Since(start).Milliseconds())
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	log.Printf("[speaker] stream not running after %s; carrying on", timeout)
}

// Problems is what the board's playback needs that could not be met, for
// the controller.
func (p *PcmSpeaker) Problems() []string { return p.problems }

// pcmFreeTimeout bounds the wait for another process to release the speaker.
//
// Generous, because the wait is the good outcome: releasing takes Android well
// under a second once `stop media` lands, and a device that waits ten seconds
// and then works is enormously better than one that gives up early. It is a
// backstop against a holder that never lets go, not a tuning parameter.
const pcmFreeTimeout = 10 * time.Second

// waitForFreePcm blocks until the playback substream is released, or the
// timeout expires.
//
// On timeout it RETURNS ANYWAY and lets the open proceed. That open may then
// block forever, which is the pre-existing behaviour — this function's job is
// to make the common case work and to leave a log line naming the holder when
// it does not. Refusing to open would be a bigger behaviour change than the
// bug warrants, and the proper fix for a permanently-held device is to stop
// gating the rest of main() on the speaker at all.
func waitForFreePcm(card, device int, timeout time.Duration) {
	path := statusPath(card, device)
	b, err := os.ReadFile(path)
	if err != nil || pcmFree(string(b)) {
		return // free, or no status file to consult — open immediately
	}

	log.Printf("[speaker] %s held by pid %d — waiting up to %s", path, pcmOwner(string(b)), timeout)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		b, err := os.ReadFile(path)
		if err != nil || pcmFree(string(b)) {
			log.Printf("[speaker] speaker released after %s", time.Since(deadline.Add(-timeout)).Round(time.Millisecond))
			return
		}
	}
	b, _ = os.ReadFile(path)
	log.Printf("[speaker] speaker STILL held by pid %d after %s — opening anyway, this may block",
		pcmOwner(string(b)), timeout)
}

// SetJackRouting puts the codec into the state the current plug position
// needs. Safe to call repeatedly with the same position — every write is
// idempotent, which is what lets Watch dispatch the state it booted into
// without special-casing it.
//
// It replaces EnableSpeakerAmp, which acted only on REMOVAL and only on the
// amp switch. Both halves of that were wrong, and each hid a symptom:
//
//   - Insert was left entirely to accdet. accdet does mute the internal amp
//     on the insert transition, but it also drops HP Driver Gain to the floor
//     of its range, and on a stock Dot the audio HAL raises it back. Nothing
//     of ours did, so the external output was inaudible — not quiet, silent —
//     and the old comment here asserting the amp switch was "the ONLY control
//     involved" is what stopped anyone looking (falsified 2026-09-03: writing
//     ctl 62 with music playing took the jack from silent to audible, with the
//     loopback tap `ref` unchanged, so it is a post-DAC analog stage).
//   - Neither accdet nor the old code ran at BOOT, because both are
//     edge-triggered and a boot has no edge. Init unconditionally sets the amp
//     ON, so a device booted with a cable in played out its internal speaker
//     until someone unplugged and replugged — which is exactly why replugging
//     was the folk remedy. It manufactures the edge the boot never had.
//
// Stereo (#273) follows `plugged`, which p.jack (jackGate, host-tested)
// orders so L != R is never written while the internal speaker (right
// channel only) may be on: on REMOVAL it is cleared first, before anything
// else, so the next period the write loop builds is mono; on INSERT it is
// set last, after the chain and stock law have been re-derived and the
// writes (internal amp off) have been made, and only if every one of them
// succeeded. The state update and the writes are one sequence under the
// gate's lock, so the 30s reconcile cannot interleave with them.
// What removal cannot reach is the ALSA ring: up to alsaBufferFrames
// (~171ms) plus the period being built, ~0.2s, already written as stereo,
// play out of the internal speaker as its right channel. Accepted (#273):
// holding the mixer writes back until the ring drains would leave the jack
// routed after the plug has gone, and the speaker off for as long.
func (p *PcmSpeaker) SetJackRouting(inserted bool) {
	var guardBypassed bool
	failed := p.jack.route(inserted, func() {
		p.jackMu.Lock()
		p.jackInserted = inserted
		p.jackKnown = true
		p.chain.SetParams(chainForJack(p.chainParams, inserted))
		p.refreshStock()
		guardBypassed = inserted && p.chainParams.GuardEnabled
		p.jackMu.Unlock()
	}, p.out.jack(inserted))

	where := map[bool]string{true: "external", false: "internal"}[inserted]
	if len(failed) > 0 {
		// Every time, not once per control as mixer.Set logs: a plug change
		// whose writes did not land leaves the outputs in an unknown state.
		log.Printf("[speaker] jack routing (%s): %d write(s) FAILED: %s",
			where, len(failed), strings.Join(failed, ", "))
		if inserted {
			log.Printf("[speaker] jack: stereo withheld, the internal speaker may still be on; the reconcile retries every %s", JackReconcileInterval)
		}
	} else {
		log.Printf("[speaker] jack routing applied (%s)", where)
	}
	if guardBypassed {
		log.Printf("[speaker] output chain: bass guard bypassed while the jack is in use")
	}
	if inserted && len(failed) == 0 {
		if p.stereoJack {
			log.Printf("[speaker] stereo permitted: a plug is in the jack")
		} else {
			log.Printf("[speaker] jack: mono, this board's jack is not known to take stereo")
		}
	}
}

// StereoOut reports whether the write loop may currently play L != R
// (stereoOut, #273): a plug known to be in with its writes made, a board
// whose jack takes stereo, and no stock-sound law. For the Sendspin decode
// hint; the write loop reads its own answer every period.
func (p *PcmSpeaker) StereoOut() bool {
	return stereoOut(p.stock.Load(), p.jack.plugged.Load(), p.stereoJack)
}

func (p *PcmSpeaker) applyJackWrites(ws []mixerWrite) {
	for _, w := range ws {
		// mixer.Set logs a failing control itself
		mixer.Set(w.Ctl, w.Args...)
	}
}

// JackReconcileInterval bounds how long the jack can sit at the wrong gain
// after Android's HAL has rewritten it.
//
// 30s is a compromise, not a measurement. Shorter closes the window of silence
// after each mediaserver restart. It dates from when each read spawned tinymix;
// the reads are now two ioctls, but the reverts only arrive every 60-90s, so
// there is nothing to gain from polling faster.
const JackReconcileInterval = 30 * time.Second

// ReconcileJackRouting reads the routing controls back and rewrites only the
// ones that have moved. Returns the number of controls it had to correct, so a
// caller can tell "the HAL is fighting us" from "nothing is happening" — which
// are identical from the outside and want opposite investigations.
//
// Does nothing until a jack position has actually been observed: before
// jack.Watch has run there is no desired state, and guessing one would fight
// whatever Init established.
//
// The read of the desired position and every write happen under the jack
// gate's lock (jackGate.reconcile), so a reconcile that read "out" cannot
// write the Remove set (amp ON) over an insert that completed meanwhile; a
// reconcile about to write the Remove set clears `plugged` first, and one
// that finds the Insert set fully in place recovers a failed insert (#273).
func (p *PcmSpeaker) ReconcileJackRouting() int {
	n, failed, permitted := p.jack.reconcile(p.out.spec.Jack, func() (bool, bool) {
		p.jackMu.Lock()
		defer p.jackMu.Unlock()
		return p.jackInserted, p.jackKnown
	})
	if len(failed) > 0 {
		log.Printf("[speaker] jack reconcile: %d write(s) FAILED: %s", len(failed), strings.Join(failed, ", "))
	}
	if permitted && p.stereoJack {
		log.Printf("[speaker] jack: insert confirmed by the reconcile, stereo permitted")
	}
	return n
}

// WatchJackRouting re-applies the routing for as long as ctx lives.
//
// Runs regardless of plug position: the HAL's rewrite is not specific to the
// jack, and a gain left at the floor is just as wrong for the internal driver.
func (p *PcmSpeaker) WatchJackRouting(ctx context.Context) {
	t := time.NewTicker(JackReconcileInterval)
	defer t.Stop()
	var corrected int
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n := p.ReconcileJackRouting(); n > 0 {
				corrected += n
				// Logged per event rather than counted silently: the RATE is
				// the diagnostic, and it is the only place the HAL's
				// interference is visible at all.
				log.Printf("[speaker] jack routing drifted — %d control(s) rewritten (total %d)", n, corrected)
			}
		}
	}
}

// silenceLoop is the ALSA write path: every period, take what each plane has
// to offer, mix them, and pump. When neither has audio it pumps silence,
// which is what paces this loop — ALSA blocks in Pump at realtime rate, so
// there is no timer anywhere and no busy-waiting.
//
// It replaced a blocking select on a single channel. Two planes cannot be
// waited on that way without one starving the other, and mixing needs both
// in hand at the same instant; a non-blocking take from each, with silence
// as the floor, keeps the pacing property that made the original correct.
//
// Closes deadCh on any exit so blocked pump callers unblock with an error
// rather than hanging.
func (p *PcmSpeaker) silenceLoop() {
	defer close(p.deadCh)
	var meter writeLoopMeter // bench builds only; empty otherwise
	for {
		select {
		case <-p.stopCh:
			return
		default:
		}

		// One answer per period on whether it may carry L != R (#273),
		// given to the music source and the chain alike; stock is read
		// once with it and also picks the branch below. plugged implies a
		// known plug position: only the jack gate sets it.
		stock := p.stock.Load()
		stereo := stereoOut(stock, p.jack.plugged.Load(), p.stereoJack)
		p.chain.SetStereo(stereo)

		var voice, music []byte
		if p.voice.ready(primePeriods) {
			// The prime gate has just opened for this stream: the first
			// period of it is about to reach the DAC, which is the moment
			// the controller otherwise has to estimate (#203).
			var first bool
			voice, first = p.voice.take()
			if first {
				p.reportPlaybackStart()
			}
		} else if p.voice.playing {
			p.report(p.voice.drained(), "voice")
		}
		if p.music.ready(primePeriods) {
			music, _ = p.music.take()
		} else if p.music.playing {
			p.report(p.music.drained(), "music")
		}
		if music == nil && !p.music.playing && !p.music.isActive() {
			music = p.pullSource(stereo)
		}

		var response responsePeriod
		hasResponse := voice != nil
		var responseGains []float64
		wideResponse := false
		if hasResponse {
			// One atomic read for the whole response period. Response gain is
			// capped against this target and the same target is applied below,
			// so a volume command arriving between those stages cannot briefly
			// drive their product above unity.
			volumeTarget := p.vol.targetGain()
			response = p.response.begin(&p.vol, len(voice)/4, volumeTarget)
			responseGains = p.responseGains[:len(voice)/4]
			response.fillGains(responseGains)
			wideResponse = response.boosted(responseGains)
			response.finish(responseGains)
		} else {
			p.response.settle(&p.vol)
		}

		// The ring's level must be measured BEFORE mixing: Mix sums into the
		// voice buffer in place, so afterwards there is no voice-only signal
		// left to measure.
		var level float64
		if voice != nil && p.levelTap != nil {
			level = periodRMS(voice)
		}

		var out []byte
		if stock {
			tgt := p.vol.targetGain()
			if hasResponse {
				tgt = response.volumeTarget
			}
			out = p.stockPeriod(voice, music, responseGains, tgt)
		} else if wideResponse {
			wide := p.mixer.MixResponse(p.responseMix, voice, music, p.duckTarget.Load(), responseGains, nil)
			if applied := p.chain.ProcessFloat(wide, responseGains); applied != nil {
				log.Printf("[speaker] output chain: %s", applied)
			}
			out = voice
			p.vol.applyFloat(wide, out, response.volumeTarget)
		} else {
			out = p.mixer.Mix(voice, music, p.duckTarget.Load())
			process := out != nil
			if out == nil {
				out = silencePeriod
				if !p.chain.Idle() {
					// Filter tails still ringing out of the last audio.
					copy(p.chainBuf, silencePeriod)
					out, process = p.chainBuf, true
				}
			}
			if process {
				if applied := p.chain.Process(out); applied != nil {
					log.Printf("[speaker] output chain: %s", applied)
				}
				p.vol.apply(out)
			} else {
				p.vol.settle()
			}
		}
		// After the volume, so the cue is the same loudness at any volume.
		if cued := p.mixCue(out); cued != nil {
			out = cued
		}

		// Taps see the MIXED output, which is what the speaker actually
		// emits. That matters for AEC: the far-end reference is what needs
		// cancelling from the mic, and with music playing under a response
		// the echo is the sum, not the voice alone. It was already correct
		// by accident when only one stream existed.
		if p.echoTap != nil {
			p.echoTap(out)
		}
		// VOICE only, deliberately — unlike the echo tap above. The meter
		// ring visualises the RESPONSE; feeding it the mix made the ring
		// throb along to ducked music before the response had started, which
		// reads as the device doing something it is not.
		if p.levelTap != nil {
			p.levelTap(level)
		}
		// The amp's own mute back on after a long silence, off before the
		// period that ends it is written (#1153; idleMute).
		if p.idle != nil {
			if mute, release := p.idle.step(isSilencePeriod(out)); mute {
				p.out.holdMute()
			} else if release {
				p.out.releaseMute()
			}
		}
		meter.beforeWrite()
		if err := p.pump(out); err != nil {
			log.Printf("silenceLoop: pump error: %v", err)
			return
		}
		meter.afterWrite()
	}
}

// isSilencePeriod reports whether out is the shared silence buffer, which the
// write loop uses exactly when nothing (voice, music, filter tail or cue) is
// playing. A zeroed copy is a filter tail and counts as audio.
func isSilencePeriod(out []byte) bool {
	return len(out) > 0 && &out[0] == &silencePeriod[0]
}

// stockPeriod builds one period under the stock-sound profile, in stock
// FireOS's order: the mix in float, then the volume, then the chain at the
// TRUE level (ProcessWide), which may be over full scale from level 107 for the
// compressors and limiter to bring back. The voice takes its own filter on
// the way into the mix (outchain.VoiceFilter), so any period with voice
// mixes in float. Returns the S16 period to write.
func (p *PcmSpeaker) stockPeriod(voice, music []byte, responseGains []float64, volumeTarget float64) []byte {
	wide := p.stockWide
	if voice != nil {
		wide = p.mixer.MixResponse(p.responseMix, voice, music, p.duckTarget.Load(), responseGains, p.voiceFilter)
	} else {
		p.voiceFilter.Reset()
		mixed := p.mixer.Mix(voice, music, p.duckTarget.Load())
		if mixed == nil {
			if p.chain.Idle() {
				p.vol.settle()
				return silencePeriod
			}
			clear(wide) // filter tails still ringing out of the last audio
		} else {
			for i := 0; i < len(mixed)/2 && i < len(wide); i++ {
				wide[i] = float64(int16(binary.LittleEndian.Uint16(mixed[i*2:])))
			}
		}
	}
	frames := len(wide) / 2
	for i := 0; i < frames; i++ {
		g := p.vol.gainAtFrame(i, frames, volumeTarget)
		wide[i*2] *= g
		wide[i*2+1] *= g
	}
	p.vol.cur = volumeTarget
	out := p.chainBuf[:frames*4]
	if applied := p.chain.ProcessWide(wide, out); applied != nil {
		log.Printf("[speaker] output chain: %s", applied)
	}
	return out
}

// pump writes one mixed period to ALSA in hardware-period pieces, so the
// buffer is topped up a hardware period at a time rather than waiting for
// room for the whole mixed period — which would let it drain to half.
func (p *PcmSpeaker) pump(out []byte) error {
	const chunk = alsaPeriodSize * 4 // stereo S16
	for off := 0; off < len(out); off += chunk {
		end := off + chunk
		if end > len(out) {
			end = len(out)
		}
		if err := p.session.Pump(out[off:end]); err != nil {
			return err
		}
	}
	return nil
}

// reportPlaybackStart hands the start of a voice stream to the registered
// callback. On its own goroutine: this runs on the ALSA pump goroutine and the
// callback does a network write, which must never cost a period.
func (p *PcmSpeaker) reportPlaybackStart() {
	p.statsMu.Lock()
	cb := p.startCb
	p.statsMu.Unlock()
	if cb != nil {
		go cb()
	}
}

// report logs and forwards a completed stream's stats. A nil st is an
// underrun, which is counted inside the stream and only logged here.
func (p *PcmSpeaker) report(st *StreamStats, plane string) {
	if st == nil {
		log.Printf("[speaker] UNDERRUN: %s channel drained mid-stream — injecting silence", plane)
		return
	}
	if p.chain.Active() {
		// What the chain DID over the stream, as em_eq.describe_activity
		// reports it controller-side. Maxima since the last stream ended.
		cs := p.chain.TakeStats()
		log.Printf("[speaker] %s output chain: guard_reduction=%.2fdB limiter_reduction=%.2fdB clipped=%d/%d bypassed",
			plane, cs.GuardReductionDb, cs.LimiterReductionDb, cs.Clipped, cs.ClippedBypassed)
	}
	log.Printf("[speaker] %s stream complete — returning to silence "+
		"(periods=%d underruns=%d minDepth=%d primeWait=%dms recvSpan=%dms maxGap=%dms)",
		plane, st.Periods, st.Underruns, st.MinDepth,
		st.PrimeWaitMs, st.RecvSpanMs, st.MaxGapMs)
	// Only the voice plane reports upstream: the controller attaches these
	// to the turn that produced them (device.last_turn_id), and a music
	// stream ending would overwrite a turn's delivery figures with a song's.
	if plane != "voice" || st.Periods == 0 {
		return
	}
	p.statsMu.Lock()
	cb := p.statsCb
	p.statsMu.Unlock()
	if cb != nil {
		go cb(*st)
	}
}

// toStereo converts a mono S16 wire period into the stereo frames the ALSA
// device requires. The stereo config is an I2S/codec-path constraint, not a
// wire one — shipping two identical channels would double bandwidth for
// nothing on links that are already marginal.
func toStereo(data []byte) []byte {
	n := len(data) / 2
	period := make([]byte, n*4)
	for i := 0; i < n; i++ {
		lo, hi := data[i*2], data[i*2+1]
		period[i*4+0], period[i*4+1] = lo, hi // L
		period[i*4+2], period[i*4+3] = lo, hi // R
	}
	return period
}

// PumpPeriod queues one period of VOICE audio (TTS, announcements). Called by
// the WS client for each incoming 0x02 frame. Blocks until the ALSA loop has
// consumed a slot (rate-limiting to playback speed), or returns an error if
// that loop has died — preventing an infinite block on a dead consumer.
func (p *PcmSpeaker) PumpPeriod(data []byte) error {
	_, err := p.voice.pump(toStereo(data), len(data))
	return err
}

// PumpMusic queues one period of MUSIC audio (0x04). Identical handling to
// the voice plane — it is a full stream with its own prime gate, buffer and
// discard semantics, not a lesser one — but kept separate so a voice turn
// can duck it rather than stopping it.
func (p *PcmSpeaker) PumpMusic(data []byte) error {
	_, err := p.music.pump(toStereo(data), len(data))
	return err
}

// SetDuck sets the gain applied to music while it plays under voice, in dB of
// attenuation (0 = no ducking). The change is ramped by the mixer rather than
// applied at once, because a gain step at a period boundary is a click — and
// it would land on exactly the moment the user started speaking.
func (p *PcmSpeaker) SetDuck(db float64) {
	p.duckTarget.Store(DuckGain(db))
}

// SetOutputChain sets the output chain's configuration; it lands on the next
// period, keeping filter and limiter state, so a change mid-song is heard
// within ~43ms and does not click. A plug in the jack bypasses the bass guard
// whatever the params say (chainForJack), and SetJackRouting re-derives the
// chain from these params when the plug position changes.
func (p *PcmSpeaker) SetOutputChain(params outchain.Params) {
	p.jackMu.Lock()
	p.chainParams = params
	p.chain.SetParams(chainForJack(params, p.jackKnown && p.jackInserted))
	p.refreshStock()
	p.jackMu.Unlock()
}

// SetOutputChainActive hands the output chain to this device (true) or back
// to the controller (false). Only the controller's `output_chain` feature
// may turn it on: a controller that does not announce it is still
// processing the audio itself, and the chain run twice doubles the EQ.
func (p *PcmSpeaker) SetOutputChainActive(on bool) {
	if on == p.chain.Active() {
		return
	}
	where := "the controller"
	if on {
		where = "this device"
	}
	log.Printf("[speaker] output chain now runs on %s", where)
	p.chain.SetActive(on)
	p.jackMu.Lock()
	p.refreshStock()
	p.jackMu.Unlock()
}

// VoiceAudible reports whether a VOICE stream is audible: arriving, queued,
// or played within hold. The hold lets a caller cover what follows the last
// period out of the speaker, such as a model whose window still holds echo.
//
// It replaced IsStreaming, which reported only "still arriving on the wire"
// and so dropped the barge bar ~0.1s into a 3s reply (2026-09-22).
//
// Added for on-device wake word scoring: while the speaker is playing, the
// controller lowers its wake threshold to bargeInThreshold, because echo at the
// mic is ~25dB louder than the person and speech-over-TTS scores are depressed.
// The device has to know when it is playing in order to mirror that, or it
// disagrees with the controller on every barge-in.
//
// Music deliberately does NOT count here. It is a quieter, continuous bed
// rather than a response the user is talking over, and the controller applies
// the same rule on its side (wake-over-music scores against bargeInThreshold
// only when barge-in is enabled). Reporting music as "streaming" would drop
// the device's bar for as long as a song plays.
func (p *PcmSpeaker) VoiceAudible(hold time.Duration) bool {
	return p.voice.playedWithin(time.Now(), hold)
}

// voicePlayout is how long a voice period is heard for after it is taken:
// the ALSA ring ahead of it, then the period itself.
const voicePlayout = time.Duration(alsaBufferFrames+periodSize) * time.Second / 48000

// VoiceSoundingUntil is when the last voice period taken finishes coming out
// of the speaker; zero if none has played. After a Flush nothing more is
// taken, so it says when the reply really stopped, which VoiceAudible (still
// true while a flushed stream waits for its EOS) cannot.
func (p *PcmSpeaker) VoiceSoundingUntil() time.Time {
	last := p.voice.lastTakeNs.Load()
	if last == 0 {
		return time.Time{}
	}
	return time.Unix(0, last).Add(voicePlayout)
}

// VoiceArriving reports whether a voice reply is still arriving on the wire —
// the part of playback that needs the link, as against playing out of the
// buffer. The BLE scanner yields for it (bluetooth.Scanner.Yield). Music
// gets a duty cycle instead (bluetooth.MusicDuty): it streams for hours, and
// yielding for all of it would starve Bermuda.
func (p *PcmSpeaker) VoiceArriving() bool {
	return p.voice.arriving(time.Now(), 2*time.Second)
}

// MusicArriving is VoiceArriving for the music plane.
func (p *PcmSpeaker) MusicArriving() bool {
	return p.music.arriving(time.Now(), 2*time.Second)
}

// MusicLead is how much music is buffered and not yet played.
func (p *PcmSpeaker) MusicLead() time.Duration {
	return time.Duration(len(p.music.ch)) * periodSize * time.Second / 48000
}

// MusicAudible is VoiceAudible for the music plane, from either producer.
func (p *PcmSpeaker) MusicAudible(hold time.Duration) bool {
	return p.music.playedWithin(time.Now(), hold) || p.SourceAudible(max(hold, 100*time.Millisecond))
}

// EndStream marks the in-flight voice stream complete (0x03). Always arrives
// after every 0x02 period of that stream has been handed to PumpPeriod —
// frames are processed sequentially on the read loop — so by the time the
// ALSA loop drains the buffer the flag is already set.
func (p *PcmSpeaker) EndStream() { p.voice.endStream() }

// EndMusicStream marks the in-flight music stream complete (0x05).
func (p *PcmSpeaker) EndMusicStream() { p.music.endStream() }

// AbandonStreams ends both planes' streams when the data link that carried
// them closes, since their EOS frames cannot arrive on the next one. A plane
// already fed after linkLost belongs to the replacement and is kept.
func (p *PcmSpeaker) AbandonStreams(linkLost time.Time) {
	if p.voice.abandonIdleSince(linkLost) {
		log.Println("[speaker] voice stream abandoned: its EOS was lost with the link")
	}
	if p.music.abandonIdleSince(linkLost) {
		log.Println("[speaker] music stream abandoned: its EOS was lost with the link")
	}
}

// Flush cuts a playing VOICE stream immediately (barge-in). Two parts:
//  1. Drain the buffer — kills up to ~5.5s already queued on-device.
//  2. Arm discarding (if a stream is mid-flight) — subsequent periods of
//     this stream are dropped until its EOS arrives. Necessary because the
//     controller writes the whole response into the WebSocket ahead of
//     playback: at barge time the rest of the stream is already in TCP
//     buffers and would refill the channel right after the drain (the
//     pre-2026-07-08 version drained only, and playback resumed after a
//     ~1.3s skip). The controller sends the EOS on the cancel path too, so
//     the discard always terminates.
//
// Up to alsaBufferFrames (~171ms) already handed to the hardware
// still play — cutting those needs a stream restart, which costs more in
// click/pop than it saves.
func (p *PcmSpeaker) Flush() { p.voice.flush() }

// FlushMusic stops music the same way. This is now reserved for the user
// GENUINELY stopping or pausing playback: a voice turn ducks instead, which
// is the whole point of holding the two planes apart. Flushing here would
// throw away the buffered audio that makes ducking instant, and on a
// non-seekable stream that audio cannot be recovered.
func (p *PcmSpeaker) FlushMusic() { p.music.flush() }

// SetVolume sets the playback volume as a device level (0..127, 0.5dB per
// step, unity at 127). Takes effect from the next period, ramped across it.
func (p *PcmSpeaker) SetVolume(level int) {
	p.volLevel.Store(int64(level))
	p.chain.SetVolume(level)
	p.applyVolumeLaw()
}

func (p *PcmSpeaker) applyVolumeLaw() {
	level := int(p.volLevel.Load())
	if p.stock.Load() {
		p.vol.set(StockVolumeGain(level, p.voicing))
	} else {
		p.vol.set(VolumeGain(level))
	}
}

// CueGain is the volume tone's gain for a level under the law in force.
func (p *PcmSpeaker) CueGain(level int) float64 {
	if p.stock.Load() {
		return CueVolumeGain(level, p.voicing)
	}
	return CueVolumeGain(level, nil)
}

// refreshStock decides whether the stock-sound law and order are in force:
// the chain runs on this device, its params ask for the profile, and no plug
// is in the jack (chainForJack). Behind a controller that processes the
// audio itself the old law stays, or stock's loudness would arrive without
// the correction and compressors that make it safe. Call with jackMu held.
func (p *PcmSpeaker) refreshStock() {
	on := stockLawOn(p.voicing, p.chain.Active(), p.chainParams, p.jackKnown && p.jackInserted)
	if p.stock.Swap(on) != on {
		state := "off"
		if on {
			state = "on"
		}
		log.Printf("[speaker] stock-sound volume law %s", state)
		p.applyVolumeLaw()
	}
}

// SetResponseGainDB sets the gain applied only to the voice plane, before it is
// mixed with music. It is relative to the device volume and dynamically capped
// so the combined gain cannot exceed unity.
func (p *PcmSpeaker) SetResponseGainDB(db float64) { p.response.setDB(db) }

// Close shuts the speaker down in the reverse of Init's bring-up: mute,
// amp off, then tear the stream down. Muting first makes the PCM-close
// transient inaudible, and leaving the amp off means an idle DAC can't
// hiss while the server isn't running (OTA gaps, crashes, service stop —
// the "speaker noise between OTAs"). start_server.sh repeats the mute +
// amp-off after every server exit as a belt-and-braces for paths where
// this never runs (SIGKILL, panic).
func (p *PcmSpeaker) Close() {
	p.out.holdMute()
	p.applyJackWrites([]mixerWrite{p.out.mute()})
	p.applyJackWrites(p.out.amp(false))
	close(p.stopCh)
	p.session.Close()
	log.Println("PcmSpeaker closed — output muted, amp off")
}

// periodRMS computes the RMS level of a stereo S16LE period, normalized to
// 0..1 of int16 full-scale. Left channel only, every 4th frame — the wire
// is mono duplicated L=R and the LED meter needs ~2 significant digits at
// ~23Hz, so 512 of 2048 frames is plenty at a quarter of the cost. Runs on
// the ALSA pump goroutine: no allocation, integer accumulate.
func periodRMS(period []byte) float64 {
	if len(period) < 4 {
		return 0
	}
	var sum uint64
	n := 0
	// Stereo frame = 4 bytes (L16+R16); step 4 frames = 16 bytes.
	for i := 0; i+1 < len(period); i += 16 {
		s := int64(int16(uint16(period[i]) | uint16(period[i+1])<<8))
		sum += uint64(s * s)
		n++
	}
	if n == 0 {
		return 0
	}
	return math.Sqrt(float64(sum)/float64(n)) / 32768.0
}
