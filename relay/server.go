package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/time/rate"
)

const (
	maxUnauthenticated = 1024
	maxUnauthPerAddr   = 32
	addrPerSecond      = 2
	addrBurst          = 60 // a home with ten Echoes reconnecting opens thirty
	maxAddrs           = 20000
)

type server struct {
	host       string // the name clients dial; part of every signature
	code       string // access code
	addrHeader string // header a trusted proxy puts the client address in
	hub        *hub
	addrs      *addrLimiter
	unauth     chan struct{}
	up         websocket.Upgrader
}

func newServer(cfg config) *server {
	return &server{
		host: cfg.host, code: cfg.code, addrHeader: cfg.addrHeader,
		hub: newHub(), addrs: newAddrLimiter(),
		unauth: make(chan struct{}, maxUnauthenticated),
		up: websocket.Upgrader{
			HandshakeTimeout: authTimeout,
			ReadBufferSize:   4096, WriteBufferSize: 4096,
			// No browser is a client of this.
			CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" },
			Error: func(w http.ResponseWriter, _ *http.Request, _ int, _ error) {
				http.Error(w, "", http.StatusNotFound)
			},
		},
	}
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /v1/home", s.plane(roleHome, s.serveHome))
	mux.HandleFunc("GET /v1/accept", s.plane(roleAccept, s.serveAccept))
	mux.HandleFunc("GET /v1/echo", s.plane(roleEcho, s.serveEcho))
	return mux
}

// plane does everything before authentication, inside fixed bounds (rule 10).
func (s *server) plane(role string, next func(*wsConn, []byte, hello, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		addr := s.clientAddr(r)
		if !s.addrs.allow(addr, time.Now()) {
			http.Error(w, "", http.StatusTooManyRequests)
			return
		}
		select {
		case s.unauth <- struct{}{}:
		default:
			http.Error(w, "", http.StatusServiceUnavailable)
			return
		}
		if !s.addrs.enter(addr) {
			<-s.unauth
			http.Error(w, "", http.StatusTooManyRequests)
			return
		}
		var once sync.Once
		release := func() { once.Do(func() { s.addrs.exit(addr); <-s.unauth }) }
		defer release()

		ws, err := s.up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		c := newConn(ws)
		key, h, err := handshake(c, role, s.host, s.code)
		if err != nil {
			c.close()
			return
		}
		release()
		next(c, key, h, addr)
	}
}

func (s *server) serveHome(c *wsConn, key []byte, _ hello, addr string) {
	defer c.close()
	hm := s.hub.join(key, addr, c)
	if hm == nil {
		return
	}
	defer s.hub.leave(hm)
	if c.writeJSON(message{Type: "ready", Version: version}) != nil {
		return
	}
	c.keepalive()
	for {
		raw, err := c.readText(time.Now().Add(pongWait))
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(raw, &m) != nil {
			return
		}
		// An unknown type is ignored, so a newer controller can add one.
		if m.Type == "allow" && !s.hub.allow(hm, m.Echoes) {
			return
		}
	}
}

func (s *server) serveAccept(c *wsConn, key []byte, h hello, _ string) {
	if !s.hub.claim(h.ID, key, c) {
		c.close()
	}
}

func (s *server) serveEcho(c *wsConn, _ []byte, h hello, _ string) {
	st, id := s.hub.open(h.Home, h.Key, c)
	if st == nil {
		c.close()
		return
	}
	s.hub.run(st, id)
}

// clientAddr is what limits are counted against: an IPv4 address or an IPv6
// /64. The proxy header is read only when configured, since anybody can send it.
func (s *server) clientAddr(r *http.Request) string {
	raw := ""
	if s.addrHeader != "" {
		raw = r.Header.Get(s.addrHeader)
	} else if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		raw = host
	}
	a, err := netip.ParseAddr(raw)
	if err != nil {
		return "unknown"
	}
	a = a.Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

type addrEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

// addrLimiter bounds new connections per address, in bounded memory.
type addrLimiter struct {
	mu       sync.Mutex
	m        map[string]*addrEntry
	open     map[string]int // sockets not yet authenticated
	overflow *rate.Limiter  // shared by new addresses while the map is full
	swept    time.Time
}

func newAddrLimiter() *addrLimiter {
	return &addrLimiter{m: map[string]*addrEntry{}, open: map[string]int{}, overflow: rate.NewLimiter(50, 100)}
}

// enter counts a socket that has yet to authenticate against its address, so
// a few addresses cannot hold every place. The map is bounded by
// maxUnauthenticated.
func (l *addrLimiter) enter(addr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[addr] >= maxUnauthPerAddr {
		return false
	}
	l.open[addr]++
	return true
}

func (l *addrLimiter) exit(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[addr]--; l.open[addr] <= 0 {
		delete(l.open, addr)
	}
}

func (l *addrLimiter) allow(addr string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[addr]
	if e == nil {
		// After this long a bucket is full again, so forgetting it gives
		// nothing away. Swept at most once a second: it walks the map.
		if len(l.m) >= maxAddrs && now.Sub(l.swept) >= time.Second {
			l.swept = now
			for k, v := range l.m {
				if now.Sub(v.seen) > (addrBurst/addrPerSecond)*time.Second {
					delete(l.m, k)
				}
			}
		}
		if len(l.m) >= maxAddrs {
			return l.overflow.AllowN(now, 1)
		}
		e = &addrEntry{lim: rate.NewLimiter(addrPerSecond, addrBurst)}
		l.m[addr] = e
	}
	e.seen = now
	return e.lim.AllowN(now, 1)
}
