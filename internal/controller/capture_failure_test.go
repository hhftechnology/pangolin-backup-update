package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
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

type exitStatus int

func (e exitStatus) Error() string   { return fmt.Sprintf("Process exited with status %d", int(e)) }
func (e exitStatus) ExitStatus() int { return int(e) }

// F03/N01: every size limit, wherever it trips, is reported as size_limit
// and names the configured limit.
func TestSizeLimitIsTypedEverywhere(t *testing.T) {
	for name, err := range map[string]error{
		"sealing past the byte limit": fmt.Errorf("%w: %w", errCaptureSeal, fmt.Errorf("write: %w", backup.ErrSizeLimit)),
		"SQLite page budget":          fmt.Errorf("capture: %w", backup.ErrSizeLimit),
		"stack files":                 errors.Join(backup.ErrStackFiles, backup.ErrStackTooLarge),
		"remote snapshot":             errCaptureRemoteSize,
	} {
		if f := classifyCapture(err); f.Reason != "size_limit" {
			t.Errorf("%s classified as %q", name, f.Reason)
		}
	}
	f := classifyCapture(fmt.Errorf("%w: %w", errCaptureSeal, backup.ErrSizeLimit)).withLimit(64 << 20)
	if f.Message != "The backup is larger than the 64 MiB archive size limit." || !strings.Contains(f.Next, "above 64") {
		t.Fatalf("limit not named: %+v", f)
	}
	// At the largest limit PABU_MAX_ARCHIVE_MB accepts, raising it is not
	// offered: every larger value fails configuration checks.
	top := classifyCapture(fmt.Errorf("%w: %w", errCaptureSeal, backup.ErrSizeLimit)).withLimit(maxConfigurableArchiveMB << 20)
	if top.Message != "The backup is larger than the 2048 MiB archive size limit." || strings.Contains(top.Next, "Raise") ||
		strings.Contains(top.Next, "above") || !strings.Contains(top.Next, "Remove large files") {
		t.Fatalf("raise offered at the maximum: %+v", top)
	}
	if below := classifyCapture(backup.ErrSizeLimit).withLimit((maxConfigurableArchiveMB - 1) << 20); !strings.Contains(below.Next, "above 2047 (up to 2048)") {
		t.Fatalf("raise not offered below the maximum: %+v", below)
	}
	remote := classifyCapture(errCaptureRemoteSize).withLimit(128 << 20)
	if !strings.Contains(remote.Message, "64 MiB a backup over SSH") || strings.Contains(remote.Message, "128") {
		t.Fatalf("remote limit misnamed: %+v", remote)
	}
	if other := classifyCapture(errCaptureBusy).withLimit(64 << 20); other.Message != captureFailures["busy"].Message {
		t.Fatalf("withLimit changed another reason: %+v", other)
	}
}

func TestRemoteSnapshotOverItsLimitIsSizeLimit(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	b := &remoteSource{Host: host, transport: func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		switch {
		case strings.Contains(cmd, "os_id"):
			_, err := io.WriteString(w, readyHostFacts)
			return err
		case cmd == snapshotSQLite:
			return exitStatus(3)
		}
		return errors.New("unexpected command")
	}}
	err = b.capture(t.Context(), f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), 1<<30)
	if got := classifyCapture(err); got.Reason != "size_limit" || !strings.Contains(got.Message, "64 MiB") {
		t.Fatalf("got %+v from %v", got, err)
	}
	if !strings.Contains(hostops.SnapshotSQLite, "sys.exit(3)") {
		t.Fatal("the VPS snapshot no longer exits 3 for an oversized database")
	}
}

// F03 boundary: with a 1 MiB limit, a stage one byte under and exactly at
// the limit seals; one byte over is refused as size_limit, names the limit,
// records the reason for Activity and alerts, and leaves no vault file.
func TestManualCaptureSizeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		sealed bool
	}{{"under", 1<<20 - 1, true}, {"at", 1 << 20, true}, {"over", 1<<20 + 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stage, vault := filepath.Join(root, "stage"), filepath.Join(root, "vault")
			for _, dir := range []string{stage, vault} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(stage, "payload"), make([]byte, tc.size), 0600); err != nil {
				t.Fatal(err)
			}
			key, err := age.GenerateHybridIdentity()
			if err != nil {
				t.Fatal(err)
			}
			h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
				ID: "fixture", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(), MaxArchiveMB: "1",
			}})
			response := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
			items, _ := os.ReadDir(vault)
			attempt, _ := endpoints.archive.db.StageArchive(t.Context(), "fixture")
			if tc.sealed {
				if response.Code != http.StatusOK || len(items) != 1 || attempt == nil || attempt.Status != "sealed" {
					t.Fatalf("%d %s %v %+v", response.Code, response.Body, items, attempt)
				}
				return
			}
			var body struct{ Error, Reason string }
			if response.Code != http.StatusBadGateway || json.Unmarshal(response.Body.Bytes(), &body) != nil ||
				body.Reason != "size_limit" || !strings.Contains(body.Error, "1 MiB archive size limit") {
				t.Fatalf("%d %s", response.Code, response.Body)
			}
			if len(items) != 0 {
				t.Fatalf("oversized capture left %v in the vault", items)
			}
			if attempt == nil || attempt.Status != "unconfirmed" || attempt.Failure != "size_limit" {
				t.Fatalf("attempt %+v", attempt)
			}
		})
	}
}

// A snapshot that exits 3 as the capture deadline expires is a timeout, not
// a database over the VPS's limit: the deadline stays in the chain.
func TestRemoteSnapshotExitAtTheDeadlineIsTimeout(t *testing.T) {
	f := newManagedFixture(t, nil)
	host, err := f.db.PutHost(t.Context(), state.Host{Name: "Primary", Role: "source", IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: "SHA256:" + strings.Repeat("A", 43)})
	if err != nil {
		t.Fatal(err)
	}
	b := &remoteSource{Host: host, transport: func(ctx context.Context, _ *remoteSource, cmd string, w io.Writer) error {
		switch {
		case strings.Contains(cmd, "os_id"):
			_, err := io.WriteString(w, readyHostFacts)
			return err
		case cmd == snapshotSQLite:
			<-ctx.Done()
			return exitStatus(3)
		}
		return errors.New("unexpected command")
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err = b.capture(ctx, f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), 1<<30)
	if got := classifyCapture(err); got.Reason != "timeout" || got.Message != captureFailures["timeout"].Message {
		t.Fatalf("got %+v from %v", got, err)
	}
}

// An archive over its file and folder limit names that limit, not the
// configured byte limit that PABU_MAX_ARCHIVE_MB would raise.
func TestEntryLimitNamesTheEntryLimit(t *testing.T) {
	f := classifyCapture(fmt.Errorf("%w: %w", errCaptureSeal, backup.ErrEntryLimit)).withLimit(64 << 20)
	if f.Reason != "size_limit" || !strings.Contains(f.Message, "1000 files and folders") || strings.Contains(f.Message, "64 MiB") ||
		!strings.Contains(f.Next, "does not change this limit") || strings.Contains(f.Next, "Raise") {
		t.Fatalf("entry limit misnamed: %+v", f)
	}
	if timeout := classifyCapture(errors.Join(backup.ErrEntryLimit, context.DeadlineExceeded)); timeout.Message != captureFailures["timeout"].Message {
		t.Fatalf("entry text replaced a timeout: %+v", timeout)
	}
}

// End to end: a manual capture of 1001 empty files trips the entry limit.
func TestManualCaptureOverTheEntryLimit(t *testing.T) {
	root := t.TempDir()
	stage, vault := filepath.Join(root, "stage"), filepath.Join(root, "vault")
	for _, dir := range []string{stage, vault} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := range captureMaxEntries + 1 {
		if err := os.WriteFile(filepath.Join(stage, fmt.Sprintf("empty-%04d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	h, endpoints := inventoryFixture(t, InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "fixture", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(), MaxArchiveMB: "64",
	}})
	response := inventoryRequest(t, h, http.MethodPost, stageArchivePath, nil, inventoryOrigin, true)
	var body struct{ Error, Reason string }
	if response.Code != http.StatusBadGateway || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Reason != "size_limit" ||
		!strings.Contains(body.Error, "1000 files and folders") || strings.Contains(body.Error, "64 MiB archive size limit") {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
	if attempt, _ := endpoints.archive.db.StageArchive(t.Context(), "fixture"); attempt == nil || attempt.Failure != "size_limit" {
		t.Fatalf("attempt %+v", attempt)
	}
	if items, _ := os.ReadDir(vault); len(items) != 0 {
		t.Fatalf("refused capture left %v in the vault", items)
	}
}
