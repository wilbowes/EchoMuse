package client

import (
	"reflect"
	"testing"

	"github.com/wilbowes/EchoMuse/internal/beamformer"
	"github.com/wilbowes/EchoMuse/internal/wakeword/shadow"
	"github.com/wilbowes/EchoMuse/pkg/board"
)

type nopInferer struct{}

func (nopInferer) Melspec([]float32) ([]float32, int, error) { return nil, 0, nil }
func (nopInferer) Embed([]float32) ([]float32, error)        { return nil, nil }
func (nopInferer) Classify([]float32) (float32, error)       { return 0, nil }

// No tap repeats the wake stream's microphone, wherever the last turn was.
func TestTapsSkipTheStreamsOwnMic(t *testing.T) {
	all := []int{2, 3, 0, 1} // spread from the last turn's direction
	for _, c := range []struct {
		sel, n int
		want   []int
	}{
		{2, 3, []int{3, 0, 1}}, // the stream is on the last turn's mic
		{1, 3, []int{2, 3, 0}}, // it is not: the old plan tapped 1, the stream's own
		{0, 2, []int{2, 3}},
		{9, 3, []int{2, 3, 0}}, // a mic outside the spread
	} {
		if got := tapChannels(append(all, all...), c.sel, c.n); !reflect.DeepEqual(got, c.want) {
			t.Errorf("sel %d n %d: %v, want %v", c.sel, c.n, got, c.want)
		}
	}
}

// On six perimeter mics with the stream on the centre, the taps are every
// other mic, not the three beside the last turn's direction.
func TestTapsSpreadRoundSixMics(t *testing.T) {
	all := []int{2, 3, 4, 5, 0, 1}
	for _, c := range []struct {
		sel, n int
		want   []int
	}{
		{6, 3, []int{2, 4, 0}},
		{6, 2, []int{2, 5}},
		{2, 3, []int{3, 4, 0}}, // the stream on a perimeter mic: never tapped
		{6, 9, []int{2, 3, 4, 5, 0, 1}},
		{6, 0, []int{}},
	} {
		if got := tapChannels(all, c.sel, c.n); !reflect.DeepEqual(got, c.want) {
			t.Errorf("sel %d n %d: %v, want %v", c.sel, c.n, got, c.want)
		}
	}
}

// The stream's mic moving mid-reply re-plans the taps without it, and only
// the tap whose mic changed starts over; the others keep their audio.
func TestTapsReplanWhenTheStreamMovesMidReply(t *testing.T) {
	d := &DataClient{beam: beamformer.New(board.Crumpet.Hardware.Mics)}
	sc := make([]*shadow.Scorer, 3)
	for i := range sc {
		sc[i] = shadow.NewScorer(nopInferer{}, 0.5, nil)
	}
	d.SetTapScorers(sc, func() bool { return true })
	defer d.SetTapScorers(nil, nil)

	if got := d.tapPlan(2); !reflect.DeepEqual(got, []int{1, 3, 0}) {
		t.Fatalf("reply start on ch2: taps %v, want [1 3 0]", got)
	}
	for i := range d.taps.bufs {
		d.taps.bufs[i] = append(d.taps.bufs[i], 1)
	}
	if got := d.tapPlan(2); !reflect.DeepEqual(got, []int{1, 3, 0}) {
		t.Fatalf("same mic: taps %v, want [1 3 0]", got)
	}
	if got := d.tapPlan(1); !reflect.DeepEqual(got, []int{2, 3, 0}) {
		t.Fatalf("stream moved to ch1: taps %v, want [2 3 0]", got)
	}
	for i, want := range []int{0, 1, 1} {
		if got := len(d.taps.bufs[i]); got != want {
			t.Errorf("tap %d holds %d bytes, want %d", i, got, want)
		}
	}
}
