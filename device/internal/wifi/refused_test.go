package wifi

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func event(n int, reason string) string {
	return fmt.Sprintf("<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid=\"net\" auth_failures=%d duration=10 reason=%s", n, reason)
}

func TestParseRefused(t *testing.T) {
	for msg, want := range map[string]int{
		event(1, "WRONG_KEY"):         1,
		event(12, "WRONG_KEY"):        12,
		event(2, "CONN_FAILED"):       0,
		event(2, "AUTH_FAILED"):       0,
		"<3>CTRL-EVENT-SCAN-STARTED ": 0,
		"OK\n":                        0,
		"PONG\n":                      0,
		"":                            0,
		// An older supplicant gives no reason: not enough to go on.
		`<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="net" auth_failures=2 duration=20`: 0,
		// A network may be named anything, an event included.
		`<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="x auth_failures=9 reason=WRONG_KEY" auth_failures=1 duration=10 reason=CONN_FAILED`: 0,
		`<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="a \"b\" c" auth_failures=3 duration=30 reason=WRONG_KEY`:                            3,
	} {
		if got := parseRefused(msg); got != want {
			t.Errorf("%q: %d, want %d", msg, got, want)
		}
	}
}

func TestOnlyACountSeenFromTheStartIsBelieved(t *testing.T) {
	for _, c := range []struct {
		seen []int
		want bool
	}{
		{[]int{1}, false},
		{[]int{1, 0, 2}, true},
		{[]int{7, 8, 9}, false},   // the supplicant being replaced
		{[]int{7, 1}, false},      // then the new one's first
		{[]int{7, 8, 1, 2}, true}, // and its second
	} {
		var r refusalCount
		got := false
		for _, n := range c.seen {
			got = r.add(n)
		}
		if got != c.want {
			t.Errorf("%v: %v", c.seen, got)
		}
	}
}

// supplicant is the server half of a control socket.
func supplicant(t *testing.T, path string, say ...string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 256)
		for {
			n, from, err := c.ReadFromUnix(buf)
			if err != nil {
				return
			}
			if string(buf[:n]) == "ATTACH" {
				_, _ = c.WriteToUnix([]byte("OK\n"), from)
				for _, s := range say {
					_, _ = c.WriteToUnix([]byte(s), from)
				}
			}
		}
	}()
	return c
}

// A router whose password was changed: the supplicant being replaced is well
// into refusing the same network when the new one starts.
func TestFollowsTheNewSupplicantNotTheOld(t *testing.T) {
	joinRig(t, true, true)
	dir := t.TempDir()
	if err := os.WriteFile(emosConfP, []byte("ctrl_interface="+dir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, iface)
	old := supplicant(t, path, event(6, "WRONG_KEY"), event(7, "WRONG_KEY"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refused := watchRefused(ctx)
	select {
	case <-refused:
		t.Fatal("believed the old supplicant")
	case <-time.After(300 * time.Millisecond):
	}
	old.Close()
	_ = os.Remove(path)
	fresh := supplicant(t, path, event(1, "WRONG_KEY"), event(2, "WRONG_KEY"))
	defer fresh.Close()
	select {
	case <-refused:
	case <-time.After(3*ctrlCheck + time.Second):
		t.Fatal("never heard the new one")
	}
}

// Against a real wpa_supplicant's socket: WPA_SOCKET=/run/x/lo go test -run Real
func TestRealSupplicantAnswersAttach(t *testing.T) {
	path := os.Getenv("WPA_SOCKET")
	if path == "" {
		t.Skip("WPA_SOCKET not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if listenRefused(ctx, path) {
		t.Fatal("refused with nothing said")
	}
	if time.Since(start) < 4*time.Second {
		t.Fatal("the attachment did not hold")
	}
}
