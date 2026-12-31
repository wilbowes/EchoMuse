package server

import (
	"testing"
	"time"
)

// A ringing timer's light is sent again at every ring, 3.4 s apart, which is
// not a whole number of its 0.5 s throbs.
func TestTheSamePulseSentAgainCarriesOn(t *testing.T) {
	timer := func(ttl int) AnimSpec {
		return AnimSpec{Pattern: "pulse", Colors: [][3]uint8{{255, 170, 0}}, PeriodMs: 500, TTLSec: ttl}
	}
	t0 := time.Unix(1000, 0)
	later := t0.Add(3400 * time.Millisecond)

	var a animator
	if got := a.pulseFrom(1, timer(5), t0); !got.Equal(t0) {
		t.Fatalf("a new pulse began at %v, want now", got)
	}
	// Longer TTL: an announcement holding the next ring back.
	if got := a.pulseFrom(2, timer(32), later); !got.Equal(t0) {
		t.Fatalf("the same pulse started over at %v", got)
	}
	if got := a.pulseFrom(3, timer(5), later.Add(time.Second)); !got.Equal(t0) {
		t.Fatalf("the third pulse started over at %v", got)
	}

	other := timer(5)
	other.Colors = [][3]uint8{{0, 0, 255}}
	if got := a.pulseFrom(4, other, later); !got.Equal(later) {
		t.Fatal("a pulse of another colour kept the old one's throb")
	}
	slower := other
	slower.PeriodMs = 2000
	if got := a.pulseFrom(5, slower, t0); !got.Equal(t0) {
		t.Fatal("a pulse of another speed kept the old one's throb")
	}
	// Something else had the ring in between (gen 6).
	if got := a.pulseFrom(7, slower, later); !got.Equal(later) {
		t.Fatal("a pulse that had been replaced carried on")
	}
}
