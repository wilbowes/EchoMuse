package client

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/listen"
)

// clipClient is a privately listening client with n frames in its ring, frame
// i filled with byte i+1, and the time of the last one.
func clipClient(t *testing.T, clips bool, n int) (*DataClient, time.Time) {
	t.Helper()
	d := newRoutingClient(t)
	d.SetListenState(ListenLocal)
	d.SetWakeClips(clips)
	at := time.Now()
	for i := 0; i < n; i++ {
		at = at.Add(80 * time.Millisecond)
		d.listenGate.Push(bytes.Repeat([]byte{byte(i + 1)}, vadOwwChunkBytes), at)
	}
	return d, at
}

func drain(d *DataClient, state string) (frames [][]byte) {
	for i := 0; i < 60; i++ {
		d.sendWakeClip(state, func(f []byte) { frames = append(frames, f) })
	}
	return frames
}

func TestAWakeSendsTheAudioUpToItOnceTheTurnIsOver(t *testing.T) {
	d, at := clipClient(t, true, 30)
	id, ok := d.OpenListen(at, 0)
	if !ok {
		t.Fatal("no session")
	}
	if got := drain(d, ListenLocal); len(got) != 0 {
		t.Fatalf("%d clip frames went out while the person was speaking", len(got))
	}
	d.CloseListen(id)
	got := drain(d, ListenLocal)
	if len(got) != 25 {
		t.Fatalf("%d frames, want the 25 of a 2 s ring", len(got))
	}
	for i, f := range got {
		if f[0] != frameTypeWakeClip || binary.BigEndian.Uint32(f[1:5]) != id ||
			int(binary.BigEndian.Uint16(f[5:7])) != i {
			t.Fatalf("frame %d header % x", i, f[:wakeClipHeader])
		}
		if last := f[7] == wakeClipLast; last != (i == len(got)-1) {
			t.Fatalf("frame %d last=%v", i, last)
		}
		if f[wakeClipHeader] != byte(i+6) { // frames 6..30 of 30
			t.Fatalf("frame %d carries audio %d, want %d", i, f[wakeClipHeader], i+6)
		}
	}
}

// The rules of docs/listening.md: what must never send a clip.
func TestNoClipLeaves(t *testing.T) {
	cases := map[string]struct {
		clips bool
		state string
		after func(d *DataClient, id uint32)
	}{
		"when the setting is off": {false, ListenLocal, func(d *DataClient, id uint32) { d.CloseListen(id) }},
		"once muted":              {true, ListenLocal, func(d *DataClient, id uint32) { d.CloseAnyListen(listen.ReasonMuted) }},
		"once muted after the turn": {true, ListenLocal, func(d *DataClient, id uint32) {
			d.CloseListen(id)
			d.CloseAnyListen(listen.ReasonMuted)
		}},
		"on the next connection": {true, ListenLocal, func(d *DataClient, id uint32) {
			d.CloseListen(id)
			d.CloseAnyListen(listen.ReasonLink)
		}},
		"after it is switched off": {true, ListenLocal, func(d *DataClient, id uint32) {
			d.CloseListen(id)
			d.SetWakeClips(false)
			d.SetWakeClips(true)
		}},
		"from a wake the controller never took": {true, ListenLocal, func(d *DataClient, id uint32) {
			d.endListen(d.listenGate.CloseAny(listen.ReasonAckTimeout))
		}},
		"once the Echo stops listening privately": {true, ListenDegraded, func(d *DataClient, id uint32) {
			d.CloseListen(id)
			d.SetListenState(ListenDegraded)
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, at := clipClient(t, c.clips, 30)
			id, _ := d.OpenListen(at, 0)
			c.after(d, id)
			if got := drain(d, c.state); len(got) != 0 {
				t.Errorf("%d clip frames left the Echo", len(got))
			}
		})
	}
	t.Run("without a wake", func(t *testing.T) {
		d, _ := clipClient(t, true, 30)
		if got := drain(d, ListenLocal); len(got) != 0 {
			t.Errorf("%d clip frames left the Echo", len(got))
		}
	})
}

// Frames stop while the microphone is muted, so the ring can still hold what
// was said before it.
func TestAClipHoldsNothingFromBeforeAMute(t *testing.T) {
	d, at := clipClient(t, true, 10)
	at = at.Add(time.Minute)
	for i := 0; i < 5; i++ {
		at = at.Add(80 * time.Millisecond)
		d.listenGate.Push(bytes.Repeat([]byte{0xee}, vadOwwChunkBytes), at)
	}
	id, _ := d.OpenListen(at, 0)
	d.CloseListen(id)
	got := drain(d, ListenLocal)
	if len(got) != 5 {
		t.Fatalf("%d frames, want the 5 since the mute", len(got))
	}
	for _, f := range got {
		if f[wakeClipHeader] != 0xee {
			t.Fatal("the clip holds audio from before the mute")
		}
	}
}
