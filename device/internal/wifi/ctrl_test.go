package wifi

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/platform"
)

// supplicant answers on dir/wlan0 as wpa_supplicant does, back to whatever
// address the request came from. A nil answer is a supplicant that is stuck.
func supplicant(t *testing.T, dir string, answer map[string]string) {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Net: "unixgram", Name: filepath.Join(dir, iface)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 256)
		for {
			n, from, err := c.ReadFromUnix(buf)
			if err != nil {
				return
			}
			if from == nil || answer == nil {
				continue
			}
			c.WriteToUnix([]byte(answer[string(buf[:n])]), from)
		}
	}()
}

// useDir points sockDir at a directory of the test's own.
func useDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "wpa") // short: a socket path is 108 bytes at most
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	onBase(t, platform.EmOS, "ctrl_interface="+dir+"\n", "")
	return dir
}

func noTool(t *testing.T) *[]string {
	t.Helper()
	var ran []string
	old := runTool
	runTool = func(a ...string) (string, error) { ran = append(ran, a...); return "from the tool", nil }
	t.Cleanup(func() { runTool = old })
	return &ran
}

func TestAskingTheSupplicantWritesNoFile(t *testing.T) {
	dir, ran := useDir(t), noTool(t)
	supplicant(t, dir, map[string]string{
		"STATUS":      "bssid=02:00:00:00:00:01\nssid=caf\\xc3\\xa9\nwpa_state=COMPLETED\n",
		"SIGNAL_POLL": "RSSI=-51\nLINKSPEED=72\nFREQUENCY=2437\n",
	})
	// A directory's times change whenever a file is made or removed in it, so
	// a socket file that is already gone again still shows.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, past, past); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(dir)
	if got := CurrentSSID(); got != "café" {
		t.Errorf("CurrentSSID() = %q", got)
	}
	if got := SignalPoll(); got != "RSSI=-51\nLINKSPEED=72\nFREQUENCY=2437\n" {
		t.Errorf("SignalPoll() = %q", got)
	}
	after, _ := os.Stat(dir)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("a file was made in the supplicant's directory, which is on the eMMC")
	}
	if len(*ran) != 0 {
		t.Errorf("wpa_cli ran: %v", *ran)
	}
}

func TestNoSupplicantIsNoAnswerAndNoTool(t *testing.T) {
	_, ran := useDir(t), noTool(t)
	if got := Status(); got != "" || len(*ran) != 0 {
		t.Errorf("Status() = %q, tool ran %v", got, *ran)
	}
}

func TestASupplicantThatDoesNotAnswerIsAskedThroughTheTool(t *testing.T) {
	dir, ran := useDir(t), noTool(t)
	supplicant(t, dir, nil)
	if got := Status(); got != "from the tool" || len(*ran) != 1 || (*ran)[0] != "status" {
		t.Errorf("Status() = %q, tool ran %v", got, *ran)
	}
}
