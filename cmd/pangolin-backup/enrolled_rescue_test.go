package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
)

func TestEnrolledRescueStage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("recovery staging requires Linux")
	}
	root := t.TempDir()
	e := rescueEnrollment{DestinationID: "recovery-test", Profile: "without-crowdsec", Vault: filepath.Join(root, "vault"),
		RestoreRoot: filepath.Join(root, "recovery"), JournalRoot: filepath.Join(root, "journal"), IdentityFile: filepath.Join(root, "identity")}
	source := filepath.Join(root, "source")
	for _, p := range []string{e.Vault, e.RestoreRoot, e.JournalRoot, filepath.Join(source, "config", "db")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(source, "compose.yaml"), []byte("services: {}\n"))
	write(filepath.Join(source, "config", "config.yml"), []byte("app: {}\n"))
	db, err := sql.Open("sqlite", filepath.Join(source, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, createErr := db.ExecContext(t.Context(), "CREATE TABLE evidence (message TEXT); INSERT INTO evidence VALUES ('captured')")
	if err := db.Close(); err != nil || createErr != nil {
		t.Fatalf("prepare SQLite: %v / %v", createErr, err)
	}
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const archiveID = "fixture"
	archive := filepath.Join(e.Vault, archiveID+".age")
	if err := backup.PublishEncrypted(t.Context(), source, archive, backup.DefaultLimits(), id.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(encrypted)
	digest := hex.EncodeToString(hash[:])
	enrollment := filepath.Join(root, "enrollment.json")
	put := func(v rescueEnrollment) {
		t.Helper()
		content, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		write(enrollment, content)
	}
	put(e)
	run := func(job, backupID, fingerprint string, flags ...string) ([]byte, error) {
		var b bytes.Buffer
		args := []string{"stage-enrolled-rescue", "--enrollment", enrollment, "--job", job, "--backup", backupID, "--sha256", fingerprint}
		err := command(t.Context(), append(args, flags...), &b)
		return b.Bytes(), err
	}
	preview := func(job string) rescueStageReview {
		t.Helper()
		b, err := run(job, archiveID, digest, "--preview")
		var r rescueStageReview
		if err != nil || json.Unmarshal(b, &r) != nil || !validRescueDigest(r.ReviewSHA256) || r.JobID != job || r.DestinationID != e.DestinationID {
			t.Fatalf("preview failed: %v", err)
		}
		if bytes.Contains(b, []byte(root)) || !rescueAbsent(filepath.Join(e.JournalRoot, job)) || !rescueAbsent(filepath.Join(e.RestoreRoot, job)) {
			t.Fatal("preview disclosed a private path or wrote to job storage")
		}
		return r
	}
	wantFailure := func(job, file, fingerprint string, flags ...string) {
		t.Helper()
		if out, err := run(job, file, fingerprint, flags...); err == nil || len(out) != 0 {
			t.Fatal("unexpected success/report")
		}
	}
	wantFailure("job-1", archiveID, strings.Repeat("0", 64), "--preview")
	wantFailure("job-1", "../fixture", digest, "--preview")
	r := preview("job-1") // No key file is required to preview.
	write(e.IdentityFile, []byte(id.String()+"\n"))
	wrong := e
	wrong.Profile = "with-crowdsec"
	put(wrong)
	wantFailure(r.JobID, archiveID, digest, "--approve", r.ReviewSHA256)
	put(e)
	if err := os.Mkdir(filepath.Join(e.RestoreRoot, r.JobID), 0700); err != nil {
		t.Fatal(err)
	}
	wantFailure(r.JobID, archiveID, digest, "--approve", r.ReviewSHA256)
	if err := os.Remove(filepath.Join(e.RestoreRoot, r.JobID)); err != nil {
		t.Fatal(err)
	}
	b, err := run(r.JobID, archiveID, digest, "--approve", r.ReviewSHA256)
	if err != nil {
		t.Fatal(err)
	}
	var actual rescueStageOutcome
	if err := json.Unmarshal(b, &actual); err != nil || actual.State != "prepared" || actual.Review != r || bytes.Contains(b, []byte(root)) {
		t.Fatalf("unexpected completed outcome: %v", err)
	}
	published, err := os.ReadFile(filepath.Join(e.RestoreRoot, r.JobID, "config", "db", "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(source, "config", "db", "db.sqlite"))
	if err != nil || !bytes.Equal(original, published) {
		t.Fatal("prepared SQLite bytes did not match")
	}
	historical, err := run(r.JobID, archiveID, digest, "--status", "--approve", r.ReviewSHA256)
	if err != nil || !bytes.Equal(historical, b) {
		t.Fatal("status did not recover the committed outcome")
	}
	wantFailure(r.JobID, archiveID, digest, "--approve", r.ReviewSHA256)
	interrupted := preview("interrupted")
	interruptedDir := filepath.Join(e.JournalRoot, interrupted.JobID)
	if err := os.Mkdir(interruptedDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveRescueStageOutcome(interruptedDir, interrupted, "running"); err != nil {
		t.Fatal(err)
	}
	b, err = run(interrupted.JobID, archiveID, digest, "--status", "--approve", interrupted.ReviewSHA256)
	if err != nil || !bytes.Contains(b, []byte(`"state":"unconfirmed"`)) {
		t.Fatal("unfinished job was not reported as unconfirmed")
	}
	wantFailure(interrupted.JobID, archiveID, digest, "--approve", interrupted.ReviewSHA256)
	if !rescueAbsent(filepath.Join(e.RestoreRoot, interrupted.JobID)) {
		t.Fatal("interrupted job was replayed")
	}
	failed := preview("wrong-key")
	otherKey, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	write(e.IdentityFile, []byte(otherKey.String()+"\n"))
	b, err = run(failed.JobID, archiveID, digest, "--approve", failed.ReviewSHA256)
	if err == nil || !bytes.Contains(b, []byte(`"state":"failed"`)) || !rescueAbsent(filepath.Join(e.RestoreRoot, failed.JobID)) {
		t.Fatal("a wrong identity did not record a failed job without publishing a restore")
	}
	write(e.IdentityFile, []byte(id.String()+"\n"))
	wantFailure(failed.JobID, archiveID, digest, "--approve", failed.ReviewSHA256)

	testPrivateRescueWorker(t, enrollment, archiveID, digest)
}

func testPrivateRescueWorker(t *testing.T, enrollment, archive, digest string) {
	t.Helper()
	short, err := os.MkdirTemp("", "pabu-worker-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(short); err != nil {
			t.Error(err)
		}
	})
	mailbox := short
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- serveEnrolledRescue(ctx, []string{"--mailbox", mailbox, "--enrollment", enrollment}) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("staging worker did not stop")
		}
	})
	request := rescuestage.Request{Action: rescuestage.Preview, JobID: "mailbox-tested", BackupID: archive,
		CiphertextSHA256: digest, Profile: "without-crowdsec"}
	var reply rescuestage.Reply
	for range 80 {
		reply, err = rescuestage.Call(ctx, mailbox, request)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil || reply.Review == nil || !reply.Review.Matches(request) {
		t.Fatalf("worker did not review exact scope: %v", err)
	}
	request.Action, request.ReviewSHA256 = rescuestage.Approve, reply.Review.ReviewSHA256
	wrong := request
	wrong.Profile = "with-crowdsec"
	if _, err := rescuestage.Call(ctx, mailbox, wrong); !errors.Is(err, rescuestage.ErrHeld) {
		t.Fatalf("worker accepted a different profile: %v", err)
	}
	prepared, err := rescuestage.Call(ctx, mailbox, request)
	if err != nil || prepared.Outcome == nil || prepared.Outcome.State != "prepared" {
		t.Fatalf("worker did not prepare reviewed copy: %v", err)
	}
	if _, err := rescuestage.Call(ctx, mailbox, request); !errors.Is(err, rescuestage.ErrHeld) {
		t.Fatalf("worker replayed approval: %v", err)
	}
	request.Action = rescuestage.Status
	historical, err := rescuestage.Call(ctx, mailbox, request)
	if err != nil || historical.Outcome == nil || *historical.Outcome != *prepared.Outcome {
		t.Fatalf("worker did not return durable result: %v", err)
	}

}
