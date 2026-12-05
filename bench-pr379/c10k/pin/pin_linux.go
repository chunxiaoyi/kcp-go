package pin

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// Linux (used only to develop the tool locally): sched_setaffinity works
// per thread, so walk /proc/self/task. New threads inherit the mask.
func set(tid int, m []uint32) error {
	_, _, e := syscall.RawSyscall(syscall.SYS_SCHED_SETAFFINITY, uintptr(tid), uintptr(len(m)*4), uintptr(unsafe.Pointer(&m[0])))
	if e != 0 {
		return e
	}
	return nil
}

func Pin(cpus []int) error {
	m := mask(cpus, 32)
	ents, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return err
	}
	for _, e := range ents {
		tid, _ := strconv.Atoi(e.Name())
		if err := set(tid, m); err != nil {
			return fmt.Errorf("tid %d: %w", tid, err)
		}
	}
	return nil
}

func Self() string {
	m := make([]uint32, 32)
	_, _, e := syscall.RawSyscall(syscall.SYS_SCHED_GETAFFINITY, 0, uintptr(len(m)*4), uintptr(unsafe.Pointer(&m[0])))
	if e != 0 {
		return "unknown"
	}
	return "tid:" + maskString(m)
}
