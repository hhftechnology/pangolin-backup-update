//go:build linux

package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func restoredStack(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "restored")
	for name, body := range map[string]string{
		"docker-compose.yml":  "services: {}\n",
		"config/config.yml":   "app: {}\n",
		"config/gerbil.key":   "private\n",
		"config/db/db.sqlite": "db",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestCheckStackOwnerFindsWhatStopsGerbil(t *testing.T) {
	me := uint32(os.Getuid())
	root := restoredStack(t)
	r, err := CheckStackOwner(root, me)
	if err != nil || !r.Ready {
		t.Fatalf("restored stack not ready: %+v %v", r, err)
	}
	// Restored by another user, as in the live retest: every path is listed.
	r, err = CheckStackOwner(root, me+1)
	if err != nil || r.Ready || len(r.WrongOwner) != 7 || r.WrongOwner[0] != "." || !contains(r.WrongOwner, "config/gerbil.key") {
		t.Fatalf("wrong owner not reported: %+v %v", r, err)
	}
	if err := os.Chmod(filepath.Join(root, "config", "gerbil.key"), 0o620); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "config", "link")); err != nil {
		t.Fatal(err)
	}
	r, err = CheckStackOwner(root, me)
	if err != nil || r.Ready || strings.Join(r.Writable, ",") != "config/gerbil.key" || strings.Join(r.Unsafe, ",") != "config/link" {
		t.Fatalf("unsafe entries not reported: %+v %v", r, err)
	}
	for i := range 30 {
		if err := os.WriteFile(filepath.Join(root, "config", fmt.Sprintf("extra-%02d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err = CheckStackOwner(root, me+1)
	if err != nil || len(r.WrongOwner) != maxReportPaths || r.More == 0 || r.Ready {
		t.Fatalf("long report not bounded: %d listed, %d more, %v", len(r.WrongOwner), r.More, err)
	}
	if _, err := CheckStackOwner(filepath.Join(root, "config"), me); err == nil || !strings.Contains(err.Error(), "docker-compose.yml") {
		t.Fatalf("a folder without a Compose file passed: %v", err)
	}
	if _, err := CheckStackOwner(filepath.Join(root, "docker-compose.yml"), me); err == nil {
		t.Fatal("a file passed as the folder")
	}
	if _, err := CheckStackOwner(filepath.Join(root, "missing"), me); err == nil {
		t.Fatal("a missing folder passed")
	}
	// A link given as the folder, even with a trailing slash, is refused.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(restoredStack(t), link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, link + "/", link + "/."} {
		if _, err := CheckStackOwner(path, me); err == nil {
			t.Fatalf("followed the link %s", path)
		}
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
