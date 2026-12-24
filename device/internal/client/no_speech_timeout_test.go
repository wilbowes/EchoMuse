package client

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMicTimeout(t *testing.T) {
	for input, want := range map[string]time.Duration{
		`{"lock_mic":true}`:                             5,
		`{"lock_mic":true,"no_speech_timeout_s":1}`:     1,
		`{"lock_mic":true,"no_speech_timeout_s":15}`:    15,
		`{"lock_mic":true,"no_speech_timeout_s":0}`:     5,
		`{"lock_mic":true,"no_speech_timeout_s":16}`:    5,
		`{"lock_mic":true,"no_speech_timeout_s":1.5}`:   5,
		`{"lock_mic":true,"no_speech_timeout_s":"bad"}`: 5,
		`{"no_speech_timeout_s":10}`:                    0,
	} {
		var msg controlMessage
		if err := json.Unmarshal([]byte(input), &msg); err != nil {
			t.Fatal(err)
		}
		if got := msg.micTimeout(); got != want*time.Second {
			t.Errorf("%s: got %v, want %ds", input, got, want)
		}
	}
}

func TestMicTimeoutFollowsOnlyOneTurn(t *testing.T) {
	d := newTestClient(t)
	d.StartMicWithTimeout(true, 10*time.Second)
	d.resumeMic()
	if got := effectiveNoSpeechTimeout(d.micWantedTimeout); got != 10*time.Second {
		t.Fatalf("resumed timeout = %v", got)
	}
	d.StopMic()
	d.StartMic(true)
	if got := effectiveNoSpeechTimeout(d.micWantedTimeout); got != 5*time.Second {
		t.Fatalf("new turn inherited timeout %v", got)
	}
}
