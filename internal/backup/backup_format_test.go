package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarItem struct {
	hdr  *tar.Header
	body []byte
}

func archiveOf(t *testing.T, items []tarItem, after func(*bytes.Buffer)) *bytes.Buffer {
	t.Helper()
	var blob bytes.Buffer
	gz := gzip.NewWriter(&blob)
	tw := tar.NewWriter(gz)
	for _, item := range items {
		if err := tw.WriteHeader(item.hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(item.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	if after != nil {
		after(&blob)
	}
	return &blob
}

func fileItem(name, body string) tarItem {
	h := header(name, tar.TypeReg)
	h.Size = int64(len(body))
	return tarItem{h, []byte(body)}
}

func manifestItem(t *testing.T, m Manifest) tarItem {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	h := header(manifestPath, tar.TypeReg)
	h.Size = int64(len(data))
	return tarItem{h, data}
}

func TestVerifyRejectsMalformedArchives(t *testing.T) {
	good := fileItem("a", "hello")
	sum := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	right := Manifest{Version: 1, Entries: []Entry{{Path: "a", Size: 5, Mode: 0600, SHA256: sum}}}
	wrong := Manifest{Version: 1, Entries: []Entry{{Path: "a", Size: 5, Mode: 0600, SHA256: strings.Repeat("0", 64)}}}
	pax := fileItem("b", "x")
	pax.hdr.Format = tar.FormatPAX
	pax.hdr.PAXRecords = map[string]string{"comment": "pax"}
	wide := fileItem("c", "x")
	wide.hdr.Mode = 04755
	symlink := header("d", tar.TypeSymlink)
	symlink.Linkname = "a"
	firstManifest := manifestItem(t, right)
	dirManifest := manifestItem(t, right)
	dirManifest.hdr.Typeflag = tar.TypeDir
	dirManifest.hdr.Size = 0
	dirManifest.body = nil
	cases := map[string]struct {
		items []tarItem
		after func(*bytes.Buffer)
		want  string
	}{
		"not gzip":           {nil, func(b *bytes.Buffer) { b.Reset(); b.WriteString("plain text") }, "gzip"},
		"pax header":         {[]tarItem{pax}, nil, "unsupported backup header"},
		"setuid mode":        {[]tarItem{wide}, nil, "unsupported backup header"},
		"manifest first":     {[]tarItem{firstManifest}, nil, "invalid backup manifest header"},
		"manifest directory": {[]tarItem{good, dirManifest}, nil, "invalid backup manifest header"},
		"symlink":            {[]tarItem{{symlink, nil}}, nil, "links and special"},
		"unsafe name":        {[]tarItem{fileItem("../escape", "x")}, nil, "invalid backup path"},
		"manifest mismatch":  {[]tarItem{good, manifestItem(t, wrong)}, nil, "does not match"},
		"trailing data":      {[]tarItem{good, manifestItem(t, right)}, func(b *bytes.Buffer) { b.WriteString("junk") }, "gzip"},
		"entry after":        {[]tarItem{good, manifestItem(t, right), fileItem("late", "x")}, nil, "entries after final manifest"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Verify(archiveOf(t, c.items, c.after), DefaultLimits())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
	if m, err := Verify(archiveOf(t, []tarItem{good, manifestItem(t, right)}, nil), DefaultLimits()); err != nil || len(m.Entries) != 1 {
		t.Fatalf("well-formed archive: %v", err)
	}
	if _, err := Verify(archiveOf(t, []tarItem{fileItem("big", "0123456789")}, nil), Limits{MaxBytes: 4, MaxFiles: 10}); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("byte limit: %v", err)
	}
	if _, err := Verify(archiveOf(t, []tarItem{good, fileItem("b", "x")}, nil), Limits{MaxBytes: 100, MaxFiles: 1}); err == nil || !strings.Contains(err.Error(), "too many entries") {
		t.Fatalf("file limit: %v", err)
	}
	if _, err := Verify(archiveOf(t, []tarItem{good}, nil), Limits{}); err == nil {
		t.Fatal("zero limits accepted")
	}
}

func TestScanTreeManifestChecksTheTree(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := scanTreeManifest(ctx, dir, DefaultLimits())
	if err != nil || len(m.Entries) != 1 || m.Entries[0].Path != "a" {
		t.Fatalf("scan %+v %v", m, err)
	}
	if _, err := scanTreeManifest(ctx, filepath.Join(dir, "a"), DefaultLimits()); err == nil {
		t.Fatal("a file was scanned as a tree")
	}
	if _, err := scanTreeManifest(ctx, filepath.Join(dir, "missing"), DefaultLimits()); err == nil {
		t.Fatal("missing tree scanned")
	}
	if _, err := scanTreeManifest(ctx, dir, Limits{}); err == nil {
		t.Fatal("zero limits accepted")
	}
	if _, err := scanTreeManifest(ctx, dir, Limits{MaxBytes: 2, MaxFiles: 10}); err == nil {
		t.Fatal("byte limit ignored")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := scanTreeManifest(cancelled, dir, DefaultLimits()); err == nil {
		t.Fatal("cancelled scan finished")
	}
	if err := os.Symlink("a", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanTreeManifest(ctx, dir, DefaultLimits()); err == nil {
		t.Fatal("symlink in the tree accepted")
	}
}
