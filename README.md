# go-rexx

`go-rexx` runs REXX source that lives in memory on z/OS TSO/E and exposes
REXX variables to Go. It seeds the address space with the TSO/E environment
service `IKJTSOEV`, so the in memory exec runs with the TSO host command
environment and can issue `ADDRESS TSO` commands.

The package targets z/OS only. It has no cgo dependency and uses the same
low level techniques as `go-recordio/v2`: SVC 8 module load, a 144 byte call
save area below the 2GB line, an `SAM31`/`BASR`/`SAM64` thunk, `MALLOC31`, and
`__a2e_l`/`__e2l_a` code page conversion.

## Requirements

Go 1.27 or later on z/OS. The AMODE 31 call shim and the register handling
rely on the Go 1.27 register ABI (REGABI). Go 1.26 does not support REGABI.

Set up a z/OS Go 1.27 or later environment with your site's usual method before
building or testing.

## Quick start

```go
package main

import (
	"fmt"
	"log"

	"github.com/ccw-1/go-rexx"
)

func main() {
	s, err := rexx.New(rexx.Options{Host: "TSO"})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	res, err := s.Run("/* REXX */\nreturn 6 * 7\n", "")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Value) // 42

	res, err = s.Exec("y = x * 2\nreturn y\n", rexx.RunOptions{
		Vars:    map[string]string{"X": "21"},
		Capture: []string{"Y"},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Value, res.Vars["Y"]) // 42 42

	res, err = s.Run("address tso \"alloc f(gorxdd) dummy\"\nr = rc\naddress tso \"free f(gorxdd)\"\nreturn r\n", "")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("ALLOCATE RC", res.Value)
}
```

Set up a Go 1.27 or later z/OS environment, then build and run:

```sh
cd ~/go-rexx
go build -o /tmp/rexx-demo ./cmd/experiment
/tmp/rexx-demo
```

## API

### `New(opts Options) (*Session, error)`

Creates the TSO/E and REXX language processor environment with `IKJTSOEV`.
Call `New` once per address space, before any other REXX environment exists.
The call locks the calling goroutine to its OS thread; use the returned
`Session` from that goroutine until `Close`.

### `(*Session) Run(source, arg string) (Result, error)`

Runs in memory REXX source in TSO command mode (IRXEXEC flag bit 0). A command
exec must return a numeric result. Use `Exec` for arbitrary string results.

### `(*Session) Exec(source string, opts RunOptions) (Result, error)`

Runs in memory REXX source with:

* `Invoke`: `InvokeSubroutine` (default), `InvokeFunction`, or `InvokeCommand`.
* `Vars`: Go map of initial REXX variables.
* `Capture`: list of REXX variables copied back into `Result.Vars`.
* `CaptureStems`: list of REXX stems copied back into `Result.Stems`. The
  wrapper reads `stem.0` as the count and `stem.1` through `stem.n` as values.

`Vars` and `Capture` use a generated REXX wrapper. See `DESIGN.md` for the
wrapper behavior and its `EXIT` limitation.

### Variable access through IRXEXCOM

`VarFetch`, `VarSet`, `VarDrop`, and `VarList` call `IRXEXCOM` directly with
32 byte `SHVBLOCK` requests. `IRXEXCOM` requires a REXX exec that is active
but currently enabled for variable access, for example an exec paused in an
external function or subroutine. Calling these methods after `IRXEXEC` returns
fails with RC -1; the variable pool is gone at that point. `DESIGN.md`
describes the callback bridge planned for this API.


## Capturing `SAY` output

In the TSO/E background environment, `SAY` writes to `SYSTSPRT`, which
`IKJTSOEV` allocates as `DUMMY` when the Go process has no `SYSTSPRT`.
The TSO/E REXX `OUTTRAP` function cannot trap `SAY` output from the exec that
enables it, but it does trap `SAY` output from an exec that it invokes.
`cmd/experiment` demonstrates this pattern: the Go side writes a small second
REXX exec into a temporary sequential data set, runs it under `OUTTRAP` with
`ADDRESS TSO "EXEC ..."`, and reads the trapped lines (`TRAP.0`, `TRAP.1`, and
so on) back through `Exec` `Capture`.

Run the example on pok56 to see the captured lines:

```sh
/tmp/go-rexx-experiment
```

The example prints `SAY capture: exec RC=5 trapped=2` followed by the two
trapped lines.

## Versioning

`go-rexx` follows Semantic Versioning. `rexx.Version` holds the version string,
and each release has a Git tag `vX.Y.Z`. See `CHANGELOG.md`.


## SDSF example

`cmd/experiment` also runs an SDSF active job query with no REXX `SAY`. The
REXX source enables the host environment with `ISFCALLS('ON')`, runs
`ADDRESS SDSF 'ISFEXEC DA'`, and returns the row count. `Exec` captures the
`JNAME`, `JOBID`, `OWNERID`, and `CPUPR` stems into `Result.Stems`, and Go
prints the table. Use `RETURN` rather than `EXIT` in a source that uses
`Capture` or `CaptureStems`, because the generated wrapper calls the user
source as a subroutine.

`CPUPR` is the DA panel variable for the CPU% column. `CPU%` is a panel title
and is not a valid REXX variable name.


## Files

* `rexx.go`: public types and options.
* `rexx_zos.go`: `IKJTSOEV`, `IRXINIT`, `IRXEXEC`, `IRXEXCOM`, control blocks.
* `internal/zsys`: 31 bit load, call, allocation, and EBCDIC helpers.
* `cmd/experiment`: probe program used on pok56.
* `DESIGN.md`: full design and IBM documentation notes.
