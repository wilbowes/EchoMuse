package bluetooth

// The Attribute Protocol, server side (Core Spec Vol 3 Part F 3.4, Part G),
// for a phone that connects to the Echo to give it a WiFi network. Every
// request gets the answer the spec names for it, or the Error Response it
// names; nothing a client sends is trusted to be well formed.
//
// Long writes are served because a passphrase needs them: at the default MTU
// one write carries 20 bytes, and iOS and Android split a longer one into
// Prepare and Execute Write on their own.
//
// One client at a time, and one goroutine: nothing here locks.

import "encoding/binary"

const (
	attOpFindByTypeReq  = 0x06
	attOpFindByTypeRsp  = 0x07
	attOpPrepareReq     = 0x16
	attOpPrepareRsp     = 0x17
	attOpExecuteReq     = 0x18
	attOpExecuteRsp     = 0x19
	attErrInvalidHandle = 0x01
	attErrReadNotPermit = 0x02
	attErrWriteNotPerm  = 0x03
	attErrInvalidPDU    = 0x04
	// Insufficient Authentication: the code for a link with no key yet
	// (Vol 3 Part C 10.3.1).
	attErrAuthentication = 0x05
	attErrInvalidOffset  = 0x07
	attErrPrepQueueFull  = 0x09
	attErrInvalidLength  = 0x0D
	attErrGroupType      = 0x10
	uuidCCCD             = 0x2902

	attServerMTU = 247
	attMaxValue  = 512
	// attMaxPrepared bounds what one client can make the Echo hold.
	attMaxPrepared = 1024

	// Characteristic Properties (Vol 3 Part G 3.3.1.1).
	PropRead   = 0x02
	PropWrite  = 0x08
	PropNotify = 0x10
)

// ServerChar is one characteristic the Echo offers. Write returns 0, or an
// ATT error code.
type ServerChar struct {
	UUID  UUID
	Props byte
	Read  func() []byte
	Write func([]byte) byte
	// Encrypted refuses writes on a link that is not. The refusal is what
	// makes a client pair, so none needs to know about it beforehand.
	Encrypted bool

	value uint16
	cccd  uint16
	on    bool // the client subscribed
}

// ServerService is one primary service.
type ServerService struct {
	UUID  UUID
	Chars []*ServerChar
}

type serverAttr struct {
	typ   UUID
	end   uint16 // last handle of the group, for a service declaration
	read  func() []byte
	write func([]byte) byte
	enc   bool
}

type preparedWrite struct {
	handle, offset uint16
	value          []byte
}

// ATTServer answers one client's requests. attrs[i] is handle i+1.
type ATTServer struct {
	attrs    []serverAttr
	chars    []*ServerChar
	mtu      int
	prepared []preparedWrite
	// Encrypted is whether the link is, as the chip last said.
	Encrypted bool
}

// UUID128 turns the canonical big-endian bytes into ATT's order.
func UUID128(b [16]byte) UUID {
	u := make(UUID, 16)
	for i := range b {
		u[i] = b[15-i]
	}
	return u
}

// NewATTServer lays the services out as an attribute table.
func NewATTServer(services []ServerService) *ATTServer {
	s := &ATTServer{mtu: attDefaultMTU}
	fixed := func(b []byte) func() []byte { return func() []byte { return b } }
	for _, svc := range services {
		decl := len(s.attrs)
		s.attrs = append(s.attrs, serverAttr{typ: UUID16(uuidPrimaryService), read: fixed(svc.UUID)})
		for _, c := range svc.Chars {
			c.value = uint16(len(s.attrs) + 2)
			d := append([]byte{c.Props, byte(c.value), byte(c.value >> 8)}, c.UUID...)
			val := serverAttr{typ: c.UUID}
			if c.Props&PropRead != 0 {
				val.read = c.Read
			}
			if c.Props&PropWrite != 0 {
				val.write, val.enc = c.Write, c.Encrypted
			}
			s.attrs = append(s.attrs, serverAttr{typ: UUID16(uuidCharacteristic), read: fixed(d)}, val)
			if c.Props&PropNotify != 0 {
				s.attrs = append(s.attrs, cccdAttr(c))
				c.cccd = uint16(len(s.attrs))
			}
			s.chars = append(s.chars, c)
		}
		s.attrs[decl].end = uint16(len(s.attrs))
	}
	return s
}

func cccdAttr(c *ServerChar) serverAttr {
	return serverAttr{
		typ: UUID16(uuidCCCD),
		read: func() []byte {
			if c.on {
				return []byte{1, 0}
			}
			return []byte{0, 0}
		},
		write: func(b []byte) byte {
			if len(b) != 2 {
				return attErrInvalidLength
			}
			c.on = b[0]&1 != 0
			return 0
		},
	}
}

// Reset starts over for a new client.
func (s *ATTServer) Reset() {
	s.mtu, s.prepared, s.Encrypted = attDefaultMTU, nil, false
	for _, c := range s.chars {
		c.on = false
	}
}

// Notify builds the notification of c's value, or nil when the client has not
// subscribed. A value longer than the MTU allows is cut short, as the spec has
// it; the client can read the whole.
func (s *ATTServer) Notify(c *ServerChar) []byte {
	if !c.on || c.Read == nil {
		return nil
	}
	return append([]byte{attOpNotification, byte(c.value), byte(c.value >> 8)}, cut(c.Read(), s.mtu-3)...)
}

func cut(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}

func (s *ATTServer) attr(h uint16) *serverAttr {
	if h == 0 || int(h) > len(s.attrs) {
		return nil
	}
	return &s.attrs[h-1]
}

// Handle answers one PDU, or returns nil when none is owed.
func (s *ATTServer) Handle(p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	op := p[0]
	fail := func(h uint16, code byte) []byte { return attErrorRsp(op, h, code) }
	switch op {
	case attOpMTUReq:
		if len(p) != 3 {
			return fail(0, attErrInvalidPDU)
		}
		s.mtu = int(binary.LittleEndian.Uint16(p[1:3]))
		s.mtu = max(attDefaultMTU, min(s.mtu, attServerMTU))
		return []byte{attOpMTURsp, byte(attServerMTU), byte(attServerMTU >> 8)}

	case attOpFindInfoReq, attOpFindByTypeReq, attOpReadByTypeReq, attOpReadByGroupReq:
		return s.search(p)

	case attOpReadReq, attOpReadBlobReq:
		want := 3
		if op == attOpReadBlobReq {
			want = 5
		}
		if len(p) != want {
			return fail(0, attErrInvalidPDU)
		}
		h, off := binary.LittleEndian.Uint16(p[1:3]), 0
		if op == attOpReadBlobReq {
			off = int(binary.LittleEndian.Uint16(p[3:5]))
		}
		a := s.attr(h)
		if a == nil {
			return fail(h, attErrInvalidHandle)
		}
		if a.read == nil {
			return fail(h, attErrReadNotPermit)
		}
		v := a.read()
		if off > len(v) {
			return fail(h, attErrInvalidOffset)
		}
		return append([]byte{op + 1}, cut(v[off:], s.mtu-1)...)

	case attOpWriteReq:
		if len(p) < 3 {
			return fail(0, attErrInvalidPDU)
		}
		h := binary.LittleEndian.Uint16(p[1:3])
		if code := s.write(h, p[3:]); code != 0 {
			return fail(h, code)
		}
		return []byte{attOpWriteRsp}

	case attOpPrepareReq:
		if len(p) < 5 {
			return fail(0, attErrInvalidPDU)
		}
		h := binary.LittleEndian.Uint16(p[1:3])
		if a := s.attr(h); a == nil {
			return fail(h, attErrInvalidHandle)
		} else if a.write == nil {
			return fail(h, attErrWriteNotPerm)
		} else if a.enc && !s.Encrypted {
			return fail(h, attErrAuthentication)
		}
		held := len(p) - 5
		for _, w := range s.prepared {
			held += len(w.value)
		}
		// The count is bounded too: an empty write adds no bytes.
		if held > attMaxPrepared || len(s.prepared) >= attMaxPrepared/16 {
			return fail(h, attErrPrepQueueFull)
		}
		s.prepared = append(s.prepared, preparedWrite{
			handle: h, offset: binary.LittleEndian.Uint16(p[3:5]),
			value: append([]byte(nil), p[5:]...),
		})
		return append([]byte{attOpPrepareRsp}, p[1:]...)

	case attOpExecuteReq:
		if len(p) != 2 || p[1] > 1 {
			return fail(0, attErrInvalidPDU)
		}
		queue := s.prepared
		s.prepared = nil
		if p[1] == 1 {
			if h, code := s.execute(queue); code != 0 {
				return fail(h, code)
			}
		}
		return []byte{attOpExecuteRsp}
	}
	// Bit 6 marks a command, and even opcodes without it are requests. A
	// response or a confirmation is odd or 0x1E and is owed nothing.
	if op&0x40 == 0 && op&1 == 0 && op != attOpConfirmation {
		return fail(0, attErrReqNotSupport)
	}
	return nil
}

func (s *ATTServer) write(h uint16, v []byte) byte {
	a := s.attr(h)
	switch {
	case a == nil:
		return attErrInvalidHandle
	case a.write == nil:
		return attErrWriteNotPerm
	case a.enc && !s.Encrypted:
		return attErrAuthentication
	case len(v) > attMaxValue:
		return attErrInvalidLength
	}
	return a.write(append([]byte(nil), v...))
}

// execute joins each attribute's pieces and writes them. All the pieces are
// checked before any is written, so a bad queue changes nothing.
func (s *ATTServer) execute(queue []preparedWrite) (uint16, byte) {
	var order []uint16
	whole := map[uint16][]byte{}
	for _, w := range queue {
		v, seen := whole[w.handle]
		if !seen {
			order = append(order, w.handle)
		}
		if int(w.offset) != len(v) {
			return w.handle, attErrInvalidOffset
		}
		if v = append(v, w.value...); len(v) > attMaxValue {
			return w.handle, attErrInvalidLength
		}
		whole[w.handle] = v
	}
	for _, h := range order {
		if code := s.write(h, whole[h]); code != 0 {
			return h, code
		}
	}
	return 0, 0
}

// search serves the four requests that walk a range of handles.
func (s *ATTServer) search(p []byte) []byte {
	op := p[0]
	if len(p) < 5 {
		return attErrorRsp(op, 0, attErrInvalidPDU)
	}
	start, end := binary.LittleEndian.Uint16(p[1:3]), binary.LittleEndian.Uint16(p[3:5])
	arg := p[5:]
	bad := op == attOpFindInfoReq && len(arg) != 0 ||
		op == attOpFindByTypeReq && len(arg) < 2 ||
		(op == attOpReadByTypeReq || op == attOpReadByGroupReq) && len(arg) != 2 && len(arg) != 16
	if bad {
		return attErrorRsp(op, 0, attErrInvalidPDU)
	}
	if start == 0 || start > end {
		return attErrorRsp(op, start, attErrInvalidHandle)
	}
	if op == attOpReadByGroupReq && UUID(arg).Full() != UUID16(uuidPrimaryService).Full() {
		return attErrorRsp(op, start, attErrGroupType)
	}

	var out []byte // the entries
	size := 0      // of each, once the first is known
	for h := int(start); h <= int(end) && h <= len(s.attrs); h++ {
		a := &s.attrs[h-1]
		entry := []byte{byte(h), byte(h >> 8)}
		room := s.mtu - 2
		switch op {
		case attOpFindInfoReq:
			entry = append(entry, a.typ...)
		case attOpFindByTypeReq:
			room = s.mtu - 1
			if a.typ.Full() != UUID(arg[:2]).Full() || a.read == nil || string(a.read()) != string(arg[2:]) {
				continue
			}
			last := a.end
			if last == 0 {
				last = uint16(h)
			}
			entry = append(entry, byte(last), byte(last>>8))
		default:
			if a.typ.Full() != UUID(arg).Full() {
				continue
			}
			if a.read == nil {
				if len(out) == 0 {
					return attErrorRsp(op, uint16(h), attErrReadNotPermit)
				}
				h = int(end) // ends the search with what was found
				continue
			}
			if op == attOpReadByGroupReq {
				entry = append(entry, byte(a.end), byte(a.end>>8))
			}
			// The length field is one byte, and covers the handles.
			entry = append(entry, cut(a.read(), min(room, 255)-len(entry))...)
		}
		if size == 0 {
			size = len(entry)
		}
		if len(entry) != size || len(out)+size > room {
			break
		}
		out = append(out, entry...)
	}
	if len(out) == 0 {
		return attErrorRsp(op, start, attErrAttrNotFound)
	}
	switch op {
	case attOpFindByTypeReq:
		return append([]byte{attOpFindByTypeRsp}, out...)
	case attOpFindInfoReq:
		format := byte(attFindInfoFormat16)
		if size == 18 {
			format = attFindInfoFormat128
		}
		return append([]byte{attOpFindInfoRsp, format}, out...)
	}
	return append([]byte{op + 1, byte(size)}, out...)
}
