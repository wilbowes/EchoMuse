package main

import (
	"context"
	"crypto/ed25519"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/time/rate"
)

// openTimeout is a var so that tests need not wait it out.
var openTimeout = 10 * time.Second

const (
	maxHomes          = 16 // one owner: their controllers, not other people's
	maxHomesPerAddr   = 4
	maxEchoes         = 64
	maxStreamsPerEcho = 8          // three planes, and redials that overlap old ones
	bytesPerSecond    = 512 * 1024 // per home, both directions together
	burstBytes        = 2 * 1024 * 1024
	frameCost         = 256 // added to each frame's size, so empty ones are not free
)

type message struct {
	Type    string   `json:"type"`
	ID      string   `json:"id,omitempty"`
	Echo    string   `json:"echo,omitempty"`
	Echoes  []string `json:"echoes,omitempty"`
	Version string   `json:"version,omitempty"`
}

type home struct {
	id      string
	addr    string
	conn    *wsConn
	allowed map[string]bool
	streams map[*stream]struct{}
	limit   *rate.Limiter
}

// stream is one Echo connection: waiting for its home until far is set.
type stream struct {
	home    *home
	echo    string
	near    *wsConn      // the Echo's
	far     chan *wsConn // the home's, buffered; sent once, by claim
	stop    context.CancelFunc
	ctx     context.Context
	dialled bool // its one free dial is spent (hub.expected)
}

func (s *stream) close() {
	s.stop()
	s.near.close()
}

type hub struct {
	mu      sync.Mutex
	homes   map[string]*home
	perAddr map[string]int
	pending map[string]*stream
}

func newHub() *hub {
	return &hub{homes: map[string]*home{}, perAddr: map[string]int{}, pending: map[string]*stream{}}
}

// join registers a home, replacing its earlier connection: only the holder of
// the key gets here. The new one starts with an empty allow list.
func (h *hub) join(key ed25519.PublicKey, addr string, c *wsConn) *home {
	id := homeID(key)
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.homes[id]; old != nil {
		h.dropLocked(old)
	}
	if len(h.homes) >= maxHomes || h.perAddr[addr] >= maxHomesPerAddr {
		return nil
	}
	hm := &home{
		id: id, addr: addr, conn: c,
		allowed: map[string]bool{}, streams: map[*stream]struct{}{},
		limit: rate.NewLimiter(bytesPerSecond, burstBytes),
	}
	h.homes[id] = hm
	h.perAddr[addr]++
	return hm
}

// leave forgets a home and closes its streams (rule 7).
func (h *hub) leave(hm *home) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropLocked(hm)
}

func (h *hub) dropLocked(hm *home) {
	hm.conn.close()
	for s := range hm.streams {
		s.close()
	}
	if h.homes[hm.id] != hm {
		return // already dropped
	}
	delete(h.homes, hm.id)
	if h.perAddr[hm.addr]--; h.perAddr[hm.addr] <= 0 {
		delete(h.perAddr, hm.addr)
	}
}

// allow replaces the list and closes the streams of anyone now off it (rule 6).
func (h *hub) allow(hm *home, echoes []string) bool {
	if len(echoes) > maxEchoes {
		return false
	}
	next := make(map[string]bool, len(echoes))
	for _, e := range echoes {
		if _, ok := decodeKey(e); !ok {
			return false
		}
		next[e] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	hm.allowed = next
	for s := range hm.streams {
		if !next[s.echo] {
			s.close()
		}
	}
	return true
}

// open admits an Echo's connection and returns the id its home must claim.
func (h *hub) open(homeID, echo string, c *wsConn) (*stream, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hm := h.homes[homeID]
	if hm == nil || !hm.allowed[echo] {
		return nil, ""
	}
	n := 0
	for s := range hm.streams {
		if s.echo == echo {
			n++
		}
	}
	if n >= maxStreamsPerEcho {
		return nil, ""
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &stream{home: hm, echo: echo, near: c, far: make(chan *wsConn, 1), ctx: ctx, stop: stop}
	id := randomID()
	hm.streams[s] = struct{}{}
	h.pending[id] = s
	return s, id
}

// claim gives the home's connection to the stream it was opened for. The id
// is spent by this, and only the home it was sent to can spend it.
func (h *hub) claim(id string, key ed25519.PublicKey, c *wsConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.pending[id]
	if s == nil || s.home.id != homeID(key) || s.ctx.Err() != nil {
		return false
	}
	delete(h.pending, id)
	s.far <- c
	return true
}

// expected spends the free dial of a stream still waiting for its home. Only
// that home was told the id, so this gives a stranger nothing.
func (h *hub) expected(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.pending[id]
	if s == nil || s.dialled {
		return false
	}
	s.dialled = true
	return true
}

func (h *hub) finish(s *stream, id string) {
	h.mu.Lock()
	delete(h.pending, id)
	delete(s.home.streams, s)
	h.mu.Unlock()
	s.close()
	// claim sends under the lock and only while the id is pending, so nothing
	// can arrive after this.
	select {
	case c := <-s.far:
		c.close()
	default:
	}
}

// run waits for the home, then copies until either end goes.
func (h *hub) run(s *stream, id string) {
	defer h.finish(s, id)
	if s.home.conn.writeJSON(message{Type: "open", ID: id, Echo: s.echo}) != nil {
		return
	}
	t := time.NewTimer(openTimeout)
	defer t.Stop()
	var far *wsConn
	select {
	case far = <-s.far:
	case <-t.C:
		return
	case <-s.ctx.Done():
		return
	}
	defer far.close()
	ready := message{Type: "ready"}
	if far.writeJSON(ready) != nil || s.near.writeJSON(ready) != nil {
		return
	}
	far.keepalive()
	s.near.keepalive()
	go func() {
		defer s.stop()
		pump(s.ctx, s.near, far, s.home.limit)
	}()
	go func() {
		defer s.stop()
		pump(s.ctx, far, s.near, s.home.limit)
	}()
	<-s.ctx.Done()
}

// pump copies one direction a frame at a time, so a slow receiver slows the
// sender and nothing queues here.
func pump(ctx context.Context, from, to *wsConn, limit *rate.Limiter) {
	for {
		b, err := from.read(websocket.BinaryMessage, time.Now().Add(pongWait))
		if err != nil || limit.WaitN(ctx, len(b)+frameCost) != nil || to.write(websocket.BinaryMessage, b) != nil {
			return
		}
	}
}

func (h *hub) counts() (homes, streams int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, hm := range h.homes {
		streams += len(hm.streams)
	}
	return len(h.homes), streams
}
