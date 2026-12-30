package server

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/pkg/led"
)

func TestSpinFrame(t *testing.T) {
	spec := AnimSpec{
		Pattern: "spin",
		Colors:  [][3]uint8{{0, 200, 0}, {0, 60, 0}},
	}
	frame := animFrame(spec, 3)
	if frame[3].G != 200 {
		t.Fatalf("head not at pos 3: %+v", frame[3])
	}
	if frame[2].G != 60 {
		t.Fatalf("trail not at pos 2: %+v", frame[2])
	}
	for i, l := range frame {
		if i == 3 || i == 2 {
			continue
		}
		if l.R != 0 || l.G != 0 || l.B != 0 {
			t.Fatalf("LED %d not dark: %+v", i, l)
		}
		if l.ID != i {
			t.Fatalf("LED %d has wrong ID %d", i, l.ID)
		}
	}
	// Wraparound: head at 0 puts trail at 11.
	frame = animFrame(spec, 0)
	if frame[0].G != 200 || frame[11].G != 60 {
		t.Fatalf("wraparound wrong: head=%+v trail=%+v", frame[0], frame[11])
	}
}

func TestRotateFrame(t *testing.T) {
	palette := make([][3]uint8, 12)
	for i := range palette {
		palette[i] = [3]uint8{uint8(i), 0, 0}
	}
	spec := AnimSpec{Pattern: "rotate", Colors: palette}
	// pos=0 is the palette 1:1; pos=1 shifts every colour one LED clockwise.
	frame := animFrame(spec, 0)
	for i := range frame {
		if frame[i].R != uint8(i) {
			t.Fatalf("pos 0: LED %d = %d, want %d", i, frame[i].R, i)
		}
	}
	frame = animFrame(spec, 1)
	if frame[1].R != 0 || frame[0].R != 11 {
		t.Fatalf("pos 1 rotation wrong: led0=%d led1=%d", frame[0].R, frame[1].R)
	}
}

func TestRotateFrameEmptyPalette(t *testing.T) {
	frame := animFrame(AnimSpec{Pattern: "rotate"}, 5)
	for i, l := range frame {
		if l.R != 0 || l.G != 0 || l.B != 0 {
			t.Fatalf("LED %d not dark on empty palette: %+v", i, l)
		}
	}
}

func TestPaletteFrame(t *testing.T) {
	// Single colour fills the ring.
	frame := paletteFrame([][3]uint8{{10, 20, 30}})
	for i, l := range frame {
		if l.R != 10 || l.G != 20 || l.B != 30 {
			t.Fatalf("LED %d wrong: %+v", i, l)
		}
	}
	// Short multi-colour list leaves the rest dark.
	frame = paletteFrame([][3]uint8{{1, 0, 0}, {2, 0, 0}})
	if frame[0].R != 1 || frame[1].R != 2 || frame[2].R != 0 {
		t.Fatalf("partial palette wrong: %+v", frame[:3])
	}
}

func TestResolveMeterDefaultsAndClamps(t *testing.T) {
	// Absent fields fall back to the shipped curve.
	a, d, f, g, r, c := resolveMeter(AnimSpec{Pattern: "meter"})
	if a != meterDefaults.attack || d != meterDefaults.decay ||
		f != meterDefaults.floor || g != meterDefaults.gamma ||
		r != meterDefaults.ref || c != meterDefaults.curve {
		t.Fatalf("defaults not applied: %v %v %v %v %v %v", a, d, f, g, r, c)
	}

	// floor=0 must survive: it is a legitimate value (fully dark at
	// silence), which is the whole reason these fields are pointers.
	zero := 0.0
	_, _, f0, _, _, _ := resolveMeter(AnimSpec{Floor: &zero})
	if f0 != 0.0 {
		t.Fatalf("floor 0 not honoured, got %v", f0)
	}

	// Out-of-range values clamp rather than producing a dead ring: a
	// config push must not be able to break the display.
	huge, neg := 99.0, -5.0
	at, dc, fl, gm, rf, cv := resolveMeter(AnimSpec{
		Attack: &huge, Decay: &neg, Floor: &huge,
		Gamma: &neg, Ref: &neg, Curve: &huge,
	})
	if at != 1.0 || dc != 0.02 || fl != 0.6 || gm != 1.0 || rf != 0.02 || cv != 2.0 {
		t.Fatalf("clamping wrong: %v %v %v %v %v %v", at, dc, fl, gm, rf, cv)
	}
}

// TestMeterCurveIsVisiblyVaried is the regression guard for the reported
// "too subtle to distinguish from a solid ring" bug. It asserts the shipped
// curve produces a wide PERCEPTUAL swing across ordinary speech levels —
// the old curve (sqrt(rms/0.35), floor .15, no gamma) managed only ~23%.
func TestMeterCurveIsVisiblyVaried(t *testing.T) {
	_, _, floor, gamma, ref, curve := resolveMeter(AnimSpec{Pattern: "meter"})
	span := 1.0 - floor

	// Perceived lightness of a painted duty cycle b is ~b^(1/gamma), so
	// with the gamma encoding the perceptual value is just floor+span*env.
	perceived := func(rms float64) float64 {
		env := math.Pow(math.Min(1, rms/ref), curve)
		b := math.Pow(floor+span*env, gamma)
		return math.Pow(b, 1.0/gamma)
	}

	quiet, loud := perceived(0.02), perceived(0.20)
	if got := loud - quiet; got < 0.55 {
		t.Fatalf("perceptual swing across speech only %.2f, want >=0.55 "+
			"(quiet=%.2f loud=%.2f) — meter will read as a solid ring", got, quiet, loud)
	}
	// Silence must still be visibly lit: the ring belongs to the turn.
	if s := perceived(0.0); s < 0.03 {
		t.Fatalf("silence too dark (%.3f) — ring reads as off mid-response", s)
	}
	// And full scale must not clip below full brightness.
	if p := perceived(1.0); p < 0.99 {
		t.Fatalf("peak not full brightness: %.3f", p)
	}
}

// A session the Echo ends itself (no answer, link lost) must not leave its
// listening ring lit: the microphone is closed.
func TestClearProvisionalPutsOutTheWakesOwnRing(t *testing.T) {
	green := AnimSpec{Pattern: "spin", Colors: [][3]uint8{{0, 180, 0}, {0, 180, 0}}, PeriodMs: 10, TTLSec: 30}
	ring := &recordingRing{}
	s := testServer(ring)
	s.StartProvisional(green)
	time.Sleep(30 * time.Millisecond)
	s.ClearProvisional()
	time.Sleep(30 * time.Millisecond)
	ring.mu.Lock()
	lit := false
	for _, l := range ring.frames[len(ring.frames)-1] {
		lit = lit || l.G != 0
	}
	ring.mu.Unlock()
	if lit {
		t.Fatal("the listening ring stayed lit after the session ended")
	}
}

// Once the controller has painted, the ring is its own.
func TestClearProvisionalLeavesALaterRingAlone(t *testing.T) {
	solid := func(g uint8) AnimSpec {
		c := make([][3]uint8, 12)
		for i := range c {
			c[i] = [3]uint8{0, g, 0}
		}
		return AnimSpec{Pattern: "solid", Colors: c}
	}
	ring := &recordingRing{}
	s := testServer(ring)
	s.ClearProvisional() // nothing painted yet
	s.StartProvisional(solid(180))
	s.StartAnim(solid(90))
	s.ClearProvisional()
	if got := ring.last(); got.G != 90 {
		t.Fatalf("cleared a ring the controller owns: %+v", got)
	}
}

// A frame already on its way to the ring when its animation ends must not land
// after the clear: the goroutine that painted it is gone, so it stayed lit for
// good. Clearing waits for it, whether the Echo clears the ring itself or the
// controller's frame replaces the animation.
func TestAFrameInFlightNeverOutlivesItsAnimation(t *testing.T) {
	green := AnimSpec{Pattern: "spin", Colors: [][3]uint8{{0, 180, 0}, {0, 180, 0}}, PeriodMs: 10, TTLSec: 30}
	for name, clear := range map[string]func(*Server){
		"the Echo ends the session": func(s *Server) { s.ClearProvisional() },
		"the controller paints":     func(s *Server) { s.StopAnim(); s.SetLEDs(blackFrame(), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			painting := make(chan struct{})
			var once sync.Once
			ring := &recordingRing{before: func(l led.Led) {
				if l.G != 0 {
					once.Do(func() { close(painting) })
					time.Sleep(20 * time.Millisecond)
				}
			}}
			s := testServer(ring)
			s.StartProvisional(green)
			<-painting
			clear(s)
			time.Sleep(60 * time.Millisecond)
			if got := ring.last(); got.G != 0 {
				t.Fatalf("the last frame is still lit: %+v", got)
			}
		})
	}
}
