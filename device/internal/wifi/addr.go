package wifi

import (
	"errors"
	"log"
	"syscall"
	"unsafe"
)

// dropAddr takes the interface's IPv4 address away once the supplicant is on
// its way to another network. Nothing else does on emOS: the address outlives
// the network it came from, so the wait for one was over before it began and a
// join was reported good with the old network's address (15LE, 2026-12-30).
// It also makes init start a new DHCP client when the switch was too quick for
// its 5 s loop to see the carrier drop: with no address it gives up on the old
// client after 20 s. FireOS does this itself on `svc wifi disable`.
var dropAddr = func() {
	if !onEmOS() {
		return
	}
	if err := clearIPv4(iface); err != nil {
		log.Printf("[wifi] could not drop the old address: %v", err)
	}
}

// clearIPv4 sets the address to 0.0.0.0, which the kernel takes as deleting it
// along with its routes. No address to delete is not an error.
func clearIPv4(name string) error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	// struct ifreq: the name, then a sockaddr_in left at 0.0.0.0. 40 bytes
	// covers the 64-bit layout, which is the longer one.
	var req struct {
		name [syscall.IFNAMSIZ]byte
		addr syscall.RawSockaddrInet4
		_    [8]byte
	}
	copy(req.name[:syscall.IFNAMSIZ-1], name)
	req.addr.Family = syscall.AF_INET
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFADDR, uintptr(unsafe.Pointer(&req)))
	if e != 0 && !errors.Is(e, syscall.EADDRNOTAVAIL) {
		return e
	}
	return nil
}
