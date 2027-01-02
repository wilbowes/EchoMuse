package wifi

import (
	"net"
	"os"
	"testing"
)

// The network being left still has its address on the interface when the new
// one associates. That address must not pass for one from the new network.
func TestTheOldNetworksAddressIsNotTheNewOnes(t *testing.T) {
	joinRig(t, true, true)
	addr := true
	hasIPv4 = func() bool { return addr }
	old, wait := dropAddr, ipTimeout
	t.Cleanup(func() { dropAddr, ipTimeout = old, wait })
	dropped := 0
	dropAddr = func() { addr = false; dropped++ }
	ipTimeout = 0
	if err := Join([]byte("new"), "password"); err == nil {
		t.Fatal("joined on the old network's address")
	}
	// And again on the way back, or the old network has the same trouble.
	if dropped != 2 {
		t.Fatalf("dropped %d times, want 2", dropped)
	}
}

// Against the kernel, as root in a namespace of its own:
// EM_NETNS=1 unshare -n sh -c 'ip link add d0 type dummy; ip addr add 172.20.10.2/28 dev d0; ip link set d0 up; go test -run Kernel'
func TestClearIPv4AgainstTheKernel(t *testing.T) {
	if os.Getenv("EM_NETNS") == "" {
		t.Skip("needs its own network namespace")
	}
	v4 := func() (n int) {
		ifi, err := net.InterfaceByName("d0")
		if err != nil {
			t.Fatal(err)
		}
		as, _ := ifi.Addrs()
		for _, a := range as {
			if a.(*net.IPNet).IP.To4() != nil {
				n++
			}
		}
		return n
	}
	if v4() != 1 {
		t.Fatal("no address to start from")
	}
	for i := 0; i < 2; i++ { // the second finds none, which is fine
		if err := clearIPv4("d0"); err != nil {
			t.Fatal(err)
		}
		if v4() != 0 {
			t.Fatal("the address is still there")
		}
	}
}
