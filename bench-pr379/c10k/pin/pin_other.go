//go:build !linux && !netbsd

package pin

// macOS (and anything else here) has no hard CPU affinity: XNU's
// THREAD_AFFINITY_POLICY is a per-thread hint, and Apple Silicon ignores it.
// Pin is a no-op; the layout is expressed only through GOMAXPROCS.
func Pin(cpus []int) error { return nil }

// Self reports that the process is not pinned.
func Self() string { return "unpinned" }
