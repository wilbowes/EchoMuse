package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestChangedKeys(t *testing.T) {
	gain := func(v int) *int { return &v }
	on, off := true, false
	pw := "1000:aa:bb"

	before := ConfigMessage{VadThreshold: 0.001, OwwThreshold: 0.5, MicGainDb: gain(8), BeamformingEnabled: &on}
	after := ConfigMessage{VadThreshold: 0.001, OwwThreshold: 0.5, MicGainDb: gain(11), BeamformingEnabled: &off,
		WakeMic: gain(2), ConsolePassword: &pw}

	got := ChangedKeys(before, after)
	want := []string{"beamformingEnabled=false", "consolePassword=<redacted>", "micGainDb=11", "wakeMic=2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// The thresholds did not change, so they are not reported: the old line
	// printed them every time, which is what read as "only two keys applied".
	for _, k := range got {
		if strings.HasPrefix(k, "vadThreshold") || strings.HasPrefix(k, "owwThreshold") {
			t.Fatalf("unchanged threshold reported: %v", got)
		}
	}
	// A value going to zero drops out under omitempty; it must still show.
	if got := ChangedKeys(ConfigMessage{WakeMic: gain(3)}, ConfigMessage{}); !reflect.DeepEqual(got, []string{"wakeMic=<unset>"}) {
		t.Fatalf("zeroing: %v", got)
	}
	if s := ChangeSummary(after, after); s != "no changes" {
		t.Fatalf("identical: %q", s)
	}
	if s := ChangeSummary(before, after); !strings.HasPrefix(s, "4 changed: beamformingEnabled=false ") {
		t.Fatalf("summary: %q", s)
	}
}

// What the device actually logs goes through Snapshot, so check the diff end
// to end on a live Device: Apply a push and report what moved.
func TestChangedKeysThroughApply(t *testing.T) {
	d := &Device{}
	d.Apply(ConfigMessage{VadThreshold: 0.001, OwwThreshold: 0.5})
	before := d.Snapshot()
	g := 14
	d.Apply(ConfigMessage{VadThreshold: 0.001, OwwThreshold: 0.5, MicGainDb: &g})
	got := ChangedKeys(before, d.Snapshot())
	if !reflect.DeepEqual(got, []string{"micGainDb=14"}) {
		t.Fatalf("got %v", got)
	}
}
