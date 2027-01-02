// Package wifisetup gives an Echo that has lost its network a new one, from a
// phone, over Bluetooth (Improv Wi-Fi, internal/improv). It keeps everything
// else the Echo has: settings, token and controller.
package wifisetup

import (
	"context"
	"errors"
	"log"
	"sync/atomic"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bluetooth"
	"github.com/wilbowes/EchoMuse/internal/improv"
)

// keepAnswer is how long the outcome stays up after a network was joined.
// Joining can cost the Bluetooth link (one antenna), and an iPhone has taken
// two minutes to come back and read it (2026-12-25).
const keepAnswer = 3 * time.Minute

// idleClient is how long a phone may stay connected with nothing asked of it:
// long enough to find a password and type it.
const idleClient = 3 * time.Minute

// Offer is one session of Improv: it advertises until a network is joined or
// its context ends.
type Offer struct {
	Peripheral *bluetooth.Peripheral

	svc     *improv.Service
	state   atomic.Uint32 // improv.State, for readers outside the session
	client  atomic.Bool   // a phone is connected, for the same
	since   time.Time     // the client connected, or was last let in; zero with none
	expires time.Time
	cancel  context.CancelFunc
}

// Encryption of the link the passphrase comes over. A client that pairs of its
// own accord gets it whatever this says.
type Encryption int

const (
	EncryptIfAsked Encryption = iota // the standard: Improv says nothing about it
	EncryptSuggest                   // the Echo suggests it, and takes a network either way
	EncryptRequire                   // no network is taken without it
)

// OfferConfig is what an Offer needs from the Echo.
type OfferConfig struct {
	Name     string   // advertised, and Device Info's fourth string
	Info     []string // firmware name, version, hardware
	Identify func()
	// Encryption is how hard to try for a link nobody can listen to.
	Encryption Encryption
	// Join joins a network and says how it went. It may block.
	Join func(ssid []byte, pass string) error
}

// improvUUID is 00467768-6228-2272-4663-2774782680nn.
func improvUUID(n byte) bluetooth.UUID {
	return bluetooth.UUID128([16]byte{0x00, 0x46, 0x77, 0x68, 0x62, 0x28, 0x22, 0x72,
		0x46, 0x63, 0x27, 0x74, 0x78, 0x26, 0x80, n})
}

// NewOffer builds a session; Run starts it.
func NewOffer(c OfferConfig) *Offer {
	svc := &improv.Service{Identify: c.Identify, Info: append(append([]string(nil), c.Info...), c.Name)}
	o := &Offer{svc: svc}

	read := func(f func() byte) func() []byte { return func() []byte { return []byte{f()} } }
	const rn = bluetooth.PropRead | bluetooth.PropNotify
	state := &bluetooth.ServerChar{UUID: improvUUID(1), Props: rn, Read: read(func() byte { return byte(svc.State()) })}
	fault := &bluetooth.ServerChar{UUID: improvUUID(2), Props: rn, Read: read(func() byte { return byte(svc.Error()) })}
	command := &bluetooth.ServerChar{UUID: improvUUID(3), Props: bluetooth.PropWrite,
		Encrypted: c.Encryption == EncryptRequire,
		Write:     func(b []byte) byte { svc.Write(time.Now(), b); return 0 }}
	result := &bluetooth.ServerChar{UUID: improvUUID(4), Props: rn, Read: svc.Result}
	caps := &bluetooth.ServerChar{UUID: improvUUID(5), Props: bluetooth.PropRead, Read: read(svc.Capabilities)}

	name := []byte(c.Name)
	p := bluetooth.NewPeripheral(bluetooth.NewATTServer([]bluetooth.ServerService{
		// The two services every GATT server has to have.
		{UUID: bluetooth.UUID16(0x1800), Chars: []*bluetooth.ServerChar{
			{UUID: bluetooth.UUID16(0x2A00), Props: bluetooth.PropRead, Read: func() []byte { return name }},
			{UUID: bluetooth.UUID16(0x2A01), Props: bluetooth.PropRead, Read: func() []byte { return []byte{0, 0} }},
		}},
		{UUID: bluetooth.UUID16(0x1801)},
		{UUID: improvUUID(0), Chars: []*bluetooth.ServerChar{state, fault, command, result, caps}},
	}))
	o.Peripheral = p
	p.AskEncryption = c.Encryption == EncryptSuggest
	p.Logf = func(f string, a ...any) { log.Printf("[setup] "+f, a...) }
	p.Advert = func() (adv, scanRsp []byte) {
		// Improv wants the service and its data in one advertisement, not the
		// scan response. With the flags that is all 31 bytes.
		adv = append(adv, bluetooth.AdvStructure(0x01, []byte{0x06})...)
		adv = append(adv, bluetooth.AdvStructure(0x07, improvUUID(0))...)
		adv = append(adv, bluetooth.AdvStructure(0x16, append([]byte{0x77, 0x46}, svc.ServiceData()...))...)
		return adv, bluetooth.AdvStructure(0x09, name[:min(len(name), 29)])
	}

	svc.Join = func(ssid, pass string) {
		encrypted := p.Server.Encrypted
		go func() {
			log.Printf("[setup] network received, link encrypted: %v", encrypted)
			err := c.Join([]byte(ssid), pass)
			if err != nil {
				log.Printf("[setup] not joined: %v", err)
			}
			p.Do(func() { svc.Joined(time.Now(), err == nil, "") })
		}()
	}
	svc.Changed = func(w improv.What) {
		switch w {
		case improv.StateChanged:
			o.state.Store(uint32(svc.State()))
			if svc.State() == improv.Provisioned {
				o.expires = time.Now().Add(keepAnswer)
			}
			p.Refresh()
			p.Notify(state)
		case improv.ErrorChanged:
			p.Notify(fault)
		case improv.ResultChanged:
			p.Notify(result)
		}
	}
	p.OnConnect = func() { o.since = time.Now(); o.client.Store(true) }
	p.OnDisconnect = func(reason byte) {
		o.since = time.Time{}
		o.client.Store(false)
		svc.Disconnected()
		// 0x13 is the phone leaving of its own accord. Any other way it went,
		// it may not have heard the answer yet.
		if reason == 0x13 && svc.State() == improv.Provisioned {
			o.cancel()
		}
	}
	p.OnTick = func(now time.Time) {
		svc.Tick(now)
		if o.idle(now) {
			o.since = now // once per wait, should the chip not answer
			p.Drop()
		}
		if !o.expires.IsZero() && now.After(o.expires) {
			o.cancel()
		}
	}
	svc.Start()
	o.state.Store(uint32(svc.State()))
	return o
}

// Run serves until ctx ends or the offer is over. serve is the peripheral's
// RunHCI, or a stand-in for the chip.
func (o *Offer) Run(ctx context.Context, serve func(context.Context) error) error {
	ctx, o.cancel = context.WithCancel(ctx)
	defer o.cancel()
	err := serve(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// idle reports whether the client has had long enough. Session goroutine.
func (o *Offer) idle(now time.Time) bool {
	st := o.State()
	return !o.since.IsZero() && now.Sub(o.since) >= idleClient &&
		st != improv.Provisioning && st != improv.Provisioned
}

// Press is the action button.
func (o *Offer) Press() {
	o.Peripheral.Do(func() {
		if !o.since.IsZero() {
			o.since = time.Now()
		}
		o.svc.Authorize(time.Now())
	})
}

// State is where the offer is, from any goroutine.
func (o *Offer) State() improv.State { return improv.State(o.state.Load()) }
