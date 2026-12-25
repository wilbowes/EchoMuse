package sendspin

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"testing"
)

// Chunks from aiosendspin's own FlacEncoder (testdata/gen_flac.py), which is
// what Music Assistant streams with. FLAC is lossless, so the decode must be
// bit-exact against the PCM that went in.
func TestFlacChunksFromTheServerEncoderDecodeBitExact(t *testing.T) {
	raw, err := os.ReadFile("testdata/flac_chunks.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Header string
		Chunks []struct {
			TS   int64
			Data string
		}
		PCM string
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	d, err := newDecoder(streamFormat{Codec: "flac", SampleRate: 48000, Channels: 1, BitDepth: 16, Header: fx.Header})
	if err != nil {
		t.Fatal(err)
	}
	var got []int16
	for i, c := range fx.Chunks {
		b, _ := base64.StdEncoding.DecodeString(c.Data)
		if !flacSync(b) {
			t.Fatalf("chunk %d does not start with a FLAC frame sync", i)
		}
		if got, _, err = d.decode(got, b, false); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
	pcm, _ := base64.StdEncoding.DecodeString(fx.PCM)
	want := len(pcm) / 2
	// The encoder pads its last frame out to the block size on flush.
	if len(got) < want || len(got) > want+4608 {
		t.Fatalf("decoded %d samples from %d in", len(got), want)
	}
	for i, s := range got {
		w := int16(0)
		if i < want {
			w = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
		}
		if s != w {
			t.Fatalf("sample %d: got %d, want %d", i, s, w)
		}
	}
}

// The header is always the spec's 13 bytes, whatever the codec and however
// far ahead the chunk was sent. Byte 9 (send_ahead's top byte) used to pick
// the header length for Opus, and stopped being zero 2^24us (16.78s) ahead.
func TestChunkPayloadSkipsThe13ByteHeaderAtAnyLead(t *testing.T) {
	payloads := map[string][]byte{
		"flac": {0xFF, 0xF8, 0x69, 0x08},
		"opus": opusPackets(t)[3],
		"pcm":  {0x01, 0x02, 0x03, 0x04},
	}
	leads := []uint32{
		0,         // saturated low: the chunk is already late
		250_000,   // a lead MA uses
		1<<24 - 1, // the last lead the old Opus rule read correctly
		1 << 24,   // the first it did not: 16.78s
		20_000_000,
		30_000_000, // MA's in-flight ceiling for a buffered stream
		0xFFFFFFFF, // saturated high
	}
	for codec, p := range payloads {
		for _, ahead := range leads {
			ts, got, err := chunkPayload(audioChunk(12345, ahead, p))
			if err != nil || ts != 12345 || !bytes.Equal(got, p) {
				t.Errorf("%s, send_ahead %dus: ts=%d payload % x (want % x), err=%v",
					codec, ahead, ts, got, p, err)
			}
		}
	}
}

func TestChunkPayloadRefusesAShortChunk(t *testing.T) {
	for _, m := range [][]byte{
		{4, 0, 0},
		{4, 0, 0, 0, 0, 0, 0, 0x30, 0x39, 0xFF, 0xF8, 0x69}, // 12 bytes: 9.1.1's header and a FLAC frame
		audioChunk(1, 250_000, nil),                         // a header with no payload
	} {
		if _, _, err := chunkPayload(m); err == nil {
			t.Errorf("% x: want an error", m)
		}
	}
}

// The device asks for one rate and bit depth. Anything else in a stream/start
// is refused rather than played at the wrong speed.
func TestDecoderRefusesFormatsTheDeviceDidNotAskFor(t *testing.T) {
	for _, f := range []streamFormat{
		{Codec: "flac", SampleRate: 44100, Channels: 1, BitDepth: 16},
		{Codec: "flac", SampleRate: 48000, Channels: 1, BitDepth: 24},
		{Codec: "vorbis", SampleRate: 48000, Channels: 2, BitDepth: 16},
		{Codec: "opus", SampleRate: 44100, Channels: 2, BitDepth: 16},
		{Codec: "flac", SampleRate: 48000, Channels: 6, BitDepth: 16},
	} {
		if _, err := newDecoder(f); !errors.Is(err, errFormat) {
			t.Errorf("%+v: want errFormat, got %v", f, err)
		}
	}
	if _, err := newDecoder(streamFormat{Codec: "flac", SampleRate: 48000, Channels: 1, BitDepth: 16, Header: "bm90IGZsYWM="}); err == nil {
		t.Error("a codec_header that is not a FLAC stream header must be refused")
	}
}

func TestPCMStereoIsDownmixed(t *testing.T) {
	d, err := newDecoder(streamFormat{Codec: "pcm", SampleRate: 48000, Channels: 2, BitDepth: 16})
	if err != nil {
		t.Fatal(err)
	}
	in := []byte{0x10, 0x27, 0xF0, 0xD8, 0x00, 0x10, 0x00, 0x30} // (10000,-10000), (4096,12288)
	got, ch, _ := d.decode(nil, in, false)
	if ch != 1 || len(got) != 2 || got[0] != 0 || got[1] != 8192 {
		t.Errorf("got %v, want [0 8192]", got)
	}
}

// Stereo Opus first (a third of mono FLAC's bytes), mono FLAC for a server
// that cannot encode Opus. aiosendspin keeps the client's order.
func TestFormatsAskForStereoOpusThenMonoFlac(t *testing.T) {
	got := supportedFormats()
	want := []audioFormat{
		{Codec: "opus", Channels: 2, SampleRate: 48000, BitDepth: 16},
		{Codec: "flac", Channels: 1, SampleRate: 48000, BitDepth: 16},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("format %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

// opusPackets reads the opus package's fixture: 1s of stereo, 1kHz left and
// 440Hz right at -12dBFS, encoded by libopus through PyAV as aiosendspin does.
func opusPackets(t *testing.T) [][]byte {
	t.Helper()
	b, err := os.ReadFile("../opus/testdata/tones.pk")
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

// audioChunk is a player audio chunk with the spec's 13-byte header.
func audioChunk(ts int64, sendAhead uint32, p []byte) []byte {
	m := make([]byte, 13, 13+len(p))
	m[0] = 4
	binary.BigEndian.PutUint64(m[1:9], uint64(ts))
	binary.BigEndian.PutUint32(m[9:13], sendAhead)
	return append(m, p...)
}

// A whole stream through the session's decoder, as 10.x sends it: mono out,
// both sides' tones present at the average's level. Half of it is sent more
// than 16.78s ahead, as Music Assistant does once a buffered stream has been
// playing for a while: under the old header rule that half decoded to noise.
func TestOpusStreamDecodesToMono(t *testing.T) {
	d, err := newDecoder(streamFormat{Codec: "opus", SampleRate: 48000, Channels: 2, BitDepth: 16})
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	var pcm []int16
	for i, p := range opusPackets(t) {
		ahead := uint32(250_000)
		if i%2 == 1 {
			ahead = 20_000_000
		}
		_, payload, err := chunkPayload(audioChunk(int64(i)*20000, ahead, p))
		if err != nil {
			t.Fatal(err)
		}
		if pcm, _, err = d.decode(pcm, payload, false); err != nil {
			t.Fatal(err)
		}
	}
	if len(pcm) < 48000 {
		t.Fatalf("%d mono samples, want at least 48000", len(pcm))
	}
	for _, hz := range []float64{1000, 440} {
		if got := toneDb(pcm[len(pcm)/4:len(pcm)*3/4], hz); math.Abs(got-(-18)) > 1 {
			t.Errorf("%gHz at %.1f dBFS, want -18 ±1 (each side at -12, averaged)", hz, got)
		}
	}
}

// reset and close are called on whatever the session holds, nil included.
func TestDecoderResetAndCloseAreSafe(t *testing.T) {
	var nilDec *decoder
	nilDec.reset()
	nilDec.close()
	d, err := newDecoder(streamFormat{Codec: "opus", SampleRate: 48000, Channels: 2, BitDepth: 16})
	if err != nil {
		t.Fatal(err)
	}
	d.reset()
	d.close()
	d.close()
	if _, _, err := d.decode(nil, opusPackets(t)[0], false); err == nil {
		t.Error("decoded after close")
	}
	f, _ := newDecoder(streamFormat{Codec: "flac", SampleRate: 48000, Channels: 1, BitDepth: 16})
	f.reset()
	f.close()
}

// toneDb is the level of one frequency in mono pcm, by Goertzel.
func toneDb(pcm []int16, hz float64) float64 {
	w := 2 * math.Pi * hz / 48000
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range pcm {
		s := float64(v)/32768 + c*s1 - s2
		s2, s1 = s1, s
	}
	return 20 * math.Log10(math.Sqrt(s1*s1+s2*s2-c*s1*s2)/float64(len(pcm))*2)
}
