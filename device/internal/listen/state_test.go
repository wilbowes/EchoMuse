package listen

import "testing"

// No microphone is degraded in every mode, with its reason: an Echo that
// cannot hear must not be reported as streaming or listening.
func TestResolveWithoutAMicIsDegradedInEveryMode(t *testing.T) {
	for _, onDevice := range []bool{false, true} {
		for _, sess := range []bool{false, true} {
			got, reason := Resolve("no mics", onDevice, onDevice, sess, true, "")
			if got != StateDegraded || reason != "no mics" {
				t.Errorf("onDevice=%v sessions=%v: %s %q", onDevice, sess, got, reason)
			}
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name                   string
		onDevice, sess, scorer bool
		want                   string
	}{
		{"controller mode streams", false, true, true, StateStream},
		{"old controller keeps streaming", true, false, true, StateStream},
		{"private listening", true, true, true, StateLocal},
		// The rule the whole design turns on: never fall back to streaming.
		{"no scorer is degraded, not streaming", true, true, false, StateDegraded},
	}
	for _, c := range cases {
		got, reason := Resolve("", true, c.onDevice, c.sess, c.scorer, "")
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if got == StateDegraded && reason == "" {
			t.Errorf("%s: degraded with no reason", c.name)
		}
	}
}

// Until the first config push nothing says how to listen, so no combination of
// the rest may stream or claim to be listening privately.
func TestResolveBeforeTheFirstConfigIsWaiting(t *testing.T) {
	for i := 0; i < 8; i++ {
		got, reason := Resolve("", false, i&1 != 0, i&2 != 0, i&4 != 0, "")
		if got != StateWaiting || reason == "" {
			t.Errorf("onDevice=%v sessions=%v scorer=%v: %s %q", i&1 != 0, i&2 != 0, i&4 != 0, got, reason)
		}
	}
}
