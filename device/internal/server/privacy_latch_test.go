package server

import (
	"errors"
	"testing"

	"github.com/wilbowes/EchoMuse/pkg/led"
)

type latchStep struct {
	ours, latch, event bool
	want               privacyAction
}

func runLatch(t *testing.T, steps []latchStep) {
	t.Helper()
	var l latchState
	for i, s := range steps {
		if got := l.decide(s.ours, s.latch, s.event); got != s.want {
			t.Fatalf("step %d %+v: got %v", i, s, got)
		}
	}
}

func TestLatchEventFollowsIt(t *testing.T) {
	runLatch(t, []latchStep{
		{false, true, true, privacyMuteOurs},
		{true, false, true, privacyUnmuteOurs},
		{false, false, false, privacyInSync},
	})
}

// Our own entry sends an event. If the latch did not hold, that event finds it
// unmuted and must not open the mic, including when an earlier mute agreed.
func TestLatchNeverUnmutesBeforeAgreement(t *testing.T) {
	runLatch(t, []latchStep{
		{true, false, true, privacyInSync},
		{true, true, true, privacyInSync},
		{true, false, true, privacyUnmuteOurs},
		{true, false, true, privacyInSync},
	})
	// The check gave up on the agreement and re-entered the latch.
	runLatch(t, []latchStep{
		{true, true, false, privacyInSync},
		{true, false, false, privacyInSync},
		{true, false, false, privacyEnterDriver},
		{true, false, true, privacyInSync},
	})
}

// The check sees an unmute press before its event does. It must leave the
// latch alone, and the event must still unmute.
func TestLatchCheckDoesNotUndoAnEventInFlight(t *testing.T) {
	runLatch(t, []latchStep{
		{true, true, false, privacyInSync},
		{true, false, false, privacyInSync},
		{true, false, true, privacyUnmuteOurs},
	})
}

func TestLatchCheckOnlyMovesToMuted(t *testing.T) {
	for _, agreed := range []bool{false, true} {
		for _, ours := range []bool{false, true} {
			for _, latch := range []bool{false, true} {
				l := latchState{agreedMuted: agreed}
				for i := 0; i < 20; i++ {
					if l.decide(ours, latch, false) == privacyUnmuteOurs {
						t.Fatalf("unmuted without an event: ours=%v latch=%v", ours, latch)
					}
				}
			}
		}
	}
	runLatch(t, []latchStep{{false, true, false, privacyMuteOurs}})
}

func TestLatchEntryIsBounded(t *testing.T) {
	var l latchState
	entries := func() (n int) {
		for i := 0; i < 50; i++ {
			if l.decide(true, false, false) == privacyEnterDriver {
				n++
			}
		}
		return n
	}
	if n := entries(); n != latchEntries {
		t.Fatalf("%d entries, want %d", n, latchEntries)
	}
	l.decide(true, true, false) // it took, so a later disagreement starts again
	if n := entries(); n != latchEntries {
		t.Fatalf("after agreeing: %d entries, want %d", n, latchEntries)
	}
}

func testMute(t *testing.T, muted bool) *muteController {
	t.Helper()
	oldRead, oldEnter := readLatch, enterLatch
	t.Cleanup(func() { readLatch, enterLatch = oldRead, oldEnter })
	m := newMuteController(func() led.Controller { return nil }, nil)
	m.muted = muted
	return m
}

func TestLatchReadFailureCanMuteButNotUnmute(t *testing.T) {
	m := testMute(t, false)
	readLatch = func() (bool, error) { return false, errors.New("unreadable") }

	if m.restoreFromLatch() || m.IsMuted() {
		t.Fatal("startup changed our mute on a failed read")
	}
	if m.syncLatch(false); m.IsMuted() {
		t.Fatal("the check changed our mute on a failed read")
	}
	if m.syncLatch(true); !m.IsMuted() {
		t.Fatal("an event did not mute")
	}
	if m.syncLatch(true); !m.IsMuted() {
		t.Fatal("an event unmuted on a failed read")
	}
}

// fakeLatch follows Amazon's gpio_privacy.c: any change of the latch, ours
// included, arms one event, and changes before it is sent share it.
type fakeLatch struct {
	muted, pending, refuses bool
	onEvent                 func()
}

func (f *fakeLatch) press() { f.muted, f.pending = !f.muted, true }

func (f *fakeLatch) settle() {
	if f.pending {
		f.pending = false
		f.onEvent()
	}
}

func (f *fakeLatch) install(m *muteController) {
	f.onEvent = func() { m.syncLatch(true) }
	readLatch = func() (bool, error) { return f.muted, nil }
	enterLatch = func() error {
		if f.refuses {
			f.pending = true // it moved, but did not hold
			return errors.New("timed out")
		}
		if !f.muted {
			f.press()
		}
		return nil
	}
}

func TestLatchQuickPressesStayInStep(t *testing.T) {
	// Toggling on the event, as before, ends up opposite.
	old := testMute(t, false)
	f := &fakeLatch{onEvent: old.Toggle}
	f.press()
	f.press()
	f.settle()
	if old.IsMuted() == f.muted {
		t.Fatal("the fake does not reproduce the fault")
	}

	for start := 0; start < 2; start++ {
		for presses := 1; presses <= 5; presses++ {
			m := testMute(t, false)
			f := &fakeLatch{}
			f.install(m)
			for i := 0; i < start; i++ {
				f.press()
				f.settle()
			}
			for i := 0; i < presses; i++ {
				f.press()
			}
			f.settle()
			if m.IsMuted() != f.muted || f.muted != ((start+presses)%2 == 1) {
				t.Fatalf("start=%d presses=%d: ours=%v latch=%v", start, presses, m.IsMuted(), f.muted)
			}
		}
	}
}

// Every combination of saved mute and latch at startup lands on muted unless
// both were unmuted, stays there through our own events, and then follows
// each press.
func TestLatchStartup(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		for _, saved := range []bool{false, true} {
			for _, latch := range []bool{false, true} {
				m := testMute(t, saved)
				f := &fakeLatch{muted: latch, refuses: refuses}
				f.install(m)
				if changed := m.restoreFromLatch(); changed != (latch && !saved) {
					t.Fatalf("saved=%v latch=%v: changed=%v", saved, latch, changed)
				}
				if m.IsMuted() != (saved || latch) {
					t.Fatalf("saved=%v latch=%v: ours=%v before any check", saved, latch, m.IsMuted())
				}
				for i := 0; i < 10; i++ {
					m.syncLatch(false)
					f.settle()
				}
				if m.IsMuted() != (saved || latch) || (!refuses && f.muted != m.IsMuted()) {
					t.Fatalf("refuses=%v saved=%v latch=%v: ours=%v latch=%v after the checks",
						refuses, saved, latch, m.IsMuted(), f.muted)
				}
				for press := 0; press < 4; press++ {
					f.press()
					f.settle()
					if m.IsMuted() != f.muted {
						t.Fatalf("refuses=%v saved=%v latch=%v press %d: ours=%v latch=%v",
							refuses, saved, latch, press, m.IsMuted(), f.muted)
					}
				}
			}
		}
	}
}

func TestLatchFirstPressAfterStartupUnmutes(t *testing.T) {
	for _, saved := range []bool{false, true} {
		m := testMute(t, saved)
		f := &fakeLatch{muted: true}
		f.install(m)
		m.restoreFromLatch()
		f.press()
		f.settle()
		if m.IsMuted() {
			t.Fatalf("saved=%v: the first press did not unmute", saved)
		}
	}
}
