# go-rexx design

## Goal

Run REXX source held in Go memory as a TSO/E exec, with the TSO host command
environment active, and give Go access to REXX variables. All TSO/E REXX
service modules are AMODE 31 programs and all REXX data is EBCDIC.

## Build requirement

The package requires Go 1.27 or later on z/OS because the AMODE 31 call shim
and register handling rely on the Go 1.27 register ABI (REGABI). Go 1.26 does
not support REGABI. Set up a Go 1.27 or later z/OS environment with your
site's usual method before building or testing.

## IBM references

* z/OS TSO/E REXX Reference, `ikja300_v3r2.pdf`: chapters 8, 12, 14, 15, and
  the control block mapping tables for EXECBLK, INSTBLK, EVALBLOCK, ENVBLOCK,
  IRXEXTE, SHVBLOCK, and IRXPARMB.
* z/OS TSO/E Programming Services, `ikjb700_v3r2.pdf`: chapter 3, TSO/E
  Environment Service `IKJTSOEV`.
* z/OS TSO/E REXX User's Guide, `ikjc300_v3r2.pdf`: host command environments.
* MVS data area headers in `/usr/include/zos/irx*.h` on pok56, for example
  `irxinstb.h`, `irxevalb.h`, `irxexecb.h`, `irxexte.h`, and `irxshvb.h`.

The generated skeleton in `gemini_chat.log` does not match the IBM layout.
The real INSTBLK header is 128 bytes, `HDRLEN` is 128, offset 16 is a pointer
to the record vector, and the vector entries start at that separate address.
The implementation follows the IBM tables and the C headers.

## Execution environment and ADDRESS TSO

A USS Go process is not a TSO/E address space. The TSO host command
environment is available only to REXX execs that run in a TSO/E address space
or in a TSO/E environment created by `IKJTSOEV`.

`rexx.New` therefore calls `IKJTSOEV` before any REXX language processor
environment exists. On success `IKJTSOEV`:

* builds a TSO/E environment in background mode,
* establishes a REXX language processor environment integrated with TSO/E,
* opens SYSTSIN and SYSTSPRT, allocating DUMMY data sets when absent,
* returns the CPPL address in parameter 5.

Requirements from the IBM manual:

* Call `IKJTSOEV` in AMODE 31. `internal/zsys.call31` does the `SAM31` and
  `BASR` sequence.
* The caller TCB key must match the first non system jobstep TCB. A mismatch
  returns RC 40.
* The task shares subpool 78 with its jobstep task.
* Call `IKJTSOEV` before any REXX environment exists. An earlier REXX
  environment without the TSO host command environment prevents ADDRESS TSO
  support.

After `IKJTSOEV`, `New` calls `IRXINIT` with function `FINDENVB` to obtain the
REXX `ENVBLOCK` address. It reads the `IRXEXEC`, `IRXEXCOM`, and `IRXRLT` entry
points from the `IRXEXTE` vector that the `ENVBLOCK` points to (`ENVBLOCK` offset
28; vector offsets 20, 16, and 36) and keeps them for the life of the session.
Only `IKJTSOEV` and `IRXINIT` are loaded with SVC 8. The creating goroutine is
locked with `runtime.LockOSThread` until `Close`. A process-wide mutex
serializes every REXX call, because the services share one `ENVBLOCK` and each
session has one call save area. `IRXEXEC` itself works from any OS thread
(verified on pok56), but TSO/E resources such as `ALLOCATE` belong to the
thread that ran the call. The TSO/E environment lives until the task ends, so
the first `New` records the CPPL and `ENVBLOCK` and later sessions reuse them;
`IKJTSOEV` fails with RC 16 when called again.

## AMODE 31 boundary

Go runs in AMODE 64. TSO/E REXX entry points run in AMODE 31 and receive 31 bit
addresses in OS parameter lists. The implementation uses these rules:

* Allocate every control block, source record, argument, variable name, value
  buffer, and save area with `MALLOC31` or `MALLOC24`.
* Store 4 byte addresses in parameter lists, never 8 byte Go pointers.
* Use a 144 byte call save area. `STMH`/`LMH` preserve the high halves of
  registers R12 to R14 across the mode switch.
* Call with R15 set to the 31 bit entry point, R1 set to the parameter list,
  then `SAM31`, `BASR 14,15`, `SAM64`.
* Load all stack arguments from `FP` before changing R15 or R13. R15 is the Go
  stack pointer on s390x, so changing it early corrupts later argument loads.

`internal/zsys/zsys_zos.s` implements SVC 8, SVC 9, and the mode switch thunk.
The pattern follows `go-recordio/v2/utils/utils.s`.

## EBCDIC boundary

The REXX interpreter, all TSO/E REXX control blocks, and all REXX variables
are EBCDIC, IBM-1047. Go strings are ASCII. The package converts at the Go
boundary and never stores ASCII in a REXX buffer.

Converted items include:

* REXX source records passed through INSTBLK.
* Argument strings in the argument vector.
* `INSTBLK` acronym `IRXINSTB`, member name, DD name, SUBCOM `TSO`, and DSNAME.
* `SHVBLOCK` function codes (`S`, `F`, `D`, `N`, `P`) and variable names and
  values.
* `IRXEXCOM` parameter 1 string `IRXEXCOM`.
* The result returned in `EVALBLOCK`.
* MVS module names passed to SVC 8.

`internal/zsys.AtoE` and `EtoA` call `__a2e_l` and `__e2l_a`. They always copy
the Go bytes into a fresh slice first. Converting a string literal in place
can alias shared read only string data and corrupt later error messages.

TSO/E REXX is an MVS assembler implementation and does not depend on the LE
ASCII/EBCDIC execution mode. The package does not switch the LE thread mode
for `IRXEXEC` and `IRXEXCOM`. If a future callback is written in LE C, lock the
thread and call `ThreadEbcdicMode` around that C call, then restore ASCII mode.

## In memory exec: INSTBLK and IRXEXEC

`rexx_zos.go` builds the INSTBLK from the Go source string:

1. Split the source into REXX records on newlines and convert each record to
   EBCDIC in 31 bit storage.
2. Build a vector of 8 byte entries. Each entry has a 4 byte record address and
   a 4 byte record length.
3. Build a 128 byte header:
   * offset 0: `IRXINSTB` in EBCDIC.
   * offset 8: `HDRLEN` = 128.
   * offset 16: address of the record vector.
   * offset 20: `USEDLEN` = number of records times 8.
   * offset 24: 8 byte MEMBER, blank.
   * offset 32: 8 byte DDNAME, blank.
   * offset 40: 8 byte SUBCOM, `TSO` padded with blanks.
   * offset 52: DSNLEN = 0.
   * offset 112 and 116: extended name pointer and length = 0.
4. Build the IRXEXEC argument vector with address and length pairs followed by
   `X'FFFFFFFFFFFFFFFF'`.
5. Allocate an EVALBLOCK of `RunOptions.ResultSize` bytes, 65536 by default,
   rounded up to a multiple of 8. Store `EVSIZE` in doublewords (8192 for the
   default) and `EVLEN` as zero.

The IRXEXEC parameter list has 10 pointers. The high bit of the last pointer is
set to 1. Parameters are:

| Parameter | Value |
|---|---|
| 1 | EXECBLK = 0, because parameter 4 is used |
| 2 | argument vector |
| 3 | flags: bit 0 command, bit 1 function, bit 2 subroutine, bit 3 extended RC |
| 4 | INSTBLK |
| 5 | CPPL returned by `IKJTSOEV` |
| 6 | EVALBLOCK |
| 7 | optional work area address and length, or 0 |
| 8 | user field = 0 |
| 9 | ENVBLOCK from `IRXINIT FINDENVB` |
| 10 | return code fullword |

Bit 3 is always set. A syntax error then returns RC 20001 to 20099 in R15 and
in the EVALBLOCK, and the Go API reports it as an error with `SyntaxError`.

When `EVLEN` is `X'80000000'`, the exec returned no result. A non negative
`EVLEN` gives the length of the EBCDIC result in `EVDATA` at offset 16.
A negative `EVLEN` is the negative of the required size, and `IRXEXEC` keeps
the result. The code then allocates an EVALBLOCK of that size and calls
`IRXRLT` with function `GETRLT`. The `IRXRLT` parameters are the 8 byte function,
the EVALBLOCK address, an unused length, the `ENVBLOCK`, and a return code
fullword. `ResultSize` only avoids the second call.

## Variable access

TSO/E offers two layers.

### High level variable marshalling

`Exec` supports `RunOptions.Vars` and `RunOptions.Capture`. It wraps the user
source in a generated REXX exec:

* Input variables become EBCDIC REXX assignments with quoted literals.
* The user source becomes a subroutine called with `CALL __GORX_MAIN`.
  A user `RETURN` returns to the wrapper.
* The wrapper serializes the requested variables as length prefixed strings
  and returns that EBCDIC payload through the EVALBLOCK.
* Go parses the lengths, converts values to ASCII, and restores the user
  return value to `Result.Value`.

Limits: a user `EXIT` leaves the whole exec before capture, and `PROCEDURE`
inside the user code can hide variables from the wrapper. Simple variables only
are accepted by name validation.

This layer does not call `IRXEXCOM`. It is the working variable API for simple
embedding today.

### Direct IRXEXCOM

`Session.VarFetch`, `VarSet`, `VarDrop`, and `VarList` build a 32 byte
`SHVBLOCK` and call `IRXEXCOM` in AMODE 31 with six parameters:

| Parameter | Value |
|---|---|
| 1 | 8 byte EBCDIC `IRXEXCOM` |
| 2 | address of a zero fullword |
| 3 | same address as parameter 2 |
| 4 | SHVBLOCK address |
| 5 | ENVBLOCK address |
| 6 | return code fullword address |

`SHVBLOCK` layout in bytes: `SHVNEXT` 4, `SHVUSER` 4, `SHVCODE` 1, `SHVRET` 1,
reserved 2, `SHVBUFL` 4, `SHVNAMA` 4, `SHVNAML` 4, `SHVVALA` 4, `SHVVALL` 4.
The direct interface (`S`, `F`, `D`) uses uppercase names and no substitution.
Function `N` enumerates variables with `SHVLVAR` (`X'02'`) marking the end.
Fetch grows its buffer when `SHVTRUNC` (`X'04'`) is set.

The IBM rules say `IRXEXCOM` works only while a REXX exec is active but not
currently being processed, such as during a call to an external function or
subroutine. The pok56 experiment confirms this: calling `VarFetch` immediately
after `IRXEXEC` returns produces RC -1.

### Limitation: no variable access while an exec runs

Go cannot read or write REXX variables while an exec is running. Go sets
variables before `IRXEXEC` (`RunOptions.Vars`) and reads them after it
(`Capture`, `CaptureStems`). The direct methods `VarFetch`, `VarSet`,
`VarDrop`, and `VarList` have no moment at which they can run, so they are
useful only from code that runs inside the exec's own thread and task.

A callback bridge would need REXX to call into code that runs `IRXEXCOM` on the
exec's thread and waits for Go. Probes on pok56 on 2026-12-31 show that this
requires a loaded module, and that the package cannot provide one from the Go
binary alone:

* `IRXEXCOM` called from a second OS thread during an exec returns RC -1. The
  bridge must run on the exec's own thread.
* Machine code embedded in the Go binary runs when called directly, both from
  `Malloc31` storage and from Go assembly text. `IRXSUBCM ADD` accepts a host
  command environment that names a routine.
* The interpreter finds a host command routine, an external function, an exit
  or a parameters module by module name through the job pack area. `IDENTIFY`
  (SVC 41) can name an in memory entry point, but returns RC 12 unless the
  address lies inside a loaded module. Addresses in `Malloc31` storage and in
  Go text both fail, and `ADDRESS` to the registered environment returns -3.
* Patching the replaceable routine entries in the `IRXEXTE` vector has no
  effect. The interpreter does not call through the vector, and IBM documents
  that a TSO/E integrated environment cannot replace these routines.

A bridge therefore needs a load module in a data set that the system searches
(link list, `STEPLIB`, or a LOAD from a z/OS UNIX program object). That is a
deployment file beside the Go binary, which this package avoids. Use `Vars`,
`Capture`, `CaptureStems`, and `InvokeCommand` to exchange data with an exec.



### Capturing stems and SDSF

`RunOptions.CaptureStems` reads a whole REXX stem into `Result.Stems`. For a
requested stem such as `JNAME.`, the generated wrapper reads `JNAME.0`, loops
from 1 through that count, and appends `length:value` fields for each row.
`parseCapture` returns the values in index order.

The SDSF demo in `cmd/experiment` reads the system log:

* `ISFCALLS('ON')` adds the SDSF host command environment.
* Go sets `ISFLINELIM` and `ISFSCROLLTYPE='BOT'` through `RunOptions.Vars` to
  request the last 15 lines of today's log.
* `ADDRESS SDSF 'ISFLOG READ TYPE(SYSLOG) (WTOR)'` fills the `ISFLINE` stem
  with log records and the `ISFWTOR` stem with outstanding WTORs.
* `ISFCALLS('OFF')` removes the SDSF host command environment.
* The source uses `RETURN` instead of `EXIT`, so the wrapper still runs its
  capture code after the user subroutine returns.
* Go prints the first and last line timestamps, the captured lines, and any
  WTORs.

The REXX interface for the LOG and ULOG panels is the `ISFLOG` host command,
not `ISFEXEC LOG`. `ISFEXEC LOG` returns RC 8 and `ISFMSG`
`NOT VALID WHEN REXX`. The 2023 SDSF Guide and Reference chapter on REXX
documents `ISFLOG ALLOC` and `ISFLOG READ` with `TYPE(SYSLOG)` or
`TYPE(OPERLOG)`, plus `ISFLINELIM`, `ISFFIND`, `ISFSCROLLTYPE`,
`ISFLOGSTARTDATE`, `ISFLOGSTARTTIME`, `ISFLOGSTOPDATE`, and
`ISFLOGSTOPTIME`.

On pok56 the demo returns RC 4 with valid `ISFLINE` rows, so the example
treats data in the stems as success and prints `ISFMSG` when the stem is
empty. The same probe confirmed `ISFFIND='IEF'` with
`ISFSCROLLTYPE='FINDNEXT'` starts the returned data at a matching record,
and the `(WTOR)` option fills `ISFWTOR`.

## Capturing SAY output

TSO/E background REXX writes `SAY` lines to `SYSTSPRT`. `IKJTSOEV` opens
`SYSTSPRT` as `DUMMY` when the Go process has no allocation for it. Allocating
`SYSTSPRT` to a z/OS UNIX path before `IKJTSOEV` makes the DD exist, but
TSO/E keeps the file open and buffered. A Go read immediately after `IRXEXEC`
sees zero bytes, and `FREE` fails because TSO/E holds the allocation.

`OUTTRAP` gives a working capture path. The manual states that `OUTTRAP` cannot
trap `SAY` output from the exec that calls it, but it traps `SAY` output from
an exec that it invokes as a command or subroutine. The `cmd/experiment`
example uses this rule:

1. Go embeds the user REXX lines as stem variables in an in-memory wrapper.
2. The wrapper allocates a temporary sequential data set and writes the user
   lines with `EXECIO * DISKW`.
3. The wrapper enables `OUTTRAP('TRAP.')`, invokes the second exec with
   `ADDRESS TSO "EXEC ..."`, and records its RC.
4. The wrapper turns `OUTTRAP` off, frees the temporary data set, and returns.
5. `Exec` `Capture` reads `TRAP.0` and each `TRAP.n` line back to Go.

On pok56 this captured `TRAP.0=2`, `TRAP.1=hello from captured SAY`,
`TRAP.2=second captured line`, and the invoked exec RC 5. The temporary data
set name in the example uses `USER.GORXSAY.T<pid mod 100000>` and is deleted
before and after the run. A production helper can choose a unique temporary
name and clean up on error.

The wrapper `Capture` encoder also handles unset variables as `-1:` fields.
That was needed for stems where only `TRAP.0`, `TRAP.1`, and `TRAP.2` exist.

## Verification on pok56

The probe in `cmd/experiment` verified these points on 2026-12-27:

* `IKJTSOEV` loads and returns RC 0 with its CPPL.
* `IRXEXEC` runs in memory REXX with SUBCOM `TSO` and returns the numeric
  result 42 from `RETURN`.
* An exec that runs `ADDRESS TSO "ALLOC ..."` and `FREE` returns RC 0.
* `Exec` with `Vars` and `Capture` sets `X`, returns `Y`, and captures `Y=42`.
* Subroutine mode returns an arbitrary string result.
* `VarFetch` after `IRXEXEC` returns RC -1, as the IBM manual predicts.
