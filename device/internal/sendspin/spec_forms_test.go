package sendspin

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sort"
	"testing"
)

// What the device sends is the spec's form only (Sendspin/spec daf681a):
// MA 2.10.7+ (aiosendspin 10.x on) reads these, and aiosendspin #393 drops
// the 9.1.1 forms we used to send beside them (Wil, 2026-12-13).

func keys(m map[string]any) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func newTestClient(t *testing.T) *Client {
	t.Helper()
	c, err := New(Config{Name: "Spec Echo", StorePath: filepath.Join(t.TempDir(), "s.json")})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// messaging.md client/hello; pairing.md pair-method descriptor;
// roles/player/v1.md player@v1 support object.
func TestHelloIsTheSpecShape(t *testing.T) {
	h := asMap(t, newTestClient(t).hello())

	for _, k := range []string{"name", "supported_roles", "supported_pair_methods", "unpaired_access"} {
		if _, ok := h[k]; !ok {
			t.Errorf("client/hello lacks required %q", k)
		}
	}
	pm, ok := h["supported_pair_methods"].(map[string]any)
	if !ok {
		t.Fatalf("supported_pair_methods is %T, the spec has an object keyed by method", h["supported_pair_methods"])
	}
	// Every client offers at least the pairing PSK method, as an object.
	if d, ok := pm["pairing_psk"].(map[string]any); !ok {
		t.Errorf("pairing_psk descriptor is %T, want an object", pm["pairing_psk"])
	} else if _, has := d["locations"]; has {
		t.Error("locations sent: the token is shown by the controller, not printed")
	}
	if len(pm) != 1 {
		t.Errorf("pair methods %v, the device offers pairing_psk alone", keys(pm))
	}
	if ua, ok := h["unpaired_access"].(map[string]any); !ok || keys(ua)[0] != "enabled" || len(ua) != 1 {
		t.Errorf("unpaired_access %v, want {enabled}", h["unpaired_access"])
	}

	ps, ok := h["player@v1_support"].(map[string]any)
	if !ok {
		t.Fatal("player@v1 listed without player@v1_support")
	}
	// supported_commands moved to client/state; the support object has two keys.
	if got := keys(ps); !slices.Equal(got, []string{"buffer_capacity", "supported_formats"}) {
		t.Errorf("player@v1_support keys %v", got)
	}
	if f, _ := ps["supported_formats"].([]any); len(f) == 0 {
		t.Error("supported_formats must be non-empty")
	}
}

// roles/player/v1.md client/state player object.
func TestStateIsTheSpecShape(t *testing.T) {
	st := asMap(t, clientState{Available: true, Player: &playerState{
		Volume: 30, OutputDelayMs: 120, SupportedCommands: playerCommands(catLongTerm, true),
	}})
	p := st["player"].(map[string]any)
	want := []string{"min_buffer_ms", "muted", "output_delay_ms", "required_lead_time_ms", "supported_commands", "volume"}
	if got := keys(p); !slices.Equal(got, want) {
		t.Errorf("player state keys %v, want %v (no static_delay_ms)", got, want)
	}
	if p["output_delay_ms"] != float64(120) {
		t.Errorf("output_delay_ms %v", p["output_delay_ms"])
	}
}

// roles/player/v1.md Supported commands and Output delay: the list is a
// subset of the four; volume/mute are reported AND settable, so listed; a
// device holding a pairing record never lists set_output_delay on an
// unpaired (pairing or Sentinel PSK) session.
func TestPlayerCommandsPerSession(t *testing.T) {
	spec := []string{"volume", "mute", "set_output_delay", "set_multichannel_group"}
	for _, tc := range []struct {
		cat       pskCategory
		hasRecord bool
		delay     bool
	}{
		{catLongTerm, true, true},
		{catPairing, true, false},
		{catSentinel, true, false},
		{catPairing, false, true},
		{catSentinel, false, true},
	} {
		got := playerCommands(tc.cat, tc.hasRecord)
		for _, c := range got {
			if !slices.Contains(spec, c) {
				t.Errorf("cat %d: %q is not a player@v1 command", tc.cat, c)
			}
		}
		if !slices.Contains(got, "volume") || !slices.Contains(got, "mute") {
			t.Errorf("cat %d record %v: %v lacks volume/mute", tc.cat, tc.hasRecord, got)
		}
		if slices.Contains(got, "set_output_delay") != tc.delay {
			t.Errorf("cat %d record %v: %v, set_output_delay want %v", tc.cat, tc.hasRecord, got, tc.delay)
		}
	}
}

// "commands absent from the client's current supported_commands are ignored
// by the client"; 9.1.1's set_static_delay is not a command any more.
func TestUnlistedCommandIsIgnored(t *testing.T) {
	c := newTestClient(t)
	if err := c.store.addRecord("LEHWEv5UfM4TPp8J6WFH4rsfqhK5AYfuKcRGQDGNjwg", make([]byte, 32), func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	ms := func(v int) *int { return &v }

	s := &session{c: c, psk: resolvedPSK{cat: catSentinel}}
	s.onCommand(playerCommand{Command: "set_output_delay", OutputDelayMs: ms(300)})
	if d := c.store.settings().StaticDelayMs; d != 0 {
		t.Errorf("unpaired session with a record moved the delay to %d", d)
	}
	s.psk.cat = catLongTerm
	s.onCommand(playerCommand{Command: "set_static_delay", OutputDelayMs: ms(250)})
	if d := c.store.settings().StaticDelayMs; d != 0 {
		t.Errorf("set_static_delay applied: %d", d)
	}
	s.onCommand(playerCommand{Command: "set_output_delay", OutputDelayMs: ms(6000)})
	if d := c.store.settings().StaticDelayMs; d != 5000 {
		t.Errorf("set_output_delay 6000 on a paired session: %d, want clamped to 5000", d)
	}
}

// pairing.md Pairing PSK flow: pair-init then pair-finalize, the index being
// the pairing activations since the last handshake.
func TestPSKFlowSendsPairInitFirst(t *testing.T) {
	psk := make([]byte, 32)
	flow := pskFlow(2, psk)
	if len(flow) != 2 || flow[0].typ != "client/pair-init" || flow[1].typ != "client/pair-finalize" {
		t.Fatalf("flow %+v", flow)
	}
	if got := asMap(t, flow[0].payload); len(got) != 1 || got["pairing_index"] != float64(2) {
		t.Errorf("pair-init %v, want {pairing_index: 2} and no commit_B", got)
	}
	fin := asMap(t, flow[1].payload)
	if s, _ := fin["long_term_psk"].(string); len(s) != idLen {
		t.Errorf("long_term_psk %q, want %d base64url chars", s, idLen)
	}
}
