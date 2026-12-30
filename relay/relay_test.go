package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const testHost = "relay.example"

var testCode = strings.Repeat("k", minCode)

var b64 = base64.StdEncoding

func TestMain(m *testing.M) {
	authTimeout, openTimeout = 700*time.Millisecond, 700*time.Millisecond
	os.Exit(m.Run())
}

type peer struct {
	t    *testing.T
	pub  string
	priv ed25519.PrivateKey
}

func newPeer(t *testing.T) *peer {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &peer{t, b64.EncodeToString(pub), priv}
}

func (p *peer) id() string { k, _ := decodeKey(p.pub); return homeID(k) }

func start(t *testing.T) (*server, string) {
	s := newServer(config{host: testHost, code: testCode})
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	return s, "ws" + strings.TrimPrefix(srv.URL, "http")
}

// dial answers the challenge as role; edit may tamper with the answer.
func (p *peer) dial(url, role, host, code string, h hello, edit func(*hello)) *websocket.Conn {
	p.t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial(url+"/v1/"+role, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { ws.Close() })
	var ch challenge
	if err := ws.ReadJSON(&ch); err != nil {
		p.t.Fatal(err)
	}
	text := signedText(role, host, h.subject(role), ch.Nonce)
	h.V, h.Key = protoVersion, p.pub
	h.Sig = b64.EncodeToString(ed25519.Sign(p.priv, text))
	if code != "" {
		h.Code = b64.EncodeToString(accessMAC(code, text))
	}
	if edit != nil {
		edit(&h)
	}
	ws.WriteJSON(h)
	return ws
}

func next(t *testing.T, ws *websocket.Conn) (message, error) {
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var m message
	err := ws.ReadJSON(&m)
	return m, err
}

func want(t *testing.T, ws *websocket.Conn, typ string) message {
	t.Helper()
	m, err := next(t, ws)
	if err != nil || m.Type != typ {
		t.Fatalf("want %q, got %+v err=%v", typ, m, err)
	}
	return m
}

// gone requires a close by the relay, not a silence.
func gone(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		_, _, err := ws.ReadMessage()
		if err == nil {
			t.Fatal("got data, want the connection closed")
		}
		if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
			t.Fatal("still open, want it closed")
		}
		return
	}
}

func joinHome(t *testing.T, s *server, url string, h *peer, echoes ...string) *websocket.Conn {
	t.Helper()
	ws := h.dial(url, roleHome, testHost, testCode, hello{}, nil)
	want(t, ws, "ready")
	ws.WriteJSON(message{Type: "allow", Echoes: echoes})
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		s.hub.mu.Lock()
		hm := s.hub.homes[h.id()]
		n := -1
		if hm != nil {
			n = len(hm.allowed)
		}
		s.hub.mu.Unlock()
		if n == len(echoes) {
			return ws
		}
	}
	t.Fatal("allow list never applied")
	return nil
}

func connect(t *testing.T, url string, h, e *peer, ctl *websocket.Conn) (echo, far *websocket.Conn) {
	t.Helper()
	echo = e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil)
	o := want(t, ctl, "open")
	if o.Echo != e.pub {
		t.Fatal("open names another Echo")
	}
	far = h.dial(url, roleAccept, testHost, "", hello{ID: o.ID}, nil)
	want(t, far, "ready")
	want(t, echo, "ready")
	return
}

func TestBytesBothWays(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	a, b := connect(t, url, h, e, ctl)
	for _, d := range [][2]*websocket.Conn{{a, b}, {b, a}} {
		for _, n := range []int{0, 1, maxFrame} {
			in := bytes.Repeat([]byte{7}, n)
			d[0].WriteMessage(websocket.BinaryMessage, in)
			d[1].SetReadDeadline(time.Now().Add(3 * time.Second))
			_, out, err := d[1].ReadMessage()
			if err != nil || !bytes.Equal(in, out) {
				t.Fatalf("%d bytes: got %d, %v", n, len(out), err)
			}
		}
	}
	a.WriteMessage(websocket.BinaryMessage, make([]byte, maxFrame+1))
	gone(t, b)
}

// Rule 5: a signature is good for one nonce, role, host and subject.
func TestTamperedHandshakesRefused(t *testing.T) {
	_, url := start(t)
	h, other := newPeer(t), newPeer(t)
	cases := map[string]func() *websocket.Conn{
		"wrong host": func() *websocket.Conn { return h.dial(url, roleHome, "evil.example", testCode, hello{}, nil) },
		"another key": func() *websocket.Conn {
			return h.dial(url, roleHome, testHost, testCode, hello{}, func(x *hello) { x.Key = other.pub })
		},
		"other role": func() *websocket.Conn {
			return h.dial(url, roleHome, testHost, testCode, hello{}, func(x *hello) {
				x.Sig = b64.EncodeToString(ed25519.Sign(h.priv, signedText(roleEcho, testHost, testCode, "x")))
			})
		},
		"no signature": func() *websocket.Conn {
			return h.dial(url, roleHome, testHost, testCode, hello{}, func(x *hello) { x.Sig = "" })
		},
		"short key": func() *websocket.Conn {
			return h.dial(url, roleHome, testHost, testCode, hello{}, func(x *hello) { x.Key = "AAAA" })
		},
		"version": func() *websocket.Conn {
			return h.dial(url, roleHome, testHost, testCode, hello{}, func(x *hello) { x.V = 2 })
		},
	}
	for name, dial := range cases {
		t.Run(name, func(t *testing.T) { gone(t, dial()) })
	}
}

func TestSignatureIsNotReplayable(t *testing.T) {
	p := newPeer(t)
	n1, n2 := randomID(), randomID()
	sign := func(role, subject, nonce string) string {
		return b64.EncodeToString(ed25519.Sign(p.priv, signedText(role, testHost, subject, nonce)))
	}
	good := hello{V: 1, Key: p.pub, Home: "aa", Sig: sign(roleEcho, "aa", n1)}
	if _, err := verifyHello(roleEcho, testHost, n1, "", good); err != nil {
		t.Fatal("valid answer refused")
	}
	if _, err := verifyHello(roleEcho, testHost, n2, "", good); err == nil {
		t.Fatal("accepted for another nonce")
	}
	moved := good
	moved.Home = "bb"
	if _, err := verifyHello(roleEcho, testHost, n1, "", moved); err == nil {
		t.Fatal("accepted for another home")
	}
	if _, err := verifyHello(roleAccept, testHost, n1, "", good); err == nil {
		t.Fatal("accepted for another role")
	}
}

func TestAccessCode(t *testing.T) {
	s, url := start(t)
	gone(t, newPeer(t).dial(url, roleHome, testHost, "", hello{}, nil))
	gone(t, newPeer(t).dial(url, roleHome, testHost, testCode+"x", hello{}, nil))
	joinHome(t, s, url, newPeer(t))
}

// Rules 6 and 9: unknown home, unlisted Echo and wrong home all just close.
func TestEchoReachesOnlyItsHome(t *testing.T) {
	s, url := start(t)
	h1, h2, e, stranger := newPeer(t), newPeer(t), newPeer(t), newPeer(t)
	c1 := joinHome(t, s, url, h1, e.pub)
	joinHome(t, s, url, h2)
	gone(t, stranger.dial(url, roleEcho, testHost, "", hello{Home: h1.id()}, nil))
	gone(t, e.dial(url, roleEcho, testHost, "", hello{Home: h2.id()}, nil))
	gone(t, e.dial(url, roleEcho, testHost, "", hello{Home: newPeer(t).id()}, nil))
	c1.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, _, err := c1.ReadMessage(); err == nil {
		t.Fatal("home was told of a refused Echo")
	}
}

func TestAnotherHomeCannotClaimAStream(t *testing.T) {
	s, url := start(t)
	h, thief, e := newPeer(t), newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	joinHome(t, s, url, thief)
	echo := e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil)
	o := want(t, ctl, "open")
	gone(t, thief.dial(url, roleAccept, testHost, "", hello{ID: o.ID}, nil))
	far := h.dial(url, roleAccept, testHost, "", hello{ID: o.ID}, nil)
	want(t, far, "ready") // the thief's try did not spend the id
	want(t, echo, "ready")
	gone(t, h.dial(url, roleAccept, testHost, "", hello{ID: o.ID}, nil))
}

func TestRemovalClosesLiveStreams(t *testing.T) {
	s, url := start(t)
	h, e, keep := newPeer(t), newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub, keep.pub)
	a, b := connect(t, url, h, e, ctl)
	k, _ := connect(t, url, h, keep, ctl)
	ctl.WriteJSON(message{Type: "allow", Echoes: []string{keep.pub}})
	gone(t, a)
	gone(t, b)
	gone(t, e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil))
	if k.WriteMessage(websocket.BinaryMessage, []byte("x")) != nil {
		t.Fatal("the other Echo was dropped too")
	}
}

func TestStreamsCloseWithTheHome(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	a, _ := connect(t, url, h, e, ctl)
	ctl.Close()
	gone(t, a)
}

func TestReplacedHomeStartsWithNobodyAllowed(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	old := joinHome(t, s, url, h, e.pub)
	want(t, h.dial(url, roleHome, testHost, testCode, hello{}, nil), "ready")
	gone(t, old)
	gone(t, e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil))
}

func TestStreamsPerEchoBounded(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	for i := 0; i < maxStreamsPerEcho; i++ {
		e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil)
		want(t, ctl, "open")
	}
	gone(t, e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil))
}

func TestHomesPerAddressBounded(t *testing.T) {
	s, url := start(t)
	for i := 0; i < maxHomesPerAddr; i++ {
		joinHome(t, s, url, newPeer(t))
	}
	gone(t, newPeer(t).dial(url, roleHome, testHost, testCode, hello{}, nil))
}

func TestARelayWithNoCodeAdmitsNobody(t *testing.T) {
	p, n := newPeer(t), randomID()
	text := signedText(roleHome, testHost, "", n)
	h := hello{V: 1, Key: p.pub, Sig: b64.EncodeToString(ed25519.Sign(p.priv, text)), Code: b64.EncodeToString(accessMAC("", text))}
	if _, err := verifyHello(roleHome, testHost, n, "", h); err == nil {
		t.Fatal("no code configured, and a home was let in")
	}
}

func TestBadAllowListClosesTheHome(t *testing.T) {
	s, url := start(t)
	for _, bad := range [][]string{{"AAAA"}, make([]string, maxEchoes+1)} {
		ws := joinHome(t, s, url, newPeer(t))
		ws.WriteJSON(message{Type: "allow", Echoes: bad})
		gone(t, ws)
	}
}

func TestAddressLimiter(t *testing.T) {
	l, now := newAddrLimiter(), time.Now()
	for i := 0; i < addrBurst; i++ {
		if !l.allow("a", now) {
			t.Fatal("refused inside the burst")
		}
	}
	if l.allow("a", now) || !l.allow("b", now) {
		t.Fatal("limit is not per address")
	}
	for i := 0; i < maxAddrs+500; i++ {
		l.allow(string(rune(i))+"x", now)
	}
	if len(l.m) > maxAddrs {
		t.Fatalf("grew to %d", len(l.m))
	}
}

func TestClientAddr(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.1:5"
	r.Header.Set("X-Real", "2001:db8:1:2:3::4")
	if got := (&server{}).clientAddr(r); got != "192.0.2.1" {
		t.Fatalf("believed an unconfigured header: %s", got)
	}
	if got := (&server{addrHeader: "X-Real"}).clientAddr(r); got != "2001:db8:1:2::/64" {
		t.Fatal(got)
	}
}

func TestBrowsersAndPlainRequestsRefused(t *testing.T) {
	_, url := start(t)
	_, resp, err := websocket.DefaultDialer.Dial(url+"/v1/home", http.Header{"Origin": {"https://x.example"}})
	if err == nil || resp.StatusCode != 404 {
		t.Fatal("accepted a browser")
	}
}

func TestConfigRefusesHalfMeasures(t *testing.T) {
	good := map[string]string{"RELAY_HOST": testHost, "RELAY_ACCESS_CODE": strings.Repeat("k", minCode), "RELAY_BEHIND_TLS_PROXY": "1", "RELAY_ADDR_HEADER": "x-ip"}
	cases := map[string]map[string]string{
		"":                  {},
		"no host":           {"RELAY_HOST": ""},
		"host is a url":     {"RELAY_HOST": "https://x"},
		"no code":           {"RELAY_ACCESS_CODE": ""},
		"short code":        {"RELAY_ACCESS_CODE": "short"},
		"no tls":            {"RELAY_BEHIND_TLS_PROXY": ""},
		"proxy, no address": {"RELAY_ADDR_HEADER": ""},
		"half a cert":       {"RELAY_TLS_CERT": "x"},
	}
	for name, change := range cases {
		env := map[string]string{}
		for k, v := range good {
			env[k] = v
		}
		for k, v := range change {
			env[k] = v
		}
		_, err := loadConfig(func(k string) string { return env[k] })
		if (err == nil) != (name == "") {
			t.Errorf("%q: err=%v", name, err)
		}
	}
}

// stuckConn is a socket whose Close waits on a peer that has stopped reading.
type stuckConn struct {
	net.Conn
	release chan struct{}
}

func (s stuckConn) Close() error { <-s.release; return s.Conn.Close() }

type stuckListener struct {
	net.Listener
	release chan struct{}
}

func (l stuckListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return stuckConn{c, l.release}, nil
}

func TestStuckSocketDoesNotStallTheHub(t *testing.T) {
	s := newServer(config{host: testHost, code: testCode})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	srv := &http.Server{Handler: s.handler()}
	go srv.Serve(stuckListener{ln, release})
	t.Cleanup(func() { close(release); srv.Close() })
	url := "ws://" + ln.Addr().String()
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	connect(t, url, h, e, ctl)
	ctl.WriteJSON(message{Type: "allow"}) // closes the stream under the lock
	time.Sleep(100 * time.Millisecond)
	done := make(chan struct{})
	go func() { s.hub.counts(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("hub lock held while a socket closes")
	}
}

func TestSilentSocketIsClosed(t *testing.T) {
	_, url := start(t)
	ws, _, err := websocket.DefaultDialer.Dial(url+"/v1/home", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.ReadMessage() // the challenge, never answered
	gone(t, ws)
}

func TestAnUnansweredOpenIsClosed(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	echo := e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil)
	o := want(t, ctl, "open")
	gone(t, echo)
	gone(t, h.dial(url, roleAccept, testHost, "", hello{ID: o.ID}, nil)) // too late
}

func TestSilentSocketsPerAddressBounded(t *testing.T) {
	s, url := start(t)
	open := 0
	for i := 0; i < maxUnauthPerAddr+5; i++ {
		if ws, _, err := websocket.DefaultDialer.Dial(url+"/v1/home", nil); err == nil {
			defer ws.Close()
			open++
		}
	}
	if open != maxUnauthPerAddr {
		t.Fatalf("%d silent sockets from one address", open)
	}
	time.Sleep(authTimeout + 300*time.Millisecond)
	s.addrs.mu.Lock()
	defer s.addrs.mu.Unlock()
	if len(s.addrs.open) != 0 || len(s.unauth) != 0 {
		t.Fatal("their places were not given back")
	}
}

func TestNewConnectionsPerAddressLimited(t *testing.T) {
	_, url := start(t)
	refused := 0
	for i := 0; i < addrBurst+20; i++ {
		ws, r, err := websocket.DefaultDialer.Dial(url+"/v1/home", nil)
		if err == nil {
			ws.Close()
		} else if r != nil && r.StatusCode == http.StatusTooManyRequests {
			refused++
		}
	}
	if refused < 10 {
		t.Fatalf("only %d refused", refused)
	}
}

func TestBytesPerHomeLimited(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	a, b := connect(t, url, h, e, joinHome(t, s, url, h, e.pub))
	total := burstBytes + bytesPerSecond // the burst, then a second's worth
	go func() {
		for sent := 0; sent < total; sent += maxFrame {
			a.WriteMessage(websocket.BinaryMessage, make([]byte, maxFrame))
		}
	}()
	began := time.Now()
	for got := 0; got < total; got += maxFrame {
		b.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := b.ReadMessage(); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(began); took < 800*time.Millisecond {
		t.Fatalf("took %v, so nothing limited it", took)
	}
}

func TestEmptyFramesAreNotFree(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	a, b := connect(t, url, h, e, joinHome(t, s, url, h, e.pub))
	const n = 10240 // at 256 bytes each, the burst and then a second's worth
	go func() {
		for i := 0; i < n; i++ {
			a.WriteMessage(websocket.BinaryMessage, nil)
		}
	}()
	began := time.Now()
	for i := 0; i < n; i++ {
		b.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := b.ReadMessage(); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(began); took < 800*time.Millisecond {
		t.Fatalf("took %v, so nothing limited them", took)
	}
}

func TestSilentSocketsBoundedInAll(t *testing.T) {
	s, url := start(t)
	if cap(s.unauth) > 4096 {
		t.Fatalf("room for %d", cap(s.unauth))
	}
	for i := 0; i < cap(s.unauth); i++ {
		s.unauth <- struct{}{}
	}
	_, r, err := websocket.DefaultDialer.Dial(url+"/v1/home", nil)
	if err == nil || r.StatusCode != http.StatusServiceUnavailable {
		t.Fatal("let another in")
	}
}

func TestAPingFloodIsClosed(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	a, _ := connect(t, url, h, e, joinHome(t, s, url, h, e.pub))
	for i := 0; i < pingBurst*3; i++ {
		a.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second))
	}
	gone(t, a)
}

// Rule 11.
func TestNothingIsLoggedPerConnection(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	a, _ := connect(t, url, h, e, joinHome(t, s, url, h, e.pub))
	gone(t, newPeer(t).dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil))
	a.Close()
	time.Sleep(100 * time.Millisecond)
	if out.Len() != 0 {
		t.Fatalf("logged: %s", out.String())
	}
}

func FuzzHello(f *testing.F) {
	f.Add([]byte(`{"v":1,"key":"","sig":""}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		var h hello
		if json.Unmarshal(b, &h) != nil {
			return
		}
		if _, err := verifyHello(roleHome, testHost, "n", testCode, h); err == nil {
			t.Fatal("forged")
		}
	})
}

// A body announced and never sent held its socket for good.
func TestAnUnsentBodyIsClosed(t *testing.T) {
	s := newServer(config{host: testHost, code: testCode})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httpServer(s.handler())
	go srv.Serve(ln)
	defer srv.Close()
	for _, path := range []string{"/healthz", "/v1/home"} {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.Write([]byte("GET " + path + " HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n"))
		c.SetReadDeadline(time.Now().Add(5 * authTimeout))
		if _, err := io.Copy(io.Discard, c); err != nil {
			t.Errorf("%s: still open: %v", path, err)
		}
	}
}

// The deadline above must not reach a connection once it is upgraded.
func TestAnUpgradedConnectionOutlivesTheReadTimeout(t *testing.T) {
	s := newServer(config{host: testHost, code: testCode})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httpServer(s.handler())
	go srv.Serve(ln)
	defer srv.Close()
	url := "ws://" + ln.Addr().String()
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	time.Sleep(2 * authTimeout)
	echo, far := connect(t, url, h, e, ctl)
	time.Sleep(2 * authTimeout)
	echo.WriteMessage(websocket.BinaryMessage, []byte("hi"))
	if _, b, err := far.ReadMessage(); err != nil || string(b) != "hi" {
		t.Fatal(string(b), err)
	}
}

func TestOneSiteCannotTakeEveryPlace(t *testing.T) {
	l := newAddrLimiter()
	n := 0
	for i := range 64 { // 64 of a customer's /64s, inside one /48
		for range maxUnauthPerAddr {
			if l.enter(fmt.Sprintf("2001:db8:1:%x::/64", i)) {
				n++
			}
		}
	}
	if n != maxUnauthPerSite {
		t.Fatalf("one /48 held %d places", n)
	}
	if !l.enter("2001:db8:2::/64") || !l.enter("192.0.2.1") {
		t.Fatal("somebody else was refused")
	}
	l.exit("2001:db8:2::/64")
	l.exit("192.0.2.1")
	for i := range 4 {
		for range maxUnauthPerAddr {
			l.exit(fmt.Sprintf("2001:db8:1:%x::/64", i))
		}
	}
	if len(l.open) != 0 {
		t.Fatal("not all given back", l.open)
	}
}

// A neighbour behind the same public address uses up its allowance.
func TestAHomeIsHeardOnACrowdedAddress(t *testing.T) {
	s, url := start(t)
	h, e := newPeer(t), newPeer(t)
	ctl := joinHome(t, s, url, h, e.pub)
	echo := e.dial(url, roleEcho, testHost, "", hello{Home: h.id()}, nil)
	id := want(t, ctl, "open").ID
	for range addrBurst + 5 {
		s.addrs.allow("127.0.0.1", time.Now())
	}
	accept := func(id string) (*websocket.Conn, int) {
		ws, r, err := websocket.DefaultDialer.Dial(url+"/v1/accept", http.Header{streamHeader: {id}})
		if err != nil {
			return nil, r.StatusCode
		}
		return ws, 0
	}
	for _, bad := range []string{"", "made up"} {
		if _, code := accept(bad); code != http.StatusTooManyRequests {
			t.Fatalf("id %q: got %d", bad, code)
		}
	}
	far, _ := accept(id)
	if far == nil {
		t.Fatal("the home was refused")
	}
	defer far.Close()
	if _, code := accept(id); code != http.StatusTooManyRequests {
		t.Fatal("an id was good for a second dial", code)
	}
	var ch challenge
	far.ReadJSON(&ch)
	text := signedText(roleAccept, testHost, id, ch.Nonce)
	far.WriteJSON(hello{V: protoVersion, Key: h.pub, ID: id, Sig: b64.EncodeToString(ed25519.Sign(h.priv, text))})
	want(t, far, "ready")
	want(t, echo, "ready")
}
