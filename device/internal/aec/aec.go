// Package aec provides acoustic echo cancellation for the mic pipeline
// using the speexdsp echo canceller (MDF/AUMDF), vendored from
// https://github.com/xiph/speexdsp tag SpeexDSP-1.2.1 (libspeexdsp/, BSD).
//
// The canceller consumes two streams: the near-end mic signal (16kHz mono
// S16, 512-sample periods — the beamformer's output, pre-NS/AGC) and a
// far-end reference of what the speaker is playing. The reference is tapped
// at the ALSA write in the speaker silence loop (48kHz stereo S16, every
// period *including silence*, so the reference clock advances in lockstep
// with playback), downmixed and 3:1 box-decimated to 16kHz mono here, and
// buffered in a ring the mic goroutine drains one period at a time.
//
// Alignment: both PCM devices sit on the same codec clock, so the streams
// cannot drift — but mic capture overruns (the mic ALSA ring is only 160ms
// deep; any longer stall of the reader loses whole batches) leave the ring
// with excess reference, which the occupancy governor in Process trims
// back to the nominal delay. The delay models write-to-ear latency (ALSA output
// buffering ~340ms at 4×2048 frames / 48kHz, minus input-side buffering);
// the echo filter tail only has to absorb the residual mismatch plus room
// reverb, not the whole pipeline latency.
package aec

/*
#cgo CFLAGS: -I${SRCDIR}/include -I${SRCDIR}/src -DFLOATING_POINT -DUSE_KISS_FFT -DEXPORT= -O2
#cgo arm CFLAGS: -mfpu=neon
#cgo LDFLAGS: -lm

#include <stdlib.h>
#include <math.h>
#include "speex/speex_echo.h"
#include "src/os_support.h"
#include "src/pffft/pffft.c"
#include "src/fftwrap_pffft.c"
#include "src/kiss_fft.c"
#include "src/kiss_fftr.c"
#include "src/mdf.c"

float em_fft_parity(int n);
*/
import "C"

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	sampleRate = 16000
	// FrameSize is the default speex frame (a board may state a smaller one,
	// board.MicArray.AECFrame): 1280 samples = 80ms, two per 160ms mic
	// batch and one per 80ms wake chunk, so it adds no latency. With the
	// 80ms hardware tail the filter is one block (M = 1), which is speex's
	// cheapest shape: on the 11-06 captures 512/64 gave 15.5dB steady and
	// 1280/80 16.7dB at 22% less CPU per canceller (2026-11-17, offline
	// harness; the first cold second is 1dB slower, ahead from the fourth).
	FrameSize = 1280

	// Reference ring capacity: max bulk delay (1s) plus 2s of slack.
	// 48k samples of int16 = 96KB.
	ringCap = 3 * sampleRate

	// Parameter clamps.
	maxDelayMs = 1000
	minTailMs  = 50
	maxTailMs  = 500

	// govSlack is the software tap's backlog allowance past its delay,
	// 128ms in samples (see the governor in processLocked).
	govSlack = 2048

	// hwTailMs is the filter length on the hardware reference, where the
	// tail covers only the acoustic path: the reference arrives in the same
	// frame as the mics, so there is no delay error left to absorb. Measured
	// on a bench Dot (2026-09-22): converged, a 16ms tail cancelled as
	// deeply as 300ms (20.3dB vs 20.4dB), while 300ms took ~10s of playback
	// to converge against ~4s for 64ms. 98.6% of a Dot 2's echo energy
	// arrives within 16ms (2026-11-16); 80 is one FrameSize, so the filter
	// is a single block. aecTailMs still sets the software tap's length,
	// which must also cover the delay error between the speaker write and
	// the mic batches.
	hwTailMs = 80

	// quietHoldMs is how long the reference must be silent before the
	// unused microphones rest. The filter holds 80ms of far-end history, so
	// by then every state's history is the silence the skipped frames would
	// have added, and it resumes where it would have been.
	quietHoldMs = 320

	// squareChannels is how many far-end channels a hardware-reference state
	// gets on a board that asks for the square reference (NewFrame): the
	// reference x and squareRef(x). The Dot 2's speaker distorts at even
	// order (37% second harmonic near full scale), which a linear filter on x
	// cannot model and which is most of what it leaves of a reply: at the
	// house volume of 0.406 the same ten replies lost 18.5dB without it and
	// 23.8dB with it (15LE, live, 2026-12-27). +39% per canceller on x86,
	// 2 points of a core on the Echo. The software tap keeps one
	// channel: its alignment error is far larger than the gain.
	squareChannels = 2
)

// Canceller is a single AEC instance shared by the speaker goroutine
// (WriteFar) and the mic goroutine (Process). One mutex guards everything —
// both call sites run at tens of hertz on multi-millisecond periods, so
// contention is irrelevant next to correctness.
type Canceller struct {
	mu      sync.Mutex
	enabled bool
	delayMs int
	tailMs  int // configured (aecTailMs): the software tap's filter length

	// frame is the speex frame in samples (FrameSize unless the board states
	// one), fixed at New.
	frame int

	st       *C.SpeexEchoState
	stTailMs int // the length st was built with: hwTailMs or tailMs

	// micStates is one echo state per microphone, built with the hardware
	// reference and used by ProcessMicsWithRef (#814). The echo path from
	// the speaker differs per microphone, and a turn locks to a different
	// one each time: a single filter is converged on the LAST turn's
	// microphone, and measured on a Dot 2 (2026-10-08) it removed 24-26dB of
	// the wake sound on that microphone and between 23dB and MINUS 7dB on
	// another. All seven adapt on every period, so whichever one a turn
	// picks has already learnt its own path. Costs 6.04ms per 32ms period on
	// the device, 19% of a core (JOURNAL 2026-10-03).
	micStates       []*C.SpeexEchoState // one per microphone, by channel
	lastMicsSaveTry time.Time
	// farQuiet counts consecutive bit-exact silent reference frames, and
	// micFrames the per-microphone cancellations run. Past quietHold the
	// microphones not in use are skipped: nothing is playing, so they have
	// nothing to learn or remove, and running them is most of the cost.
	farQuiet  int
	micFrames uint64

	statePath   string    // saved echo path (persist.go); empty = off
	lastSaveTry time.Time // monotonic, rate-limits maybeSaveLocked

	// Far-end reference ring (16kHz mono), plus the 3:1 decimator carry.
	ring  [ringCap]int16
	head  int // next write index
	tail  int // next read index
	count int // samples buffered
	dsum  int32
	dcnt  int

	// C-side scratch buffers, allocated once per state init. refBuf holds
	// farK interleaved far-end channels per sample (expandFarLocked); far is the
	// reference itself, one channel, for the quiet test and telemetry.
	micBuf *C.spx_int16_t
	refBuf *C.spx_int16_t
	outBuf *C.spx_int16_t
	far    []int16
	farK   int
	// square: this board's hardware-reference states also get x² (see
	// squareChannels).
	square bool

	underruns uint64 // ref ring empty while enabled (diagnostic)
	resyncs   uint64 // stale-reference trims (see governor in Process)

	// Attenuation telemetry (2026-07-08): live cancellation has measured
	// ≈0dB across every delay setting while the synthetic test shows 42dB —
	// log the actual numbers instead of inferring them controller-side.
	// Accumulated per Process call, reported ~1/s while the reference is
	// active (i.e. during playback), then reset.
	statFrames int
	statInSum  float64 // Σ mic-frame rms (pre-AEC)
	statOutSum float64 // Σ output-frame rms (post-AEC)
	statRefSum float64 // Σ reference-frame rms

	// Far-end telemetry: what WriteFar actually receives and pushes,
	// counted in pushed (16kHz) samples. Logged ~1/s while the far end is
	// loud — pairing this with the Process-side line tells whether a dead
	// reference is a tap problem (no loud far lines during playback) or a
	// ring/consumer problem (loud far lines, quiet ref in Process).
	farSamples int
	farSumSq   float64

	// DC mean and absolute peak over the same window.
	//
	// rms alone cannot tell audio from a constant offset — both read high —
	// and that ambiguity cost an evening on #117/#141, where the device was
	// writing rms≈4000 to the codec while an external speaker on the jack
	// stayed silent. A DC offset has rms with no audible content AND trips
	// the protection circuit in a powered speaker, which would explain the
	// silence and why it also swallows voice. mean≈±rms with a small
	// peak-to-peak says offset; mean≈0 with peak well above rms says real
	// audio, and the fault is downstream of us.
	farSum  float64
	farPeak int32

	sizeWarned bool // one-shot guard for the unsupported-buffer-size log

	// Hardware far-end reference (#385). When set, the reference comes from
	// ch8 of the mic capture — the device's own playback, looped back in the
	// SAME TDM frame as the near-end samples — and the ring, the decimator,
	// aecDelayMs and the occupancy governor are all bypassed, because every
	// one of them exists to answer "where in time is the far end", which
	// arriving in the same frame answers by construction.
	//
	// Owned here rather than decided at the call site so WriteFar and
	// ProcessWithRef cannot disagree about which source is live: a period
	// pushed into the ring while the hardware path is running would be
	// consumed by nothing and sit there aging.
	hwRef bool
	// hwRefLive mirrors hwRef for WriteFar, which runs on the speaker's ALSA
	// write loop. On the hardware path WriteFar has nothing to do, but taking
	// mu to find that out made the speaker wait for ProcessMicsWithRef,
	// which holds mu through a whole mic block of cancellation: 37-53ms on a
	// Radar under music, most of a 42.7ms period (#866).
	hwRefLive atomic.Bool
	// Periods cancelled against a hardware reference, and periods where one
	// was expected and did not arrive (nil, or a length mismatch with the
	// near end). A rising hwMissing with cancellation on is an extraction
	// fault, not a filter one, and the attenuation line alone cannot tell
	// them apart — those frames pass through uncancelled and simply read as
	// att≈0dB.
	//
	// Deliberately NOT a silence counter. A reference that is present and
	// all-zero is the correct state whenever nothing is playing, so counting
	// it would be counting idle; the case worth catching — zero WHILE the
	// speaker plays — is already visible as ref=0 against a loud mic on the
	// once-a-second attenuation line.
	hwFrames  uint64
	hwMissing uint64

	// dealias rebuilds ch8 from the output without its aliases (dealias.go).
	dealias *dealias
	// refClean says the caller's reference is already low-passed (the
	// donut's aligned loopback), so dealias has nothing to repair and its
	// searches, which can never match, are skipped.
	refClean atomic.Bool
}

// SetRefClean marks the caller-supplied reference as already free of
// aliases. Only the Dot 2's ch8 (every third output sample, unfiltered)
// needs dealias; a board whose reference was decimated through a low-pass
// sets this.
func (c *Canceller) SetRefClean(on bool) { c.refClean.Store(on) }

// SetRefSide says which of the output's two channels the hardware reference
// loops back, 0 left or 1 right (board.MicArray.EchoRefSide), so the
// de-aliasing matches it against that side. The same on mono output; with a
// plug in, Sendspin plays L != R (#273), and biscuit's ch8 is the right.
// Call it before the speaker starts writing; any value but 1 is the left.
func (c *Canceller) SetRefSide(side int) { c.dealias.setSide(side) }

// SetHardwareRef selects the far-end source. True takes it from ch8 of the
// mic capture; false uses the software tap at the speaker ALSA write.
//
// Switching drops any ring contents: on the way in they would never be
// consumed, and on the way out they are stale by however long the hardware
// path ran. The filter is kept only when both paths want the same length;
// normally they do not (hwTailMs), and it is rebuilt.
func (c *Canceller) SetHardwareRef(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hwRef == on {
		return
	}
	c.hwRef = on
	c.hwRefLive.Store(on)
	c.head, c.tail, c.count = 0, 0, 0
	c.dsum, c.dcnt = 0, 0
	log.Printf("[aec] far-end reference: %s",
		map[bool]string{true: "hardware (ch8, frame-aligned)",
			false: "software tap (ring + aecDelayMs)"}[on])
	// The two paths want different filter lengths (hwTailMs). A rebuild
	// discards what was learnt, which on the way in is almost nothing: the
	// hardware reference is confirmed by the first playback after boot.
	if c.st != nil && (c.effectiveTailLocked() != c.stTailMs || on != (c.micStates[0] != nil)) {
		c.buildLocked()
		if !on {
			c.seedRingLocked() // nothing drains the ring on the hardware path
		}
		c.loadStateLocked()
	}
}

// effectiveTailLocked is the filter length for the reference in use.
func (c *Canceller) effectiveTailLocked() int {
	if c.hwRef {
		return hwTailMs
	}
	return c.tailMs
}

// Enabled reports whether cancellation is armed. Callers use it to skip
// preparing a far-end reference that would be discarded.
//
// Note this is NOT the rare case: aecEnabled defaults TRUE controller-side
// (em_db.DEFAULT_CONFIG), so a stock device runs the extraction on every
// period. It is one allocation and a 512-sample copy per 32ms on the mic
// goroutine, which is affordable — but it is the common path, not the
// exception, so treat it as part of the steady-state budget.
func (c *Canceller) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

// HardwareRef reports the current far-end source.
func (c *Canceller) HardwareRef() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hwRef
}

// RefSource names the far-end reference in use, for the stats report:
// "hw" once ch8 has proved itself the playback loopback, "sw" for the tap at
// the ALSA write, "off" while cancellation is disarmed.
//
// Always one of those three, never empty: the controller reads an ABSENT
// aecRef as "firmware too old to say", and an empty string arriving as a
// fourth value would collapse that distinction.
func (c *Canceller) RefSource() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.enabled:
		return "off"
	case c.hwRef:
		return "hw"
	default:
		return "sw"
	}
}

// New returns a disabled Canceller. Call SetParams (config push) to arm it.
//
// nMics is how many microphones the hardware-reference path cancels: every
// channel a turn can be given (see micStates), the board's MicArray.NumMics.
func New(nMics int) *Canceller { return NewFrame(nMics, 0, false) }

// NewFrame is New with the board's speex frame (board.MicArray.AECFrame) and
// whether its speaker needs the square reference (AECSquareRef).
// Anything but an allowed size falls back to FrameSize: the mic batches
// and wake chunks are built in multiples of it.
func NewFrame(nMics, frame int, square bool) *Canceller {
	if ValidFrame(frame) != FrameSize {
		// speex's proportional step reads the wrong weights with several
		// blocks and several far ends (mdf_adjust_prop).
		square = false
	}
	return &Canceller{dealias: newDealias(), micStates: make([]*C.SpeexEchoState, nMics), frame: ValidFrame(frame), square: square}
}

// ValidFrame is frame if it is an allowed speex frame (160, 320, 640 or
// 1280 samples), else FrameSize.
func ValidFrame(frame int) int {
	switch frame {
	case 160, 320, 640, FrameSize:
		return frame
	}
	return FrameSize
}

// SetParams applies config. On the software tap, any change to delay or tail
// rebuilds the echo state and re-seeds the ring — adaptive filter state is
// worthless across a timing change anyway. Called from the control goroutine
// on config push.
func (c *Canceller) SetParams(enabled bool, delayMs, tailMs int) {
	if delayMs < 0 {
		delayMs = 0
	}
	if delayMs > maxDelayMs {
		delayMs = maxDelayMs
	}
	if tailMs < minTailMs {
		tailMs = minTailMs
	}
	if tailMs > maxTailMs {
		tailMs = maxTailMs
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if enabled == c.enabled && delayMs == c.delayMs && tailMs == c.tailMs {
		return
	}
	// Delay and tail changes are no-ops on the hardware reference. delayMs
	// only seeds the ring, and aecTailMs sets the software tap's length
	// (hwTailMs is used here), so a rebuild would discard a converged filter
	// to apply numbers nothing reads. That is not hypothetical: both ride
	// every config push, so one fleet-wide edit would reset cancellation on
	// every device using the hardware reference.
	//
	// Stored anyway, so a later fall back to the software tap uses the
	// operator's current settings rather than stale ones.
	if c.hwRef && c.st != nil && enabled == c.enabled {
		c.delayMs, c.tailMs = delayMs, tailMs
		return
	}
	c.enabled = enabled
	c.delayMs = delayMs
	c.tailMs = tailMs
	if !enabled {
		c.freeLocked()
		log.Printf("[aec] disabled")
		return
	}
	c.buildLocked()
	c.seedRingLocked()
	c.loadStateLocked()
}

// buildLocked (re)creates the echo state at the length for the reference in
// use. What was learnt is discarded: it is worthless across a length change.
func (c *Canceller) buildLocked() {
	c.freeLocked()
	c.stTailMs = c.effectiveTailLocked()
	tailSamples := C.int(c.stTailMs * sampleRate / 1000)
	c.farK = 1
	if c.hwRef && c.square {
		c.farK = squareChannels
	}
	k := C.int(c.farK)
	c.st = C.speex_echo_state_init_mc(C.int(c.frame), tailSamples, 1, k)
	rate := C.spx_int32_t(sampleRate)
	C.speex_echo_ctl(c.st, C.SPEEX_ECHO_SET_SAMPLING_RATE, unsafe.Pointer(&rate))

	c.micBuf = (*C.spx_int16_t)(C.malloc(C.size_t(c.frame * 2)))
	c.refBuf = (*C.spx_int16_t)(C.malloc(C.size_t(c.frame * 2 * c.farK)))
	c.outBuf = (*C.spx_int16_t)(C.malloc(C.size_t(c.frame * 2)))
	c.far = make([]int16, c.frame)
	if c.hwRef {
		for i := range c.micStates {
			c.micStates[i] = C.speex_echo_state_init_mc(C.int(c.frame), tailSamples, 1, k)
			C.speex_echo_ctl(c.micStates[i], C.SPEEX_ECHO_SET_SAMPLING_RATE, unsafe.Pointer(&rate))
		}
	}
	log.Printf("[aec] enabled: frame=%d tail=%dms delay=%dms far channels=%d", c.frame, c.stTailMs, c.delayMs, c.farK)
}

// seedRingLocked seeds the ring with the bulk delay as silence: the mic
// goroutine then reads reference samples delayMs behind their ALSA write,
// aligning them with when the sound actually reaches the mics.
func (c *Canceller) seedRingLocked() {
	c.head, c.tail, c.count = 0, 0, 0
	c.dsum, c.dcnt = 0, 0
	delaySamples := c.delayMs * sampleRate / 1000
	for i := 0; i < delaySamples; i++ {
		c.pushLocked(0)
	}
}

func (c *Canceller) freeLocked() {
	if c.st != nil {
		C.speex_echo_state_destroy(c.st)
		c.st = nil
		C.free(unsafe.Pointer(c.micBuf))
		C.free(unsafe.Pointer(c.refBuf))
		C.free(unsafe.Pointer(c.outBuf))
		c.micBuf, c.refBuf, c.outBuf = nil, nil, nil
	}
	for i, st := range c.micStates {
		if st != nil {
			C.speex_echo_state_destroy(st)
			c.micStates[i] = nil
		}
	}
}

func (c *Canceller) pushLocked(s int16) {
	c.ring[c.head] = s
	c.head = (c.head + 1) % ringCap
	if c.count < ringCap {
		c.count++
	} else {
		c.tail = (c.tail + 1) % ringCap // overwrite oldest
	}
}

// WriteFar feeds one speaker period (48kHz stereo S16LE — audio or silence)
// into the reference ring. Called from the speaker ALSA goroutine for every
// period pumped. Downmix: (L+R)/2; decimate: mean of 3 (box low-pass —
// crude, but the echo content is voice-band and the canceller adapts to
// the filter's response like any other part of the echo path).
func (c *Canceller) WriteFar(period []byte) {
	// Every period, on either path: the hardware reference is placed in it.
	c.dealias.feed(period)
	// Before the lock: see hwRefLive. A period that races a switch to the
	// software tap is dropped, which the switch's ring reset would have done
	// anyway.
	if c.hwRefLive.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return
	}
	if c.hwRef {
		// Nothing drains the ring on the hardware path, so filling it would
		// peg it at ringCap and leave the far-end telemetry describing a
		// buffer no cancellation ever reads.
		return
	}
	n := len(period) / 4 // frames (2ch × 2 bytes)
	for i := 0; i < n; i++ {
		l := int16(binary.LittleEndian.Uint16(period[i*4:]))
		r := int16(binary.LittleEndian.Uint16(period[i*4+2:]))
		c.dsum += (int32(l) + int32(r)) / 2
		c.dcnt++
		if c.dcnt == 3 {
			s := int16(c.dsum / 3)
			c.pushLocked(s)
			c.farSumSq += float64(s) * float64(s)
			c.farSum += float64(s)
			if a := int32(s); a < 0 {
				if -a > c.farPeak {
					c.farPeak = -a
				}
			} else if a > c.farPeak {
				c.farPeak = a
			}
			c.farSamples++
			c.dsum, c.dcnt = 0, 0
		}
	}
	// ~1/s while the far end carries real audio (playback): what the tap
	// is actually delivering, and where the ring sits.
	if c.farSamples >= sampleRate {
		rms := math.Sqrt(c.farSumSq / float64(c.farSamples))
		mean := c.farSum / float64(c.farSamples)
		if rms > 100 {
			log.Printf("[aec] far: rms=%.0f mean=%.0f peak=%d pushed=%d ring=%d",
				rms, mean, c.farPeak, c.farSamples, c.count)
		}
		c.farSamples, c.farSumSq, c.farSum, c.farPeak = 0, 0, 0, 0
	}
}

// Process runs echo cancellation on one mic buffer: 16kHz mono S16LE, any
// multiple of the frame (c.frame). The mic reader does not promise one frame
// per buffer: it read the whole 160ms ALSA ring at a time until #1238. The
// pre-2026-07-08 version of this
// guard required exactly one frame and silently passed everything through —
// AEC had therefore never processed a single sample on hardware (ring pegged
// at ringCap, 0dB cancellation at every delay setting, zero underruns to give
// it away) while the unit tests, which feed single frames, showed 42dB.
// Hence: any size this function cannot handle is LOGGED, never silently
// bypassed. Called from the mic goroutine.
func (c *Canceller) Process(mono []byte) []byte {
	return c.process(mono, nil)
}

// ProcessWithRef cancels using a far-end reference supplied by the CALLER,
// taken from ch8 of the same raw mic period (#385). Both streams therefore
// come off one ADC clock in one TDM frame, so alignment is structural rather
// than inferred: the residual is the +33-sample (2.06ms) converter and
// acoustic delay measured on hardware, which sits far inside the filter tail
// and is absorbed like any other room delay. The measured polarity inversion
// is likewise learned by the filter.
//
// hwRef must be set (SetHardwareRef) or this falls back to the ring, so that
// a caller and the canceller cannot disagree about which reference is live.
// A nil or short ref is treated as "no reference this period" and the frame
// passes through uncancelled rather than being cancelled against silence —
// which would be indistinguishable from a working AEC with nothing playing.
func (c *Canceller) ProcessWithRef(mono, ref []byte) []byte {
	if ref != nil && !c.refClean.Load() {
		ref = c.dealias.clean(ref)
	}
	return c.process(mono, ref)
}

func (c *Canceller) process(mono, hwref []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.processLocked(mono, hwref)
}

func (c *Canceller) processLocked(mono, hwref []byte) []byte {
	if !c.enabled || c.st == nil {
		return mono
	}
	// The hardware path is only taken when both sides agree it is live and
	// the caller actually supplied a matching period.
	useHW := c.hwRef && hwref != nil && len(hwref) == len(mono)
	if c.hwRef && !useHW {
		// Counted, not logged per period: at 31 periods/s a log line here
		// would bury the very telemetry used to diagnose it.
		c.hwMissing++
		if c.hwMissing == 1 || c.hwMissing%256 == 0 {
			log.Printf("[aec] hardware reference missing or mismatched "+
				"(mic %db, ref %db, occurrences=%d) — frames passed through",
				len(mono), len(hwref), c.hwMissing)
		}
		return mono
	}
	if len(mono) == 0 || len(mono)%(c.frame*2) != 0 {
		if !c.sizeWarned {
			c.sizeWarned = true
			log.Printf(
				"[aec] mic buffer %db is not a multiple of the %db speex frame — AEC BYPASSED",
				len(mono), c.frame*2,
			)
		}
		return mono
	}

	out := make([]byte, len(mono))
	mic := unsafe.Slice((*int16)(unsafe.Pointer(c.micBuf)), c.frame)
	ref := c.far
	res := unsafe.Slice((*int16)(unsafe.Pointer(c.outBuf)), c.frame)

	for off := 0; off < len(mono); off += c.frame * 2 {
		sub := mono[off : off+c.frame*2]
		for i := 0; i < c.frame; i++ {
			mic[i] = int16(binary.LittleEndian.Uint16(sub[i*2:]))
		}
		short := 0
		if useHW {
			// Same frame, same clock — a straight copy, no ring, no delay
			// bookkeeping. This is the whole point of #385.
			hsub := hwref[off : off+c.frame*2]
			// The reference is the bytes written to ALSA, and the volume is
			// applied to those bytes before the write (speaker/swvolume.go),
			// so it is already what the speaker emits — no scalar.
			for i := 0; i < c.frame; i++ {
				ref[i] = int16(binary.LittleEndian.Uint16(hsub[i*2:]))
			}
			c.hwFrames++
		} else {
			for i := 0; i < c.frame; i++ {
				if c.count > 0 {
					ref[i] = c.ring[c.tail]
					c.tail = (c.tail + 1) % ringCap
					c.count--
				} else {
					ref[i] = 0
					short++
				}
			}
		}
		if short > 0 {
			c.underruns++
			if c.underruns == 1 || c.underruns%256 == 0 {
				log.Printf("[aec] reference underrun (%d samples short, total underruns=%d)", short, c.underruns)
			}
		}

		c.expandFarLocked()
		C.speex_echo_cancellation(c.st, c.micBuf, c.refBuf, c.outBuf)
		for i := 0; i < c.frame; i++ {
			binary.LittleEndian.PutUint16(out[off+i*2:], uint16(res[i]))
		}

		c.noteAttLocked(frameRMS(mic), frameRMS(res), frameRMS(ref), useHW, -1)
	}

	// Occupancy governor: the ring must sit at ~delaySamples. WriteFar fills
	// it continuously (every speaker period, silence included — that's what
	// keeps the reference clock advancing), but this consumer stops whenever
	// the mic stream does — and the mic stream is stopped/restarted around
	// every voice turn. Each ~1s gap leaves ~16k unconsumed samples behind;
	// production and consumption rates are identical, so the backlog never
	// drains on its own — it compounds per turn until the ring pegs at
	// ringCap and the reference runs a full 3s behind the echo. Trimming
	// back to the nominal delay makes every gap self-heal within one call.
	// Runs AFTER the consume loop (the low-water point): the mic delivers
	// bursty 160ms batches, so occupancy measured before consuming swings
	// by a whole batch and would need slack so wide it re-opens the stale
	// window. Slack of 128ms (govSlack) clears producer/consumer
	// phase jitter (~±1 speaker period ≈ 43ms). The filter state is KEPT
	// across the trim: trimming restores the nominal delaySamples alignment
	// — the same alignment the filter converged against — and the physical
	// echo path hasn't changed, so the learned filter is still valid.
	// (2026-07-10: the reset that used to live here was the barge-in
	// killer — mic capture overruns trip this governor every ~20s in
	// steady state, incl. mid-playback, and each reset threw away a
	// converged filter for a ≤43ms alignment shift speexdsp tracks fine.)
	// Not on the hardware path: there is no ring to trim, delayMs means
	// nothing there, and leaving this running would log resyncs about a
	// buffer nothing is filling.
	if useHW {
		return out
	}
	delaySamples := c.delayMs * sampleRate / 1000
	if c.count > delaySamples+govSlack {
		drop := c.count - delaySamples
		c.tail = (c.tail + drop) % ringCap
		c.count = delaySamples
		c.resyncs++
		log.Printf("[aec] reference resync: dropped %d stale samples, filter kept (resyncs=%d)", drop, c.resyncs)
	}

	return out
}

// noteAttLocked is the attenuation telemetry: it fires while the speaker is
// playing (reference above the silence floor), and also when the mic is loud
// with a quiet reference, the broken state this telemetry was built to
// catch. ~1 line/s of active audio. micCh is the microphone the figures are
// for on the per-microphone path, or -1.
func (c *Canceller) noteAttLocked(micRMS, outRMS, refRMS float64, useHW bool, micCh int) {
	if refRMS <= 100 && micRMS <= 500 { // int16 units; idle floor is well below both
		return
	}
	c.statFrames++
	c.statInSum += micRMS
	c.statOutSum += outRMS
	c.statRefSum += refRMS
	// One line per 32 default frames of playback (2.56s), whatever the
	// board's frame, so a smaller frame does not multiply the log.
	if c.statFrames*c.frame < 32*FrameSize {
		return
	}
	n := float64(c.statFrames)
	inAvg, outAvg, refAvg := c.statInSum/n, c.statOutSum/n, c.statRefSum/n
	att := 0.0
	if outAvg > 0 {
		att = 20 * math.Log10(inAvg/outAvg)
	}
	switch {
	case micCh >= 0:
		log.Printf("[aec] att=%.1fdB mic=%.0f out=%.0f ref=%.0f "+
			"src=hw(ch8) on=ch%d frames=%d",
			att, inAvg, outAvg, refAvg, micCh, c.hwFrames)
		c.maybeSaveMicsLocked(att, refAvg > 100)
	case useHW:
		log.Printf("[aec] att=%.1fdB mic=%.0f out=%.0f ref=%.0f "+
			"src=hw(ch8) frames=%d",
			att, inAvg, outAvg, refAvg, c.hwFrames)
		c.maybeSaveLocked(att, refAvg > 100)
	default:
		log.Printf("[aec] att=%.1fdB mic=%.0f out=%.0f ref=%.0f ring=%d (delay=%dms)",
			att, inAvg, outAvg, refAvg, c.count, c.delayMs)
	}
	c.statFrames, c.statInSum, c.statOutSum, c.statRefSum = 0, 0, 0, 0
}

// ProcessMicsWithRef cancels EVERY microphone against the hardware reference
// and returns the cancelled audio of the one in use (#814). mics holds one
// buffer per microphone of the same period, indexed by channel; active is the
// channel the pipeline is reading. See micStates for why one filter is not
// enough.
//
// Off the hardware reference this is Process on the active microphone: the
// software tap's ring is drained once per period and cannot feed seven
// filters, and its alignment error dwarfs the difference between mics.
// Anything it cannot handle goes the same way and is logged there, never
// silently bypassed.
func (c *Canceller) ProcessMicsWithRef(mics [][]byte, active int, ref []byte) []byte {
	out, _ := c.processMics(mics, active, ref, nil)
	return out
}

// ProcessMicsWithRefTaps is ProcessMicsWithRef that also returns the cancelled
// audio of the microphones in taps, in that order, for scoring them beside
// the one in use. An entry is nil when that microphone's cancelled audio is
// not a whole period (a tap outside the array, or the far end went quiet and
// the idle microphones rested part of the way through).
func (c *Canceller) ProcessMicsWithRefTaps(mics [][]byte, active int, ref []byte, taps []int) ([]byte, [][]byte) {
	want := make([][]byte, len(mics))
	for _, m := range taps {
		if m >= 0 && m < len(mics) && len(mics[m]) > 0 {
			want[m] = make([]byte, len(mics[m]))
		}
	}
	out, got := c.processMics(mics, active, ref, want)
	tapped := make([][]byte, len(taps))
	for i, m := range taps {
		if m >= 0 && m < len(got) {
			tapped[i] = got[m]
		}
	}
	return out, tapped
}

// processMics cancels every microphone and returns the active one's output.
// want[m], when non-nil, receives microphone m's cancelled audio; it comes
// back nil unless every frame of the period filled it.
func (c *Canceller) processMics(mics [][]byte, active int, ref []byte, want [][]byte) ([]byte, [][]byte) {
	if active < 0 || active >= len(mics) {
		return nil, nil
	}
	if ref != nil && !c.refClean.Load() {
		ref = c.dealias.clean(ref)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	mono := mics[active]
	ok := c.enabled && c.hwRef && c.micStates[0] != nil && len(mics) == len(c.micStates) &&
		len(mono) > 0 && len(mono)%(c.frame*2) == 0 && len(ref) == len(mono)
	for _, m := range mics {
		ok = ok && len(m) == len(mono)
	}
	if !ok {
		return c.processLocked(mono, ref), nil
	}

	filled := make([]int, len(want))
	out := make([]byte, len(mono))
	mic := unsafe.Slice((*int16)(unsafe.Pointer(c.micBuf)), c.frame)
	far := c.far
	res := unsafe.Slice((*int16)(unsafe.Pointer(c.outBuf)), c.frame)
	for off := 0; off < len(mono); off += c.frame * 2 {
		quiet := true
		for i := 0; i < c.frame; i++ {
			far[i] = int16(binary.LittleEndian.Uint16(ref[off+i*2:]))
			quiet = quiet && far[i] == 0
		}
		if quiet {
			c.farQuiet++
		} else {
			c.farQuiet = 0
		}
		c.expandFarLocked()
		c.hwFrames++
		// The active microphone last, so mic and res still hold its frame
		// for the telemetry below.
		for k := 1; k <= len(mics); k++ {
			m := (active + k) % len(mics)
			if m != active && c.farQuiet > quietHoldMs*sampleRate/1000/c.frame {
				continue
			}
			c.micFrames++
			sub := mics[m][off : off+c.frame*2]
			for i := 0; i < c.frame; i++ {
				mic[i] = int16(binary.LittleEndian.Uint16(sub[i*2:]))
			}
			C.speex_echo_cancellation(c.micStates[m], c.micBuf, c.refBuf, c.outBuf)
			if m < len(want) && want[m] != nil {
				for i := 0; i < c.frame; i++ {
					binary.LittleEndian.PutUint16(want[m][off+i*2:], uint16(res[i]))
				}
				filled[m]++
			}
		}
		for i := 0; i < c.frame; i++ {
			binary.LittleEndian.PutUint16(out[off+i*2:], uint16(res[i]))
		}
		c.noteAttLocked(frameRMS(mic), frameRMS(res), frameRMS(far), true, active)
	}
	frames := len(mono) / (c.frame * 2)
	for m := range want {
		if want[m] != nil && filled[m] != frames {
			want[m] = nil
		}
	}
	return out, want
}

// expandFarLocked writes c.far into refBuf as speex's interleaved far end:
// [x] with one channel, [x, squareRef(x)] per sample with two.
func (c *Canceller) expandFarLocked() {
	buf := unsafe.Slice((*int16)(unsafe.Pointer(c.refBuf)), c.frame*c.farK)
	if c.farK == 1 {
		copy(buf, c.far)
		return
	}
	for i, x := range c.far {
		buf[2*i], buf[2*i+1] = x, squareRef(x)
	}
}

// squareRef is x²/32768 rounded half to even and saturated: the scale keeps
// it in the reference's range (a full-scale x gives a full-scale x²), and
// the rounding is lrint's, which the offline harness the gain was measured
// with uses. Only -32768 saturates.
func squareRef(x int16) int16 {
	p := int32(x) * int32(x)
	q, r := p>>15, p&0x7fff
	if r > 0x4000 || (r == 0x4000 && q&1 == 1) {
		q++
	}
	if q > 32767 {
		q = 32767
	}
	return int16(q)
}

func frameRMS(s []int16) float64 {
	var sum float64
	for _, v := range s {
		f := float64(v)
		sum += f * f
	}
	return math.Sqrt(sum / float64(len(s)))
}

// A saved echo path: what the canceller learned, so a restart need not learn
// it again from nothing while the first reply plays. The header ties it to
// the filter shape it came from; speex's own blob is only meaningful to a
// state of the same frame size, filter length and rate.
const stateMagic = "EMAEC1"

const stateHeader = len(stateMagic) + 2 + 2 + 4 + 4 // magic, frame, tailMs, rate, payload

// ExportState returns the learned echo path, or an error when cancellation
// is off.
func (c *Canceller) ExportState() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exportLocked()
}

func (c *Canceller) exportLocked() ([]byte, error) {
	return c.exportStateLocked(c.st)
}

func (c *Canceller) exportStateLocked(st *C.SpeexEchoState) ([]byte, error) {
	if st == nil {
		return nil, errors.New("aec: not enabled")
	}
	n := int(C.em_echo_state_size(st))
	out := make([]byte, stateHeader+n)
	copy(out, stateMagic)
	h := out[len(stateMagic):]
	binary.LittleEndian.PutUint16(h[0:], uint16(c.frame))
	binary.LittleEndian.PutUint16(h[2:], uint16(c.stTailMs))
	binary.LittleEndian.PutUint32(h[4:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(h[8:], uint32(n))
	if C.em_echo_state_export(st, unsafe.Pointer(&out[stateHeader]), C.int(n)) != 0 {
		return nil, errors.New("aec: export size mismatch")
	}
	return out, nil
}

// ImportState loads a saved echo path into the running canceller. Anything
// that does not match the current filter exactly, or holds a non-finite
// value, is refused and the canceller is left as it was: a wrong filter is
// worse than an empty one, which merely has to learn.
func (c *Canceller) ImportState(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.importLocked(b)
}

func (c *Canceller) importLocked(b []byte) error {
	if err := c.checkStateLocked(c.st, b); err != nil {
		return err
	}
	return c.loadIntoLocked(c.st, b)
}

// checkStateLocked says whether b is a saved echo path this state can take.
func (c *Canceller) checkStateLocked(st *C.SpeexEchoState, b []byte) error {
	if st == nil {
		return errors.New("aec: not enabled")
	}
	if len(b) < stateHeader || string(b[:len(stateMagic)]) != stateMagic {
		return errors.New("aec: not a saved echo path")
	}
	h := b[len(stateMagic):]
	frame, tail := int(binary.LittleEndian.Uint16(h[0:])), int(binary.LittleEndian.Uint16(h[2:]))
	rate, n := int(binary.LittleEndian.Uint32(h[4:])), int(binary.LittleEndian.Uint32(h[8:]))
	if frame != c.frame || tail != c.stTailMs || rate != sampleRate {
		return fmt.Errorf("aec: saved for frame %d tail %dms rate %d, running %d/%dms/%d",
			frame, tail, rate, c.frame, c.stTailMs, sampleRate)
	}
	if n != int(C.em_echo_state_size(st)) || len(b) != stateHeader+n {
		return errors.New("aec: saved echo path is the wrong size")
	}
	// Every field is 4 bytes and, in this FLOATING_POINT build, a float —
	// bar one int flag, which reads as a tiny finite float either way.
	for i := stateHeader; i+4 <= len(b); i += 4 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return errors.New("aec: saved echo path holds a non-finite value")
		}
	}
	return nil
}

// loadIntoLocked imports a saved echo path checkStateLocked has passed.
func (c *Canceller) loadIntoLocked(st *C.SpeexEchoState, b []byte) error {
	if C.em_echo_state_import(st, unsafe.Pointer(&b[stateHeader]), C.int(len(b)-stateHeader)) != 0 {
		return errors.New("aec: import size mismatch")
	}
	return nil
}

// fftParity is the largest difference between the FFT speex runs on
// (src/fftwrap_pffft.c) and the kiss_fft it replaced, relative to full
// scale, over one forward and one inverse transform of n samples.
func fftParity(n int) float64 { return float64(C.em_fft_parity(C.int(n))) }

// resetForTest is speex's own reset, which it otherwise calls only on a
// filter that has blown up. It returns the largest weight left.
func (c *Canceller) resetForTest(mic int) float32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.micStates[mic]
	C.speex_echo_state_reset(st)
	n := int(st.M * st.window_size * st.C * st.K)
	var top float32
	for _, w := range [][]C.float{unsafe.Slice((*C.float)(st.W), n), unsafe.Slice((*C.float)(st.foreground), n)} {
		for _, v := range w {
			top = max(top, float32(v), -float32(v))
		}
	}
	return top
}
