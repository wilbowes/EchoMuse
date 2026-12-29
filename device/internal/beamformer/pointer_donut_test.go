package beamformer

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/wilbowes/EchoMuse/pkg/board"
)

// donutArray is the Dot 3's array, off the board table.
func donutArray(t *testing.T) board.MicArray {
	t.Helper()
	for _, b := range board.Known {
		if b.ID == "donut" {
			return b.Hardware.Mics
		}
	}
	t.Fatal("no donut in the board table")
	return board.MicArray{}
}

// donutWave is waveOf's voice on the Dot 3's four edge microphones.
func donutWave(arr board.MicArray, deg float64, periods int) []byte {
	n := periods * periodFrames
	raw := make([]byte, n*arr.Channels*4)
	for _, m := range arr.Perimeter {
		lead := arr.RadiusMm / 1000 * math.Cos((m.Angle-deg)*math.Pi/180) / soundMps
		for i := 0; i < n; i++ {
			// Room: different on every microphone.
			v := 0.002 * math.Sin(float64(i*i%7919)*float64(m.Ch+3))
			if i > n*3/5 {
				at := float64(i)/sampleRate + lead
				for k := 0; k < 40; k++ {
					v += 0.0016 * math.Sin(2*math.Pi*(330+109.7*float64(k))*at+float64(k*k))
				}
			}
			binary.LittleEndian.PutUint32(raw[(i*arr.Channels+m.Ch)*4:], uint32(int32(v*math.MaxInt32)))
		}
	}
	return raw
}

func donutPointed(b *Beamformer, raw []byte) float64 {
	b.Process(raw, -1, 1)
	b.Lock(true)
	b.point.running.Wait()
	_, angle := b.Process(make([]byte, periodFrames*b.frameSize), -1, 1)
	return angle
}

func TestTheDot3RingPointsAtTheVoice(t *testing.T) {
	arr := donutArray(t)
	for deg := 0.0; deg < 360; deg += 30 {
		got := donutPointed(New(arr), donutWave(arr, deg, 112))
		if got < 0 || math.Abs(angleDiff(got, deg)) > 10 {
			t.Errorf("voice at %.0f°: pointed at %.0f°", deg, got)
		}
	}
}

// The Dot 3's loopback is not in the frame, so only NotePlaying can say the
// Echo was playing, at any point in the 3.5s kept.
func TestTheDot3RingDoesNotPointOverPlayback(t *testing.T) {
	arr := donutArray(t)
	b := New(arr)
	raw := donutWave(arr, 180, 112)
	half := len(raw) / 2
	b.NotePlaying(true)
	b.Process(raw[:half], -1, 1)
	b.NotePlaying(false)
	if got := donutPointed(b, raw[half:]); got >= 0 {
		t.Errorf("playing until halfway through: pointed at %.0f°", got)
	}
}
