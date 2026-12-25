package wifisetup

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/wilbowes/EchoMuse/internal/improv"
)

const (
	// offlineFor is how long an Echo is without a network before it offers.
	// Longer than a router takes to restart, or an access point to update.
	offlineFor = 5 * time.Minute
	// backFor is how long a network has to be back before the offer ends, so
	// a flapping one does not take it away from somebody using it.
	backFor = 10 * time.Second
	// retryAfter is the wait after the Bluetooth chip refused.
	retryAfter = time.Minute
)

// Ring is what the ring says about setup while the Echo has no controller.
type Ring int32

const (
	RingNone    Ring = iota
	RingWaiting      // offering: a press is needed
	RingOpen         // pressed: it will take a network, or is joining one
)

// Setup decides when to offer.
type Setup struct {
	// Online reports whether the Echo is on a network, Configured whether it
	// was ever given one. A new Echo is the wizard's, not ours.
	Online     func() bool
	Configured func() bool
	// Radio takes Bluetooth from the proxy (true) and gives it back.
	Radio func(take bool)
	Offer func() *Offer
	Serve func(context.Context, *Offer) error

	mu      sync.Mutex
	current *Offer

	offline time.Time // since when; zero while online
	online  time.Time // since when; zero while offline
	notTill time.Time
}

// step takes one look at the network and says whether to start or stop
// offering. active and st describe the offer that is up, if one is.
func (s *Setup) step(now time.Time, active bool, st improv.State) (start, stop bool) {
	if s.Online() {
		s.offline = time.Time{}
		if s.online.IsZero() {
			s.online = now
		}
		// A network that arrived through the offer is not a reason to end
		// it: the phone has still to read the answer.
		busy := st == improv.Provisioning || st == improv.Provisioned
		return false, active && !busy && now.Sub(s.online) >= backFor
	}
	s.online = time.Time{}
	if s.offline.IsZero() {
		s.offline = now
	}
	return !active && now.Sub(s.offline) >= offlineFor && !now.Before(s.notTill) && s.Configured(), false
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
			s.set(nil)
			s.Radio(false)
			if err != nil {
				log.Printf("[setup] Bluetooth setup stopped: %v", err)
				s.notTill = time.Now().Add(retryAfter)
			} else {
				log.Println("[setup] Bluetooth setup closed")
			}
			// Whatever ended it, the wait starts over.
			s.offline = time.Time{}
			if err != nil {
				s.offline = time.Now().Add(-offlineFor)
			}
		case now := <-tick.C:
			var st improv.State
			if o := s.get(); o != nil {
				st = o.State()
			}
			start, stop := s.step(now, done != nil, st)
			if stop {
				log.Println("[setup] the network is back")
				cancel()
			}
			if start {
				log.Printf("[setup] no network for %s: offering WiFi setup over Bluetooth", offlineFor)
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
	o := s.get()
	if o == nil {
		return RingNone
	}
	switch o.State() {
	case improv.AuthorizationRequired:
		return RingWaiting
	case improv.Authorized, improv.Provisioning:
		return RingOpen
	}
	return RingNone
}
