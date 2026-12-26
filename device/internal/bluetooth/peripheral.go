package bluetooth

// The Echo as a Bluetooth peripheral: it advertises, one client connects, and
// an ATTServer answers it. One goroutine owns the session; anything from
// outside reaches it through Do.
//
// A client that pairs gets an encrypted link (smp.go). AskEncryption has the
// Echo suggest it, and ServerChar.Encrypted insists.

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

const (
	opLESetAdvParams  = 0x08<<10 | 0x0006
	opLESetAdvData    = 0x08<<10 | 0x0008
	opLESetScanRsp    = 0x08<<10 | 0x0009
	opLESetAdvEnable  = 0x08<<10 | 0x000A
	advMax            = 31
	advIntervalUnits  = 160 // 100ms
	peripheralOutMax  = 64
	peripheralTickInt = 250 * time.Millisecond

	opReadRSSI       = 0x05<<10 | 0x0005
	opLELTKReply     = 0x08<<10 | 0x001A
	opLELTKNoKey     = 0x08<<10 | 0x001B
	evtEncChange     = 0x08
	leSubeventLTKReq = 0x05

	// What the Echo asks a client for once a link works. An iPhone picks a
	// 720ms supervision timeout, which one busy moment on the shared antenna
	// can outlast. These are inside Apple's limits for accessories (interval
	// a multiple of 15ms, 15ms apart, timeout 2-6s), or iOS refuses them.
	peripheralIntervalMin = 24  // 30ms, in 1.25ms units
	peripheralIntervalMax = 36  // 45ms
	peripheralTimeout     = 600 // 6s, in 10ms units
)

// connParamRequest is L2CAP's Connection Parameter Update Request (Vol 3 Part
// A 4.20), the only way a 4.0 peripheral can ask.
func connParamRequest(id byte) []byte {
	b := []byte{0x12, id, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint16(b[4:6], peripheralIntervalMin)
	binary.LittleEndian.PutUint16(b[6:8], peripheralIntervalMax)
	binary.LittleEndian.PutUint16(b[10:12], peripheralTimeout)
	return b
}

// HCICommand is one command for the chip.
type HCICommand struct {
	Opcode uint16
	Params []byte
}

// Peripheral is one advertising session.
type Peripheral struct {
	Server *ATTServer
	// Advert returns the advertisement and the scan response, 31 bytes each
	// at most. It is asked again whenever the Echo is about to advertise and
	// after Refresh.
	Advert func() (adv, scanRsp []byte)
	// OwnAddr is a random static address, or empty for the chip's own.
	OwnAddr []byte
	// Init is sent after the reset, before anything else.
	Init      []HCICommand
	OnConnect func()
	// AskEncryption sends a Security Request as soon as a link works.
	AskEncryption bool
	OnDisconnect  func(reason byte)
	OnTick        func(time.Time)
	Logf          func(format string, args ...any)
	// OnRSSI, when set, is told the link's signal about once a second.
	OnRSSI func(dBm int)

	calls chan func()

	h       *hciHost
	handle  uint16
	up      bool
	advOn   bool
	stale   bool // the advertisement no longer says what Advert would
	credits int
	unacked int
	heard   int // PDUs from this client
	own     smpAddr
	smp     smpResponder
	aclLen  int
	out     [][]byte
}

// NewPeripheral builds a session around a server.
func NewPeripheral(s *ATTServer) *Peripheral {
	return &Peripheral{Server: s, calls: make(chan func(), 16), Logf: func(string, ...any) {}}
}

// Do runs f on the session's goroutine, soon.
func (p *Peripheral) Do(f func()) { p.calls <- f }

// Refresh asks for the advertisement to be built again. Session goroutine.
func (p *Peripheral) Refresh() { p.stale = true }

// Drop ends the client's link; OnDisconnect follows. Session goroutine.
func (p *Peripheral) Drop() {
	if p.up {
		p.Logf("letting go of an idle client")
		_, _ = p.h.Cmd(opDisconnect, []byte{byte(p.handle), byte(p.handle >> 8), 0x13})
	}
}

// Notify sends c's value to a client that subscribed. Session goroutine.
func (p *Peripheral) Notify(c *ServerChar) {
	if !p.up {
		return
	}
	if pdu := p.Server.Notify(c); pdu != nil {
		p.queue(cidATT, pdu)
	}
}

// AdvStructure is one length-type-value entry of an advertisement.
func AdvStructure(typ byte, data []byte) []byte {
	return append([]byte{byte(len(data) + 1), typ}, data...)
}

// RunHCI opens the chip and serves until ctx ends. Nothing else may own it.
func (p *Peripheral) RunHCI(ctx context.Context) error {
	ensureBluedroidDisabled()
	f, err := openHCI()
	if err != nil {
		return fmt.Errorf("open %s: %w", devPath(), err)
	}
	return p.Run(ctx, f)
}

// Run serves over rw, which it closes.
func (p *Peripheral) Run(ctx context.Context, rw io.ReadWriteCloser) error {
	defer rw.Close()
	h := newHCIHost(rw)
	p.h, p.up, p.advOn, p.out, p.unacked = h, false, false, nil, 0
	if _, err := h.Cmd(opReset, nil); err != nil {
		return err
	}
	for _, c := range p.Init {
		if _, err := h.Cmd(c.Opcode, c.Params); err != nil {
			return err
		}
	}
	p.aclLen, p.credits = readACLBuffers(h)
	random, factory := false, false
	if want := factoryBdAddr(); want != nil {
		if _, err := h.Cmd(opMTKWriteBdAddr, bdAddrParams(want)); err == nil {
			cc, err := h.Cmd(opReadBdAddr, nil)
			factory = err == nil && formatBdAddr(cc.params) == formatBdAddr(bdAddrParams(want))
		}
	}
	if !factory && len(p.OwnAddr) == 6 {
		if _, err := h.Cmd(opLESetRandomAddr, p.OwnAddr); err != nil {
			p.Logf("random address refused, using the public one: %v", err)
		} else {
			random = true
		}
	}
	if random {
		p.own = newSMPAddr(1, p.OwnAddr)
	} else if cc, err := h.Cmd(opReadBdAddr, nil); err == nil && len(cc.params) >= 6 {
		p.own = newSMPAddr(0, cc.params[:6])
	}
	if _, err := h.Cmd(opLESetAdvParams, advParams(random)); err != nil {
		return err
	}
	if err := p.advertise(); err != nil {
		return err
	}
	defer func() {
		if p.up {
			// 0x13: remote user terminated connection.
			_, _ = h.Cmd(opDisconnect, []byte{byte(p.handle), byte(p.handle >> 8), 0x13})
		}
		if p.advOn {
			_, _ = h.Cmd(opLESetAdvEnable, []byte{0})
		}
	}()

	var reasm aclReassembler
	var rssiAt time.Time
	tick := time.NewTicker(peripheralTickInt)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-h.dead:
			return fmt.Errorf("hci: %w", h.err)
		case f := <-p.calls:
			f()
		case now := <-tick.C:
			if p.OnTick != nil {
				p.OnTick(now)
			}
			if p.up && p.OnRSSI != nil && now.Sub(rssiAt) >= time.Second {
				rssiAt = now
				// status is checked by Cmd; then handle(2), RSSI(1, signed).
				if cc, err := h.Cmd(opReadRSSI, []byte{byte(p.handle), byte(p.handle >> 8)}); err == nil && len(cc.params) >= 3 {
					p.OnRSSI(int(int8(cc.params[2])))
				}
			}
		case pkt := <-h.link:
			p.packet(&reasm, pkt)
		}
		if err := p.flush(); err != nil {
			return err
		}
		if !p.up && (!p.advOn || p.stale) {
			if err := p.advertise(); err != nil {
				return err
			}
		}
	}
}

// readACLBuffers is the size and number of packets the chip will hold.
func readACLBuffers(h *hciHost) (size, num int) {
	if cc, err := h.Cmd(opLEReadBufferSize, nil); err == nil && len(cc.params) >= 3 {
		if l, n := int(binary.LittleEndian.Uint16(cc.params[0:2])), int(cc.params[2]); l > 0 && n > 0 {
			return l, n
		}
	}
	// No LE buffers of its own: LE shares the BR/EDR ones (the MT6627).
	if cc, err := h.Cmd(opReadBufferSize, nil); err == nil && len(cc.params) >= 5 {
		if l, n := int(binary.LittleEndian.Uint16(cc.params[0:2])), int(binary.LittleEndian.Uint16(cc.params[3:5])); l > 0 && n > 0 {
			return l, n
		}
	}
	return 27, 1
}

func advParams(random bool) []byte {
	b := make([]byte, 15)
	binary.LittleEndian.PutUint16(b[0:2], advIntervalUnits)
	binary.LittleEndian.PutUint16(b[2:4], advIntervalUnits)
	b[4] = 0x00 // ADV_IND: connectable, undirected
	if random {
		b[5] = 0x01
	}
	b[13] = 0x07 // all three advertising channels
	return b
}

// advData is the fixed 32-byte form the two set-data commands take.
func advData(b []byte) ([]byte, error) {
	if len(b) > advMax {
		return nil, fmt.Errorf("advertisement is %d bytes; the limit is %d", len(b), advMax)
	}
	out := make([]byte, 1+advMax)
	out[0] = byte(len(b))
	copy(out[1:], b)
	return out, nil
}

func (p *Peripheral) advertise() error {
	adv, rsp := p.Advert()
	for _, d := range []struct {
		op uint16
		b  []byte
	}{{opLESetAdvData, adv}, {opLESetScanRsp, rsp}} {
		params, err := advData(d.b)
		if err != nil {
			return err
		}
		if _, err := p.h.Cmd(d.op, params); err != nil {
			return err
		}
	}
	p.stale = false
	if p.advOn {
		return nil
	}
	if _, err := p.h.Cmd(opLESetAdvEnable, []byte{1}); err != nil {
		return err
	}
	p.advOn = true
	return nil
}

func (p *Peripheral) packet(reasm *aclReassembler, pkt []byte) {
	if len(pkt) >= 5 && pkt[0] == h4TypeACL {
		if h, cid, pdu, ok := reasm.Feed(pkt); ok && p.up && h == p.handle {
			p.l2cap(cid, pdu)
		}
		return
	}
	if len(pkt) < 4 || pkt[0] != h4TypeEvent {
		return
	}
	switch pkt[1] {
	case evtLEMeta:
		if len(pkt) >= 13 && pkt[3] == leSubeventConnUpdateDone {
			p.Logf("link updated, status 0x%02x, interval %.1fms, timeout %dms", pkt[4],
				float64(binary.LittleEndian.Uint16(pkt[7:9]))*1.25, int(binary.LittleEndian.Uint16(pkt[11:13]))*10)
			return
		}
		if len(pkt) >= 16 && pkt[3] == leSubeventLTKReq {
			p.giveKey(pkt[4:6], pkt[6:14], pkt[14:16])
			return
		}
		cc, ok := parseConnComplete(pkt)
		if !ok {
			return
		}
		// The chip stops advertising when a connection is made or fails.
		p.advOn = false
		if cc.status != 0 {
			p.Logf("connection failed, status 0x%02x", cc.status)
			return
		}
		p.up, p.handle, p.out, p.heard = true, cc.handle, nil, 0
		p.Server.Reset()
		// The last key stays good for this session: a phone that lost the
		// link comes back with it, under an address of its own choosing.
		p.smp = smpResponder{own: p.own, peer: newSMPAddr(pkt[8], pkt[9:15]), ltk: p.smp.ltk}
		p.Logf("client connected, interval %.1fms, latency %d, timeout %dms", cc.intervalMs, cc.latency, cc.timeoutMs)
		if p.OnConnect != nil {
			p.OnConnect()
		}
	case evtDisconnectComplete:
		if len(pkt) < 7 || pkt[3] != 0 {
			return
		}
		h := binary.LittleEndian.Uint16(pkt[4:6]) & 0x0FFF
		reasm.Drop(h)
		if !p.up || h != p.handle {
			return
		}
		// What the chip still held for the link is gone without a word.
		p.credits += p.unacked
		p.up, p.out, p.unacked = false, nil, 0
		p.Server.Reset()
		p.Logf("client disconnected, reason 0x%02x, %d packets heard", pkt[6], p.heard)
		if p.OnDisconnect != nil {
			p.OnDisconnect(pkt[6])
		}
	case evtEncChange:
		// status(1), handle(2), on(1)
		if len(pkt) >= 7 && p.up && binary.LittleEndian.Uint16(pkt[4:6])&0x0FFF == p.handle {
			p.Server.Encrypted = pkt[3] == 0 && pkt[6] != 0
			p.Logf("link encrypted: %v (status 0x%02x)", p.Server.Encrypted, pkt[3])
		}
	case evtNumCompletedPackets:
		body := pkt[4:]
		for i := 0; i < int(pkt[3]) && len(body) >= 4; i, body = i+1, body[4:] {
			if p.up && binary.LittleEndian.Uint16(body[0:2])&0x0FFF == p.handle {
				n := min(int(binary.LittleEndian.Uint16(body[2:4])), p.unacked)
				p.unacked -= n
				p.credits += n
			}
		}
	}
}

// giveKey answers the chip when the client starts encrypting.
func (p *Peripheral) giveKey(handle, rnd, ediv []byte) {
	op, params := uint16(opLELTKNoKey), handle
	if ltk := p.smp.ltkFor(rnd, ediv); ltk != nil {
		op, params = opLELTKReply, append(append([]byte(nil), handle...), ltk...)
	}
	if _, err := p.h.Cmd(op, params); err != nil {
		p.Logf("key for the link: %v", err)
	}
}

func (p *Peripheral) l2cap(cid uint16, pdu []byte) {
	if len(pdu) == 0 {
		return
	}
	p.heard++
	if p.heard == 1 {
		p.queue(cidLESig, connParamRequest(1))
		if p.AskEncryption && !p.Server.Encrypted {
			p.queue(cidSMP, []byte{smpSecurityReq, smpAuthSC})
		}
	}
	switch cid {
	case cidATT:
		if rsp := p.Server.Handle(pdu); rsp != nil {
			p.queue(cid, rsp)
		}
	case cidLESig:
		if len(pdu) >= 6 && pdu[0] == 0x13 && pdu[4] != 0 {
			p.Logf("client refused a longer timeout")
		}
		// 0x01 is a reject and 0x13 a response; anything else is not understood.
		if len(pdu) >= 4 && pdu[0] != 0x01 && pdu[0] != 0x13 {
			p.queue(cid, []byte{0x01, pdu[1], 2, 0, 0, 0})
		}
	case cidSMP:
		for _, r := range p.smp.Handle(pdu) {
			if r[0] == smpFailed {
				p.Logf("pairing failed, reason 0x%02x", r[1])
			}
			p.queue(cid, r)
		}
	}
}

func (p *Peripheral) queue(cid uint16, pdu []byte) {
	if len(p.out) >= peripheralOutMax {
		p.Logf("client is not taking data; dropped a packet")
		return
	}
	p.out = append(p.out, fragmentACL(p.handle, cid, pdu, p.aclLen)...)
}

func (p *Peripheral) flush() error {
	for p.up && len(p.out) > 0 && p.credits > 0 {
		if err := p.h.write(p.out[0]); err != nil {
			return err
		}
		p.out = p.out[1:]
		p.credits--
		p.unacked++
	}
	return nil
}
