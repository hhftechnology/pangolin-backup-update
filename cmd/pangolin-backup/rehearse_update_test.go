package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
)

func TestSQLiteRehearsalRequiresExplicitEngineAndSupportedVersionPair(t *testing.T) {
	digest := strings.Repeat("a", 64)
	required := []string{"--archive", "archive.age", "--identity-file", "recovery.identity",
		"--expected-sha256", digest, "--account-sha256", digest}
	for _, flags := range [][]string{
		{"--source-version", "1.28.2", "--target-version", "1.28.3"},
		{"--isolated-local-docker", "--source-version", "1.28.1", "--target-version", "1.28.3"},
		{"--isolated-local-docker", "--source-version", "1.28.3", "--target-version", "1.28.2"},
		{"--isolated-local-docker", "--source-version", "1.28.2", "--target-version", "latest"},
	} {
		var out bytes.Buffer
		err := rehearseSQLiteUpdate(t.Context(), append(flags, required...), &out,
			func(context.Context, io.ReadSeeker, string, string, string) (rescueboot.Rehearsal, error) {
				t.Fatal("invoked Docker rehearsal without the supported isolated profile")
				return rescueboot.Rehearsal{}, nil
			})
		if err == nil || !strings.Contains(err.Error(), "use rehearse-sqlite-update") || out.Len() != 0 {
			t.Fatalf("unexpected result for unsupported flags: %v %s", err, &out)
		}
	}
}
