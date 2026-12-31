//go:build zos

package rexx

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

var testSession *Session

func TestMain(m *testing.M) {
	s, err := New(Options{Host: "TSO"})
	if err != nil {
		println("New failed:", err.Error())
		os.Exit(1)
	}
	testSession = s
	code := m.Run()
	s.Close()
	os.Exit(code)
}

func TestRunArithmetic(t *testing.T) {
	res, err := testSession.Run("/* REXX */\nx = 6 * 7\nreturn x\n", "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Value != "42" || !res.HasValue {
		t.Fatalf("Result = %+v, want value 42", res)
	}
}

func TestAddressTSO(t *testing.T) {
	src := "/* REXX */\n" +
		"address tso \"alloc f(gorxdd) dummy\"\n" +
		"r = rc\n" +
		"address tso \"free f(gorxdd)\"\n" +
		"return r\n"
	res, err := testSession.Run(src, "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Value != "0" {
		t.Fatalf("ALLOCATE RC = %q, want 0", res.Value)
	}
}

func TestExecVarsCapture(t *testing.T) {
	res, err := testSession.Exec("y = x * 2\nreturn y\n", RunOptions{
		Vars:    map[string]string{"X": "21"},
		Capture: []string{"Y"},
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Value != "42" { // 21 * 2
		t.Fatalf("Value = %q, want 42", res.Value)
	}
	if res.Vars["Y"] != "42" {
		t.Fatalf("Vars[Y] = %q, want 42", res.Vars["Y"])
	}
}

func TestExecStringResult(t *testing.T) {
	res, err := testSession.Exec("return 'hello string'\n", RunOptions{})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Value != "hello string" || !res.HasValue {
		t.Fatalf("Result = %+v, want hello string", res)
	}
}

func TestVarAccessNeedsActiveExec(t *testing.T) {
	_, _, err := testSession.VarFetch("X")
	if err == nil {
		t.Fatal("VarFetch after IRXEXEC succeeded, want RC -1")
	}
}

func TestExecCaptureUnset(t *testing.T) {
	res, err := testSession.Exec("return 'ok'\n", RunOptions{Capture: []string{"NO_SUCH_VAR"}})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if _, ok := res.Vars["NO_SUCH_VAR"]; ok {
		t.Fatalf("unset variable was captured: %v", res.Vars)
	}
}

func TestExecCaptureStem(t *testing.T) {
	src := "A.0 = 2\nA.1 = 'one'\nA.2 = 'two'\nreturn 'ok'\n"
	res, err := testSession.Exec(src, RunOptions{CaptureStems: []string{"A"}})
	if err != nil {
		t.Fatalf("Exec stem: %v", err)
	}
	got := res.Stems["A"]
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("Stems[A] = %#v, want [one two]", got)
	}
}

func TestRunBlankLine(t *testing.T) {
	res, err := testSession.Run("/* REXX */\n\nx = 1\n\nreturn x\n", "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Value != "1" {
		t.Fatalf("Value = %q, want 1", res.Value)
	}
}

func TestExecArgWithoutWrapper(t *testing.T) {
	res, err := testSession.Exec("parse arg a\nreturn a\n", RunOptions{Arg: "hi"})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Value != "hi" {
		t.Fatalf("Value = %q, want hi", res.Value)
	}
}

func TestExecArgWithWrapper(t *testing.T) {
	res, err := testSession.Exec("parse arg a\nreturn a\n", RunOptions{
		Arg:     "hi",
		Vars:    map[string]string{"X": "1"},
		Capture: []string{"A"},
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Value != "hi" || res.Vars["A"] != "hi" {
		t.Fatalf("Value = %q Vars = %v, want hi", res.Value, res.Vars)
	}
}

func TestExecVarWithNewline(t *testing.T) {
	res, err := testSession.Exec("return length(v)\n", RunOptions{
		Vars: map[string]string{"V": "ab\ncd"},
	})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.Value != "5" {
		t.Fatalf("length(V) = %q, want 5", res.Value)
	}
}

func TestExecInvalidVarName(t *testing.T) {
	_, err := testSession.Exec("return 1\n", RunOptions{
		Vars: map[string]string{"BAD NAME": "x"},
	})
	if err == nil {
		t.Fatal("Exec accepted an invalid variable name, want error")
	}
}

func TestRunSyntaxError(t *testing.T) {
	res, err := testSession.Run("/* REXX */\nx = (\nreturn x\n", "")
	if err == nil || res.SyntaxError == 0 {
		t.Fatalf("res = %+v err = %v, want syntax error", res, err)
	}
}

// A result larger than the default EVALBLOCK comes back through IRXRLT.
func TestExecResultLargerThanBuffer(t *testing.T) {
	for _, n := range []int{65520, 65521, 100000, 3 << 20} {
		res, err := testSession.Exec(fmt.Sprintf("return copies('x', %d)\n", n), RunOptions{})
		if err != nil {
			t.Fatalf("n=%d: Exec: %v", n, err)
		}
		if len(res.Value) != n || strings.Trim(res.Value, "x") != "" {
			t.Fatalf("n=%d: len(Value) = %d", n, len(res.Value))
		}
	}
}

// The session still works after IRXRLT fetched a result.
func TestExecAfterLargeResult(t *testing.T) {
	if _, err := testSession.Exec("return copies('x', 100000)\n", RunOptions{}); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	res, err := testSession.Exec("return 6*7\n", RunOptions{})
	if err != nil || res.Value != "42" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
}

func TestExecResultSize(t *testing.T) {
	res, err := testSession.Exec("return copies('x', 100000)\n", RunOptions{ResultSize: 200000})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if len(res.Value) != 100000 {
		t.Fatalf("len(Value) = %d, want 100000", len(res.Value))
	}
}

func TestExecResultSizeStem(t *testing.T) {
	src := "do i = 1 to 2000\n  a.i = right(i, 100, '.')\nend\na.0 = 2000\nreturn 'ok'\n"
	res, err := testSession.Exec(src, RunOptions{CaptureStems: []string{"A"}})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	got := res.Stems["A"]
	if len(got) != 2000 || len(got[0]) != 100 || strings.TrimLeft(got[1999], ".") != "2000" {
		t.Fatalf("stem has %d lines, first %q", len(got), got[0])
	}
}

func TestExecInvalidResultSize(t *testing.T) {
	if _, err := testSession.Exec("return 1\n", RunOptions{ResultSize: -1}); err == nil {
		t.Fatal("Exec accepted ResultSize -1, want error")
	}
}
