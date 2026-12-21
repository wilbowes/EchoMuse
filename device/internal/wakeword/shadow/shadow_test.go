package shadow

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/wakeword"
)

// fakeInferer stands in for ONNX Runtime: it returns correctly shaped tensors
// and a score the test controls. This is the payoff of keeping inference behind
// an interface — every property below is about the scorer's behaviour under
// load, and none of it needs a model, a runtime, or a device.
type fakeInferer struct {
	mu    sync.Mutex
	score float32
	// delay simulates a slow device, which is how the drop path gets tested.
	delay time.Duration
	// failEmbed makes Embed return an error, to check the scorer survives it.
	failEmbed bool
	calls     int
}

func (f *fakeInferer) Melspec(samples []float32) ([]float32, int, error) {
	// Mirror the real model's frame count so the Detector's windowing behaves
	// as it does in production: ceil(samples/160 - 3).
	frames := len(samples)/160 - 3
	if frames < 0 {
		frames = 0
	}
	return make([]float32, frames*wakeword.MelBins), frames, nil
}

func (f *fakeInferer) Embed(window []float32) ([]float32, error) {
	f.mu.Lock()
	f.calls++
	d, fail := f.delay, f.failEmbed
	f.mu.Unlock()
	if fail {
		return nil, errors.New("synthetic embed failure")
	}
	if d > 0 {
		time.Sleep(d)
	}
	return make([]float32, wakeword.FeatDim), nil
}

func (f *fakeInferer) Classify(feats []float32) (float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.score, nil
}

func (f *fakeInferer) set(score float32, delay time.Duration) {
	f.mu.Lock()
	f.score, f.delay = score, delay
	f.mu.Unlock()
}

func frame() []int16 { return make([]int16, wakeword.ChunkSamples) }

// pushAll feeds n frames WITHOUT overflowing the queue, waiting for each to be
// accounted for before sending the next. A tight loop cannot be used where the
// test depends on frames actually being scored: the queue is only queueFrames
// deep, so pushing 16 frames at once drops half of them and the detector never
// reaches Ready. (The flood tests below want exactly that behaviour, and push
// in a tight loop on purpose.)
func pushAll(t *testing.T, s *Scorer, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		before := s.processed()
		s.Push(frame())
		waitFor(t, "a frame to be scored", func() bool { return s.processed() > before })
	}
	if st := s.peek(); st.Drops != 0 {
		t.Fatalf("warm-up dropped %d frames — the test is not measuring what it thinks", st.Drops)
	}
}

// waitFor polls until cond holds, so tests do not depend on a fixed sleep for
// work that happens on another goroutine.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestPushNeverBlocks is the property the whole design exists for: the mic
// goroutine must not be delayed by inference, no matter how slow the device is.
// With a scorer wedged on a very slow model, pushing far more frames than the
// queue holds must still return promptly.
func TestPushNeverBlocks(t *testing.T) {
	inf := &fakeInferer{}
	inf.set(0, 200*time.Millisecond) // pathologically slow
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()

	start := time.Now()
	for i := 0; i < queueFrames*10; i++ {
		s.Push(frame())
	}
	elapsed := time.Since(start)

	// Each frame would cost 200ms if Push waited; 80 frames would be 16s. A
	// generous ceiling still separates the two behaviours by two orders.
	if elapsed > time.Second {
		t.Fatalf("pushing %d frames took %v — Push is blocking on inference",
			queueFrames*10, elapsed)
	}
	st := s.Drain()
	if st.Drops == 0 {
		t.Error("expected drops when the scorer cannot keep up")
	}
	if st.Drops+st.Frames == 0 {
		t.Error("no frames accounted for at all")
	}
}

// TestDropsAreCountedNotSilent pins that a dropped frame is visible. A shadow
// comparison running on a subset of the audio is still useful, but only if you
// know that is what you are looking at.
func TestDropsAreCountedNotSilent(t *testing.T) {
	inf := &fakeInferer{}
	inf.set(0, 50*time.Millisecond)
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()

	const pushed = 40
	for i := 0; i < pushed; i++ {
		s.Push(frame())
	}
	// Let the queue drain so the accounting settles.
	waitFor(t, "scorer to finish the queued frames", func() bool {
		return s.processed()+s.peek().Drops >= pushed
	})
	st := s.Drain()
	if got := st.Frames + st.Drops; got != pushed {
		t.Errorf("accounted for %d frames (%d scored + %d dropped), pushed %d",
			got, st.Frames, st.Drops, pushed)
	}
}

// TestCrossingFiresOncePerUtterance covers the refractory period. Wake scores
// stay above threshold for several consecutive frames, so an unguarded
// implementation reports a burst of crossings for one utterance — which floods
// the log and makes the controller's correlation match an arbitrary one of them.
func TestCrossingFiresOncePerUtterance(t *testing.T) {
	var (
		mu      sync.Mutex
		crosses []float32
	)
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, score, _ float32, at time.Time) {
		mu.Lock()
		crosses = append(crosses, score)
		mu.Unlock()
	})
	defer s.Close()

	// Warm the detector past the not-ready window with silence.
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow)
	waitFor(t, "detector to become ready", func() bool { return s.Ready() })

	// Now a sustained "detection" spanning many frames.
	inf.set(0.9, 0)
	pushAll(t, s, 12)
	waitFor(t, "a crossing to fire", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(crosses) >= 1
	})
	// Give any spurious extra crossings a chance to appear.
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	n := len(crosses)
	mu.Unlock()
	if n != 1 {
		t.Errorf("got %d crossings for one sustained utterance, want 1", n)
	}
	if st := s.Drain(); st.Crossings != 1 {
		t.Errorf("stats recorded %d crossings, want 1", st.Crossings)
	}
}

// TestBelowThresholdDoesNotCross keeps the obvious direction honest, and checks
// MaxScore is reported — the number that distinguishes "nearly detecting" from
// "nowhere close", which is the whole point of shadow mode when a wake is
// missed.
func TestBelowThresholdDoesNotCross(t *testing.T) {
	var fired int
	var mu sync.Mutex
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		fired++
		mu.Unlock()
	})
	defer s.Close()

	inf.set(0.42, 0)
	pushAll(t, s, wakeword.FeatWindow+5)

	mu.Lock()
	got := fired
	mu.Unlock()
	if got != 0 {
		t.Errorf("%d crossings fired below threshold", got)
	}
	st := s.Drain()
	if st.Crossings != 0 {
		t.Errorf("recorded %d crossings below threshold", st.Crossings)
	}
	if st.MaxScore != 0.42 {
		t.Errorf("MaxScore %v, want 0.42 — a missed wake needs the near-miss score", st.MaxScore)
	}
}

// TestInferenceErrorsDoNotStopScoring: losing shadow data is always preferable
// to losing the audio path, so an inference failure must be counted and
// survived rather than killing the goroutine.
func TestInferenceErrorsDoNotStopScoring(t *testing.T) {
	inf := &fakeInferer{failEmbed: true}
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()

	for i := 0; i < 5; i++ {
		before := s.processed()
		s.Push(frame())
		waitFor(t, "a frame to be accounted for", func() bool { return s.processed() > before })
	}
	waitFor(t, "errors to be recorded", func() bool { return s.peek().Errors >= 5 })

	// Recover, and confirm the scorer is still alive and scoring.
	inf.mu.Lock()
	inf.failEmbed = false
	inf.mu.Unlock()
	st := s.Drain()
	if st.Errors < 5 || st.LastErr == "" {
		t.Errorf("errors not recorded: %+v", st)
	}

	pushAll(t, s, wakeword.FeatWindow+2)
	if st := s.peek(); st.Frames == 0 || st.Errors != 0 {
		t.Errorf("scoring did not resume cleanly after errors: %+v", st)
	}
}

// TestDrainZeroesCounters pins that stats are per-window, not cumulative since
// boot: a series of windows is readable, a series of running totals is not.
func TestDrainZeroesCounters(t *testing.T) {
	inf := &fakeInferer{}
	inf.set(0.3, 0)
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()

	pushAll(t, s, wakeword.FeatWindow+1)
	if first := s.Drain(); first.Frames == 0 {
		t.Fatal("first Drain returned no frames")
	}
	if second := s.Drain(); second.Frames != 0 || second.MaxScore != 0 {
		t.Errorf("second Drain returned %+v, want zeroed", second)
	}
}

// TestResetClearsDetectorState guards the mic-restart case: a StopMic/StartMic
// pair happens after every voice turn, and audio from before the gap must not
// contribute to a score after it.
func TestResetClearsDetectorState(t *testing.T) {
	inf := &fakeInferer{}
	inf.set(0.1, 0)
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()

	pushAll(t, s, wakeword.FeatWindow)
	waitFor(t, "detector to become ready", func() bool { return s.Ready() })

	s.Reset()
	// The reset is applied by the scorer goroutine on the next frame.
	s.Push(frame())
	waitFor(t, "reset to take effect", func() bool { return !s.Ready() })
}

// TestCloseIsIdempotent — Close runs on config changes and on shutdown, and
// those can overlap.
func TestCloseIsIdempotent(t *testing.T) {
	s := NewScorer(&fakeInferer{}, 0.5, nil)
	s.Close()
	s.Close()
}

// processed and peek let tests observe the scorer without racing on state the
// scorer goroutine owns, and without consuming the counters the way Drain does.
func (s *Scorer) processed() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Frames
}

func (s *Scorer) peek() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// TestBargeThresholdAppliesOnlyWhileSpeaking is the fix for the bug that made
// every barge-in look like an on-device miss: the controller lowers its wake bar
// to bargeInThreshold during playback (echo at the mic is ~25dB louder than the
// person, so speech-over-TTS scores are depressed), and a device scoring against
// the normal threshold is not answering the same question.
func TestBargeThresholdAppliesOnlyWhileSpeaking(t *testing.T) {
	var speaking bool
	var mu sync.Mutex
	var crosses int

	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetBargeThreshold(0.10, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return speaking
	})

	// A score of 0.2 is below the normal bar and above the barge bar.
	inf.set(0.2, 0)
	pushAll(t, s, wakeword.FeatWindow+2)
	mu.Lock()
	got := crosses
	mu.Unlock()
	if got != 0 {
		t.Errorf("crossed at 0.2 with the speaker idle (bar should be 0.5)")
	}
	if thr := s.peek().Threshold; thr != 0.5 {
		t.Errorf("reported threshold %v while idle, want 0.5", thr)
	}

	// Now the speaker is streaming: the same score must cross.
	mu.Lock()
	speaking = true
	mu.Unlock()
	s.Drain()
	pushAll(t, s, 3)
	waitFor(t, "a barge crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses >= 1
	})
	if thr := s.peek().Threshold; thr != 0.10 {
		t.Errorf("reported threshold %v while speaking, want 0.10", thr)
	}
}

// TestBargeThresholdIgnoredWhenUnset keeps an un-configured scorer behaving
// exactly as before — a controller that never sends a barge threshold must not
// change the device's behaviour.
func TestBargeThresholdIgnoredWhenUnset(t *testing.T) {
	inf := &fakeInferer{}
	var fired int
	var mu sync.Mutex
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		fired++
		mu.Unlock()
	})
	defer s.Close()
	// Speaker "active", but no barge threshold configured.
	s.SetBargeThreshold(0, func() bool { return true })
	inf.set(0.2, 0)
	pushAll(t, s, wakeword.FeatWindow+2)
	mu.Lock()
	defer mu.Unlock()
	if fired != 0 {
		t.Errorf("crossed at 0.2 with no barge threshold set")
	}
}

// TestBargeThresholdNeverRaisesTheBar: if someone configures a barge threshold
// ABOVE the normal one, the normal one still wins. The barge threshold exists to
// make detection easier during playback, never harder.
func TestBargeThresholdNeverRaisesTheBar(t *testing.T) {
	inf := &fakeInferer{}
	var fired int
	var mu sync.Mutex
	s := NewScorer(inf, 0.3, func(int, float32, float32, time.Time) {
		mu.Lock()
		fired++
		mu.Unlock()
	})
	defer s.Close()
	s.SetBargeThreshold(0.9, func() bool { return true })
	inf.set(0.4, 0) // above the normal 0.3, below the misconfigured 0.9
	pushAll(t, s, wakeword.FeatWindow+2)
	waitFor(t, "a crossing at the normal threshold", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return fired >= 1
	})
}

func TestDrainReportsAndResetsTheTimingMaxima(t *testing.T) {
	// These exist to explain drops, which is a question about the TAIL — so
	// they must be maxima that survive being surrounded by fast frames, and
	// must reset per window, or one early stall would haunt every later report.
	s := NewScorer(&fakeInferer{}, 0.5, nil)
	defer s.Close()

	s.maxInferMs.Store(37)
	s.maxGapMs.Store(812)

	got := s.Drain()
	if got.MaxInferMs != 37 {
		t.Fatalf("MaxInferMs = %d, want 37", got.MaxInferMs)
	}
	if got.MaxGapMs != 812 {
		t.Fatalf("MaxGapMs = %d, want 812", got.MaxGapMs)
	}

	again := s.Drain()
	if again.MaxInferMs != 0 || again.MaxGapMs != 0 {
		t.Fatalf("maxima must reset per window, got infer=%d gap=%d",
			again.MaxInferMs, again.MaxGapMs)
	}
}

func TestTheFirstFrameRecordsNoProducerGap(t *testing.T) {
	// A zero-valued lastPush would make the first frame look like a gap of
	// however long the process had been running — an enormous MaxGapMs on
	// every startup, pointing at a producer stall that never happened.
	s := NewScorer(&fakeInferer{}, 0.5, nil)
	defer s.Close()

	s.Push(make([]int16, 1280))
	if got := s.maxGapMs.Load(); got != 0 {
		t.Fatalf("first frame must not record a gap, got %dms", got)
	}
}

func TestTheProducerGapIsMeasuredForBothEntryPoints(t *testing.T) {
	// Measured in enqueue rather than in Push/PushBytes so one site covers
	// both — the same reason drops are counted in exactly one place.
	s := NewScorer(&fakeInferer{}, 0.5, nil)
	defer s.Close()

	s.Push(make([]int16, 1280))
	time.Sleep(25 * time.Millisecond)
	s.PushBytes(make([]byte, 2560))

	if got := s.maxGapMs.Load(); got < 20 {
		t.Fatalf("gap across Push -> PushBytes should be ~25ms, got %dms", got)
	}
}

// TestCrossingReportsTheThresholdItCleared pins the value the controller
// records against the turn. During playback the bar drops to the barge-in
// threshold, and reporting the nominal one instead is what once produced rows
// claiming a wake had fired below its own threshold — self-contradictory data
// that made every barge-in look like an on-device miss.
//
// Reported from the scorer rather than re-derived by the callback because only
// the scorer knows: the bar depends on whether the speaker was streaming at the
// instant the frame was SCORED, and playback can end before the callback runs.
func TestCrossingReportsTheThresholdItCleared(t *testing.T) {
	var speaking bool
	var mu sync.Mutex
	var got []float32

	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, _, threshold float32, _ time.Time) {
		mu.Lock()
		got = append(got, threshold)
		mu.Unlock()
	})
	defer s.Close()
	s.SetBargeThreshold(0.10, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return speaking
	})

	// Idle: a strong score clears the normal bar, and must say so.
	inf.set(0.9, 0)
	pushAll(t, s, wakeword.FeatWindow+2)
	waitFor(t, "an idle crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) >= 1
	})
	mu.Lock()
	if got[0] != 0.5 {
		t.Errorf("idle crossing reported threshold %v, want 0.5", got[0])
	}
	// Speaking: a weak score clears only the barge bar, and must report THAT.
	speaking = true
	mu.Unlock()
	inf.set(0.2, 0)
	// Past the refractory period, or the second crossing is suppressed.
	time.Sleep(DefaultRefractory + 50*time.Millisecond)
	pushAll(t, s, 3)
	waitFor(t, "a barge crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) >= 2
	})
	mu.Lock()
	defer mu.Unlock()
	if got[1] != 0.10 {
		t.Errorf("barge crossing reported threshold %v, want 0.10 — the bar it "+
			"actually cleared, not the nominal one", got[1])
	}
}

// TestCloseDuringPushDoesNotPanic reproduces the crash a wake word change
// caused on hardware (2026-08-16).
//
// The mic goroutine captures the scorer pointer ONCE per stream and keeps
// pushing to it for the life of that stream. A config push replaces the
// scorer and closes the old one underneath it. While Close() closed the
// channel enqueue sends on, the next 80ms frame panicked the process with
// "send on closed channel" — the device died and start_server.sh restarted
// it seconds later, which read as "changing the wake word crashes the Dot".
//
// Present since shadow mode shipped and latent because it needs BOTH
// on-device scoring active AND the model changed.
func TestCloseDuringPushDoesNotPanic(t *testing.T) {
	for i := 0; i < 50; i++ {
		s := NewScorer(&fakeInferer{score: 0.1}, 0.5, func(int, float32, float32, time.Time) {})

		var wg sync.WaitGroup
		wg.Add(1)
		go func() { // the mic goroutine, holding the pointer it started with
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s.Push(make([]int16, 1280))
			}
		}()

		time.Sleep(time.Duration(i%5) * time.Millisecond)
		s.Close() // the config push
		wg.Wait()

		s.Close() // documented as safe to call twice
	}
}

// TestBargeBarNeedsTwoConsecutiveFrames: at the barge-in bar one frame is not a
// wake. That bar is ~10x below the wake threshold and scores the assistant's
// own voice, and a single-frame rule cut long answers off (em_barge.decide).
func TestBargeBarNeedsTwoConsecutiveFrames(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetBargeThreshold(0.10, func() bool { return true })

	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	// Alternate above and below the bar: never two in a row.
	for i := 0; i < 6; i++ {
		inf.set(0.2, 0)
		pushAll(t, s, 1)
		inf.set(0.0, 0)
		pushAll(t, s, 1)
	}
	mu.Lock()
	got := crosses
	mu.Unlock()
	if got != 0 {
		t.Fatalf("crossed %d times on isolated frames at the barge bar", got)
	}
	inf.set(0.2, 0)
	pushAll(t, s, 2)
	waitFor(t, "a two-frame barge crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestBargeBarFiresOnOneFrameAtTheWakeBar: one frame at the normal wake bar
// is a wake word while the speaker plays too, and is dated from that frame.
// Under the echo a real one often holds the bar for a single frame.
func TestBargeBarFiresOnOneFrameAtTheWakeBar(t *testing.T) {
	got := make(chan time.Time, 4)
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, _, _ float32, at time.Time) { got <- at })
	defer s.Close()
	s.SetBargeThreshold(0.25, func() bool { return true })
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	// The reply's worst single frame in a 20-minute soak: not a barge.
	inf.set(0.302, 0)
	pushAll(t, s, 1)
	inf.set(0.0, 0)
	pushAll(t, s, 1)
	inf.set(0.6, 0)
	at := time.Now().Add(-300 * time.Millisecond)
	b := make([]byte, wakeword.ChunkSamples*2)
	s.PushBytesAt(b, at)
	select {
	case c := <-got:
		if !c.Equal(at) {
			t.Fatalf("crossing dated %v off its frame", c.Sub(at))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("one frame at the wake bar did not cross during playback")
	}
	select {
	case <-got:
		t.Fatal("crossed twice: the 0.302 frame counted")
	default:
	}
}

// TestLowWakeThresholdKeepsThePairRuleDuringAReply: a wake threshold at or
// under bargeInThreshold (office Dot, 2026-11-20: both 0.25) used to switch the
// reply rules off, so one frame at that bar was enough to cut a reply (0.317).
// While a reply plays it now takes two consecutive frames at bargeInThreshold,
// with no one-frame rule (the wake bar is no higher than the pair bar). A wake
// bar above the barge bar keeps the one-frame rule, whatever its value. Music
// alone and idle keep the one-frame wake.
func TestLowWakeThresholdKeepsThePairRuleDuringAReply(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	speaker, reply := true, true
	inf := &fakeInferer{}
	open := func(wake float32) *Scorer {
		s := NewScorer(inf, wake, func(int, float32, float32, time.Time) {
			mu.Lock()
			crosses++
			mu.Unlock()
		})
		s.SetBargeThreshold(0.25, func() bool { mu.Lock(); defer mu.Unlock(); return speaker })
		s.SetReplyAudible(func() bool { mu.Lock(); defer mu.Unlock(); return reply })
		inf.set(0.0, 0)
		pushAll(t, s, wakeword.FeatWindow+1)
		return s
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return crosses }

	want := 0
	for _, wake := range []float32{0.25, 0.20} {
		s := open(wake)
		for _, v := range []float32{0.25, 0.317, 0.49, 0.55, 0.9} {
			inf.set(v, 0)
			pushAll(t, s, 1)
			inf.set(0.0, 0)
			pushAll(t, s, 1)
		}
		// Wake under the barge bar: a pair at the wake bar is not enough.
		inf.set(0.22, 0)
		pushAll(t, s, 2)
		inf.set(0.0, 0)
		pushAll(t, s, 1)
		if got := count(); got != want {
			s.Close()
			t.Fatalf("wake %.2f: crossed %d times on single frames during a reply", wake, got-want)
		}
		if _, bar, n := s.TakeBargeWindow(); n == 0 || bar != 0.25 {
			s.Close()
			t.Fatalf("wake %.2f: barge window frames %d bar %.2f: the reply rules were not in force", wake, n, bar)
		}
		// Two in a row at the barge bar: a barge.
		inf.set(0.3, 0)
		pushAll(t, s, 2)
		want++
		waitFor(t, "a two-frame barge", func() bool { return count() == want })
		s.Close()
	}

	// A wake bar above the barge bar, under 0.5: one frame at it still barges.
	s2 := open(0.40)
	defer s2.Close()
	inf.set(0.40, 0)
	pushAll(t, s2, 1)
	want++
	waitFor(t, "a one-frame barge at the wake bar", func() bool { return count() == want })

	// Music only: one frame at the wake threshold wakes, as before.
	mu.Lock()
	reply = false
	mu.Unlock()
	s3 := open(0.25)
	defer s3.Close()
	inf.set(0.3, 0)
	pushAll(t, s3, 1)
	want++
	waitFor(t, "a one-frame wake over music", func() bool { return count() == want })

	// Idle: the same.
	mu.Lock()
	speaker = false
	mu.Unlock()
	s4 := open(0.25)
	defer s4.Close()
	inf.set(0.3, 0)
	pushAll(t, s4, 1)
	want++
	waitFor(t, "an idle one-frame wake", func() bool { return count() == want })
}

// TestMinFramesKeepsTheBargeBarAtTwoFrames: with OWW_MIN_FRAMES above 1 a
// wake needs that many frames, so one frame at the wake bar does not barge.
func TestMinFramesKeepsTheBargeBarAtTwoFrames(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetMinFrames(2)
	s.SetBargeThreshold(0.25, func() bool { return true })
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	for i := 0; i < 4; i++ {
		inf.set(0.9, 0)
		pushAll(t, s, 1)
		inf.set(0.0, 0)
		pushAll(t, s, 1)
	}
	inf.set(0.3, 0)
	pushAll(t, s, 2)
	waitFor(t, "only the two-frame crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
	mu.Lock()
	defer mu.Unlock()
	if crosses != 1 {
		t.Fatalf("crossed %d times, want 1", crosses)
	}
}

// TestNormalBarStillFiresOnOneFrame: the two-frame rule is for the barge bar
// only. At the wake threshold one frame is a wake, as it always was.
func TestNormalBarStillFiresOnOneFrame(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0)
	pushAll(t, s, 1)
	waitFor(t, "a one-frame crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestNormalBarMinFramesNeedsConsecutiveFrames: with SetMinFrames(2) a wake
// needs two frames in a row at the normal bar, so a one-frame spike (a click, a
// consonant in passing speech) does not cross while a held score still does.
func TestNormalBarMinFramesNeedsConsecutiveFrames(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetMinFrames(2)

	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	// Alternate above and below the bar: never two in a row.
	for i := 0; i < 6; i++ {
		inf.set(0.9, 0)
		pushAll(t, s, 1)
		inf.set(0.0, 0)
		pushAll(t, s, 1)
	}
	if got := s.peek().Crossings; got != 0 {
		t.Fatalf("crossed %d times on isolated frames with minFrames=2", got)
	}
	inf.set(0.9, 0)
	pushAll(t, s, 2)
	waitFor(t, "a two-frame crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestNormalBarMinFramesCountsToN: the rule is "N in a row", not just two.
func TestNormalBarMinFramesCountsToN(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetMinFrames(3)

	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0)
	pushAll(t, s, 2)
	if got := s.peek().Crossings; got != 0 {
		t.Fatalf("crossed after 2 frames with minFrames=3")
	}
	pushAll(t, s, 1)
	waitFor(t, "a three-frame crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestNormalBarMinFramesDatesFromTheFirstFrame: as at the barge bar, the
// private session starts from the crossing's date, so a multi-frame wake is
// dated from the first frame of the run, not the frame that completed it.
func TestNormalBarMinFramesDatesFromTheFirstFrame(t *testing.T) {
	got := make(chan time.Time, 1)
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, _, _ float32, at time.Time) { got <- at })
	defer s.Close()
	s.SetMinFrames(2)
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0)
	first := time.Now().Add(-500 * time.Millisecond)
	b := make([]byte, wakeword.ChunkSamples*2)
	s.PushBytesAt(b, first)
	s.PushBytesAt(b, first.Add(80*time.Millisecond))
	select {
	case at := <-got:
		if !at.Equal(first) {
			t.Fatalf("crossing dated %v after the first frame, want 0", at.Sub(first))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no crossing")
	}
}

// TestMinFramesIsCapped: a value past MaxMinFrames is held to it, so a typo
// in OWW_MIN_FRAMES cannot leave an Echo that never wakes.
func TestMinFramesIsCapped(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetMinFrames(50)

	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0)
	pushAll(t, s, MaxMinFrames)
	waitFor(t, "a crossing at the cap", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestMinFramesDoesNotChangeTheBargeBar: the barge bar keeps its own two-frame
// rule whatever minFrames is, so a larger value cannot make barge-in sluggish.
func TestMinFramesDoesNotChangeTheBargeBar(t *testing.T) {
	var mu sync.Mutex
	var crosses int
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(int, float32, float32, time.Time) {
		mu.Lock()
		crosses++
		mu.Unlock()
	})
	defer s.Close()
	s.SetMinFrames(3)
	s.SetBargeThreshold(0.10, func() bool { return true })

	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.2, 0)
	pushAll(t, s, 2)
	waitFor(t, "a two-frame barge crossing", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return crosses == 1
	})
}

// TestCrossingReportsCaptureTime: the time handed to the callback is when the
// crossing frame was captured, not when inference got round to it. The queue
// holds up to 640ms, and arbitration and the private-listening session both
// measure from capture.
func TestCrossingReportsCaptureTime(t *testing.T) {
	got := make(chan time.Time, 1)
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, _, _ float32, at time.Time) { got <- at })
	defer s.Close()
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0)
	captured := time.Now().Add(-500 * time.Millisecond)
	b := make([]byte, wakeword.ChunkSamples*2)
	s.PushBytesAt(b, captured)
	select {
	case at := <-got:
		if !at.Equal(captured) {
			t.Fatalf("callback got %v, want the capture time %v", at, captured)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no crossing")
	}
}

// TestBargeCrossingIsDatedFromItsFirstFrame: at the barge bar a crossing
// needs two frames, and the private session starts from its date, so dating
// it from the second started the session a frame into the command.
func TestBargeCrossingIsDatedFromItsFirstFrame(t *testing.T) {
	got := make(chan time.Time, 1)
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, func(_ int, _, _ float32, at time.Time) { got <- at })
	defer s.Close()
	s.SetBargeThreshold(0.25, func() bool { return true })
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.3, 0)
	first := time.Now().Add(-500 * time.Millisecond)
	b := make([]byte, wakeword.ChunkSamples*2)
	s.PushBytesAt(b, first)
	s.PushBytesAt(b, first.Add(80*time.Millisecond))
	select {
	case at := <-got:
		if !at.Equal(first) {
			t.Fatalf("barge crossing dated %v, want the first frame's %v", at.Sub(first), time.Duration(0))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no crossing")
	}
}

// TestBargeWindowReportsThePeakAtTheBargeBar: the private path's replacement
// for the controller barge watcher's "peak=" line.
func TestBargeWindowReportsThePeakAtTheBargeBar(t *testing.T) {
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()
	playing := false
	var mu sync.Mutex
	s.SetBargeThreshold(0.25, func() bool { mu.Lock(); defer mu.Unlock(); return playing })
	inf.set(0.0, 0)
	pushAll(t, s, wakeword.FeatWindow+1)
	inf.set(0.9, 0) // idle: a wake, but not a barge-window frame
	pushAll(t, s, 1)
	if _, _, n := s.TakeBargeWindow(); n != 0 {
		t.Fatalf("counted %d barge frames while idle", n)
	}
	mu.Lock()
	playing = true
	mu.Unlock()
	inf.set(0.18, 0)
	pushAll(t, s, 3)
	peak, bar, n := s.TakeBargeWindow()
	if n != 3 || bar != 0.25 || peak < 0.17 || peak > 0.19 {
		t.Fatalf("window = peak %.3f bar %.2f frames %d", peak, bar, n)
	}
	if _, _, n := s.TakeBargeWindow(); n != 0 {
		t.Fatal("window not reset")
	}
}

// A primed scorer scores the very next frame: a tap starting a reply cold was
// deaf for its first ~1.5s (41C8, 2026-11-20). The history takes one queue
// slot, so it cannot crowd out live frames.
func TestPrimeLetsTheNextFrameScore(t *testing.T) {
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()
	s.Prime(make([]byte, 25*2*wakeword.ChunkSamples))
	waitFor(t, "primed", s.Ready)
	if st := s.peek(); st.Frames != 0 {
		t.Fatalf("priming counted %d frames as scored", st.Frames)
	}
	s.Push(frame())
	waitFor(t, "first frame", func() bool { return s.processed() == 1 })
	if st := s.peek(); st.NotReady != 0 {
		t.Errorf("first frame after priming was not ready (%d)", st.NotReady)
	}
}
