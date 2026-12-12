package wakeend

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// The gate (Wil 2026-12-10): a session must start inside the window where
// speech to text comes out clean (no wake-word tail, no first word lost).
// testdata/gate.bin is a fixed marked set, made by testdata/gen_gate.py:
// Kokoro clips (Apache-2.0, a different engine from the Piper templates),
// run-on and paused, each cut to the 2s ring the Echo holds when
// hey_jarvis_v0.1 crosses, with Whisper's clean-start window found by sweeping
// the cut. Clips no cut can save have no window and are counted apart.
//
// The floors are what the shipped templates scored when the set was made;
// they only rise. A change that lowers either fails here.
const (
	gateFloorRunOn  = 21 // of 28 (fixed 260ms lead: 17), 2026-12-10
	gateFloorPaused = 28 // of 31 (fixed lead: 25)
)

type gateClip struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Truth int    `json:"truth"`
	Lo    *int   `json:"lo"`
	Hi    *int   `json:"hi"`
}

func readGate(t *testing.T) ([]gateClip, [][]float32) {
	t.Helper()
	b, err := os.ReadFile("testdata/gate.bin")
	if err != nil {
		t.Fatal(err)
	}
	var meta []gateClip
	j, _ := os.ReadFile("testdata/gate.json")
	if err := json.Unmarshal(j, &meta); err != nil {
		t.Fatal(err)
	}
	if string(b[:4]) != "EMWG" || int(binary.LittleEndian.Uint16(b[4:])) != len(meta) {
		t.Fatal("gate.bin does not match gate.json")
	}
	o := 6
	mels := make([][]float32, len(meta))
	for k := range meta {
		fr := int(binary.LittleEndian.Uint16(b[o:]))
		sc := math.Float32frombits(binary.LittleEndian.Uint32(b[o+2:]))
		off := math.Float32frombits(binary.LittleEndian.Uint32(b[o+6:]))
		o += 10
		m := make([]float32, fr*32)
		for i := range m {
			m[i] = float32(int8(b[o+i]))*sc + off
		}
		o += fr * 32
		mels[k] = m
	}
	return meta, mels
}

func TestGateCleanStart(t *testing.T) {
	ts, err := Load("../../../controller/wakeend/hey_jarvis_v0.1.wakeend")
	if err != nil {
		t.Fatal(err)
	}
	meta, mels := readGate(t)
	inside := map[string]int{}
	fixed := map[string]int{} // the fixed 260ms lead on the same clips, for the log
	total := map[string]int{}
	unwinnable := 0
	for k, c := range meta {
		if c.Lo == nil {
			unwinnable++
			continue
		}
		end := ts.EndSample(mels[k], len(mels[k])/32)
		rel := (end - c.Truth) / 16
		total[c.Kind]++
		if f := (32000 - 260*16 - c.Truth) / 16; *c.Lo <= f && f <= *c.Hi {
			fixed[c.Kind]++
		}
		if *c.Lo <= rel && rel <= *c.Hi {
			inside[c.Kind]++
		} else {
			t.Logf("outside: %s cut %+dms, window %d..%d", c.Name, rel, *c.Lo, *c.Hi)
		}
	}
	t.Logf("clean start: run-on %d/%d, paused %d/%d (fixed lead: %d, %d); %d clips have no clean cut",
		inside["runon"], total["runon"], inside["paused"], total["paused"],
		fixed["runon"], fixed["paused"], unwinnable)
	if inside["runon"] < gateFloorRunOn || inside["paused"] < gateFloorPaused {
		t.Errorf("below the gate's floors (run-on %d, paused %d)", gateFloorRunOn, gateFloorPaused)
	}
}
