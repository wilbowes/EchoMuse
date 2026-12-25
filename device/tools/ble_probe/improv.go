package main

import (
	"context"
	"encoding/hex"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bluetooth"
	"github.com/wilbowes/EchoMuse/internal/improv"
	"github.com/wilbowes/EchoMuse/internal/wifi"
)

func improvUUID(last string) bluetooth.UUID {
	b, err := hex.DecodeString(strings.ReplaceAll("00467768-6228-2272-4663-2774782680"+last, "-", ""))
	if err != nil {
		log.Fatal(err)
	}
	return bluetooth.UUID128([16]byte(b))
}

// runImprov offers Improv so a phone can be tried against it. It joins
// nothing and changes nothing: a network sent to it is checked, and answered
// after three seconds with success, or with "unable to connect" when it is
// named "fail". The passphrase is never printed, only its length.
func runImprov(seconds, press int, name, hci string, public bool, vendor string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()

	var p *bluetooth.Peripheral
	later := func(d time.Duration, f func()) { time.AfterFunc(d, func() { p.Do(f) }) }

	svc := &improv.Service{
		Info:     []string{"EchoMuse", "bench", "Echo Dot", name},
		Identify: func() { log.Print("identify: the ring would flash now") },
	}
	svc.Join = func(ssid, pass string) {
		log.Printf("network received: %q, passphrase of %d characters", ssid, len(pass))
		err := wifi.Validate([]byte(ssid), pass)
		if err != nil {
			log.Printf("refused: %v", err)
		}
		ok := err == nil && ssid != "fail"
		later(3*time.Second, func() { svc.Joined(time.Now(), ok, "") })
	}

	read := func(f func() byte) func() []byte { return func() []byte { return []byte{f()} } }
	state := &bluetooth.ServerChar{UUID: improvUUID("01"), Props: bluetooth.PropRead | bluetooth.PropNotify,
		Read: read(func() byte { return byte(svc.State()) })}
	fault := &bluetooth.ServerChar{UUID: improvUUID("02"), Props: bluetooth.PropRead | bluetooth.PropNotify,
		Read: read(func() byte { return byte(svc.Error()) })}
	command := &bluetooth.ServerChar{UUID: improvUUID("03"), Props: bluetooth.PropWrite,
		Write: func(b []byte) byte { svc.Write(time.Now(), b); return 0 }}
	result := &bluetooth.ServerChar{UUID: improvUUID("04"), Props: bluetooth.PropRead | bluetooth.PropNotify,
		Read: svc.Result}
	caps := &bluetooth.ServerChar{UUID: improvUUID("05"), Props: bluetooth.PropRead, Read: read(svc.Capabilities)}

	service := improvUUID("00")
	p = bluetooth.NewPeripheral(bluetooth.NewATTServer([]bluetooth.ServerService{
		{UUID: bluetooth.UUID16(0x1800), Chars: []*bluetooth.ServerChar{
			{UUID: bluetooth.UUID16(0x2A00), Props: bluetooth.PropRead, Read: func() []byte { return []byte(name) }},
			{UUID: bluetooth.UUID16(0x2A01), Props: bluetooth.PropRead, Read: func() []byte { return []byte{0, 0} }},
		}},
		{UUID: bluetooth.UUID16(0x1801)},
		{UUID: service, Chars: []*bluetooth.ServerChar{state, fault, command, result, caps}},
	}))
	p.Logf = log.Printf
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
	p.Advert = func() (adv, scanRsp []byte) {
		// The spec wants the service and its data in one advertisement, not
		// the scan response. With the flags that is all 31 bytes.
		adv = append(adv, bluetooth.AdvStructure(0x01, []byte{0x06})...)
		adv = append(adv, bluetooth.AdvStructure(0x07, service)...)
		adv = append(adv, bluetooth.AdvStructure(0x16, append([]byte{0x77, 0x46}, svc.ServiceData()...))...)
		n := name
		if len(n) > 29 {
			n = n[:29]
		}
		return adv, bluetooth.AdvStructure(0x09, []byte(n))
	}
	svc.Changed = func(w improv.What) {
		switch w {
		case improv.StateChanged:
			log.Printf("state 0x%02x", svc.State())
			p.Refresh()
			p.Notify(state)
		case improv.ErrorChanged:
			log.Printf("error 0x%02x", svc.Error())
			p.Notify(fault)
		case improv.ResultChanged:
			p.Notify(result)
		}
	}
	p.OnTick = svc.Tick
	p.OnRSSI = func(dBm int) { log.Printf("signal %d dBm", dBm) }
	session := 0
	p.OnConnect = func() {
		session++
		mine := session
		later(time.Duration(press)*time.Second, func() {
			if session != mine || svc.State() != improv.AuthorizationRequired {
				return // that client has gone
			}
			log.Print("(the action button counts as pressed)")
			svc.Authorize(time.Now())
		})
	}
	p.OnDisconnect = func(byte) {
		session++
		svc.Disconnected()
		if svc.State() == improv.Provisioned {
			log.Print("done: a network was accepted")
			cancel()
		}
	}
	svc.Start()

	log.Printf("offering Improv as %q for %ds, public address %v", name, seconds, public)
	var err error
	if hci != "" {
		var c net.Conn
		if c, err = net.Dial("tcp", hci); err == nil {
			err = p.Run(ctx, c)
		}
	} else {
		err = p.RunHCI(ctx)
	}
	if err != nil {
		log.Fatal(err)
	}
}
