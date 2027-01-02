package bluetooth

import (
	"bytes"
	"testing"
)

// The server is walked with this package's own client, which was proven
// against real peripherals (#656); an independent stack is tools/ble_probe's.
type directRequester struct{ s *ATTServer }

func (d directRequester) Request(req []byte) ([]byte, error) { return d.s.Handle(req), nil }

func testServer() (*ATTServer, *ServerChar, *[][]byte) {
	var wrote [][]byte
	long := bytes.Repeat([]byte("v"), 300)
	u := func(b byte) UUID { return UUID128([16]byte{15: b}) }
	c := &ServerChar{UUID: u(1), Props: PropRead | PropNotify | PropWrite,
		Read: func() []byte { return long }, Write: func(b []byte) byte { wrote = append(wrote, b); return 0 }}
	s := NewATTServer([]ServerService{
		{UUID: UUID16(0x1800), Chars: []*ServerChar{{UUID: UUID16(0x2A00), Props: PropRead, Read: func() []byte { return []byte("n") }}}},
		{UUID: UUID16(0x1801)},
		{UUID: u(0), Chars: []*ServerChar{c, {UUID: u(2), Props: PropWrite, Write: func([]byte) byte { return 0 }}}},
	})
	return s, c, &wrote
}

func TestOurOwnClientCanWalkTheServer(t *testing.T) {
	for _, mtu := range []uint16{23, 185, 517} {
		s, c, _ := testServer()
		s.Handle(encodeMTUReq(mtu))
		got, err := DiscoverServices(directRequester{s})
		if err != nil || len(got) != 3 {
			t.Fatalf("mtu %d: %v, %d services", mtu, err, len(got))
		}
		ch := got[2].Characteristics
		if len(ch) != 2 || ch[0].ValueHandle != c.value || len(ch[0].Descriptors) != 1 || ch[0].Descriptors[0].Handle != c.cccd {
			t.Fatalf("mtu %d: %+v", mtu, ch)
		}
	}
}

func TestErrorsTheSpecNames(t *testing.T) {
	for name, c := range map[string]struct {
		req  []byte
		code byte
	}{
		"handle zero":             {[]byte{0x0A, 0, 0}, 0x01},
		"handle past the end":     {[]byte{0x0A, 99, 0}, 0x01},
		"read of a write-only":    {[]byte{0x0A, 10, 0}, 0x02},
		"write of a read-only":    {[]byte{0x12, 3, 0, 1}, 0x03},
		"read cut short":          {[]byte{0x0A, 1}, 0x04},
		"offset past the value":   {[]byte{0x0C, 3, 0, 2, 0}, 0x07},
		"range backwards":         {[]byte{0x04, 5, 0, 2, 0}, 0x01},
		"range from zero":         {[]byte{0x04, 0, 0, 2, 0}, 0x01},
		"nothing in range":        {[]byte{0x04, 99, 0, 255, 255}, 0x0A},
		"group of the wrong type": {[]byte{0x10, 1, 0, 255, 255, 0x03, 0x28}, 0x10},
		"read multiple":           {[]byte{0x0E, 1, 0, 2, 0}, 0x06},
		"cccd of one byte":        {[]byte{0x12, 8, 0, 1}, 0x0D},
	} {
		s, _, _ := testServer()
		r := s.Handle(c.req)
		if len(r) != 5 || r[0] != 0x01 || r[1] != c.req[0] || r[4] != c.code {
			t.Errorf("%s: % x, want code %02x", name, r, c.code)
		}
	}
	s, _, _ := testServer()
	for _, quiet := range [][]byte{nil, {0x52, 8, 0, 1}, {0x1E}, {0x0B, 1}, {0xD2, 1, 0}} {
		if r := s.Handle(quiet); r != nil {
			t.Errorf("% x was answered with % x", quiet, r)
		}
	}
}

func TestLongReadIsWhole(t *testing.T) {
	s, c, _ := testServer()
	var got []byte
	for {
		r := s.Handle(encodeReadBlobReq(c.value, uint16(len(got))))
		if len(r) == 0 || r[0] != attOpReadBlobRsp {
			t.Fatalf("% x", r)
		}
		got = append(got, r[1:]...)
		if len(r) < attDefaultMTU {
			break
		}
	}
	if !bytes.Equal(got, c.Read()) {
		t.Fatalf("read %d bytes", len(got))
	}
}

func prepare(h uint16, off int, v []byte) []byte {
	return append([]byte{attOpPrepareReq, byte(h), byte(h >> 8), byte(off), byte(off >> 8)}, v...)
}

func TestLongWrite(t *testing.T) {
	s, c, wrote := testServer()
	pass := bytes.Repeat([]byte("p"), 100)
	for off := 0; off < len(pass); off += 18 {
		req := prepare(c.value, off, pass[off:min(off+18, len(pass))])
		if r := s.Handle(req); len(r) == 0 || r[0] != attOpPrepareRsp || !bytes.Equal(r[1:], req[1:]) {
			t.Fatalf("prepare: % x", r)
		}
	}
	if len(*wrote) != 0 {
		t.Fatal("written before Execute")
	}
	if r := s.Handle([]byte{attOpExecuteReq, 1}); !bytes.Equal(r, []byte{attOpExecuteRsp}) {
		t.Fatalf("execute: % x", r)
	}
	if len(*wrote) != 1 || !bytes.Equal((*wrote)[0], pass) {
		t.Fatalf("wrote %q", *wrote)
	}
	// Cancelled, and a gap: neither writes, and the queue is empty after.
	s.Handle(prepare(c.value, 0, []byte("x")))
	s.Handle([]byte{attOpExecuteReq, 0})
	s.Handle(prepare(c.value, 4, []byte("x")))
	if r := s.Handle([]byte{attOpExecuteReq, 1}); r[0] != attOpError || r[4] != attErrInvalidOffset {
		t.Fatalf("gap: % x", r)
	}
	if len(*wrote) != 1 || len(s.prepared) != 0 {
		t.Fatal("a refused queue was written or kept")
	}
}

func TestPreparedWritesAreBounded(t *testing.T) {
	for _, v := range [][]byte{nil, bytes.Repeat([]byte("x"), 18)} {
		s, c, _ := testServer()
		full := false
		for i := 0; i < 5000 && !full; i++ {
			r := s.Handle(prepare(c.value, 0, v))
			full = r[0] == attOpError && r[4] == attErrPrepQueueFull
		}
		if !full {
			t.Fatalf("no limit on %d-byte pieces", len(v))
		}
	}
}

func TestNotifyOnlyToASubscriber(t *testing.T) {
	s, c, _ := testServer()
	if s.Notify(c) != nil {
		t.Fatal("notified nobody")
	}
	s.Handle(encodeWriteReq(c.cccd, []byte{1, 0}))
	if n := s.Notify(c); len(n) != attDefaultMTU || n[0] != attOpNotification {
		t.Fatalf("%d bytes", len(n))
	}
	s.Reset()
	if s.Notify(c) != nil {
		t.Fatal("the next client inherited the subscription")
	}
}

func FuzzATTServer(f *testing.F) {
	f.Add([]byte{0x08, 1, 0, 255, 255, 3, 0x28})
	f.Add([]byte{0x06, 1, 0, 255, 255, 0, 0x28, 0, 0x18})
	f.Fuzz(func(t *testing.T, req []byte) {
		s, _, _ := testServer()
		for i := 0; i < 3; i++ {
			if r := s.Handle(req); len(r) > max(s.mtu, len(req)) {
				t.Fatalf("% x answered with %d bytes at MTU %d", req, len(r), s.mtu)
			}
		}
	})
}

func TestConnParamRequestIsWithinApplesLimits(t *testing.T) {
	b := connParamRequest(7)
	u := func(i int) int { return int(b[i]) | int(b[i+1])<<8 }
	if len(b) != 12 || b[0] != 0x12 || b[1] != 7 || u(2) != 8 {
		t.Fatalf("% x", b)
	}
	lo, hi, latency, timeout := u(4)*5/4, u(6)*5/4, u(8), u(10)*10
	if lo%15 != 0 || lo < 15 || hi < lo+15 || latency > 30 || timeout < 2000 || timeout > 6000 || hi*(latency+1)*3 >= timeout {
		t.Fatalf("interval %d-%dms latency %d timeout %dms", lo, hi, latency, timeout)
	}
}
