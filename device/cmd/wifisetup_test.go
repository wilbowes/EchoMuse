package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/wifisetup"
)

// The lit LEDs have to be the ones by the button, whichever way round a
// board's ring is numbered.
func TestThePressRingPointsAtTheActionButton(t *testing.T) {
	for led0, want := range map[float64][]int{
		225: {7, 8},    // Dot 2 and radar: 75 and 105 degrees
		195: {8, 9},    // Dot 3
		210: {7, 8, 9}, // a ring with an LED on the hour: 60, 90 and 120
	} {
		var lit []int
		for i, l := range setupRing(wifisetup.RingPress, time.Now(), led0) {
			if l.ID != i {
				t.Fatalf("LED %d is numbered %d", i, l.ID)
			}
			if l.B > 8 {
				lit = append(lit, i)
			}
		}
		if !reflect.DeepEqual(lit, want) {
			t.Errorf("LED 0 at %v: lit %v, want %v", led0, lit, want)
		}
	}
}
