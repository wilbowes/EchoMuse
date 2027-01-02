package cue

import (
	"encoding/base64"
	"encoding/binary"
	"sync"
)

// CustomBank caches short, user-supplied PCM16 mono clips. Samples are
// immutable once published; the speaker may retain them after Get returns.
type CustomBank struct {
	mu        sync.RWMutex
	clips     map[string]customClip
	volume    int
	volumeSet bool
	disabled  map[string]bool
}

type customClip struct {
	encoded string
	samples []float64
}

const MaxCustomBytes = 96000 // 3 seconds at 16 kHz, signed 16-bit mono

// DecodeCustom converts 16 kHz PCM to the 48 kHz speaker rate with linear
// interpolation. Reject invalid or oversized data before allocating buffers.
func DecodeCustom(encoded string) []float64 {
	if len(encoded) == 0 || len(encoded) > MaxCustomBytes*4/3 {
		return nil
	}
	pcm, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(pcm) == 0 || len(pcm) > MaxCustomBytes || len(pcm)%2 != 0 {
		return nil
	}
	n := len(pcm) / 2
	out := make([]float64, n*3)
	for i := 0; i < n; i++ {
		a := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
		b := a
		if i+1 < n {
			b = float64(int16(binary.LittleEndian.Uint16(pcm[(i+1)*2:])))
		}
		for j := 0; j < 3; j++ {
			out[i*3+j] = a + (b-a)*float64(j)/3
		}
	}
	return out
}

func (b *CustomBank) Set(name string, encoded *string) {
	if encoded == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.clips == nil {
		b.clips = make(map[string]customClip)
	}
	if old, ok := b.clips[name]; ok && old.encoded == *encoded {
		return
	}
	samples := DecodeCustom(*encoded)
	if len(samples) == 0 {
		delete(b.clips, name)
		return
	}
	b.clips[name] = customClip{*encoded, samples}
}

func (b *CustomBank) SetEnabled(name string, enabled *bool) {
	if enabled == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled == nil {
		b.disabled = make(map[string]bool)
	}
	b.disabled[name] = !*enabled
}

func (b *CustomBank) SetVolume(volume *int) {
	if volume == nil || *volume < 0 || *volume > 100 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.volume, b.volumeSet = *volume, true
}

func (b *CustomBank) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clips = nil
	b.disabled = nil
	b.volumeSet = false
}

// Get returns a private scaled buffer. At full level leave 6 dB headroom
// because this cue is summed with the already-volume-scaled audio planes.
func (b *CustomBank) Get(name string) ([]float64, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.disabled[name] {
		return nil, false
	}
	clip, ok := b.clips[name]
	if !ok {
		return nil, false
	}
	volume := 70
	if b.volumeSet {
		volume = b.volume
	}
	if volume == 0 {
		return nil, true
	}
	gain := 0.5 * float64(volume) / 100
	out := make([]float64, len(clip.samples))
	for i, s := range clip.samples {
		out[i] = s * gain
	}
	return out, true
}
