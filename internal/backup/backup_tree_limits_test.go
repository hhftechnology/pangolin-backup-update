package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateAndScanRefuseUnsafeTrees(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tight := Limits{MaxBytes: 1 << 20, MaxFiles: 2}
	if _, err := scanTreeManifest(t.Context(), dir, tight); err == nil || !strings.Contains(err.Error(), "entry limit") {
		t.Errorf("scan accepted too many entries: %v", err)
	}
	var out bytes.Buffer
	if _, err := Create(&out, dir, tight); err == nil {
		t.Error("archive accepted too many entries")
	}
	for name, path := range map[string]string{
		"missing tree": filepath.Join(dir, "absent"),
		"file as tree": filepath.Join(dir, "a"),
	} {
		if _, err := Create(&out, path, DefaultLimits()); err == nil {
			t.Errorf("%s: archive created", name)
		}
	}
	empty := t.TempDir()
	if _, err := Create(&out, empty, DefaultLimits()); err == nil || !strings.Contains(err.Error(), "no entries") {
		t.Errorf("empty tree archived: %v", err)
	}

	odd := t.TempDir()
	if err := os.WriteFile(filepath.Join(odd, "back\\slash"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := scanTreeManifest(t.Context(), odd, DefaultLimits()); err == nil || !strings.Contains(err.Error(), "invalid staging path") {
		t.Errorf("scan accepted an unsafe name: %v", err)
	}
	if _, err := Create(&out, odd, DefaultLimits()); err == nil {
		t.Error("archive accepted an unsafe name")
	}
}

func TestSafeName(t *testing.T) {
	for name, want := range map[string]bool{
		"config/config.yml":       true,
		".":                       false,
		"../escape":               false,
		"/absolute":               false,
		"has:colon":               false,
		"tab\tname":               false,
		strings.Repeat("a", 255):  false,
		manifestPath:              false,
		string([]byte{0xff, 'x'}): false,
	} {
		if got := safeName(name); got != want {
			t.Errorf("safeName(%q) = %t", name, got)
		}
	}
}
