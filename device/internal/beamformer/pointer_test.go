package beamformer

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/pkg/board"
)

// planeWave is raw frames of a noise source at deg over room noise, as the
// array hears it: each microphone the same signal at its own arrival time.
// playback fills ch8.
func planeWave(deg, voice, room float64, periods int, playback bool) []byte {
	return waveOf(40, deg, voice, room, periods, playback)
}

// waveOf is planeWave with the source made of that many tones: more of them
// cover more of the band.
func waveOf(tones int, deg, voice, room float64, periods int, playback bool) []byte {
	arr := board.BiscuitMics()
	rng := rand.New(rand.NewSource(int64(deg) + 1))
	fq, ph := make([]float64, tones), make([]float64, tones)
	for i := range fq {
		fq[i], ph[i] = 300+rng.Float64()*4500, rng.Float64()*2*math.Pi
	}
	n := periods * periodFrames
	raw := make([]byte, n*arr.Channels*3)
	put := func(i, ch int, v float64) {
		s := int32(v * 8388607)
		o := (i*arr.Channels + ch) * 3
		raw[o], raw[o+1], raw[o+2] = byte(s), byte(s>>8), byte(s>>16)
	}
	for _, m := range arr.Perimeter {
		lead := arr.RadiusMm / 1000 * math.Cos((m.Angle-deg)*math.Pi/180) / soundMps
		for i := 0; i < n; i++ {
			v := room * rng.NormFloat64()
			if voice > 0 && i > n*3/5 {
				t := float64(i)/sampleRate + lead
				for k := range fq {
					v += voice * math.Sin(2*math.Pi*fq[k]*t+ph[k]) / math.Sqrt(float64(tones))
				}
			}
			put(i, m.Ch, v)
		}
	}
	if playback {
		for i := n - periodFrames; i < n; i++ {
			put(i, arr.EchoRef, 0.01)
		}
	}
	return raw
}

// pointed locks after raw and returns the angle Process then reports.
func pointed(t *testing.T, b *Beamformer, raw []byte, steer float64) float64 {
	t.Helper()
	period := periodFrames * board.BiscuitMics().Channels * 3
	b.Process(raw, steer, 1)
	b.Lock(true)
	quiet := make([]byte, period)
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, a := b.Process(quiet, steer, 1); a >= 0 {
			return a
		}
	}
	return -1
}

func TestTheRingPointsAtTheVoice(t *testing.T) {
	for deg := 0.0; deg < 360; deg += 40 {
		got := pointed(t, New(board.BiscuitMics()), planeWave(deg, 0.01, 0.003, 112, false), -1)
		if got < 0 || math.Abs(angleDiff(got, deg)) > 10 {
			t.Errorf("voice at %.0f°: pointed at %.0f°", deg, got)
		}
	}
}

func TestNoPointerWithoutAClearDirection(t *testing.T) {
	if got := pointed(t, New(board.BiscuitMics()), planeWave(0, 0, 0.003, 112, false), -1); got >= 0 {
		t.Errorf("room noise alone: pointed at %.0f°", got)
	}
}

// One period of playback in the window is enough: over music the arrival
// times are the Echo's own speaker's.
func TestNoPointerWhenTheEchoWasPlaying(t *testing.T) {
	if got := pointed(t, New(board.BiscuitMics()), planeWave(90, 0.01, 0.003, 112, true), -1); got >= 0 {
		t.Errorf("playing: pointed at %.0f°", got)
	}
}

func TestAnUnlockDropsThePointer(t *testing.T) {
	b := New(board.BiscuitMics())
	if got := pointed(t, b, planeWave(90, 0.01, 0.003, 112, false), -1); got < 0 {
		t.Fatal("no direction to drop")
	}
	b.Unlock()
	if got := b.point.current(); got >= 0 {
		t.Errorf("after the turn: still %.0f°", got)
	}
}

// A button turn drops the direction while the estimate is still running.
func TestADroppedDirectionDoesNotComeBack(t *testing.T) {
	b := New(board.BiscuitMics())
	b.Process(planeWave(90, 0.01, 0.003, 112, false), -1, 1)
	b.Lock(true)
	b.DropDirection()
	time.Sleep(500 * time.Millisecond)
	if got := b.point.current(); got >= 0 {
		t.Errorf("dropped, then pointed at %.0f°", got)
	}
}

// A fixed beam shows the microphone it listens through, and so does a board
// whose array has not been measured.
func TestAFixedBeamAndAnUnmeasuredBoardShowTheMicrophone(t *testing.T) {
	raw := planeWave(235, 0.01, 0.003, 112, false)
	if got := pointed(t, New(board.BiscuitMics()), raw, 150); got != 150 {
		t.Errorf("fixed at 150°: pointed at %.0f°", got)
	}
	arr := board.BiscuitMics()
	arr.RadiusMm = 0
	b := New(arr)
	got := pointed(t, b, raw, -1)
	if want := b.candidateAngles[b.lastLockedDir]; got != want {
		t.Errorf("unmeasured board: pointed at %.0f°, locked microphone at %.0f°", got, want)
	}
}

func BenchmarkDirection(bm *testing.B) {
	b := New(board.BiscuitMics())
	b.Process(planeWave(90, 0.01, 0.003, 112, false), -1, 1)
	win := make([][]float32, len(b.point.x))
	for m := range win {
		for _, p := range b.point.ring {
			win[m] = append(win[m], p[m]...)
		}
	}
	for i := 0; i < bm.N; i++ {
		direction(win, noisePeriods*periodFrames, b.point.x, b.point.y)
	}
}

// A steady noise across the band, twice the voice, must not win: without
// taking the room off first the pointer goes to it.
func TestASteadyNoiseDoesNotTakeThePointer(t *testing.T) {
	raw, hum := planeWave(230, 0.01, 0.002, 112, false), waveOf(250, 80, 0.02, 0, 112*3, false)
	hum = hum[len(hum)-len(raw):] // the part where it is on throughout
	for i := 0; i+2 < len(raw); i += 3 {
		v := decodeS24Sample(raw[i], raw[i+1], raw[i+2]) + decodeS24Sample(hum[i], hum[i+1], hum[i+2])
		s := int32(v * 8388607)
		raw[i], raw[i+1], raw[i+2] = byte(s), byte(s>>8), byte(s>>16)
	}
	if got := pointed(t, New(board.BiscuitMics()), raw, -1); got < 0 || math.Abs(angleDiff(got, 230)) > 15 {
		t.Errorf("voice at 230°, noise at 80°: pointed at %.0f°", got)
	}
}
