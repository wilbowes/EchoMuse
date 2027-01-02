package wifi

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Hearing the supplicant say a passphrase is wrong, rather than waiting out
// associateTimeout to conclude it.
//
// wpa_supplicant sends an event for every failed join to whoever has ATTACHed
// to its control socket (hostap 2.10, wpas_auth_failed):
//
//	<3>CTRL-EVENT-SSID-TEMP-DISABLED id=0 ssid="x" auth_failures=2 duration=20 reason=WRONG_KEY
//
// It is a shortcut and nothing more: a supplicant that says nothing, or not
// this, leaves the timeout to decide as before.
const (
	refusedEvent = "CTRL-EVENT-SSID-TEMP-DISABLED "
	// refusals is how many in a row are believed. Not the first: a handshake
	// lost on a poor link is reported as a wrong key too, and the right
	// passphrase can fail once just after a wrong one (15LE, 2026-12-26).
	// The supplicant waits 20 s after the second, so a third try would not
	// have fitted in associateTimeout anyway.
	refusals = 2
	// ctrlCheck is how often a silent supplicant is asked whether it is still
	// the one we attached to.
	ctrlCheck = 2 * time.Second
)

// parseRefused reads one event: how many times the passphrase has been
// refused, or 0 when the event says something else.
func parseRefused(msg string) int {
	_, rest, ok := strings.Cut(msg, refusedEvent)
	if !ok {
		return 0
	}
	// The fields after the SSID, which is quoted and may hold anything: from
	// the LAST quote on.
	rest = rest[strings.LastIndexByte(rest, '"')+1:]
	n, wrong := 0, false
	for _, f := range strings.Fields(rest) {
		if v, ok := strings.CutPrefix(f, "auth_failures="); ok {
			n, _ = strconv.Atoi(v)
		}
		wrong = wrong || f == "reason=WRONG_KEY"
	}
	if !wrong {
		return 0
	}
	return n
}

// refusalCount follows one supplicant. Its own count has to be seen going up
// from one: the supplicant being replaced may still be refusing the old
// passphrase of the very same network, which is how a changed router password
// looks, and its count is wherever it had got to.
type refusalCount struct{ last int }

func (c *refusalCount) add(n int) (refused bool) {
	switch {
	case n == 1:
		c.last = 1
	case n > 0 && c.last > 0 && n == c.last+1:
		c.last = n
	}
	return c.last >= refusals
}

// watchRefused closes the returned channel once the passphrase is refused.
func watchRefused(ctx context.Context) <-chan struct{} {
	refused := make(chan struct{})
	go func() {
		for ctx.Err() == nil {
			if listenRefused(ctx, filepath.Join(sockDir(), iface)) {
				close(refused)
				return
			}
			select { // no socket yet, or that supplicant has gone
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
		}
	}()
	return refused
}

// listenRefused attaches to one supplicant and follows it until it refuses
// (true), goes away or ctx ends.
func listenRefused(ctx context.Context, server string) bool {
	local := filepath.Join(filepath.Dir(server), fmt.Sprintf("echomuse_%d", os.Getpid()))
	_ = os.Remove(local)
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"}, &net.UnixAddr{Name: server, Net: "unixgram"})
	if err != nil {
		return false
	}
	defer os.Remove(local)
	defer c.Close()
	// Amazon's supplicant is not root and has to be able to answer.
	_ = os.Chmod(local, 0o666)
	if _, err := c.Write([]byte("ATTACH")); err != nil {
		return false
	}
	defer func() { _, _ = c.Write([]byte("DETACH")) }()
	var count refusalCount
	buf := make([]byte, 4096)
	for ctx.Err() == nil {
		_ = c.SetReadDeadline(time.Now().Add(ctrlCheck))
		n, err := c.Read(buf)
		if err != nil {
			if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
				return false
			}
			// Fails at once when the socket at the other end is gone.
			if _, err := c.Write([]byte("PING")); err != nil {
				return false
			}
			continue
		}
		if count.add(parseRefused(string(buf[:n]))) {
			return true
		}
	}
	return false
}
