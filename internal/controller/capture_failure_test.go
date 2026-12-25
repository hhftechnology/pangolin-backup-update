package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestClassifyCaptureNamesEveryStep(t *testing.T) {
	wrap := func(step, cause error) error { return fmt.Errorf("%w: %w", step, cause) }
	vps := errors.New("tar: /opt/pangolin/secret: Permission denied")
	for want, err := range map[string]error{
		"busy":               errCaptureBusy,
		"enrollment_changed": errCaptureEnrollment,
		"host_key":           wrap(errCaptureProbe, hostssh.ErrHostKey),
		"connection":         wrap(errCaptureProbe, vps),
		"prerequisites":      wrap(errCapturePrereq, vps),
		"database":           wrap(errCaptureDatabase, vps),
		"stack_files":        errors.Join(backup.ErrStackFiles, vps),
		"size_limit":         wrap(errCaptureDatabase, errCaptureSize),
		"size_limit ":        errors.Join(backup.ErrStackFiles, backup.ErrStackTooLarge),
		"timeout":            wrap(errCaptureDatabase, context.DeadlineExceeded),
		"seal":               wrap(errCaptureSeal, vps),
		"unknown":            vps,
	} {
		want = strings.TrimSpace(want)
		f := classifyCapture(err)
		if f.Reason != want || f.Message == "" || f.Next == "" || !state.ValidCaptureFailure(f.Reason) {
			t.Errorf("%s: got %+v", want, f)
		}
		if strings.Contains(f.problem(), "secret") || strings.Contains(f.problem(), "/opt") {
			t.Errorf("%s: VPS text reached the message: %s", want, f.problem())
		}
	}
	if f := classifyCapture(nil); f.Reason != "" {
		t.Fatalf("nil error classified: %+v", f)
	}
	for _, reason := range state.CaptureFailures {
		if _, ok := captureFailures[reason]; !ok {
			t.Errorf("no message for %s", reason)
		}
	}
	if len(captureFailures) != len(state.CaptureFailures) {
		t.Fatal("messages and stored reasons differ")
	}
}

func TestRemoteCaptureFailuresCarryTheirStep(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := sqliteFixtureBytes(t)
	var probeErr, snapErr error
	facts, snap := readyHostFacts, snapshot
	b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		switch {
		case isStackFiles(cmd):
			return writeStackFiles(w)
		case strings.Contains(cmd, "os_id"):
			if probeErr != nil {
				return probeErr
			}
			_, err := io.WriteString(w, facts)
			return err
		case cmd == snapshotSQLite:
			if snapErr != nil {
				return snapErr
			}
			_, err := w.Write(snap)
			return err
		}
		return errors.New("unexpected command")
	}}
	capture := func(limit int64) string {
		return classifyCapture(b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), limit)).Reason
	}
	if got := capture(1 << 20); got != "" {
		t.Fatalf("healthy capture failed: %s", got)
	}
	probeErr = hostssh.ErrHostKey
	if got := capture(1 << 20); got != "host_key" {
		t.Fatalf("host key: %s", got)
	}
	probeErr = errors.New("dial tcp: i/o timeout")
	if got := capture(1 << 20); got != "connection" {
		t.Fatalf("probe: %s", got)
	}
	probeErr = nil
	snapErr = errors.New("Process exited with status 1")
	if got := capture(1 << 20); got != "database" {
		t.Fatalf("snapshot: %s", got)
	}
	snapErr, snap = nil, []byte("not a database")
	if got := capture(1 << 20); got != "database" {
		t.Fatalf("bad snapshot: %s", got)
	}
	snap = snapshot
	if got := capture(int64(len(snapshot)) - 1); got != "size_limit" {
		t.Fatalf("oversize snapshot: %s", got)
	}
	if got := capture(int64(len(snapshot))); got != "size_limit" {
		t.Fatalf("no room for stack files: %s", got)
	}
	facts = strings.Replace(readyHostFacts, "python_sqlite=ok", "python_sqlite=missing", 1)
	if facts == readyHostFacts {
		t.Fatal("fixture facts changed")
	}
	if got := capture(1 << 20); got != "prerequisites" {
		t.Fatalf("missing prerequisite: %s", got)
	}
}

func TestRunKeepsTheDeadline(t *testing.T) {
	closed := errors.New("use of closed network connection")
	b := &remoteSource{transport: func(ctx context.Context, _ *remoteSource, _ string, _ io.Writer) error {
		<-ctx.Done()
		return closed
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := b.run(ctx, "true", io.Discard)
	if !errors.Is(err, closed) || !errors.Is(err, context.DeadlineExceeded) || classifyCapture(fmt.Errorf("%w: %w", errCaptureProbe, err)).Reason != "timeout" {
		t.Fatalf("deadline lost: %v", err)
	}
	b.transport = func(context.Context, *remoteSource, string, io.Writer) error { return closed }
	if err := b.run(context.Background(), "true", io.Discard); errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("added a deadline that did not happen")
	}
}
