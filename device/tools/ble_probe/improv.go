package main

import (
	"context"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bluetooth"
	"github.com/wilbowes/EchoMuse/internal/wifi"
	"github.com/wilbowes/EchoMuse/internal/wifisetup"
)

// runImprov offers the firmware's own WiFi setup (internal/wifisetup) so a
// phone can be tried against it, with the joining left out: a network sent to
// it is checked, and answered after three seconds with success, or with
// "unable to connect" when it is named "fail". The passphrase is never
// printed, only its length.
func runImprov(seconds, press int, name, hci string, public bool, vendor string, encrypt int) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	o := wifisetup.NewOffer(wifisetup.OfferConfig{
		Name:       name,
		Encryption: wifisetup.Encryption(encrypt),
		Info:       []string{"EchoMuse", "bench", "Echo Dot"},
		Identify:   func() { log.Print("identify: the ring would flash now") },
		Join: func(ssid []byte, pass string) error {
			log.Printf("network received: %q, passphrase of %d characters", ssid, len(pass))
			time.Sleep(3 * time.Second)
			if string(ssid) == "fail" {
				return errors.New("asked to fail")
			}
			return wifi.Validate(ssid, pass)
		},
	})
	p := o.Peripheral
	if !public {
		p.OwnAddr = bluetooth.StaticRandomAddr("ble_probe improv " + name)
	}
	for _, v := range strings.Split(vendor, ",") {
		op, params, ok := strings.Cut(v, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(op, 16, 16)
		b, err2 := hex.DecodeString(params)
		if err != nil || err2 != nil {
			log.Fatalf("-vendor %q: want opcode:params in hex", v)
		}
		p.Init = append(p.Init, bluetooth.HCICommand{Opcode: uint16(n), Params: b})
	}
	p.OnRSSI = func(dBm int) { log.Printf("signal %d dBm", dBm) }
	onConnect := p.OnConnect
	p.OnConnect = func() {
		onConnect()
		time.AfterFunc(time.Duration(press)*time.Second, func() {
			log.Print("(the action button counts as pressed)")
			o.Press()
		})
	}

	log.Printf("offering Improv as %q for %ds, public address %v", name, seconds, public)
	serve := p.RunHCI
	if hci != "" {
		serve = func(ctx context.Context) error {
			c, err := net.Dial("tcp", hci)
			if err != nil {
				return err
			}
			return p.Run(ctx, c)
		}
	}
	if err := o.Run(ctx, serve); err != nil {
		log.Fatal(err)
	}
}
