package client

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wilbowes/EchoMuse/internal/discovery"
	"github.com/wilbowes/EchoMuse/internal/relay"
)

func TestNoCANoRelay(t *testing.T) {
	for _, c := range []linkCreds{{}, {caUnusable: true}, {token: "t"}} {
		if _, err := c.dialerFor(relay.BaseURL); err == nil {
			t.Errorf("%+v may dial the relay", c)
		}
	}
}

func TestNothingShippedSetsTestURL(t *testing.T) {
	filepath.WalkDir("../..", func(p string, _ os.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && !strings.HasSuffix(p, "relay/relay.go") {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "TestURL") {
				t.Errorf("%s uses TestURL", p)
			}
		}
		return nil
	})
}

// The real client against the real relay and the controller's real gate, with
// home unreachable. Run by controller/tools/relay_e2e.py.
func TestRelayEndToEnd(t *testing.T) {
	url := os.Getenv("EM_RELAY_E2E")
	if url == "" {
		t.Skip("EM_RELAY_E2E not set")
	}
	browse, reach, dial := browseOnce, reachable, relayDial
	t.Cleanup(func() { browseOnce, reachable, relayDial = browse, reach, dial })
	browseOnce = func(context.Context) (*discovery.ServerInfo, error) { return nil, errors.New("away") }
	reachable = func(string, time.Duration) bool { return false }
	relayDial = func(ctx context.Context, d relay.Dialer) (net.Conn, error) {
		d.TestURL = url
		return d.Dial(ctx)
	}
	up, down := make(chan struct{}, 8), make(chan struct{}, 8)
	c := NewControlClient("G0X", nil, nil, nil)
	c.OnConnected(func() { up <- struct{}{} })
	c.OnDisconnected(func() { down <- struct{}{} })
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	go c.Run(ctx, NewDataClient("G0X", nil, nil, nil))
	<-down
	for i := 1; i <= 2; i++ { // the second time after the harness cuts it
		select {
		case <-up:
			t.Logf("connected %d", i)
		case <-ctx.Done():
			t.Fatalf("never connected (%d)", i)
		}
	}
	time.Sleep(3 * time.Second) // let the harness see all three planes
}
