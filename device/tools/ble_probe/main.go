// ble_probe — run the production BLE scanner at a chosen scan interval and
// window and report what Bermuda would get from it, so the cost of a scan
// cadence to WiFi (measured AP-side, as retries per frame to this device) can
// be set against the coverage it buys.
//
// The chip shares one antenna between WiFi and Bluetooth (WMT_SOC.cfg
// coex_wmt_ant_mode=1), and at the shipped 320/30ms the AP retried >100% of
// frames to a proxying Dot against 0.2% with the proxy off (2026-09-23).
//
// Coverage is judged against the requirement in internal/bluetooth/emit.go:
// roughly one advertisement per device per second. For every address seen in
// at least half the run, it reports the share of 1s bins holding one.
//
// The server must NOT be scanning (bleProxyEnabled off for this device):
// /dev/stpbt is single-owner. Build with device/tools/build_tools.sh, then:
//
//	ble_probe -interval 320 -window 30 -seconds 240
//
// With -tags bench it is also #656's feasibility probe: -list finds a
// connectable peer, -connect holds links to one or more and reads Device Name.
//
//	ble_probe -list 15
//	ble_probe -connect AA:BB:CC:DD:EE:FF/1 -conn-interval 30 -hold 240
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/wilbowes/EchoMuse/internal/bluetooth"
)

func main() {
	interval := flag.Int("interval", 320, "LE scan interval, ms")
	window := flag.Int("window", 30, "LE scan window, ms")
	seconds := flag.Int("seconds", 240, "run length")
	raw := flag.Bool("raw", false, "bench session (-tags bench) instead of the production scanner")
	scan := flag.Bool("scan", true, "raw mode: enable the LE scan (false = Bluetooth up, idle)")
	vendor := flag.String("vendor", "", "raw and -improv: vendor commands after reset, e.g. fc7a:03401f401f0004,fc79:078000060707")
	burstOn := flag.Int("burst-on", 0, "raw mode: scan on for this many ms per burst (with -burst-off)")
	burstOff := flag.Int("burst-off", 0, "raw mode: scan off for this many ms between bursts")
	trace := flag.String("trace", "", "raw mode: write 'ms addr rssi' per advert to this file")
	list := flag.Int("list", 0, "scan actively for this many seconds and list what is connectable (-tags bench)")
	connect := flag.String("connect", "", "GATT probe (-tags bench): peers as addr/type, comma-separated; type 0 public, 1 random")
	connInterval := flag.Int("conn-interval", 30, "GATT probe: connection interval to ask for, ms")
	hold := flag.Int("hold", 60, "GATT probe: seconds to hold the links")
	readEvery := flag.Int("read-every", 0, "GATT probe: re-read Device Name this often while holding, ms (0 = idle)")
	holdScan := flag.Bool("hold-scan", false, "GATT probe: passive scan while holding")
	discover := flag.Bool("discover", false, "GATT probe: discover the peer's services and read what is readable")
	notify := flag.Bool("notify", false, "GATT probe: with -discover, subscribe to notifications")
	write := flag.String("write", "", "GATT probe: with -discover, uuid-substring:hex to write")
	host := flag.String("host", "", "connect through the firmware's own scanner and connection manager: addr/type[,addr/type]; uses -hold and -write")
	improvFor := flag.Int("improv", 0, "offer Improv Wi-Fi setup for this many seconds; NOTHING is joined, the network sent is only checked")
	improvPress := flag.Int("improv-press", 5, "with -improv: seconds after a client connects that the action button counts as pressed")
	improvName := flag.String("improv-name", "EchoMuse test", "with -improv: the name advertised")
	improvPublic := flag.Bool("improv-public", false, "with -improv: use the chip's own address, not a random static one")
	improvEnc := flag.Int("improv-encrypt", 0, "with -improv: 0 only if the client asks, 1 suggest encryption, 2 require it")
	hci := flag.String("hci", "", "with -improv: tcp host:port of a virtual controller, in place of the chip")
	flag.Parse()

	if *improvFor > 0 {
		runImprov(*improvFor, *improvPress, *improvName, *hci, *improvPublic, *vendor, *improvEnc)
		return
	}
	if *host != "" {
		runHost(*host, *hold, *write)
		return
	}
	if *list > 0 {
		runList(*list)
		return
	}
	if *connect != "" {
		runGatt(*connect, *connInterval, *hold, *readEvery, *holdScan, *discover, *notify, *write)
		return
	}

	if *raw {
		runRaw(*interval, *window, *seconds, *scan, *vendor, *burstOn, *burstOff, *trace)
		return
	}

	// The scanner reads its cadence from the environment at session start.
	os.Setenv("BLE_SCAN_INTERVAL_MS", strconv.Itoa(*interval))
	os.Setenv("BLE_SCAN_WINDOW_MS", strconv.Itoa(*window))

	var mu sync.Mutex
	start := time.Now()
	bins := map[string]map[int]bool{} // addr -> set of 1s bins with an advert
	reports := 0

	sc := bluetooth.NewScanner(func(batch []bluetooth.Advert) {
		b := int(time.Since(start) / time.Second)
		mu.Lock()
		defer mu.Unlock()
		for _, a := range batch {
			reports++
			if bins[a.Addr] == nil {
				bins[a.Addr] = map[int]bool{}
			}
			bins[a.Addr][b] = true
		}
	})
	startUnix := time.Now().Unix()
	sc.SetEnabled(true)
	time.Sleep(time.Duration(*seconds) * time.Second)
	sc.SetEnabled(false)
	stats := sc.Stats()

	mu.Lock()
	defer mu.Unlock()
	n := *seconds
	var cover []float64
	for _, s := range bins {
		if len(s) >= n/2 {
			cover = append(cover, float64(len(s))/float64(n))
		}
	}
	sort.Float64s(cover)
	pct := func(p float64) float64 {
		if len(cover) == 0 {
			return 0
		}
		return cover[int(p*float64(len(cover)-1))]
	}
	out, _ := json.Marshal(map[string]any{
		"start":       startUnix,
		"end":         time.Now().Unix(),
		"intervalMs":  *interval,
		"windowMs":    *window,
		"duty":        float64(*window) / float64(*interval),
		"addrs":       len(bins),
		"steadyAddrs": len(cover),
		"coverP10":    pct(0.10),
		"coverP50":    pct(0.50),
		"coverP90":    pct(0.90),
		"batchedAdv":  reports,
		"advertsSeen": stats.AdvertsSeen,
		"hciErrors":   stats.HciErrors,
		"restarts":    stats.Restarts,
	})
	fmt.Println(string(out))
}
