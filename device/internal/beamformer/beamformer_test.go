package beamformer

import (
	"math/rand"
	"reflect"
	"testing"

	"github.com/wilbowes/EchoMuse/pkg/board"
)

// The tests run on biscuit's array, so they assert what they always did.
var (
	biscuit     = board.BiscuitMics()
	nChannels   = biscuit.Channels
	byteSample  = 3
	frameSize   = nChannels * byteSample
	centreCh    = biscuit.Centre
	echoRefCh   = biscuit.EchoRef
	NumMics     = biscuit.NumMics()
	nDirections = len(biscuit.Perimeter)
)

// warmBeamformer returns a Beamformer with baseline warmed up and a uniform
// noise floor, as if it had been running in a quiet room.
func warmBeamformer(baseline float64) *Beamformer {
	b := New(biscuit)
	b.baselineReady = 100
	for di := 0; di < nDirections; di++ {
		b.energyBaseline[di] = baseline
	}
	return b
}

// TestLockBackPicksPastBurst is the scenario that motivated lock-back:
// the wake word was spoken ~1s ago from direction 2, the fast smoother has
// since decayed and (thanks to a TV) now points at direction 5. Live onset
// selection picks the TV; lock-back must pick the speaker.
func TestLockBackPicksPastBurst(t *testing.T) {
	b := warmBeamformer(1e-6)

	// Fill the ring with baseline-level noise…
	for i := 0; i < historyPeriods; i++ {
		for di := 0; di < nDirections; di++ {
			b.energyHistory[i][di] = 1e-6
		}
	}
	b.historyCount = historyPeriods

	// …with a wake-word burst on direction 2, ~10 periods long, in the
	// middle of the window (well before "now").
	for i := 20; i < 30; i++ {
		b.energyHistory[i][2] = 5e-4
	}

	// TV on direction 5: elevated steady energy in both the ring and the
	// live smoother — loud in absolute terms, but not a burst relative to
	// its own baseline.
	b.energyBaseline[5] = 4e-4
	for i := 0; i < historyPeriods; i++ {
		b.energyHistory[i][5] = 5e-4
	}
	b.energySmooth[5] = 5e-4 // live smoother points at the TV
	b.energySmooth[2] = 2e-6 // speaker's onset has decayed

	b.Lock(true)

	if b.lockedChannel != b.directionToChannel[2] {
		t.Fatalf("lock-back picked ch%d, want ch%d (direction 2 burst)",
			b.lockedChannel, b.directionToChannel[2])
	}
}

// TestLockFallsBackToOnsetRatioWithoutHistory — fresh start: baseline warm
// (carried into the ready state quickly) but ring not yet populated. Must
// use the live onset ratio, not a zero-filled ring.
func TestLockFallsBackToOnsetRatioWithoutHistory(t *testing.T) {
	b := warmBeamformer(1e-6)
	b.historyCount = 0
	b.energySmooth[4] = 3e-4 // live onset on direction 4

	b.Lock(true)

	if b.lockedChannel != b.directionToChannel[4] {
		t.Fatalf("fallback picked ch%d, want ch%d (live onset direction 4)",
			b.lockedChannel, b.directionToChannel[4])
	}
}

// TestLockDisabledIsNoOp — beamforming off must leave the channel unlocked
// (ch6 omni output path).
func TestLockDisabledIsNoOp(t *testing.T) {
	b := warmBeamformer(1e-6)
	b.historyCount = historyPeriods
	b.energyHistory[0][3] = 1.0

	b.Lock(false)

	if b.lockedChannel != -1 {
		t.Fatalf("Lock(false) locked to ch%d, want unlocked (-1)", b.lockedChannel)
	}
}

// TestBurstRatioTopNMean checks the allocation-free partial selection:
// history 1..64 on direction 0 → top 8 are 57..64, mean 60.5.
func TestBurstRatioTopNMean(t *testing.T) {
	b := warmBeamformer(1.0)
	for i := 0; i < historyPeriods; i++ {
		b.energyHistory[i][0] = float64(i + 1)
	}
	b.historyCount = historyPeriods

	got := b.burstRatio(0)
	want := 60.5 // mean of 57..64, baseline 1.0
	if got != want {
		t.Fatalf("burstRatio = %v, want %v", got, want)
	}
}

// TestBurstRatioPartialHistory — fewer samples than burstTopN averages what
// exists instead of diluting with zeros.
func TestBurstRatioPartialHistory(t *testing.T) {
	b := warmBeamformer(1.0)
	b.energyHistory[0][0] = 4.0
	b.energyHistory[1][0] = 2.0
	b.historyCount = 2

	got := b.burstRatio(0)
	want := 3.0
	if got != want {
		t.Fatalf("burstRatio = %v, want %v", got, want)
	}
}

// ─── Hardware echo reference (#385) ───────────────────────────────────────────

// raw9 builds one period of 9-channel S24_3LE with a per-channel constant, so
// each channel is identifiable by value alone.
func raw9(frames int, valueFor func(ch int) int32) []byte {
	buf := make([]byte, frames*frameSize)
	for f := 0; f < frames; f++ {
		for ch := 0; ch < nChannels; ch++ {
			v := valueFor(ch)
			b := f*frameSize + ch*byteSample
			buf[b] = byte(v)
			buf[b+1] = byte(v >> 8)
			buf[b+2] = byte(v >> 16)
		}
	}
	return buf
}

func TestEchoRefReadsChannel8(t *testing.T) {
	b := New(biscuit)
	// Every channel gets a distinct value; ch8 gets one we can recognise.
	raw := raw9(periodFrames, func(ch int) int32 {
		if ch == echoRefCh {
			return 0x200000 // +2097152 of 2^23 → 8192 after the 24→16 shift
		}
		return int32(ch) << 12
	})
	out := b.EchoRef(raw)
	if len(out) != periodFrames*2 {
		t.Fatalf("expected %d bytes, got %d", periodFrames*2, len(out))
	}
	got := int16(uint16(out[0]) | uint16(out[1])<<8)
	if got != 8192 {
		t.Fatalf("EchoRef read the wrong channel or gain: got %d, want 8192", got)
	}
}

// TestEchoRefIsUnityGain is the one that matters. Mic extraction applies
// micGainDb (+24dB by default) pre-truncation because speech sits at about
// -70dBFS. The reference is the playback stream at full digital scale — it
// measured -7.3dBFS on hardware — and the same gain on that is 17dB of hard
// clipping, which does not merely cancel badly: it teaches the adaptive
// filter a distorted echo path.
func TestEchoRefIsUnityGain(t *testing.T) {
	b := New(biscuit)
	// Near full scale on ch8. Any gain above unity clamps this.
	raw := raw9(periodFrames, func(ch int) int32 {
		if ch == echoRefCh {
			return 0x7F0000 >> 0 // 8323072 — close to the 2^23 ceiling
		}
		return 0
	})
	out := b.EchoRef(raw)
	got := int16(uint16(out[0]) | uint16(out[1])<<8)
	if got == 32767 || got == -32768 {
		t.Fatalf("reference clipped at %d — EchoRef must extract at unity gain", got)
	}
	if b.ClippedSamples() != 0 {
		t.Fatalf("reference extraction clipped %d samples", b.ClippedSamples())
	}
}

func TestEchoRefRejectsShortBuffer(t *testing.T) {
	b := New(biscuit)
	if out := b.EchoRef(make([]byte, frameSize-1)); out != nil {
		t.Fatal("a short period must report no reference, not a partial one")
	}
}

func TestWakeMicSelectsUnlockedChannel(t *testing.T) {
	b := New(biscuit)
	for _, c := range []struct{ mic, want int }{{0, centreCh}, {1, 0}, {3, 2}, {6, 5}, {7, centreCh}, {-1, centreCh}} {
		b.SetWakeMic(c.mic)
		if got := b.omniChannel(); got != c.want {
			t.Errorf("wakeMic %d: channel %d, want %d", c.mic, got, c.want)
		}
	}
}

// The dashboard's Pickup pictures light the microphone each preset uses: Front
// sends 180 (6 o'clock) and Rear 0. On seven mics both fall between two, and
// the first wins. config_copy.test.mjs holds the pictures to the same pairs.
func TestFrontAndRearMicrophones(t *testing.T) {
	donut := board.MicArray{Channels: 4, Centre: -1, EchoRef: -1,
		Perimeter: []board.Mic{{Ch: 1, Angle: 90}, {Ch: 2, Angle: 180}, {Ch: 3, Angle: 270}, {Ch: 0, Angle: 0}}}
	for _, c := range []struct {
		name        string
		mics        board.MicArray
		front, rear int // MK numbers
	}{{"biscuit", biscuit, 4, 1}, {"donut", donut, 2, 4}} {
		b := New(c.mics)
		if got := b.nearestDirection(180) + 1; got != c.front {
			t.Errorf("%s: Front uses MK%d, want MK%d", c.name, got, c.front)
		}
		if got := b.nearestDirection(0) + 1; got != c.rear {
			t.Errorf("%s: Rear uses MK%d, want MK%d", c.name, got, c.rear)
		}
	}
}

// MicChannels hands the canceller every microphone, in channel order, at the
// mic gain, and the entry for the microphone in use IS what Process returned
// (#814). OutputChannel must name that microphone in every state, or the
// canceller reports and returns the wrong one.
func TestMicChannelsCarriesEveryMicrophone(t *testing.T) {
	raw := raw9(periodFrames, func(ch int) int32 { return int32(ch+1) << 16 })
	sample := func(b []byte) int16 { return int16(uint16(b[0]) | uint16(b[1])<<8) }

	for _, tc := range []struct {
		name    string
		prepare func(*Beamformer)
		steer   float64
		want    int
	}{
		{"unlocked, centre", func(*Beamformer) {}, -1, centreCh},
		{"unlocked, wake microphone 3", func(b *Beamformer) { b.SetWakeMic(3) }, -1, 2},
		{"locked", func(b *Beamformer) { b.lockedChannel = 4 }, -1, 4},
		{"locked, fixed beam at 90 degrees", func(b *Beamformer) { b.lockedChannel = 4 }, 90, 2},
		{"unlocked ignores the fixed beam", func(*Beamformer) {}, 90, centreCh},
	} {
		b := New(biscuit)
		tc.prepare(b)
		mono, _ := b.Process(raw, tc.steer, 2.0)
		sel := b.OutputChannel(tc.steer)
		if sel != tc.want {
			t.Errorf("%s: OutputChannel = ch%d, want ch%d", tc.name, sel, tc.want)
			continue
		}
		mics := b.MicChannels(raw, 2.0, sel, mono)
		if len(mics) != NumMics {
			t.Fatalf("%s: %d microphones, want %d", tc.name, len(mics), NumMics)
		}
		if &mics[sel][0] != &mono[0] {
			t.Errorf("%s: the microphone in use is not the buffer Process returned", tc.name)
		}
		for ch, m := range mics {
			if len(m) != periodFrames*2 {
				t.Fatalf("%s: ch%d is %d bytes, want %d", tc.name, ch, len(m), periodFrames*2)
			}
			// (ch+1)<<16 at gain 2 is (ch+1)*512 after the 24-to-16 shift.
			if got, want := sample(m), int16((ch+1)*512); got != want {
				t.Errorf("%s: ch%d reads %d, want %d", tc.name, ch, got, want)
			}
		}
	}
}

// ClippedSamples describes the audio in use: six more microphones extracted
// for the canceller must not multiply it.
func TestMicChannelsDoesNotCountClipping(t *testing.T) {
	b := New(biscuit)
	raw := raw9(periodFrames, func(int) int32 { return 0x7fffff })
	mono, _ := b.Process(raw, -1, 16.0)
	want := b.ClippedSamples()
	if want != periodFrames {
		t.Fatalf("the microphone in use clipped %d samples, want %d", want, periodFrames)
	}
	b.MicChannels(raw, 16.0, centreCh, mono)
	if got := b.ClippedSamples(); got != want {
		t.Fatalf("extracting the other microphones moved the clipped count from %d to %d", want, got)
	}
}

// A board with no centre microphone listens on its first edge one, and every
// direction reads its own channel however the channels are ordered round the
// edge: the Dot 3's run ch1, ch2, ch3, ch0 clockwise.
func TestArrayWithoutACentreMicrophone(t *testing.T) {
	a := board.MicArray{Channels: 4, Centre: -1, EchoRef: -1,
		Perimeter: []board.Mic{{Ch: 1, Angle: 45}, {Ch: 2, Angle: 135}, {Ch: 3, Angle: 225}, {Ch: 0, Angle: 315}}}
	b := New(a)
	if b.NumMics() != 4 {
		t.Fatalf("%d microphones, want 4", b.NumMics())
	}
	for _, c := range []struct{ mic, want int }{{0, 1}, {1, 1}, {2, 2}, {4, 0}, {5, 1}, {-1, 1}} {
		b.SetWakeMic(c.mic)
		if got := b.omniChannel(); got != c.want {
			t.Errorf("wakeMic %d: channel %d, want %d", c.mic, got, c.want)
		}
	}
	raw := make([]byte, periodFrames*4*byteSample)
	for f := 0; f < periodFrames; f++ {
		for ch := 0; ch < 4; ch++ {
			v := int32(ch+1) << 16
			o := (f*4 + ch) * byteSample
			raw[o], raw[o+1], raw[o+2] = byte(v), byte(v>>8), byte(v>>16)
		}
	}
	b.decodeChannels(raw)
	for d, m := range a.Perimeter {
		if got, want := b.chanBuf[d][0], float32(m.Ch+1)/128; got != want {
			t.Errorf("direction %d read %v, want ch%d's %v", d, got, m.Ch, want)
		}
	}
	if b.EchoRef(raw) != nil {
		t.Error("a frame with no loopback must report no reference")
	}
	if got := b.OutputChannel(-1); got != 1 {
		t.Errorf("unlocked output ch%d, want ch1", got)
	}
}

// Crumpet listens on ch2 by Vol- when wakeMic is 0; donut keeps its first edge
// mic (ch1). An explicit choice wins, and 0 or anything out of range returns
// to the board's default.
func TestDot3DefaultWakeMicIsVolMinus(t *testing.T) {
	for _, c := range []struct {
		b    *board.Board
		want int
	}{{board.Donut, 1}, {board.Crumpet, 2}} {
		bf := New(c.b.Hardware.Mics)
		if got := bf.omniChannel(); got != c.want {
			t.Errorf("%s default wakeMic=0: ch%d, want ch%d", c.b.ID, got, c.want)
		}
		if got := bf.OutputChannel(-1); got != c.want {
			t.Errorf("%s unlocked output: ch%d, want ch%d", c.b.ID, got, c.want)
		}
		for _, m := range []struct{ mic, want int }{
			{1, 1}, {0, c.want}, {4, 0}, {-1, c.want}, {3, 3}, {5, c.want}, {4, 0}, {6, c.want},
		} {
			bf.SetWakeMic(m.mic)
			if got := bf.omniChannel(); got != m.want {
				t.Errorf("%s wakeMic=%d: ch%d, want ch%d", c.b.ID, m.mic, got, m.want)
			}
		}
	}
}

// S32_LE carries the same 24 bits in the top three bytes of four, so a value
// reads the same as S24_3LE does, the low byte (always 0 on the Dot 3) is
// ignored, and extraction and decoding agree.
func TestS32SamplesReadAsTheirTop24Bits(t *testing.T) {
	a := board.MicArray{Channels: 4, Format: board.S32LE, Centre: -1, EchoRef: -1,
		Perimeter: []board.Mic{{Ch: 1, Angle: 45}, {Ch: 2, Angle: 135}, {Ch: 3, Angle: 225}, {Ch: 0, Angle: 315}}}
	b := New(a)
	raw := make([]byte, periodFrames*4*4)
	for f := 0; f < periodFrames; f++ {
		for ch := 0; ch < 4; ch++ {
			v := uint32(int32(-(ch+1))<<16)<<8 | 0x5a // 24 bits of -(ch+1)<<16, junk below
			o := (f*4 + ch) * 4
			raw[o], raw[o+1], raw[o+2], raw[o+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
		}
	}
	b.decodeChannels(raw)
	for d, m := range a.Perimeter {
		if got, want := b.chanBuf[d][0], -float32(m.Ch+1)/128; got != want {
			t.Errorf("direction %d decoded %v, want %v", d, got, want)
		}
	}
	mono, _ := b.Process(raw, -1, 1.0)
	if len(mono) != periodFrames*2 {
		t.Fatalf("%d bytes, want %d", len(mono), periodFrames*2)
	}
	// ch1 (the wake mic, no centre) is -(2<<16) of 2^23: -512 after 24-to-16.
	if got := int16(uint16(mono[0]) | uint16(mono[1])<<8); got != -512 {
		t.Errorf("ch1 extracted %d, want -512", got)
	}
}

// ─── Analysis timebase ────────────────────────────────────────────────────────

// burst is a stretch of louder audio on one direction's microphone.
type burst struct {
	at, dur float64 // seconds
	dir     int
	gain    int32
}

// scene renders seconds of 9-channel S24_3LE: low white noise on every
// microphone plus the given bursts. Deterministic, so two renders are
// byte-identical.
func scene(seconds float64, bursts ...burst) []byte {
	frames := int(seconds * sampleRate)
	rng := rand.New(rand.NewSource(1))
	buf := make([]byte, frames*frameSize)
	for f := 0; f < frames; f++ {
		t := float64(f) / sampleRate
		for ch := 0; ch < nChannels; ch++ {
			v := int32(rng.NormFloat64() * 2000)
			for _, bu := range bursts {
				if ch == biscuit.Perimeter[bu.dir].Ch && t >= bu.at && t < bu.at+bu.dur {
					v *= bu.gain
				}
			}
			b := f*frameSize + ch*byteSample
			buf[b], buf[b+1], buf[b+2] = byte(v), byte(v>>8), byte(v>>16)
		}
	}
	return buf
}

// feed hands raw to b in chunks of the given frame counts, cycled.
func feed(b *Beamformer, raw []byte, chunks ...int) {
	for i := 0; len(raw) > 0; i++ {
		n := chunks[i%len(chunks)] * frameSize
		if n > len(raw) {
			n = len(raw)
		}
		b.Process(raw[:n], -1, 1.0)
		raw = raw[n:]
	}
}

// The mic delivers 2560-frame batches; the constants count 512-frame
// periods. Any buffer size must leave identical analysis state, or the time
// constants depend on how ALSA happens to batch (they ran 5x long until
// 2026-11 for exactly this reason).
func TestAnalysisIndependentOfBufferSize(t *testing.T) {
	raw := scene(6, burst{4.2, 0.6, 2, 20})
	ref := New(biscuit)
	feed(ref, raw, 512)
	for _, chunks := range [][]int{{2560}, {300, 1024, 2560, 700, 1}, {5120}} {
		b := New(biscuit)
		feed(b, raw, chunks...)
		if b.baselineReady != ref.baselineReady || b.historyCount != ref.historyCount ||
			b.historyIdx != ref.historyIdx {
			t.Fatalf("chunks %v: ready=%d count=%d idx=%d, want %d %d %d", chunks,
				b.baselineReady, b.historyCount, b.historyIdx,
				ref.baselineReady, ref.historyCount, ref.historyIdx)
		}
		for di := 0; di < nDirections; di++ {
			if b.energySmooth[di] != ref.energySmooth[di] || b.energyBaseline[di] != ref.energyBaseline[di] {
				t.Fatalf("chunks %v dir %d: smooth/baseline differ from 512-frame feed", chunks, di)
			}
			for i := range b.energyHistory {
				if b.energyHistory[i][di] != ref.energyHistory[i][di] {
					t.Fatalf("chunks %v dir %d: history[%d] differs", chunks, di, i)
				}
			}
		}
	}
}

// A wake word anywhere within a 160ms batch, including the tail the old code
// never decoded, must lock to the speaker — and a louder voice elsewhere in
// the room 5s earlier must not win. The window is ~2s; it was 10.24s until
// 2026-11, and picked the earlier voice.
func TestLockBackFindsWakeAtAnyBatchOffset(t *testing.T) {
	const speaker, other = 2, 5
	for _, off := range []int{0, 100, 1000, 2400} {
		wakeAt := 17.6 + float64(off)/sampleRate // a batch boundary
		raw := scene(wakeAt+0.9, burst{12, 0.6, other, 40}, burst{wakeAt, 0.6, speaker, 20})
		b := New(biscuit)
		feed(b, raw, 2560)
		b.Lock(true)
		if want := biscuit.Perimeter[speaker].Ch; b.lockedChannel != want {
			t.Fatalf("offset %d: locked ch%d, want ch%d", off, b.lockedChannel, want)
		}
	}
}

// Warm-up and the lock-back window are 100 and 64 periods of 32ms: 3.2s and
// 2.05s of audio, not of Process calls.
func TestWarmupAndWindowInAudioTime(t *testing.T) {
	b := New(biscuit)
	feed(b, scene(3.1), 2560)
	if b.baselineReady >= 100 {
		t.Fatalf("baseline ready after 3.1s (%d periods)", b.baselineReady)
	}
	feed(b, scene(0.2), 2560)
	if b.baselineReady != 100 || b.historyCount != historyPeriods {
		t.Fatalf("after 3.3s: ready=%d history=%d, want 100 and %d",
			b.baselineReady, b.historyCount, historyPeriods)
	}
}

// The reported angle is the microphone in use, even when another direction
// is louder: the LED arc must not point away from the audio.
func TestAngleIsLockedMicrophone(t *testing.T) {
	b := warmBeamformer(1e-6)
	b.lockedChannel = b.directionToChannel[2]
	b.energySmooth[5] = 1.0
	raw := scene(0.16)
	if _, angle := b.Process(raw, -1, 1.0); angle != b.candidateAngles[2] {
		t.Fatalf("angle %.0f, want %.0f (locked direction 2)", angle, b.candidateAngles[2])
	}
	if _, angle := b.Process(raw, b.candidateAngles[4], 1.0); angle != b.candidateAngles[4] {
		t.Fatalf("fixed beam: angle %.0f, want %.0f", angle, b.candidateAngles[4])
	}
}

// SpreadChannels starts from the last turn's microphone and goes round the
// array evenly; before any lock it starts from the first direction.
func TestSpreadChannelsStartsFromTheLastLock(t *testing.T) {
	a := board.MicArray{Channels: 4, Format: board.S32LE, Centre: -1, EchoRef: -1,
		Perimeter: []board.Mic{{Ch: 1, Angle: 0}, {Ch: 2, Angle: 90}, {Ch: 3, Angle: 180}, {Ch: 0, Angle: 270}}}
	b := New(a)
	if got := b.SpreadChannels(4); !reflect.DeepEqual(got, []int{1, 2, 3, 0}) {
		t.Fatalf("before a lock: %v", got)
	}
	b.lastLockedDir = 2
	if got := b.SpreadChannels(4); !reflect.DeepEqual(got, []int{3, 0, 1, 2}) {
		t.Fatalf("after locking direction 2: %v", got)
	}
	if got := b.SpreadChannels(2); !reflect.DeepEqual(got, []int{3, 1}) {
		t.Fatalf("two, evenly spaced: %v", got)
	}
	if got := b.SpreadChannels(9); len(got) != 4 {
		t.Fatalf("more than the array has: %v", got)
	}
}
