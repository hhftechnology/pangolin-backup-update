//go:build linux

package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVaultCopyReader(t *testing.T) {
	ctx := context.Background()
	vault := filepath.Join(t.TempDir(), "vault")
	if err := os.Mkdir(vault, 0700); err != nil {
		t.Fatal(err)
	}
	body := []byte("encrypted bytes")
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(vault, "a.age"), body, 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if status, err := readVaultCopyWithLimit(ctx, vault, "a.age", digest, 0, &out); err != nil || status != "matches" || out.String() != string(body) {
		t.Fatalf("read %q %v %q", status, err, out.String())
	}
	if status, err := checkVaultCopy(ctx, vault, "a.age", strings.Repeat("0", 64)); err != nil || status != "changed" {
		t.Fatalf("other digest %q %v", status, err)
	}
	if status, err := checkVaultCopy(ctx, vault, "b.age", digest); err != nil || status != "missing" {
		t.Fatalf("missing copy %q %v", status, err)
	}
	if _, err := checkVaultCopyWithLimit(ctx, vault, "a.age", digest, 4); err == nil {
		t.Fatal("copy over the limit accepted")
	}
	if err := os.Mkdir(filepath.Join(vault, "dir.age"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := checkVaultCopy(ctx, vault, "dir.age", digest); err == nil {
		t.Fatal("directory read as a copy")
	}
	if err := os.WriteFile(filepath.Join(vault, "empty.age"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkVaultCopy(ctx, vault, "empty.age", digest); err == nil {
		t.Fatal("empty copy accepted")
	}
	if err := os.Chmod(filepath.Join(vault, "a.age"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readVaultCopyWithLimit(ctx, vault, "a.age", digest, 0, &out); err == nil {
		t.Fatal("shared copy exported")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := checkVaultCopy(cancelled, vault, "a.age", digest); err == nil {
		t.Fatal("cancelled check finished")
	}
	if _, err := checkVaultCopy(ctx, filepath.Join(vault, "missing"), "a.age", digest); err == nil {
		t.Fatal("missing vault accepted")
	}
	f, size, status, err := openVerifiedVaultStream(ctx, vault, "b.age", digest, 0)
	if f != nil || size != 0 || status != "missing" || err != nil {
		t.Fatalf("missing stream %v %d %q %v", f, size, status, err)
	}
	if _, _, _, err := openVerifiedVaultStream(ctx, vault, "dir.age", digest, 0); err == nil {
		t.Fatal("directory streamed")
	}
	if _, _, _, err := openVerifiedVaultStream(ctx, filepath.Join(vault, "missing"), "a.age", digest, 0); err == nil {
		t.Fatal("missing vault streamed")
	}
}

func TestCheckCopyEndpoint(t *testing.T) {
	f := newQuarantineFixture(t, nil, []string{"keeper", "gone"}, map[string]bool{"keeper": true})
	route := func(id string) string { return "/staged-archives/" + id + "/check-copy" }
	body := func(id string) map[string]string { return map[string]string{"ciphertextSHA256": f.digests[id]} }
	type result struct {
		Status string `json:"status"`
	}
	if got := assertDecoded[result](t, inventoryRequest(t, f.h, "POST", route("keeper"), body("keeper"), inventoryOrigin, true), http.StatusOK); got.Status != "matches" {
		t.Fatalf("present copy %q", got.Status)
	}
	if got := assertDecoded[result](t, inventoryRequest(t, f.h, "POST", route("gone"), body("gone"), inventoryOrigin, true), http.StatusOK); got.Status != "missing" {
		t.Fatalf("missing copy %q", got.Status)
	}
	if code := inventoryRequest(t, f.h, "POST", route("keeper"), body("keeper"), "https://elsewhere.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin check returned %d", code)
	}
	if code := f.post(t, route("keeper"), map[string]string{"ciphertextSHA256": "short"}); code != http.StatusBadRequest {
		t.Fatalf("short digest returned %d", code)
	}
	if code := f.post(t, route("keeper"), body("gone")); code != http.StatusConflict {
		t.Fatalf("other digest returned %d", code)
	}
	if code := f.post(t, route("unknown"), body("keeper")); code != http.StatusConflict {
		t.Fatalf("unknown archive returned %d", code)
	}
	f.e.archive.slot <- struct{}{}
	if code := f.post(t, route("keeper"), body("keeper")); code != http.StatusConflict {
		t.Fatalf("busy check returned %d", code)
	}
	<-f.e.archive.slot
	if err := os.Chmod(f.opts.VaultDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if got := assertDecoded[result](t, inventoryRequest(t, f.h, "POST", route("keeper"), body("keeper"), inventoryOrigin, true), http.StatusOK); got.Status != "unavailable" {
		t.Fatalf("shared vault %q", got.Status)
	}
}
