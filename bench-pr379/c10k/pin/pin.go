// Package pin binds the whole calling process (every OS thread / LWP) to a
// fixed set of CPUs using the raw affinity system call.
package pin

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse turns "0,1" or "2-3" or "0,2-3" into a CPU list.
func Parse(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			a, err := strconv.Atoi(lo)
			if err != nil {
				return nil, err
			}
			b, err := strconv.Atoi(hi)
			if err != nil {
				return nil, err
			}
			for i := a; i <= b; i++ {
				out = append(out, i)
			}
			continue
		}
		v, err := strconv.Atoi(part)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty cpu list %q", s)
	}
	return out, nil
}

func mask(cpus []int, words int) []uint32 {
	m := make([]uint32, words)
	for _, c := range cpus {
		m[c/32] |= 1 << (uint(c) % 32)
	}
	return m
}

func maskString(m []uint32) string {
	var cpus []string
	for w, v := range m {
		for b := 0; b < 32; b++ {
			if v&(1<<uint(b)) != 0 {
				cpus = append(cpus, strconv.Itoa(w*32+b))
			}
		}
	}
	return strings.Join(cpus, ",")
}
