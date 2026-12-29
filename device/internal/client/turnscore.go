package client

import (
	"math"
	"time"
)

// The speech score that goes up with each Opus frame of a turn. The controller
// holds a turn until somebody speaks (em_speechgate), and it cannot judge that
// from decoded audio: of 30 quiet whispers the gate opened for 28 raw and 18
// after Opus, though they transcribed alike (docs/history/device.md,
// 2026-12-26). So the frame is scored here, before it is encoded. A turn that
// cannot be scored goes up raw and the controller scores it as before.
//
// The two ways of scoring and their numbers are em_speechgate's and must stay
// equal to them (tests/test_opus_turns.py).
const (
	residueChunk     = 640   // 40 ms, a frame scoring as the mean of its two
	quietChunk       = 512   // Silero's own, a frame scoring as its best
	quietFloorDBFS   = -45.0 // a QUIET turn is scored as if its room sat here
	quietGainMaxDB   = 6.0
	playbackSettle   = 2 * time.Second // our own sound may still be in the room
	turnScoreMaxByte = 255
)

// vadStepper runs one chunk through a speech model, carrying its state.
type vadStepper interface {
	Step(chunk []float32) (float32, error)
}

// turnScorer scores one turn's frames in order.
type turnScorer struct {
	vad   vadStepper
	quiet bool    // the Echo was silent when the turn began
	gain  float32 // on what is scored; never on what is sent
	rest  []float32
}

// newTurnScorer picks the scoring for a turn starting now. floor is the room's
// noise floor (RMS, 0..1), 0 while it is not measured.
func newTurnScorer(vad vadStepper, playing bool, floor float64) *turnScorer {
	return &turnScorer{vad: vad, quiet: !playing, gain: turnScoreGain(!playing, floor)}
}

func turnScoreGain(quiet bool, floor float64) float32 {
	if !quiet || floor <= 0 {
		return 1
	}
	db := quietFloorDBFS - 20*math.Log10(floor)
	return float32(math.Pow(10, math.Min(math.Max(db, 0), quietGainMaxDB)/20))
}

// score returns the speech probability of one frame, 0..1.
func (t *turnScorer) score(pcm []byte) (float32, error) {
	x := monoFloat(pcm)
	if t.gain != 1 {
		for i, v := range x {
			x[i] = min(max(v*t.gain, -1), 1)
		}
	}
	size := residueChunk
	if t.quiet {
		// Not a whole number of chunks to a frame: the rest waits for the next.
		size = quietChunk
		x = append(t.rest, x...)
	}
	var sum, best float32
	n := 0
	for ; len(x) >= size; x = x[size:] {
		p, err := t.vad.Step(x[:size])
		if err != nil {
			return 0, err
		}
		sum += p
		best = max(best, p)
		n++
	}
	if t.quiet {
		t.rest = append([]float32(nil), x...)
		return best, nil
	}
	if n == 0 {
		return 0, nil
	}
	return sum / float32(n), nil
}

// scoreByte is a probability as the wire carries it. 0.5, the gate's bar, is
// 128 and reads back as 0.502, so rounding never moves a frame across it.
func scoreByte(p float32) byte {
	return byte(math.Round(float64(min(max(p, 0), 1)) * turnScoreMaxByte))
}

// SetPlaybackAudible gives the client the question "has this Echo played
// music or a reply within hold?". The wake cue does not count.
func (d *DataClient) SetPlaybackAudible(audible func(hold time.Duration) bool) {
	d.playbackAudible = audible
}

// turnScorer makes the scorer for a turn starting now, or nil without the
// speech model, when the turn goes up raw. Not known to be silent is playing.
func (d *DataClient) turnScorer() *turnScorer {
	v := d.loadSilero()
	if v == nil {
		return nil
	}
	playing := d.playbackAudible == nil || d.playbackAudible(playbackSettle)
	return newTurnScorer(v.Stream(), playing, d.ListenFloor())
}
