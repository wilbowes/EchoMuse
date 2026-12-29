// Package beamformer implements directional mic selection over a board's
// microphone array.
//
// # Mic geometry
//
// The array is the board's (pkg/board MicArray): its edge microphones with
// their angles, the centre one if it has one, and any loopback channel in the
// same frame. Biscuit's, confirmed empirically 2026-05:
//
//	Ch0 → MK1 → 330°  (11 o'clock)
//	Ch1 → MK2 →  30°  ( 1 o'clock)
//	Ch2 → MK3 →  90°  ( 3 o'clock)
//	Ch3 → MK4 → 150°  ( 5 o'clock)
//	Ch4 → MK5 → 210°  ( 7 o'clock)
//	Ch5 → MK6 → 270°  ( 9 o'clock)
//	Ch6 → MK7 → centre (omnidirectional)
//	Ch7 → playback echo reference, LEFT  (the driver never plays this side)
//	Ch8 → playback echo reference, RIGHT (what the driver actually emits)
//
// # Algorithm
//
// Direction estimation always runs — smoothers update on every Process() call
// regardless of BeamformingEnabled. This keeps the baseline warm so Lock()
// gets a meaningful onset ratio the instant beamforming is turned on.
//
// Output channel is determined by lock state, not by the config flag:
//   - Unlocked: the wake microphone, the centre one unless wakeMic picks an
//     edge one. Covers OWW listening and any turn where Lock() was a no-op
//     (beamforming disabled).
//   - Locked: the perimeter mic selected at Lock() time, or the mic nearest
//     to BeamAngle if a fixed steering direction is configured.
//
// BeamformingEnabled only gates Lock() — if false, Lock() is a no-op and
// the device stays on the wake microphone for both OWW and voice turns.
//
// # Direction estimation
//
// Two parallel smoothers run continuously:
//
//   - energySmooth (α=0.9, ~320ms): fast, tracks speech onset
//   - energyBaseline (α=0.995, ~10s): slow, tracks steady background noise
//
// At Lock() time, the direction with the highest ratio of energySmooth to
// energyBaseline is selected. This picks the direction that just had a
// sudden energy increase (speech onset) rather than the direction with the
// highest absolute energy (TV, fan, etc.).
//
// Direction is also exposed for LED ring visualisation.
package beamformer

import (
	"log"
	"math"

	"github.com/wilbowes/EchoMuse/pkg/board"
)

const (
	// ALSA stream parameters — must match pcm_microphone.go
	sampleRate   = 16000
	periodFrames = 512

	// Smoothing constants. Every constant below counts 512-frame ANALYSIS
	// periods, which Process cuts out of whatever it is handed: the mic
	// arrives in 2560-frame (160ms) batches, and stepping these once per
	// call stretched every time constant 5x (see Process).
	smoothAlpha   = 0.9   // fast smoother (~320ms time constant at 32ms/period)
	baselineAlpha = 0.995 // slow smoother (~10s time constant) — tracks background noise

	// Lock-back window. Controller-side wake detection lands 300–500ms
	// after the wake word ends, by which time the fast smoother's onset
	// spike has largely decayed — selecting on the *present* picks a mic
	// unrelated to the speaker. Instead Lock() looks back over a ring of
	// per-direction period energies covering the whole wake word plus the
	// detection latency, and scores each direction by its energy burst
	// within that window relative to its noise baseline.
	historyPeriods = 64 // ~2.0s at 32ms/period
	burstTopN      = 8  // periods averaged for a direction's burst (~256ms)
)

// Beamformer holds direction estimation state and locked mic selection.
type Beamformer struct {
	// The array, from the board. A direction is an index into perimeter:
	// candidateAngles[d] is its angle and directionToChannel[d] its channel.
	nDirections        int
	nMics              int
	frameSize          int // bytes per frame, every channel
	sampleBytes        int // bytes per sample: 3 for S24_3LE, 4 for S32_LE
	centreCh           int // -1 when the board has no centre microphone
	echoRefCh          int // -1 when the frame carries no loopback
	candidateAngles    []float64
	directionToChannel []int

	// energySmooth: fast EWMA of per-direction HF energy (~320ms time constant).
	// Tracks speech onset.
	energySmooth []float64

	// energyBaseline: slow EWMA of per-direction HF energy (~10s time constant).
	// Tracks steady background noise (TV, fan, etc.).
	energyBaseline []float64

	// baselineReady counts periods until baseline is initialised (~3.2s warmup).
	baselineReady int

	// energyHistory is a ring of per-period, per-direction HF energies —
	// the lock-back window (see constants above). Written every Process()
	// period while unlocked; frozen during a locked turn so a follow-up
	// continuation lock still sees the window around the last utterance
	// rather than only what came after it.
	energyHistory [historyPeriods][]float64
	historyIdx    int
	historyCount  int

	// wakeMic selects the unlocked output: 0 = the centre microphone, 1-N =
	// the edge microphones in steering order (MK1-MK6 on biscuit). Set from
	// the streaming goroutine that calls Process, so it needs no lock.
	wakeMic int

	// lockedChannel is the ALSA channel selected at gate open.
	// -1 means unlocked (use live best-direction selection).
	lockedChannel int
	lastLockedDir int // direction index of the most recent Lock, -1 before any

	// clippedSamples counts output samples clamped to int16 range by the
	// mic gain in extractChannel. Only touched from the mic goroutine
	// (Process and the diagnostics that read it) — no synchronisation.
	clippedSamples uint64

	// Reusable per-period analysis buffers (§3.5, 2026-07-07): decode +
	// band-diff previously allocated ~24kB of garbage every 32ms period
	// (~750kB/s of GC pressure on the A53) just to keep the smoothers
	// warm. Only the analysis path reuses buffers — extractChannel still
	// returns a fresh allocation per period because data.go's preroll
	// ring retains those slices across periods.
	chanBuf [][]float32
	hfBuf   [][]float32

	// carry holds the frames of a buffer that did not fill a whole analysis
	// period, completed by the next call, so any buffer size yields the
	// same periods. Capacity is one period, allocated in New.
	carry []byte

	// micBuf holds the microphones MicChannels extracts beside the one in
	// use, reused across periods: nothing keeps them past the canceller.
	micBuf [][]byte

	// point is where the ring points (pointer.go), nil on a board whose
	// array has not been measured: there it shows the locked microphone.
	point *pointer
	// playing is NotePlaying's last word.
	playing bool
}

// New creates a Beamformer for a board's microphone array.
func New(a board.MicArray) *Beamformer {
	n := len(a.Perimeter)
	b := &Beamformer{
		lockedChannel:      -1,
		lastLockedDir:      -1,
		nDirections:        n,
		nMics:              a.NumMics(),
		frameSize:          a.Channels * a.Format.Bytes(),
		sampleBytes:        a.Format.Bytes(),
		centreCh:           a.Centre,
		echoRefCh:          a.EchoRef,
		candidateAngles:    make([]float64, n),
		directionToChannel: make([]int, n),
		energySmooth:       make([]float64, n),
		energyBaseline:     make([]float64, n),
		chanBuf:            make([][]float32, n),
		hfBuf:              make([][]float32, n),
		micBuf:             make([][]byte, a.NumMics()),
	}
	b.carry = make([]byte, 0, periodFrames*b.frameSize)
	for d, m := range a.Perimeter {
		b.candidateAngles[d], b.directionToChannel[d] = m.Angle, m.Ch
		b.chanBuf[d] = make([]float32, periodFrames)
		b.hfBuf[d] = make([]float32, periodFrames)
	}
	b.point = newPointer(b.candidateAngles, a.RadiusMm)
	for i := range b.energyHistory {
		b.energyHistory[i] = make([]float64, n)
	}
	return b
}

// NumMics is how many channels of each frame are microphones.
func (b *Beamformer) NumMics() int { return b.nMics }

// sampleOff is where channel ch's 24 bits start in a frame. An S32_LE sample
// carries them in its top three bytes, so it is read as S24_3LE one byte in.
func (b *Beamformer) sampleOff(ch int) int {
	return ch*b.sampleBytes + b.sampleBytes - 3
}

// Lock selects the mic with the highest energy onset relative to its noise
// floor baseline and holds it until Unlock.
//
// enabled is the BeamformingEnabled config flag. If false, Lock() is a no-op
// and the beamformer continues outputting the wake mic. This means the
// config flag only gates directional selection — not whether smoothers run.
// Smoothers always run so the baseline is warm if beamforming is later enabled.
//
// Using onset ratio rather than absolute energy means a voice in a quiet
// direction beats a TV in a loud direction. Falls back to raw smooth energy
// if the baseline hasn't warmed up yet (~3s after start), since onset ratios
// are meaningless when energyBaseline is near zero.
func (b *Beamformer) Lock(enabled bool) {
	if !enabled {
		// Beamforming disabled — stay on the wake mic (lockedChannel remains -1).
		// Smoothers are still running, so if beamforming is turned on later
		// the baseline will already be warmed up.
		log.Printf("[beam] Lock() called but beamforming disabled — staying on ch%d", b.omniChannel())
		return
	}
	if b.lockedChannel >= 0 {
		return
	}

	best := 0
	var bestScore float64
	switch {
	case b.baselineReady >= 100 && b.historyCount >= burstTopN*2:
		// Lock-back: score each direction by its energy burst within the
		// recorded window (which contains the wake word) relative to its
		// baseline. Immune to the detection latency that made live onset
		// ratios pick a decayed, often unrelated direction.
		bestScore = b.burstRatio(0)
		for di := 1; di < b.nDirections; di++ {
			r := b.burstRatio(di)
			if r > bestScore {
				bestScore = r
				best = di
			}
		}
		log.Printf("[beam] locked to ch%d (%.0f°) burst_ratio=%.2f (lock-back over %d periods)",
			b.directionToChannel[best], b.candidateAngles[best], bestScore, b.historyCount)
	case b.baselineReady >= 100:
		// History not populated yet (fresh start) — live onset ratio.
		bestScore = b.onsetRatio(0)
		for di := 1; di < b.nDirections; di++ {
			r := b.onsetRatio(di)
			if r > bestScore {
				bestScore = r
				best = di
			}
		}
		log.Printf("[beam] locked to ch%d (%.0f°) onset_ratio=%.2f",
			b.directionToChannel[best], b.candidateAngles[best], bestScore)
	default:
		// Baseline not ready — use raw smooth energy to avoid picking a
		// direction based on a near-zero baseline inflating the ratio
		bestScore = b.energySmooth[0]
		for di := 1; di < b.nDirections; di++ {
			if b.energySmooth[di] > bestScore {
				bestScore = b.energySmooth[di]
				best = di
			}
		}
		log.Printf("[beam] locked to ch%d (%.0f°) energy=%.4f (baseline not ready)",
			b.directionToChannel[best], b.candidateAngles[best], bestScore)
	}

	b.lockedChannel = b.directionToChannel[best]
	b.lastLockedDir = best
	if b.point != nil {
		b.point.start()
	}
}

// SpreadChannels returns n perimeter microphones spaced evenly round the
// array, starting from the direction the last turn locked to (the talker's,
// as far as the device knows) or the first direction before any lock.
func (b *Beamformer) SpreadChannels(n int) []int {
	if n <= 0 || b.nDirections == 0 {
		return nil
	}
	n = min(n, b.nDirections)
	start := max(b.lastLockedDir, 0)
	out := make([]int, n)
	for i := range out {
		out[i] = b.directionToChannel[(start+i*b.nDirections/n)%b.nDirections]
	}
	return out
}

// onsetRatio returns energySmooth[di] / energyBaseline[di].
// High ratio = sudden energy increase = likely speech onset.
func (b *Beamformer) onsetRatio(di int) float64 {
	baseline := b.energyBaseline[di]
	if baseline < 1e-10 {
		return b.energySmooth[di]
	}
	return b.energySmooth[di] / baseline
}

// burstRatio returns direction di's burst energy over the lock-back window
// divided by its noise baseline. Burst = mean of the top burstTopN period
// energies in the ring — a peak statistic, so it finds the wake word
// wherever it sits in the window without needing exact alignment, and a
// single glitch period can't dominate the way a plain max would.
func (b *Beamformer) burstRatio(di int) float64 {
	n := b.historyCount
	if n > historyPeriods {
		n = historyPeriods
	}
	// Partial selection of the top burstTopN values — n is at most 64 and
	// this runs once per direction per Lock(), so O(n·topN) is fine and
	// allocation-free.
	var top [burstTopN]float64
	for i := 0; i < n; i++ {
		v := b.energyHistory[i][di]
		for j := 0; j < burstTopN; j++ {
			if v > top[j] {
				v, top[j] = top[j], v
			}
		}
	}
	count := burstTopN
	if n < burstTopN {
		count = n
	}
	var burst float64
	for j := 0; j < count; j++ {
		burst += top[j]
	}
	burst /= float64(count)

	baseline := b.energyBaseline[di]
	if baseline < 1e-10 {
		return burst
	}
	return burst / baseline
}

// SetWakeMic picks the mic the unlocked path reads: 0 = centre, 1-N = the
// edge microphones in steering order. Anything else keeps the centre. Call
// from the goroutine that calls Process.
func (b *Beamformer) SetWakeMic(m int) {
	if m < 0 || m > b.nDirections {
		m = 0
	}
	b.wakeMic = m
}

// omniChannel is the ALSA channel the unlocked path reads. A board with no
// centre microphone listens on its first edge one.
func (b *Beamformer) omniChannel() int {
	if b.wakeMic >= 1 && b.wakeMic <= b.nDirections {
		return b.directionToChannel[b.wakeMic-1]
	}
	if b.centreCh < 0 {
		return b.directionToChannel[0]
	}
	return b.centreCh
}

// Unlock releases the locked mic selection.
// Call when the VAD gate closes (voice turn ends).
func (b *Beamformer) Unlock() {
	if b.lockedChannel >= 0 {
		log.Printf("[beam] unlocked from ch%d", b.lockedChannel)
	}
	b.lockedChannel = -1
	if b.point != nil {
		b.point.stop()
	}
}

// DropDirection leaves the ring plain for this lock, for a turn that did not
// start with the wake word.
func (b *Beamformer) DropDirection() {
	if b.point != nil {
		b.point.stop()
	}
}

// Process returns mono S16_LE audio and the estimated source angle.
//
// gain is the linear fixed mic gain (config MicGainDb converted to linear;
// 1.0 = unity) applied to the full 24-bit samples during S16 extraction —
// see extractChannel. Direction estimation is unaffected: it runs on
// energy ratios, which are gain-invariant.
//
// The enabled flag (BeamformingEnabled) no longer gates smoother updates —
// direction estimation always runs so the baseline stays warm regardless of
// config state. The flag only affects Lock() behaviour (see Lock() docs).
//
// Output channel is determined by lock state alone:
//   - Unlocked (lockedChannel == -1): the wake microphone (omniChannel). This
//     covers OWW listening and any voice turn where Lock() was a no-op
//     (beamforming disabled). A centre one is equidistant from all
//     directions — no directional bias.
//   - Locked, steerAngle >= 0 (fixed-beam): mic nearest to steerAngle. Config-
//     driven direction, ignores the energy-based lock channel.
//   - Locked, steerAngle < 0 (auto): the perimeter mic selected at Lock() time.
//
// angle is where the ring should point (0–360°, clockwise from 12 o'clock),
// or -1 for nowhere: unlocked, or no direction found. In auto it is where the
// wake word came from (pointer.go), which is not the microphone in use; with
// a fixed beam, or on a board whose array is not measured, it is the
// microphone in use.
func (b *Beamformer) Process(raw []byte, steerAngle float64, gain float64) (mono []byte, angle float64) {
	// Direction estimation runs on every 512-frame period in raw, whatever
	// the buffer size, and regardless of BeamformingEnabled, so the
	// baseline is warm the moment beamforming is enabled.
	b.analyse(raw)

	// Unlocked: the wake microphone. Covers OWW listening and
	// disabled-beamforming voice turns. No channel splices.
	if b.lockedChannel < 0 {
		return b.extractChannel(raw, b.omniChannel(), gain), -1
	}

	ch := b.OutputChannel(steerAngle)
	if b.point != nil && steerAngle < 0 {
		return b.extractChannel(raw, ch, gain), b.point.current()
	}
	return b.extractChannel(raw, ch, gain), b.candidateAngles[b.channelDirection(ch)]
}

// analyse feeds every whole analysis period in raw to analysePeriod,
// carrying a partial one into the next call. Until 2026-11 Process analysed
// only the first 512 frames of each buffer and stepped the smoothers once
// per call; the mic delivers 2560-frame batches, so it saw 32ms of every
// 160ms and every time constant ran 5x long: the lock-back ring spanned
// 10.24s, its top-8 burst 1.28s, and warm-up took 16s instead of 3.2s.
func (b *Beamformer) analyse(raw []byte) {
	blk := periodFrames * b.frameSize
	if n := len(b.carry); n > 0 {
		need := blk - n
		if len(raw) < need {
			b.carry = append(b.carry, raw...)
			return
		}
		b.carry = append(b.carry, raw[:need]...)
		b.analysePeriod(b.carry)
		b.carry = b.carry[:0]
		raw = raw[need:]
	}
	for len(raw) >= blk {
		b.analysePeriod(raw[:blk])
		raw = raw[blk:]
	}
	b.carry = append(b.carry, raw...)
}

// analysePeriod steps the smoothers, baseline and lock-back ring by one
// 512-frame period.
func (b *Beamformer) analysePeriod(period []byte) {
	b.decodeChannels(period)
	b.bandDiff()
	hfChannels := b.hfBuf

	for di := range b.candidateAngles {
		energy := hfEnergy(hfChannels, di)
		b.energySmooth[di] = smoothAlpha*b.energySmooth[di] + (1-smoothAlpha)*energy

		// Freeze baseline during voice turns (locked) so the speaker's own
		// voice doesn't corrupt the noise floor estimate.
		if b.lockedChannel < 0 {
			b.energyBaseline[di] = baselineAlpha*b.energyBaseline[di] + (1-baselineAlpha)*energy
			b.energyHistory[b.historyIdx][di] = energy
		}
	}
	// Advance the lock-back ring only while unlocked — frozen during a
	// locked turn for the same reason the baseline is. Known caveat: TTS
	// playback happens *unlocked*, so speaker echo does enter the ring;
	// the baseline absorbs the same energy, damping those ratios, and the
	// continuation-turn lock is commanded at first detected speech, whose
	// burst then has to beat the echo's ratio, not just its level.
	if b.lockedChannel < 0 {
		if b.point != nil {
			b.point.store(b.chanBuf, b.playing || b.playbackIn(period))
		}
		b.historyIdx = (b.historyIdx + 1) % historyPeriods
		if b.historyCount < historyPeriods {
			b.historyCount++
		}
	}

	if b.baselineReady < 100 { // ~3.2s warmup
		b.baselineReady++
	}
}

// NotePlaying says whether the Echo is playing during the audio about to be
// given to Process, for a board whose loopback is not in the frame (the Dot
// 3). Called by the goroutine that calls Process.
func (b *Beamformer) NotePlaying(playing bool) { b.playing = playing }

// playbackIn reports whether the loopback channel carries playback anywhere
// in a period; false on a board with none in the frame.
func (b *Beamformer) playbackIn(period []byte) bool {
	if b.echoRefCh < 0 {
		return false
	}
	for o := b.sampleOff(b.echoRefCh); o+2 < len(period); o += b.frameSize {
		if v := decodeS24Sample(period[o], period[o+1], period[o+2]); v > playbackFloor || v < -playbackFloor {
			return true
		}
	}
	return false
}

// channelDirection is the direction whose microphone is ch. Only perimeter
// channels are ever locked, so the fallback is unreachable in practice.
func (b *Beamformer) channelDirection(ch int) int {
	for d, c := range b.directionToChannel {
		if c == ch {
			return d
		}
	}
	return 0
}

// OutputChannel is the channel Process returns audio from: the wake
// microphone while unlocked, otherwise the fixed-beam microphone when a
// steering angle is configured, otherwise the one chosen at Lock().
func (b *Beamformer) OutputChannel(steerAngle float64) int {
	switch {
	case b.lockedChannel < 0:
		return b.omniChannel()
	case steerAngle >= 0:
		return b.directionToChannel[b.nearestDirection(steerAngle)]
	}
	return b.lockedChannel
}

// MicChannels returns every microphone of one raw buffer as S16_LE mono with
// the mic gain applied, indexed by channel, for the per-microphone echo
// canceller. selected is what Process returned for sel and is passed through
// as that entry; the others are valid until the next call. Their clipped
// samples are not counted: ClippedSamples describes the audio in use.
func (b *Beamformer) MicChannels(raw []byte, gain float64, sel int, selected []byte) [][]byte {
	out := make([][]byte, b.nMics)
	n := len(raw) / b.frameSize * 2
	for ch := range out {
		if ch == sel {
			out[ch] = selected
			continue
		}
		if cap(b.micBuf[ch]) < n {
			b.micBuf[ch] = make([]byte, n)
		}
		out[ch] = b.micBuf[ch][:n]
		extractInto(out[ch], raw, b.frameSize, b.sampleOff(ch), gain)
	}
	return out
}

// hfEnergy returns the mean squared HF energy for direction di.
// hfChannels is indexed by direction (matching decodeChannels output), not
// by ALSA channel number — directionToChannel maps direction→channel for
// audio extraction, but hfChannels uses direction as the index directly.
func hfEnergy(hfChannels [][]float32, di int) float64 {
	n := len(hfChannels[0])
	var energy float64
	for _, v := range hfChannels[di] {
		energy += float64(v) * float64(v)
	}
	return energy / float64(n)
}

// bandDiff computes the stride-2 difference of each decoded channel into
// hfBuf: out[i] = (in[i] - in[i-2]) / 2. Frequency response peaks at 4kHz
// (fs/4), zero at 0Hz and 8kHz. Reuses hfBuf across periods (§3.5) — the
// first two samples are cleared explicitly since the loop never writes them.
func (b *Beamformer) bandDiff() {
	for ci := 0; ci < b.nDirections; ci++ {
		in, out := b.chanBuf[ci], b.hfBuf[ci]
		out[0], out[1] = 0, 0
		for i := 2; i < len(in); i++ {
			out[i] = (in[i] - in[i-2]) * 0.5
		}
	}
}

// decodeChannels decodes every perimeter channel from a raw period
// into chanBuf as float32 normalised to [-1, 1]. Reuses chanBuf across
// periods (§3.5) — every element is overwritten, no clearing needed.
func (b *Beamformer) decodeChannels(raw []byte) {
	for i := 0; i < periodFrames; i++ {
		base := i * b.frameSize
		for ci := 0; ci < b.nDirections; ci++ {
			offset := base + b.sampleOff(b.directionToChannel[ci])
			b.chanBuf[ci][i] = decodeS24Sample(raw[offset], raw[offset+1], raw[offset+2])
		}
	}
}

// decodeS24Sample decodes 3 bytes of S24_3LE to float32 in [-1, 1].
func decodeS24Sample(b0, b1, b2 byte) float32 {
	val := int32(b0) | int32(b1)<<8 | int32(b2)<<16
	if val&0x800000 != 0 {
		val |= ^int32(0xFFFFFF)
	}
	return float32(val) / 8388608.0
}

// extractChannel extracts a single channel as S16_LE mono, applying the
// fixed mic gain to the full 24-bit sample before quantising to 16-bit.
//
// This used to take the upper 2 bytes of each 3-byte S24_3LE sample,
// discarding the low 8 bits — where nearly all of the signal lives at this
// hardware's capture levels (measured speech RMS 0.0001–0.0006 FS, i.e.
// ~3–20 LSB in 16-bit terms; 20h fleet logs, 2026-07-07). Applying gain
// here, against the 24-bit data, recovers real captured resolution;
// applying it any later would only amplify 16-bit quantisation noise.
//
// gain is linear (1.0 = unity). Q12 fixed point: the >>20 combines the
// Q12 descale with the 24→16 bit reduction (>>8), so gain 1.0 reproduces
// the old upper-2-bytes behaviour bit-exactly. Samples outside int16
// range are clamped and counted in clippedSamples.
func (b *Beamformer) extractChannel(raw []byte, ch int, gain float64) []byte {
	out := make([]byte, len(raw)/b.frameSize*2)
	b.clippedSamples += extractInto(out, raw, b.frameSize, b.sampleOff(ch), gain)
	return out
}

// extractInto is extractChannel's conversion into a buffer the caller owns
// (len(raw)/frameSize samples), returning how many samples it clamped.
// offset0 is the channel's sampleOff.
func extractInto(out, raw []byte, frameSize, offset0 int, gain float64) (clipped uint64) {
	n := len(raw) / frameSize
	gainQ := int64(gain*4096.0 + 0.5)
	for i := 0; i < n; i++ {
		base := i*frameSize + offset0
		val := int32(raw[base]) | int32(raw[base+1])<<8 | int32(raw[base+2])<<16
		if val&0x800000 != 0 {
			val |= ^int32(0xFFFFFF)
		}
		v := (int64(val) * gainQ) >> 20
		if v > 32767 {
			v = 32767
			clipped++
		} else if v < -32768 {
			v = -32768
			clipped++
		}
		out[i*2] = byte(uint16(v))
		out[i*2+1] = byte(uint16(v) >> 8)
	}
	return clipped
}

// EchoRef extracts the hardware echo reference (ch8 on biscuit) from the same raw
// period the mic channels come from, as 16kHz mono S16 — the AEC's far-end
// input, sample-aligned with the near-end by construction because both
// arrive in one TDM frame off one ADC clock.
//
// UNITY GAIN, deliberately and not negotiably. Every mic extraction applies
// micGainDb (+24dB by default) pre-truncation to recover resolution from
// speech sitting at ~-70dBFS. The reference is not speech at -70dBFS: it is
// the playback stream at full digital scale, measured at -7.3dBFS, and
// +24dB on that is 17dB of hard clipping. A clipped reference does not
// merely cancel badly, it teaches the adaptive filter a distorted echo
// path.
//
// Returns nil when the buffer is short or the board's frame carries no
// loopback, which callers read as "no hardware reference this period" and
// fall back rather than cancelling against silence.
func (b *Beamformer) EchoRef(raw []byte) []byte {
	if b.echoRefCh < 0 || len(raw) < b.frameSize {
		return nil
	}
	return b.extractChannel(raw, b.echoRefCh, 1.0)
}

// ClippedSamples returns the running count of samples clamped by the mic
// gain. Read from the mic goroutine only (see field comment).
func (b *Beamformer) ClippedSamples() uint64 {
	return b.clippedSamples
}

// nearestDirection returns the index into candidateAngles closest to angleDeg.
func (b *Beamformer) nearestDirection(angleDeg float64) int {
	best := 0
	bestDiff := math.Abs(angleDiff(angleDeg, b.candidateAngles[0]))
	for i := 1; i < b.nDirections; i++ {
		d := math.Abs(angleDiff(angleDeg, b.candidateAngles[i]))
		if d < bestDiff {
			bestDiff = d
			best = i
		}
	}
	return best
}

// angleDiff returns the signed angular difference a-b, wrapped to [-180, 180].
func angleDiff(a, b float64) float64 {
	d := math.Mod(a-b+360, 360)
	if d > 180 {
		d -= 360
	}
	return d
}

// CandidateAngles returns the steering angles used for direction estimation.
func (b *Beamformer) CandidateAngles() []float64 {
	return b.candidateAngles
}
