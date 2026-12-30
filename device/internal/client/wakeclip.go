package client

import (
	"encoding/binary"
	"log"
	"sync"
)

// A wake clip is the audio up to a wake: about 2 s from the listen gate's ring,
// ending at the frame the scorer crossed on. It is how a false wake can be
// heard afterwards, since a private session only starts where the wake word
// ended. Off unless wakeClipUpload is set for this Echo, and reported on
// listen_state when on, because it is audio from BEFORE the wake
// (docs/listening.md).
//
// It is held in memory only, and only for a wake that opened a session. A score
// under the bar never makes one.

const wakeClipHeader = 8 // type, session u32, seq u16, flags

const wakeClipLast = byte(0x01) // flags: the clip ends with this frame

// wakeClip is the one clip waiting to go, sent a frame at a time while no
// session is open: the person's own words always go first.
type wakeClip struct {
	mu      sync.Mutex
	on      bool
	session uint32
	pcm     []byte
	seq     uint16
}

// set turns clips on or off, returning whether that changed. Off drops one
// already waiting.
func (w *wakeClip) set(on bool) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	changed := w.on != on
	w.on = on
	if !on {
		w.pcm = nil
	}
	return changed
}

func (w *wakeClip) enabled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.on
}

// offer queues the clip of the wake that opened session. A clip still going
// out is replaced: the controller drops the half it has when the session
// changes.
func (w *wakeClip) offer(session uint32, pcm []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.on || len(pcm) == 0 {
		return
	}
	w.session, w.pcm, w.seq = session, pcm, 0
}

func (w *wakeClip) drop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pcm = nil
}

// next is the clip's next frame for the wire, or nil when there is none.
func (w *wakeClip) next() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.on || len(w.pcm) == 0 {
		return nil
	}
	n := min(len(w.pcm), vadOwwChunkBytes)
	frame := make([]byte, wakeClipHeader+n)
	frame[0] = frameTypeWakeClip
	binary.BigEndian.PutUint32(frame[1:5], w.session)
	binary.BigEndian.PutUint16(frame[5:7], w.seq)
	copy(frame[wakeClipHeader:], w.pcm[:n])
	w.seq++
	if w.pcm = w.pcm[n:]; len(w.pcm) == 0 {
		w.pcm = nil
		frame[7] = wakeClipLast
	}
	return frame
}

// SetWakeClips turns wake clips on or off, returning whether that changed.
func (d *DataClient) SetWakeClips(on bool) bool {
	changed := d.wakeClip.set(on)
	if changed {
		log.Printf("[listen] wake clips on=%v (sends the audio before each wake)", on)
	}
	return changed
}

// WakeClips reports whether a wake also sends the audio before it.
func (d *DataClient) WakeClips() bool { return d.wakeClip.enabled() }

// sendWakeClip sends one frame of a waiting clip, if the Echo is listening
// privately and nobody is being listened to. Called once per 80 ms of mic
// audio, so a clip goes at the rate a turn would and stops for one.
func (d *DataClient) sendWakeClip(state string, send func([]byte)) {
	if state != ListenLocal || d.ListenOpen() {
		return
	}
	if f := d.wakeClip.next(); f != nil {
		send(f)
	}
}
