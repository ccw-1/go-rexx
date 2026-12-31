//go:build zos

package rexx

import (
	"runtime"
	"sync"
	"testing"
)

func TestSessionFromOtherThread(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		res, err := testSession.Run("/* REXX */\nreturn 7\n", "")
		if err == nil && res.Value != "7" {
			err = &Error{Op: "probe", Msg: "value " + res.Value}
		}
		done <- err
	}()
	if err := <-done; err != nil {
		t.Fatalf("Run from another locked thread: %v", err)
	}
}

func TestSessionConcurrentExec(t *testing.T) {
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				res, err := testSession.Exec("return x * 2\n", RunOptions{
					Vars: map[string]string{"X": "21"},
				})
				if err != nil {
					errs <- err
					return
				}
				if res.Value != "42" {
					errs <- &Error{Op: "probe", Msg: "value " + res.Value}
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Exec: %v", err)
	}
}

func TestSessionSecondNew(t *testing.T) {
	s2, err := New(Options{})
	if err != nil {
		t.Fatalf("second New while first is open: %v", err)
	}
	defer s2.Close()
	res, err := s2.Run("/* REXX */\nreturn 5\n", "")
	if err != nil || res.Value != "5" {
		t.Fatalf("second session Run = %+v, %v", res, err)
	}
}

func TestSessionCloseThenNew(t *testing.T) {
	s2, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s2.Close()
	s3, err := New(Options{})
	if err != nil {
		t.Fatalf("New after Close: %v", err)
	}
	defer s3.Close()
	res, err := s3.Run("/* REXX */\nreturn 6\n", "")
	if err != nil || res.Value != "6" {
		t.Fatalf("session after reopen Run = %+v, %v", res, err)
	}
}

func TestSessionUseAfterClose(t *testing.T) {
	s2, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s2.Close()
	if _, err := s2.Run("/* REXX */\nreturn 1\n", ""); err == nil {
		t.Fatal("Run after Close succeeded, want error")
	}
	if _, _, err := s2.VarFetch("X"); err == nil {
		t.Fatal("VarFetch after Close succeeded, want error")
	}
}

func TestShvError(t *testing.T) {
	for _, ret := range []byte{0x00, 0x01, 0x02, 0x04, 0x07} {
		if err := shvError("op", ret); err != nil {
			t.Errorf("shvError(%#x) = %v, want nil", ret, err)
		}
	}
	for _, ret := range []byte{0x08, 0x80, 0x09, 0x88} {
		if err := shvError("op", ret); err == nil {
			t.Errorf("shvError(%#x) = nil, want error", ret)
		}
	}
}

func TestExecCommandWithCapture(t *testing.T) {
	_, err := testSession.Exec("return 0\n", RunOptions{
		Invoke:  InvokeCommand,
		Capture: []string{"X"},
	})
	if err == nil {
		t.Fatal("InvokeCommand with Capture succeeded, want error")
	}
}

func TestExecExitSkipsCapture(t *testing.T) {
	res, err := testSession.Exec("exit 'abc'\n", RunOptions{Capture: []string{"X"}})
	if err == nil {
		t.Fatal("EXIT under capture succeeded, want error")
	}
	if res.Value != "abc" {
		t.Fatalf("Value = %q, want the EXIT value abc", res.Value)
	}
}

func TestExecCaptureSparseStem(t *testing.T) {
	src := "A.0 = 3\nA.1 = 'x'\nA.3 = 'z'\nreturn 'ok'\n"
	res, err := testSession.Exec(src, RunOptions{CaptureStems: []string{"A"}})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	got := res.Stems["A"]
	if len(got) != 3 || got[0] != "x" || got[1] != "" || got[2] != "z" {
		t.Fatalf("Stems[A] = %#v, want [x \"\" z]", got)
	}
}
