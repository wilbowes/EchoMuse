package server

import (
	"log"
	"sync"
	"time"

	internalLed "github.com/wilbowes/EchoMuse/internal/bindings/led"
)

// Keeping our mute in step with gpio-privacy on the Dot 3 family
// (internal/bindings/led/privacy.go), adapted from Devily0204's #1224. Its
// KEY_MUTE reports the latch changing, so an event sets our mute from the
// latch. Toggling on it ran opposite after two presses inside the driver's
// 200ms debounce, which send one event. Only an event can unmute us: the
// startup read and the periodic check only ever move a side to muted.

const (
	// Longer than the debounce, so two checks in a row disagreeing cannot be
	// an unmute press whose event is still on its way.
	latchPoll    = time.Second
	latchConfirm = 2
	// Entries tried per disagreement before giving up until it changes.
	latchEntries = 5
)

type latchState struct {
	// Both sides have been seen muted during this mute. Our own entries send
	// events too, so without this an event over an unmuted latch may be an
	// entry that did not hold, which must not open the mic.
	agreedMuted bool
	mismatches  int
}

func (l *latchState) decide(ours, latch, event bool) privacyAction {
	if !ours || latch {
		l.mismatches = 0
		l.agreedMuted = latch
		return decidePrivacy(ours, latch)
	}
	if event {
		if !l.agreedMuted {
			return privacyInSync
		}
		*l = latchState{}
		return privacyUnmuteOurs
	}
	if l.mismatches < latchConfirm+latchEntries {
		l.mismatches++
	}
	if l.mismatches < latchConfirm || l.mismatches >= latchConfirm+latchEntries {
		return privacyInSync
	}
	l.agreedMuted = false
	return privacyEnterDriver
}

type latchSync struct {
	mu      sync.Mutex // held from the latch read to the change it causes
	state   latchState
	failing bool // logged once per run of failures, not every second
}

// Replaced in tests.
var (
	readLatch  = internalLed.PrivacyMuted
	enterLatch = internalLed.EnterPrivacy
)

// restoreFromLatch mutes us at startup if the latch is muted and our saved
// state was not, before anything can start the mic stream. It reports whether
// it did. An unmuted latch changes nothing: a saved mute wins.
func (m *muteController) restoreFromLatch() bool {
	m.latch.mu.Lock()
	defer m.latch.mu.Unlock()
	latch, err := readLatch()
	if err != nil {
		m.latchFailed(err)
		return false
	}
	if !latch {
		return false
	}
	// Recorded as agreed, so the first press after startup can unmute.
	m.latch.state.agreedMuted = true
	if m.IsMuted() {
		return false
	}
	log.Println("Mute: privacy latch is muted at startup — muting to match")
	m.RestoreMuted()
	return true
}

// monitorLatch sleeps between checks rather than using a ticker, whose
// buffered tick can follow a slow check at once and defeat latchConfirm.
func (m *muteController) monitorLatch() {
	for {
		time.Sleep(latchPoll)
		m.syncLatch(false)
	}
}

// syncLatch handles a KEY_MUTE event, or one periodic check.
func (m *muteController) syncLatch(event bool) {
	m.latch.mu.Lock()
	defer m.latch.mu.Unlock()

	ours := m.IsMuted()
	latch, err := readLatch()
	if err != nil {
		m.latchFailed(err)
		// The button must still mute. It cannot unmute on a guess.
		if event && !ours {
			m.Toggle()
		}
		return
	}
	switch m.latch.state.decide(ours, latch, event) {
	case privacyEnterDriver:
		if err := enterLatch(); err != nil {
			m.latchFailed(err)
			return
		}
		log.Println("Mute: privacy latch was unmuted while we are muted — muted it")
	case privacyMuteOurs:
		if !event {
			log.Println("Mute: privacy latch is muted — muting to match")
		}
		m.Toggle()
	case privacyUnmuteOurs:
		m.Toggle()
	}
	m.latch.failing = false
}

func (m *muteController) latchFailed(err error) {
	if !m.latch.failing {
		log.Printf("Mute: %v", err)
	}
	m.latch.failing = true
}
