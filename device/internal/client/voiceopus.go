package client

import (
	"fmt"
	"log"

	"github.com/wilbowes/EchoMuse/internal/opus"
)

// voicePeriodBytes is the speaker's period as the wire carries it raw: 2048
// samples of mono S16. The speaker counts its buffer in periods of this size,
// so decoded audio is cut to it.
const voicePeriodBytes = 2048 * 2

// voiceOpus turns a reply's Opus packets into speaker periods. It belongs to
// one data connection and is used only from its read loop.
//
// Its state never outlives a stream: end is called at the EOS, and a reconnect
// starts a new one. A barge-in needs nothing here. The speaker discards the
// rest of a flushed stream until its EOS, and decoding on through it keeps the
// decoder in step for exactly as long as it is needed.
type voiceOpus struct {
	pump    func(period []byte, wireBytes int) error
	dec     *opus.Decoder
	pcm     []int16
	pending []byte // decoded, under one period
	wire    int    // packet bytes behind pending, not yet reported
	failed  bool   // this stream has already logged a decode error
}

func newVoiceOpus(pump func([]byte, int) error) *voiceOpus {
	return &voiceOpus{pump: pump}
}

// packet decodes one packet and plays every whole period it completes.
func (v *voiceOpus) packet(data []byte) error {
	if v.dec == nil {
		dec, err := opus.NewDecoder(1)
		if err != nil {
			return err
		}
		v.dec, v.pcm = dec, make([]int16, opus.MaxFrame)
	}
	if len(data) == 0 {
		return fmt.Errorf("opus: empty packet")
	}
	n, err := v.dec.Decode(data, v.pcm)
	if err != nil {
		// Once per stream: a controller sending rubbish sends 25 a second.
		if !v.failed {
			v.failed = true
			log.Printf("[data] reply audio: %v (%d-byte packet), skipping it", err, len(data))
		}
		return nil
	}
	v.wire += len(data)
	for _, s := range v.pcm[:n] {
		v.pending = append(v.pending, byte(s), byte(s>>8))
	}
	for len(v.pending) >= voicePeriodBytes {
		if err := v.emit(v.pending[:voicePeriodBytes]); err != nil {
			return err
		}
		v.pending = append(v.pending[:0], v.pending[voicePeriodBytes:]...)
	}
	return nil
}

// end plays what is left, padded with silence to a whole period, and forgets
// the stream. Call it before the speaker is told the stream has ended.
func (v *voiceOpus) end() error {
	var err error
	if len(v.pending) > 0 {
		last := make([]byte, voicePeriodBytes)
		copy(last, v.pending)
		err = v.emit(last)
	}
	v.pending, v.wire, v.failed = v.pending[:0], 0, false
	if v.dec != nil {
		v.dec.Reset()
	}
	return err
}

func (v *voiceOpus) emit(period []byte) error {
	wire := v.wire
	v.wire = 0
	return v.pump(period, wire)
}

func (v *voiceOpus) close() {
	if v.dec != nil {
		v.dec.Close()
		v.dec = nil
	}
}
