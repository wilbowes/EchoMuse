// Package relay is the Echo's way home from another network: a connection to
// a relay, which joins it to this Echo's own controller.
//
// docs/relay-security.md is the threat model and the protocol. The relay is
// untrusted: Dial returns raw bytes, and the caller runs the ordinary TLS
// link, checked against the pinned CA, inside them.
package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/x509roots/fallback/bundle"

	"github.com/wilbowes/EchoMuse/internal/atomicfile"
)

// Vars for the tests.
var (
	ConfigPath = "/data/local/etc/echomuse/relay.json"
	KeyPath    = "/data/local/etc/echomuse/relay.key"
)

const (
	// BaseURL stands for "through the relay" where the link code keeps the
	// address it dialled. Never resolved: .invalid is reserved (RFC 6761).
	BaseURL = "wss://relay.invalid"

	// DialTimeout covers reaching the relay and its wait for the controller.
	DialTimeout = 20 * time.Second

	maxFrame   = 65536
	writeChunk = 32768
	protoLabel = "echomuse-relay/1"
)

// Config is where to go. An absent file means the relay is off.
type Config struct {
	Host string `json:"host"` // the relay's name
	Home string `json:"home"` // the controller's id there
}

func (c Config) valid() error {
	if len(c.Host) > 253 || !strings.Contains(c.Host, ".") || c.Host != strings.ToLower(c.Host) ||
		strings.Trim(c.Host, "abcdefghijklmnopqrstuvwxyz0123456789-.") != "" || net.ParseIP(c.Host) != nil {
		return errors.New("relay host is not a host name")
	}
	if b, err := hex.DecodeString(c.Home); err != nil || len(b) != 32 || c.Home != strings.ToLower(c.Home) {
		return errors.New("home id is not a SHA-256 in lower-case hex")
	}
	return nil
}

// Load reads the config, or nil when the relay is off or the file is bad.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if err := c.valid(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Save stores the config, or removes it for nil. An unchanged file is left
// alone, since the controller repeats this on every connection.
func Save(path string, c *Config) error {
	if c == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := c.valid(); err != nil {
		return err
	}
	if old, err := Load(path); err == nil && old != nil && *old == *c {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, 0o600)
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s does not hold a key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// PublicKey returns this Echo's relay key, making it on first use. The
// private half never leaves the Echo. A damaged file is replaced: the
// controller learns the new key at home, over the authenticated link.
func PublicKey(path string) (string, error) {
	key, err := loadKey(path)
	if err != nil {
		seed := make([]byte, ed25519.SeedSize)
		rand.Read(seed) // never returns an error; it aborts instead
		if err := atomicfile.Write(path, []byte(base64.StdEncoding.EncodeToString(seed)), 0o600); err != nil {
			return "", err
		}
		key = ed25519.NewKeyFromSeed(seed)
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}

func signedText(host, home, nonce string) []byte {
	return []byte(strings.Join([]string{protoLabel, "echo", host, home, nonce}, "\n"))
}

// outerTLS checks the relay's certificate against the public roots, with its
// dates judged leniently: an Echo boots in 2010 and learns the time from its
// controller, which it cannot reach before this. now is never earlier than
// the firmware's build, and a certificate newer than that is taken from its
// first day. Nothing private depends on this layer.
func outerTLS(host string, roots *x509.CertPool, now func() time.Time) *tls.Config {
	return &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		// Verified below instead, name and chain included.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("relay sent no certificate")
			}
			at := now()
			inter := x509.NewCertPool()
			for i, c := range cs.PeerCertificates {
				if c.NotBefore.After(at) {
					at = c.NotBefore
				}
				if i > 0 {
					inter.AddCert(c)
				}
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{
				DNSName: host, Roots: roots, Intermediates: inter, CurrentTime: at,
			})
			return err
		},
	}
}

// Dialer reaches one relay.
type Dialer struct {
	Config  Config
	KeyPath string
	Net     func(ctx context.Context, network, addr string) (net.Conn, error)
	Now     func() time.Time

	// TestURL replaces wss to Config.Host. Set by tests and nothing else
	// (TestNothingShippedSetsTestURL).
	TestURL string
}

// Dial returns a byte stream to the controller's device listener.
func (d Dialer) Dial(ctx context.Context) (net.Conn, error) {
	if err := d.Config.valid(); err != nil {
		return nil, err
	}
	key, err := loadKey(d.KeyPath)
	if err != nil {
		return nil, err
	}
	url := d.TestURL
	// Go reads a response's headers with no limit of its own.
	var raw *capped
	ws := websocket.Dialer{HandshakeTimeout: DialTimeout,
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dial := d.Net
			if dial == nil {
				dial = (&net.Dialer{}).DialContext
			}
			c, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			raw = &capped{Conn: c, left: maxUpgrade}
			return raw, nil
		}}
	if url == "" {
		url = "wss://" + d.Config.Host
		roots := x509.NewCertPool()
		for r := range bundle.Roots() {
			c, err := x509.ParseCertificate(r.Certificate)
			if err != nil {
				return nil, err
			}
			if r.Constraint == nil {
				roots.AddCert(c)
			} else {
				roots.AddCertWithConstraint(c, r.Constraint)
			}
		}
		ws.TLSClientConfig = outerTLS(d.Config.Host, roots, d.Now)
	}
	conn, _, err := ws.DialContext(ctx, url+"/v1/echo", nil)
	if err != nil {
		return nil, err
	}
	raw.open = true // from here on each frame is bounded instead
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := d.greet(conn, key); err != nil {
		conn.Close()
		return nil, fmt.Errorf("relay did not connect us: %w", err)
	}
	return &stream{ws: conn}, nil
}

func (d Dialer) greet(ws *websocket.Conn, key ed25519.PrivateKey) error {
	ws.SetReadLimit(maxFrame)
	deadline := time.Now().Add(DialTimeout)
	ws.SetReadDeadline(deadline)
	ws.SetWriteDeadline(deadline)
	var ch struct {
		V     int    `json:"v"`
		Nonce string `json:"nonce"`
	}
	if err := ws.ReadJSON(&ch); err != nil {
		return err
	}
	if n, err := base64.StdEncoding.Strict().DecodeString(ch.Nonce); err != nil || len(n) != 32 || ch.V != 1 {
		return errors.New("bad challenge")
	}
	if err := ws.WriteJSON(map[string]any{
		"v": 1, "home": d.Config.Home,
		"key": base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
		"sig": base64.StdEncoding.EncodeToString(ed25519.Sign(key, signedText(d.Config.Host, d.Config.Home, ch.Nonce))),
	}); err != nil {
		return err
	}
	var r struct {
		Type string `json:"type"`
	}
	if err := ws.ReadJSON(&r); err != nil {
		return err
	}
	if r.Type != "ready" {
		return errors.New("bad reply")
	}
	ws.SetReadDeadline(time.Time{})
	ws.SetWriteDeadline(time.Time{})
	return nil
}

// maxUpgrade is what a relay may send before the connection is a WebSocket:
// its certificates (a chain is under 10 KB) and one short response.
const maxUpgrade = 64 << 10

// capped refuses to read past its allowance until open is set. One goroutine
// reads it, the one that dials and then sets open.
type capped struct {
	net.Conn
	left int
	open bool
}

func (c *capped) Read(p []byte) (int, error) {
	if c.open {
		return c.Conn.Read(p)
	}
	if c.left <= 0 {
		return 0, errors.New("relay sent too much before connecting")
	}
	n, err := c.Conn.Read(p[:min(len(p), c.left)])
	c.left -= n
	return n, err
}

// stream is the WebSocket as a net.Conn. tls.Conn, the only user, never
// calls Read or Write concurrently with itself.
type stream struct {
	ws   *websocket.Conn
	rest []byte
}

func (s *stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(s.rest) == 0 {
		kind, b, err := s.ws.ReadMessage()
		if err != nil {
			return 0, err
		}
		if kind != websocket.BinaryMessage {
			return 0, errors.New("relay sent something other than data")
		}
		s.rest = b
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *stream) Write(p []byte) (int, error) {
	sent := 0
	for sent < len(p) {
		end := min(sent+writeChunk, len(p))
		if err := s.ws.WriteMessage(websocket.BinaryMessage, p[sent:end]); err != nil {
			return sent, err
		}
		sent = end
	}
	return sent, nil
}

func (s *stream) Close() error         { return s.ws.Close() }
func (s *stream) LocalAddr() net.Addr  { return s.ws.LocalAddr() }
func (s *stream) RemoteAddr() net.Addr { return s.ws.RemoteAddr() }
func (s *stream) SetDeadline(t time.Time) error {
	s.ws.SetWriteDeadline(t)
	return s.ws.SetReadDeadline(t)
}
func (s *stream) SetReadDeadline(t time.Time) error  { return s.ws.SetReadDeadline(t) }
func (s *stream) SetWriteDeadline(t time.Time) error { return s.ws.SetWriteDeadline(t) }
