package outchain

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// bruteMin is what holdMin stands for: the least of the last n values
// pushed, and never above 0 (em_mbc's minimum_filter1d over a zero tail).
func bruteMin(vals []float64, n int) float64 {
	m := 0.0
	for _, v := range vals[max(0, len(vals)-n):] {
		m = min(m, v)
	}
	return m
}

// Every shape that moves the deque differently, at the smallest rings and at
// both holds the boards use (960 and 1440 samples), with lengths either side
// of a full window. "rising" is the one that fills the ring: no value is
// ever popped, so the window holds n entries when the next arrives.
func TestHoldMinIsTheMinimumOfTheWindow(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	shapes := map[string]func(i int) float64{
		"random":     func(int) float64 { return -40 * rng.Float64() },
		"silent":     func(int) float64 { return 0 },
		"full scale": func(int) float64 { return -35 },
		"rising":     func(i int) float64 { return -40 + float64(i)*1e-3 },
		"falling":    func(i int) float64 { return -float64(i) * 1e-3 },
		"steps":      func(i int) float64 { return -float64((i / 7) % 5) },
		"sawtooth":   func(i int) float64 { return -40 + float64(i%2000)*0.02 },
	}
	for _, n := range []int{1, 2, 3, 7, 960, 1440} {
		for name, f := range shapes {
			h := &holdMin{n: n, idx: make([]int, n), val: make([]float64, n)}
			var seen []float64
			for i := 0; i < 3*n+5; i++ {
				v := f(i)
				seen = append(seen, v)
				if got, want := h.push(v), bruteMin(seen, n); got != want {
					t.Errorf("n=%d %s: push %d gave %v, want %v", n, name, i, got, want)
					break
				}
			}
		}
	}
}

// The sample counter is an int, 32 bits on an Echo: at 48kHz it wraps after
// 12.4 hours of audio with no silent period to reset it. The window must
// hold across that, and push must return at all.
func TestHoldMinSurvivesTheCounterWrapping(t *testing.T) {
	for _, silent := range []bool{true, false} {
		done := make(chan string, 1)
		go func() {
			const n = 960
			h := &holdMin{n: n, idx: make([]int, n), val: make([]float64, n), t: math.MaxInt - 2*n}
			rng := rand.New(rand.NewSource(2))
			var seen []float64
			for i := 0; i < 5*n; i++ {
				v := 0.0
				if !silent {
					v = -40 * rng.Float64()
				}
				seen = append(seen, v)
				if h.push(v) != bruteMin(seen, n) {
					done <- "wrong minimum"
					return
				}
			}
			done <- ""
		}()
		select {
		case msg := <-done:
			if msg != "" {
				t.Errorf("silent=%v: %s", silent, msg)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("silent=%v: push never returned", silent)
		}
	}
}
