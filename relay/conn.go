package main

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/time/rate"
)

// authTimeout is a var so that tests need not wait it out.
var authTimeout = 10 * time.Second

const (
	maxFrame     = 65536
	writeTimeout = 30 * time.Second
	pingEvery    = 25 * time.Second
	pongWait     = 60 * time.Second

	pingsPerSecond = 2 // a real client sends one every 20 s
	pingBurst      = 20
)

// wsConn is a WebSocket with a write lock, keepalive and a single close.
type wsConn struct {
	ws   *websocket.Conn
	wmu  sync.Mutex
	once sync.Once
	done chan struct{}
}

func newConn(ws *websocket.Conn) *wsConn {
	c := &wsConn{ws: ws, done: make(chan struct{})}
	ws.SetReadLimit(maxFrame)
	return c
}

// close never blocks: the hub calls it under its lock, and closing a TLS
// socket whose peer has stopped reading waits up to 5 s to send its goodbye.
func (c *wsConn) close() {
	c.once.Do(func() {
		close(c.done)
		go c.ws.Close()
	})
}

// keepalive starts pinging. Called once the handshake is over, so an
// unauthenticated socket has only authTimeout.
func (c *wsConn) keepalive() {
	c.ws.SetPongHandler(func(string) error {
		return c.ws.SetReadDeadline(time.Now().Add(pongWait))
	})
	// Pings cost an answer each and pass the byte limit by.
	pings := rate.NewLimiter(pingsPerSecond, pingBurst)
	pong := c.ws.PingHandler()
	c.ws.SetPingHandler(func(data string) error {
		if !pings.Allow() {
			return errRefused
		}
		return pong(data)
	})
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-c.done:
				return
			case <-t.C:
				if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
					c.close()
					return
				}
			}
		}
	}()
}

func (c *wsConn) write(kind int, b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.ws.WriteMessage(kind, b)
}

func (c *wsConn) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.write(websocket.TextMessage, b)
}

func (c *wsConn) read(want int, deadline time.Time) ([]byte, error) {
	c.ws.SetReadDeadline(deadline)
	kind, b, err := c.ws.ReadMessage()
	if err != nil {
		return nil, err
	}
	if kind != want {
		return nil, errRefused
	}
	return b, nil
}

func (c *wsConn) readText(deadline time.Time) ([]byte, error) {
	return c.read(websocket.TextMessage, deadline)
}
