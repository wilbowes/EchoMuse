package wifi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/platform"
)

// joinRig is a host with a conf in place and the hardware steps faked.
func joinRig(t *testing.T, assoc, ip bool) (conf string) {
	t.Helper()
	dir := t.TempDir()
	oldBase, oldA, oldE, oldM, oldL := baseOS, androidConfP, emosConfP, markerP, legacyMarkP
	oa, ow, oi, oc := applyConf, waitAssoc, hasIPv4, carrierPath
	t.Cleanup(func() {
		baseOS, androidConfP, emosConfP, markerP, legacyMarkP = oldBase, oldA, oldE, oldM, oldL
		applyConf, waitAssoc, hasIPv4, carrierPath = oa, ow, oi, oc
		pending = nil
	})
	baseOS = func() string { return platform.EmOS }
	conf = filepath.Join(dir, "wpa.conf")
	androidConfP, emosConfP = filepath.Join(dir, "none"), conf
	markerP, legacyMarkP = filepath.Join(dir, "pending"), filepath.Join(dir, "legacy")
	carrierPath = filepath.Join(dir, "carrier")
	if err := os.WriteFile(conf, []byte("network={\n old\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	applyConf = func(c string) error {
		// A crash here has to be recoverable: marker and backup come first.
		if _, err := os.Stat(markerP); err != nil {
			t.Error("conf changed with no marker down")
		}
		return os.WriteFile(conf, []byte(c), 0o600)
	}
	waitAssoc = func([]byte, time.Duration) error {
		if !assoc {
			return errors.New("no")
		}
		return nil
	}
	hasIPv4 = func() bool { return ip }
	return conf
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestJoinKeepsTheNetworkWithoutAController(t *testing.T) {
	conf := joinRig(t, true, true)
	if err := Join([]byte("new"), "password"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(conf)
	if !strings.Contains(string(b), "new") {
		t.Fatalf("conf is %q", b)
	}
	// Left behind, either would roll the Echo back at its next start.
	if exists(markerP) || exists(backupPath()) {
		t.Fatal("the joined network is still provisional")
	}
	if PendingResult() != nil {
		t.Fatal("told the controller about a change it did not ask for")
	}
}

func TestAJoinThatFailsPutsTheOldNetworkBack(t *testing.T) {
	conf := joinRig(t, false, false)
	err := Join([]byte("new"), "password")
	b, _ := os.ReadFile(conf)
	if err == nil || !strings.Contains(string(b), "old") || exists(markerP) || exists(backupPath()) {
		t.Fatalf("err %v conf %q", err, b)
	}
	if err := Join([]byte("new"), "short"); err == nil {
		t.Fatal("took a passphrase WPA does not allow")
	}
}

func TestADashboardChangeStillNeedsTheController(t *testing.T) {
	joinRig(t, true, true)
	Change([]byte("new"), "password", func() bool { return true })
	if r := PendingResult(); r == nil || !r.OK {
		t.Fatalf("result %+v", r)
	}
	if !exists(markerP) || !exists(backupPath()) {
		t.Fatal("not provisional until the controller commits")
	}
	Commit()
	applyConf = func(string) error { return errors.New("x") }
	Change([]byte("new"), "bad", nil)
	if r := PendingResult(); r == nil || r.OK {
		t.Fatalf("a refused change reported %+v", r)
	}
}

func TestOnlineNeedsALinkAndAnAddress(t *testing.T) {
	joinRig(t, true, true)
	for _, c := range []struct {
		carrier string
		ip      bool
		want    bool
	}{{"1\n", true, true}, {"0\n", true, false}, {"1\n", false, false}, {"", true, false}} {
		_ = os.WriteFile(carrierPath, []byte(c.carrier), 0o600)
		hasIPv4 = func() bool { return c.ip }
		if Online() != c.want {
			t.Errorf("%+v", c)
		}
	}
	_ = os.Remove(carrierPath)
	if Online() {
		t.Error("online with no interface")
	}
}
