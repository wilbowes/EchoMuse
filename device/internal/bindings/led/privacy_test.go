package led

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func writeAttr(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindPrivacy(t *testing.T) {
	const amz = "soc/10010000.keypad/amz_privacy"
	const latch = "platform/gpio-privacy"
	const keypad = "soc/10010000.keypad"
	cases := []struct {
		name  string
		files map[string]string
		dir   string
		gpio  bool
	}{
		{"neither (FireOS 5)", nil, "", false},
		{"amz_privacy", map[string]string{amz + "/privacy_state": "0\n"}, amz, false},
		{"rook keypad", map[string]string{keypad + "/privacy_state": "0\n"}, keypad, false},
		{"amz_privacy first", map[string]string{amz + "/privacy_state": "0\n", keypad + "/privacy_state": "0\n"}, amz, false},
		{"biscuit FireOS 5 keypad", map[string]string{keypad + "/uevent": ""}, "", false},
		{"latch unmuted", map[string]string{latch + "/state": "0\n"}, latch, true},
		{"latch muted", map[string]string{latch + "/state": "1\n"}, latch, true},
		{"unknown state", map[string]string{latch + "/state": "on\n"}, "", false},
		{"empty state", map[string]string{latch + "/state": ""}, "", false},
		{"no state", map[string]string{latch + "/enable": "0\n"}, "", false},
	}
	for _, c := range cases {
		root := t.TempDir()
		for p, v := range c.files {
			writeAttr(t, filepath.Join(root, p), v)
		}
		want := ""
		if c.dir != "" {
			want = filepath.Join(root, c.dir)
		}
		if dir, gpio := findPrivacy(root); dir != want || gpio != c.gpio {
			t.Errorf("%s: got %q, %v; want %q, %v", c.name, dir, gpio, want, c.gpio)
		}
	}
}

func TestPrivacyAttributes(t *testing.T) {
	defer func() { privacyOnce, privacyPath, privacyGPIO = sync.Once{}, "", false }()
	for _, gpio := range []bool{false, true} {
		state, trigger := "privacy_state", "privacy_trigger"
		if gpio {
			state, trigger = "state", "enable"
		}
		privacyOnce = sync.Once{}
		privacyOnce.Do(func() {})
		privacyPath, privacyGPIO = t.TempDir(), gpio

		writeAttr(t, filepath.Join(privacyPath, state), "0\n")
		if err := SetMuteButtonLED(true); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(privacyPath, trigger)); err != nil || string(b) != "1" {
			t.Fatalf("gpio=%v: %s = %q, %v", gpio, trigger, b, err)
		}
		writeAttr(t, filepath.Join(privacyPath, state), "1\n")
		if muted, err := PrivacyMuted(); err != nil || !muted {
			t.Fatalf("gpio=%v: muted=%v, %v", gpio, muted, err)
		}
	}
}
