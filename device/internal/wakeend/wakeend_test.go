package wakeend

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

type fxRow struct {
	Query       string  `json:"query"`
	End         int     `json:"end"`
	Cost        float32 `json:"cost"`
	PerTemplate []int   `json:"per_template"`
}

func readWav(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:4]) != "RIFF" || binary.LittleEndian.Uint32(b[24:]) != 16000 {
		t.Fatalf("%s: not 16kHz wav", p)
	}
	return b[44:]
}

// TestMatchesReference holds the Go DTW to wakeend_ref.py on its fixture.
// The mel differs from openWakeWord's within the melnative fixture tolerance,
// so a template's end may move by one frame; the median may move by one too.
func TestMatchesReference(t *testing.T) {
	ts, err := Load("testdata/fixture.wakeend")
	if err != nil {
		t.Fatal(err)
	}
	var rows []fxRow
	b, _ := os.ReadFile("testdata/fixture.json")
	if err := json.Unmarshal(b, &rows); err != nil || len(rows) == 0 {
		t.Fatalf("fixture.json: %v", err)
	}
	f, err := NewFinder(ts)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, r := range rows {
		pcm := readWav(t, "testdata/"+r.Query)
		n := len(pcm) / 2
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
		}
		mel, frames, err := f.mel.Melspec(x)
		if err != nil {
			t.Fatal(err)
		}
		got, cost := ts.Match(append([]float32(nil), mel...), frames)
		if d := got - r.End; d < -hop || d > hop {
			t.Errorf("%s: end %d, reference %d", r.Query, got, r.End)
		}
		// The mel is within melnative's tolerance of openWakeWord's, not equal.
		if d := cost - r.Cost; d < -0.01 || d > 0.01 {
			t.Errorf("%s: match cost %.4f, reference %.4f", r.Query, cost, r.Cost)
		}
		// The ring ends at the crossing, typically ~200ms after the end. Less
		// audio after the end shifts the per-bin means, so allow 30ms.
		cut := r.End + 3200
		lead, _, ok := f.Lead(pcm[:2*cut])
		want := 200 * time.Millisecond
		if !ok || lead < want-30*time.Millisecond || lead > want+30*time.Millisecond {
			t.Errorf("%s: lead %v ok=%v, want %v±30ms", r.Query, lead, ok, want)
		}
		// The whole 2s clip runs on 820ms past the end: over MaxLead.
		if lead, _, ok := f.Lead(pcm); ok {
			t.Errorf("%s: lead %v accepted (MaxLead %v)", r.Query, lead, MaxLead)
		}
		t.Logf("%s: end %d (ref %d), lead %v", r.Query, got, r.End, lead)
	}
}

func TestParseRejects(t *testing.T) {
	good, err := os.ReadFile("testdata/fixture.wakeend")
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string][]byte{
		"empty":     nil,
		"magic":     append([]byte("XXXX"), good[4:]...),
		"truncated": good[:len(good)-1],
		"trailing":  append(append([]byte(nil), good...), 0),
	}
	v2 := append([]byte(nil), good...)
	v2[4] = 2
	bad["version"] = v2
	for name, b := range bad {
		if _, err := Parse(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestLeadRefusesShortAudio: under half a second cannot hold a wake word.
// No match runs, so there is no cost either.
func TestLeadRefusesShortAudio(t *testing.T) {
	ts, err := Load("testdata/fixture.wakeend")
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFinder(ts)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, cost, ok := f.Lead(make([]byte, 2*7999)); ok || cost != -1 {
		t.Error("short audio answered")
	}
}

// TestMatchCostSeparates: the wake word matches its templates far better than
// room noise does (reference: 0.27-0.30 vs 0.82), the property the wake
// verifier would rest on.
func TestMatchCostSeparates(t *testing.T) {
	ts, err := Load("testdata/fixture.wakeend")
	if err != nil {
		t.Fatal(err)
	}
	f, err := NewFinder(ts)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	noise := make([]byte, 2*32000)
	seed := uint32(1)
	for i := 0; i < 32000; i++ {
		seed = seed*1664525 + 1013904223
		binary.LittleEndian.PutUint16(noise[2*i:], uint16(int16(int32(seed>>16)%200-100)))
	}
	_, word, _ := f.Lead(readWav(t, "testdata/q_runon.wav"))
	_, room, _ := f.Lead(noise)
	if word > 0.35 || room < 0.6 {
		t.Errorf("match cost: wake word %.3f (want <= 0.35), noise %.3f (want >= 0.6)", word, room)
	}
}

func BenchmarkLead(b *testing.B) {
	ts, _ := Load("testdata/fixture.wakeend")
	f, _ := NewFinder(ts)
	defer f.Close()
	pcm, _ := os.ReadFile("testdata/q_runon.wav")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Lead(pcm[44:])
	}
}

// BenchmarkLeadFile times a real template set on 2s of ring: on an Echo,
// WAKEEND_BENCH=/data/local/share/echomuse/oww/hey_jarvis_v0.1.onnx (a
// stamped classifier, or a bare .wakeend)
// ./wakeend.test -test.run x -test.bench LeadFile
func BenchmarkLeadFile(b *testing.B) {
	p := os.Getenv("WAKEEND_BENCH")
	if p == "" {
		b.Skip("WAKEEND_BENCH unset")
	}
	load := Load
	if strings.HasSuffix(p, ".onnx") {
		load = LoadModel
	}
	ts, err := load(p)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("%d templates", ts.Len())
	f, _ := NewFinder(ts)
	defer f.Close()
	pcm, _ := os.ReadFile("testdata/q_runon.wav")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Lead(pcm[44:])
	}
}
