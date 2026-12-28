package client

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wilbowes/EchoMuse/internal/aec"
	"github.com/wilbowes/EchoMuse/pkg/board"
)

// replyFrames are the frames the controller's own encoder produced for a
// 48,480-sample reply whose only sound is its last 10 ms (testdata/gen_reply.py).
func replyFrames(t *testing.T) [][]byte {
	t.Helper()
	b, err := os.ReadFile("testdata/reply.pk")
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for len(b) >= 2 {
		n := int(binary.BigEndian.Uint16(b))
		out = append(out, b[2:2+n])
		b = b[2+n:]
	}
	return out
}

const replySamples = 48480

type played struct {
	audio  []byte
	wire   int
	events []string
}

func (p *played) pump(period []byte, wire int) error {
	p.audio = append(p.audio, period...)
	p.wire += wire
	p.events = append(p.events, "period")
	return nil
}

func rms(pcm []byte) float64 {
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		sum += s * s
	}
	return math.Sqrt(sum / float64(len(pcm)/2))
}

func TestAReplyDecodesToWholePeriodsWithItsLastWord(t *testing.T) {
	var p played
	v := newVoiceOpus(p.pump)
	defer v.close()
	wire := 0
	for _, f := range replyFrames(t) {
		if f[0] != frameTypeVoiceOpus {
			t.Fatalf("the controller sent frame type 0x%02x", f[0])
		}
		wire += len(f) - 1
		if err := v.packet(f[1:]); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.end(); err != nil {
		t.Fatal(err)
	}
	if len(p.audio)%voicePeriodBytes != 0 {
		t.Errorf("%d bytes is not whole periods", len(p.audio))
	}
	// 312 samples is the encoder's delay.
	end := (replySamples + 312) * 2
	if len(p.audio) < end {
		t.Fatalf("played %d bytes, the reply ends at %d", len(p.audio), end)
	}
	if got := rms(p.audio[end-480 : end]); got < 2000 {
		t.Errorf("the last 5 ms play at rms %.0f: the end of the reply was cut off", got)
	}
	if p.wire != wire {
		t.Errorf("stats counted %d wire bytes, %d arrived", p.wire, wire)
	}
}

// A decoder carried over would predict the next reply's start from the last
// one's end, and a remainder carried over would play it.
func TestNothingCrossesFromOneReplyToTheNext(t *testing.T) {
	frames := replyFrames(t)
	var p played
	v := newVoiceOpus(p.pump)
	defer v.close()
	play := func() []byte {
		p = played{}
		for _, f := range frames {
			if err := v.packet(f[1:]); err != nil {
				t.Fatal(err)
			}
		}
		if err := v.end(); err != nil {
			t.Fatal(err)
		}
		return p.audio
	}
	if first, second := play(), play(); !bytes.Equal(first, second) {
		t.Error("the same reply played differently the second time")
	}
}

func TestABadPacketIsSkippedAndTheReplyGoesOn(t *testing.T) {
	var p played
	v := newVoiceOpus(p.pump)
	defer v.close()
	if err := v.packet(nil); err == nil {
		t.Error("an empty packet must be refused: libopus reads it as a lost one")
	}
	if err := v.packet([]byte{0xff, 0xff, 0xff}); err != nil {
		t.Fatalf("a packet libopus refuses must not end the reply: %v", err)
	}
	for _, f := range replyFrames(t) {
		if err := v.packet(f[1:]); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.audio) < replySamples*2-voicePeriodBytes {
		t.Errorf("only %d bytes played after a bad packet", len(p.audio))
	}
}

type orderSpeaker struct {
	recordingSpeaker
	got, music played
}

func (s *orderSpeaker) PumpDecoded(b []byte, wire int) error { return s.got.pump(b, wire) }
func (s *orderSpeaker) EndStream()                           { s.got.events = append(s.got.events, "end") }

func (s *orderSpeaker) PumpMusicDecoded(b []byte, wire int) error { return s.music.pump(b, wire) }
func (s *orderSpeaker) EndMusicStream()                           { s.music.events = append(s.music.events, "end") }

// Over a real connection, with music under the reply, frame about: each has
// its own decoder and its own plane. The remainder must reach the speaker before the end
// does, or it opens a new stream that nothing ever closes.
func TestTheLastPeriodArrivesBeforeTheEndOfStream(t *testing.T) {
	frames := replyFrames(t)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		c.ReadMessage() // identify
		for _, f := range frames {
			c.WriteMessage(websocket.BinaryMessage, f)
			c.WriteMessage(websocket.BinaryMessage, append([]byte{frameTypeMusicOpus}, f[1:]...))
		}
		c.WriteMessage(websocket.BinaryMessage, []byte{frameTypeEOS})
		c.WriteMessage(websocket.BinaryMessage, []byte{frameTypeMusicEOS})
		c.UnderlyingConn().Close()
	}))
	defer srv.Close()
	spk := &orderSpeaker{}
	mic := newFanoutMic()
	defer mic.close()
	d := NewDataClient("voice-opus-test", mic, spk, aec.New(board.BiscuitMics().NumMics()))
	done := make(chan error, 1)
	go func() {
		done <- d.connect(context.Background(), "ws://"+strings.TrimPrefix(srv.URL, "http://"))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connect did not return after the link closed")
	}
	for name, got := range map[string]played{"reply": spk.got, "music": spk.music} {
		ev := got.events
		if len(ev) < 2 || ev[len(ev)-1] != "end" || strings.Count(strings.Join(ev, " "), "end") != 1 {
			t.Errorf("%s: speaker saw %v", name, ev)
		}
		if len(got.audio) < replySamples*2 {
			t.Errorf("%s: played %d bytes of %d", name, len(got.audio), replySamples*2)
		}
	}
	if !bytes.Equal(spk.got.audio, spk.music.audio) {
		t.Error("the same packets decoded differently: the decoders are mixed up")
	}
}
