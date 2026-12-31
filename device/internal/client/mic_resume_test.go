package client

import (
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/aec"
	"github.com/wilbowes/EchoMuse/pkg/board"
)

// The device went deaf on any data-plane drop the CONTROL plane survived.
// StartMic had two callers — the controller's mic_start and unmute — so
// nothing restarted a stream that died with its socket, and the controller
// had no reconnect event to fire a fresh mic_start from. Measured twice on
// Test Echo 1: 34s deaf (2026-08-29) and 41s+ (2026-08-30).
//
// The fix separates the controller's INTENT (micWanted, outlives any one
// connection) from the stream's STATE (micActive, dies with its socket).
// These cover the transitions rather than the socket plumbing, which
// data_race_test.go already exercises.

func newTestClient(t *testing.T) *DataClient {
	t.Helper()
	d := NewDataClient("resume-test", newFanoutMic(), nil, aec.New(board.BiscuitMics().NumMics()))
	d.SetListenState(ListenStream) // past the first config, which a turn needs
	return d
}

func micIntent(d *DataClient) (want, active bool) {
	d.micMu.Lock()
	defer d.micMu.Unlock()
	return d.micWanted, d.micActive
}

func TestAMicStartWithNoConnectionIsRememberedNotDiscarded(t *testing.T) {
	// The boot race: the controller's first mic_start can beat the data
	// connection into existence. Discarding it left the device waiting to
	// be asked again — 39 seconds on 2026-08-30's boot.
	d := newTestClient(t)
	d.StartMic(false)

	want, active := micIntent(d)
	if !want {
		t.Fatal("mic_start with no connection must record the intent")
	}
	if active {
		t.Fatal("no connection — the stream cannot be active")
	}
}

func TestStopClearsTheIntentEvenWithNoStreamRunning(t *testing.T) {
	// A mic_stop or a mute arriving while the data plane is down has to
	// cancel the intent, or the next connect restores a stream the
	// controller has already ended.
	d := newTestClient(t)
	d.StartMic(false)
	d.StopMic()

	if want, _ := micIntent(d); want {
		t.Fatal("StopMic must clear the intent even when no stream is running")
	}
}

func TestResumeDoesNothingWithoutAStandingRequest(t *testing.T) {
	// A device the controller has not asked to stream must not start
	// streaming because a socket reconnected.
	d := newTestClient(t)
	d.resumeMic()

	if _, active := micIntent(d); active {
		t.Fatal("resume must not start a stream nobody asked for")
	}
}

func TestResumeAfterAStopStaysStopped(t *testing.T) {
	d := newTestClient(t)
	d.StartMic(false)
	d.StopMic()
	d.resumeMic()

	if _, active := micIntent(d); active {
		t.Fatal("a stopped mic must stay stopped across a reconnect")
	}
}

func TestTheLockFlagSurvivesForTheRestore(t *testing.T) {
	// lockMic decides whether the beamformer locks to a perimeter mic for
	// the turn. Restoring a locked stream as unlocked would silently move
	// the device back to the omni mic mid-turn.
	d := newTestClient(t)
	d.StartMic(true)

	d.micMu.Lock()
	got := d.micWantedLock
	d.micMu.Unlock()
	if !got {
		t.Fatal("lockMic must be remembered for the restore")
	}

	d.StartMic(false)
	d.micMu.Lock()
	got = d.micWantedLock
	d.micMu.Unlock()
	if got {
		t.Fatal("a later unlocked request must replace the remembered flag")
	}
}

// A follow-up turn nobody answers ends on the device's own no-speech timeout.
// Its instruction must be spent, or the next reconnect restores a turn stream
// that times out again — and the device must be handed back to listening,
// since under private listening nothing else does it. VVV, 2026-09-22.
func TestATurnThatEndsItselfIsNotRestoredAndHandsBack(t *testing.T) {
	d := newTestClient(t)
	handedBack := make(chan struct{}, 1)
	d.OnTurnEnded(func() { handedBack <- struct{}{} })

	d.StartMic(true) // the follow-up turn
	d.turnEndedItself()

	if want, _ := micIntent(d); want {
		t.Fatal("a finished turn must not stay the standing instruction")
	}
	d.resumeMic()
	if _, active := micIntent(d); active {
		t.Fatal("a reconnect restored a turn that had already ended")
	}
	select {
	case <-handedBack:
	case <-time.After(time.Second):
		t.Fatal("nothing was told the turn ended, so nothing hands back")
	}
}

// A turn stream belongs to the controller that started it. After the control
// link drops (or a private mic_stop finds the data plane down), the next
// connection must restore the wake stream, never the turn: a restored turn
// stream had no controller left to stop it and no length limit once speech
// started (persona review 2026-12-19).
func TestADroppedTurnIsNotRestoredAsATurn(t *testing.T) {
	d := newTestClient(t)
	d.StartMic(true) // a button turn, data plane down
	d.DropTurnIntent()

	d.micMu.Lock()
	want, lock := d.micWanted, d.micWantedLock
	d.micMu.Unlock()
	if lock {
		t.Fatal("the turn's lockMic survived the drop and would be restored")
	}
	if !want {
		t.Fatal("dropping the turn must keep the standing wake-stream intent")
	}
}

// The running stream's mode, not the latest intent, decides whether a turn
// stream is running. A bare mic_start landing on a locked turn stream used to
// overwrite the flag that TurnStreamActive read, so the private mic_stop
// could no longer stop that stream.
func TestABareMicStartDoesNotHideARunningTurnStream(t *testing.T) {
	d := newTestClient(t)
	d.micMu.Lock()
	d.micActive, d.micActiveLock = true, true // a locked turn stream is running
	d.micWanted, d.micWantedLock = true, true
	d.micMu.Unlock()

	d.StartMic(false) // "already active — ignoring"

	if !d.TurnStreamActive() {
		t.Fatal("a running locked stream must still read as a turn stream")
	}
	if !d.advertsYieldToTurn() {
		t.Fatal("adverts must keep yielding to the running turn")
	}
}
