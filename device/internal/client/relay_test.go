package client

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func selfSigned() (tls.Certificate, []byte) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "x"},
		DNSNames: []string{tlsServerName}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	d, _ := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	return tls.Certificate{Certificate: [][]byte{d}, PrivateKey: k},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})
}

// A hotel network that answers for home's address must not keep the Echo off
// the relay, whether it was at home earlier or meets another certificate.
func TestSomethingElseAnsweringForHomeIsNotHome(t *testing.T) {
	_, ca := selfSigned()
	other, _ := selfSigned()
	oldCA, oldTok, browse, reach, ready := credCAPath, credTokenPath, browseOnce, reachable, relayReady
	t.Cleanup(func() {
		credCAPath, credTokenPath, browseOnce, reachable, relayReady = oldCA, oldTok, browse, reach, ready
	})
	dir := t.TempDir()
	credCAPath, credTokenPath = filepath.Join(dir, "ca.pem"), filepath.Join(dir, "token")
	os.WriteFile(credCAPath, ca, 0o600)
	browseOnce = func(context.Context) (*discovery.ServerInfo, error) { return nil, errors.New("away") }
	reachable = func(string, time.Duration) bool { return true }

	for name, c := range map[string]struct{ wasHome, tls bool }{
		"closes the connection":                 {false, false},
		"closes it, and we were home this boot": {true, false},
		"has another certificate":               {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					if c.tls {
						tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{other}}).Handshake()
					}
					conn.Close()
				}
			}()
			s := &discovery.ServerInfo{Host: "127.0.0.1", Addr: ln.Addr().String(), TLSPort: ln.Addr().(*net.TCPAddr).Port}
			var tried atomic.Int32
			relayReady = func() bool { tried.Add(1); return false }
			cl := NewControlClient("G0X", nil, nil, nil)
			cl.lastServer = s
			if c.wasHome {
				cl.registeredWith = s
			}
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			cl.Run(ctx, NewDataClient("G0X", nil, nil, nil))
			if tried.Load() == 0 {
				t.Fatal("never tried the relay")
			}
		})
	}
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
