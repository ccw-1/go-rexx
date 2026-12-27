//go:build zos

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/ccw-1/go-rexx"
)

func demoSayCapture(s *rexx.Session) {
	user := strings.ToUpper(os.Getenv("USER"))
	if user == "" {
		user = "USER"
	}
	dsn := fmt.Sprintf("%s.GORXSAY.T%d", user, os.Getpid()%100000)

	// OUTTRAP cannot trap SAY output from the exec that enables it. It does
	// trap SAY output from an exec it invokes. Put a small second exec into a
	// temporary sequential data set, run it under OUTTRAP, and read TRAP.1
	// and TRAP.2 back through Exec Capture.
	src := "/* REXX */\n" +
		"dsn = '" + dsn + "'\n" +
		"address tso \"delete '\"dsn\"'\"\n" +
		"address tso \"alloc fi(GORXSRC) da('\"dsn\"') new dsorg(ps) recfm(v,b) lrecl(255) blksize(16320) space(1,1) tracks catalog\"\n" +
		"src.1 = \"/* REXX */\"\n" +
		"src.2 = \"say 'hello from captured SAY'\"\n" +
		"src.3 = \"say 'second captured line'\"\n" +
		"src.4 = \"return 5\"\n" +
		"src.0 = 4\n" +
		"\"execio * diskw GORXSRC (stem src. finis\"\n" +
		"x = outtrap('TRAP.')\n" +
		"address tso \"exec '\"dsn\"'\"\n" +
		"trc = rc\n" +
		"x = outtrap('OFF')\n" +
		"address tso \"free fi(GORXSRC) delete\"\n" +
		"return trc\n"

	res, err := s.Exec(src, rexx.RunOptions{
		Capture: []string{"TRC", "TRAP.0", "TRAP.1", "TRAP.2"},
	})
	if err != nil {
		fmt.Printf("SAY capture error: %v\n", err)
		return
	}
	fmt.Printf("SAY capture: exec RC=%s trapped=%s\n", res.Vars["TRC"], res.Vars["TRAP.0"])
	for i := 1; i <= 4; i++ {
		key := fmt.Sprintf("TRAP.%d", i)
		if line, ok := res.Vars[key]; ok {
			fmt.Printf("  SAY %d: %s\n", i, line)
		}
	}
}

func demoSDSF(s *rexx.Session) {
	// The REXX source returns the row count and leaves the SDSF column data in
	// REXX stems. It uses RETURN rather than EXIT so the generated wrapper can
	// capture the stems after the subroutine finishes. CPUPR is the DA panel
	// variable for the CPU% column.
	src := `/* REXX - Query active jobs via ADDRESS SDSF */
rc = ISFCALLS('ON')
if rc <> 0 then
   RETURN rc
ISFPREFIX = '*'
ISFOWNER  = '*'
ADDRESS SDSF 'ISFEXEC DA'
sdsfrc = rc
rows = JNAME.0
if sdsfrc <> 0 then do
   CALL ISFCALLS 'OFF'
   RETURN sdsfrc
end
rc = ISFCALLS('OFF')
RETURN rows
`
	res, err := s.Exec(src, rexx.RunOptions{
		Capture:      []string{"ISFMSG"},
		CaptureStems: []string{"JNAME", "JOBID", "OWNERID", "CPUPR"},
	})
	if err != nil {
		fmt.Printf("SDSF query error: %v\n", err)
		return
	}
	jname := res.Stems["JNAME"]
	jobid := res.Stems["JOBID"]
	owner := res.Stems["OWNERID"]
	cpup := res.Stems["CPUPR"]
	if len(jname) == 0 {
		fmt.Printf("SDSF active jobs: rows=%s ISFMSG=%s\n", res.Value, res.Vars["ISFMSG"])
		return
	}
	fmt.Printf("SDSF active jobs: rows=%d\n", len(jname))
	fmt.Printf("%-8s %-8s %-8s %6s\n", "JOBNAME", "JOBID", "OWNERID", "CPU%")
	at := func(v []string, i int) string {
		if i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	for i := 0; i < len(jname); i++ {
		name := at(jname, i)
		if strings.HasPrefix(name, "JES") || i < 10 {
			fmt.Printf("%-8s %-8s %-8s %6s\n",
				name, at(jobid, i), at(owner, i), at(cpup, i))
		}
	}
}

func main() {
	fmt.Println("=== rexx experiment ===")
	fmt.Println("init TSO/E environment...")
	s, err := rexx.New(rexx.Options{Host: "TSO"})
	if err != nil {
		fmt.Fprintf(os.Stderr, "New: %v\n", err)
		os.Exit(1)
	}
	defer s.Close()
	fmt.Println("session ready")

	src := "/* REXX */\n" +
		"say 'hello from in-memory REXX'\n" +
		"x = 41 + 1\n" +
		"return x\n"
	res, err := s.Run(src, "")
	fmt.Printf("Run result: %+v err=%v\n", res, err)

	// Probe whether IRXEXCOM can see the exec's variable after IRXEXEC.
	v, found, verr := s.VarFetch("X")
	fmt.Printf("VarFetch X after run: value=%q found=%v err=%v\n", v, found, verr)

	// Test ADDRESS TSO: allocate and free a DUMMY DD, return RC of ALLOCATE.
	src2 := "/* REXX */\n" +
		"address tso \"alloc f(gorxdd) dummy\"\n" +
		"r1 = rc\n" +
		"address tso \"free f(gorxdd)\"\n" +
		"return r1\n"
	res2, err2 := s.Run(src2, "")
	fmt.Printf("Run ADDRESS TSO: %+v err=%v\n", res2, err2)

	// Test Exec with Vars and Capture (subroutine invocation).
	src3 := "y = x * 2\nreturn y\n"
	res3, err3 := s.Exec(src3, rexx.RunOptions{
		Vars:    map[string]string{"X": "21"},
		Capture: []string{"Y"},
	})
	fmt.Printf("Exec vars: %+v err=%v\n", res3, err3)

	// Test arbitrary string return in subroutine mode.
	src4 := "return 'hello string'\n"
	res4, err4 := s.Exec(src4, rexx.RunOptions{})
	fmt.Printf("Exec string: %+v err=%v\n", res4, err4)

	demoSayCapture(s)
	demoSDSF(s)

	fmt.Println("done")
}
