package config

import "testing"

// Built-in defaults are not settings: only a push makes a device configured,
// and reading the config (which loads the defaults) must not.
func TestConfiguredOnlyAfterAPush(t *testing.T) {
	d := &Device{}
	d.loadDefaults()
	_ = d.Snapshot()
	if d.Configured() {
		t.Fatal("configured before any push")
	}
	d.Apply(ConfigMessage{})
	if !d.Configured() {
		t.Fatal("not configured after a push")
	}
}
