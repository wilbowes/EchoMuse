package wifisetup

import (
	"context"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/improv"
)

var t0 = time.Unix(5000, 0)

type net struct{ reached, configured bool }

func watch(n *net) *Setup {
	return &Setup{Reached: func() bool { return n.reached }, Configured: func() bool { return n.configured }}
}

func TestNeverOffersUnasked(t *testing.T) {
	s := watch(&net{configured: true})
	if start, _ := s.step(t0, false, 0); start {
		t.Fatal("offered at once")
	}
	if start, _ := s.step(t0.Add(24*time.Hour), false, 0); start {
		t.Fatal("offered after a day with no network")
	}
}

func TestAHoldOffersUntilTimeIsUp(t *testing.T) {
	s := watch(&net{configured: true})
	if !s.Ask() {
		t.Fatal("did not take the hold")
	}
	now := s.asked
	if start, _ := s.step(now, false, 0); !start {
		t.Fatal("did not offer")
	}
	if _, stop := s.step(now.Add(openFor-1), true, improv.AuthorizationRequired); stop {
		t.Fatal("closed early")
	}
	if _, stop := s.step(now.Add(openFor), true, improv.Provisioning); stop {
		t.Fatal("closed while joining")
	}
	if _, stop := s.step(now.Add(openFor), true, improv.Authorized); !stop {
		t.Fatal("never closed")
	}
}

func TestAHoldIsNotOursWithAControllerOrOnANewEcho(t *testing.T) {
	for _, n := range []*net{{reached: true, configured: true}, {}} {
		if s := watch(n); s.Ask() || !s.asked.IsZero() {
			t.Errorf("%+v: took the hold", *n)
		}
	}
}

func TestTheControllerComingBackEndsTheOffer(t *testing.T) {
	n := &net{configured: true}
	s := watch(n)
	s.Ask()
	now := s.asked
	n.reached = true
	if _, stop := s.step(now.Add(time.Second), true, improv.Authorized); stop {
		t.Fatal("ended on the first sight of it")
	}
	if _, stop := s.step(now.Add(time.Second+backFor), true, improv.Authorized); !stop {
		t.Fatal("did not end")
	}
	// The network the phone just gave it is not the old one coming back.
	for _, st := range []improv.State{improv.Provisioning, improv.Provisioned} {
		if _, stop := s.step(now.Add(time.Minute), true, st); stop {
			t.Fatalf("state %d: ended before the phone had its answer", st)
		}
	}
}

func TestPressIsOnlyForUsWhileOffering(t *testing.T) {
	s := watch(&net{})
	if s.Press() || s.Ring() != RingNone {
		t.Fatal("took a press with nothing offered")
	}
	o := NewOffer(OfferConfig{Name: "x"})
	s.set(o)
	if s.Ring() != RingWaiting || !s.Press() {
		t.Fatal("did not take the press")
	}
	for st, want := range map[improv.State]Ring{improv.Authorized: RingOpen, improv.Provisioning: RingOpen, improv.Provisioned: RingNone} {
		o.state.Store(uint32(st))
		if s.Ring() != want {
			t.Errorf("state %d: ring %d", st, s.Ring())
		}
	}
	o.state.Store(uint32(improv.Provisioned))
	if s.Press() {
		t.Fatal("took a press with a network already joined")
	}
}

// The whole loop, with a stand-in for the chip: the radio is taken before the
// offer runs and given back after it, however it ends.
func TestTheRadioGoesBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan string, 8)
	s := watch(&net{configured: true})
	s.Ask()
	s.Radio = func(take bool) {
		if take {
			events <- "take"
		} else {
			events <- "give"
		}
	}
	s.Offer = func() *Offer { return NewOffer(OfferConfig{Name: "x"}) }
	s.Serve = func(context.Context, *Offer) error { events <- "serve"; return context.DeadlineExceeded }
	go s.Run(ctx)
	for _, want := range []string{"take", "serve", "give"} {
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", want)
		}
	}
	select {
	case e := <-events:
		t.Fatalf("%s with no second hold", e)
	case <-time.After(1500 * time.Millisecond):
	}
}

// One phone at a time is all the Echo can hold, so one that connects and does
// nothing must not keep the owner's out.
func TestAnIdlePhoneIsLetGo(t *testing.T) {
	o := NewOffer(OfferConfig{Name: "x"})
	o.since = t0
	if o.idle(t0.Add(idleClient - 1)) {
		t.Fatal("too soon")
	}
	if !o.idle(t0.Add(idleClient)) {
		t.Fatal("kept")
	}
	for _, st := range []improv.State{improv.Provisioning, improv.Provisioned} {
		o.state.Store(uint32(st))
		if o.idle(t0.Add(time.Hour)) {
			t.Fatalf("state %d: let go of a phone that is waiting for an answer", st)
		}
	}
	o.since = time.Time{}
	o.state.Store(uint32(improv.AuthorizationRequired))
	if o.idle(t0.Add(time.Hour)) {
		t.Fatal("nobody is connected")
	}
}

// Orange between the hold's white flash and the blue pulse read as the hold
// not having taken (Wil, 2026-12-30).
func TestTheRingAnswersTheHoldAtOnce(t *testing.T) {
	s := &Setup{Reached: func() bool { return false }, Configured: func() bool { return true }}
	if s.Ring() != RingNone {
		t.Fatal("blue with nothing asked for")
	}
	s.Ask()
	if s.Ring() != RingWaiting {
		t.Fatal("still the link's ring after the hold")
	}
	s.asked = time.Now().Add(-openFor)
	if s.Ring() != RingNone {
		t.Fatal("blue long after the hold ran out")
	}
	o := NewOffer(OfferConfig{Name: "x"})
	s.set(o)
	if s.Ring() != RingWaiting {
		t.Fatal("asks for a press with no phone there")
	}
	o.Peripheral.OnConnect()
	if s.Ring() != RingPress {
		t.Fatal("a phone is waiting and the ring does not say press")
	}
	o.Peripheral.OnDisconnect(0x13)
	if s.Ring() != RingWaiting {
		t.Fatal("asks for a press after the phone left")
	}
}
