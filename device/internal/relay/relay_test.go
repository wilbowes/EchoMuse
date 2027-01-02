package relay

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var good = Config{Host: "relay.example.com", Home: strings.Repeat("ab", 32)}

func TestConfigRefusesWhatItShould(t *testing.T) {
	if err := good.valid(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Config{
		{}, {"", good.Home}, {"192.0.2.1", good.Home}, {"localhost", good.Home},
		{"Relay.example.com", good.Home}, {"a.b/c", good.Home}, {"u@a.b", good.Home},
		{"a.b:443", good.Home}, {"a.b\n", good.Home}, {good.Host, "ab"},
		{good.Host, strings.Repeat("AB", 32)}, {good.Host, strings.Repeat("zz", 32)},
	} {
		if c.valid() == nil {
			t.Errorf("accepted %q", c)
		}
	}
}

func TestSaveLoadRemove(t *testing.T) {
	p := filepath.Join(t.TempDir(), "relay.json")
	if c, err := Load(p); c != nil || err != nil {
		t.Fatal("absent file is not simply off")
	}
	if err := Save(p, &good); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(p)
	time.Sleep(10 * time.Millisecond)
	if err := Save(p, &good); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("rewrote an unchanged file")
	}
	if c, err := Load(p); err != nil || *c != good {
		t.Fatal(c, err)
	}
	for range 2 { // the second finds nothing to remove
		if err := Save(p, nil); err != nil {
			t.Fatal("remove failed", err)
		}
	}
	if c, _ := Load(p); c != nil {
		t.Fatal("still there")
	}
	if Save(p, &Config{Host: "x"}) == nil {
		t.Fatal("saved a bad config")
	}
}

func TestKeyIsPrivateKeptAndHealed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "relay.key")
	a, err := PublicKey(p)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	if b, _ := PublicKey(p); b != a {
		t.Fatal("key changed")
	}
	os.WriteFile(p, []byte("junk"), 0o600)
	if b, err := PublicKey(p); err != nil || b == a {
		t.Fatal("damaged key not replaced")
	}
}

type ca struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newCA(t *testing.T) ca {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ca"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<33, 0), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return ca{c, key}
}

func (c ca) leaf(t *testing.T, name string, from, to time.Time) tls.ConnectionState {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{name}, NotBefore: from, NotAfter: to}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, key.Public(), c.key)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := x509.ParseCertificate(der)
	return tls.ConnectionState{PeerCertificates: []*x509.Certificate{l}}
}

func TestOuterCertificate(t *testing.T) {
	mine, other := newCA(t), newCA(t)
	roots := x509.NewCertPool()
	roots.AddCert(mine.cert)
	built := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	check := outerTLS(good.Host, roots, func() time.Time { return built }).VerifyConnection
	day := 24 * time.Hour
	for name, c := range map[string]struct {
		cs tls.ConnectionState
		ok bool
	}{
		"current":               {mine.leaf(t, good.Host, built.Add(-day), built.Add(day)), true},
		"issued after our date": {mine.leaf(t, good.Host, built.Add(200*day), built.Add(290*day)), true},
		"expired":               {mine.leaf(t, good.Host, built.Add(-9*day), built.Add(-day)), false},
		"another name":          {mine.leaf(t, "evil.example.com", built.Add(-day), built.Add(day)), false},
		"another CA":            {other.leaf(t, good.Host, built.Add(-day), built.Add(day)), false},
		"none":                  {tls.ConnectionState{}, false},
	} {
		if err := check(c.cs); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Go's client reads response headers without limit: a hostile relay took a
// process to 923 MB in the time a dial is allowed.
func TestEndlessHeadersAreCutOff(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sent := make(chan int, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.WriteString(c, "HTTP/1.1 101 x\r\n")
		line := bytes.Repeat([]byte("a:b\r\n"), 1000)
		n := 0
		for n < 64<<20 {
			c.SetWriteDeadline(time.Now().Add(2 * time.Second))
			m, err := c.Write(line)
			n += m
			if err != nil {
				break
			}
		}
		sent <- n
	}()
	key := filepath.Join(t.TempDir(), "relay.key")
	if _, err := PublicKey(key); err != nil {
		t.Fatal(err)
	}
	d := Dialer{Config: good, KeyPath: key, Now: time.Now, TestURL: "ws://" + ln.Addr().String()}
	if _, err := d.Dial(context.Background()); err == nil || !strings.Contains(err.Error(), "too much") {
		t.Fatal(err)
	}
	if n := <-sent; n >= 64<<20 {
		t.Fatalf("took %d bytes of headers", n)
	}
}
