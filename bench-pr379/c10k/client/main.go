// c10k-client: opens many kcp sessions to one server and does
// write -> read-echo round trips on each, optionally sleeping "think"
// between them. Pinned to fixed CPUs. Reports RTT histogram and its own
// counters for the window between SIGUSR1 and SIGUSR2.
package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
	"github.com/xtaci/kcp-go/v5/c10k/pin"
	"github.com/xtaci/kcp-go/v5/c10k/stats"
)

// 8 buckets per power of two of microseconds, up to 2^26 us.
const sub = 8
const nb = 27 * sub

func bucket(us float64) int {
	if us < 1 {
		return 0
	}
	b := int(math.Log2(us) * sub)
	if b >= nb {
		b = nb - 1
	}
	return b
}

func main() {
	addr := flag.String("addr", "127.0.0.1:9999", "server address")
	n := flag.Int("sessions", 100, "sessions in this process")
	cpus := flag.String("cpus", "2,3", "CPUs to pin the whole process to")
	think := flag.Duration("think", 0, "sleep after each round trip")
	msgSize := flag.Int("msg", 64, "message size")
	spread := flag.Duration("spread", 2*time.Second, "spread the dials over this long")
	prof := flag.String("cpuprofile", "", "write a CPU profile for the measured window")
	id := flag.Int("id", 0, "client id")
	// Binaries named *conn default to the connected-socket dial (PR #379 only).
	connectedDial := flag.Bool("connected", strings.HasSuffix(os.Args[0], "conn"), "dial with a connected UDP socket + xlib-go connected adapter + NewConn4(ownConn=true)")
	flag.Parse()
	if *msgSize < 8 {
		*msgSize = 8
	}

	cpuList, err := pin.Parse(*cpus)
	if err != nil {
		log.Fatal(err)
	}
	if err := pin.Pin(cpuList); err != nil {
		log.Fatal(err)
	}

	var active atomic.Bool
	var hist [nb]atomic.Int64
	var rtts, dialErrs, ioErrs, connected atomic.Int64
	epoch := time.Now()

	var wg sync.WaitGroup
	for i := 0; i < *n; i++ {
		var c *kcp.UDPSession
		var err error
		if *connectedDial {
			c, err = dialConnected(*addr)
		} else {
			c, err = kcp.DialWithOptions(*addr, nil, 0, 0)
		}
		if err != nil {
			if dialErrs.Load() == 0 {
				log.Printf("dial: %v", err)
			}
			dialErrs.Add(1)
			continue
		}
		c.SetNoDelay(1, 10, 2, 1)
		c.SetWindowSize(1024, 1024)
		c.SetWriteDelay(false)
		c.SetReadBuffer(256 << 10)
		c.SetWriteBuffer(256 << 10)
		connected.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := make([]byte, *msgSize)
			rbuf := make([]byte, *msgSize)
			if *think > 0 {
				time.Sleep(time.Duration(rand.Int64N(int64(*think))))
			}
			for {
				t0 := time.Since(epoch)
				binary.LittleEndian.PutUint64(msg, uint64(t0))
				if _, err := c.Write(msg); err != nil {
					ioErrs.Add(1)
					return
				}
				if _, err := io.ReadFull(c, rbuf); err != nil {
					ioErrs.Add(1)
					return
				}
				if active.Load() {
					sent := time.Duration(binary.LittleEndian.Uint64(rbuf))
					us := float64(time.Since(epoch)-sent) / 1e3
					hist[bucket(us)].Add(1)
					rtts.Add(1)
				}
				if *think > 0 {
					time.Sleep(*think)
				}
			}
		}()
		if *spread > 0 && *n > 1 {
			time.Sleep(*spread / time.Duration(*n))
		}
	}

	var hp stats.HeapPeak
	go hp.Run()
	pin.Pin(cpuList)
	fmt.Printf("CONNECTED connected_dial=%v id=%d pid=%d sessions=%d dial_errs=%d gomaxprocs=%d affinity=%s\n",
		*connectedDial, *id, os.Getpid(), connected.Load(), dialErrs.Load(), runtime.GOMAXPROCS(0), pin.Self())

	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGTERM, syscall.SIGINT)
	var s0 stats.Snap
	var k0 *kcp.Snmp
	var pf *os.File
	for sg := range sig {
		switch sg {
		case syscall.SIGUSR1:
			pin.Pin(cpuList)
			for i := range hist {
				hist[i].Store(0)
			}
			rtts.Store(0)
			hp.Reset()
			if *prof != "" {
				if pf, err = os.Create(*prof); err == nil {
					pprof_start(pf)
				}
			}
			k0 = kcp.DefaultSnmp.Copy()
			s0 = stats.Take()
			active.Store(true)
		case syscall.SIGUSR2:
			active.Store(false)
			s1 := stats.Take()
			k1 := kcp.DefaultSnmp.Copy()
			if pf != nil {
				pprof_stop()
				pf.Close()
				pf = nil
			}
			if k0 == nil {
				fmt.Println("CLI no window started")
				continue
			}
			var hb strings.Builder
			for i := range hist {
				if v := hist[i].Load(); v > 0 {
					fmt.Fprintf(&hb, "%d:%d,", i, v)
				}
			}
			in := k1.InPkts - k0.InPkts
			secs := s1.T.Sub(s0.T).Seconds()
			fmt.Printf("CLI id=%d rtts=%d rtt_per_s=%.0f in_pkts=%d out_pkts=%d connected=%d alive_est=%d io_errs=%d heap_peak_KB=%d %s hist=%s\n",
				*id, rtts.Load(), float64(rtts.Load())/secs, in, k1.OutPkts-k0.OutPkts,
				connected.Load(), connected.Load()-ioErrs.Load(), ioErrs.Load(), hp.PeakKB(),
				stats.Delta(s0, s1, in), strings.TrimSuffix(hb.String(), ","))
		default:
			os.Exit(0)
		}
	}
	wg.Wait()
}
