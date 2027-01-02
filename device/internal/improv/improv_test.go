package improv

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func frame(cmd byte, data ...byte) []byte {
	f := append([]byte{cmd, byte(len(data))}, data...)
	return append(f, checksum(f))
}

func wifiFrame(ssid, pass string) []byte {
	d := append([]byte{byte(len(ssid))}, ssid...)
	return frame(cmdWiFi, append(append(d, byte(len(pass))), pass...)...)
}

type rig struct {
	*Service
	joins []string
	seen  []What
	ident int
}

func newRig() *rig {
	r := &rig{Service: &Service{Info: []string{"a", "b", "c", "d"}}}
	r.Identify = func() { r.ident++ }
	r.Join = func(s, p string) { r.joins = append(r.joins, s+"|"+p) }
	r.Changed = func(w What) { r.seen = append(r.seen, w) }
	r.Start()
	return r
}

func TestTheSpecsOwnExample(t *testing.T) {
	f := wifiFrame("MyWirelessAP", "mysecurepassword")
	if !bytes.Equal(f[:3], []byte{0x01, 0x1E, 0x0C}) || f[15] != 0x10 {
		t.Fatalf("frame does not match the spec's example: % x", f)
	}
	r := newRig()
	r.Authorize(t0)
	r.Write(t0, f)
	if len(r.joins) != 1 || r.joins[0] != "MyWirelessAP|mysecurepassword" || r.State() != Provisioning {
		t.Fatalf("joins %q state %d", r.joins, r.State())
	}
}

func TestAFrameInEverySplit(t *testing.T) {
	f := wifiFrame(strings.Repeat("s", 32), strings.Repeat("p", 64))
	for n := 1; n <= len(f); n++ {
		r := newRig()
		r.Authorize(t0)
		for b := f; len(b) > 0; b = b[min(n, len(b)):] {
			r.Write(t0, b[:min(n, len(b))])
		}
		if len(r.joins) != 1 {
			t.Fatalf("pieces of %d: joins %q error %d", n, r.joins, r.Error())
		}
	}
}

func TestNoNetworkWithoutAPress(t *testing.T) {
	r := newRig()
	r.Write(t0, wifiFrame("net", "password"))
	if len(r.joins) != 0 || r.Error() != NotAuthorized {
		t.Fatalf("joins %q error %d", r.joins, r.Error())
	}
	// Expired, with no tick having noticed.
	r.Authorize(t0)
	r.Write(t0.Add(authFor), wifiFrame("net", "password"))
	if len(r.joins) != 0 {
		t.Fatal("joined on an expired press")
	}
	// A press lets in whoever is there, not the next client.
	r = newRig()
	r.Authorize(t0)
	r.Disconnected()
	r.Write(t0, wifiFrame("net", "password"))
	if len(r.joins) != 0 {
		t.Fatal("the next client inherited the press")
	}
}

func TestAuthorizationExpiresAndIsAdvertised(t *testing.T) {
	r := newRig()
	r.Authorize(t0)
	if d := r.ServiceData(); !bytes.Equal(d, []byte{2, 3, 0, 0, 0, 0}) {
		t.Fatalf("service data % x", d)
	}
	r.Tick(t0.Add(authFor - 1))
	if r.State() != Authorized {
		t.Fatal("expired early")
	}
	r.Tick(t0.Add(authFor))
	if r.State() != AuthorizationRequired || r.ServiceData()[0] != 1 {
		t.Fatal("did not expire")
	}
}

func TestAFailedJoinNeedsNoSecondPress(t *testing.T) {
	r := newRig()
	r.Authorize(t0)
	r.Write(t0, wifiFrame("net", "wrongpass"))
	late := t0.Add(5 * time.Minute)
	r.Tick(late) // joining outlasts the minute
	if r.State() != Provisioning {
		t.Fatal("the timeout cut a join short")
	}
	r.seen = nil
	r.Joined(late, false, "")
	if len(r.seen) != 2 || r.seen[0] != ErrorChanged {
		t.Fatalf("told the client %v; the error has to come first", r.seen)
	}
	if r.State() != Authorized || r.Error() != UnableToConnect {
		t.Fatalf("state %d error %d", r.State(), r.Error())
	}
	r.Write(late.Add(time.Second), wifiFrame("net", "rightpass"))
	if len(r.joins) != 2 || r.Error() != NoError {
		t.Fatalf("joins %q error %d", r.joins, r.Error())
	}
	r.Joined(late, true, "")
	if r.State() != Provisioned || !bytes.Equal(r.Result(), []byte{1, 0, 1}) {
		t.Fatalf("state %d result % x", r.State(), r.Result())
	}
}

func TestBadFrames(t *testing.T) {
	bad := frame(cmdInfo)
	bad[2]++
	for name, c := range map[string]struct {
		b    []byte
		want Code
	}{
		"checksum":           {bad, InvalidPacket},
		"trailing byte":      {append(frame(cmdInfo), 0), InvalidPacket},
		"unknown command":    {frame(0x7F), UnknownCommand},
		"scan, not offered":  {frame(0x04), UnknownCommand},
		"info with data":     {frame(cmdInfo, 1), InvalidPacket},
		"wifi, no data":      {frame(cmdWiFi), InvalidPacket},
		"wifi, ssid too far": {frame(cmdWiFi, 9, 'a'), InvalidPacket},
		"wifi, no password":  {frame(cmdWiFi, 1, 'a'), InvalidPacket},
		"wifi, left over":    {frame(cmdWiFi, 1, 'a', 0, 7), InvalidPacket},
	} {
		r := newRig()
		r.Authorize(t0)
		r.Write(t0, c.b)
		if r.Error() != c.want || len(r.joins) != 0 {
			t.Errorf("%s: error %d, want %d; joins %q", name, r.Error(), c.want, r.joins)
		}
		// Whatever it was, the next good frame is read.
		r.Write(t0, frame(cmdInfo))
		if r.Error() != NoError || len(r.Result()) == 0 {
			t.Errorf("%s: poisoned the frame after it", name)
		}
	}
}

func TestAnAbandonedFrameIsDropped(t *testing.T) {
	r := newRig()
	r.Write(t0, []byte{cmdInfo})
	r.Tick(t0.Add(frameWait))
	if r.Error() != InvalidPacket {
		t.Fatal("not reported")
	}
	r.Write(t0.Add(frameWait), frame(cmdInfo))
	if want := []byte{3, 8, 1, 'a', 1, 'b', 1, 'c', 1, 'd'}; !bytes.Equal(r.Result(), append(want, checksum(want))) {
		t.Fatalf("result % x", r.Result())
	}
}

func TestIdentifyNeedsNoPress(t *testing.T) {
	r := newRig()
	r.Write(t0, frame(cmdIdentify))
	if r.ident != 1 {
		t.Fatal("did not identify")
	}
	r.Service.Identify = nil
	r.Write(t0, frame(cmdIdentify))
	if r.Error() != UnknownCommand || r.Capabilities() != capInfo {
		t.Fatal("offered identify with nothing behind it")
	}
}

func TestResultLimits(t *testing.T) {
	if _, err := encodeResult(1, []string{strings.Repeat("x", 254)}); err != nil {
		t.Fatal(err)
	}
	if _, err := encodeResult(1, []string{strings.Repeat("x", 255)}); err == nil {
		t.Fatal("256 bytes of data fitted in a one-byte length")
	}
}

// Seen on an iPhone, 2026-12-25: the link dropped as the network arrived, and
// the phone came back two minutes later to read the outcome.
func TestTheOutcomeOutlivesADroppedLink(t *testing.T) {
	for _, ok := range []bool{true, false} {
		r := newRig()
		r.Authorize(t0)
		r.Write(t0, wifiFrame("net", "password"))
		r.Disconnected()
		r.Joined(t0, ok, "")
		if ok && r.State() != Provisioned {
			t.Fatalf("state %d", r.State())
		}
		if !ok && (r.State() != AuthorizationRequired || r.Error() != UnableToConnect) {
			t.Fatalf("a failed join left state %d error %d open to the next client", r.State(), r.Error())
		}
	}
}
