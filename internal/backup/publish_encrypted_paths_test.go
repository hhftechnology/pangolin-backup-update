package backup

import (
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func TestPublishEncryptedRefusesUnsafeLocations(t *testing.T) {
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := identity.Recipient().String()
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "compose.yaml"), []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shared := t.TempDir()
	if err := os.Chmod(shared, 0777); err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()
	if err := os.Chmod(vault, 0700); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ stage, output string }{
		"missing stage":  {filepath.Join(stage, "gone"), filepath.Join(vault, "a.age")},
		"missing parent": {stage, filepath.Join(vault, "absent", "a.age")},
		"inside stage":   {stage, filepath.Join(stage, "a.age")},
		"shared parent":  {stage, filepath.Join(shared, "a.age")},
	} {
		if _, err := PublishEncryptedDetailed(t.Context(), c.stage, c.output, DefaultLimits(), recipient); err == nil {
			t.Errorf("%s: published an archive", name)
		}
	}
	entries, err := os.ReadDir(vault)
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused publishes left files in the vault: %v %v", entries, err)
	}
	digest, err := PublishEncryptedWithDigest(t.Context(), stage, filepath.Join(vault, "a.age"), DefaultLimits(), recipient)
	if err != nil || len(digest) != 64 {
		t.Fatalf("publish failed: %q %v", digest, err)
	}
	if _, err := PublishEncryptedWithDigest(t.Context(), stage, filepath.Join(vault, "a.age"), DefaultLimits(), recipient); err == nil {
		t.Fatal("replaced an existing archive")
	}
	if err := PublishEncrypted(t.Context(), stage, filepath.Join(vault, "b.age"), DefaultLimits(), "not-a-recipient"); err == nil {
		t.Fatal("published with an unusable recipient")
	}
}
