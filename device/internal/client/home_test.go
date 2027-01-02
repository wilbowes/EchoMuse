package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wilbowes/EchoMuse/internal/discovery"
)

// atHome is an Echo that has just started, with a CA and home's saved address.
func atHome(t *testing.T, ca []byte, saved *discovery.ServerInfo) {
	t.Helper()
	oldCA, oldTok, oldHome, ready := credCAPath, credTokenPath, homePath, relayReady
	t.Cleanup(func() { credCAPath, credTokenPath, homePath, relayReady = oldCA, oldTok, oldHome, ready })
	dir := t.TempDir()
	credCAPath, credTokenPath = filepath.Join(dir, "ca.pem"), filepath.Join(dir, "token")
	homePath = filepath.Join(dir, "home.json")
	if ca != nil {
		os.WriteFile(credCAPath, ca, 0o600)
	}
	if saved != nil {
		if err := discovery.SaveHome(homePath, saved); err != nil {
			t.Fatal(err)
		}
	}
	relayReady = func() bool { return true }
}

func TestARestartGoesToTheSavedHomeWithoutMDNS(t *testing.T) {
	_, ca := selfSigned()
	home := &discovery.ServerInfo{Host: "10.0.0.5", Port: 8767, Addr: "10.0.0.5:8767", TLSPort: 8770}
	atHome(t, ca, home)
	up, none := true, (*discovery.ServerInfo)(nil)
	browses := stubDiscovery(t, &up, &none)
	c := NewControlClient("G0X", nil, nil, nil)

	if s, err := c.findController(context.Background()); err != nil || *s != *home || *browses != 0 {
		t.Fatalf("got %v, %v after %d browses; want the saved home and none", s, err, *browses)
	}
	// It did not register, so mDNS gets the next round, and the one after
	// tries the saved address again.
	if s, _ := c.findController(context.Background()); s != nil || *browses != 1 {
		t.Fatalf("got %v after %d browses; want one browse", s, *browses)
	}
	if s, _ := c.findController(context.Background()); s == nil || *browses != 1 {
		t.Fatal("the saved address was not tried again")
	}
}

func TestTheSavedHomeNeedsACAAndNoPairing(t *testing.T) {
	_, ca := selfSigned()
	home := &discovery.ServerInfo{Host: "10.0.0.5", Port: 8767, Addr: "10.0.0.5:8767", TLSPort: 8770}
	up, none := true, (*discovery.ServerInfo)(nil)
	stubDiscovery(t, &up, &none)
	for name, tc := range map[string]struct {
		ca      []byte
		pairing bool
	}{"no CA": {nil, false}, "pairing": {ca, true}} {
		t.Run(name, func(t *testing.T) {
			atHome(t, tc.ca, home)
			c := NewControlClient("G0X", nil, nil, nil)
			if tc.pairing {
				c.pair.open(time.Now(), credFingerprint()) // the window without its repeater
			}
			if s, _ := c.findController(context.Background()); s != nil {
				t.Fatalf("used the saved address: %v", s)
			}
		})
	}
}

// Dropped from the relay, an Echo looks at home's address and goes straight
// back; one that left because home answered searches for it.
func TestAnEchoThatWasAwayDoesNotBrowseFirst(t *testing.T) {
	up, none := false, (*discovery.ServerInfo)(nil)
	browses := stubDiscovery(t, &up, &none)
	atHome(t, nil, nil)
	c := NewControlClient("G0X", nil, nil, nil)
	c.wasAway = true
	c.findController(context.Background())
	if *browses != 0 {
		t.Fatal("browsed before going back to the relay")
	}
	c.wentHome.Store(time.Now().UnixNano())
	c.findController(context.Background())
	if *browses != 1 {
		t.Fatal("left the relay for home and did not look for it")
	}
}

// The controller restarts: the round's probe and browse miss it, and it is
// back by the time the relay would be tried.
func TestAControllerBackFromARestartIsNotGoneRound(t *testing.T) {
	mine, ca := selfSigned()
	up := websocket.Upgrader{}
	dataUp := make(chan struct{}, 8)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		if r.URL.Path == "/control" {
			ws.ReadMessage()
			ws.WriteJSON(map[string]string{"type": "ack"})
		} else {
			dataUp <- struct{}{}
		}
		for {
			if _, _, err := ws.ReadMessage(); err != nil {
				return
			}
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{mine}}
	srv.StartTLS()
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	home := &discovery.ServerInfo{Host: "127.0.0.1", Port: port, Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), TLSPort: port}
	atHome(t, ca, nil)

	browse, reach := browseOnce, reachable
	t.Cleanup(func() { browseOnce, reachable = browse, reach })
	rounds := 0
	reachable = func(string, time.Duration) bool { rounds++; return rounds > 1 }
	browseOnce = func(context.Context) (*discovery.ServerInfo, error) { return nil, errors.New("missed") }

	var tried atomic.Bool
	oldOut := log.Writer()
	t.Cleanup(func() { log.SetOutput(oldOut) })
	log.SetOutput(writerFunc(func(b []byte) (int, error) {
		if bytes.Contains(b, []byte("trying the relay")) {
			tried.Store(true)
		}
		return oldOut.Write(b)
	}))

	c := NewControlClient("G0X", nil, nil, nil)
	c.lastServer = home
	on := make(chan struct{}, 1)
	c.OnConnected(func() { on <- struct{}{} })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	ended := make(chan struct{})
	defer func() {
		cancel()
		c.connMu.Lock()
		if c.conn != nil {
			c.conn.Close() // what ends the read loop
		}
		c.connMu.Unlock()
		<-ended
	}()
	go func() { c.Run(ctx, NewDataClient("G0X", nil, nil, nil)); close(ended) }()
	select {
	case <-on:
	case <-ctx.Done():
		t.Fatal("never connected")
	}
	if tried.Load() {
		t.Fatal("tried the relay while home answered")
	}
	select {
	case <-dataUp: // or it still reads the credentials as the test puts them back
	case <-ctx.Done():
		t.Fatal("the data link never connected")
	}
	c.serverAddrMu.RLock()
	defer c.serverAddrMu.RUnlock()
	if c.registeredWith == viaRelay || c.registeredWith == nil || c.registeredWith.Addr != home.Addr {
		t.Fatalf("registered with %v; want home", c.registeredWith)
	}
	if got := discovery.LoadHome(homePath); got == nil || *got != *home {
		t.Fatalf("kept %v; want home", got)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// Home's address changed while the Echo was away.
func TestHomeIsFoundAtANewAddress(t *testing.T) {
	mine, ca := selfSigned()
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{mine}}
	srv.StartTLS()
	defer srv.Close()
	gone, _ := net.Listen("tcp", "127.0.0.1:0")
	gone.Close()
	at := func(l net.Listener) *discovery.ServerInfo {
		p := l.Addr().(*net.TCPAddr).Port
		return &discovery.ServerInfo{Host: "127.0.0.1", Port: p, Addr: l.Addr().String(), TLSPort: p}
	}
	atHome(t, ca, at(gone))
	up, found := false, at(srv.Listener)
	stubDiscovery(t, &up, &found)
	c := NewControlClient("G0X", nil, nil, nil)
	if c.homeAnswers(false) {
		t.Fatal("home answered at an address nobody has")
	}
	if !c.homeAnswers(true) {
		t.Fatal("home was not found at its new address")
	}
}
