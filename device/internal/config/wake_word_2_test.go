package config

import (
	"encoding/json"
	"testing"
)

// #112: a second wake word arrives as owwModel2, and "" takes the Echo back to
// one word, so the empty string must survive the controller's JSON.
func TestSecondWakeWordSetAndCleared(t *testing.T) {
	d := &Device{}
	d.loadDefaults()
	if m := d.Snapshot().OwwModel2; m == nil || *m != "" {
		t.Fatalf("default second word %v, want empty", m)
	}
	apply := func(js string) {
		t.Helper()
		var msg ConfigMessage
		if err := json.Unmarshal([]byte(js), &msg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		d.Apply(msg)
	}
	apply(`{"type":"config","owwModel2":"/m/hey_robot.onnx","owwThreshold2":0.7}`)
	if snap := d.Snapshot(); *snap.OwwModel2 != "/m/hey_robot.onnx" || snap.OwwThreshold2 != 0.7 {
		t.Fatalf("snapshot %q @ %v", *snap.OwwModel2, snap.OwwThreshold2)
	}
	apply(`{"type":"config","owwThreshold":0.6}`) // sparse: leaves it
	if *d.Snapshot().OwwModel2 != "/m/hey_robot.onnx" {
		t.Fatal("a push without owwModel2 cleared the second word")
	}
	apply(`{"type":"config","owwModel2":""}`)
	if *d.Snapshot().OwwModel2 != "" {
		t.Fatal(`owwModel2 "" did not clear the second word`)
	}
}
