package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The link from before a WiFi change is no proof of the new network, however
// alive it looks, and it goes so that a new one is made.
func TestALinkFromBeforeAWifiChangeDoesNotCount(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := up.Upgrade(w, r, nil); err == nil {
			_, _, _ = c.ReadMessage()
			c.Close()
		}
	}))
	defer srv.Close()
	dial := func() *websocket.Conn {
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	before := dial()
	c := &ControlClient{conn: before}
	reached := c.NewLink()
	for i := 0; i < 3; i++ {
		if reached() {
			t.Fatal("the old link counted")
		}
	}
	before.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := before.ReadMessage(); err == nil || strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the old link was left up: %v", err)
	}
	c.conn = nil
	if reached() {
		t.Fatal("no link counted")
	}
	c.conn = dial()
	defer c.conn.Close()
	if !reached() {
		t.Fatal("the new link did not count")
	}
	// Nothing up when the change began, as on an Echo already offline.
	c2 := &ControlClient{}
	reached = c2.NewLink()
	reached()
	c2.conn = c.conn
	if !reached() {
		t.Fatal("a first link did not count")
	}
}
