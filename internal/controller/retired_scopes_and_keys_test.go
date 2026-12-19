package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRetiredScopes(t *testing.T) {
	active := strings.Repeat("a", 64)
	one, two := strings.Repeat("b", 64), strings.Repeat("c", 64)
	if got, err := parseRetiredScopes("  ", active); err != nil || got != nil {
		t.Fatalf("blank list: %v %v", got, err)
	}
	if got, err := parseRetiredScopes(one+", "+two, active); err != nil || len(got) != 2 || got[1] != two {
		t.Fatalf("two scopes: %v %v", got, err)
	}
	for name, raw := range map[string]string{
		"active scope": one + "," + active,
		"duplicate":    one + "," + one,
		"uppercase":    strings.ToUpper(one),
		"short":        "abc",
		"too many":     strings.TrimSuffix(strings.Repeat(one+",", 17), ","),
	} {
		if _, err := parseRetiredScopes(raw, active); err == nil {
			t.Errorf("%s: accepted %q", name, raw)
		}
	}
}

func TestReadPreflightKeyChecksTheMountedFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Repeat("k", size)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("lab_key", 64)
	write("empty_key", 0)
	write("huge_key", sshKeyLimit+1)
	if err := os.Mkdir(filepath.Join(dir, "folder_key"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "lab_key"), filepath.Join(dir, "linked_key")); err != nil {
		t.Fatal(err)
	}
	key, err := readPreflightKey(dir, "lab_key")
	if err != nil || len(key) != 64 {
		t.Fatalf("valid key: %d bytes, %v", len(key), err)
	}
	for _, ref := range []string{"../lab_key", "Lab_Key", "empty_key", "huge_key", "folder_key", "linked_key", "missing_key"} {
		if _, err := readPreflightKey(dir, ref); err == nil {
			t.Errorf("read %s", ref)
		}
	}
	if _, err := readPreflightKey(filepath.Join(dir, "absent"), "lab_key"); err == nil {
		t.Error("read a key from a missing directory")
	}
}
