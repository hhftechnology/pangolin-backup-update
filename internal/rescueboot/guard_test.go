package rescueboot

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGuardArchiveRejectsUnpinnedAndUnsafeEntries(t *testing.T) {
	if err := stagePinnedBouncer([]byte("not the approved plugin"), t.TempDir()); err == nil {
		t.Fatal("accepted unpinned code")
	}
	for _, entry := range []tar.Header{
		{Name: crowdSecBouncerArchiveRoot + "/../outside", Typeflag: tar.TypeReg},
		{Name: crowdSecBouncerArchiveRoot + "/linked", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: crowdSecBouncerArchiveRoot + "/hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
	} {
		var body bytes.Buffer
		w := tar.NewWriter(&body)
		if err := w.WriteHeader(&entry); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := extractGuardTar(dir, tar.NewReader(&body)); err == nil {
			t.Fatal("accepted unexpected source archive entry")
		}
		if _, err := os.Lstat(filepath.Join(dir, "linked")); !os.IsNotExist(err) {
			t.Fatal("wrote an unexpected link")
		}
	}
}
