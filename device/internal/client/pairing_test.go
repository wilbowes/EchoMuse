package client

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestDialPlan(t *testing.T) {
	wss := dialAttempt{tls: true}
	wssPair := dialAttempt{tls: true, pairing: true}
	plain := dialAttempt{}
	plainPair := dialAttempt{pairing: true}

	tests := []struct {
		name    string
		hasCA   bool
		tlsPort int
		pairing bool
		want    []dialAttempt
	}{
		{"CA and TLS listener: wss only", true, 8770, false, []dialAttempt{wss}},
		{"CA, no TLS listener: nothing, never a plain downgrade", true, 0, false, nil},
		{"CA, pairing: wss, then plain to ask", true, 8770, true, []dialAttempt{wssPair, plainPair}},
		{"CA, no TLS listener, pairing: plain to ask", true, 0, true, []dialAttempt{plainPair}},
		{"no CA: plain", false, 8770, false, []dialAttempt{plain}},
		{"no CA, no listener: plain", false, 0, false, []dialAttempt{plain}},
		{"no CA, pairing: plain, asking", false, 8770, true, []dialAttempt{plainPair}},
	}
	for _, tt := range tests {
		got := dialPlan(tt.hasCA, tt.tlsPort, tt.pairing)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: dialPlan = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestTokenNeverRidesPlainWhenACAIsInstalled(t *testing.T) {
	withCA := linkCreds{tlsConf: &tls.Config{}, token: "secret"}
	noCA := linkCreds{token: "secret"}

	tests := []struct {
		name  string
		creds linkCreds
		url   string
		want  string
	}{
		{"CA, wss", withCA, "wss://10.0.0.1:8770", "secret"},
		{"CA, plain", withCA, "ws://10.0.0.1:8767", ""},
		{"no CA, plain", noCA, "ws://10.0.0.1:8767", "secret"},
		{"no token", linkCreds{}, "ws://10.0.0.1:8767", ""},
	}
	for _, tt := range tests {
		if got := tt.creds.headerFor(tt.url).Get("X-EM-Token"); got != tt.want {
			t.Errorf("%s: X-EM-Token = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestPairWindow(t *testing.T) {
	t0 := time.Unix(1000, 0)
	p := newPairState()

	if p.active(t0, "a") {
		t.Fatal("active before any hold")
	}
	if !p.open(t0, "a") {
		t.Fatal("first open should start the repeater")
	}
	if p.open(t0, "a") {
		t.Fatal("a second hold while the repeater runs must not start another")
	}
	if !p.active(t0.Add(pairWindow-time.Second), "a") {
		t.Fatal("closed before the window ran out")
	}
	if p.active(t0.Add(pairWindow), "a") {
		t.Fatal("still open at the end of the window")
	}

	// New credentials close it: the approval has been delivered, and the
	// redial it causes must not ask again.
	p.open(t0, "a")
	if p.active(t0.Add(time.Second), "b") {
		t.Fatal("open after the credentials changed")
	}
	if p.active(t0.Add(2*time.Second), "a") {
		t.Fatal("reopened by the old fingerprint")
	}
}

func TestPairRepeaterRestartsAfterItStops(t *testing.T) {
	t0 := time.Unix(1000, 0)
	p := newPairState()
	p.open(t0, "a")
	if !p.keepAsking(t0, "a") {
		t.Fatal("repeater stopped while the window is open")
	}
	if p.keepAsking(t0.Add(pairWindow), "a") {
		t.Fatal("repeater kept going after the window closed")
	}
	if !p.open(t0.Add(pairWindow+time.Second), "a") {
		t.Fatal("a hold after the repeater stopped must start a new one")
	}
}

func TestPairHold(t *testing.T) {
	var fired atomic.Int32
	h := NewPairHold(func() bool { return true }, func() { fired.Add(1) })
	h.hold = 30 * time.Millisecond

	// A tap: forwarded, nothing fires.
	if h.Event(true) || h.Event(false) {
		t.Fatal("a tap was swallowed")
	}
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 0 {
		t.Fatal("a tap started pairing")
	}

	// A hold: the press is forwarded, pairing starts once, the release is
	// swallowed.
	if h.Event(true) {
		t.Fatal("the press of a hold was swallowed")
	}
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 1 {
		t.Fatalf("fired %d times, want 1", fired.Load())
	}
	if !h.Event(false) {
		t.Fatal("the release ending a pairing hold was forwarded")
	}

	// The next tap is a tap again.
	if h.Event(true) || h.Event(false) {
		t.Fatal("a tap after a hold was swallowed")
	}
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 1 {
		t.Fatal("a released press fired later")
	}
}

// A hold on an Echo that is already paired (on wss) fires nothing, and its
// release goes on to HA as a long press (#841).
func TestPairHoldNotNeeded(t *testing.T) {
	var fired atomic.Int32
	var needed atomic.Bool
	h := NewPairHold(needed.Load, func() { fired.Add(1) })
	h.hold = 30 * time.Millisecond

	if h.Event(true) {
		t.Fatal("the press was swallowed")
	}
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 0 {
		t.Fatal("a hold on a paired Echo started pairing")
	}
	if h.Event(false) {
		t.Fatal("the release of an unneeded hold was swallowed")
	}

	// Asked when the hold completes: the link dropping mid-hold counts.
	h.Event(true)
	needed.Store(true)
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 1 || !h.Event(false) {
		t.Fatal("a hold that became needed did not pair")
	}
}

func TestPairingNeeded(t *testing.T) {
	for _, c := range []struct{ connected, tls, want bool }{
		{false, false, true}, // no link: the Echo that most needs it
		{false, true, true},  // a stale TLS flag with no link
		{true, false, true},  // plain: should be paired
		{true, true, false},  // wss: paired, the token was accepted
	} {
		if got := pairingNeeded(c.connected, c.tls); got != c.want {
			t.Errorf("connected=%v tls=%v: %v, want %v", c.connected, c.tls, got, c.want)
		}
	}
	if PairHoldDuration != 7*time.Second {
		t.Errorf("hold is %v, want 7s (#841)", PairHoldDuration)
	}
}

// "Refused" must mean a controller answered with a certificate our CA did not
// sign — never an unreachable one, which is the ordinary disconnected state.
func TestRefusedByTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	// A pool without the server's CA: what a device holding another
	// controller's CA sees.
	creds := linkCreds{tlsConf: &tls.Config{
		RootCAs:    x509.NewCertPool(),
		ServerName: "example.com",
	}}
	d := creds.dialer()
	_, _, err := d.Dial("wss://"+srv.Listener.Addr().String()+"/control", nil)
	if err == nil || !refusedByTLS(err) {
		t.Fatalf("a certificate from another CA is a refusal: %v", err)
	}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	_, _, err = d.Dial("wss://"+addr+"/control", nil)
	if err == nil || refusedByTLS(err) {
		t.Fatalf("nothing listening is not a refusal: %v", err)
	}
}

// A CA file that is present but unusable keeps the device a CA holder: no
// plain dial except to ask to pair, never the token on one, and no wss dial
// it cannot verify. Read as "no CA", it dialled plain with its token.
func TestAnUnusableCAFailsClosed(t *testing.T) {
	dir := t.TempDir()
	ca, tok := dir+"/ca.pem", dir+"/token"
	writeFile(t, ca, "-----BEGIN CERTIFICATE-----\nMIIB") // truncated push
	writeFile(t, tok, "secret\n")

	c := loadLinkCredsFrom(ca, tok)
	if !c.holdsCA() || c.tlsConf != nil {
		t.Fatalf("an unparseable CA must still count as held: %+v", c)
	}
	if got := c.headerFor("ws://10.99.0.1:8767").Get("X-EM-Token"); got != "" {
		t.Fatalf("token sent on a plain dial: %q", got)
	}
	if plan := dialPlan(c.holdsCA(), c.tlsPortFor(8770), false); len(plan) != 0 {
		t.Fatalf("outside a pairing window there must be nothing to dial, got %+v", plan)
	}
	plan := dialPlan(c.holdsCA(), c.tlsPortFor(8770), true)
	if len(plan) != 1 || plan[0].tls || !plan[0].pairing {
		t.Fatalf("in a pairing window: one plain dial asking to pair, got %+v", plan)
	}
}

func TestAnAbsentCAIsStillPlain(t *testing.T) {
	dir := t.TempDir()
	c := loadLinkCredsFrom(dir+"/ca.pem", dir+"/token")
	if c.holdsCA() {
		t.Fatal("no CA file must not count as a CA holder")
	}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// An Echo held on the wrong network asks to pair and for new WiFi. Back on the
// encrypted link it is paired, and must not go on asking.
func TestTheWindowClosesOnceTheEncryptedLinkIsUp(t *testing.T) {
	now := time.Now()
	p := newPairState()
	p.open(now, "a")
	p.linked(false)
	if !p.active(now, "a") {
		t.Fatal("closed over plain, where pairing is still needed")
	}
	p.linked(true)
	if p.active(now, "a") || p.keepAsking(now, "a") {
		t.Fatal("still asking to pair on the encrypted link")
	}
}
