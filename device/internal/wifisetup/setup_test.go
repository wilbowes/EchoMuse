package wifisetup

import (
	"context"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/improv"
)

var t0 = time.Unix(5000, 0)

type net struct{ online, configured bool }

func watch(n *net) *Setup {
	return &Setup{Online: func() bool { return n.online }, Configured: func() bool { return n.configured }}
}

func TestOffersOnlyAfterFiveMinutesOffline(t *testing.T) {
	n := &net{configured: true}
	s := watch(n)
	for d := time.Duration(0); d < offlineFor; d += time.Second {
		if start, _ := s.step(t0.Add(d), false, 0); start {
			t.Fatalf("offered after %s", d)
		}
	}
	if start, _ := s.step(t0.Add(offlineFor), false, 0); !start {
		t.Fatal("never offered")
	}
}

func TestARouterRestartStartsTheWaitOver(t *testing.T) {
	n := &net{configured: true}
	s := watch(n)
	s.step(t0, false, 0)
	n.online = true
	s.step(t0.Add(4*time.Minute), false, 0)
	n.online = false
	s.step(t0.Add(4*time.Minute+time.Second), false, 0)
	if start, _ := s.step(t0.Add(offlineFor+time.Minute), false, 0); start {
		t.Fatal("counted the time before the network came back")
	}
}

func TestANewEchoIsLeftToTheWizard(t *testing.T) {
	s := watch(&net{})
	s.step(t0, false, 0)
	if start, _ := s.step(t0.Add(time.Hour), false, 0); start {
		t.Fatal("offered on an Echo that never had a network")
	}
}

func TestTheOldNetworkComingBackEndsTheOffer(t *testing.T) {
	n := &net{configured: true}
	s := watch(n)
	s.step(t0, true, improv.AuthorizationRequired)
	n.online = true
	if _, stop := s.step(t0.Add(time.Second), true, improv.Authorized); stop {
		t.Fatal("ended on the first sight of it")
	}
	if _, stop := s.step(t0.Add(time.Second+backFor), true, improv.Authorized); !stop {
		t.Fatal("did not end")
	}
	// The network the phone just gave it is not the old one coming back.
	for _, st := range []improv.State{improv.Provisioning, improv.Provisioned} {
		if _, stop := s.step(t0.Add(time.Hour), true, st); stop {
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
	s.offline = time.Now().Add(-offlineFor)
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
		t.Fatalf("%s straight after a failure", e)
	case <-time.After(1500 * time.Millisecond):
	}
}
