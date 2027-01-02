package discovery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHomeIsKeptAndWrittenOnlyWhenItChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "home.json")
	if LoadHome(p) != nil {
		t.Fatal("a home from no file")
	}
	for _, s := range []ServerInfo{
		{Host: "10.0.0.5", Port: 8767, TLSPort: 8770, Addr: "10.0.0.5:8767"},
		{Host: "2001:db8::5", Port: 8767, TLSPort: 8770, Addr: "[2001:db8::5]:8767"},
	} {
		if err := SaveHome(p, &s); err != nil {
			t.Fatal(err)
		}
		if got := LoadHome(p); got == nil || *got != s {
			t.Fatalf("got %v, want %v", got, s)
		}
		before, _ := os.Stat(p)
		if err := SaveHome(p, &s); err != nil {
			t.Fatal(err)
		}
		if after, _ := os.Stat(p); !os.SameFile(before, after) {
			t.Fatal("an unchanged address was written again")
		}
	}
}

func TestABadHomeFileIsNoHome(t *testing.T) {
	p := filepath.Join(t.TempDir(), "home.json")
	for _, b := range []string{"", "{", `{"host":"","port":1,"tls_port":1}`, `{"host":"a","port":0,"tls_port":1}`,
		`{"host":"a","port":1}`, `{"host":"a","port":1,"tls_port":65536}`} {
		os.WriteFile(p, []byte(b), 0o600)
		if got := LoadHome(p); got != nil {
			t.Fatalf("%q gave %v", b, got)
		}
	}
}
