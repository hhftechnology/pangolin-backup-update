//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostprobe"
)

// version is the release this helper was built from (-ldflags -X main.version).
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Getenv("SSH_ORIGINAL_COMMAND"), os.Stdout, os.Stderr))
}

// run answers one enrolled SSH request and returns the process exit code.
func run(args []string, request string, stdout, stderr io.Writer) int {
	// The installer compares this with the controller's release before it
	// switches a separate controller (hostssh.HelperVersionCommand).
	if len(args) == 2 && args[0] == "root" && args[1] == "version" {
		_, _ = fmt.Fprintln(stdout, version)
		return 0
	}
	// sudo starts "pabu-host root ..." for the dashboard's fixed root steps.
	if len(args) > 0 && args[0] == "root" {
		return hostops.RunHelper(args[1:], stdout, stderr)
	}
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
