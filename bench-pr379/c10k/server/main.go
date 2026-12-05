// c10k-server: a kcp echo server pinned to fixed CPUs. It reports
// server-side counters for the window between SIGUSR1 and SIGUSR2.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"sync/atomic"
	"syscall"

	kcp "github.com/xtaci/kcp-go/v5"
	"github.com/xtaci/kcp-go/v5/c10k/pin"
	"github.com/xtaci/kcp-go/v5/c10k/stats"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9999", "listen address")
	cpus := flag.String("cpus", "0,1", "CPUs to pin the whole process to")
	sockbuf := flag.Int("sockbuf", 16<<20, "listener SO_RCVBUF/SO_SNDBUF")
	prof := flag.String("cpuprofile", "", "write a CPU profile for the measured window")
	tag := flag.String("tag", "", "label printed with the result")
	flag.Parse()

	cpuList, err := pin.Parse(*cpus)
	if err != nil {
		log.Fatal(err)
	}
	if err := pin.Pin(cpuList); err != nil {
		log.Fatal(err)
	}

	l, err := kcp.ListenWithOptions(*addr, nil, 0, 0)
	if err != nil {
		log.Fatal(err)
	}
	if err := l.SetReadBuffer(*sockbuf); err != nil {
		log.Printf("SetReadBuffer: %v", err)
	}
	if err := l.SetWriteBuffer(*sockbuf); err != nil {
		log.Printf("SetWriteBuffer: %v", err)
	}

	var accepted, alive, msgs, rerr, werr atomic.Int64
	go func() {
		for {
			s, err := l.AcceptKCP()
			if err != nil {
				return
			}
			accepted.Add(1)
			alive.Add(1)
			s.SetNoDelay(1, 10, 2, 1)
			s.SetWindowSize(1024, 1024)
			s.SetWriteDelay(false)
			go func() {
				defer alive.Add(-1)
				defer s.Close()
				buf := make([]byte, 4096)
				for {
					n, err := s.Read(buf)
					if err != nil {
						rerr.Add(1)
						return
					}
					if _, err := s.Write(buf[:n]); err != nil {
						werr.Add(1)
						return
					}
					msgs.Add(1)
				}
			}()
		}
	}()

	var hp stats.HeapPeak
	go hp.Run()

	// Re-apply once the runtime has started its helper threads; new LWPs
	// inherit the mask anyway, this is belt and braces.
	runtime.Gosched()
	if err := pin.Pin(cpuList); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("READY pid=%d gomaxprocs=%d affinity=%s\n", os.Getpid(), runtime.GOMAXPROCS(0), pin.Self())

	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGTERM, syscall.SIGINT)
	var s0 stats.Snap
	var k0 *kcp.Snmp
	var m0 int64
	var pf *os.File
	for sg := range sig {
		switch sg {
		case syscall.SIGUSR1:
			pin.Pin(cpuList)
			if *prof != "" {
				pf, err = os.Create(*prof)
				if err == nil {
					pprof.StartCPUProfile(pf)
				}
			}
			hp.Reset()
			k0 = kcp.DefaultSnmp.Copy()
			m0 = msgs.Load()
			s0 = stats.Take()
		case syscall.SIGUSR2:
			s1 := stats.Take()
			k1 := kcp.DefaultSnmp.Copy()
			m1 := msgs.Load()
			if pf != nil {
				pprof.StopCPUProfile()
				pf.Close()
				pf = nil
			}
			if k0 == nil {
				fmt.Println("SRV no window started")
				continue
			}
			in := k1.InPkts - k0.InPkts
			out := k1.OutPkts - k0.OutPkts
			secs := s1.T.Sub(s0.T).Seconds()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			fmt.Printf("SRV tag=%s in_pkts=%d out_pkts=%d in_pps=%.0f out_pps=%.0f msgs_per_s=%.0f in_segs=%d retrans=%d inerrs=%d kcpinerrs=%d sessions_accepted=%d sessions_alive=%d read_errs=%d write_errs=%d heap_peak_KB=%d heap_sys_KB=%d goroutines=%d %s\n",
				*tag, in, out, float64(in)/secs, float64(out)/secs, float64(m1-m0)/secs,
				k1.InSegs-k0.InSegs, k1.RetransSegs-k0.RetransSegs, k1.InErrs-k0.InErrs, k1.KCPInErrors-k0.KCPInErrors,
				accepted.Load(), alive.Load(), rerr.Load(), werr.Load(),
				hp.PeakKB(), ms.HeapSys>>10, runtime.NumGoroutine(),
				stats.Delta(s0, s1, in))
		default:
			os.Exit(0)
		}
	}
}
