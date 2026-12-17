package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHTTPSRescueLauncherRequiresExplicitIsolatedEngineAndAccount(t *testing.T) {
	digest := strings.Repeat("a", 64)
	common := []string{"--source-version", "1.28.3", "--archive", "backup.age", "--identity-file", "identity",
		"--server-secret-file", "server-secret", "--expected-sha256", digest, "--leaf-sha256", digest,
		"--origin", "https://pangolin.fixture.test", "--base-domain", "fixture.test"}
	for _, extra := range [][]string{
		{"--account-sha256", digest}, {"--isolated-local-docker"},
		{"--isolated-local-docker", "--account-sha256", "bad"},
		{"--isolated-local-docker", "--account-sha256", digest, "--destination", "/some/project"},
	} {
		var out bytes.Buffer
		args := append(append([]string(nil), common...), extra...)
		err := httpsRescueCommand(t.Context(), args, &out, true)
		if err == nil || !strings.Contains(err.Error(), "use rehearse-https-rescue") || out.Len() != 0 {
			t.Fatalf("invalid isolated boot options were accepted: %v %s", err, &out)
		}
	}
}
