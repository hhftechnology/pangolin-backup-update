//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnrolledRescueRefusesMissingInputs(t *testing.T) {
	root := t.TempDir()
	e := rescueEnrollment{DestinationID: "recovery-test", Profile: "without-crowdsec", Vault: filepath.Join(root, "vault"),
		RestoreRoot: filepath.Join(root, "recovery"), JournalRoot: filepath.Join(root, "journal"), IdentityFile: filepath.Join(root, "identity")}
	for _, dir := range []string{e.Vault, e.RestoreRoot, e.JournalRoot} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ciphertext := []byte("stand-in encrypted bytes")
	sum := sha256.Sum256(ciphertext)
	digest := hex.EncodeToString(sum[:])
	write(filepath.Join(e.Vault, "present.age"), ciphertext)
	enrollment := filepath.Join(root, "enrollment.json")
	body, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	write(enrollment, body)
	review, err := bindRescueStageReview(e, "job-1", "present", digest)
	if err != nil {
		t.Fatal(err)
	}
	run := func(enrollment, backupID string, flags ...string) error {
		args := append([]string{"--enrollment", enrollment, "--job", "job-1", "--backup", backupID, "--sha256", digest}, flags...)
		return runEnrolledRescueForProfile(t.Context(), args, io.Discard, "")
	}
	approve := []string{"--approve", review.ReviewSHA256}
	for name, err := range map[string]error{
		"missing enrollment": run(filepath.Join(root, "none.json"), "present", "--preview"),
		"missing backup":     run(enrollment, "absent", "--preview"),
		"missing identity":   run(enrollment, "present", approve...),
		"no journal yet":     run(enrollment, "present", append(approve, "--status")...),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	job := filepath.Join(e.JournalRoot, "job-1")
	if err := os.Mkdir(job, 0700); err != nil {
		t.Fatal(err)
	}
	if err := run(enrollment, "present", append(approve, "--status")...); err == nil || !strings.Contains(err.Error(), "no confirmed staging outcome") {
		t.Fatalf("empty journal: %v", err)
	}
	write(filepath.Join(job, "outcome.json"), []byte(`{"state":"prepared"}`))
	if err := run(enrollment, "present", append(approve, "--status")...); err == nil || !strings.Contains(err.Error(), "does not match this review") {
		t.Fatalf("foreign outcome: %v", err)
	}
}
