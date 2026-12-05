package pin

import (
	"fmt"
	"syscall"
	"unsafe"
)

// NetBSD: int _sched_setaffinity(pid_t pid, lwpid_t lid, size_t size, const cpuset_t *set)
// pid=0 means the calling process and lid=0 means every LWP of it
// (sys/kern/sys_sched.c iterates p_lwps). LWPs created later inherit the
// creating LWP's affinity in lwp_create(), so Go runtime threads started
// after this call are covered too. Callers still re-apply it after start-up
// and the run script verifies every LWP with schedctl(8).
const (
	sysSetAffinity = 348 // SYS__SCHED_SETAFFINITY
	sysGetAffinity = 349 // SYS__SCHED_GETAFFINITY
	sysLwpSelf     = 311 // SYS__LWP_SELF
)

func call(no uintptr, lid uintptr, m []uint32) error {
	_, _, e := syscall.RawSyscall6(no, 0, lid, uintptr(len(m)*4), uintptr(unsafe.Pointer(&m[0])), 0, 0)
	if e != 0 {
		return e
	}
	return nil
}

// Pin binds all LWPs of this process to cpus.
func Pin(cpus []int) error {
	// libc's cpuset_size() is 4*ceil(ncpu/32); the kernel accepts any size
	// up to its own kcpuset size, so try one word first, then 8 (256 CPUs).
	var err error
	for _, words := range []int{1, 8} {
		if err = call(sysSetAffinity, 0, mask(cpus, words)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("_sched_setaffinity: %w", err)
}

// Self returns the affinity of the calling LWP, for logging.
func Self() string {
	lid, _, _ := syscall.RawSyscall(sysLwpSelf, 0, 0, 0)
	m := make([]uint32, 8)
	for _, words := range []int{1, 8} {
		m = m[:words]
		for i := range m {
			m[i] = 0
		}
		if err := call(sysGetAffinity, lid, m); err == nil {
			s := maskString(m)
			if s == "" {
				s = "any"
			}
			return fmt.Sprintf("lwp%d:%s", lid, s)
		}
	}
	return "unknown"
}
