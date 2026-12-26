package main

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bluetooth"
	"github.com/wilbowes/EchoMuse/internal/server"
	"github.com/wilbowes/EchoMuse/internal/wifi"
	"github.com/wilbowes/EchoMuse/internal/wifisetup"
	"github.com/wilbowes/EchoMuse/pkg/led"
)

// bleOwner keeps the proxy off the Bluetooth chip while WiFi setup has it: a
// config push that lands meanwhile must not start a second owner.
var bleOwner struct {
	mu    sync.Mutex
	setup bool
}

// newWifiSetup wires internal/wifisetup to this Echo.
func newWifiSetup(deviceID, version, hardware string, reached func() bool, s *server.Server, scanner *bluetooth.Scanner, bridge *bluetooth.Bridge) *wifisetup.Setup {
	name := "EchoMuse " + deviceID[max(0, len(deviceID)-4):]
	return &wifisetup.Setup{
		Reached:    reached,
		Configured: wifi.Configured,
		Radio: func(take bool) {
			bleOwner.mu.Lock()
			bleOwner.setup = take
			bleOwner.mu.Unlock()
			applyBleConfig(scanner, bridge)
		},
		Offer: func() *wifisetup.Offer {
			o := wifisetup.NewOffer(wifisetup.OfferConfig{
				Name:     name,
				Info:     []string{"EchoMuse", version, hardware},
				Identify: s.Identify,
				Join:     wifi.Join,
				// The HA iOS app pairs when refused (15LE, 2026-12-26).
				Encryption: wifisetup.EncryptRequire,
			})
			o.Peripheral.OwnAddr = bluetooth.StaticRandomAddr(deviceID)
			return o
		},
		Serve: func(ctx context.Context, o *wifisetup.Offer) error { return o.Run(ctx, o.Peripheral.RunHCI) },
	}
}

// setupRing is one frame of the ring while setup is offered: a slow blue pulse
// until the button is pressed, then two blue lights going round. nil when the
// link's own ring should show.
func setupRing(r wifisetup.Ring, start time.Time) []led.Led {
	switch r {
	case wifisetup.RingWaiting:
		br := 0.04 + 0.5*(0.5+0.5*math.Sin(2*math.Pi*pulsePhase(start, 4*time.Second)))
		return allLEDs(0, uint8(60*br), uint8(255*br))
	case wifisetup.RingOpen:
		leds := allLEDs(0, 2, 8)
		at := int(pulsePhase(start, 1200*time.Millisecond) * float64(len(leds)))
		for _, i := range []int{at, at + len(leds)/2} {
			leds[i%len(leds)] = led.Led{ID: i % len(leds), G: 40, B: 170}
		}
		return leds
	}
	return nil
}
