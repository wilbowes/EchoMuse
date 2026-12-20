package mic

import (
	"errors"
	"testing"
	"time"
)

// A capture that ends must be reopened, with backoff, for as long as the
// process runs: before keepCapturing the first return left the Echo deaf for
// good while it reported it was listening.
func TestCaptureIsReopenedWithBackoff(t *testing.T) {
	clock := time.Unix(0, 0)
	runs := []time.Duration{2 * time.Second, 0, 0, 0, 0, 0, 0, 2 * time.Minute, 0}
	var opened int
	var slept []time.Duration
	capture := func() error {
		clock = clock.Add(runs[opened])
		opened++
		return errors.New("pcm_read: EIO")
	}
	sleep := func(d time.Duration) { slept = append(slept, d); clock = clock.Add(d) }
	more := func() bool { return opened < len(runs) }

	keepCapturing(capture, sleep, func() time.Time { return clock }, more)

	if opened != len(runs) {
		t.Fatalf("capture opened %d times, want %d", opened, len(runs))
	}
	want := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 30 * time.Second, 30 * time.Second,
		time.Second, // a capture that ran a minute resets the backoff
		2 * time.Second,
	}
	for i := range want {
		if slept[i] != want[i] {
			t.Fatalf("backoff %d = %s, want %s (all: %v)", i, slept[i], want[i], slept)
		}
	}
}

// A nil return (the 5 s blocked-send timeout) is reopened too.
func TestACleanReturnIsReopened(t *testing.T) {
	var opened int
	keepCapturing(func() error { opened++; return nil },
		func(time.Duration) {}, time.Now, func() bool { return opened < 3 })
	if opened != 3 {
		t.Fatalf("opened %d, want 3", opened)
	}
}
