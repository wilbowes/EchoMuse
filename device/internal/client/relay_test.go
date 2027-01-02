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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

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

// An Echo goes home only to its own controller, and only when idle.
func TestGoingHomeFromTheRelay(t *testing.T) {
	mine, ca := selfSigned()
	other, _ := selfSigned()
	oldCA, oldEvery, browse := credCAPath, homeCheckEvery, browseOnce
	t.Cleanup(func() { credCAPath, homeCheckEvery, browseOnce = oldCA, oldEvery, browse })
	credCAPath = filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(credCAPath, ca, 0o600)
	homeCheckEvery = 100 * time.Millisecond
	browseOnce = func(context.Context) (*discovery.ServerInfo, error) { return nil, errors.New("nobody") }
	for name, tc := range map[string]struct {
		cert tls.Certificate
		busy string
		goes bool
	}{"home": {mine, "", true}, "something else": {other, "", false}, "in use": {mine, "sound", false},
		"updating": {mine, "shell", false}, "just tried": {mine, "tried", false}} {
		t.Run(name, func(t *testing.T) {
			ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tc.cert}})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					c.(*tls.Conn).Handshake()
					c.Close()
				}
			}()
			c, data := NewControlClient("G0X", nil, nil, nil), NewDataClient("G0X", nil, nil, nil)
			c.lastServer = &discovery.ServerInfo{Host: "127.0.0.1", TLSPort: ln.Addr().(*net.TCPAddr).Port}
			switch tc.busy {
			case "sound":
				data.lastAudio.Store(time.Now().UnixNano())
			case "shell":
				c.shellsLive.Add(1)
			case "tried":
				// ten times homeCheckEvery is past the wait below
				c.wentHome.Store(time.Now().UnixNano())
			}
			conn, closed := wsPair(t)
			done := make(chan struct{})
			ended := make(chan struct{})
			defer func() { close(done); <-ended }()
			go func() { c.watchForHome(done, data, conn); close(ended) }()
			select {
			case <-closed:
				if !tc.goes {
					t.Fatal("left the relay")
				}
			case <-time.After(700 * time.Millisecond):
				if tc.goes {
					t.Fatal("stayed on the relay")
				}
			}
		})
	}
}

// wsPair is a live WebSocket and a channel that closes when it does.
func wsPair(t *testing.T) (*websocket.Conn, <-chan struct{}) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil); err == nil {
			ws.ReadMessage()
			ws.Close()
		}
	}))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	closed := make(chan struct{})
	go func() { conn.ReadMessage(); close(closed) }()
	return conn, closed
}

func relayFiles(t *testing.T) {
	t.Helper()
	cfg, key, ca, tok := relay.ConfigPath, relay.KeyPath, credCAPath, credTokenPath
	t.Cleanup(func() { relay.ConfigPath, relay.KeyPath, credCAPath, credTokenPath = cfg, key, ca, tok })
	d := t.TempDir()
	relay.ConfigPath, relay.KeyPath = filepath.Join(d, "relay.json"), filepath.Join(d, "relay.key")
	credCAPath, credTokenPath = filepath.Join(d, "ca.pem"), filepath.Join(d, "token")
}

// Rule 14: anybody can answer mDNS for an Echo on a plain link.
func TestRelaySettingsAreTakenOnlyOverTLS(t *testing.T) {
	relayFiles(t)
	msg := []byte(`{"enabled":true,"host":"relay.example.com","home":"` + strings.Repeat("ab", 32) + `"}`)
	c := NewControlClient("G0X", nil, nil, nil)
	c.onRelayConfig(msg)
	if cfg, _ := relay.Load(relay.ConfigPath); cfg != nil {
		t.Fatal("taken over a plain link")
	}
	c.connTLS = true
	c.onRelayConfig(msg)
	if cfg, _ := relay.Load(relay.ConfigPath); cfg == nil {
		t.Fatal("not taken over TLS")
	}
	c.connTLS = false
	c.onRelayConfig([]byte(`{"enabled":false}`))
	if cfg, _ := relay.Load(relay.ConfigPath); cfg == nil {
		t.Fatal("switched off over a plain link")
	}
}

// The whole trip: registered through the relay, home appears, back it goes.
func TestARelayConnectionWatchesForHome(t *testing.T) {
	relayFiles(t)
	cert, ca := selfSigned()
	os.WriteFile(credCAPath, ca, 0o600)
	relay.Save(relay.ConfigPath, &relay.Config{Host: "relay.example.com", Home: strings.Repeat("ab", 32)})
	every, dial := homeCheckEvery, relayDial
	t.Cleanup(func() { homeCheckEvery, relayDial = every, dial })
	homeCheckEvery = 50 * time.Millisecond

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		ws.ReadMessage()
		ws.WriteJSON(map[string]string{"type": "ack"})
		ws.ReadMessage()
		ws.ReadMessage()
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	relayDial = func(context.Context, relay.Dialer) (net.Conn, error) {
		return net.Dial("tcp", srv.Listener.Addr().String())
	}
	c := NewControlClient("G0X", nil, nil, nil)
	c.lastServer = &discovery.ServerInfo{Host: "127.0.0.1", TLSPort: srv.Listener.Addr().(*net.TCPAddr).Port}
	done := make(chan struct{})
	go func() {
		c.connect(context.Background(), viaRelay, NewDataClient("G0X", nil, nil, nil))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stayed on the relay")
	}
	if !c.reached(viaRelay) || c.wentHome.Load() == 0 {
		t.Fatal("ended for some other reason")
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
