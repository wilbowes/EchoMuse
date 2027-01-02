package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/wilbowes/EchoMuse/internal/relay"
)

// Device-link TLS credentials — pushed by the controller (provisioning
// wizard over adb, or an admin's approval over the shell plane; see
// pairing.go). Paths are coupled with controller/em_api.py DEVICE_TLS_DIR.
//
//	ca.pem — the controller CA the device pins (chain verification uses
//	         ONLY this pool; system roots are irrelevant)
//	token  — shared secret sent as X-EM-Token on all three WS dials
//
// Credentials are re-read on every dial attempt, so a push takes effect
// on the next reconnect without a process restart.
// Vars for the tests.
var (
	credCAPath    = "/data/local/etc/echomuse/ca.pem"
	credTokenPath = "/data/local/etc/echomuse/token"
)

// Must match the DNS SAN in the controller's server cert
// (controller/em_pki.py TLS_SERVER_NAME). It is an identity label,
// not a resolvable name — mDNS supplies the actual address.
const tlsServerName = "echomuse-controller"

// BuildUnix is the firmware build timestamp (seconds since epoch), set at
// build time via ldflags — see device/compile.sh. It floors the TLS
// verification clock: an Echo fresh off a reboot can sit at a bogus date
// until Android's NTP syncs, and a strict NotBefore check would then
// brick the connection that time sync itself may depend on.
var BuildUnix = ""

type linkCreds struct {
	tlsConf *tls.Config // nil — no usable CA on disk
	token   string      // "" — no token on disk
	// caUnusable: a CA file is there but cannot be used (unparseable, or a
	// read error other than absence). The device was given a CA, so it stays
	// a CA holder: no plain dial except to ask to pair, never the token on
	// one. Treating it as "no CA" dropped to plain ws and sent the token
	// there (persona review 2026-12-19); a truncated push is one way in.
	caUnusable bool
}

// holdsCA reports whether this device was given a CA, usable or not.
func (c linkCreds) holdsCA() bool { return c.tlsConf != nil || c.caUnusable }

// tlsPortFor is the TLS port a dial plan may use: none without a usable CA,
// because a wss dial it cannot verify must not be attempted.
func (c linkCreds) tlsPortFor(port int) int {
	if c.tlsConf == nil {
		return 0
	}
	return port
}

// loadLinkCreds reads the credential files. Absent files are the normal
// pre-rollout state, not an error.
func loadLinkCreds() linkCreds { return loadLinkCredsFrom(credCAPath, credTokenPath) }

func loadLinkCredsFrom(caPath, tokenPath string) linkCreds {
	var creds linkCreds

	if pem, err := os.ReadFile(caPath); err != nil {
		if !os.IsNotExist(err) {
			creds.caUnusable = true
			log.Printf("[tls] %s unreadable (%v) — no plain dial except to pair; re-pair to recover", caPath, err)
		}
	} else {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			creds.caUnusable = true
			log.Printf("[tls] %s holds no valid PEM certificate — no plain dial except to pair; re-pair to recover", caPath)
		} else {
			creds.tlsConf = &tls.Config{
				RootCAs:    pool,
				ServerName: tlsServerName,
				MinVersion: tls.VersionTLS12,
				Time:       tlsNow,
			}
		}
	}

	if tok, err := os.ReadFile(tokenPath); err == nil {
		creds.token = strings.TrimSpace(string(tok))
	}

	return creds
}

// headerFor returns the WS handshake headers for a dial to baseURL: the link
// token if one is installed, except on a plain dial by a device that holds a
// CA. Such a device dials plain only to ask to pair (pairing.go), and sending
// the token there would hand it to whatever answered.
func (c linkCreds) headerFor(baseURL string) http.Header {
	h := http.Header{}
	if c.token != "" && !(c.holdsCA() && strings.HasPrefix(baseURL, "ws://")) {
		h.Set("X-EM-Token", c.token)
	}
	return h
}

// dialer returns a websocket dialer carrying the pinned-CA TLS config
// (nil TLSClientConfig is fine for plain ws dials).
func (c linkCreds) dialer() websocket.Dialer {
	return websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		TLSClientConfig:  c.tlsConf,
		NetDialContext:   netDialer().DialContext,
	}
}

// relayDial is a seam for the end-to-end test.
var relayDial = func(ctx context.Context, d relay.Dialer) (net.Conn, error) { return d.Dial(ctx) }

// dialerFor is dialer, or for relay.BaseURL one whose raw connection goes
// through the relay with the same pinned-CA TLS inside it.
func (c linkCreds) dialerFor(baseURL string) (websocket.Dialer, error) {
	d := c.dialer()
	if baseURL != relay.BaseURL {
		return d, nil
	}
	// Rule 1 of docs/relay-security.md. A nil TLS config here would verify
	// against the system roots.
	if c.tlsConf == nil {
		return d, errors.New("no usable CA — the relay is not used without one")
	}
	cfg, err := relay.Load(relay.ConfigPath)
	if err != nil {
		return d, err
	}
	if cfg == nil {
		return d, errors.New("relay is switched off")
	}
	rd := relay.Dialer{Config: *cfg, KeyPath: relay.KeyPath, Net: netDialer().DialContext, Now: tlsNow}
	d.HandshakeTimeout = relay.DialTimeout + 10*time.Second
	d.NetDialContext = func(ctx context.Context, _, _ string) (net.Conn, error) { return relayDial(ctx, rd) }
	return d, nil
}

// relayReady reports whether this Echo may try the relay. A var for the tests.
var relayReady = func() bool {
	if loadLinkCreds().tlsConf == nil {
		return false
	}
	cfg, err := relay.Load(relay.ConfigPath)
	if err != nil {
		log.Printf("[relay] config unusable: %v", err)
	}
	return cfg != nil
}

// tlsNow is the verification clock for cert validity: never earlier than
// the firmware build time. The controller additionally backdates its certs
// 10 years (see em_pki.py), so between the two, a wrong device clock in
// either direction cannot strand the device off the network.
func tlsNow() time.Time {
	now := time.Now()
	if BuildUnix != "" {
		if sec, err := strconv.ParseInt(BuildUnix, 10, 64); err == nil {
			if bt := time.Unix(sec, 0); now.Before(bt) {
				return bt
			}
		}
	}
	return now
}
