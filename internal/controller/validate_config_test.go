package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateManagedOptionsLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	opts := ManagedOptions{StatePath: filepath.Join(dir, "controller.sqlite")}
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err != nil {
		t.Fatal(err)
	}
	opts.Inventory.MoveModes = "teleport"
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err == nil {
		t.Fatal("bad move mode accepted")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("validation left %v %v", entries, err)
	}
	// A state folder that does not exist yet falls back to the system temp.
	opts.Inventory.MoveModes = ""
	opts.StatePath = filepath.Join(dir, "missing", "controller.sqlite")
	if err := ValidateManagedOptions(files, Overview{}, secret, "", opts); err != nil {
		t.Fatal(err)
	}
}

func TestMoveChecksShape(t *testing.T) {
	route := `{"hostname":"app.example.com","path":"/","sha256":"` + strings.Repeat("a", 64) + `"}`
	if !validMoveChecksShape(`{"dashboard":"pangolin.example.com","routes":[` + route + `]}`) {
		t.Fatal("valid roster refused")
	}
	for _, bad := range []string{
		`{}`, `{"dashboard":"","routes":[` + route + `]}`, `{"dashboard":"d","routes":[]}`,
		`{"dashboard":"d","routes":[` + route + `],"extra":1}`,
		`{"dashboard":"d","routes":[` + strings.Repeat(route+",", 8) + route + `]}`,
	} {
		if validMoveChecksShape(bad) {
			t.Fatalf("%s accepted", bad)
		}
	}
}
