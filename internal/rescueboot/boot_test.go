package rescueboot

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBootUsesOnlyDisposableConfigAndNoNetwork(t *testing.T) {
	root := t.TempDir()
	prepared, config := filepath.Join(root, "prepared"), filepath.Join(root, "isolated")
	if err := os.MkdirAll(filepath.Join(prepared, "config", "db"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"config/config.yml": "archived secret placeholder", "compose.yaml": "not for execution", "config/db/db.sqlite": "database fixture",
	} {
		if err := os.WriteFile(filepath.Join(prepared, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := stageConfig(prepared, config)
	if err != nil || db != filepath.Join(config, "db", "db.sqlite") {
		t.Fatalf("could not stage expected database: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(config, "config.yml"))
	if err != nil || !strings.Contains(string(body), "pangolin.boot.invalid") || strings.Contains(string(body), "archived secret") {
		t.Fatalf("boot did not use its generated config: %v", err)
	}
	args := createArgs("disposable-test", config, "1000:1000", Image)
	for _, required := range []string{
		"--network=none", "--pull=never", "--cap-drop=ALL", "--log-driver=none", "--security-opt=no-new-privileges=true",
		"type=bind,source=" + config + ",target=/app/config", Image, "1000:1000",
	} {
		if !slices.Contains(args, required) {
			t.Errorf("boot is missing %s", required)
		}
	}
	for _, arg := range args {
		if strings.Contains(arg, prepared) || strings.HasPrefix(arg, "--publish") || arg == "-p" || arg == "--privileged" {
			t.Fatalf("boot grants unexpected access: %s", arg)
		}
	}
}

func TestAccountCheckRequiresIndependentID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `CREATE TABLE "user" (id TEXT PRIMARY KEY); INSERT INTO "user" VALUES ('known');`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("could not prepare the account fixture: %v %v", err, closeErr)
	}
	expected := sha256.Sum256([]byte("known"))
	if err := checkAccount(t.Context(), path, hex.EncodeToString(expected[:])); err != nil {
		t.Fatal(err)
	}
	if err := checkAccount(t.Context(), path, strings.Repeat("0", 64)); err == nil {
		t.Fatal("an unrelated database account was accepted")
	}
}
