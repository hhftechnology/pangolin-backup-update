package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarEntry struct {
	name string
	kind byte
	body string
}

func stackTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o644, Size: int64(len(e.body))}
		if e.kind != tar.TypeReg {
			h.Size = 0
		}
		if e.kind == tar.TypeSymlink {
			h.Linkname = "/etc/passwd"
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func goodStack() []tarEntry {
	return []tarEntry{
		{"./", tar.TypeDir, ""},
		{"docker-compose.yml", tar.TypeReg, "services: {}\n"},
		{".env", tar.TypeReg, "A=1\n"},
		{"config/", tar.TypeDir, ""},
		{"config/config.yml", tar.TypeReg, "app: {}\n"},
		{"config/letsencrypt/", tar.TypeDir, ""},
		{"config/letsencrypt/acme.json", tar.TypeReg, "{}"},
	}
}

func stackStage(t *testing.T) string {
	t.Helper()
	stage := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stage, "config", "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	return stage
}

func TestExtractStackFilesBuildsARecoveryBundle(t *testing.T) {
	stage := stackStage(t)
	if err := ExtractStackFiles(context.Background(), bytes.NewReader(stackTar(t, goodStack()...)), stage, 1<<20, 20); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"docker-compose.yml": "services: {}\n", ".env": "A=1\n", "config/letsencrypt/acme.json": "{}"} {
		got, err := os.ReadFile(filepath.Join(stage, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
		info, err := os.Stat(filepath.Join(stage, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s is not private: %v", name, err)
		}
	}
}

func TestExtractStackFilesRefusesUnsafeStreams(t *testing.T) {
	with := func(extra ...tarEntry) []tarEntry { return append(goodStack(), extra...) }
	without := func(drop string) []tarEntry {
		var out []tarEntry
		for _, e := range goodStack() {
			if e.name != drop {
				out = append(out, e)
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		entries  []tarEntry
		maxBytes int64
		maxFiles int
	}{
		"symlink":          {with(tarEntry{"config/link", tar.TypeSymlink, ""}), 1 << 20, 20},
		"database":         {with(tarEntry{"config/db/db.sqlite", tar.TypeReg, "x"}), 1 << 20, 20},
		"outside":          {with(tarEntry{"../escape", tar.TypeReg, "x"}), 1 << 20, 20},
		"absolute":         {with(tarEntry{"/etc/cron.d/x", tar.TypeReg, "x"}), 1 << 20, 20},
		"other file":       {with(tarEntry{"notes.txt", tar.TypeReg, "x"}), 1 << 20, 20},
		"repeated":         {with(tarEntry{".env", tar.TypeReg, "B=2\n"}), 1 << 20, 20},
		"too large":        {goodStack(), 8, 20},
		"too many":         {goodStack(), 1 << 20, 3},
		"no compose file":  {without("docker-compose.yml"), 1 << 20, 20},
		"no config file":   {without("config/config.yml"), 1 << 20, 20},
		"orphan file":      {[]tarEntry{{"config/missing/x.yml", tar.TypeReg, "x"}}, 1 << 20, 20},
		"file over folder": {append([]tarEntry{{"config", tar.TypeReg, "x"}}, goodStack()...), 1 << 20, 20},
	} {
		t.Run(name, func(t *testing.T) {
			err := ExtractStackFiles(context.Background(), bytes.NewReader(stackTar(t, c.entries...)), stackStage(t), c.maxBytes, c.maxFiles)
			if !errors.Is(err, ErrStackFiles) {
				t.Fatalf("accepted: %v", err)
			}
		})
	}
	if err := ExtractStackFiles(context.Background(), strings.NewReader("not a tar stream at all, but long enough to be read as a header block"), stackStage(t), 1<<20, 20); !errors.Is(err, ErrStackFiles) {
		t.Fatalf("garbage accepted: %v", err)
	}
	if err := ExtractStackFiles(context.Background(), bytes.NewReader(nil), filepath.Join(t.TempDir(), "missing"), 1<<20, 20); err == nil {
		t.Fatal("missing stage accepted")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ExtractStackFiles(canceled, bytes.NewReader(stackTar(t, goodStack()...)), stackStage(t), 1<<20, 20); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}
