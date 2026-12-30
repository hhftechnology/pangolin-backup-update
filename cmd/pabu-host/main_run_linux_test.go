//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostprobe"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRunAnswersOnlyTheFixedRequest(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"--help"}, "", &out, &errs); code != 0 || !strings.Contains(errs.String(), "-check") {
		t.Fatalf("help exited %d: %s", code, errs.String())
	}
	errs.Reset()
	if code := run([]string{"--unknown"}, "", &out, &errs); code != 2 {
		t.Fatalf("unknown flag exited %d", code)
	}
	errs.Reset()
	if code := run(nil, "rm -rf /", &out, &errs); code != 1 || out.Len() != 0 ||
		!strings.Contains(errs.String(), "Host preflight could not run:") {
		t.Fatalf("arbitrary command exited %d: %q %q", code, out.String(), errs.String())
	}
	// The self-check sends the fixed request. Without a root-owned
	// enrollment in /etc it reports why and prints no partial report.
	if _, err := os.Stat(hostprobe.EnrollmentPath); err == nil {
		t.Skip("this host has a real enrollment")
	}
	errs.Reset()
	if code := run([]string{"--check"}, "", failingWriter{}, &errs); code != 1 || !strings.Contains(errs.String(), "host enrollment") {
		t.Fatalf("self-check without enrollment exited %d: %s", code, errs.String())
	}
}

func TestRootVersionPrintsOnlyTheRelease(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"root", "version"}, "", &out, &errs); code != 0 || out.String() != version+"\n" || errs.Len() != 0 {
		t.Fatalf("root version exited %d: %q %q", code, out.String(), errs.String())
	}
	// Anything after it is an ordinary helper request, never the version.
	out.Reset()
	errs.Reset()
	if code := run([]string{"root", "version", "/opt/pangolin"}, "", &out, &errs); code == 0 || out.Len() != 0 {
		t.Fatalf("root version with an argument exited %d: %q", code, out.String())
	}
}
