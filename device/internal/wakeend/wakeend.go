// Package wakeend finds where the wake word ended, once per wake, so a
// private session starts between the wake word and the command (#1173 wake
// tail in STT, #987/#1070 first word lost).
//
// Method (measured offline 2026-12-09/10 against Whisper's clean-start
// windows; testdata/wakeend_ref.py is the reference): the ringed audio's
// openWakeWord melspectrogram, mean removed per bin and each frame scaled to
// unit length, is matched by subsequence DTW (steps (1,1), (1,2), (2,1); free
// start and end) against marked templates of the same wake word. Each
// template's last frame lands on a query frame; the wake word's end is the
// median over templates. No training and no language model, so any wake word
// with templates works, forge-trained ones included.
//
// Templates travel inside the classifier as ONNX metadata (onnx.go). A model
// without them keeps listen.WakeLead, the fixed lead it had before.
package wakeend

/*
#cgo CFLAGS: -O2
#cgo arm CFLAGS: -mfpu=neon
#include "dtw.c"
*/
import "C"

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
	"time"
	"unsafe"

	"github.com/wilbowes/EchoMuse/internal/wakeword"
	"github.com/wilbowes/EchoMuse/internal/wakeword/melnative"
)

const (
	hop = 160 // samples per mel frame
	// off is where frame i is taken to end: sample i*hop + off. The
	// templates were marked with the same rule, so only consistency matters.
	off     = 400
	version = 1
	// MaxLead bounds an answer: a wake end more than this before the newest
	// ringed sample is a match on something else, and the fixed lead is used.
	// Crossings came 70-370ms after the end on the 2026-12-09 set.
	MaxLead = 800 * time.Millisecond
)

// Templates is one wake word's marked takes, as unit-length feature rows.
type Templates struct {
	t [][]float32 // each frames*MelBins
}

// Len is how many templates there are.
func (ts *Templates) Len() int { return len(ts.t) }

// Parse reads a .wakeend file: "EMWE", u16 version, u16 bins, u16 count, then
// per template u16 frames and frames*bins int8 (unit rows * 127). All
// little-endian.
func Parse(b []byte) (*Templates, error) {
	if len(b) < 10 || string(b[:4]) != "EMWE" {
		return nil, errors.New("wakeend: not a template file")
	}
	ver, bins, n := binary.LittleEndian.Uint16(b[4:]), int(binary.LittleEndian.Uint16(b[6:])), int(binary.LittleEndian.Uint16(b[8:]))
	if ver != version {
		return nil, fmt.Errorf("wakeend: version %d, want %d", ver, version)
	}
	if bins != wakeword.MelBins || n == 0 {
		return nil, fmt.Errorf("wakeend: %d bins, %d templates", bins, n)
	}
	o := 10
	ts := &Templates{}
	for k := 0; k < n; k++ {
		if o+2 > len(b) {
			return nil, errors.New("wakeend: truncated")
		}
		fr := int(binary.LittleEndian.Uint16(b[o:]))
		o += 2
		if fr < 2 || o+fr*bins > len(b) {
			return nil, errors.New("wakeend: truncated")
		}
		t := make([]float32, fr*bins)
		for i := range t {
			t[i] = float32(int8(b[o+i])) / 127
		}
		o += fr * bins
		unitRows(t, bins)
		ts.t = append(ts.t, t)
	}
	if o != len(b) {
		return nil, errors.New("wakeend: trailing bytes")
	}
	return ts, nil
}

// Load reads a .wakeend file.
func Load(path string) (*Templates, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func unitRows(x []float32, bins int) {
	for r := 0; r+bins <= len(x); r += bins {
		var s float64
		for _, v := range x[r : r+bins] {
			s += float64(v) * float64(v)
		}
		k := float32(1 / (math.Sqrt(s) + 1e-6))
		for i := r; i < r+bins; i++ {
			x[i] *= k
		}
	}
}

// feats turns raw mel frames into query features in place: mean removed per
// bin across the frames, each frame unit length. The pipeline's /10+2 is left
// out because neither step can see it.
func feats(mel []float32, frames int) {
	b := wakeword.MelBins
	for j := 0; j < b; j++ {
		var s float64
		for i := 0; i < frames; i++ {
			s += float64(mel[i*b+j])
		}
		m := float32(s / float64(frames))
		for i := 0; i < frames; i++ {
			mel[i*b+j] -= m
		}
	}
	unitRows(mel[:frames*b], b)
}

// lastFrame runs the DTW for one template (dtw.c) and returns the query
// frame where the template's last row is cheapest, and that cheapest cost
// over the template's frame count. c and d are scratch, len >= n*m.
func lastFrame(t, q []float32, m int, c, d []float32) (int, float32) {
	n := len(t) / wakeword.MelBins
	var cost C.float
	at := int(C.em_dtw_last((*C.float)(unsafe.Pointer(&t[0])), C.int(n),
		(*C.float)(unsafe.Pointer(&q[0])), C.int(m),
		(*C.float)(unsafe.Pointer(&c[0])), (*C.float)(unsafe.Pointer(&d[0])), &cost))
	return at, float32(cost) / float32(n)
}

// EndSample returns where the wake word ends, in samples from the start of
// the audio the mel frames came from (frames*MelBins raw values, modified in
// place). Even template counts take the floor of the two middle ends' mean,
// as the reference does.
func (ts *Templates) EndSample(mel []float32, frames int) int {
	end, _ := ts.Match(mel, frames)
	return end
}

// Match is EndSample plus how well the audio matched the word: the median
// over templates of each one's best per-frame cost (0 identical, 1
// unrelated). Nothing acts on it yet; it is logged per wake to judge it as a
// false-wake check (ledger wake-verifier: synthetic wakes <= 0.31, TV
// near-misses >= 0.39 offline, 2026-12-10).
func (ts *Templates) Match(mel []float32, frames int) (end int, cost float32) {
	feats(mel, frames)
	maxN := 0
	for _, t := range ts.t {
		if n := len(t) / wakeword.MelBins; n > maxN {
			maxN = n
		}
	}
	c := make([]float32, maxN*frames)
	d := make([]float32, maxN*frames)
	ends := make([]int, len(ts.t))
	costs := make([]float32, len(ts.t))
	for k, t := range ts.t {
		at, cs := lastFrame(t, mel, frames, c, d)
		ends[k], costs[k] = at*hop+off, cs
	}
	sort.Ints(ends)
	sort.Slice(costs, func(i, j int) bool { return costs[i] < costs[j] })
	h := len(ends) / 2
	if len(ends)%2 == 1 {
		return ends[h], costs[h]
	}
	return (ends[h-1] + ends[h]) / 2, (costs[h-1] + costs[h]) / 2
}

// Finder answers, per wake, how far before the newest ringed sample the wake
// word ended. Safe for concurrent use; one wake at a time.
type Finder struct {
	mu  sync.Mutex
	ts  *Templates
	mel *melnative.Mel
}

// NewFinder builds a finder on its own melspectrogram engine.
func NewFinder(ts *Templates) (*Finder, error) {
	m, err := melnative.New()
	if err != nil {
		return nil, err
	}
	return &Finder{ts: ts, mel: m}, nil
}

// Close frees the melspectrogram engine.
func (f *Finder) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mel.Close()
}

// Lead takes the ringed audio up to and including the crossing frame (16kHz
// mono S16_LE) and returns how long before its end the wake word ended, and
// the match cost (see Match; -1 when no match ran). ok is false when there is
// too little audio or the answer is out of range; the caller keeps its fixed
// lead.
func (f *Finder) Lead(pcm []byte) (lead time.Duration, cost float32, ok bool) {
	n := len(pcm) / 2
	if n < 16000/2 {
		return 0, -1, false
	}
	x := make([]float32, n)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	mel, frames, err := f.mel.Melspec(x)
	if err != nil || frames < 4 {
		return 0, -1, false
	}
	end, cost := f.ts.Match(mel, frames)
	if end > n {
		end = n // the end fell in the crossing frame's last few ms
	}
	lead = time.Duration(n-end) * time.Second / 16000
	if lead > MaxLead {
		return 0, cost, false
	}
	return lead, cost, true
}
