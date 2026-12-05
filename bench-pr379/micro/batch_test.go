// Micro benchmark: golang.org/x/net ipv4.PacketConn (used by kcp-go master)
// vs github.com/xtaci/xlib-go/net/netio/batch (used by kcp-go PR #379)
// ReadBatch / WriteBatch over loopback UDP.
package micro

import (
	"errors"
	"syscall"
	"fmt"
	"os"
	"net"
	"net/netip"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xtaci/xlib-go/net/netio/batch"
	"golang.org/x/net/ipv4"
)

const (
	batchSize = 256
	pktSize   = 64
	rcvBuf    = 4 << 20
)

type batchConn interface {
	ReadBatch(ms []ipv4.Message, flags int) (int, error)
	WriteBatch(ms []ipv4.Message, flags int) (int, error)
}

var impls = []struct {
	name string
	mk   func(*net.UDPConn) batchConn
}{
	{"xnet", func(c *net.UDPConn) batchConn { return ipv4.NewPacketConn(c) }},
	{"pr379", func(c *net.UDPConn) batchConn {
		bc, err := batch.NewPacketConn(c)
		if err != nil {
			panic(err)
		}
		return bc
	}},
}

// On platforms where xlib-go has no batch implementation (macOS without the
// experimental_darwin_mmsg build tag) NewPacketConn returns ErrUnsupported;
// drop the pr379 impl there and say so once.
func init() {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer c.Close()
	if _, err := batch.NewPacketConn(c); err != nil {
		fmt.Fprintf(os.Stderr, "MICRO pr379 batch unsupported on %s: %v\n", runtime.GOOS, err)
		impls = impls[:1]
	}
}

func listen(tb testing.TB) *net.UDPConn {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		tb.Fatal(err)
	}
	if err := c.SetReadBuffer(rcvBuf); err != nil {
		tb.Logf("SetReadBuffer: %v", err)
	}
	if err := c.SetWriteBuffer(rcvBuf); err != nil {
		tb.Logf("SetWriteBuffer: %v", err)
	}
	return c
}

func newMsgs(n int) []ipv4.Message {
	ms := make([]ipv4.Message, n)
	for i := range ms {
		ms[i].Buffers = [][]byte{make([]byte, 1500)}
	}
	return ms
}

// BenchmarkReadBatch: lockstep. One op = 256 packets sent from `peers`
// distinct source sockets (zero-alloc WriteToUDPAddrPort), then drained
// with the implementation under test. allocs/op is per 256 packets.
func BenchmarkReadBatch(b *testing.B) {
	for _, peers := range []int{1, 64, 1024} {
		for _, im := range impls {
			b.Run(fmt.Sprintf("peers=%d/impl=%s", peers, im.name), func(b *testing.B) {
				rx := listen(b)
				defer rx.Close()
				dst := rx.LocalAddr().(*net.UDPAddr).AddrPort()
				senders := make([]*net.UDPConn, peers)
				for i := range senders {
					senders[i] = listen(b)
					defer senders[i].Close()
				}
				bc := im.mk(rx)
				ms := newMsgs(batchSize)
				payload := make([]byte, pktSize)
				next := 0
				lost := 0
				calls := 0
				runtime.GC()
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					b.StopTimer()
					for j := 0; j < batchSize; j++ {
						for {
							_, err := senders[next].WriteToUDPAddrPort(payload, dst)
							if err == nil {
								break
							}
							if !errors.Is(err, syscall.ENOBUFS) {
								b.Fatal(err)
							}
							time.Sleep(50 * time.Microsecond)
						}
						next++
						if next == peers {
							next = 0
						}
					}
					// Deadline guards against kernel drops (small socket
					// buffers on some OSes); set while the timer is stopped.
					rx.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
					b.StartTimer()
					got := 0
					for got < batchSize {
						n, err := bc.ReadBatch(ms, 0)
						calls++
						if err != nil {
							if errors.Is(err, os.ErrDeadlineExceeded) {
								lost += batchSize - got
								break
							}
							b.Fatal(err)
						}
						got += n
					}
				}
				b.ReportMetric(float64(lost)/float64(b.N*batchSize), "lost-frac")
				b.ReportMetric(float64(b.N*batchSize-lost)/float64(calls), "pkts/call")
				b.ReportMetric(float64(b.N*batchSize)/b.Elapsed().Seconds(), "read-pkts/s")
			})
		}
	}
}

// BenchmarkWriteBatch: one op = WriteBatch of 256 x 64B to one destination.
// The receiving socket is never read; the kernel drops overflow.
func BenchmarkWriteBatch(b *testing.B) {
	for _, im := range impls {
		b.Run("impl="+im.name, func(b *testing.B) {
			rx := listen(b)
			defer rx.Close()
			tx := listen(b)
			defer tx.Close()
			bc := im.mk(tx)
			dst := rx.LocalAddr()
			ms := make([]ipv4.Message, batchSize)
			for i := range ms {
				ms[i].Buffers = [][]byte{make([]byte, pktSize)}
				ms[i].Addr = dst
			}
			enobufs := 0
			calls := 0
			runtime.GC()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				rest := ms
				for len(rest) > 0 {
					n, err := bc.WriteBatch(rest, 0)
					calls++
					if err != nil {
						// NetBSD returns ENOBUFS when the loopback queue is
						// full; back off outside the timed region and retry.
						if !errors.Is(err, syscall.ENOBUFS) {
							b.Fatal(err)
						}
						enobufs++
						b.StopTimer()
						time.Sleep(50 * time.Microsecond)
						b.StartTimer()
					}
					// On error the batch API may return n=-1 (xlib-go on
					// NetBSD returns int(r0) == -1), so only advance on n>0.
					if n > 0 {
						rest = rest[n:]
					}
				}
			}
			b.ReportMetric(float64(enobufs)/float64(b.N), "enobufs/op")
			b.ReportMetric(float64(b.N*batchSize)/float64(calls), "pkts/call")
			b.ReportMetric(float64(b.N*batchSize)/b.Elapsed().Seconds(), "pkts/s")
		})
	}
}

// TestFlood: concurrent mode. `peers` sender goroutines blast 64B packets
// with sendmmsg (x/net, identical for both impls) while the reader drains
// with the impl under test for a fixed duration. Reports received pps and
// process-wide GC stats (senders are near zero-alloc and identical).
func TestFlood(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	dur := 5 * time.Second
	for _, peers := range []int{4, 256} {
		for _, im := range impls {
			rx := listen(t)
			dst := rx.LocalAddr()
			var stop atomic.Bool
			done := make(chan struct{})
			nsend := 4
			for s := 0; s < nsend; s++ {
				socks := make([]*net.UDPConn, peers/nsend)
				for i := range socks {
					socks[i] = listen(t)
				}
				go func() {
					defer func() { done <- struct{}{} }()
					payload := make([]byte, pktSize)
					dstAP := dst.(*net.UDPAddr).AddrPort()
					if len(socks) == 1 {
						w := ipv4.NewPacketConn(socks[0])
						ms := make([]ipv4.Message, 64)
						for i := range ms {
							ms[i].Buffers = [][]byte{payload}
							ms[i].Addr = dst
						}
						for !stop.Load() {
							w.WriteBatch(ms, 0)
						}
					} else {
						k := 0
						for !stop.Load() {
							socks[k].WriteToUDPAddrPort(payload, dstAP)
							k++
							if k == len(socks) {
								k = 0
							}
						}
					}
					for _, c := range socks {
						c.Close()
					}
				}()
			}
			bc := im.mk(rx)
			ms := newMsgs(batchSize)
			time.Sleep(200 * time.Millisecond)
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			start := time.Now()
			var pkts, calls int64
			var heapMax uint64
			deadline := start.Add(dur)
			for time.Now().Before(deadline) {
				n, err := bc.ReadBatch(ms, 0)
				if err != nil {
					t.Fatal(err)
				}
				pkts += int64(n)
				calls++
			}
			el := time.Since(start)
			runtime.ReadMemStats(&m1)
			_ = heapMax
			stop.Store(true)
			rx.Close()
			for s := 0; s < nsend; s++ {
				<-done
			}
			t.Logf("FLOOD peers=%d impl=%s pps=%.0f pkts/call=%.1f mallocs/pkt=%.3f bytes/pkt=%.1f numGC=%d gcPerSec=%.2f pauseTotal=%v gcCPUfrac=%.4f heapAlloc=%dKB",
				peers, im.name, float64(pkts)/el.Seconds(), float64(pkts)/float64(calls),
				float64(m1.Mallocs-m0.Mallocs)/float64(pkts), float64(m1.TotalAlloc-m0.TotalAlloc)/float64(pkts),
				m1.NumGC-m0.NumGC, float64(m1.NumGC-m0.NumGC)/el.Seconds(),
				time.Duration(m1.PauseTotalNs-m0.PauseTotalNs), m1.GCCPUFraction, m1.HeapAlloc/1024)
		}
	}
}

var _ = netip.AddrPort{}
