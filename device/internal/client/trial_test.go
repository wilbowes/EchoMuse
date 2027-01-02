package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFirmwareOnTrialIsTheMarkOnFlash(t *testing.T) {
	old := trialMark
	defer func() { trialMark = old }()
	trialMark = filepath.Join(t.TempDir(), "firmware.trial")
	if firmwareOnTrial() {
		t.Fatal("on trial with no mark")
	}
	if err := os.WriteFile(trialMark, []byte("server_b 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !firmwareOnTrial() {
		t.Fatal("the mark was not seen")
	}
	// Asked each time: the controller removes it while this process runs.
	os.Remove(trialMark)
	if firmwareOnTrial() {
		t.Fatal("still on trial")
	}
}
