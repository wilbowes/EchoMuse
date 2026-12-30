package board

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
)

// docs/boards.md's table is where people look a board up, and hardware.go is
// what runs: one that disagrees with the other sends somebody to measure again.
func TestTheBoardFactsMatchTheCode(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/boards.md")
	if err != nil {
		t.Fatal(err)
	}
	_, facts, ok := strings.Cut(string(raw), "\n## Board facts\n")
	if !ok {
		t.Fatal("no Board facts section")
	}
	facts, _, _ = strings.Cut(facts, "\n## ")
	table := map[string][]string{}
	for _, line := range strings.Split(facts, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		table[cells[0]] = cells[1:]
	}
	for col, b := range []*Board{Biscuit, Radar, Donut} {
		hw := b.Hardware
		mics := append([]Mic(nil), hw.Mics.Perimeter...)
		sort.Slice(mics, func(i, j int) bool { return mics[i].Ch < mics[j].Ch })
		var edge []string
		for _, m := range mics {
			edge = append(edge, fmt.Sprintf("ch%d %v°", m.Ch, m.Angle))
		}
		centre := "none"
		if hw.Mics.Centre >= 0 {
			centre = fmt.Sprintf("ch%d", hw.Mics.Centre)
		}
		// The LEDs 15 degrees either side of the button at 90.
		first := (int(75-hw.RingLED0+360) / 30) % 12
		for row, want := range map[string]string{
			"LED 0":                         fmt.Sprintf("%v°", hw.RingLED0),
			"LEDs beside the action button": fmt.Sprintf("%d and %d", first, first+1),
			"Edge microphones":              strings.Join(edge, ", "),
			"Centre microphone":             centre,
			"Centre to edge microphones":    fmt.Sprintf("%v mm", hw.Mics.RadiusMm),
			"Microphone stream":             "`" + hw.Capture.Name + "`",
			"Playback stream":               "`" + hw.Playback.Name + "`",
			"Bass guard":                    fmt.Sprintf("%v Hz", hw.Speaker.BassGuard.CrossoverHz),
		} {
			if col >= len(table[row]) {
				t.Errorf("%s: no %q in the table", b.ID, row)
			} else if got := table[row][col]; got != want {
				t.Errorf("%s, %s: the table says %q, the code %q", b.ID, row, got, want)
			}
		}
	}
}
