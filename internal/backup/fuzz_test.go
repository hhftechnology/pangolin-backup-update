package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func FuzzReadTar(f *testing.F) {
	// Seed with a valid gzip-compressed backup archive containing a small file.
	dir := f.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("hello-pabu"), 0600); err != nil {
		f.Fatal(err)
	}
	var valid bytes.Buffer
	limits := Limits{MaxBytes: 1 << 20, MaxFiles: 64}
	if _, err := Create(&valid, dir, limits); err != nil {
		f.Fatal(err)
	}
	f.Add(valid.Bytes())
	f.Add([]byte{})
	f.Add([]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00})

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = Verify(bytes.NewReader(data), limits)
	})
}
