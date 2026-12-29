package opus

import (
	"math"
	"testing"
)

func tone16k(ms int) []byte {
	n := SpeechRate * ms / 1000
	b := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/SpeechRate))
		b[2*i], b[2*i+1] = byte(v), byte(uint16(v)>>8)
	}
	return b
}

// One 80 ms listen frame is one packet, near the bitrate asked for, and
// decodes to 80 ms of the same tone at the same level.
func TestEncodeListenFrames(t *testing.T) {
	e, err := NewEncoder(24000, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	d, _ := NewDecoder(1)
	defer d.Close()
	pcm, bytes := []int16{}, 0
	in := tone16k(2000)
	for ; len(in) >= 2560; in = in[2560:] {
		p, err := e.Encode(in[:2560])
		if err != nil {
			t.Fatal(err)
		}
		bytes += len(p)
		buf := make([]int16, MaxFrame)
		n, err := d.Decode(p, buf)
		if err != nil || n != Rate*80/1000 {
			t.Fatalf("decoded %d samples, %v; want 80 ms", n, err)
		}
		pcm = append(pcm, buf[:n]...)
	}
	if kbps := float64(bytes) * 8 / 2000; kbps > 30 {
		t.Errorf("%.1f kbps, asked for 24", kbps)
	}
	want := 20 * math.Log10(8000.0/32768)
	if got := level(pcm, 1, 0, 440); math.Abs(got-want) > 1.5 {
		t.Errorf("440 Hz came back at %.1f dBFS, want %.1f", got, want)
	}
}

func TestEncodeRefusesWhatOpusHasNoPacketFor(t *testing.T) {
	e, _ := NewEncoder(24000, 5)
	for _, n := range []int{0, 1, 2 * 1279, 2 * 16000} {
		if _, err := e.Encode(make([]byte, n)); err == nil {
			t.Errorf("%d bytes were encoded", n)
		}
	}
	e.Close()
	e.Close()
	if _, err := e.Encode(tone16k(80)); err == nil {
		t.Error("a closed encoder encoded")
	}
}
