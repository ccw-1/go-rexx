//go:build zos

package rexx

import (
	"runtime"
	"testing"
	"time"
)

// TestGCNotBlockedByLongExec runs a long REXX exec on one goroutine and forces
// GC from another. call31 enters the syscall state, so GC must not wait for
// the exec.
func TestGCNotBlockedByLongExec(t *testing.T) {
	src := "/* REXX */\n" +
		"t = time('R')\n" +
		"do while time('E') < 4\n" +
		"end\n" +
		"return 0\n"
	done := make(chan time.Duration, 1)
	go func() {
		st := time.Now()
		if _, err := testSession.Run(src, ""); err != nil {
			t.Errorf("Run: %v", err)
		}
		done <- time.Since(st)
	}()
	time.Sleep(500 * time.Millisecond)
	st := time.Now()
	runtime.GC()
	gcDur := time.Since(st)
	execDur := <-done
	t.Logf("exec took %v, runtime.GC() took %v", execDur, gcDur)
	if gcDur > execDur/2 {
		t.Fatalf("runtime.GC() took %v during a %v exec; GC waits for REXX", gcDur, execDur)
	}
}
