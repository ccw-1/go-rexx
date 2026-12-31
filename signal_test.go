//go:build zos

package rexx

import (
	"io"
	"runtime/pprof"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestSignalsDuringExec sends SIGURG (async preemption) and SIGPROF (profiling)
// to the process while a long exec runs on the AMODE 31 side with g replaced.
func TestSignalsDuringExec(t *testing.T) {
	src := "/* REXX */\n" +
		"t = time('R')\n" +
		"do while time('E') < 3\n" +
		"end\n" +
		"return 7\n"
	if err := pprof.StartCPUProfile(io.Discard); err == nil {
		defer pprof.StopCPUProfile()
	}
	var stop atomic.Bool
	var sent atomic.Int64
	go func() {
		pid := syscall.Getpid()
		for !stop.Load() {
			syscall.Kill(pid, syscall.SIGURG)
			syscall.Kill(pid, syscall.SIGPROF)
			sent.Add(2)
			time.Sleep(3 * time.Millisecond)
		}
	}()
	res, err := testSession.Run(src, "")
	stop.Store(true)
	if err != nil || res.Value != "7" {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	t.Logf("exec survived %d signals", sent.Load())
}
