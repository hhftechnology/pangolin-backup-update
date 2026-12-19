package rescueboot

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func guardTar(t *testing.T, entries []tar.Header, body string) *tar.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, h := range entries {
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := w.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return tar.NewReader(&buf)
}

func TestExtractGuardTarWritesOnlyPluginFiles(t *testing.T) {
	root := crowdSecBouncerArchiveRoot
	dest := t.TempDir()
	stream := guardTar(t, []tar.Header{
		{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "x"}},
		{Name: root + "/", Typeflag: tar.TypeDir, Mode: 0755},
		{Name: root + "/pkg/", Typeflag: tar.TypeDir, Mode: 0755},
		{Name: root + "/pkg/plugin.go", Typeflag: tar.TypeReg, Mode: 0644},
		{Name: root + "/go.mod", Typeflag: tar.TypeReg, Mode: 0644},
	}, "package plugin")
	if err := extractGuardTar(dest, stream); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pkg/plugin.go", "go.mod"} {
		info, err := os.Stat(filepath.Join(dest, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("%s not written privately: %v", name, err)
		}
	}
	if err := extractGuardTar(t.TempDir(), guardTar(t, []tar.Header{{Name: root + "/", Typeflag: tar.TypeDir}}, "")); err == nil || !strings.Contains(err.Error(), "no regular files") {
		t.Fatalf("empty archive: %v", err)
	}
	if err := extractGuardTar(t.TempDir(), guardTar(t, []tar.Header{{Name: "other/file", Typeflag: tar.TypeReg}}, "x")); err == nil {
		t.Fatal("file outside the plugin root accepted")
	}
	if err := extractGuardTar(t.TempDir(), tar.NewReader(strings.NewReader(strings.Repeat("x", 1024)))); err == nil {
		t.Fatal("corrupt archive accepted")
	}
	big := guardTar(t, []tar.Header{{Name: root + "/big", Typeflag: tar.TypeReg}}, strings.Repeat("x", 4<<20+1))
	if err := extractGuardTar(t.TempDir(), big); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatalf("oversized entry: %v", err)
	}
	dup := t.TempDir()
	if err := extractGuardTar(dup, guardTar(t, []tar.Header{{Name: root + "/a", Typeflag: tar.TypeReg}, {Name: root + "/a", Typeflag: tar.TypeReg}}, "x")); err == nil {
		t.Fatal("duplicate file replaced")
	}
	if err := stagePinnedBouncer(nil, t.TempDir()); err == nil {
		t.Fatal("empty bouncer accepted")
	}
}

func TestStageGuardInputs(t *testing.T) {
	var calls []string
	fail := ""
	compose := func(_ context.Context, _ time.Duration, in io.Reader, args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		calls = append(calls, call)
		if in != nil {
			_, _ = io.Copy(io.Discard, in)
		}
		if fail != "" && strings.Contains(call, fail) {
			return nil, errors.New("refused")
		}
		return nil, nil
	}
	if err := stageGuardInputs(context.Background(), compose, []byte("ca"), "bouncer-key"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 || !strings.Contains(calls[0], "-T guard") {
		t.Fatalf("calls %v", calls)
	}
	fail = "pabu-bouncer.pending"
	if err := stageGuardInputs(context.Background(), compose, []byte("ca"), "bouncer-key"); err == nil || !strings.Contains(err.Error(), "bouncer key") {
		t.Fatalf("key staging failure: %v", err)
	}
	fail = "guard-control"
	if err := stageGuardInputs(context.Background(), compose, []byte("ca"), "bouncer-key"); err == nil || !strings.Contains(err.Error(), "trusted CA") {
		t.Fatalf("CA staging failure: %v", err)
	}
	if err := verifyGuard(context.Background(), compose, "::bad", "pin", "marker"); err == nil {
		t.Fatal("bad origin accepted")
	}
}
