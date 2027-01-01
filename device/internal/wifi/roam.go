package wifi

import (
	"log"
	"strings"
	"time"
)

// Looking for a better access point while still connected to a poor one
// (#1485).
//
// wpa_supplicant moves between access points of one network by itself, but
// only after scan results show it a better one, and on emOS nothing scans
// while the link is up: neither our supplicant nor Amazon's FireOS 5 one is
// built with a bgscan module, and init reassociates only once the carrier is
// gone. A donut stayed ten days on an access point 18 dB weaker than the one
// next to it; a single SCAN moved it in 5 s (2027-01-01).
//
// So ask for one scan when the signal has stayed weak and nothing is using
// the link. The choice of access point, and the margin it needs, stay the
// supplicant's. FireOS runs its own scans through the Android framework.
const (
	// weakSignal is what the Echo hears. An access point hears the Echo
	// worse: that donut read -66 dBm while UniFi had it at -81, and #1485
	// measured stalls of 9.5 s at -61 to -64. A scan too many costs little,
	// since the supplicant still decides; the house's good links read -36 to
	// -48.
	weakSignal = -60
	// signalShare is how much of each new reading the smoothed level takes.
	// One reading wobbles by 4 dB at rest, and at a threshold of -65 on raw
	// readings that donut, back on its old access point, never had three weak
	// ones in a row (bench, 2027-01-02).
	signalShare = 0.25
	// weakTicks and goodTicks are stats ticks, 30 s each.
	weakTicks = 3
	goodTicks = 10
	// An Echo with nothing better in range stays weak for good, so each scan
	// doubles the wait for the next.
	roamWaitMin = 5 * time.Minute
	roamWaitMax = 30 * time.Minute
)

// Roamer decides when to scan. It belongs to one goroutine, the stats loop.
type Roamer struct {
	level      float64 // smoothed signal, 0 before the first reading
	weak, good int
	wait       time.Duration
	next       time.Time
}

// Tick takes one signal reading and scans if it is time to. idle is asked only
// when a scan is otherwise due.
func (r *Roamer) Tick(now time.Time, rssi *int, idle func() bool) {
	if !onEmOS() || !r.due(now, rssi) || !idle() || changing() || !associated() {
		return
	}
	// Direct only, never through wpa_cli: Android's writes a file per call.
	// A refusal (FAIL-BUSY: a scan is already running) is tried again on the
	// next tick.
	out, err := ctrlRequest(sockDir(), "SCAN")
	if err != nil || strings.TrimSpace(out) != "OK" {
		return
	}
	r.scanned(now)
	log.Printf("[wifi] signal %d dBm: scanning for a better access point (next in %s at the earliest)", *rssi, r.wait)
}

// due counts the reading and reports whether a scan is owed.
func (r *Roamer) due(now time.Time, rssi *int) bool {
	// No reading, or 0: not associated, which the supplicant is already
	// scanning for.
	if rssi == nil || *rssi >= 0 {
		r.level, r.weak, r.good = 0, 0, 0
		return false
	}
	if r.level == 0 {
		r.level = float64(*rssi)
	}
	r.level += signalShare * (float64(*rssi) - r.level)
	if r.level > weakSignal {
		r.weak = 0
		// Only a lasting good signal clears the wait: one that hovers at the
		// threshold, or two access points trading places, must not.
		if r.good++; r.good >= goodTicks {
			r.wait, r.next = 0, time.Time{}
		}
		return false
	}
	r.good = 0
	r.weak++
	return r.weak >= weakTicks && !now.Before(r.next)
}

// scanned starts the wait for the next scan.
func (r *Roamer) scanned(now time.Time) {
	r.wait = min(max(r.wait*2, roamWaitMin), roamWaitMax)
	r.next = now.Add(r.wait)
	r.weak = 0
}

// changing reports whether a network change is running.
func changing() bool {
	mu.Lock()
	defer mu.Unlock()
	return inFlight
}
