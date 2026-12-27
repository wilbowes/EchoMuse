package opus

/*
#include "opus.h"
// opus_encoder_ctl is variadic, which cgo cannot call.
static int em_enc_setup(OpusEncoder *e, int bitrate, int complexity) {
	int r = opus_encoder_ctl(e, OPUS_SET_BITRATE(bitrate));
	if (r == OPUS_OK) r = opus_encoder_ctl(e, OPUS_SET_COMPLEXITY(complexity));
	if (r == OPUS_OK) r = opus_encoder_ctl(e, OPUS_SET_SIGNAL(OPUS_SIGNAL_VOICE));
	return r;
}
static int em_enc_reset(OpusEncoder *e) { return opus_encoder_ctl(e, OPUS_RESET_STATE); }
*/
import "C"

import (
	"errors"
	"unsafe"
)

// SpeechRate is the microphone's rate, the only one Encoder takes.
const SpeechRate = 16000

// Encoder turns 16 kHz mono speech into Opus packets. Not safe for concurrent
// use. Reset it at the start of each stream, as the receiver does its decoder.
type Encoder struct {
	e   *C.OpusEncoder
	buf [1500]byte
}

// NewEncoder makes an encoder at bitrate bits per second. complexity is
// libopus's 0-10: higher costs CPU and buys quality.
func NewEncoder(bitrate, complexity int) (*Encoder, error) {
	var rc C.int
	e := C.opus_encoder_create(SpeechRate, 1, C.OPUS_APPLICATION_VOIP, &rc)
	if rc != C.OPUS_OK || e == nil {
		return nil, codeErr(rc)
	}
	if rc := C.em_enc_setup(e, C.int(bitrate), C.int(complexity)); rc != C.OPUS_OK {
		C.opus_encoder_destroy(e)
		return nil, codeErr(rc)
	}
	return &Encoder{e: e}, nil
}

// Encode encodes S16_LE pcm as one packet and returns a copy. pcm must be a
// duration Opus has a packet for: 10, 20, 40, 60, 80, 100 or 120 ms.
func (e *Encoder) Encode(pcm []byte) ([]byte, error) {
	if e.e == nil {
		return nil, errors.New("opus: encoder closed")
	}
	if len(pcm) == 0 || len(pcm)%2 != 0 {
		return nil, errors.New("opus: not whole S16 samples")
	}
	// Copied into int16s: a []byte need not be aligned for the C side.
	in := make([]int16, len(pcm)/2)
	for i := range in {
		in[i] = int16(pcm[2*i]) | int16(pcm[2*i+1])<<8
	}
	n := C.opus_encode(e.e, (*C.opus_int16)(unsafe.Pointer(&in[0])), C.int(len(in)),
		(*C.uchar)(unsafe.Pointer(&e.buf[0])), C.opus_int32(len(e.buf)))
	if n < 0 {
		return nil, codeErr(C.int(n))
	}
	return append([]byte(nil), e.buf[:n]...), nil
}

// Reset returns the encoder to its just-created state, settings kept.
func (e *Encoder) Reset() {
	if e.e != nil {
		C.em_enc_reset(e.e)
	}
}

// Close frees the encoder. Safe to call twice.
func (e *Encoder) Close() {
	if e.e != nil {
		C.opus_encoder_destroy(e.e)
		e.e = nil
	}
}
