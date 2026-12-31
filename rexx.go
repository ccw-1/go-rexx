// Package rexx runs in-memory REXX execs on z/OS TSO/E and exposes REXX
// variables to Go.
//
// A Session creates a TSO/E environment with IKJTSOEV in the current address
// space. That makes the TSO host command environment available inside the
// REXX exec (ADDRESS TSO). The REXX language is EBCDIC; this package converts
// Go strings at the API boundary and keeps all control blocks EBCDIC.
package rexx

import "fmt"

// Options controls Session initialization.
type Options struct {
	// Host is the initial host command environment placed in the INSTBLK
	// SUBCOM field. Empty selects "TSO".
	Host string

	// WorkArea is the optional IRXEXEC work area size in bytes. Zero lets
	// IRXEXEC obtain its own storage. When non-zero the size must be at
	// least 0x1800.
	WorkArea int
}

// Invocation selects how IRXEXEC invokes the exec (parameter 3 bits 0-2).
type Invocation int

const (
	// InvokeSubroutine sets bit 2. PARSE SOURCE reports SUBROUTINE and the
	// exec may return a result. It is the zero value for Exec because it
	// accepts arbitrary result strings.
	InvokeSubroutine Invocation = iota
	// InvokeFunction sets bit 1. PARSE SOURCE reports FUNCTION and the exec
	// must return a result.
	InvokeFunction
	// InvokeCommand sets bit 0. The exec must return a numeric result
	// (-2147483648 to 2147483647), like a TSO/E command.
	InvokeCommand
)

// RunOptions controls an Exec call.
type RunOptions struct {
	// Arg is the argument string passed to the exec.
	Arg string
	// Invoke selects the IRXEXEC invocation mode. The zero value is
	// InvokeSubroutine.
	Invoke Invocation
	// Vars sets simple REXX variables before the user source runs.
	Vars map[string]string
	// Capture lists simple REXX variables to read after the user source
	// completes. They are returned in Result.Vars.
	//
	// Capture uses a generated REXX wrapper around the user source. The
	// wrapper call behaves like a subroutine; RETURN works normally but EXIT
	// leaves the wrapper before Capture runs.
	Capture []string
	// CaptureStems lists REXX stems to read after the user source completes.
	// Give the stem name with or without the trailing period, for example
	// "ISFLINE" or "ISFLINE.". The wrapper reads the count from ISFLINE.0 and
	// the values from ISFLINE.1 through ISFLINE.n. Result.Stems holds the
	// values in index order.
	CaptureStems []string
	// ResultSize is the size in bytes of the first IRXEXEC result buffer (the
	// EVALBLOCK, 16 byte header included). Zero selects 65536. When the
	// result, including the capture payload, does not fit, the complete result
	// is fetched with IRXRLT, so ResultSize only saves that second call. The
	// size rounds up to a multiple of 8 and the buffer comes from storage
	// below the 2 GB line.
	ResultSize int
}

// Result is the outcome of a REXX exec invocation.
type Result struct {
	// RC is the IRXEXEC primary return code in register 15.
	RC int
	// Value is the EBCDIC result from RETURN/EXIT, converted to a Go string.
	Value string
	// HasValue is false when the exec did not return a result (EVLEN
	// X'80000000').
	HasValue bool
	// SyntaxError is non-zero when IRXEXEC reported a REXX syntax error
	// (20001-20099).
	SyntaxError int
	// Vars holds values captured by RunOptions.Capture.
	Vars map[string]string
	// Stems holds values captured by RunOptions.CaptureStems.
	Stems map[string][]string
}

// Error describes a z/OS REXX service failure.
type Error struct {
	Op     string
	RC     int
	Reason int
	Abend  int
	Msg    string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("rexx %s: RC=%d", e.Op, e.RC)
	if e.Reason != 0 {
		s += fmt.Sprintf(" reason=%d", e.Reason)
	}
	if e.Abend != 0 {
		s += fmt.Sprintf(" abend=%#x", e.Abend)
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}
