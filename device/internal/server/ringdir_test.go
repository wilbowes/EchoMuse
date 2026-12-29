package server

import (
	"math"
	"testing"
)

// The old mapping, kept here to hold biscuit to it: round to the nearest 30
// degrees, then count from LED 0 at 240.
func oldBiscuitLED(angleDeg float64) int {
	norm := int(math.Round(angleDeg/30)) * 30
	return ((norm - 240 + 360) % 360) / 30 % 12
}

func TestRingLEDForKeepsBiscuitsMapping(t *testing.T) {
	for a := 0.0; a < 360; a += 1 {
		if got, want := ringLEDFor(a, 240), oldBiscuitLED(a); got != want {
			t.Errorf("%v degrees: LED %d, was %d", a, got, want)
		}
	}
}

// The Dot 3's microphones are on the hours and its LEDs straddle them, LED 0
// just clockwise of 6 o'clock (41C8, 2026-10-25).
func TestRingLEDForTheDot3(t *testing.T) {
	for _, c := range []struct {
		angle float64
		want  int
	}{{180, 0}, {270, 3}, {0, 6}, {90, 9}, {195, 0}, {165, 11}, {359, 5}} {
		if got := ringLEDFor(c.angle, 195); got != c.want {
			t.Errorf("%v degrees: LED %d, want %d", c.angle, got, c.want)
		}
	}
}

// Where the light's middle is, whatever shape it takes, is within a quarter
// of a gap of the voice.
func TestTheLightIsCentredOnTheVoice(t *testing.T) {
	for _, led0 := range []float64{240, 195} {
		for a := 0.0; a < 360; a += 5 {
			var x, y float64
			for i, l := range directionLift(a, led0) {
				s, c := math.Sincos((led0 + 30*float64(i)) * math.Pi / 180)
				x, y = x+float64(l)*s, y+float64(l)*c
			}
			mid := math.Atan2(x, y) * 180 / math.Pi
			if off := math.Abs(math.Remainder(mid-a, 360)); off > 7.51 {
				t.Errorf("LED 0 at %v, voice at %v: light centred on %.0f", led0, a, mid)
			}
		}
	}
}

// Beside each Dot 3 button two LEDs light alike, one each side.
func TestTheDot3LightsBothSidesOfAButton(t *testing.T) {
	for angle, want := range map[float64][2]int{180: {11, 0}, 270: {2, 3}, 0: {5, 6}, 90: {8, 9}} {
		var lit []int
		for i, l := range directionLift(angle, 195) {
			if l > 0 {
				lit = append(lit, i)
				if l != 150 {
					t.Errorf("%v degrees: LED %d lifted %d", angle, i, l)
				}
			}
		}
		if len(lit) != 2 || !(lit[0] == want[0] && lit[1] == want[1] || lit[0] == want[1] && lit[1] == want[0]) {
			t.Errorf("%v degrees: lit %v, want %v", angle, lit, want)
		}
	}
}
