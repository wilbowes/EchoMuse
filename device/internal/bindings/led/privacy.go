package led

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Amazon's privacy driver, present on the FireOS 6 kernel (amz_priv.c, driven
// from kpd.c) and absent on biscuit's FireOS 5 kernel; rook's FireOS 5 kernel
// has it on the keypad. Where it exists it owns gpio444 — the
// mute button LED, which it names amz_priv_trig — so the sysfs GPIO path above
// fails with EBUSY and the LED is the driver's to light.
//
// What the source says, confirmed on 15LE 2026-09-26:
//   - It toggles its own state on every mute-button release: entering waits
//     300ms (privacy_timer_on reads 1 meanwhile), leaving is immediate.
//   - Software can ENTER privacy (write 1 to privacy_trigger) and can never
//     leave it: "ignore exit privacy mode from software". Only the button
//     unmutes the LED.
//   - It always boots unmuted, whatever our persisted mute says.
//
// The Dot 3 family has gpio-privacy instead, first used by Devily0204 (#1224).
// From Amazon's source (gpio_privacy.c and donut-pvt.dts, 6.5.7.1 release):
//   - The mute is a hardware latch. `state` reads its pin, 1 = muted, with the
//     pin's polarity already applied.
//   - KEY_MUTE reports the latch changing, whatever changed it: our own entry
//     sends one too. It comes 200ms after the last change, so two presses
//     inside that send one event and leave the latch where it was.
//   - Writing 1 to `enable` (write-only) enters, and fails with ETIMEDOUT if
//     the latch has not taken it within 100ms. 0 is refused.
//
// Found by name, never by the keypad's address.
// Never read power_button_state: it reads a mute GPIO biscuit's device tree
// does not define, and it blocked the console on read.
var (
	privacyOnce sync.Once
	privacyPath string
	privacyGPIO bool
)

func privacyDir() string {
	privacyOnce.Do(func() {
		privacyPath, privacyGPIO = findPrivacy("/sys/devices")
	})
	return privacyPath
}

// findPrivacy takes gpio-privacy only if its state reads as 0 or 1: following
// a value we cannot interpret would leave the button unable to unmute.
func findPrivacy(root string) (dir string, gpio bool) {
	matches, _ := filepath.Glob(filepath.Join(root, "soc/*/amz_privacy/privacy_state"))
	if len(matches) > 0 {
		return filepath.Dir(matches[0]), false
	}
	// rook's FireOS 5 kernel has the same driver's attributes on the keypad
	// itself (05EU, 2026-10-19: privacy_state, privacy_trigger one-way,
	// privacy_timer_on). biscuit's FireOS 5 keypad has none of them (VVV,
	// 2026-12-15), so this finds nothing there.
	matches, _ = filepath.Glob(filepath.Join(root, "soc/*.keypad/privacy_state"))
	if len(matches) > 0 {
		return filepath.Dir(matches[0]), false
	}
	dir = filepath.Join(root, "platform/gpio-privacy")
	if _, err := readLatch(dir); err != nil {
		return "", false
	}
	return dir, true
}

func readLatch(dir string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, "state"))
	if err != nil {
		return false, fmt.Errorf("privacy driver: read state: %w", err)
	}
	switch v := strings.TrimSpace(string(b)); v {
	case "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("privacy driver: state is %q, want 0 or 1", v)
	}
}

// PrivacyDriver reports whether Amazon's privacy driver owns the mute LED.
func PrivacyDriver() bool { return privacyDir() != "" }

// PrivacyLatch reports whether that driver is gpio-privacy.
func PrivacyLatch() bool { return privacyDir() != "" && privacyGPIO }

func readPrivacyFlag(name string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(privacyDir(), name))
	if err != nil {
		return false, fmt.Errorf("privacy driver: read %s: %w", name, err)
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

// PrivacyMuted is the driver's own mute state (and so its LED).
func PrivacyMuted() (bool, error) {
	if PrivacyLatch() {
		return readLatch(privacyDir())
	}
	return readPrivacyFlag("privacy_state")
}

// PrivacyEntering reports a button-started entry still in its 300ms wait.
func PrivacyEntering() (bool, error) { return readPrivacyFlag("privacy_timer_on") }

// EnterPrivacy puts the driver in its muted state, lighting the LED. There is
// no inverse.
func EnterPrivacy() error {
	name := "privacy_trigger"
	if PrivacyLatch() {
		name = "enable"
	}
	if err := os.WriteFile(filepath.Join(privacyDir(), name), []byte("1"), 0644); err != nil {
		return fmt.Errorf("privacy driver: write %s: %w", name, err)
	}
	return nil
}
