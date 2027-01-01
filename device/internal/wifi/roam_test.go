package wifi

import (
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/platform"
)

const tick = 30 * time.Second

var t0 = time.Unix(1_800_000_000, 0)

func yes() bool { return true }

// scanRig is a supplicant that counts the scans it is asked for.
func scanRig(t *testing.T, state, reply string) *atomic.Int32 {
	t.Helper()
	dir := useDir(t)
	noTool(t)
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Net: "unixgram", Name: filepath.Join(dir, iface)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var scans atomic.Int32
	go func() {
		buf := make([]byte, 256)
		for {
			n, from, err := c.ReadFromUnix(buf)
			if err != nil {
				return
			}
			out := "wpa_state=" + state + "\nssid=Example\n"
			if string(buf[:n]) == "SCAN" {
				scans.Add(1)
				out = reply
			}
			c.WriteToUnix([]byte(out), from)
		}
	}()
	return &scans
}

// run feeds n ticks of one signal and returns the time after them.
func run(r *Roamer, now time.Time, n, rssi int, idle func() bool) time.Time {
	for range n {
		r.Tick(now, &rssi, idle)
		now = now.Add(tick)
	}
	return now
}

func TestAWeakSignalThatLastsAsksForOneScan(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	now := run(&r, t0, weakTicks-1, weakSignal, yes)
	if got := scans.Load(); got != 0 {
		t.Fatalf("%d scans before the signal had lasted", got)
	}
	run(&r, now, 5, weakSignal, yes)
	if got := scans.Load(); got != 1 {
		t.Fatalf("%d scans, want 1", got)
	}
}

// Readings that straddle the threshold: on raw ones, every strong one started
// the count again and the scan never came.
func TestASignalThatWobblesAcrossTheThresholdStillScans(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	now := t0
	for range 5 {
		for _, rssi := range []int{weakSignal - 4, weakSignal + 1} {
			now = run(&r, now, 1, rssi, yes)
		}
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("%d scans, want 1", got)
	}
}

// What 11C8 read on its old access point, 30 s apart.
func TestTheBenchReadingsScan(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	now := run(&r, t0, goodTicks, -48, yes)
	for _, rssi := range []int{-68, -64, -65, -65, -64, -64, -64} {
		now = run(&r, now, 1, rssi, yes)
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("%d scans, want 1", got)
	}
}

func TestAGoodSignalNeverScans(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	run(&Roamer{}, t0, 200, weakSignal+1, yes)
	if got := scans.Load(); got != 0 {
		t.Fatalf("%d scans on a good signal", got)
	}
}

func TestABusyEchoScansOnceItIsIdle(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	now := run(&r, t0, 50, -80, func() bool { return false })
	if got := scans.Load(); got != 0 {
		t.Fatalf("%d scans while busy", got)
	}
	run(&r, now, 1, -80, yes)
	if got := scans.Load(); got != 1 {
		t.Fatalf("%d scans on the first idle tick, want 1", got)
	}
}

// Nothing better in range: 5, 10, 20, then every 30 minutes.
func TestAnEchoThatStaysWeakScansLessOften(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	var at []time.Duration
	rssi := -80
	for now := t0; now.Before(t0.Add(3 * time.Hour)); now = now.Add(tick) {
		before := scans.Load()
		r.Tick(now, &rssi, yes)
		if scans.Load() != before {
			at = append(at, now.Sub(t0))
		}
	}
	want := []time.Duration{5, 10, 20, 30, 30}
	if len(at) < len(want)+1 {
		t.Fatalf("scans at %v", at)
	}
	for i, w := range want {
		if gap := at[i+1] - at[i]; gap != w*time.Minute {
			t.Errorf("gap %d is %v, want %v", i, gap, w*time.Minute)
		}
	}
}

func TestOnlyALastingGoodSignalClearsTheWait(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	var r Roamer
	now := run(&r, t0, weakTicks, -80, yes)   // scan 1
	now = run(&r, now, goodTicks+2, -50, yes) // the level needs three to recover, so nine good
	if r.wait != roamWaitMin {
		t.Fatalf("a short good spell cleared the wait")
	}
	now = run(&r, now, 1, -100, yes) // one weak tick starts the good count again
	now = run(&r, now, 3, -50, yes)
	if r.wait != roamWaitMin {
		t.Fatalf("good ticks were counted across a weak one")
	}
	now = run(&r, now, goodTicks, -50, yes)
	if r.wait != 0 {
		t.Fatalf("a lasting good signal left the wait at %v", r.wait)
	}
	run(&r, now, weakTicks+2, -80, yes)
	if got := scans.Load(); got != 2 {
		t.Fatalf("%d scans, want 2", got)
	}
}

func TestARefusedScanIsTriedAgain(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "FAIL-BUSY\n")
	run(&Roamer{}, t0, weakTicks+2, -80, yes)
	if got := scans.Load(); got != 3 {
		t.Fatalf("%d tries, want one on every tick from the first due", got)
	}
}

func TestNoScanWhileTheNetworkIsNotSettled(t *testing.T) {
	t.Run("not associated", func(t *testing.T) {
		scans := scanRig(t, "ASSOCIATING", "OK\n")
		run(&Roamer{}, t0, 10, -80, yes)
		if got := scans.Load(); got != 0 {
			t.Fatalf("%d scans during a handshake", got)
		}
	})
	t.Run("changing network", func(t *testing.T) {
		scans := scanRig(t, "COMPLETED", "OK\n")
		mu.Lock()
		inFlight = true
		mu.Unlock()
		defer func() { mu.Lock(); inFlight = false; mu.Unlock() }()
		run(&Roamer{}, t0, 10, -80, yes)
		if got := scans.Load(); got != 0 {
			t.Fatalf("%d scans during a network change", got)
		}
	})
	t.Run("no reading", func(t *testing.T) {
		scans := scanRig(t, "COMPLETED", "OK\n")
		var r Roamer
		for i := range 10 {
			r.Tick(t0.Add(time.Duration(i)*tick), nil, yes)
		}
		run(&r, t0, 10, 0, yes)
		if got := scans.Load(); got != 0 {
			t.Fatalf("%d scans with no signal reading", got)
		}
		r.wait = roamWaitMax
		run(&r, t0, goodTicks, 0, yes)
		if r.wait != roamWaitMax {
			t.Fatal("no reading counted as a good signal")
		}
	})
}

// Android's framework scans for itself, and a second scanner is not ours to add.
func TestFireOSIsLeftAlone(t *testing.T) {
	scans := scanRig(t, "COMPLETED", "OK\n")
	old := baseOS
	baseOS = func() string { return platform.FireOS }
	defer func() { baseOS = old }()
	run(&Roamer{}, t0, 10, -80, yes)
	if got := scans.Load(); got != 0 {
		t.Fatalf("%d scans on FireOS", got)
	}
}
