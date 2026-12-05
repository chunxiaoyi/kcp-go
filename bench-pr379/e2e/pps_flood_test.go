// End-to-end high-pps test for kcp-go. Copied verbatim into both the master
// and the PR #379 checkouts. Only the public API is used.
//
//   KCP_PPS=1 go test -run TestPPSFlood -v -count N
//
// Env: KCP_PPS_SESSIONS (default 64), KCP_PPS_MSG (bytes, default 64),
//      KCP_PPS_DUR (default 5s), KCP_PPS_LISTEN (default 127.0.0.1:0;
//      use 0.0.0.0:0 for the unspecified/cmsg listener path),
//      KCP_PPS_MODE (sink: clients stream, server discards;
//                    echo: each client does write->read-echo round trips,
//                    giving ~1 small message per UDP packet).
package kcp_test

import (
	"io"
	"net"
	"os"
	"runtime"
	"runtime/metrics"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
)

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func readGCMetrics() (gcCPU, totalCPU float64, cycles uint64, pauseSum float64) {
	s := []metrics.Sample{
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/sched/pauses/total/gc:seconds"},
	}
	metrics.Read(s)
	gcCPU = s[0].Value.Float64()
	totalCPU = s[1].Value.Float64()
	cycles = s[2].Value.Uint64()
	h := s[3].Value.Float64Histogram()
	for i, c := range h.Counts {
		lo, hi := h.Buckets[i], h.Buckets[i+1]
		mid := hi
		if lo > 0 && hi < 1e300 {
			mid = (lo + hi) / 2
		} else if lo > 0 {
			mid = lo
		}
		pauseSum += float64(c) * mid
	}
	return
}

func TestPPSFlood(t *testing.T) {
	if os.Getenv("KCP_PPS") == "" {
		t.Skip("set KCP_PPS=1")
	}
	nsess := envInt("KCP_PPS_SESSIONS", 64)
	msgSize := envInt("KCP_PPS_MSG", 64)
	dur, _ := time.ParseDuration(os.Getenv("KCP_PPS_DUR"))
	if dur == 0 {
		dur = 5 * time.Second
	}
	laddr := os.Getenv("KCP_PPS_LISTEN")
	if laddr == "" {
		laddr = "127.0.0.1:0"
	}

	l, err := kcp.ListenWithOptions(laddr, nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetReadBuffer(4 << 20)
	l.SetWriteBuffer(4 << 20)
	port := l.Addr().(*net.UDPAddr).Port
	raddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	echo := os.Getenv("KCP_PPS_MODE") == "echo"
	var rxBytes atomic.Int64
	var wg sync.WaitGroup
	go func() {
		for {
			s, err := l.AcceptKCP()
			if err != nil {
				return
			}
			s.SetNoDelay(1, 10, 2, 1)
			s.SetWindowSize(1024, 1024)
			s.SetWriteDelay(false)
			go func() {
				buf := make([]byte, 65536)
				for {
					n, err := s.Read(buf)
					if err != nil {
						return
					}
					rxBytes.Add(int64(n))
					if echo {
						if _, err := s.Write(buf[:n]); err != nil {
							return
						}
					}
				}
			}()
		}
	}()

	var stop atomic.Bool
	var writeErrs atomic.Int64
	var firstErr atomic.Value
	clients := make([]*kcp.UDPSession, nsess)
	for i := range clients {
		c, err := kcp.DialWithOptions(raddr, nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		c.SetNoDelay(1, 10, 2, 1)
		c.SetWindowSize(1024, 1024)
		c.SetWriteDelay(false)
		c.SetReadBuffer(1 << 20)
		c.SetWriteBuffer(1 << 20)
		clients[i] = c
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := make([]byte, msgSize)
			rbuf := make([]byte, msgSize)
			for !stop.Load() {
				if _, err := c.Write(msg); err != nil {
					if !stop.Load() {
						writeErrs.Add(1)
						firstErr.CompareAndSwap(nil, err.Error())
					}
					return
				}
				if echo {
					if _, err := io.ReadFull(c, rbuf); err != nil {
						return
					}
				}
			}
		}()
		if !echo {
			go io.Copy(io.Discard, c)
		}
	}

	time.Sleep(time.Second) // warm-up
	runtime.GC()

	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	snmp0 := kcp.DefaultSnmp.Copy()
	rx0 := rxBytes.Load()
	gc0, cpu0, cyc0, pause0 := readGCMetrics()
	var ru0, ru1 syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	var heapPeak uint64
	start := time.Now()
	tick := time.NewTicker(50 * time.Millisecond)
	for time.Since(start) < dur {
		<-tick.C
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		if ms.HeapAlloc > heapPeak {
			heapPeak = ms.HeapAlloc
		}
	}
	tick.Stop()
	el := time.Since(start)
	runtime.ReadMemStats(&m1)
	snmp1 := kcp.DefaultSnmp.Copy()
	rx1 := rxBytes.Load()
	gc1, cpu1, cyc1, pause1 := readGCMetrics()
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	tv := func(t syscall.Timeval) float64 { return float64(t.Sec) + float64(t.Usec)/1e6 }
	procCPU := tv(ru1.Utime) + tv(ru1.Stime) - tv(ru0.Utime) - tv(ru0.Stime)
	gcFrac := 0.0
	if cpu1 > cpu0 {
		gcFrac = (gc1 - gc0) / (cpu1 - cpu0)
	}

	nWriteErrs := writeErrs.Load()
	stop.Store(true)
	for _, c := range clients {
		c.Close()
	}
	wg.Wait()

	inPkts := float64(snmp1.InPkts - snmp0.InPkts)
	outPkts := float64(snmp1.OutPkts - snmp0.OutPkts)
	mallocs := float64(m1.Mallocs - m0.Mallocs)
	allocB := float64(m1.TotalAlloc - m0.TotalAlloc)
	secs := el.Seconds()
	mode := "sink"
	if echo {
		mode = "echo"
	}
	t.Logf("PPS mode=%s sessions=%d msg=%d listen=%s in_pps=%.0f out_pps=%.0f msgs_per_s=%.0f mallocs_per_inpkt=%.3f bytes_per_inpkt=%.1f mallocs_per_s=%.0f alloc_MBps=%.2f gc_cycles=%d gc_per_s=%.2f gc_pause_ms=%.3f gc_cpu_frac=%.4f heap_peak_KB=%d cpu_us_per_inpkt=%.3f client_write_errs=%d",
		mode, nsess, msgSize, laddr, inPkts/secs, outPkts/secs, float64(rx1-rx0)/float64(msgSize)/secs,
		mallocs/inPkts, allocB/inPkts, mallocs/secs, allocB/secs/1e6,
		cyc1-cyc0, float64(cyc1-cyc0)/secs, (pause1-pause0)*1e3, gcFrac, heapPeak/1024, procCPU*1e6/inPkts, nWriteErrs)
	if e, ok := firstErr.Load().(string); ok {
		t.Logf("PPSERR first client write error: %s", e)
	}
}
