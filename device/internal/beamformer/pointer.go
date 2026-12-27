package beamformer

import (
	"log"
	"math"
	"math/cmplx"
	"sort"
	"sync"
	"time"
)

// Where the ring points: the direction the wake word came from, by the order
// it reached the microphones (SRP-PHAT, DiBiase 2000).
//
// The microphone Lock picks is not a direction. On an array 72mm across a
// voice is within 3dB at every microphone, so the loudest-burst pick lands
// anywhere: 15LE, 2026-12-27, 39 wakes from one spot at 1m went to all six
// microphones, 6 of them to the two nearest the talker (chance: 13). Arrival
// times on the same audio put 38 of 39 within 30 degrees.
//
// The room before the wake word is taken off first, as each microphone
// pair's cross spectrum. Without that a steady noise wins as the room gets
// louder: with 15LE's own room noise raised 9dB, 12 of 29 normal wakes
// pointed at the noise and 3 at the talker; with it, 29 of 29 at the talker,
// and whispers in the quiet room went from 8 to 28 of 30 (offline,
// 2026-12-27).
//
// During playback the same sum points at the Echo's own speaker (42 of 43
// windows of music), so a window with playback in it gives no direction, and
// the ring stays plain rather than pointing somewhere wrong.
const (
	pointerFFT     = 1024 // 64ms, two analysis periods
	pointerKeep    = 25   // loudest frames used, of the voice window's 63
	pointerStepDeg = 5
	pointerLowHz   = 500
	pointerHighHz  = 4000
	soundMps       = 343.0

	// The audio kept: the lock-back window, which holds the wake word, and
	// 1.4s of room before it.
	noisePeriods   = 44
	pointerPeriods = noisePeriods + historyPeriods

	// pointerMinContrast is how far the best direction must stand above the
	// median one, on a scale where 1 is a noiseless plane wave. It does not
	// tell a voice from another sudden sound: the wake word firing is what
	// says somebody spoke. 0.05 against 0.07, offline on 15LE with its room
	// noise raised 0-12dB: at most one more wrong of 30, and up to three more
	// right; live, a wake from across the room was refused at 0.064.
	pointerMinContrast = 0.05

	// A frequency counts only where the voice adds this much of the room's
	// own power: below it the difference is mostly estimation error.
	pointerMinRise = 0.3

	// playbackFloor is the loopback level, of full scale, above which the
	// Echo counts as playing: 4 in 16-bit terms. A silent ch8 reads under 1.
	playbackFloor = 4.0 / 32768
)

// pointer keeps the last 3.5s of edge-microphone audio and works out one direction from it per lock. Everything but result is touched only
// by the goroutine that calls Process.
type pointer struct {
	x, y []float64 // microphone positions, metres, y towards 12 o'clock
	// ring[p][mic] is one analysis period, playing[p] whether the loopback
	// carried playback during it.
	ring    [pointerPeriods][][]float32
	playing [pointerPeriods]bool
	next    int
	count   int

	mu    sync.Mutex
	turn  int     // the lock a running estimate belongs to
	angle float64 // -1: none, or not worked out yet

	running sync.WaitGroup // estimates in progress, for tests to wait on
}

// newPointer returns nil for a board whose array has not been measured.
func newPointer(angles []float64, radiusMm float64) *pointer {
	if radiusMm <= 0 {
		return nil
	}
	p := &pointer{angle: -1}
	for _, a := range angles {
		s, c := math.Sincos(a * math.Pi / 180)
		p.x, p.y = append(p.x, radiusMm/1000*s), append(p.y, radiusMm/1000*c)
	}
	for i := range p.ring {
		p.ring[i] = make([][]float32, len(angles))
		for m := range p.ring[i] {
			p.ring[i][m] = make([]float32, periodFrames)
		}
	}
	return p
}

func (p *pointer) store(mics [][]float32, playing bool) {
	for m := range mics {
		copy(p.ring[p.next][m], mics[m])
	}
	p.playing[p.next] = playing
	p.next = (p.next + 1) % pointerPeriods
	if p.count < pointerPeriods {
		p.count++
	}
}

// start works out the direction of the audio kept so far, on its own
// goroutine: it takes tens of milliseconds on an A53 and the mic
// goroutine has a 160ms deadline. Until it is done there is no direction.
func (p *pointer) start() {
	p.mu.Lock()
	p.turn++
	turn := p.turn
	p.angle = -1
	p.mu.Unlock()
	if p.count < pointerPeriods {
		return
	}
	for _, playing := range p.playing {
		if playing {
			log.Printf("[beam] no direction: the Echo was playing")
			return
		}
	}
	win := make([][]float32, len(p.x))
	for m := range win {
		win[m] = make([]float32, 0, pointerPeriods*periodFrames)
		for i := 0; i < pointerPeriods; i++ {
			win[m] = append(win[m], p.ring[(p.next+i)%pointerPeriods][m]...)
		}
	}
	p.running.Add(1)
	go func() {
		defer p.running.Done()
		began := time.Now()
		angle, contrast := direction(win, noisePeriods*periodFrames, p.x, p.y)
		if contrast < pointerMinContrast {
			log.Printf("[beam] no direction: %.0f° at contrast %.3f is too weak", angle, contrast)
			return
		}
		log.Printf("[beam] direction %.0f° (contrast %.3f, %dms)", angle, contrast, time.Since(began).Milliseconds())
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.turn == turn {
			p.angle = angle
		}
	}()
}

// stop drops the direction, and any estimate still running.
func (p *pointer) stop() {
	p.mu.Lock()
	p.turn++
	p.angle = -1
	p.mu.Unlock()
}

func (p *pointer) current() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.angle
}

// direction is the angle, clockwise from 12 o'clock, whose arrival times
// best explain what the voice added between the microphones: the loudest
// frames from sample voiceAt on, less the room before it. contrast is how far
// that angle stands above the median one.
func direction(mics [][]float32, voiceAt int, x, y []float64) (angle, contrast float64) {
	lo := pointerLowHz * pointerFFT / sampleRate
	hi := pointerHighHz * pointerFFT / sampleRate
	n, bins := len(mics), hi-lo+1

	// Loudest frames, on the difference so rumble does not choose them.
	type frame struct {
		at     int
		energy float64
	}
	var frames []frame
	for at := voiceAt; at+pointerFFT <= len(mics[0]); at += periodFrames {
		var e float64
		for _, m := range mics {
			for i := at + 2; i < at+pointerFFT; i++ {
				d := float64(m[i] - m[i-2])
				e += d * d
			}
		}
		frames = append(frames, frame{at, e})
	}
	sort.Slice(frames, func(i, j int) bool { return frames[i].energy > frames[j].energy })
	if len(frames) > pointerKeep {
		frames = frames[:pointerKeep]
	}
	var voiced, quiet []int
	for _, f := range frames {
		voiced = append(voiced, f.at)
	}
	for at := 0; at+pointerFFT <= voiceAt; at += pointerFFT {
		quiet = append(quiet, at)
	}
	if len(voiced) == 0 || len(quiet) == 0 {
		return 0, 0
	}

	cross, level := crossSpectra(mics, voiced, lo, bins)
	roomCross, roomLevel := crossSpectra(mics, quiet, lo, bins)
	for b := 0; b < bins; b++ {
		rise := level[b]-roomLevel[b] > pointerMinRise*roomLevel[b]
		for pair := range cross {
			g := cross[pair][b] - roomCross[pair][b]
			if a := cmplx.Abs(g); rise && a > 0 {
				cross[pair][b] = g / complex(a, 0)
			} else {
				cross[pair][b] = 0
			}
		}
	}

	power := make([]float64, 0, 360/pointerStepDeg)
	best := 0
	for deg := 0; deg < 360; deg += pointerStepDeg {
		s, c := math.Sincos(float64(deg) * math.Pi / 180)
		var sum float64
		pair := 0
		for i := 0; i < n; i++ {
			for j := 0; j < i; j++ {
				// How much earlier i hears it than j.
				lead := ((x[i]-x[j])*s + (y[i]-y[j])*c) / soundMps
				step := cmplx.Rect(1, -2*math.Pi*lead*sampleRate/pointerFFT)
				turn := cmplx.Pow(step, complex(float64(lo), 0))
				for b := 0; b < bins; b++ {
					sum += real(cross[pair][b] * turn)
					turn *= step
				}
				pair++
			}
		}
		power = append(power, sum/float64(len(cross)*bins))
		if k := len(power) - 1; power[k] > power[best] {
			best = k
		}
	}
	top := power[best]
	sort.Float64s(power)
	return float64(best * pointerStepDeg), top - power[len(power)/2]
}

// crossSpectra is, over the frames starting at each of at, the mean cross
// spectrum of every microphone pair (i > j) and the microphones' mean power,
// for bins from lo.
func crossSpectra(mics [][]float32, at []int, lo, bins int) (cross [][]complex128, level []float64) {
	n := len(mics)
	for i := 0; i < n*(n-1)/2; i++ {
		cross = append(cross, make([]complex128, bins))
	}
	level = make([]float64, bins)
	spec := make([][]complex128, n)
	for m := range spec {
		spec[m] = make([]complex128, pointerFFT)
	}
	window := make([]float64, pointerFFT)
	for i := range window {
		window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/pointerFFT)
	}
	scale := 1 / float64(len(at))
	for _, from := range at {
		for m := range mics {
			for i := range spec[m] {
				spec[m][i] = complex(float64(mics[m][from+i])*window[i], 0)
			}
			fft(spec[m])
		}
		pair := 0
		for i := 0; i < n; i++ {
			for b := 0; b < bins; b++ {
				v := spec[i][lo+b]
				level[b] += (real(v)*real(v) + imag(v)*imag(v)) * scale / float64(n)
			}
			for j := 0; j < i; j++ {
				for b := 0; b < bins; b++ {
					cross[pair][b] += spec[i][lo+b] * cmplx.Conj(spec[j][lo+b]) * complex(scale, 0)
				}
				pair++
			}
		}
	}
	return cross, level
}

// fft is an in-place radix-2 transform; len(a) must be a power of two.
func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		step := cmplx.Rect(1, -2*math.Pi/float64(size))
		w := complex(1, 0)
		for k := 0; k < half; k++ {
			for i := k; i < n; i += size {
				u, v := a[i], a[i+half]*w
				a[i], a[i+half] = u+v, u-v
			}
			w *= step
		}
	}
}
