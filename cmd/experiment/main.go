//go:build zos

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ccw-1/go-rexx"
)

// logLines is how many of the latest SYSLOG lines the SDSF demo reads. Each
// captured line costs its text plus a 4 byte length prefix, so ResultSize
// grows with logLines. A ResultSize that holds the payload saves the second
// IRXRLT call that Exec makes once the payload passes the 64 KB default.
const (
	logLines     = 15
	bytesPerLine = 260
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

func demoSDSFLog(s *rexx.Session) {
	// ISFLOG is the REXX interface to the SDSF LOG panel. ISFEXEC LOG is not
	// valid in REXX: it returns RC 8 with ISFMSG "NOT VALID WHEN REXX".
	// ISFLINELIM and ISFSCROLLTYPE come from Go through RunOptions.Vars.
	// ISFLINE receives one entry per log line, and the (WTOR) option puts
	// outstanding WTORs in ISFWTOR.
	src := `/* REXX - Read the system log via ADDRESS SDSF ISFLOG */
rc = ISFCALLS('ON')
if rc <> 0 then RETURN rc
ADDRESS SDSF 'ISFLOG READ TYPE(SYSLOG) (WTOR)'
sdsfrc = rc
msg = ISFMSG
r = ISFCALLS('OFF')
RETURN sdsfrc
`
	res, err := s.Exec(src, rexx.RunOptions{
		Vars: map[string]string{
			"ISFLINELIM":    strconv.Itoa(logLines),
			"ISFSCROLLTYPE": "BOT",
		},
		Capture: []string{
			"MSG",
			"ISFFIRSTLINEDATE", "ISFFIRSTLINETIME", "ISFFIRSTLINEJOBID",
			"ISFLASTLINEDATE", "ISFLASTLINETIME", "ISFLASTLINEJOBID",
		},
		CaptureStems: []string{"ISFLINE", "ISFWTOR"},
		ResultSize:   16*1024 + logLines*bytesPerLine,
	})
	if err != nil {
		fmt.Printf("SDSF log error: %v\n", err)
		return
	}
	lines := res.Stems["ISFLINE"]
	if len(lines) == 0 {
		fmt.Printf("SDSF system log: RC=%s ISFMSG=%q\n", res.Value, res.Vars["MSG"])
		return
	}
	fmt.Printf("SDSF system log: RC=%s lines=%d %s %s to %s %s\n",
		res.Value, len(lines),
		res.Vars["ISFFIRSTLINEDATE"], res.Vars["ISFFIRSTLINETIME"],
		res.Vars["ISFLASTLINEDATE"], res.Vars["ISFLASTLINETIME"])
	for i, line := range lines {
		fmt.Printf("%3d %s\n", i+1, strings.TrimRight(line, " "))
	}
	if wtors := res.Stems["ISFWTOR"]; len(wtors) > 0 {
		fmt.Printf("SDSF WTORs: %d\n", len(wtors))
		for i, w := range wtors {
			fmt.Printf("%3d %s\n", i+1, strings.TrimRight(w, " "))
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
	demoSDSFLog(s)

	fmt.Println("done")
}
