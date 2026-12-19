package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScheduledReplicaNeedsExactEnrollmentAndCiphertext(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	for _, dir := range []string{src, dst} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	marker := strings.Repeat("b", 64)
	r := &scheduledReplica{dir: dst, marker: marker}
	const id = "scheduled-pangolin-20261218"
	content := []byte("test ciphertext")
	sum := sha256.Sum256(content)
	fingerprint := hex.EncodeToString(sum[:])
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(src, id+".age"), content)
	requireEmpty := func(wantMarker bool) {
		t.Helper()
		entries, err := os.ReadDir(dst)
		if err != nil {
			t.Fatal(err)
		}
		if wantMarker && (len(entries) != 1 || entries[0].Name() != replicaMarker) || !wantMarker && len(entries) != 0 {
			t.Fatalf("unexpected publish or temporary file: %v", entries)
		}
	}
	if err := r.copy(t.Context(), src, id, fingerprint); err == nil {
		t.Fatal("wrote to an unenrolled mount")
	}
	requireEmpty(false)
	write(filepath.Join(dst, replicaMarker), []byte(strings.Repeat("a", 64)+"\n"))
	if err := r.copy(t.Context(), src, id, fingerprint); err == nil {
		t.Fatal("used a wrong mount marker")
	}
	requireEmpty(true)
	write(filepath.Join(dst, replicaMarker), []byte(marker+"\n"))
	if err := r.copy(t.Context(), src, id, strings.Repeat("f", 64)); err == nil {
		t.Fatal("published mismatched ciphertext")
	}
	requireEmpty(true)
	if err := r.copy(t.Context(), src, id, fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := r.copy(t.Context(), src, id, fingerprint); err == nil {
		t.Fatal("reused occupied destination")
	}
	data, err := os.ReadFile(filepath.Join(dst, id+".age"))
	if err != nil || string(data) != string(content) {
		t.Fatalf("secondary archive changed: %v", err)
	}
}
