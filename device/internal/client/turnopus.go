package client

import (
	"encoding/binary"
	"log"

	"github.com/wilbowes/EchoMuse/internal/opus"
)

// Turn audio goes up as Opus at about 22 kbps instead of 256 raw. No
// difference in speech-to-text was measurable on 60 recorded commands at 1 m,
// and complexity 2 costs a Dot 2 about 4 ms a frame, 5% of a core, while a turn
// is open (docs/history/device.md, 2026-12-26).
const (
	turnOpusBitrate    = 24000
	turnOpusComplexity = 2
)

// turnEncoder encodes one mic stream's turn audio. The zero value is ready;
// the encoder is made on the first frame that needs one, so a wake stream that
// hears nothing costs nothing. Used by the mic loop alone.
type turnEncoder struct {
	// newScorer makes each turn's speech scorer; nil from it sends that turn raw.
	newScorer func() *turnScorer
	scorer    *turnScorer

	started bool
	enc     *opus.Encoder
	failed  bool
	session uint32
}

// frame returns pcm as a frameTypeOpus frame, or nil when it must go up raw:
// the controller cannot decode it, there is no speech model to score it with,
// or something failed. A failure lasts for the rest of the stream, so one turn
// never alternates between the two.
func (t *turnEncoder) frame(wanted bool, session uint32, seq uint16, pcm []byte) []byte {
	if !wanted || t.failed {
		return nil
	}
	if !t.started || session != t.session {
		t.started, t.session = true, session
		t.scorer = t.newScorer()
		if t.enc != nil {
			t.enc.Reset() // the controller resets its decoder on the same frame
		}
	}
	if t.scorer == nil {
		return nil
	}
	speech, err := t.scorer.score(pcm)
	if err != nil {
		return t.fail(err)
	}
	if t.enc == nil {
		enc, err := opus.NewEncoder(turnOpusBitrate, turnOpusComplexity)
		if err != nil {
			return t.fail(err)
		}
		t.enc = enc
	}
	packet, err := t.enc.Encode(pcm)
	if err != nil {
		return t.fail(err)
	}
	out := make([]byte, 8, 8+len(packet))
	out[0] = frameTypeOpus
	binary.BigEndian.PutUint32(out[1:5], session)
	binary.BigEndian.PutUint16(out[5:7], seq)
	out[7] = scoreByte(speech)
	return append(out, packet...)
}

func (t *turnEncoder) fail(err error) []byte {
	log.Printf("[data] turn audio goes up raw: %v", err)
	t.failed = true
	return nil
}

func (t *turnEncoder) close() {
	if t.enc != nil {
		t.enc.Close()
		t.enc = nil
	}
}

// SetOpusTurns gives the client the question "can this controller decode
// Opus turns?", asked per frame because the answer is the latest ack's.
func (d *DataClient) SetOpusTurns(can func() bool) { d.canOpusTurns = can }

func (d *DataClient) opusTurns() bool { return d.canOpusTurns != nil && d.canOpusTurns() }
