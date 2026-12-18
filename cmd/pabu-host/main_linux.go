//go:build linux

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostprobe"
)

func main() {
	check := flag.Bool("check", false, "run a local read-only enrollment self-check")
	flag.Parse()
	req := os.Getenv("SSH_ORIGINAL_COMMAND")
	if *check {
		req = hostprobe.Protocol
	}
	report, err := hostprobe.EnrolledReport(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Host preflight could not run:", err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "Host preflight could not return a report")
		os.Exit(1)
	}
}
