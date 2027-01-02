package cue

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestDecodeCustom(t *testing.T) {
	pcm := make([]byte, 4)
	binary.LittleEndian.PutUint16(pcm[2:], 3000)
	encoded := base64.StdEncoding.EncodeToString(pcm)
	got := DecodeCustom(encoded)
	if len(got) != 6 || got[0] != 0 || got[1] != 1000 || got[2] != 2000 || got[5] != 3000 {
		t.Fatalf("unexpected samples: %v", got)
	}
	for _, invalid := range []string{"", "broken!", "YQ==", base64.StdEncoding.EncodeToString(make([]byte, MaxCustomBytes+2))} {
		if DecodeCustom(invalid) != nil {
			t.Fatal("invalid PCM accepted")
		}
	}
}

func TestCustomBank(t *testing.T) {
	var bank CustomBank
	pcm := make([]byte, 2)
	binary.LittleEndian.PutUint16(pcm, 10000)
	encoded := base64.StdEncoding.EncodeToString(pcm)
	bank.Set("wake", &encoded)
	got, ok := bank.Get("wake")
	if !ok || len(got) != 3 || got[0] != 3500 {
		t.Fatalf("default gain: %v %v", got, ok)
	}
	full := 100
	bank.SetVolume(&full)
	got, _ = bank.Get("wake")
	if got[0] != 5000 {
		t.Fatal(got)
	}
	off := false
	bank.SetEnabled("wake", &off)
	if _, ok := bank.Get("wake"); ok {
		t.Fatal("disabled cue")
	}
	on := true
	bank.SetEnabled("wake", &on)
	zero := 0
	bank.SetVolume(&zero)
	if got, ok := bank.Get("wake"); !ok || len(got) != 0 {
		t.Fatal("zero volume must suppress custom wake, not fall back to stock")
	}
	empty := ""
	bank.Set("wake", &empty)
	if _, ok := bank.Get("wake"); ok {
		t.Fatal("cleared cue")
	}
	bank.Set("wake", &encoded)
	bank.Clear()
	if _, ok := bank.Get("wake"); ok {
		t.Fatal("old controller reset must clear custom cue")
	}
}
