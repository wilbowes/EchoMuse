package client

import (
	"encoding/binary"
	"math"
	"os"
	"testing"
)

// toneFrame is 80 ms of 440 Hz at -12 dBFS, frame i of a continuous tone.
func toneFrame(i int) []byte {
	b := make([]byte, vadOwwChunkBytes)
	for k := 0; k < len(b)/2; k++ {
		v := int16(8231 * math.Sin(2*math.Pi*440*float64(i*len(b)/2+k)/16000))
		binary.LittleEndian.PutUint16(b[2*k:], uint16(v))
	}
	return b
}

func TestTurnFramesAreOpusOnlyWhenTheControllerCanDecode(t *testing.T) {
	d := &DataClient{}
	if d.opusTurns() {
		t.Error("Opus with nothing known about the controller")
	}
	c := &ControlClient{}
	d.SetOpusTurns(func() bool { return c.HasFeature(FeatureOpusTurns) })
	if d.opusTurns() {
		t.Error("Opus for a controller that never announced it")
	}
	enc := &turnEncoder{newScorer: silent}
	defer enc.close()
	if enc.frame(d.opusTurns(), 7, 0, toneFrame(0)) != nil || enc.enc != nil {
		t.Error("an older controller was sent, or cost, an encoder")
	}
	c.setFeatures([]string{FeatureOpusTurns})
	f := enc.frame(d.opusTurns(), 7, 3, toneFrame(0))
	if len(f) < 8 || f[0] != frameTypeOpus ||
		binary.BigEndian.Uint32(f[1:]) != 7 || binary.BigEndian.Uint16(f[5:]) != 3 {
		t.Fatalf("bad header: % x", f[:min(len(f), 8)])
	}
	if len(f) > vadOwwChunkBytes/4 {
		t.Errorf("%d bytes for a frame that is %d raw", len(f), vadOwwChunkBytes)
	}
	// Moved to an older controller mid-stream: raw again.
	c.setFeatures(nil)
	if enc.frame(d.opusTurns(), 7, 4, toneFrame(1)) != nil {
		t.Error("still Opus after the controller stopped announcing it")
	}
}

// A new session starts from a reset encoder: its first packet is what a new
// encoder makes, so the controller's reset decoder can read it.
func TestANewSessionResetsTheEncoder(t *testing.T) {
	used, fresh := &turnEncoder{newScorer: silent}, &turnEncoder{newScorer: silent}
	defer used.close()
	defer fresh.close()
	for i := 0; i < 5; i++ {
		used.frame(true, 1, uint16(i), toneFrame(i))
	}
	a, b := used.frame(true, 2, 0, toneFrame(9)), fresh.frame(true, 2, 0, toneFrame(9))
	if string(a) != string(b) {
		t.Error("session 2 carries state from session 1")
	}
}

func TestAFailedEncoderSendsTheRestOfTheStreamRaw(t *testing.T) {
	enc := &turnEncoder{newScorer: silent}
	defer enc.close()
	if enc.frame(true, 1, 0, []byte{1, 2, 3}) != nil {
		t.Fatal("encoded what is not a frame")
	}
	if enc.frame(true, 1, 1, toneFrame(0)) != nil {
		t.Error("went back to Opus in the middle of a turn")
	}
}

// Writes controller/tests/fixtures/opus_turns.bin, which the controller's
// tests decode: session 5 for ten frames, then two bounded turns of five.
// EM_WRITE_FIXTURE=<path> go test -run WriteOpusFixture ./internal/client
func TestWriteOpusFixture(t *testing.T) {
	path := os.Getenv("EM_WRITE_FIXTURE")
	if path == "" {
		t.Skip("set EM_WRITE_FIXTURE to write it")
	}
	var out []byte
	for _, turn := range []struct{ session, frames int }{{5, 10}, {0, 5}, {0, 5}} {
		enc := &turnEncoder{newScorer: silent} // one per mic stream, as streamMic has it
		for i := 0; i < turn.frames; i++ {
			f := enc.frame(true, uint32(turn.session), uint16(i), toneFrame(i))
			out = binary.BigEndian.AppendUint16(out, uint16(len(f)))
			out = append(out, f...)
		}
		enc.close()
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}
