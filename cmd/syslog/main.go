// Command syslog prints the newest lines of the z/OS system log through SDSF.
//
// Usage: syslog [lines]
//
// lines is the number of SYSLOG lines to read; the default is 15.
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
