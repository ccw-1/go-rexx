// Command console issues a z/OS console command through SDSF and prints the
// console response.
//
// Usage: console [command]
//
// command is the MVS/JES console command to issue; the default is "D T".
package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/ccw-1/go-rexx"
)

const defaultCommand = "D T"

func main() {
	cmd := defaultCommand
	if len(os.Args) > 1 {
		cmd = strings.Join(os.Args[1:], " ")
	}

	s, err := rexx.New(rexx.Options{Host: "TSO"})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()

	res, err := s.Exec(`/* REXX - Issue a console command via SDSF */
rc = ISFCALLS('ON')
if rc <> 0 then RETURN rc
ADDRESS SDSF "ISFSLASH '"cmd"' (WAIT)"
sdsfrc = rc
msg = ISFMSG
r = ISFCALLS('OFF')
RETURN sdsfrc
`, rexx.RunOptions{
		Vars: map[string]string{
			"CMD": cmd,
		},
		Capture:      []string{"MSG"},
		CaptureStems: []string{"ISFULOG", "ISFMSG2"},
	})
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("CONSOLE %q: RC=%s", cmd, res.Value)
	if msg := res.Vars["MSG"]; msg != "" {
		fmt.Printf(" ISFMSG=%q", msg)
	}
	fmt.Println()

	for i, line := range res.Stems["ISFMSG2"] {
		fmt.Printf("MSG %3d %s\n", i+1, strings.TrimRight(line, " "))
	}
	for i, line := range res.Stems["ISFULOG"] {
		fmt.Printf("%3d %s\n", i+1, strings.TrimRight(line, " "))
	}
}
