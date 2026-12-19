package mic

// Untagged on purpose (pcm_microphone.go is `//go:build server`): CI's
// `go test ./internal/...` builds without that tag, so the reopen policy is
// tested only if it lives outside it.

import (
	"log"
	"time"
)

// keepCapturing runs `capture` (one ALSA open-read-close) for the life of the
// process, reopening whenever it returns. GetAudioStreamChunked gives up after
// more than ErrorTolerance read errors over its whole life (its counter never
// resets) or a 5 s blocked send, and returns without closing the channel; the
// old readLoop then waited on that channel forever, so an Echo up for months
// went deaf while reporting it was listening, and nothing restarted it
// (persona review 2026-12-19). Backoff doubles from 1 s to 30 s and resets
// once a capture has run a minute. `more` is false only in tests.
func keepCapturing(capture func() error, sleep func(time.Duration),
	now func() time.Time, more func() bool) {
	const first, most, healthy = time.Second, 30 * time.Second, time.Minute
	backoff := first
	for more() {
		start := now()
		err := capture()
		ran := now().Sub(start)
		if ran >= healthy {
			backoff = first
		}
		log.Printf("[mic] ALSA capture ended after %s (err=%v) — reopening in %s",
			ran.Round(time.Millisecond), err, backoff)
		sleep(backoff)
		backoff = min(backoff*2, most)
	}
}
