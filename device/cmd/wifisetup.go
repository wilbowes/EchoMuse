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

// actionButtonDeg is where the action button is, clockwise from 12 o'clock:
// the right-hand one of the four (docs/images/ring/buttons.svg).
const actionButtonDeg = 90

// setupRing is one frame of the ring while setup is offered: a slow blue pulse
// until a phone connects, then the LEDs by the action button pulsing on a dim
// ring until it is pressed, then two blue lights going round. nil when the
// link's own ring should show. led0 is the board's RingLED0.
func setupRing(r wifisetup.Ring, start time.Time, led0 float64) []led.Led {
	switch r {
	case wifisetup.RingWaiting:
		br := 0.04 + 0.5*(0.5+0.5*math.Sin(2*math.Pi*pulsePhase(start, 4*time.Second)))
		return allLEDs(0, uint8(60*br), uint8(255*br))
	case wifisetup.RingPress:
		leds := allLEDs(0, 2, 8)
		br := 0.15 + 0.85*(0.5+0.5*math.Sin(2*math.Pi*pulsePhase(start, 1500*time.Millisecond)))
		for i := range leds {
			// Two LEDs where the button is between them, three where it is not.
			off := math.Remainder(led0+30*float64(i)-actionButtonDeg, 360)
			if math.Abs(off) <= 30 {
				leds[i] = led.Led{ID: i, G: uint8(90 * br), B: uint8(255 * br)}
			}
		}
		return leds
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
