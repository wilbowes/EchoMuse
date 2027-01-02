package server

import (
	"math"
	"testing"

	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/led"
)

// The three LEDs read off the clock face on C95 (2026-12-24).
func TestTheDot2RingIsWhereItWasRead(t *testing.T) {
	led0 := ringOf(t, "biscuit")
	for angle, want := range map[float64]int{75: 7, 165: 10, 285: 2} {
		if got := ringLEDFor(angle, led0); got != want {
			t.Errorf("%v degrees: LED %d, read as %d", angle, got, want)
		}
	}
}

func ringOf(t *testing.T, id string) float64 {
	t.Helper()
	for _, b := range board.Known {
		if b.ID == id {
			return b.Hardware.RingLED0
		}
	}
	t.Fatalf("no board %q", id)
	return 0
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
	for _, led0 := range []float64{225, 195} {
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

// On both Dots an LED sits either side of every hour, so of every button and
// every edge microphone: a voice there lights those two alike.
func TestAVoiceOnTheHourLightsBothSides(t *testing.T) {
	for _, id := range []string{"biscuit", "donut"} {
		led0 := ringOf(t, id)
		for hour := 0.0; hour < 360; hour += 30 {
			var at []float64
			for i, l := range directionLift(hour, led0) {
				if l > 0 {
					at = append(at, math.Remainder(led0+30*float64(i)-hour, 360))
					if l != 150 {
						t.Errorf("%s, %v degrees: LED %d lifted %d", id, hour, i, l)
					}
				}
			}
			if len(at) != 2 || at[0] != -at[1] || math.Abs(at[0]) != 15 {
				t.Errorf("%s, %v degrees: lit %v degrees either side", id, hour, at)
			}
		}
	}
}

func TestDirectionColorPreservesGeometryAndLegacy(t *testing.T) {
	var base [12]led.Led
	for i := range base {
		base[i] = led.Led{ID: i, R: 20, G: 50, B: 200}
	}
	lift := directionLift(0, 0)
	color := [3]uint8{255, 150, 0}
	frame := directionFrame(base, lift, &color)
	if frame[0].R != 255 || frame[0].G != 150 || frame[0].B != 0 {
		t.Fatalf("center = %+v", frame[0])
	}
	if frame[1].R != 114 || frame[1].G != 90 || frame[1].B != 120 || frame[11] != (led.Led{ID: 11, R: 114, G: 90, B: 120}) {
		t.Fatalf("neighbor blend = %+v %+v", frame[1], frame[11])
	}
	if frame[3] != base[3] {
		t.Fatalf("off-marker LED changed: %+v", frame[3])
	}
	legacy := directionFrame(base, lift, nil)
	if legacy[0] != (led.Led{ID: 0, R: 170, G: 200, B: 255}) {
		t.Fatalf("legacy center = %+v", legacy[0])
	}
}

 
func TestDirectionColorFollowsListeningAnimation(t *testing.T) {
	ring := &recordingRing{}
	s := testServer(ring)
	color := [3]uint8{255, 150, 0}
	colors := make([][3]uint8, 12)
	for i := range colors {
		colors[i] = [3]uint8{20, 50, 200}
	}
	s.StartProvisional(AnimSpec{Pattern: "solid", Colors: colors, Listening: true, DirectionColor: &color})
	s.baseLEDsMu.Lock()
	got := s.directionColor
	s.baseLEDsMu.Unlock()
	if got == nil || *got != color {
		t.Fatal("provisional listening lost its direction colour")
	}
	s.StartAnim(AnimSpec{Pattern: "solid", Colors: colors, Listening: true})
	s.baseLEDsMu.Lock()
	got = s.directionColor
	s.baseLEDsMu.Unlock()
	if got != nil {
		t.Fatal("legacy listening inherited a previous custom direction colour")
	}
	s.StartAnim(AnimSpec{Pattern: "solid", Colors: colors, Listening: false, DirectionColor: &color})
	s.baseLEDsMu.Lock()
	got = s.directionColor
	s.baseLEDsMu.Unlock()
	if got != nil {
		t.Fatal("non-listening animation retained a direction colour")
	}
}
