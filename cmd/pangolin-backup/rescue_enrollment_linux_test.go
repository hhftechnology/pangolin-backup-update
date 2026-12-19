//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRescueEnrollmentRefusals(t *testing.T) {
	root := t.TempDir()
	dirs := map[string]string{}
	for _, name := range []string{"vault", "recovery", "journal", "shared"} {
		dirs[name] = filepath.Join(root, name)
		if err := os.Mkdir(dirs[name], 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dirs["shared"], 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirs["vault"], filepath.Join(root, "vault-link")); err != nil {
		t.Fatal(err)
	}
	base := rescueEnrollment{DestinationID: "recovery-test", Profile: "with-crowdsec", Vault: dirs["vault"],
		RestoreRoot: dirs["recovery"], JournalRoot: dirs["journal"], IdentityFile: filepath.Join(root, "identity")}
	write := func(name string, e any, mode os.FileMode) string {
		t.Helper()
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := readRescueEnrollment(write("ok.json", base, 0600)); err != nil {
		t.Fatalf("valid enrollment refused: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*rescueEnrollment)
		want   string
	}{
		"shared vault":       {func(e *rescueEnrollment) { e.Vault = dirs["shared"] }, "canonical private 0700"},
		"linked vault":       {func(e *rescueEnrollment) { e.Vault = filepath.Join(root, "vault-link") }, "canonical private 0700"},
		"relative journal":   {func(e *rescueEnrollment) { e.JournalRoot = "journal" }, "canonical private 0700"},
		"nested restore":     {func(e *rescueEnrollment) { e.RestoreRoot = dirs["vault"] }, "must not overlap"},
		"relative identity":  {func(e *rescueEnrollment) { e.IdentityFile = "identity" }, "absolute normalized"},
		"unknown profile":    {func(e *rescueEnrollment) { e.Profile = "partial" }, "invalid rescue enrollment"},
		"bad destination ID": {func(e *rescueEnrollment) { e.DestinationID = "Has Spaces" }, "invalid rescue enrollment"},
	} {
		e := base
		c.change(&e)
		if _, err := readRescueEnrollment(write(name+".json", e, 0600)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	if _, err := readRescueEnrollment(write("open.json", base, 0644)); err == nil {
		t.Error("accepted an enrollment other users can read")
	}
	extra := filepath.Join(root, "extra.json")
	if err := os.WriteFile(extra, []byte(`{"destinationId":"recovery-test"} {}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRescueEnrollment(extra); err == nil {
		t.Error("accepted an enrollment with two JSON values")
	}
}
