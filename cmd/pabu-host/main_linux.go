//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostprobe"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv("SSH_ORIGINAL_COMMAND"), os.Stdout, os.Stderr))
}

// run answers one enrolled SSH request and returns the process exit code.
func run(args []string, request string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pabu-host", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "run a local read-only enrollment self-check")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *check {
		request = hostprobe.Protocol
	}
	report, err := hostprobe.EnrolledReport(request)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "Host preflight could not run:", err)
		return 1
	}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		_, _ = fmt.Fprintln(stderr, "Host preflight could not return a report")
		return 1
	}
	return 0
}
