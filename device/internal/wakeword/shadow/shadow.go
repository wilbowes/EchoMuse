// Package shadow scores the wake stream on the device WITHOUT acting on it, so
// on-device detection can be compared against the controller's on the same
// audio before anything depends on it.
//
// The one hard rule: a shadow feature must never be able to damage the real
// audio path. Inference costs ~31ms per 80ms frame on an Echo Dot, and the mic
// goroutine reads 160ms ALSA batches into a ring only 160ms deep — running two
// frames of inference inline would spend 62ms of that budget and risk the
// capture stalls that lose whole batches. So Push only hands the samples to a
// buffered channel and returns; a separate goroutine does the work, and when it
// falls behind, frames are DROPPED AND COUNTED rather than blocking the caller.
// A shadow run that drops frames tells you something useful. One that stutters
// the microphone tells you nothing and costs a working device.
//
// Scoring is otherwise identical to the controller's: the same models, the same
// streaming buffers, the same threshold. Nothing HERE triggers a turn, touches
// the LEDs, or sends audio — it counts, and it reports crossings. Whether a
// crossing goes on to start a turn is owwOnDevice's business and is decided by
// the callback, which is why this package kept its name and its rule after
// on-device triggering shipped: the scorer is the same instrument either way,
// and it must stay unable to damage the audio path in both.
package shadow

import (
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wilbowes/EchoMuse/internal/wakeword"
)

// queueFrames is how much audio may be in flight to the scorer goroutine.
// 8 frames is 640ms: enough to ride out a scheduling hiccup or a slow frame,
// short enough that a persistently overloaded device drops promptly instead of
// scoring audio from a second ago and reporting a crossing that has no
// plausible relationship to what was said.
const queueFrames = 8

// DefaultRefractory suppresses repeat crossings after one fires. Wake scores
// stay above threshold for several consecutive frames, so without this a single
// utterance emits a handful of crossings — noise in the logs, and a correlation
// window that matches whichever one happens to be nearest.
const DefaultRefractory = 1500 * time.Millisecond

// Stats is a snapshot of what the scorer has seen. Counters are cumulative
// since the last Drain.
type Stats struct {
	// Frames scored, and Drops that never reached the scorer because it was
	// behind. Drops are the health metric: a nonzero rate means the device
	// cannot keep up and the comparison is running on a subset of the audio.
	Frames uint64
	Drops  uint64
	// NotReady counts frames pushed before the detector had 16 embeddings
	// (~1.28s after a reset). Expected to be small and nonzero.
	NotReady uint64
	// Crossings is how many times the score reached the threshold, after the
	// refractory period is applied.
	Crossings uint64
	// MaxScore is the highest score seen. This is the number that says whether
	// a device is nearly detecting or nowhere close.
	MaxScore float32
	// Threshold is the crossing threshold in force at the end of the window.
	// Reported because the controller cannot judge a non-crossing without it:
	// during playback the controller lowers its own bar to the barge-in
	// threshold, and a device scoring against the normal one was never asked
	// the same question. Without this the comparison records every barge-in as
	// an on-device miss.
	Threshold float32
	// MaxScore2 and Threshold2 are the second wake word's (#112); zero
	// without one.
	MaxScore2  float32
	Threshold2 float32
	// Errors counts inference failures, with the most recent message. An
	// inference error is not fatal here: the scorer keeps going, because
	// losing shadow data is always preferable to losing the audio path.
	Errors  uint64
	LastErr string
	// MaxInferMs and MaxGapMs exist to explain DROPS, which is the one number
	// here nobody has been able to account for: 58 in 925k frames, in discrete
	// steps, on an idle device, with turn bursts / core hotplug / controller
	// redeploys all ruled out by measurement.
	//
	// A drop means the 8-frame (640ms) queue was full, which has exactly two
	// causes and they call for opposite fixes. MaxInferMs is the slowest single
	// score in the window — the CONSUMER stalling. MaxGapMs is the longest gap
	// between frames arriving — the PRODUCER bursting, i.e. the mic pipeline
	// handing over 160ms batches late and in clumps. Without separating them,
	// "the scorer fell behind" is a description rather than a diagnosis.
	//
	// Both are maxima, not averages: a stall is by definition the tail, and an
	// average over a 30s window buries a 700ms event under 375 normal frames.
	MaxInferMs uint32
	MaxGapMs   uint32
}

// Scorer runs a Detector over pushed audio on its own goroutine.
type Scorer struct {
	det       *wakeword.Detector
	threshold float32
	// bargeThreshold is used instead of threshold while the speaker is
	// streaming, mirroring the controller's own effective threshold. Zero
	// disables the behaviour, so a controller that never sends one leaves the
	// scorer exactly as it was.
	bargeThreshold float32
	speakerActive  func() bool
	// replyAudible is whether the speaker is playing a REPLY (the assistant's
	// own voice) rather than only music. While it does, the reply rules apply
	// whatever the two thresholds are (barsLocked). Nil: music rules only.
	replyAudible func() bool
	refract      time.Duration
	onCross      func(word int, score, threshold float32, at time.Time)

	ch   chan queued
	done chan struct{}
	stop sync.Once
	// quit ends the scorer goroutine. Close must NOT close `ch`: the mic
	// goroutine captures the scorer pointer once per stream (see
	// DataClient.startMicStream) and keeps pushing to it, so closing the
	// channel it sends on panics the process on the next 80ms frame.
	quit chan struct{}
	// closed makes enqueue a no-op after Close. Not required for safety once
	// `ch` is never closed — a send into a buffered channel nobody reads is
	// harmless — but it stops a dead scorer silently accruing drop counts.
	closed atomic.Bool

	// closer releases the inference engine, when one owns resources (the ORT
	// sessions). Nil for an injected Inferer, e.g. in tests.
	closer io.Closer
	// info describes the loaded engine for logging: runtime version, model,
	// whether XNNPACK attached. Set once at construction, never mutated.
	info string

	// Maxima are atomics rather than mutex-guarded state because they are
	// written on the two hot paths: the mic goroutine (gap) and the scorer
	// goroutine (inference). Push must stay lock-free — it runs on the mic
	// path, which has a hard 160ms deadline and a ring only 160ms deep.
	maxInferMs atomic.Int64
	maxGapMs   atomic.Int64
	// lastPush is touched ONLY by the producer. Push is called from the mic
	// goroutine alone, so this needs no synchronisation of its own; putting it
	// under the mutex would add contention to the path this design exists to
	// keep clear.
	lastPush time.Time

	mu        sync.Mutex
	stats     Stats
	ready     bool
	lastCross time.Time
	// minFrames is how many consecutive frames must clear the NORMAL bar before
	// it crosses. 1 (the default, and what 0 means) is the single-frame rule a
	// wake has always used.
	minFrames int
	// runs is each wake word's crossing state (runState); [1] is the second
	// word (#112), scored only when the classifier carries one. threshold2 is
	// its normal bar; the barge bar, minFrames and the refractory are shared,
	// so one wake of either word holds both off for refract.
	runs       [2]runState
	threshold2 float32
	// The barge window: frames scored at the barge-in bar since the last
	// TakeBargeWindow, and the highest score among them. The answer to "did
	// barge-in nearly fire, or was it nowhere close" — the controller's
	// barge watcher logged exactly this, and a privately listening Echo
	// gives the watcher nothing to score.
	bargePeak   float32
	bargeFrames uint64
	bargeBar    float32
	// resetReq is consumed by the scorer goroutine rather than acted on by
	// the caller, because Detector is not safe for concurrent use and the
	// caller is a different goroutine.
	resetReq bool

	// Bench trace: the per-frame scores around every frame at or above
	// traceFloor, logged as one line, to choose between a higher bar and a
	// longer run of frames for wakes over music. Scorer goroutine only.
	traceLabel func() string
	hist       []float32
	trace      *scoreTrace
}

// traceFloor is below every bar in use, so near-misses are traced as well as
// crossings; tracePre/tracePost are frames (80ms) either side of the trigger.
// runState is one wake word's crossing state. prevAbove is whether its
// previous scored frame cleared the bar in force, for the two-frame rule at the
// barge-in bar, and prevAt that frame's capture time. runAts holds the capture
// times of the frames in the current run at the normal bar, newest last, so a
// crossing can be dated from the first frame of the run that earned it.
type runState struct {
	prevAbove bool
	prevAt    time.Time
	runAts    []time.Time
}

func (r *runState) reset() {
	r.prevAbove = false
	r.runAts = r.runAts[:0]
}

const (
	traceFloor = 0.15
	tracePre   = 12
	tracePost  = 12
)

type scoreTrace struct {
	label   string
	bar     float32
	pre     []float32
	post    []float32
	crossed bool
}

// SetTraceLabel enables the bench score trace; label names what the speaker
// is playing at the trigger frame.
func (s *Scorer) SetTraceLabel(label func() string) {
	s.mu.Lock()
	s.traceLabel = label
	s.mu.Unlock()
}

// traceFrame is called with mu held, once per scored frame.
func (s *Scorer) traceFrame(score, bar float32, crossed bool) {
	if s.traceLabel == nil {
		return
	}
	if t := s.trace; t != nil {
		t.post = append(t.post, score)
		t.crossed = t.crossed || crossed
		if len(t.post) >= tracePost {
			var b strings.Builder
			for _, v := range t.pre {
				fmt.Fprintf(&b, " %.3f", v)
			}
			b.WriteString(" |")
			for _, v := range t.post {
				fmt.Fprintf(&b, " %.3f", v)
			}
			log.Printf("[shadow] trace %s bar=%.2f crossed=%v:%s", t.label, t.bar, t.crossed, b.String())
			s.trace = nil
		}
	} else if score >= traceFloor {
		s.trace = &scoreTrace{
			label:   s.traceLabel(),
			bar:     bar,
			pre:     append([]float32(nil), s.hist...),
			post:    []float32{score},
			crossed: crossed,
		}
	}
	s.hist = append(s.hist, score)
	if len(s.hist) > tracePre {
		s.hist = s.hist[1:]
	}
}

// NewScorer starts a scorer. onCross is called from the scorer goroutine when
// the score reaches threshold, so it must not block — the controller-bound
// send it wraps is buffered for that reason.
//
// `at` is when the crossing frame was CAPTURED (handed to Push), not when
// inference finished: the queue can hold 640ms, and both the arbitration age
// and where a private-listening session starts are measured from capture.
//
// It receives the threshold actually crossed, which during playback is the
// lower barge-in bar. Reported from here rather than re-derived by the caller
// because this is the only place that knows: the bar depends on whether the
// speaker was streaming at the instant the frame was SCORED, and by the time a
// callback asks, playback may have ended.
func NewScorer(inf wakeword.Inferer, threshold float32, onCross func(word int, score, threshold float32, at time.Time)) *Scorer {
	s := &Scorer{
		det:       wakeword.New(inf),
		threshold: threshold,
		refract:   DefaultRefractory,
		onCross:   onCross,
		ch:        make(chan queued, queueFrames),
		done:      make(chan struct{}),
		quit:      make(chan struct{}),
	}
	go s.run()
	return s
}

// SetThreshold updates the crossing threshold, which the controller can change
// at any time via a config push.
func (s *Scorer) SetThreshold(t float32) {
	s.mu.Lock()
	s.threshold = t
	s.mu.Unlock()
}

// SetThreshold2 sets the second wake word's normal bar (#112). Ignored while
// the classifier carries no second word.
func (s *Scorer) SetThreshold2(t float32) {
	s.mu.Lock()
	s.threshold2 = t
	s.mu.Unlock()
}

// HasSecond reports whether this scorer scores a second wake word.
func (s *Scorer) HasSecond() bool { return s.det.HasSecond() }

// MaxMinFrames caps SetMinFrames. Deliberate wakes held 4-6 frames on #294's
// Echo, and hey_computer held 0-2 (#1094), so a larger value turns the wake
// word off for some models without saying so.
const MaxMinFrames = 4

// SetMinFrames sets how many consecutive 80ms frames must clear the normal
// wake bar before it crosses. 1, or anything below it, keeps the single-frame
// rule; above MaxMinFrames is held to it. It never applies at the barge-in
// bar, which always needs two frames.
//
// A real wake word holds its score for several frames, while a click or a
// consonant in passing TV speech can spike for one (#294, #838).
func (s *Scorer) SetMinFrames(n int) {
	s.mu.Lock()
	s.minFrames = min(n, MaxMinFrames)
	s.mu.Unlock()
}

// SetBargeThreshold sets the threshold used while the speaker is streaming, and
// the predicate for "is it streaming". Pass 0 (or a nil predicate) to score
// against the normal threshold at all times.
//
// This mirrors the controller: echo at the mic is ~25dB louder than the person,
// so speech-over-TTS scores are depressed and the controller drops its bar to
// bargeInThreshold during playback. A device that did not do the same would
// disagree with the controller on every barge-in — and did, which is how this
// was found.
func (s *Scorer) SetBargeThreshold(t float32, active func() bool) {
	s.mu.Lock()
	s.bargeThreshold = t
	s.speakerActive = active
	s.mu.Unlock()
}

// SetReplyAudible sets the predicate for "a reply is audible" (the speaker's
// voice plane, not music). Pass nil to clear it.
func (s *Scorer) SetReplyAudible(audible func() bool) {
	s.mu.Lock()
	s.replyAudible = audible
	s.mu.Unlock()
}

// barsLocked picks the bars in force for the next frame: bar is what a frame
// must clear; playback is whether the playback rules apply (two consecutive
// frames at bar, or one frame at oneFrame; oneFrame 0 = no one-frame rule).
//
//   - Speaker playing with bargeInThreshold under the wake threshold: the
//     barge bar, two frames or one at the wake bar, as always (music
//     included).
//   - A reply audible with the wake threshold at or under bargeInThreshold:
//     two consecutive frames at bargeInThreshold, and no one-frame rule, since
//     the wake bar is no higher than the pair bar and would make the pair
//     rule moot. Before, the playback rules switched off here and one frame
//     of the reply barged (office Dot 2026-11-20, both 0.25: 0.317). Not
//     with minFrames > 1, which already asks for more than two frames.
//   - Music alone, or idle: the normal wake rules, unchanged.
//
// Caller holds mu.
func (s *Scorer) barsLocked() (bar, oneFrame float32, playback bool) {
	return s.barsForLocked(s.threshold)
}

// barsForLocked is barsLocked for a word whose normal bar is threshold.
func (s *Scorer) barsForLocked(threshold float32) (bar, oneFrame float32, playback bool) {
	if s.bargeThreshold <= 0 || s.speakerActive == nil || !s.speakerActive() {
		return threshold, threshold, false
	}
	if s.bargeThreshold < threshold {
		return s.bargeThreshold, threshold, true
	}
	if s.minFrames <= 1 && s.replyAudible != nil && s.replyAudible() {
		return s.bargeThreshold, 0, true
	}
	return threshold, threshold, false
}

// Push queues one chunk of 16kHz mono PCM. It never blocks and never fails:
// if the scorer is behind, the frame is dropped and counted.
//
// The samples are COPIED, because the mic pipeline reuses its buffers between
// periods. One 2.5KB allocation per 80ms is immaterial next to the inference
// it feeds, and the alternative — a buffer pool shared across goroutines — is
// a lifetime bug waiting to happen on the audio path.
func (s *Scorer) Push(samples []int16) {
	cp := make([]int16, len(samples))
	copy(cp, samples)
	s.enqueue(cp, time.Now())
}

// PushBytes is Push for little-endian S16 bytes, which is what the mic
// pipeline carries. An odd trailing byte cannot happen (frames are whole
// samples) and is dropped rather than silently shifting every sample after it.
func (s *Scorer) PushBytes(b []byte) { s.PushBytesAt(b, time.Now()) }

// PushBytesAt is PushBytes with the frame's capture time supplied by the
// caller, so the scorer and the listen gate stamp a frame identically.
func (s *Scorer) PushBytesAt(b []byte, at time.Time) {
	n := len(b) / 2
	if n == 0 {
		return
	}
	cp := make([]int16, n)
	for i := 0; i < n; i++ {
		cp[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	s.enqueue(cp, at)
}

// queued is one frame and its capture time.
type queued struct {
	pcm   []int16
	at    time.Time
	prime bool // reset, then take pcm as history only: no scores
}

// Prime resets the scorer and gives it pcm (S16LE, any multiple of 80ms) as
// the history the next frame is scored against, so it can score from that
// frame instead of warming up for ~1.5s. One queue slot, whatever its length.
func (s *Scorer) Prime(b []byte) {
	if s.closed.Load() {
		return
	}
	pcm := make([]int16, len(b)/2)
	for i := range pcm {
		pcm[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	select {
	case s.ch <- queued{pcm: pcm, prime: true}:
	default:
		s.mu.Lock()
		s.stats.Drops++
		s.mu.Unlock()
	}
}

// enqueue is the only path into the scorer, and the only place a drop can
// happen — deliberately one place, so "never block the audio path" is a
// property of one function rather than a convention.
func (s *Scorer) enqueue(cp []int16, at time.Time) {
	// A closed scorer still receives frames: the mic goroutine holds the
	// pointer it captured when the stream started, and a config push can
	// replace and close it mid-stream.
	if s.closed.Load() {
		return
	}
	// Producer cadence, measured here rather than in Push/PushBytes so both
	// entry points are covered by one site — the same reason drops are counted
	// in exactly one place.
	if now := time.Now(); !s.lastPush.IsZero() {
		if ms := now.Sub(s.lastPush).Milliseconds(); ms > s.maxGapMs.Load() {
			s.maxGapMs.Store(ms)
		}
		s.lastPush = now
	} else {
		s.lastPush = now
	}

	select {
	case s.ch <- queued{pcm: cp, at: at}:
	default:
		s.mu.Lock()
		s.stats.Drops++
		s.mu.Unlock()
	}
}

// Ready reports whether the detector has accumulated enough embeddings to
// score (~1.28s of audio). Exposed through the mutex rather than by reading the
// Detector, which belongs to the scorer goroutine and is not safe to touch from
// anywhere else — worth having so a log line can distinguish "no crossings
// because the room was quiet" from "no crossings because it never warmed up".
func (s *Scorer) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}

// Reset asks the scorer to clear its streaming state, for when the mic stream
// restarts — audio from before a gap must not contribute to a score after it.
// Applied by the scorer goroutine, since Detector is single-goroutine.
func (s *Scorer) Reset() {
	s.mu.Lock()
	s.resetReq = true
	s.mu.Unlock()
}

// Drain returns the accumulated stats and zeroes the counters, so the caller
// can attach them to a periodic report. MaxScore resets too: it is the maximum
// within a reporting window, not since boot, which is what makes a series of
// them readable.
func (s *Scorer) Drain() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.stats
	s.stats = Stats{}
	out.MaxInferMs = uint32(s.maxInferMs.Swap(0))
	out.MaxGapMs = uint32(s.maxGapMs.Swap(0))
	return out
}

// TakeBargeWindow returns and resets the barge window: how many frames were
// scored at the barge-in bar, the highest score among them, and the bar.
// frames is 0 when the bar never applied (barge-in off, or nothing played).
func (s *Scorer) TakeBargeWindow() (peak, bar float32, frames uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	peak, bar, frames = s.bargePeak, s.bargeBar, s.bargeFrames
	s.bargePeak, s.bargeFrames = 0, 0
	return
}

// Info describes the loaded inference engine, for a log line at startup.
func (s *Scorer) Info() string { return s.info }

// Close stops the scorer goroutine and releases the inference engine. Safe to
// call more than once: it runs both on a config change and at shutdown, and
// those can overlap.
func (s *Scorer) Close() {
	s.stop.Do(func() {
		s.closed.Store(true)
		close(s.quit)
		<-s.done
		// After the goroutine has exited, so no inference is in flight.
		if s.closer != nil {
			_ = s.closer.Close()
		}
	})
}

func (s *Scorer) run() {
	defer close(s.done)
	for {
		var q queued
		select {
		case <-s.quit:
			return
		case q = <-s.ch:
		}
		pcm := q.pcm
		s.mu.Lock()
		reset := s.resetReq
		s.resetReq = false
		threshold, oneFrame, lowBar := s.barsLocked()
		s.stats.Threshold = threshold
		s.mu.Unlock()

		if q.prime {
			reset = true
		}
		if reset {
			s.det.Reset()
			s.mu.Lock()
			s.ready = false
			s.runs[0].reset()
			s.runs[1].reset()
			s.hist, s.trace = nil, nil
			s.mu.Unlock()
		}

		if q.prime {
			for len(pcm) >= 1280 {
				if _, err := s.det.Push(pcm[:1280]); err != nil {
					s.recordErr(err)
					break
				}
				pcm = pcm[1280:]
			}
			s.mu.Lock()
			s.ready = s.det.Ready()
			s.mu.Unlock()
			continue
		}

		t0 := time.Now()
		if _, err := s.det.Push(pcm); err != nil {
			s.recordErr(err)
			continue
		}
		if !s.det.Ready() {
			s.mu.Lock()
			s.stats.Frames++
			s.stats.NotReady++
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		s.ready = true
		s.mu.Unlock()
		score, err := s.det.Score()
		if err != nil {
			s.recordErr(err)
			continue
		}
		var score2 float32
		second := s.det.HasSecond()
		if second {
			if score2, err = s.det.ScoreSecond(); err != nil {
				s.recordErr(err)
				continue
			}
		}

		now := time.Now()
		// Feature extraction plus classification: the whole cost of one frame,
		// which is what has to fit inside the queue's 640ms of slack.
		if ms := now.Sub(t0).Milliseconds(); ms > s.maxInferMs.Load() {
			s.maxInferMs.Store(ms)
		}
		s.mu.Lock()
		s.stats.Frames++
		if score > s.stats.MaxScore {
			s.stats.MaxScore = score
		}
		if second {
			s.stats.Threshold2 = s.threshold2
			if score2 > s.stats.MaxScore2 {
				s.stats.MaxScore2 = score2
			}
		}
		// At the barge-in bar a single frame is not enough: that bar sits ~10x
		// below the wake threshold and scores the assistant's own voice, and
		// one frame there cut long answers off mid-sentence. Two consecutive
		// frames, or one at the normal wake bar: the controller's
		// em_barge.decide.
		if lowBar {
			s.bargeFrames++
			s.bargeBar = threshold
			if score > s.bargePeak {
				s.bargePeak = score
			}
		}
		crossed, at := s.stepLocked(&s.runs[0], score, threshold, oneFrame, lowBar, q.at, now)
		word := 0
		if second {
			bar2, one2, low2 := s.barsForLocked(s.threshold2)
			c2, at2 := s.stepLocked(&s.runs[1], score2, bar2, one2, low2, q.at, now)
			// Both on one frame: the word further over its own bar.
			if c2 && (!crossed || score2-bar2 > score-threshold) {
				crossed, at, word, score, threshold = true, at2, 1, score2, bar2
			}
		}
		if crossed && now.Sub(s.lastCross) < s.refract {
			crossed = false
		}
		if crossed {
			s.stats.Crossings++
			s.lastCross = now
		}
		if word == 0 {
			s.traceFrame(score, threshold, crossed)
		}
		s.mu.Unlock()

		if crossed && s.onCross != nil {
			s.onCross(word, score, threshold, at)
		}
	}
}

// stepLocked advances one word's run state by a frame and says whether that
// word crosses on it, before the shared refractory, and the capture time the
// crossing is dated from. Caller holds mu.
func (s *Scorer) stepLocked(r *runState, score, threshold, oneFrame float32, lowBar bool,
	at, now time.Time) (bool, time.Time) {
	above := score >= threshold
	// At the normal bar a crossing needs minFrames consecutive frames (1 by
	// default). runAts is the frames in the current run at that bar, trimmed to
	// the last `need`; a frame below the bar, or any frame at the barge bar,
	// ends it.
	need := 1
	if !lowBar && s.minFrames > 1 {
		need = s.minFrames
	}
	if above && !lowBar {
		r.runAts = append(r.runAts, at)
		if len(r.runAts) > need {
			copy(r.runAts, r.runAts[len(r.runAts)-need:])
			r.runAts = r.runAts[:need]
		}
	} else {
		r.runAts = r.runAts[:0]
	}
	// One frame at the normal wake bar also crosses at the barge bar: under
	// the echo a real wake word often holds that bar for a single frame
	// (C95 at 3m, 2026-11-18), which the reply alone never reached.
	// Only while the wake bar sits above the pair bar (barsLocked).
	// Not with minFrames > 1, where a wake needs that many frames anyway.
	high := lowBar && s.minFrames <= 1 && oneFrame > 0 && score >= oneFrame
	crossed := high || above && (!lowBar || r.prevAbove) && (lowBar || len(r.runAts) >= need)
	// A crossing at the barge bar is dated from the first of its two
	// frames (docs/listening.md). Dated from the second, the session
	// started a frame late and lost "st" of "stop" (VVV, 2026-10-23). A
	// multi-frame wake is dated from the first frame of the run for the
	// same reason.
	dated := at
	if crossed && lowBar && r.prevAbove {
		dated = r.prevAt
	} else if crossed && need > 1 {
		dated = r.runAts[0]
	}
	r.prevAbove, r.prevAt = above, at
	return crossed, dated
}

func (s *Scorer) recordErr(err error) {
	s.mu.Lock()
	s.stats.Frames++
	s.stats.Errors++
	s.stats.LastErr = err.Error()
	s.mu.Unlock()
}
