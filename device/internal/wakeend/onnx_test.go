package wakeend

import (
	"bytes"
	"errors"
	"os"
	"testing"
)

// fixture.onnx is a tiny model ONNX Runtime loads, stamped by wakeend_ref.py
// with fixture.wakeend; the templates read back must be the file's.
func TestFromONNXReadsTheStampedTemplates(t *testing.T) {
	m, err := os.ReadFile("testdata/fixture.onnx")
	if err != nil {
		t.Fatal(err)
	}
	got, err := FromONNX(m)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Load("testdata/fixture.wakeend")
	if got.Len() != want.Len() {
		t.Fatalf("%d templates, want %d", got.Len(), want.Len())
	}
	for k := range want.t {
		if len(got.t[k]) != len(want.t[k]) || got.t[k][0] != want.t[k][0] {
			t.Fatalf("template %d differs", k)
		}
	}
}

func TestFromONNXWithoutTemplates(t *testing.T) {
	// ir_version 8, a 2-byte graph, a fixed64 and a fixed32: no metadata.
	plain := []byte{0x08, 0x08, 0x3a, 0x02, 0x00, 0x00, 0x41, 1, 2, 3, 4, 5, 6, 7, 8, 0x45, 1, 2, 3, 4}
	if _, err := FromONNX(plain); !errors.Is(err, ErrNone) {
		t.Fatalf("plain model: %v", err)
	}
	m, _ := os.ReadFile("testdata/fixture.onnx")
	if i := bytes.Index(m, []byte(MetadataKey)); i < 0 {
		t.Fatal("fixture not stamped")
	}
	if _, err := FromONNX(m[:len(m)-10]); err == nil {
		t.Fatal("truncated model accepted")
	}
	if _, err := FromONNX([]byte{0x0b}); err == nil { // wire type 3, a group
		t.Fatal("group accepted")
	}
}
