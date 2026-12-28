package main

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The outer handshake. docs/relay-security.md is the contract; rule numbers
// in this package refer to it.

const (
	protoVersion = 1
	protoLabel   = "echomuse-relay/1"

	roleHome   = "home"
	roleAccept = "accept"
	roleEcho   = "echo"
)

// errRefused is the only thing a failed handshake reports (rule 9).
var errRefused = errors.New("refused")

type challenge struct {
	V     int    `json:"v"`
	Nonce string `json:"nonce"`
}

type hello struct {
	V    int    `json:"v"`
	Key  string `json:"key"`
	Sig  string `json:"sig"`
	Code string `json:"code,omitempty"` // home
	ID   string `json:"id,omitempty"`   // accept
	Home string `json:"home,omitempty"` // echo
}

func (h hello) subject(role string) string {
	switch role {
	case roleAccept:
		return h.ID
	case roleEcho:
		return h.Home
	}
	return ""
}

// signedText is what both signature and access code cover (rule 5).
func signedText(role, host, subject, nonce string) []byte {
	return []byte(strings.Join([]string{protoLabel, role, host, subject, nonce}, "\n"))
}

func homeID(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

func randomID() string {
	b := make([]byte, 32)
	rand.Read(b) // crypto/rand.Read never returns an error; it aborts instead
	return base64.StdEncoding.EncodeToString(b)
}

func decodeKey(s string) (ed25519.PublicKey, bool) {
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, false
	}
	return ed25519.PublicKey(b), true
}

func accessMAC(code string, text []byte) []byte {
	m := hmac.New(sha256.New, []byte(code))
	m.Write(text)
	return m.Sum(nil)
}

// verifyHello checks an answer to nonce. A home must also prove it knows the
// access code.
func verifyHello(role, host, nonce, code string, h hello) (ed25519.PublicKey, error) {
	key, ok := decodeKey(h.Key)
	if !ok || h.V != protoVersion {
		return nil, errRefused
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(h.Sig)
	if err != nil {
		return nil, errRefused
	}
	text := signedText(role, host, h.subject(role), nonce)
	if !ed25519.Verify(key, text, sig) {
		return nil, errRefused
	}
	if role == roleHome {
		if code == "" { // loadConfig refuses this; never fall open if it is wrong
			return nil, errRefused
		}
		mac, err := base64.StdEncoding.Strict().DecodeString(h.Code)
		if err != nil || !hmac.Equal(mac, accessMAC(code, text)) {
			return nil, errRefused
		}
	}
	return key, nil
}

// handshake runs the relay's side on a new connection.
func handshake(c *wsConn, role, host, code string) (ed25519.PublicKey, hello, error) {
	var h hello
	nonce := randomID()
	if err := c.writeJSON(challenge{V: protoVersion, Nonce: nonce}); err != nil {
		return nil, h, err
	}
	raw, err := c.readText(time.Now().Add(authTimeout))
	if err != nil {
		return nil, h, err
	}
	if json.Unmarshal(raw, &h) != nil {
		return nil, h, errRefused
	}
	key, err := verifyHello(role, host, nonce, code, h)
	return key, h, err
}
