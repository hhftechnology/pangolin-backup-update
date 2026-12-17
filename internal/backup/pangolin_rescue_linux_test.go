//go:build linux

package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func TestPreparePangolinRescuePublishesOnlyACheckedBundle(t *testing.T) {
	source, _ := fixturePangolinSQLite(t)
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, "stage")
	if err := StagePangolinSQLite(t.Context(), source, stage); err != nil {
		t.Fatal(err)
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	create := func() ([]byte, string) {
		t.Helper()
		var out bytes.Buffer
		if _, err := CreateEncrypted(&out, stage, DefaultLimits(), key.Recipient().String()); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(out.Bytes())
		return out.Bytes(), hex.EncodeToString(sum[:])
	}
	fail := func(name string) {
		t.Helper()
		payload, digest := create()
		target := filepath.Join(parent, name)
		if _, err := PreparePangolinRescue(t.Context(), bytes.NewReader(payload), target, DefaultLimits(), key.String(), digest); err == nil {
			t.Fatalf("%s was published", name)
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left an output directory: %v", name, err)
		}
	}
	fail("missing-compose")
	compose, config := filepath.Join(stage, "compose.yaml"), filepath.Join(stage, "config", "config.yml")
	if err := os.WriteFile(compose, []byte("services: {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("fixture: true"), 0600); err != nil {
		t.Fatal(err)
	}
	payload, digest := create()
	target := filepath.Join(parent, "checked")
	before, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := PreviewPangolinRescue(t.Context(), bytes.NewReader(payload), target, DefaultLimits(), key.String(), digest); err != nil || len(got.Entries) < 3 {
		t.Fatalf("valid restore preview: entries=%d, %v", len(got.Entries), err)
	}
	after, err := os.ReadDir(parent)
	if err != nil || len(before) != len(after) {
		t.Fatalf("preview changed destination parent: %v", err)
	}
	if _, err := PreparePangolinRescue(t.Context(), bytes.NewReader(payload), target, DefaultLimits(), key.String(), digest); err != nil {
		t.Fatal(err)
	}
	requireCapturedRoute(t, target)
	if _, err := PreparePangolinRescue(t.Context(), bytes.NewReader(payload), target, DefaultLimits(), key.String(), digest); err == nil {
		t.Fatal("existing destination was reused")
	}
	if _, err := PreviewPangolinRescue(t.Context(), bytes.NewReader(payload), target, DefaultLimits(), key.String(), digest); err == nil {
		t.Fatal("preview accepted an occupied destination")
	}
	if err := os.WriteFile(filepath.Join(stage, filepath.FromSlash(pangolinSQLiteRelative)), []byte("not SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	fail("corrupt-db")
	payload, digest = create()
	if _, err := PreviewPangolinRescue(t.Context(), bytes.NewReader(payload), filepath.Join(parent, "corrupt-preview"), DefaultLimits(), key.String(), digest); err == nil {
		t.Fatal("preview accepted a corrupt SQLite bundle")
	}
}
