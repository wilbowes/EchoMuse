package client

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/wilbowes/EchoMuse/internal/opus"
)

// steps plays back one probability per chunk and records what it was given.
type steps struct {
	probs []float32
	got   [][]float32
	err   error
}

func (s *steps) Step(x []float32) (float32, error) {
	s.got = append(s.got, append([]float32(nil), x...))
	if s.err != nil {
		return 0, s.err
	}
	if len(s.probs) == 0 {
		return 0, nil
	}
	p := s.probs[0]
	s.probs = s.probs[1:]
	return p, nil
}

// silent is a scorer that hears nothing, for tests about the encoder.
func silent() *turnScorer { return newTurnScorer(&steps{}, true, 0) }

// 1280 is not a whole number of 512s: chunks run across frames with nothing
// skipped, repeated or out of order.
func TestAQuietTurnIsScoredInUnbrokenChunksByItsBest(t *testing.T) {
	v := &steps{probs: []float32{0.1, 0.7, 0.2, 0.3, 0.4}}
	s := newTurnScorer(v, false, 0)
	var sent []byte
	for i, want := range []float32{0.7, 0.4} {
		sent = append(sent, toneFrame(i)...)
		if p, err := s.score(toneFrame(i)); err != nil || p != want {
			t.Errorf("frame %d: %v %v, want its best chunk %v", i, p, err, want)
		}
	}
	var heard []float32
	for _, c := range v.got {
		if len(c) != 512 {
			t.Fatalf("chunk of %d", len(c))
		}
		heard = append(heard, c...)
	}
	want := monoFloat(sent)
	if len(heard) != len(want) {
		t.Fatalf("%d samples scored of %d", len(heard), len(want))
	}
	for i := range want {
		if heard[i] != want[i] {
			t.Fatalf("sample %d differs", i)
		}
	}
}

func TestATurnOverPlaybackIsScoredByItsMean(t *testing.T) {
	v := &steps{probs: []float32{0.2, 0.6}}
	s := newTurnScorer(v, true, 0.001)
	p, err := s.score(toneFrame(0))
	if err != nil || math.Abs(float64(p)-0.4) > 1e-6 {
		t.Errorf("%v %v, want 0.4", p, err)
	}
	if len(v.got) != 2 || len(v.got[0]) != 640 || s.gain != 1 {
		t.Errorf("%d chunks, gain %v", len(v.got), s.gain)
	}
}

func TestTheGainFollowsTheRoom(t *testing.T) {
	db := func(floor float64) float64 { return 20 * math.Log10(float64(turnScoreGain(true, floor))) }
	at := func(dbfs float64) float64 { return math.Pow(10, dbfs/20) }
	for _, c := range []struct{ floor, want float64 }{
		{at(-54), 6}, {at(-48), 3}, {at(-45), 0}, {at(-39), 0}, {0, 0}} {
		if got := db(c.floor); math.Abs(got-c.want) > 0.01 {
			t.Errorf("floor %.4f: %.2f dB, want %.0f", c.floor, got, c.want)
		}
	}
	if turnScoreGain(false, at(-54)) != 1 {
		t.Error("gain on a turn over playback")
	}
}

func TestTheScoreByteKeepsTheBar(t *testing.T) {
	for _, p := range []float32{0, 0.3, 0.498, 0.499, 0.5, 0.501, 0.9, 1} {
		if back := float32(scoreByte(p)) / 255; (back >= 0.5) != (p >= 0.5) {
			t.Errorf("%v reads back as %v", p, back)
		}
	}
}

func TestTheScoreIsInTheFrameAndMadePerTurn(t *testing.T) {
	made := 0
	enc := &turnEncoder{newScorer: func() *turnScorer {
		made++
		return newTurnScorer(&steps{probs: []float32{0.8, 0.8}}, true, 0)
	}}
	defer enc.close()
	for i := 0; i < 2; i++ {
		f := enc.frame(true, 4, uint16(i), toneFrame(i))
		if want := []byte{204, 0}[i]; f[7] != want {
			t.Errorf("frame %d carries %d, want %d", i, f[7], want)
		}
	}
	enc.frame(true, 5, 0, toneFrame(0))
	if made != 2 {
		t.Errorf("%d scorers for two turns", made)
	}
}

func TestATurnThatCannotBeScoredGoesUpRaw(t *testing.T) {
	missing := true
	enc := &turnEncoder{newScorer: func() *turnScorer {
		if missing {
			return nil
		}
		return silent()
	}}
	defer enc.close()
	if enc.frame(true, 1, 0, toneFrame(0)) != nil {
		t.Fatal("Opus with no score")
	}
	missing = false // the model arrives mid-turn: this turn stays raw
	if enc.frame(true, 1, 1, toneFrame(1)) != nil {
		t.Error("changed over in the middle of a turn")
	}
	if enc.frame(true, 2, 0, toneFrame(0)) == nil {
		t.Error("the next turn should be Opus")
	}

	bad := &turnEncoder{newScorer: func() *turnScorer {
		return newTurnScorer(&steps{err: errors.New("no")}, true, 0)
	}}
	defer bad.close()
	if bad.frame(true, 1, 0, toneFrame(0)) != nil || bad.frame(true, 1, 1, toneFrame(1)) != nil {
		t.Error("a failed score went up as Opus")
	}
}

func threadCPU() time.Duration {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 3, uintptr(unsafe.Pointer(&ts)), 0) // CLOCK_THREAD_CPUTIME_ID
	return time.Duration(ts.Nano())
}

// The real model and encoder on an Echo, over recorded turns, paced as live:
// built with go test -c for the Echo and run beside its firmware.
//
//	EM_TURN_BENCH=<dir of NAME.raw, floors.txt "NAME rms"> ECHOMUSE... turn.test -test.run TurnBench -test.v
//
// Prints each turn's best score and frame, to compare with the controller's.
func TestTurnBench(t *testing.T) {
	dir := os.Getenv("EM_TURN_BENCH")
	if dir == "" {
		t.Skip("set EM_TURN_BENCH")
	}
	list, err := os.ReadFile(filepath.Join(dir, "floors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := openSilero()
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	for _, mode := range []string{"quiet", "playback"} {
		var score, encode, wall []float64
		rest := string(list)
		for rest != "" {
			var name string
			var floor float64
			if _, err := fmt.Sscan(rest, &name, &floor); err != nil {
				break
			}
			for len(rest) > 0 && rest[0] != '\n' {
				rest = rest[1:]
			}
			if rest != "" {
				rest = rest[1:]
			}
			pcm, err := os.ReadFile(filepath.Join(dir, name+".raw"))
			if err != nil {
				t.Fatal(err)
			}
			s := newTurnScorer(v.Stream(), mode == "playback", floor)
			enc, err := opus.NewEncoder(turnOpusBitrate, turnOpusComplexity)
			if err != nil {
				t.Fatal(err)
			}
			best, at := float32(0), -1
			for i := 0; (i+1)*vadOwwChunkBytes <= len(pcm); i++ {
				f := pcm[i*vadOwwChunkBytes : (i+1)*vadOwwChunkBytes]
				began, a := time.Now(), threadCPU()
				p, err := s.score(f)
				if err != nil {
					t.Fatal(err)
				}
				b := threadCPU()
				if _, err := enc.Encode(f); err != nil {
					t.Fatal(err)
				}
				c := threadCPU()
				took := time.Since(began)
				score = append(score, float64((b-a).Microseconds())/1000)
				encode = append(encode, float64((c-b).Microseconds())/1000)
				wall = append(wall, float64(took.Microseconds())/1000)
				if at < 0 && p >= speechProb {
					at = i
				}
				best = max(best, p)
				time.Sleep(80*time.Millisecond - took)
			}
			enc.Close()
			fmt.Printf("TURN %s %s %.4f %d\n", mode, name, best, at)
		}
		for _, m := range []struct {
			name string
			v    []float64
		}{{"score", score}, {"encode", encode}, {"wall", wall}} {
			sum := 0.0
			for _, x := range m.v {
				sum += x
			}
			sort.Float64s(m.v)
			n := len(m.v)
			fmt.Printf("COST %s %s mean %.2f p50 %.2f p99 %.2f max %.2f ms = %.1f%% of a core, %d frames\n",
				mode, m.name, sum/float64(n), m.v[n/2], m.v[n*99/100], m.v[n-1], sum/float64(n)/0.8, n)
		}
	}
}
