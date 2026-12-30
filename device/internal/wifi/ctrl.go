package wifi

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// Asking wpa_supplicant directly, rather than through wpa_cli.
//
// Each stats tick asks for the status. Android 5.1's wpa_cli binds its end of
// the socket to a file in /data/misc/wifi/sockets, so every tick created and
// deleted a file on the eMMC: 60,000 write requests, 640 MB, in 5.3 days on a
// biscuit running the 64-bit emOS image (2026-12-29). Our own wpa_cli, in the
// 32-bit image, uses /tmp, and wrote almost nothing over the same days.
//
// The protocol is hostap's wpa_ctrl: one datagram out, one back. Our end is an
// abstract address, which has no file.

// ctrlTimeout is generous: the supplicant answers a status in milliseconds
// unless it is busy with a scan or a handshake.
const ctrlTimeout = 2 * time.Second

var ctrlSeq atomic.Uint32

// ctrlRequest sends one command to the supplicant socket in dir.
func ctrlRequest(dir, cmd string) (string, error) {
	local := &net.UnixAddr{Net: "unixgram",
		Name: fmt.Sprintf("@echomuse-wpa-%d-%d", os.Getpid(), ctrlSeq.Add(1))}
	remote := &net.UnixAddr{Net: "unixgram", Name: filepath.Join(dir, iface)}
	c, err := net.DialUnix("unixgram", local, remote)
	if err != nil {
		return "", err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(ctrlTimeout)); err != nil {
		return "", err
	}
	if _, err := c.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 4096) // hostap's own reply limit
	n, err := c.Read(buf)
	if err != nil {
		return "", err
	}
	return string(buf[:n]), nil
}

// runTool is wpaCli, a var for the tests.
var runTool = wpaCli

// Status is wpa_supplicant's STATUS reply, "" when it does not answer.
func Status() string { return query("STATUS", "status") }

// SignalPoll is its SIGNAL_POLL reply: LINKSPEED, FREQUENCY and the like.
func SignalPoll() string { return query("SIGNAL_POLL", "signal_poll") }

// query asks directly, and through wpa_cli when a supplicant that is there
// does not answer. With no supplicant the tool could not do better.
func query(cmd, verb string) string {
	out, err := ctrlRequest(sockDir(), cmd)
	if err == nil {
		return out
	}
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return ""
	}
	out, _ = runTool(verb)
	return out
}
