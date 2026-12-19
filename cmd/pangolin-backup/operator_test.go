package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestComposeOperatorBootstrap(t *testing.T) {
	dir := t.TempDir()
	key, db := filepath.Join(dir, "operator_token"), filepath.Join(dir, "controller.sqlite")
	if err := bootstrapOperator(key, db); err != nil {
		t.Fatal(err)
	}
	first, err := readCredential(key)
	if err != nil || len(first) < 32 {
		t.Fatal("generated password was not usable")
	}
	if info, err := os.Stat(key); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("password is not private")
	}
	if err := os.WriteFile(db, []byte("existing state"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := bootstrapOperator(key, db); err != nil {
		t.Fatal(err)
	}
	if again, err := readCredential(key); err != nil || again != first {
		t.Fatal("restarting changed the credential")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := bootstrapOperator(key, db); err == nil {
		t.Fatal("generated a new password over existing state")
	}
	if _, err := os.Stat(key); !os.IsNotExist(err) {
		t.Fatal("unexpected password file")
	}
	if err := bootstrapOperator(filepath.Join(dir, "missing", "token"), key); err == nil {
		t.Fatal("ignored write failure")
	}
}

func TestComposeOperatorCommandRequiresPrivateTerminal(t *testing.T) {
	controllerEnv(t)
	t.Setenv("PABU_GENERATE_OPERATOR_TOKEN", "1")
	if err := run(t.Context()); err == nil {
		t.Fatal("accepted nonstandard bootstrap paths")
	}
	t.Setenv("PABU_OPERATOR_TOKEN_FILE", "/data/operator_token")
	var out bytes.Buffer
	if err := command(t.Context(), []string{"operator-token"}, &out); err == nil || out.Len() != 0 {
		t.Fatal("allowed password redirection")
	}
}
