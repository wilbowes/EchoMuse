package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/wilbowes/EchoMuse/internal/listen"
)

// probed connects a client to a controller that does or does not read (and so
// answer pings), ends a session unanswered, and reports when its read ended.
func probed(t *testing.T, answers bool, quiet time.Duration, wait time.Duration) (time.Duration, bool) {
	t.Helper()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		if answers {
			go func() {
				for {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
				}
			}()
		}
		<-stop
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &ControlClient{conn: conn}
	c.lastRx.Store(time.Now().Add(-quiet).UnixNano())
	conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(wsPongWait)) })
	ended := make(chan struct{})
	go func() { conn.ReadMessage(); close(ended) }()
	began := time.Now()
	c.SendListenEnd(1, string(listen.ReasonAckTimeout))
	select {
	case <-ended:
		return time.Since(began), true
	case <-time.After(wait):
		return 0, false
	}
}

func TestADeadLinkIsFoundByTheWakeItLost(t *testing.T) {
	t.Parallel()
	took, ended := probed(t, false, 4*time.Second, linkProbeWait+2*time.Second)
	if !ended || took < linkProbeWait-time.Second {
		t.Fatalf("ended=%v after %v", ended, took)
	}
}

func TestALinkThatAnswersIsKept(t *testing.T) {
	t.Parallel()
	if _, ended := probed(t, true, 4*time.Second, linkProbeWait+2*time.Second); ended {
		t.Fatal("dropped a live link")
	}
}

func TestALinkHeardFromSinceTheWakeIsNotQuestioned(t *testing.T) {
	t.Parallel()
	if _, ended := probed(t, false, time.Second, linkProbeWait+2*time.Second); ended {
		t.Fatal("dropped a link that had just spoken")
	}
}
