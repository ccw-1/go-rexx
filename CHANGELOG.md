# Changelog

This file follows [Keep a Changelog](https://keepachangelog.com/) and [Semantic Versioning](https://semver.org/).

## Unreleased

### Changed

- README and `DESIGN.md` state that Go cannot access REXX variables while an
  exec runs, and record why a callback bridge needs a loaded module.

## 0.2.7

### Added

- `cmd/syslog` prints the newest SYSLOG lines through SDSF and takes the line
  count as an argument. The README SDSF example is now this complete program.

### Changed

- A result larger than the `IRXEXEC` result buffer no longer fails. `Exec` and
  `Run` fetch the complete result with `IRXRLT` `GETRLT`, so large captured
  stems and long return values work without a `ResultSize`. `ResultSize` now
  only saves the second call.
- `New` reads the `IRXEXEC`, `IRXEXCOM`, and `IRXRLT` entry points from the
  `IRXEXTE` vector of the `ENVBLOCK` instead of loading `IRXEXEC` and
  `IRXEXCOM` with SVC 8.

## 0.2.6

### Added

- `RunOptions.ResultSize` sets the size of the IRXEXEC result buffer. Zero keeps
  the 65536 byte default. Large captured stems, such as a long SYSLOG read,
  need a larger buffer.

### Changed

- The error for a result that does not fit now names `RunOptions.ResultSize`
  and the size to use.
- `cmd/experiment` and the README SDSF example read `logLines` lines and size
  `ResultSize` from it. The README documents that the example reads only the
  newest `logLines` lines, never the whole log.

## 0.2.5

### Fixed

- Concurrent `Run` and `Exec` calls no longer crash with SIGSEGV. A
  process-wide mutex serializes every REXX service call. Methods may run from
  any goroutine; the documentation no longer requires the creating goroutine.
- `New` after `Close`, or a second `New` while a session is open, no longer
  fails with `IKJTSOEV` RC 16. The first `New` records the TSO/E environment
  and later sessions reuse it.
- A method called after `Close` returns an error instead of calling a freed
  module.
- `VarFetch`, `VarSet`, `VarDrop`, and `VarList` return an error when the
  SHVBLOCK reports an invalid name (SHVBADN) or function code (SHVBADF).
  `VarList` returns an error instead of truncating a name or value.
- `Exec` rejects `InvokeCommand` combined with `Vars`, `Capture`, or
  `CaptureStems`, because the wrapper returns a non-numeric string.
- The error for a source that ends with `EXIT` under capture says so and keeps
  the EXIT value in `Result.Value`.
- A sparse stem returns an empty string for an unset element instead of the
  stem name.

## 0.2.4

### Fixed

- A long REXX call no longer blocks garbage collection. `internal/zsys.call31`
  now runs the AMODE 31 call between `runtime.entersyscall` and
  `runtime.exitsyscall`, so the scheduler treats the thread as in a system
  call. Before, `runtime.GC()` waited for the whole exec (3.5 s during a 4 s
  exec on pok56) and stalled every goroutine that needs a stop-the-world
  phase. It now takes a few milliseconds. `TestGCNotBlockedByLongExec` covers
  it.

## 0.2.3

### Fixed

- `Exec` passes `RunOptions.Arg` to the user source when `Vars`, `Capture`, or
  `CaptureStems` is set. The generated wrapper dropped the argument before.
- Source with a blank line no longer fails with "cannot allocate source
  record". A zero length record now allocates one byte.
- `Vars` values that contain newlines or other control bytes keep their
  bytes. They no longer split the source record, and NUL bytes are no longer
  dropped.
- `Exec` returns an `Error` for an invalid name in `Vars`, `Capture`, or
  `CaptureStems` instead of skipping it.
- The non z/OS stub defines `Session.Exec`, so code that calls `Exec` builds
  on every platform.
- `go vet` passes on z/OS. `internal/zsys` converts C runtime addresses to
  pointers through one helper instead of three direct `uintptr` conversions.

## 0.2.2

### Changed

- `cmd/experiment` now reads the z/OS system log through the SDSF `ISFLOG`
  host command with `ADDRESS SDSF 'ISFLOG READ TYPE(SYSLOG) (WTOR)'`. It
  passes `ISFLINELIM` and `ISFSCROLLTYPE` from Go, captures the `ISFLINE`
  and `ISFWTOR` stems, and prints the log lines and WTORs from Go.
- The README system log example documents that `ISFEXEC LOG` is not valid in
  REXX and that `ISFLOG` is the log panel interface.

## 0.2.1

### Fixed

- The AMODE 31 call thunk (`internal/zsys.call31`) now saves and restores the
  Go `g`, `R14`, and `R15` state in the per-call DSA instead of package-global
  save variables. This removes the shared mutable state and preserves
  sequential and per-session isolation.

## 0.2.0

### Added

- `RunOptions.CaptureStems` captures REXX stems such as `JNAME.` into
  `Result.Stems`. The wrapper reads `stem.0` for the count and `stem.1` through
  `stem.n` for the values.
- `cmd/experiment` runs the SDSF active job query with `ISFCALLS('ON')`,
  `ADDRESS SDSF 'ISFEXEC DA'`, and `CaptureStems` for `JNAME`, `JOBID`,
  `OWNERID`, and `CPUPR`, then prints the rows from Go with no REXX `SAY`.

### Changed

- The example uses the SDSF `DA` column variable `CPUPR` for the CPU% column.
  `CPU%` is a panel title, not a valid REXX variable name.

## 0.1.0

First release.

### Added

- `rexx.New` creates a TSO/E environment with `IKJTSOEV`, locates the REXX
  environment with `IRXINIT FINDENVB`, and loads `IRXEXEC` and `IRXEXCOM`.
- `Session.Run` executes in-memory REXX in TSO command mode with an EBCDIC
  `INSTBLK`, `EVALBLOCK` result handling, and `SUBCOM TSO`.
- `Session.Exec` supports subroutine, function, and command invocation,
  initial variables with `RunOptions.Vars`, and captured variables with
  `RunOptions.Capture`.
- `VarFetch`, `VarSet`, `VarDrop`, and `VarList` wrap `IRXEXCOM` `SHVBLOCK`
  requests for callbacks where a REXX exec is active and enabled for variable
  access.
- `internal/zsys` provides SVC 8/9 module loading, below-the-bar allocation,
  EBCDIC conversion, and the AMODE 31 call thunk with full 64-bit register save
  and restore.
- `cmd/experiment` demonstrates in-memory execution, `ADDRESS TSO`, variables,
  and `SAY` capture through `OUTTRAP` around a temporary second REXX exec.
- Requires Go 1.27 or later on z/OS for the register ABI (REGABI).

### Known limits

- `VarFetch`, `VarSet`, `VarDrop`, and `VarList` require an active REXX exec
  that is enabled for variable access. Calling them after `IRXEXEC` returns
  fails with RC -1.
- `RunOptions.Capture` uses a generated REXX wrapper. A user `EXIT` skips
  capture, and `PROCEDURE` inside user code can hide variables from the
  wrapper.
- Results larger than the 65536 byte `EVALBLOCK` return an error until the
  `IRXRLT` path is added.
- One `Session` per address space.
