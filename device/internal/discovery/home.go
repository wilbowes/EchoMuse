package discovery

import (
	"encoding/json"
	"net"
	"os"
	"strconv"

	"github.com/wilbowes/EchoMuse/internal/atomicfile"
)

// HomePath keeps the address of the controller last registered with over TLS.
const HomePath = "/data/local/etc/echomuse/home.json"

// LoadHome reads the saved controller. Nil when there is none or the file is
// bad: it is a shortcut, and mDNS still finds the controller without it.
func LoadHome(path string) *ServerInfo {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var e staticEndpoint
	if json.Unmarshal(raw, &e) != nil || e.Host == "" ||
		e.Port < 1 || e.Port > 65535 || e.TLSPort < 1 || e.TLSPort > 65535 {
		return nil
	}
	return &ServerInfo{Host: e.Host, Port: e.Port, TLSPort: e.TLSPort,
		Addr: net.JoinHostPort(e.Host, strconv.Itoa(e.Port))}
}

// SaveHome stores the controller. An unchanged one is not written again, since
// this is called on every connection.
func SaveHome(path string, s *ServerInfo) error {
	if old := LoadHome(path); old != nil && old.Host == s.Host && old.Port == s.Port && old.TLSPort == s.TLSPort {
		return nil
	}
	b, err := json.Marshal(staticEndpoint{Host: s.Host, Port: s.Port, TLSPort: s.TLSPort})
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, 0o600)
}
