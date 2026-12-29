// opus_bench times the turn-audio Opus encoder on an Echo: one 80 ms packet at
// a time, as a voice turn sends them. CPU is this thread's own, so whatever
// else the Echo is doing does not count against it.
//
//	opus_bench speech.raw      (16 kHz mono S16_LE)
package main

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"syscall"
	"time"
	"unsafe"

	"github.com/wilbowes/EchoMuse/internal/opus"
)

const frame = 2560 // 80 ms

func threadCPU() time.Duration {
	var ts syscall.Timespec
	syscall.Syscall(syscall.SYS_CLOCK_GETTIME, 3, uintptr(unsafe.Pointer(&ts)), 0) // CLOCK_THREAD_CPUTIME_ID
	return time.Duration(ts.Nano())
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: opus_bench speech.raw")
		os.Exit(2)
	}
	pcm, err := os.ReadFile(os.Args[1])
	if err != nil || len(pcm) < frame {
		fmt.Fprintln(os.Stderr, "no audio:", err)
		os.Exit(1)
	}
	runtime.LockOSThread()
	audio := time.Duration(len(pcm)/frame) * 80 * time.Millisecond
	fmt.Printf("%.1f s of audio, 80 ms packets\n", audio.Seconds())
	fmt.Println("kbps cplx | core%  median   p99    max (ms per packet) | sent kbps")
	for _, br := range []int{16000, 24000, 32000} {
		for _, cx := range []int{0, 2, 5, 8} {
			e, err := opus.NewEncoder(br, cx)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			var took []float64
			sent, total := 0, time.Duration(0)
			for i := 0; i+frame <= len(pcm); i += frame {
				t := threadCPU()
				p, err := e.Encode(pcm[i : i+frame])
				d := threadCPU() - t
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				total += d
				took = append(took, float64(d.Microseconds())/1000)
				sent += len(p)
			}
			e.Close()
			sort.Float64s(took)
			fmt.Printf("%4d %4d | %5.2f %7.2f %6.2f %6.2f | %.1f\n", br/1000, cx,
				100*total.Seconds()/audio.Seconds(), took[len(took)/2], took[len(took)*99/100],
				took[len(took)-1], float64(sent)*8/audio.Seconds()/1000)
		}
	}
}
