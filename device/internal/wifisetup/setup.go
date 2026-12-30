package wifisetup

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/wilbowes/EchoMuse/internal/improv"
)

const (
	// openFor is how long one hold of the button offers for: time to find a
	// phone and open the app.
	openFor = 10 * time.Minute
	// backFor is how long a controller has to be back before the offer ends, so
	// a flapping one does not take it away from somebody using it.
	backFor = 10 * time.Second
)

// Ring is what the ring says about setup while the Echo has no controller.
type Ring int32

const (
	RingNone    Ring = iota
	RingWaiting      // offering: waiting for a phone
	RingPress        // a phone is there: a press lets it in
	RingOpen         // pressed: it will take a network, or is joining one
)

// Setup offers when somebody asks it to, by holding the button on an Echo with
// no controller. Never by itself: a router that dies would have every Echo in the
// house offering at once (Wil, 2026-12-25).
type Setup struct {
	// Reached reports whether a controller answers, Configured whether the
	// Echo was ever given a network. A new Echo is the wizard's, not ours.
	//
	// It is the controller and not the network that counts: an Echo sent to a
	// network its controller is not on (a guest one, say) is online, and with
	// nothing on offer there it could never be sent anywhere else.
	Reached    func() bool
	Configured func() bool
	// Radio takes Bluetooth from the proxy (true) and gives it back.
	Radio func(take bool)
	Offer func() *Offer
	Serve func(context.Context, *Offer) error

	mu      sync.Mutex
	current *Offer

	asked   time.Time // the last hold; the zero time once it is used up
	reached time.Time // since when; zero while no controller answers
}

// Ask is the button held. It says whether it was for us: an Echo that has its
// controller, or was never given a network, has nothing to offer.
func (s *Setup) Ask() bool {
	if s.Reached() || !s.Configured() {
		return false
	}
	s.mu.Lock()
	s.asked = time.Now()
	s.mu.Unlock()
	return true
}

// step takes one look and says whether to start or stop offering. active and
// st describe the offer that is up, if one is.
func (s *Setup) step(now time.Time, active bool, st improv.State) (start, stop bool) {
	s.mu.Lock()
	open := !s.asked.IsZero() && now.Sub(s.asked) < openFor
	s.mu.Unlock()
	if s.Reached() {
		if s.reached.IsZero() {
			s.reached = now
		}
	} else {
		s.reached = time.Time{}
	}
	if !active {
		return open && s.reached.IsZero(), false
	}
	// A network that arrived through the offer is not a reason to end it:
	// the phone has still to read the answer.
	if st == improv.Provisioning || st == improv.Provisioned {
		return false, false
	}
	return false, !open || !s.reached.IsZero() && now.Sub(s.reached) >= backFor
}

// Run watches until ctx ends.
func (s *Setup) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	cancel := func() {}
	defer func() { cancel() }()
	var done chan error
	for {
		select {
		case <-ctx.Done():
			if done != nil {
				cancel()
				<-done
			}
			return
		case err := <-done:
			cancel()
			done = nil
			// However it ended, the next one needs another hold. Before the
			// offer goes, or Ring takes the spent hold for a new one.
			s.mu.Lock()
			s.asked = time.Time{}
			s.mu.Unlock()
			s.set(nil)
			s.Radio(false)
			if err != nil {
				log.Printf("[setup] Bluetooth setup stopped: %v", err)
			} else {
				log.Println("[setup] Bluetooth setup closed")
			}
		case now := <-tick.C:
			var st improv.State
			if o := s.get(); o != nil {
				st = o.State()
			}
			start, stop := s.step(now, done != nil, st)
			if stop {
				log.Println("[setup] closing: the controller is back, or time is up")
				cancel()
			}
			if start {
				log.Printf("[setup] button held with no controller: offering WiFi setup over Bluetooth for %s", openFor)
				s.Radio(true)
				o := s.Offer()
				octx, stopOffer := context.WithCancel(ctx)
				cancel = stopOffer
				done = make(chan error, 1)
				s.set(o)
				go func(d chan error) { d <- s.Serve(octx, o) }(done)
			}
		}
	}
}

func (s *Setup) set(o *Offer) { s.mu.Lock(); s.current = o; s.mu.Unlock() }
func (s *Setup) get() *Offer  { s.mu.Lock(); defer s.mu.Unlock(); return s.current }

// Press takes a press of the action button, and says whether it was for us.
func (s *Setup) Press() bool {
	o := s.get()
	if o == nil {
		return false
	}
	st := o.State()
	if st != improv.AuthorizationRequired && st != improv.Authorized {
		return false
	}
	log.Println("[setup] action button pressed: a phone may send a network for the next minute")
	o.Press()
	return true
}

// Ring is what to show.
func (s *Setup) Ring() Ring {
	s.mu.Lock()
	o, asked := s.current, s.asked
	s.mu.Unlock()
	if o == nil {
		// The offer follows the hold by up to a second. Showing it at once
		// keeps the ring from going back to orange in between.
		if !asked.IsZero() && time.Since(asked) < openFor {
			return RingWaiting
		}
		return RingNone
	}
	switch o.State() {
	case improv.AuthorizationRequired:
		if o.client.Load() {
			return RingPress
		}
		return RingWaiting
	case improv.Authorized, improv.Provisioning:
		return RingOpen
	}
	return RingNone
}
