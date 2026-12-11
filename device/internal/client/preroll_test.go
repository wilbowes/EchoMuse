package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wilbowes/EchoMuse/internal/listen"
	"github.com/wilbowes/EchoMuse/internal/wakeend"
)

func TestOpenListenPrerollUsesCapturedCrossing(t *testing.T) {
	for _, negotiated := range []bool{false, true} {
		for _, requested := range []int32{0, 1500} {
			d := &DataClient{listenGate: listen.New(0, 0, 0)}
			d.listenState.Store(ListenLocal)
			d.wakeAudio.Store(negotiated)
			d.prerollMs.Store(requested)
			now := time.Now()
			for i := 0; i < 37; i++ {
				b := make([]byte, listen.FrameBytes)
				for j := range b {
					b[j] = byte(i + 1)
				}
				d.listenGate.Push(b, now.Add(time.Duration(i-36)*80*time.Millisecond))
			}
			// Both ordinary and barge wakes use the captured crossing. A
			// two-frame barge is dated from its first frame, not detection.
			cross := now.Add(-640 * time.Millisecond)
			wantPreroll := negotiated && requested > 0
			if wantPreroll {
				ts, err := wakeend.Load("../wakeend/testdata/fixture.wakeend")
				if err != nil {
					t.Fatal(err)
				}
				f, err := wakeend.NewFinder(ts)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				d.wakeEnd.Store(f) // pre-roll must override even an installed finder
			}
			id, ok, leadMs, preroll := d.OpenListen(cross)
			wantLead, wantFirst := 260, byte(26)
			if wantPreroll {
				wantLead, wantFirst = 1520, 11
			}
			if !ok || id == 0 || leadMs != wantLead || preroll != wantPreroll {
				t.Fatalf("negotiated=%v requested=%d: open=%d/%v lead=%d preroll=%v", negotiated, requested, id, ok, leadMs, preroll)
			}
			out, _, _ := d.listenGate.Push(make([]byte, listen.FrameBytes), now)
			// Legacy mode silences the start of its first frame.
			if out[0][listen.FrameBytes-1] != wantFirst {
				t.Fatalf("first frame tag=%d, want %d", out[0][listen.FrameBytes-1], wantFirst)
			}
			if wantPreroll && out[0][0] != wantFirst {
				t.Fatal("pre-roll was padded")
			}
		}
	}
}

func TestOwwWakeSessionLeadJSON(t *testing.T) {
	messages := make(chan map[string]interface{}, 3)
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for i := 0; i < 3; i++ {
			var msg map[string]interface{}
			if err := conn.ReadJSON(&msg); err != nil {
				return
			}
			messages <- msg
		}
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := &ControlClient{conn: conn}
	for _, tc := range []struct {
		session uint32
		lead    int
		preroll bool
	}{
		{0, 1520, true}, {1, 1520, true}, {2, 260, false},
	} {
		c.SendOwwWake(.8, .5, time.Now(), tc.session, .01, true, nil, tc.lead, tc.preroll)
		select {
		case msg := <-messages:
			lead, hasLead := msg["leadMs"]
			preroll, hasPreroll := msg["preroll"]
			if hasLead != (tc.session != 0) || hasPreroll != (tc.session != 0) {
				t.Fatalf("session %d: %v", tc.session, msg)
			}
			if tc.session != 0 && (lead != float64(tc.lead) || preroll != tc.preroll) {
				t.Fatalf("wrong lead metadata: %v", msg)
			}
		case <-time.After(time.Second):
			t.Fatal("wake JSON not received")
		}
	}
}

func TestPrerollStillRequiresWake(t *testing.T) {
	d := &DataClient{listenGate: listen.New(0, 0, 0)}
	d.prerollMs.Store(1500)
	d.wakeAudio.Store(true)
	d.listenState.Store(ListenLocal)
	var s sent
	pushFrames(d, &s, ListenLocal, time.Now(), 50)
	if s.plain != 0 || s.session != 0 {
		t.Fatal("pre-roll sent audio without a wake")
	}
	for _, state := range []string{ListenDegraded, ListenStream} {
		d.listenState.Store(state)
		if _, ok, _, _ := d.OpenListen(time.Now()); ok {
			t.Fatalf("pre-roll opened in %s", state)
		}
	}
}
