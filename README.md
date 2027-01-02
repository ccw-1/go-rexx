# go-rexx

`go-rexx` runs REXX source that lives in memory on z/OS TSO/E and exposes
REXX variables to Go. It seeds the address space with the TSO/E environment
service `IKJTSOEV`, so the in memory exec runs with the TSO host command
environment and can issue `ADDRESS TSO` commands.

The package targets z/OS only. It has no cgo dependency and uses the same
low level techniques as `go-recordio/v2`: SVC 8 module load, a 144 byte call
save area below the 2GB line, an `SAM31`/`BASR`/`SAM64` thunk, `MALLOC31`, and
`__a2e_l`/`__e2l_a` code page conversion.

## Why REXX from Go

REXX integrates directly with z/OS system services and host command environments. High-level languages cannot easily reach many of these interfaces without custom C or assembly wrappers.

Key integrations include:

* **SDSF**: `ADDRESS SDSF` reads the system log (`ISFLOG`), inspects active jobs and output queues (`ISFEXEC`), and issues operator console commands (`ISFSLASH`).
* **TSO/E**: `ADDRESS TSO` executes TSO/E commands, dynamic allocation, and utility programs directly in the current address space.
* **Subsystem interfaces**: Subsystem tools expose native REXX host command environments that return tabular data in stem variables.

`go-rexx` allows Go applications to drive these z/OS services through in-memory REXX execs. Go passes input variables into REXX and receives result strings and stem arrays back in Go memory.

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
The first `New` in a process must run before any other REXX environment
exists. Later calls, including one after `Close`, reuse that environment.
The call locks the calling goroutine to its OS thread until `Close`; call
`Close` from the same goroutine. Methods may run from any goroutine and are
serialized. Resources that belong to the calling task, such as data sets
allocated with `ADDRESS TSO ALLOCATE`, belong to the OS thread that ran the
call, so free them in the same exec or lock the thread yourself.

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
* `ResultSize`: size in bytes of the first result buffer. Zero selects 64 KB.
  The capture payload, which holds every captured variable and stem value plus
  a length prefix for each, travels in the result. When it does not fit,
  `Exec` fetches the complete result with `IRXRLT`, so any size works. Set
  `ResultSize` to the expected size to save the second call.

`Vars` and `Capture` use a generated REXX wrapper. See `DESIGN.md` for the
wrapper behavior and its `EXIT` limitation.

### Variable access through IRXEXCOM

`VarFetch`, `VarSet`, `VarDrop`, and `VarList` call `IRXEXCOM` directly with
32 byte `SHVBLOCK` requests. `IRXEXCOM` requires a REXX exec that is active
but currently enabled for variable access, for example an exec paused in an
external function or subroutine. Calling these methods after `IRXEXEC` returns
fails with RC -1; the variable pool is gone at that point. Calling them from
another OS thread during an exec also fails with RC -1.

**Limitation:** Go cannot read or write REXX variables while an exec runs. Set
variables before the exec with `RunOptions.Vars` and read them after it with
`Capture` and `CaptureStems`. A callback into Go during the exec would need a
loaded module, because the interpreter finds host command routines, external
functions, and exits by module name. The package cannot register an entry point
from the Go binary alone, so it does not provide one. `DESIGN.md` records the
probe results.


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


## System log example with SDSF

The following complete program reads the most recent lines of today's z/OS
system log through SDSF with no REXX `SAY`. It takes the number of lines as an
optional argument and reads 15 lines by default. The same code lives in
`cmd/syslog`.

```go
package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/ccw-1/go-rexx"
)

const (
	defaultLines = 15  // SYSLOG lines to read when no argument is given
	bytesPerLine = 260 // result buffer allowance per captured line
)

func main() {
	lines := defaultLines
	if len(os.Args) > 2 {
		log.Fatalf("usage: %s [lines]", os.Args[0])
	}
	if len(os.Args) == 2 {
		n, err := strconv.Atoi(os.Args[1])
		if err != nil || n < 1 {
			log.Fatalf("usage: %s [lines]; lines must be a positive number", os.Args[0])
		}
		lines = n
	}

	s, err := rexx.New(rexx.Options{Host: "TSO"})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	res, err := s.Exec(`/* REXX - Read the system log via SDSF */
rc = ISFCALLS('ON')
if rc <> 0 then RETURN rc
ADDRESS SDSF 'ISFLOG READ TYPE(SYSLOG) (WTOR)'
sdsfrc = rc
msg = ISFMSG
r = ISFCALLS('OFF')
RETURN sdsfrc
`, rexx.RunOptions{
		Vars: map[string]string{
			"ISFLINELIM":    strconv.Itoa(lines),
			"ISFSCROLLTYPE": "BOT",
		},
		Capture: []string{
			"MSG",
			"ISFFIRSTLINEDATE", "ISFFIRSTLINETIME",
			"ISFLASTLINEDATE", "ISFLASTLINETIME",
		},
		CaptureStems: []string{"ISFLINE", "ISFWTOR"},
		ResultSize:   16*1024 + lines*bytesPerLine,
	})
	if err != nil {
		log.Fatal(err)
	}
	entries := res.Stems["ISFLINE"]
	if len(entries) == 0 {
		fmt.Printf("SYSLOG: RC=%s ISFMSG=%q\n", res.Value, res.Vars["MSG"])
		return
	}
	fmt.Printf("SYSLOG: RC=%s lines=%d %s %s to %s %s\n",
		res.Value, len(entries),
		res.Vars["ISFFIRSTLINEDATE"], res.Vars["ISFFIRSTLINETIME"],
		res.Vars["ISFLASTLINEDATE"], res.Vars["ISFLASTLINETIME"])
	for i, line := range entries {
		fmt.Printf("%3d %s\n", i+1, strings.TrimRight(line, " "))
	}
	for i, wtor := range res.Stems["ISFWTOR"] {
		fmt.Printf("WTOR %3d %s\n", i+1, strings.TrimRight(wtor, " "))
	}
}
```

Build and run it on z/OS:

```sh
go build -o /tmp/syslog ./cmd/syslog
/tmp/syslog 40
```

The REXX source enables the host environment with `ISFCALLS('ON')`, runs
`ADDRESS SDSF 'ISFLOG READ TYPE(SYSLOG) (WTOR)'`, and returns the SDSF return
code. Go passes `ISFLINELIM` and `ISFSCROLLTYPE` through `RunOptions.Vars`.
`ISFSCROLLTYPE='BOT'` positions SDSF at the bottom of the log, so the
`ISFLINELIM` lines are the newest ones; the first and last line times in the
summary show the span. Without `ISFSCROLLTYPE`, SDSF starts at the top and
returns the first lines of today's log, which begin just after midnight. SDSF
returns the log records in the `ISFLINE` stem and
outstanding WTORs in the `ISFWTOR` stem. `Exec` captures both stems with
`CaptureStems`, captures `ISFMSG` and the first and last line metadata with
`Capture`, and Go prints the summary, the lines, and any WTORs.
`cmd/experiment` runs the same call with 15 lines.

The program never reads the whole log. The captured lines travel back to Go in
one result. On pok56 the log lines averaged about 110 bytes each, and the
first result buffer is 64 KB, so more than roughly 500 lines need a second
`IRXRLT` call. The program sets `ResultSize` from the line count, with 260 bytes
allowed per line, so it makes one call; on pok56 `1500` lines returned 31
minutes of log. Choose the line count for the amount of log you want to hold in
memory.

Use `ISFLOG`, not `ISFEXEC LOG`, for the log panels. `ISFEXEC LOG` returns
RC 8 and `ISFMSG` `NOT VALID WHEN REXX`. Other `ISFLOG` controls include
`ISFLOGSTARTDATE`, `ISFLOGSTARTTIME`, `ISFLOGSTOPDATE`, `ISFLOGSTOPTIME`,
and `ISFFIND` with `ISFSCROLLTYPE='FINDNEXT'`. `ISFLOG READ` can return
RC 4 with valid `ISFLINE` data, so check the stem and `ISFMSG` rather than
requiring RC 0.

Use `RETURN` rather than `EXIT` in a source that uses `Capture` or
`CaptureStems`, because the generated wrapper calls the user source as a
subroutine.


## Files

* `rexx.go`: public types and options.
* `rexx_zos.go`: `IKJTSOEV`, `IRXINIT`, `IRXEXEC`, `IRXEXCOM`, control blocks.
* `internal/zsys`: 31 bit load, call, allocation, and EBCDIC helpers.
* `cmd/experiment`: probe program used on pok56.
* `cmd/syslog`: prints the newest SYSLOG lines; takes the line count as an argument.
* `cmd/console`: issues a z/OS console command through SDSF and prints the response.
* `cmd/killharder`: terminates stubborn or ghosted z/OS UNIX processes via SDSF CANCEL/FORCE.
* `DESIGN.md`: full design and IBM documentation notes.
