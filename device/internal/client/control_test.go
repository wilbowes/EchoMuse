package client

import (
	"testing"
	"time"
)

func TestStaticRetryDelay(t *testing.T) {
	tests := []struct {
		passNum int
		want    time.Duration
	}{
		{0, 5 * time.Second},
		{1, 5 * time.Second},
		{2, 10 * time.Second},
		{3, 20 * time.Second},
		{4, 60 * time.Second},
		{5, 60 * time.Second},   // holds at the last value
		{100, 60 * time.Second}, // still holds, however many passes have failed
	}

	for _, tt := range tests {
		if got := staticRetryDelay(tt.passNum); got != tt.want {
			t.Errorf("staticRetryDelay(%d) = %v, want %v", tt.passNum, got, tt.want)
		}
	}
}

// Identify (#860) has no fallback: the controller offers it only to firmware
// that announces this, so dropping the name silently disables the dashboard
// control on every Echo.
func TestIdentifyRingIsAnnounced(t *testing.T) {
	for _, c := range capabilities() {
		if c == "identify_ring" {
			return
		}
	}
	t.Fatal("capabilities() does not announce identify_ring")
}

func TestIdentifyMessageRunsTheCallback(t *testing.T) {
	c := &ControlClient{}
	called := 0
	c.OnIdentify(func() { called++ })
	c.identifyCallback()
	if called != 1 {
		t.Fatalf("callback ran %d times", called)
	}
}

func TestWakeAudioIsAnnounced(t *testing.T) {
	for _, c := range capabilities() {
		if c == FeatureWakeAudio {
			return
		}
	}
	t.Fatal("capabilities() does not announce wake_audio")
}

func TestListenPrerollNegotiationClampAndReconnect(t *testing.T) {
	c, d := &ControlClient{}, &DataClient{}
	c.applyListenPreroll(d, []byte(`{"type":"listen_preroll","ms":1500}`))
	if d.prerollMs.Load() != 0 {
		t.Fatal("accepted without controller feature")
	}
	c.setFeatures([]string{FeatureWakeAudio, FeatureListenSession, FeatureOutputChain})
	d.wakeAudio.Store(c.HasFeature(FeatureWakeAudio))
	for _, tc := range []struct {
		raw  string
		want int32
	}{
		{`{"ms":1500}`, 1500}, {`{"ms":1800}`, 1800}, {`{"ms":1801}`, 1800},
		{`{"ms":0}`, 0}, {`{"ms":-1}`, 0}, {`{"ms":2147483648}`, 1800},
		{`{"ms":1500}`, 1500}, {`{"ms":1.5}`, 1500}, {`{"ms":"bad"}`, 1500},
	} {
		c.applyListenPreroll(d, []byte(tc.raw))
		if got := d.prerollMs.Load(); got != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.raw, got, tc.want)
		}
	}
	// A reconnect resets even when the new controller supports wake audio.
	resetListenPreroll(d)
	c.setFeatures([]string{FeatureWakeAudio, FeatureListenSession, FeatureOutputChain})
	d.wakeAudio.Store(c.HasFeature(FeatureWakeAudio))
	if d.prerollMs.Load() != 0 || !d.wakeAudio.Load() {
		t.Fatal("new ack did not reset request")
	}
	c.applyListenPreroll(d, []byte(`{"ms":1500}`))
	resetListenPreroll(d) // disconnect
	if d.prerollMs.Load() != 0 || d.wakeAudio.Load() {
		t.Fatal("disconnect kept pre-roll")
	}
	for _, feature := range []string{FeatureWakeAudio, FeatureListenSession, FeatureOutputChain} {
		if !c.HasFeature(feature) {
			t.Fatalf("disconnect cleared controller feature %s", feature)
		}
	}
	// Only the next ack replaces the controller feature set.
	c.setFeatures(nil)
	d.wakeAudio.Store(c.HasFeature(FeatureWakeAudio))
	if c.HasFeature(FeatureListenSession) || c.HasFeature(FeatureOutputChain) {
		t.Fatal("new ack kept old controller features")
	}
	c.applyListenPreroll(d, []byte(`{"ms":1500}`))
	if d.prerollMs.Load() != 0 {
		t.Fatal("old controller enabled pre-roll after reconnect")
	}
}
