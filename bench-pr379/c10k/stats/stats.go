// Package stats holds the process-level counters both programs report.
package stats

import (
	"fmt"
	"runtime"
	"runtime/metrics"
	"sync/atomic"
	"syscall"
	"time"
)

type Snap struct {
	T          time.Time
	UserUs     int64
	SysUs      int64
	MaxRSSKB   int64
	Mallocs    uint64
	AllocBytes uint64
	GCCycles   uint64
	GCPauseS   float64
	GCCPUS     float64
	TotalCPUS  float64
}

func Take() Snap {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s := []metrics.Sample{
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/sched/pauses/total/gc:seconds"},
	}
	metrics.Read(s)
	var pause float64
	h := s[3].Value.Float64Histogram()
	for i, c := range h.Counts {
		lo, hi := h.Buckets[i], h.Buckets[i+1]
		mid := hi
		if lo > 0 && hi < 1e300 {
			mid = (lo + hi) / 2
		} else if lo > 0 {
			mid = lo
		}
		pause += float64(c) * mid
	}
	return Snap{
		T:          time.Now(),
		UserUs:     int64(ru.Utime.Sec)*1e6 + int64(ru.Utime.Usec),
		SysUs:      int64(ru.Stime.Sec)*1e6 + int64(ru.Stime.Usec),
		MaxRSSKB:   maxrssKB(ru.Maxrss), // KB on NetBSD and Linux, bytes on Darwin
		Mallocs:    ms.Mallocs,
		AllocBytes: ms.TotalAlloc,
		GCCycles:   s[2].Value.Uint64(),
		GCPauseS:   pause,
		GCCPUS:     s[0].Value.Float64(),
		TotalCPUS:  s[1].Value.Float64(),
	}
}

// HeapPeak samples HeapInuse every 50ms; Reset starts a new window.
type HeapPeak struct{ peak atomic.Uint64 }

func (h *HeapPeak) Run() {
	var ms runtime.MemStats
	for {
		runtime.ReadMemStats(&ms)
		for {
			p := h.peak.Load()
			if ms.HeapInuse <= p || h.peak.CompareAndSwap(p, ms.HeapInuse) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
func (h *HeapPeak) Reset()          { h.peak.Store(0) }
func (h *HeapPeak) PeakKB() uint64 { return h.peak.Load() >> 10 }

// Delta formats the common fields between two snapshots, normalised per
// packet by pkts.
func Delta(a, b Snap, pkts uint64) string {
	secs := b.T.Sub(a.T).Seconds()
	cpu := float64((b.UserUs - a.UserUs) + (b.SysUs - a.SysUs))
	per := func(v float64) float64 {
		if pkts == 0 {
			return 0
		}
		return v / float64(pkts)
	}
	gccpu := 0.0
	if d := b.TotalCPUS - a.TotalCPUS; d > 0 {
		gccpu = (b.GCCPUS - a.GCCPUS) / d
	}
	return fmt.Sprintf("secs=%.2f cpu_us_per_pkt=%.3f cpu_util=%.3f user_us=%d sys_us=%d mallocs_per_pkt=%.4f bytes_per_pkt=%.2f alloc_MBps=%.3f gc_cycles=%d gc_per_s=%.3f gc_pause_ms=%.3f gc_cpu_frac=%.4f maxrss_KB=%d",
		secs, per(cpu), cpu/1e6/secs, b.UserUs-a.UserUs, b.SysUs-a.SysUs,
		per(float64(b.Mallocs-a.Mallocs)), per(float64(b.AllocBytes-a.AllocBytes)),
		float64(b.AllocBytes-a.AllocBytes)/secs/1e6,
		b.GCCycles-a.GCCycles, float64(b.GCCycles-a.GCCycles)/secs,
		(b.GCPauseS-a.GCPauseS)*1e3, gccpu, b.MaxRSSKB)
}

func maxrssKB(v int64) int64 {
	if runtime.GOOS == "darwin" {
		return v / 1024
	}
	return v
}
