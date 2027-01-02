// Command relay joins an Echo away from home to its own controller.
// docs/relay-security.md is the threat model and the protocol.
package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const minCode = 24

// version is raised with every change to this directory that an owner should
// deploy. The controller carries the one it expects (em_relay.RELAY_VERSION;
// controller/tests/test_relay_routes.py holds them equal) and says when an
// owner's relay is behind. Nothing asks us or anyone else.
const version = "1.1.0"

type config struct {
	listen, host, code, addrHeader string
	cert, key                      string
}

// loadConfig refuses anything half configured (rule 12).
func loadConfig(env func(string) string) (config, error) {
	c := config{
		listen:     ":" + env("PORT"),
		host:       strings.ToLower(strings.TrimSuffix(env("RELAY_HOST"), ".")),
		code:       env("RELAY_ACCESS_CODE"),
		addrHeader: env("RELAY_ADDR_HEADER"),
		cert:       env("RELAY_TLS_CERT"),
		key:        env("RELAY_TLS_KEY"),
	}
	if c.listen == ":" {
		c.listen = ":8443"
	}
	if c.host == "" || strings.ContainsAny(c.host, "/: \t\r\n") {
		return c, errors.New("RELAY_HOST must be this relay's public host name, with no scheme or port")
	}
	if len(c.code) < minCode {
		return c, errors.New("RELAY_ACCESS_CODE must be set, to at least 24 characters; generate it, do not choose it")
	}
	if (c.cert == "") != (c.key == "") {
		return c, errors.New("RELAY_TLS_CERT and RELAY_TLS_KEY go together")
	}
	if c.cert == "" && env("RELAY_BEHIND_TLS_PROXY") != "1" {
		return c, errors.New("set RELAY_TLS_CERT and RELAY_TLS_KEY, or RELAY_BEHIND_TLS_PROXY=1 where a proxy ends TLS")
	}
	// Behind a proxy every client has the proxy's address, so one stranger
	// would use up the owner's allowance.
	if c.cert == "" && c.addrHeader == "" {
		return c, errors.New("set RELAY_ADDR_HEADER to the header your proxy puts the client's address in; it must overwrite what the client sent")
	}
	return c, nil
}

func main() {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	s := newServer(cfg)
	srv := httpServer(s.handler())
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		for range time.Tick(10 * time.Minute) {
			homes, streams := s.hub.counts()
			log.Printf("homes=%d streams=%d", homes, streams)
		}
	}()
	log.Printf("relay listening on %s", cfg.listen)
	if cfg.cert != "" {
		log.Fatal(srv.ServeTLS(ln, cfg.cert, cfg.key))
	}
	log.Fatal(srv.Serve(ln))
}

func httpServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler: h,
		// Bodies too: one announced and never sent held its socket for good,
		// outside every limit. An upgraded connection sets its own deadlines.
		ReadTimeout:    authTimeout,
		IdleTimeout:    30 * time.Second,
		MaxHeaderBytes: 8192,
		// net/http logs client addresses in its errors (rule 11).
		ErrorLog: log.New(discard{}, "", 0),
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
