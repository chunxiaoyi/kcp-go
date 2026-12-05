package main

import (
	"io"
	"runtime/pprof"
)

func pprof_start(w io.Writer) { pprof.StartCPUProfile(w) }
func pprof_stop()             { pprof.StopCPUProfile() }
