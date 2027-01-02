package bluetooth

// Pairing, as the responder (Core Spec Vol 3 Part H): LE Secure Connections
// with Just Works, and nothing else.
//
// It is here so that a passphrase sent to the Echo cannot be read by somebody
// listening. LE Legacy pairing is refused: with Just Works its key is zero,
// and a listener recovers everything. Just Works does not say WHO is at the
// other end, so somebody actively in the middle is not kept out; the button on
// the Echo is what stands against that.
//
// The chip is Bluetooth 4.0 and Secure Connections came with 4.2, but only the
// host's half did: the curve and the key derivation are done here, and the
// chip is handed a key and encrypts with it as 4.0 always could.
//
// Nothing is bonded. The key is kept for as long as the session, so that a
// phone that loses the link can take it up again.

import (
	"crypto/aes"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"slices"
)

const (
	smpPairingReq  = 0x01
	smpPairingRsp  = 0x02
	smpConfirm     = 0x03
	smpRandom      = 0x04
	smpFailed      = 0x05
	smpSecurityReq = 0x0B
	smpPublicKey   = 0x0C
	smpDHKeyCheck  = 0x0D

	smpAuthSC      = 0x08
	smpIONone      = 0x03
	smpKeySize     = 16
	smpErrAuthReq  = 0x03
	smpErrKeySize  = 0x06
	smpErrCommand  = 0x07
	smpErrUnspec   = 0x08
	smpErrParams   = 0x0A
	smpErrDHKey    = 0x0B
	smpPublicKeyPD = 65 // the whole PDU
)

// smpAddr is an address as the key functions take it: type, then the address
// most significant octet first.
type smpAddr [7]byte

func newSMPAddr(typ byte, hciOrder []byte) (a smpAddr) {
	a[0] = typ & 1
	for i := range 6 {
		a[1+i] = hciOrder[5-i]
	}
	return a
}

func reversed(b []byte) []byte {
	out := slices.Clone(b)
	slices.Reverse(out)
	return out
}

// aesCMAC is RFC 4493.
func aesCMAC(key, msg []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // every caller passes 16 bytes
	}
	double := func(in []byte) []byte {
		out := make([]byte, 16)
		for i := range 16 {
			out[i] = in[i] << 1
			if i < 15 {
				out[i] |= in[i+1] >> 7
			}
		}
		if in[0]&0x80 != 0 {
			out[15] ^= 0x87
		}
		return out
	}
	zero := make([]byte, 16)
	block.Encrypt(zero, zero)
	k := double(zero)
	last := make([]byte, 16)
	n := 0
	if len(msg) > 0 {
		n = (len(msg) - 1) / 16
	}
	tail := msg[n*16:]
	copy(last, tail)
	if len(tail) < 16 {
		last[len(tail)] = 0x80
		k = double(k)
	}
	x := make([]byte, 16)
	for i := range n {
		subtle.XORBytes(x, x, msg[i*16:(i+1)*16])
		block.Encrypt(x, x)
	}
	subtle.XORBytes(x, x, last)
	subtle.XORBytes(x, x, k)
	block.Encrypt(x, x)
	return x
}

// The three functions of 2.2.6 to 2.2.8, all most significant octet first.

func smpF4(u, v, x []byte, z byte) []byte {
	return aesCMAC(x, slices.Concat(u, v, []byte{z}))
}

func smpF5(w, n1, n2 []byte, a1, a2 smpAddr) (macKey, ltk []byte) {
	salt := []byte{0x6C, 0x88, 0x83, 0x91, 0xAA, 0xF5, 0xA5, 0x38, 0x60, 0x37, 0x0B, 0xDB, 0x5A, 0x60, 0x83, 0xBE}
	t := aesCMAC(salt, w)
	part := func(counter byte) []byte {
		return aesCMAC(t, slices.Concat([]byte{counter}, []byte("btle"), n1, n2, a1[:], a2[:], []byte{0x01, 0x00}))
	}
	return part(0), part(1)
}

func smpF6(w, n1, n2, r, ioCap []byte, a1, a2 smpAddr) []byte {
	return aesCMAC(w, slices.Concat(n1, n2, r, ioCap, a1[:], a2[:]))
}

// smpResponder is one link's pairing. Handle takes a PDU and returns those owed.
type smpResponder struct {
	peer, own smpAddr
	// ltk is set once pairing succeeded, in HCI's order.
	ltk []byte

	step     byte // the PDU expected next; 0 when idle
	peerCaps []byte
	key      *ecdh.PrivateKey
	peerKey  *ecdh.PublicKey
	nonce    []byte
	macKey   []byte
	peerN    []byte
	pending  []byte // becomes ltk when the check passes
}

func (s *smpResponder) fail(code byte) [][]byte {
	*s = smpResponder{peer: s.peer, own: s.own, ltk: s.ltk}
	return [][]byte{{smpFailed, code}}
}

func (s *smpResponder) Handle(p []byte) [][]byte {
	if len(p) == 0 {
		return nil
	}
	op := p[0]
	switch {
	case op == smpFailed:
		s.fail(0)
		return nil
	case op == smpPairingReq:
		return s.request(p)
	case s.step == 0 || op != s.step:
		return s.fail(smpErrUnspec)
	}
	switch op {
	case smpPublicKey:
		return s.publicKey(p)
	case smpRandom:
		return s.random(p)
	case smpDHKeyCheck:
		return s.check(p)
	}
	return s.fail(smpErrCommand)
}

func (s *smpResponder) request(p []byte) [][]byte {
	if len(p) != 7 {
		return s.fail(smpErrParams)
	}
	if p[3]&smpAuthSC == 0 {
		return s.fail(smpErrAuthReq)
	}
	if p[4] != smpKeySize {
		return s.fail(smpErrKeySize)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return s.fail(smpErrUnspec)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return s.fail(smpErrUnspec)
	}
	s.fail(0) // whatever came before is over
	s.key, s.nonce, s.step = key, nonce, smpPublicKey
	s.peerCaps = []byte{p[3], p[2], p[1]} // AuthReq, OOB, IO: as f6 takes them
	return [][]byte{{smpPairingRsp, smpIONone, 0, smpAuthSC, smpKeySize, 0, 0}}
}

func (s *smpResponder) publicKey(p []byte) [][]byte {
	if len(p) != smpPublicKeyPD {
		return s.fail(smpErrParams)
	}
	// NewPublicKey refuses a point that is not on the curve.
	peer, err := ecdh.P256().NewPublicKey(slices.Concat([]byte{4}, reversed(p[1:33]), reversed(p[33:65])))
	mine := s.key.PublicKey().Bytes()[1:]
	if err != nil || slices.Equal(peer.Bytes()[1:33], mine[:32]) {
		return s.fail(smpErrDHKey) // our own key sent back is refused too
	}
	s.peerKey, s.step = peer, smpRandom
	return [][]byte{
		slices.Concat([]byte{smpPublicKey}, reversed(mine[:32]), reversed(mine[32:])),
		append([]byte{smpConfirm}, reversed(smpF4(mine[:32], peer.Bytes()[1:33], s.nonce, 0))...),
	}
}

func (s *smpResponder) random(p []byte) [][]byte {
	if len(p) != 17 {
		return s.fail(smpErrParams)
	}
	dh, err := s.key.ECDH(s.peerKey)
	if err != nil {
		return s.fail(smpErrDHKey)
	}
	s.peerN = reversed(p[1:])
	s.macKey, s.pending = smpF5(dh, s.peerN, s.nonce, s.peer, s.own)
	s.step = smpDHKeyCheck
	return [][]byte{append([]byte{smpRandom}, reversed(s.nonce)...)}
}

func (s *smpResponder) check(p []byte) [][]byte {
	zero := make([]byte, 16)
	want := smpF6(s.macKey, s.peerN, s.nonce, zero, s.peerCaps, s.peer, s.own)
	if len(p) != 17 || subtle.ConstantTimeCompare(reversed(p[1:]), want) != 1 {
		return s.fail(smpErrDHKey)
	}
	mine := smpF6(s.macKey, s.nonce, s.peerN, zero, []byte{smpAuthSC, 0, smpIONone}, s.own, s.peer)
	ltk := reversed(s.pending)
	s.fail(0)
	s.ltk = ltk
	return [][]byte{append([]byte{smpDHKeyCheck}, reversed(mine)...)}
}

// ltkFor answers the chip's request for a key, or nil when there is none. A
// Secure Connections key is always asked for with a zero EDIV and Rand.
func (s *smpResponder) ltkFor(rnd, ediv []byte) []byte {
	if binary.LittleEndian.Uint64(rnd) != 0 || binary.LittleEndian.Uint16(ediv) != 0 {
		return nil
	}
	return s.ltk
}
