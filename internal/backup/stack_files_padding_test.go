package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gnuPadded pads a Go-written archive to whole records, as GNU tar does.
func gnuPadded(b []byte, record int) []byte {
	if rem := len(b) % record; rem != 0 {
		b = append(b, make([]byte, record-rem)...)
	}
	return b
}

func TestExtractStackFilesAcceptsRecordPadding(t *testing.T) {
	odd := strings.Repeat("x", 777)
	for _, record := range []int{512, 10240, 20 * 512 * 8} {
		stage := stackStage(t)
		entries := append(goodStack(), tarEntry{"config/odd.txt", tar.TypeReg, odd})
		data := gnuPadded(stackTar(t, entries...), record)
		if err := ExtractStackFiles(context.Background(), bytes.NewReader(data), stage, 1<<20, 20); err != nil {
			t.Fatalf("record %d: %v", record, err)
		}
		if got, _ := os.ReadFile(filepath.Join(stage, "config", "odd.txt")); string(got) != odd {
			t.Fatalf("record %d: odd file not copied", record)
		}
	}
}

func TestExtractStackFilesReadsAGNUTarStream(t *testing.T) {
	gnu, err := exec.LookPath("tar")
	if err != nil {
		t.Skip("tar is not installed")
	}
	if out, err := exec.Command(gnu, "--version").Output(); err != nil || !strings.Contains(string(out), "GNU tar") {
		t.Skip("GNU tar is not installed")
	}
	src := t.TempDir()
	big := make([]byte, 3<<20+123)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"docker-compose.yml":     []byte("services: {}\n"),
		".env":                   []byte("A=1\n"),
		"config/config.yml":      []byte("app: {}\n"),
		"config/key":             []byte(strings.Repeat("k", 513)),
		"config/traefik/big.bin": big,
		"config/db/db.sqlite":    []byte("live database, never copied"),
	}
	for name, body := range files {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The same command the helper runs, with GNU tar's default blocking.
	cmd := exec.Command(gnu, "-cf", "-", "--exclude=config/db", "docker-compose.yml", "config", ".env")
	cmd.Dir = src
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out)%10240 != 0 {
		t.Fatalf("tar did not pad to its default record: %d bytes", len(out))
	}
	stage := stackStage(t)
	if err := ExtractStackFiles(context.Background(), bytes.NewReader(out), stage, 8<<20, 20); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(stage, "config", "traefik", "big.bin")); !bytes.Equal(got, big) {
		t.Fatal("large file did not round-trip")
	}
	if _, err := os.Stat(filepath.Join(stage, "config", "db", "db.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("live database was copied")
	}
	// Truncated anywhere before the end marker, the same stream fails closed.
	for _, cut := range []int{len(out) / 3, len(out) - 10240 - 700} {
		if err := ExtractStackFiles(context.Background(), bytes.NewReader(out[:cut]), stackStage(t), 8<<20, 20); !errors.Is(err, ErrStackFiles) {
			t.Fatalf("cut at %d accepted: %v", cut, err)
		}
	}
}

func TestExtractStackFilesRefusesBadEndings(t *testing.T) {
	full := stackTar(t, goodStack()...)
	noMarker := full[:len(full)-1024]
	if !bytes.Equal(full[len(full)-1024:], make([]byte, 1024)) {
		t.Fatal("test archive has no end marker")
	}
	nonzero := append(gnuPadded(append([]byte{}, full...), 10240)[:len(full)+100], 'x')
	tooLong := append(append([]byte{}, full...), make([]byte, maxTarPadding+1)...)
	lateErr := io.MultiReader(bytes.NewReader(gnuPadded(append([]byte{}, full...), 10240)), errReader{errors.New("ssh: exit status 2")})
	for name, r := range map[string]io.Reader{
		"no end marker":     bytes.NewReader(noMarker),
		"nonzero tail":      bytes.NewReader(nonzero),
		"padding too long":  bytes.NewReader(tooLong),
		"late sender error": lateErr,
		"empty":             bytes.NewReader(nil),
	} {
		if err := ExtractStackFiles(context.Background(), r, stackStage(t), 1<<20, 20); !errors.Is(err, ErrStackFiles) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := drainTarPadding(ctx, bytes.NewReader(nil)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled drain: %v", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestExtractStackFilesNamesTheSizeLimit(t *testing.T) {
	err := ExtractStackFiles(context.Background(), bytes.NewReader(stackTar(t, goodStack()...)), stackStage(t), 4, 20)
	if !errors.Is(err, ErrStackFiles) || !errors.Is(err, ErrStackTooLarge) {
		t.Fatalf("over the byte limit: %v", err)
	}
	err = ExtractStackFiles(context.Background(), bytes.NewReader(stackTar(t, goodStack()...)), stackStage(t), 1<<20, 2)
	if !errors.Is(err, ErrStackTooLarge) {
		t.Fatalf("over the file limit: %v", err)
	}
	err = ExtractStackFiles(context.Background(), bytes.NewReader(stackTar(t, tarEntry{"../x", tar.TypeReg, "x"})), stackStage(t), 1<<20, 20)
	if !errors.Is(err, ErrStackFiles) || errors.Is(err, ErrStackTooLarge) {
		t.Fatalf("unsafe name read as a size problem: %v", err)
	}
}
