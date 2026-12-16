package shadow

import (
	"sync"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/wakeword"
)

// twoWords is fakeInferer with a second classifier (#112).
type twoWords struct {
	fakeInferer
	mu2    sync.Mutex
	score2 float32
}

func (f *twoWords) HasSecond() bool { return true }

func (f *twoWords) ClassifySecond([]float32) (float32, error) {
	f.mu2.Lock()
	defer f.mu2.Unlock()
	return f.score2, nil
}

func (f *twoWords) set2(s float32) { f.mu2.Lock(); f.score2 = s; f.mu2.Unlock() }

type crossing struct {
	word         int
	score, bar   float32
}

func twoWordScorer(t *testing.T, inf *twoWords, bar1, bar2 float32) (*Scorer, chan crossing) {
	t.Helper()
	got := make(chan crossing, 8)
	s := NewScorer(inf, bar1, func(word int, score, bar float32, _ time.Time) {
		got <- crossing{word, score, bar}
	})
	s.SetThreshold2(bar2)
	t.Cleanup(func() { s.Close() })
	pushAll(t, s, wakeword.FeatWindow+1) // warm up, all scores 0
	return s, got
}

func expect(t *testing.T, got chan crossing, want crossing) {
	t.Helper()
	select {
	case c := <-got:
		if c != want {
			t.Fatalf("crossing %+v, want %+v", c, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no crossing, want %+v", want)
	}
}

func expectNone(t *testing.T, got chan crossing) {
	t.Helper()
	select {
	case c := <-got:
		t.Fatalf("unexpected crossing %+v", c)
	default:
	}
}

// The second word crosses at ITS bar, named as word 1, and the first word's
// bar does not apply to it: livekit at 0.70 beside the forge at 0.5.
func TestSecondWordCrossesAtItsOwnBar(t *testing.T) {
	inf := &twoWords{}
	s, got := twoWordScorer(t, inf, 0.5, 0.7)
	inf.set2(0.6) // over word 0's bar, under its own
	pushAll(t, s, 1)
	expectNone(t, got)
	inf.set2(0.75)
	pushAll(t, s, 1)
	expect(t, got, crossing{1, 0.75, 0.7})
	if st := s.Drain(); st.MaxScore2 != 0.75 || st.Threshold2 != 0.7 || st.Crossings != 1 {
		t.Fatalf("stats %+v", st)
	}
}

// One wake at a time: a crossing of either word holds both off for the
// refractory, so saying one word right after the other is one turn.
func TestRefractoryIsShared(t *testing.T) {
	inf := &twoWords{}
	s, got := twoWordScorer(t, inf, 0.5, 0.5)
	inf.set(0.9, 0)
	pushAll(t, s, 1)
	expect(t, got, crossing{0, 0.9, 0.5})
	inf.set(0, 0)
	inf.set2(0.9)
	pushAll(t, s, 1)
	expectNone(t, got)
}

// Both over their bars on one frame: the word further over its own bar.
func TestBothOnOneFrameTheFurtherOverWins(t *testing.T) {
	inf := &twoWords{}
	s, got := twoWordScorer(t, inf, 0.5, 0.7)
	inf.set(0.55, 0) // +0.05
	inf.set2(0.9)    // +0.20
	pushAll(t, s, 1)
	expect(t, got, crossing{1, 0.9, 0.7})
	expectNone(t, got)
}

// minFrames applies to each word's own run: a frame of word 0 then a frame of
// word 1 is not a two-frame run of either.
func TestRunsAreKeptPerWord(t *testing.T) {
	inf := &twoWords{}
	s, got := twoWordScorer(t, inf, 0.5, 0.5)
	s.SetMinFrames(2)
	inf.set(0.9, 0)
	pushAll(t, s, 1)
	inf.set(0, 0)
	inf.set2(0.9)
	pushAll(t, s, 1)
	expectNone(t, got)
	pushAll(t, s, 1) // word 1's second frame
	expect(t, got, crossing{1, 0.9, 0.5})
}

// The barge bar applies to the second word too: either word interrupts a reply.
func TestSecondWordBarges(t *testing.T) {
	inf := &twoWords{}
	s, got := twoWordScorer(t, inf, 0.5, 0.7)
	s.SetBargeThreshold(0.25, func() bool { return true })
	inf.set2(0.3)
	pushAll(t, s, 1)
	expectNone(t, got) // one frame at the barge bar is not a barge
	pushAll(t, s, 1)
	expect(t, got, crossing{1, 0.3, 0.25})
}

// One word: nothing about the second is scored or reported.
func TestOneWordReportsNoSecond(t *testing.T) {
	inf := &fakeInferer{}
	s := NewScorer(inf, 0.5, nil)
	defer s.Close()
	s.SetThreshold2(0.7)
	pushAll(t, s, wakeword.FeatWindow+1)
	if s.HasSecond() {
		t.Fatal("HasSecond without a second classifier")
	}
	if st := s.Drain(); st.MaxScore2 != 0 || st.Threshold2 != 0 {
		t.Fatalf("stats %+v", st)
	}
}
