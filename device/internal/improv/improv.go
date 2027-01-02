// Package improv is the device side of Improv Wi-Fi over Bluetooth LE
// (improv-wifi.com/ble, revision 2.4): the frames, and what each one means in
// each state. It has no radio and no WiFi in it. The caller carries bytes in
// and out, does the joining, and calls every method from one goroutine.
//
// The protocol is cleartext: anyone in range can read the passphrase as it is
// sent. That is the standard's own limit, not something this package hides.
package improv

import (
	"errors"
	"time"
)

// State is the Current State characteristic.
type State byte

const (
	AuthorizationRequired State = 0x01 // waiting for someone at the Echo
	Authorized            State = 0x02 // will take a network
	Provisioning          State = 0x03 // joining the one it was sent
	Provisioned           State = 0x04 // on it
)

// Code is the Error State characteristic.
type Code byte

const (
	NoError          Code = 0x00
	InvalidPacket    Code = 0x01
	UnknownCommand   Code = 0x02
	UnableToConnect  Code = 0x03
	NotAuthorized    Code = 0x04
	UnknownErrorCode Code = 0xFF
)

// RPC commands this device serves.
const (
	cmdWiFi     = 0x01
	cmdIdentify = 0x02
	cmdInfo     = 0x03
)

// Capabilities bits.
const (
	capIdentify = 1 << 0
	capInfo     = 1 << 1
)

const (
	frameOverhead = 3 // command, length, checksum

	// authFor is how long a press lets a client in: the spec's suggestion.
	authFor = time.Minute

	// frameWait is how long an unfinished frame waits for its next piece, so
	// one abandoned half way cannot spoil the frame after it.
	frameWait = 5 * time.Second
)

var errFrame = errors.New("improv: malformed frame")

func checksum(b []byte) byte {
	var s byte
	for _, c := range b {
		s += c
	}
	return s
}

// parseWiFi splits the data of a Send Wi-Fi settings command. The two strings
// must account for every byte.
func parseWiFi(data []byte) (ssid, pass string, err error) {
	var out [2]string
	for i := range out {
		if len(data) < 1 || len(data) < 1+int(data[0]) {
			return "", "", errFrame
		}
		n := int(data[0])
		out[i], data = string(data[1:1+n]), data[1+n:]
	}
	if len(data) != 0 {
		return "", "", errFrame
	}
	return out[0], out[1], nil
}

// encodeResult builds an RPC Result: a list of strings, which may be empty.
func encodeResult(cmd byte, list []string) ([]byte, error) {
	out := []byte{cmd, 0}
	for _, s := range list {
		if len(s) > 255 {
			return nil, errFrame
		}
		out = append(append(out, byte(len(s))), s...)
	}
	if len(out)-2 > 255 {
		return nil, errFrame
	}
	out[1] = byte(len(out) - 2)
	return append(out, checksum(out)), nil
}

// Service is one offer of Improv.
type Service struct {
	// Info answers Device Info: firmware name, version, hardware, device name.
	// Empty turns the command off.
	Info []string
	// Identify makes the Echo show itself. Nil turns the command off.
	Identify func()
	// Join starts joining a network and must not block; its outcome comes back
	// through Joined.
	Join func(ssid, pass string)
	// Changed is told which value changed, to notify or advertise it.
	Changed func(What)

	state     State
	code      Code
	result    []byte
	buf       []byte
	bufAt     time.Time
	authUntil time.Time
	gone      bool // the client left while its network was being joined
}

// What names a value a client can see.
type What int

const (
	StateChanged What = iota
	ErrorChanged
	ResultChanged
)

// Start puts the service in its first state: a press is always needed.
func (s *Service) Start() { s.state = AuthorizationRequired }

func (s *Service) State() State   { return s.state }
func (s *Service) Error() Code    { return s.code }
func (s *Service) Result() []byte { return s.result }

// Capabilities is the Capabilities characteristic.
func (s *Service) Capabilities() byte {
	var c byte
	if s.Identify != nil {
		c |= capIdentify
	}
	if len(s.Info) > 0 {
		c |= capInfo
	}
	return c
}

// ServiceData is what goes in the advertisement under UUID 0x4677.
func (s *Service) ServiceData() []byte {
	return []byte{byte(s.state), s.Capabilities(), 0, 0, 0, 0}
}

func (s *Service) tell(w What) {
	if s.Changed != nil {
		s.Changed(w)
	}
}

func (s *Service) setState(st State) {
	if s.state != st {
		s.state = st
		s.tell(StateChanged)
	}
}

// fail reports an error, and always says so: the same mistake made twice is
// two answers.
func (s *Service) fail(c Code) {
	s.code = c
	s.tell(ErrorChanged)
}

// Authorize is the press on the Echo.
func (s *Service) Authorize(now time.Time) {
	if s.state == AuthorizationRequired || s.state == Authorized {
		s.authUntil = now.Add(authFor)
		s.setState(Authorized)
	}
}

// Tick runs the timeouts: call it about once a second.
func (s *Service) Tick(now time.Time) {
	if s.state == Authorized && !now.Before(s.authUntil) {
		s.setState(AuthorizationRequired)
	}
	if len(s.buf) > 0 && now.Sub(s.bufAt) >= frameWait {
		s.buf = nil
		s.fail(InvalidPacket)
	}
}

// Disconnected forgets what one client left behind. The authorization goes
// too: a press lets in whoever is connected, not whoever comes next.
func (s *Service) Disconnected() {
	s.buf, s.result, s.code = nil, nil, NoError
	switch s.state {
	case Authorized:
		s.setState(AuthorizationRequired)
	case Provisioning:
		// The join goes on: joining WiFi can itself cost the link, and the
		// client reads how it went when it comes back.
		s.gone = true
	}
}

// Write takes one write to the RPC Command characteristic. A frame may arrive
// over several.
func (s *Service) Write(now time.Time, b []byte) {
	if len(b) == 0 {
		return
	}
	s.buf, s.bufAt = append(s.buf, b...), now
	if len(s.buf) < 2 {
		return
	}
	want := frameOverhead + int(s.buf[1])
	if len(s.buf) < want {
		return
	}
	frame := s.buf
	s.buf = nil
	if len(frame) != want || checksum(frame[:want-1]) != frame[want-1] {
		s.fail(InvalidPacket)
		return
	}
	s.command(now, frame[0], frame[2:want-1])
}

func (s *Service) command(now time.Time, cmd byte, data []byte) {
	if s.code != NoError {
		s.fail(NoError)
	}
	switch {
	case cmd == cmdWiFi:
		ssid, pass, err := parseWiFi(data)
		if err != nil {
			s.fail(InvalidPacket)
			return
		}
		// The deadline counts even if no tick has noticed it yet.
		if s.state != Authorized || !now.Before(s.authUntil) {
			s.fail(NotAuthorized)
			return
		}
		s.gone = false
		s.setState(Provisioning)
		s.Join(ssid, pass)
	case cmd == cmdIdentify && s.Identify != nil:
		if len(data) != 0 {
			s.fail(InvalidPacket)
			return
		}
		if s.state == AuthorizationRequired || s.state == Authorized {
			s.Identify()
		}
	case cmd == cmdInfo && len(s.Info) > 0:
		if len(data) != 0 {
			s.fail(InvalidPacket)
			return
		}
		s.answer(cmdInfo, s.Info)
	default:
		s.fail(UnknownCommand)
	}
}

func (s *Service) answer(cmd byte, list []string) {
	r, err := encodeResult(cmd, list)
	if err != nil {
		s.fail(UnknownErrorCode)
		return
	}
	s.result = r
	s.tell(ResultChanged)
}

// Joined is the outcome of Join. A failure leaves the client authorized, with
// the minute started over, so a mistyped passphrase needs no second press.
func (s *Service) Joined(now time.Time, ok bool, url string) {
	if s.state != Provisioning {
		return
	}
	if !ok {
		// The error first: the HA iOS app sends its network again the moment
		// it reads Authorized, so the other order costs a second try.
		s.fail(UnableToConnect)
		if s.gone {
			s.setState(AuthorizationRequired)
		} else {
			s.authUntil = now.Add(authFor)
			s.setState(Authorized)
		}
		return
	}
	s.setState(Provisioned)
	var list []string
	if url != "" {
		list = []string{url}
	}
	s.answer(cmdWiFi, list)
}
