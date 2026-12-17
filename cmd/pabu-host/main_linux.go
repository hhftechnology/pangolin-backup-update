//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostprobe"
)

func main() {
	report, err := hostprobe.EnrolledReport(os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Host preflight could not run:", err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, "Host preflight could not return a report")
		os.Exit(1)
	}
}
