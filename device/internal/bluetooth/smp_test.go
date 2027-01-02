package bluetooth

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

func hx(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 4493 section 4.
func TestAESCMACVectors(t *testing.T) {
	key := hx(t, "2b7e1516 28aed2a6 abf71588 09cf4f3c")
	msg := hx(t, "6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e5130c81c46a35ce411e5fbc1191a0a52eff69f2445df4f9b17ad2b417be66c3710")
	for n, want := range map[int]string{
		0: "bb1d6929e95937287fa37d129b756746", 16: "070a16b46b4d4144f79bdd9dd04a287c",
		40: "dfa66747de9ae63030ca32611497c827", 64: "51f0bebf7e3b9d92fc49741779363cfe",
	} {
		if got := aesCMAC(key, msg[:n]); hex.EncodeToString(got) != want {
			t.Errorf("%d bytes: %x", n, got)
		}
	}
}

// Core Spec Vol 3 Part H, Appendix D.
func TestKeyFunctionVectors(t *testing.T) {
	n1, n2 := hx(t, "d5cb8454d177733effffb2ec712baeab"), hx(t, "a6e8e7cc25a75f6e216583f7ff3dc4cf")
	a1, a2 := smpAddr(hx(t, "00561237 37bfce")), smpAddr(hx(t, "00a71370 2dcfc1"))
	if got := smpF4(hx(t, "20b003d2f297be2c5e2c83a7e9f9a5b9eff49111acf4fddbcc0301480e359de6"),
		hx(t, "55188b3d32f6bb9a900afcfbeed4e72a59cb9ac2f19d7cfb6b4fdd49f47fc5fd"), n1, 0); hex.EncodeToString(got) != "f2c916f107a9bd1cf1eda1bea974872d" {
		t.Errorf("f4 %x", got)
	}
	mac, ltk := smpF5(hx(t, "ec0234a357c8ad05341010a60a397d9b99796b13b4f866f1868d34f373bfa698"), n1, n2, a1, a2)
	if hex.EncodeToString(mac) != "2965f176a1084a02fd3f6a20ce636e20" || hex.EncodeToString(ltk) != "6986791169d7cd23980522b594750a38" {
		t.Errorf("f5 %x %x", mac, ltk)
	}
	if got := smpF6(mac, n1, n2, hx(t, "12a3343bb453bb5408da42d20c2d0fc8"), hx(t, "010102"), a1, a2); hex.EncodeToString(got) != "e3c473989cd0e8c5d26c0b09da958f61" {
		t.Errorf("f6 %x", got)
	}
}

func isFail(r [][]byte, code byte) bool {
	return len(r) == 1 && bytes.Equal(r[0], []byte{smpFailed, code})
}

func TestPairingRefusals(t *testing.T) {
	good := []byte{smpPairingReq, 4, 0, smpAuthSC, 16, 0, 0}
	for name, c := range map[string]struct {
		req  []byte
		code byte
	}{
		"legacy":      {[]byte{smpPairingReq, 4, 0, 0x01, 16, 0, 0}, smpErrAuthReq},
		"short key":   {[]byte{smpPairingReq, 4, 0, smpAuthSC, 7, 0, 0}, smpErrKeySize},
		"cut short":   {[]byte{smpPairingReq, 4}, smpErrParams},
		"out of turn": {append([]byte{smpDHKeyCheck}, make([]byte, 16)...), smpErrUnspec},
	} {
		if r := new(smpResponder).Handle(c.req); !isFail(r, c.code) {
			t.Errorf("%s: % x", name, r)
		}
	}
	// A point off the curve, and our own key reflected.
	s := new(smpResponder)
	s.Handle(good)
	if r := s.Handle(append([]byte{smpPublicKey}, bytes.Repeat([]byte{1}, 64)...)); !isFail(r, smpErrDHKey) {
		t.Errorf("off the curve: % x", r)
	}
	s.Handle(good)
	mine := s.key.PublicKey().Bytes()[1:]
	if r := s.Handle(slices.Concat([]byte{smpPublicKey}, reversed(mine[:32]), reversed(mine[32:]))); !isFail(r, smpErrDHKey) {
		t.Errorf("reflected key: % x", r)
	}
	// A wrong check leaves no key behind.
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	pub := k.PublicKey().Bytes()[1:]
	s.Handle(good)
	s.Handle(slices.Concat([]byte{smpPublicKey}, reversed(pub[:32]), reversed(pub[32:])))
	s.Handle(append([]byte{smpRandom}, make([]byte, 16)...))
	if r := s.Handle(append([]byte{smpDHKeyCheck}, make([]byte, 16)...)); !isFail(r, smpErrDHKey) || s.ltk != nil {
		t.Errorf("wrong check: % x ltk %x", r, s.ltk)
	}
	if s.ltkFor(make([]byte, 8), make([]byte, 2)) != nil {
		t.Error("gave a key that was never agreed")
	}
}

func FuzzSMP(f *testing.F) {
	f.Add([]byte{smpPairingReq, 4, 0, smpAuthSC, 16, 0, 0}, append([]byte{smpPublicKey}, make([]byte, 64)...))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		s := new(smpResponder)
		s.Handle(a)
		s.Handle(b)
		s.Handle(b)
		if s.ltk != nil {
			t.Fatal("agreed a key with noise")
		}
	})
}

func TestAnEncryptedCharacteristicRefusesAPlainLink(t *testing.T) {
	wrote := 0
	c := &ServerChar{UUID: UUID16(1), Props: PropWrite, Encrypted: true, Write: func([]byte) byte { wrote++; return 0 }}
	s := NewATTServer([]ServerService{{UUID: UUID16(2), Chars: []*ServerChar{c}}})
	for _, req := range [][]byte{encodeWriteReq(c.value, []byte("p")), prepare(c.value, 0, []byte("p"))} {
		if r := s.Handle(req); len(r) != 5 || r[4] != attErrAuthentication {
			t.Fatalf("% x", r)
		}
	}
	s.Encrypted = true
	if r := s.Handle(encodeWriteReq(c.value, []byte("p"))); len(r) != 1 || wrote != 1 {
		t.Fatalf("% x", r)
	}
	s.Reset()
	if s.Encrypted {
		t.Fatal("the next link inherited it")
	}
}
