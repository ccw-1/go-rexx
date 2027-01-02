// Command killharder terminates stubborn or ghosted z/OS UNIX processes (such
// as orphaned processes adopted by PID 1 that ignore SIGKILL) by issuing MVS
// CANCEL and FORCE commands through SDSF.
//
// Usage: killharder [-v] [-no-force] [-dry-run] <pid> [pid...]
//
// Arguments:
//
//	<pid>...     One or more z/OS UNIX process IDs to terminate.
//
// Options:
//
//	-v, -verbose Print full SDSF console messages and ULOG output.
//	-no-force    Issue only CANCEL, omitting the subsequent FORCE command.
//	-n, -dry-run Show target process details and commands without issuing them.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ccw-1/go-rexx"
)

type processInfo struct {
	PID     int
	PPID    string
	JobName string
	ASID    string
	Owner   string
	Status  string
	Command string
}

type killResult struct {
	Proc      processInfo
	CancelRC  string
	CancelMsg string
	ForceRC   string
	ForceMsg  string
	ISFMsg    string
	ULog      []string
	Msg2      []string
	Err       error
}

func main() {
	var verbose bool
	var noForce bool
	var dryRun bool

	flag.BoolVar(&verbose, "v", false, "print detailed SDSF console output")
	flag.BoolVar(&verbose, "verbose", false, "print detailed SDSF console output")
	flag.BoolVar(&noForce, "no-force", false, "issue only CANCEL, skipping FORCE")
	flag.BoolVar(&dryRun, "n", false, "dry run: inspect target processes without cancelling")
	flag.BoolVar(&dryRun, "dry-run", false, "dry run: inspect target processes without cancelling")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [options] <pid> [pid...]\n\n", os.Args[0])
		fmt.Fprintln(os.Stderr, "Terminates unkillable or ghosted z/OS UNIX processes via SDSF MVS CANCEL/FORCE.")
		fmt.Fprintln(os.Stderr, "\nOptions:")
		flag.PrintDefaults()
	}
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(1)
	}

	targetPIDs := make([]int, 0, len(args))
	for _, arg := range args {
		pid, err := strconv.Atoi(arg)
		if err != nil || pid <= 0 {
			fmt.Fprintf(os.Stderr, "error: %q is not a valid positive PID\n", arg)
			os.Exit(1)
		}
		targetPIDs = append(targetPIDs, pid)
	}

	s, err := rexx.New(rexx.Options{Host: "TSO"})
	if err != nil {
		fmt.Fprintf(os.Stderr, "rexx initialization failed: %v\n", err)
		os.Exit(1)
	}
	defer s.Close()

	// Query active z/OS UNIX processes via SDSF PS panel.
	procs, err := getProcessTable(s)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to query process table via SDSF PS: %v\n", err)
		os.Exit(1)
	}

	hasError := false
	for _, pid := range targetPIDs {
		proc, ok := procs[pid]
		if !ok {
			hasError = true
			fmt.Printf("PID %-7d : FAILED - process not found in SDSF PS table\n", pid)
			continue
		}

		fmt.Printf("PID %-7d : job=%-8s ASID=%-5s PPID=%-6s user=%-8s status=%s\n",
			proc.PID, proc.JobName, proc.ASID, proc.PPID, proc.Owner, proc.Status)
		if proc.Command != "" {
			fmt.Printf("  COMMAND  : %s\n", proc.Command)
		}

		if dryRun {
			cancelCmd, forceCmd := formatCommands(proc.JobName, proc.ASID)
			fmt.Printf("  DRY-RUN  : would issue %s\n", cancelCmd)
			if !noForce {
				fmt.Printf("  DRY-RUN  : would issue %s\n", forceCmd)
			}
			continue
		}

		res := killTarget(s, proc, !noForce)
		if res.Err != nil {
			hasError = true
			fmt.Printf("  ERROR    : %v\n", res.Err)
			continue
		}

		if res.CancelRC != "" {
			fmt.Printf("  CANCEL   : RC=%s %s\n", res.CancelRC, res.CancelMsg)
		}
		if !noForce && res.ForceRC != "" {
			fmt.Printf("  FORCE    : RC=%s %s\n", res.ForceRC, res.ForceMsg)
		}

		if verbose {
			for _, m := range res.Msg2 {
				m = strings.TrimRight(m, " ")
				if m != "" {
					fmt.Printf("  SDSF MSG : %s\n", m)
				}
			}
			for _, u := range res.ULog {
				u = strings.TrimRight(u, " ")
				if u != "" {
					fmt.Printf("  ULOG     : %s\n", u)
				}
			}
		}
	}

	if hasError {
		os.Exit(1)
	}
}

func formatCommands(jobName, asid string) (string, string) {
	if jobName != "" {
		return fmt.Sprintf("CANCEL %s,A=%s", jobName, asid), fmt.Sprintf("FORCE %s,A=%s", jobName, asid)
	}
	return fmt.Sprintf("CANCEL A=%s", asid), fmt.Sprintf("FORCE A=%s", asid)
}

const getPSPanelScript = `/* REXX - SDSF PS */
rc = isfcalls('ON')
if rc <> 0 then do
  msg = ISFMSG
  return rc
end

Address SDSF "ISFEXEC PS"
sdsfrc = rc
msg = ISFMSG
call isfcalls('OFF')
return sdsfrc
`

func getProcessTable(s *rexx.Session) (map[int]processInfo, error) {
	res, err := s.Exec(getPSPanelScript, rexx.RunOptions{
		Capture: []string{"MSG"},
		CaptureStems: []string{
			"PID",
			"JOBNAME",
			"JNAME",
			"ASID",
			"ASIDX",
			"OWNERID",
			"OWNER",
			"STATUS",
			"PPID",
			"COMMAND",
			"CMD",
		},
		ResultSize: 1024 * 1024,
	})
	if err != nil {
		return nil, err
	}

	pids := res.Stems["PID"]
	jobnames := res.Stems["JOBNAME"]
	if len(jobnames) == 0 {
		jobnames = res.Stems["JNAME"]
	}
	asids := res.Stems["ASID"]
	if len(asids) == 0 {
		asids = res.Stems["ASIDX"]
	}
	owners := res.Stems["OWNERID"]
	if len(owners) == 0 {
		owners = res.Stems["OWNER"]
	}
	statuses := res.Stems["STATUS"]
	ppids := res.Stems["PPID"]
	commands := res.Stems["COMMAND"]
	if len(commands) == 0 {
		commands = res.Stems["CMD"]
	}

	table := make(map[int]processInfo, len(pids))
	for i, pidStr := range pids {
		pidStr = strings.TrimSpace(pidStr)
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}
		info := processInfo{PID: pid}
		if i < len(jobnames) && strings.TrimSpace(jobnames[i]) != "" {
			info.JobName = strings.TrimSpace(jobnames[i])
		} else if i < len(res.Stems["JNAME"]) {
			info.JobName = strings.TrimSpace(res.Stems["JNAME"][i])
		}
		if i < len(asids) {
			info.ASID = strings.TrimSpace(asids[i])
		}
		if i < len(owners) {
			info.Owner = strings.TrimSpace(owners[i])
		}
		if i < len(statuses) {
			info.Status = strings.TrimSpace(statuses[i])
		}
		if i < len(ppids) {
			info.PPID = strings.TrimSpace(ppids[i])
		}
		if i < len(commands) {
			info.Command = strings.TrimSpace(commands[i])
		}
		table[pid] = info
	}

	return table, nil
}

const killSlashScript = `/* REXX - SDSF CANCEL/FORCE */
rc = isfcalls('ON')
if rc <> 0 then do
  msg = ISFMSG
  return rc
end

if jobname <> '' then do
  cancelCmd = "'CANCEL " || jobname || ",A=" || asid || "' (WAIT)"
  forceCmd = "'FORCE " || jobname || ",A=" || asid || "' (WAIT)"
end
else do
  cancelCmd = "'CANCEL A=" || asid || "' (WAIT)"
  forceCmd = "'FORCE A=" || asid || "' (WAIT)"
end

Address SDSF ISFSLASH cancelCmd
cancel_rc = rc
cancel_msg = ISFMSG

if do_force = '1' & cancel_rc = 0 then do
  Address SDSF ISFSLASH forceCmd
  force_rc = rc
  force_msg = ISFMSG
end

call isfcalls('OFF')
return 0
`

func killTarget(s *rexx.Session, proc processInfo, doForce bool) killResult {
	doForceStr := "0"
	if doForce {
		doForceStr = "1"
	}

	res, err := s.Exec(killSlashScript, rexx.RunOptions{
		Vars: map[string]string{
			"JOBNAME":  proc.JobName,
			"ASID":     proc.ASID,
			"DO_FORCE": doForceStr,
		},
		Capture: []string{
			"CANCEL_RC",
			"CANCEL_MSG",
			"FORCE_RC",
			"FORCE_MSG",
			"ISFMSG",
		},
		CaptureStems: []string{"ISFULOG", "ISFMSG2"},
	})
	if err != nil {
		return killResult{Proc: proc, Err: err}
	}

	return killResult{
		Proc:      proc,
		CancelRC:  res.Vars["CANCEL_RC"],
		CancelMsg: res.Vars["CANCEL_MSG"],
		ForceRC:   res.Vars["FORCE_RC"],
		ForceMsg:  res.Vars["FORCE_MSG"],
		ISFMsg:    res.Vars["ISFMSG"],
		ULog:      res.Stems["ISFULOG"],
		Msg2:      res.Stems["ISFMSG2"],
	}
}
