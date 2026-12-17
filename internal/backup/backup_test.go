package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func stageFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"config", "empty"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "config", "payload.txt"), []byte("sample content"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func bundle(t *testing.T) ([]byte, Manifest) {
	t.Helper()
	var buf bytes.Buffer
	m, err := Create(&buf, stageFixture(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), m
}

func TestRoundTrip(t *testing.T) {
	blob, original := bundle(t)
	verified, err := Verify(bytes.NewReader(blob), DefaultLimits())
	if err != nil || !reflect.DeepEqual(verified, original) {
		t.Fatalf("verify = %#v, %v; want %#v", verified, err, original)
	}
	dest := filepath.Join(t.TempDir(), "restore")
	restored, err := Restore(bytes.NewReader(blob), dest, DefaultLimits())
	if err != nil || !reflect.DeepEqual(restored, original) {
		t.Fatalf("restore = %#v, %v; want %#v", restored, err, original)
	}
	content, err := os.ReadFile(filepath.Join(dest, "config", "payload.txt"))
	if err != nil || string(content) != "sample content" {
		t.Fatalf("restored file = %q, %v", content, err)
	}
	for _, name := range []string{".env", "empty"} {
		if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range restored.Entries {
		if !entry.Directory && len(entry.SHA256) != 64 {
			t.Fatalf("invalid manifest checksum: %#v", entry)
		}
	}
}

func TestLimits(t *testing.T) {
	root := stageFixture(t)
	ok := Limits{MaxBytes: int64(len("sample content")), MaxFiles: 4}
	var buf bytes.Buffer
	if _, err := Create(&buf, root, ok); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(bytes.NewReader(buf.Bytes()), ok); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		limit Limits
	}{
		{"file count", Limits{MaxBytes: ok.MaxBytes, MaxFiles: 3}},
		{"byte count", Limits{MaxBytes: ok.MaxBytes - 1, MaxFiles: 4}},
		{"invalid limits", Limits{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Create(io.Discard, root, tc.limit); err == nil {
				t.Fatal("Create accepted invalid limits or oversize input")
			}
			if _, err := Verify(bytes.NewReader(buf.Bytes()), tc.limit); err == nil {
				t.Fatal("Verify accepted invalid limits or oversize input")
			}
		})
	}
}

func TestFailedRestoreLeavesNoTree(t *testing.T) {
	blob, _ := bundle(t)
	tampered := alterContents(t, blob)
	badTrailer := bytes.Clone(blob)
	badTrailer[len(badTrailer)-3] ^= 1
	for _, tc := range []struct {
		name   string
		stream []byte
		want   string
	}{
		{"truncated", blob[:len(blob)/2], ""},
		{"gzip footer", badTrailer, "gzip"},
		{"checksum", tampered, "manifest does not match"},
		{"gzip suffix", append(bytes.Clone(blob), 0), "trailing data"},
		{"second member", append(bytes.Clone(blob), blob...), "extra members"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Verify(bytes.NewReader(tc.stream), DefaultLimits())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify error = %v, want substring %q", err, tc.want)
			}
			parent := t.TempDir()
			_, err = Restore(bytes.NewReader(tc.stream), filepath.Join(parent, "restore"), DefaultLimits())
			if err == nil {
				t.Fatal("Restore accepted a damaged backup")
			}
			leftover, err := os.ReadDir(parent)
			if err != nil || len(leftover) != 0 {
				t.Fatalf("restore left output: %v, %v", leftover, err)
			}
		})
	}
}

func alterContents(t *testing.T, blob []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if err := zr.Close(); err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(b, []byte("sample content"))
	if i < 0 {
		t.Fatal("sample content not found")
	}
	b[i] = 'S'
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRestoreDoesNotReplaceExistingDirectory(t *testing.T) {
	blob, _ := bundle(t)
	dest := t.TempDir()
	if _, err := Restore(bytes.NewReader(blob), dest, DefaultLimits()); err == nil {
		t.Fatal("existing destination accepted")
	}
	files, err := os.ReadDir(dest)
	if err != nil || len(files) != 0 {
		t.Fatalf("existing directory changed: %v, %v", files, err)
	}
}

func TestCreateRejectsSymlinkAndEmptyTree(t *testing.T) {
	if _, err := Create(io.Discard, t.TempDir(), DefaultLimits()); err == nil {
		t.Fatal("empty staging accepted")
	}
	root := stageFixture(t)
	if err := os.Symlink(".env", filepath.Join(root, "link")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, err := Create(io.Discard, root, DefaultLimits()); err == nil || !strings.Contains(err.Error(), "link or special") {
		t.Fatalf("symlink error = %v", err)
	}
}

func TestValidateStagingNames(t *testing.T) {
	for _, name := range []string{"config/db.sqlite", ".env", "config/traefik/α.yml"} {
		if !safeName(name) {
			t.Errorf("rejected normal name %q", name)
		}
	}
	for _, name := range []string{".", "", "config//db", "config/./db", "config/:db", "config/invalid\nname", manifestPath, strings.Repeat("a", 256)} {
		if safeName(name) {
			t.Errorf("accepted unsupported name %q", name)
		}
	}
}

func TestInvalidArchiveOrdering(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []*tar.Header
		want    string
	}{
		{"duplicate", []*tar.Header{header("a", tar.TypeReg), header("a", tar.TypeReg)}, "duplicate"},
		{"missing parent", []*tar.Header{header("config/data", tar.TypeReg)}, "parent directory"},
		{"file as parent", []*tar.Header{header("config", tar.TypeReg), header("config/data", tar.TypeReg)}, "parent directory"},
		{"missing manifest", []*tar.Header{header("a", tar.TypeReg)}, "final manifest"},
		{"hard link", []*tar.Header{header("linked", tar.TypeLink)}, "links and special"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var blob bytes.Buffer
			gz := gzip.NewWriter(&blob)
			tw := tar.NewWriter(gz)
			for _, hdr := range tc.headers {
				if err := tw.WriteHeader(hdr); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(tw.Close(), gz.Close()); err != nil {
				t.Fatal(err)
			}
			_, err := Verify(&blob, DefaultLimits())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func header(name string, typ byte) *tar.Header {
	h := &tar.Header{Name: name, Typeflag: typ, Mode: int64(fs.FileMode(0600)), Format: tar.FormatUSTAR}
	if typ == tar.TypeLink {
		h.Linkname = "another-entry"
	}
	return h
}
