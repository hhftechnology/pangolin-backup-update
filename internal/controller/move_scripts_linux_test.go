//go:build linux

package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

func TestStackVars(t *testing.T) {
	if got := stackVars("/srv/stacks/pangolin"); got != "S=/srv/stacks/pangolin P=/srv/stacks N=pangolin\nexport S P N\n" {
		t.Fatalf("vars %q", got)
	}
	if got := stackVars("/srv/x y"); got != stackVars(hostcheck.DefaultStack) {
		t.Fatalf("invalid folder reached the script: %q", got)
	}
}

// runMoveScript runs one of the move's fixed scripts the way moveSSH does,
// without sudo, with a fake docker on PATH.
// Its docker prints the Compose file in FAKE_COMPOSE for docker compose
// config, and the four services as running.
func runMoveScript(t *testing.T, stack, script string, in []byte, env ...string) (string, error) {
	t.Helper()
	bin := t.TempDir()
	fake := `#!/bin/sh
case "$*" in
  *"config --format json"*) if [ -n "${FAKE_COMPOSE:-}" ]; then cat "$FAKE_COMPOSE"; else echo "{}"; fi;;
  *"config --services"*|*"ps --status running --services"*) printf "crowdsec\ngerbil\npangolin\ntraefik\n";;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-euo", "pipefail", "-c", stackVars(stack)+"umask 077\n"+script)
	cmd.Env = append(append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH")), env...)
	cmd.Stdin = bytes.NewReader(in)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestMoveScriptsCopyAStackOutsideOpt(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	from, to := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(from, "pangolin"), filepath.Join(to, "pangolin")
	if !hostcheck.ValidStackPath(src) || !hostcheck.ValidStackPath(dst) {
		t.Skip("temporary folders are not plain paths")
	}
	if err := os.MkdirAll(filepath.Join(src, "config", "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "config", "db", "db.sqlite"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, err := runMoveScript(t, src, backupSource, nil)
	if err != nil || !isRetentionDigest(sum) {
		t.Fatalf("backup %q %v", sum, err)
	}
	archive, err := os.ReadFile(filepath.Join(from, ".pabu-source", "stack.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := runMoveScript(t, src, readBackup, nil); err != nil || got != strings.TrimSpace(string(archive)) {
		t.Fatalf("read backup: %v", err)
	}
	// The destination receives the same folder path as the source. Point S at
	// a second folder here, as the destination would have it.
	received, err := runMoveScript(t, dst, receiveBackup, archive)
	if err != nil || received != sum {
		t.Fatalf("receive %q %v", received, err)
	}
	if _, err := runMoveScript(t, dst, installBackup, nil); err != nil {
		t.Fatalf("install: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "config", "db", "db.sqlite")); err != nil || string(data) != "data" {
		t.Fatalf("installed stack: %q %v", data, err)
	}
	if _, err := runMoveScript(t, dst, installBackup, nil); err == nil {
		t.Fatal("installed over an existing stack")
	}
	if _, err := runMoveScript(t, src, backupSource, nil); err == nil {
		t.Fatal("overwrote an earlier source backup")
	}
}

// An env_file named by its final path exists on the destination only after
// the install's mv, so the link check before it must not load env files. This
// runs the real docker compose config, which needs no Docker daemon.
func TestMoveInstallsAStackWithAnAbsoluteEnvFile(t *testing.T) {
	for _, tool := range []string{"bash", "python3", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose unavailable")
	}
	from, to := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(from, "pangolin"), filepath.Join(to, "pangolin")
	if !hostcheck.ValidStackPath(src) || !hostcheck.ValidStackPath(dst) {
		t.Skip("temporary folders are not plain paths")
	}
	compose := "services:\n  pangolin:\n    image: fosrl/pangolin:1.0.0\n    env_file: " + filepath.Join(dst, "pangolin.env") +
		"\n    volumes:\n      - ./config:/app/config\n"
	for name, body := range map[string]string{"docker-compose.yml": compose, "pangolin.env": "A=1\n", "config/db/db.sqlite": "data"} {
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runMoveScript(t, src, backupSource, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := os.ReadFile(filepath.Join(from, ".pabu-source", "stack.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runMoveScript(t, dst, receiveBackup, archive); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-euo", "pipefail", "-c", stackVars(dst)+"umask 077\n"+installBackup)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "pangolin.env")); err != nil || string(data) != "A=1\n" {
		t.Fatalf("installed env file: %q %v", data, err)
	}
}

// stockCrowdSecStack writes a stack whose CrowdSec folders hold the links
// the stock image makes, and the Compose file docker compose config would
// print for it at folder.
func stockCrowdSecStack(t *testing.T, stack, folder string) string {
	t.Helper()
	for name, body := range map[string]string{
		"docker-compose.yml":  "services: {}\n",
		"config/db/db.sqlite": "data",
		"config/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml": "parser",
		"config/crowdsec/db/crowdsec.db":                                     "decisions",
	} {
		p := filepath.Join(stack, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for at, target := range map[string]string{
		"config/crowdsec/parsers/s01-parse/sshd-logs.yaml": "/etc/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml",
		"config/crowdsec/db/GeoLite2-City.mmdb":            "/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb",
	} {
		p := filepath.Join(stack, at)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	bind := func(source, target string) map[string]string {
		return map[string]string{"type": "bind", "source": filepath.Join(folder, source), "target": target}
	}
	compose, err := json.Marshal(map[string]any{
		"name": "pangolin",
		"services": map[string]any{
			"pangolin": map[string]any{"image": "fosrl/pangolin", "volumes": []any{bind("config", "/app/config")}},
			"gerbil":   map[string]any{"image": "fosrl/gerbil"},
			"traefik":  map[string]any{"image": "traefik"},
			"crowdsec": map[string]any{"image": "crowdsecurity/crowdsec:v1.8.3", "volumes": []any{
				bind("config/crowdsec", "/etc/crowdsec"), bind("config/crowdsec/db", "/var/lib/crowdsec/data"),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "compose.json")
	if err := os.WriteFile(f, compose, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// requireLinkTar skips when the tar on PATH does not unpack links that point
// outside the folder as links, as GNU tar does on a VPS. Some sandboxes wrap
// tar to save such links as plain files.
func requireLinkTar(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "python3", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	d := t.TempDir()
	if err := os.Symlink("/staging/probe", filepath.Join(d, "l")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(d, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", `tar -C "$1" -cf - l | tar -C "$2" -xf - 2>/dev/null`, "bash", d, out)
	if err := cmd.Run(); err != nil {
		t.Skip("tar unavailable")
	}
	if target, err := os.Readlink(filepath.Join(out, "l")); err != nil || target != "/staging/probe" {
		t.Skip("the tar on PATH does not unpack outside links as links")
	}
}

// F12: the source check accepts CrowdSec's own links and stops at any other
// link with exit 3, before the move stops anything.
func TestMoveSourceCheckLinks(t *testing.T) {
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	src := filepath.Join(t.TempDir(), "pangolin")
	if !hostcheck.ValidStackPath(src) {
		t.Skip("temporary folders are not plain paths")
	}
	compose := "FAKE_COMPOSE=" + stockCrowdSecStack(t, src, src)
	if size, err := runMoveScript(t, src, sourceCheck, nil, compose); err != nil || size == "" {
		t.Fatalf("source check refused the stock CrowdSec stack: %q %v", size, err)
	}
	if err := os.Symlink("/etc/shadow", filepath.Join(src, "config/crowdsec/parsers/shadow")); err != nil {
		t.Fatal(err)
	}
	_, err := runMoveScript(t, src, sourceCheck, nil, compose)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("source check with an outside link: %v, want exit 3", err)
	}
}

// F12: a stock CrowdSec stack moves with its own links intact.
func TestMoveKeepsStockCrowdSecLinks(t *testing.T) {
	requireLinkTar(t)
	from, to := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(from, "pangolin"), filepath.Join(to, "pangolin")
	if !hostcheck.ValidStackPath(src) || !hostcheck.ValidStackPath(dst) {
		t.Skip("temporary folders are not plain paths")
	}
	srcCompose := "FAKE_COMPOSE=" + stockCrowdSecStack(t, src, src)
	if size, err := runMoveScript(t, src, sourceCheck, nil, srcCompose); err != nil || size == "" {
		t.Fatalf("source check refused the stock CrowdSec stack: %q %v", size, err)
	}
	sum, err := runMoveScript(t, src, backupSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := os.ReadFile(filepath.Join(from, ".pabu-source", "stack.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if received, err := runMoveScript(t, dst, receiveBackup, archive); err != nil || received != sum {
		t.Fatalf("receive %q %v", received, err)
	}
	// docker compose config in the staged copy prints the final folder here.
	dstCompose := "FAKE_COMPOSE=" + stockCrowdSecStack(t, t.TempDir(), dst)
	if _, err := runMoveScript(t, dst, installBackup, nil, dstCompose); err != nil {
		t.Fatalf("install: %v", err)
	}
	for at, want := range map[string]string{
		"config/crowdsec/parsers/s01-parse/sshd-logs.yaml": "/etc/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml",
		"config/crowdsec/db/GeoLite2-City.mmdb":            "/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb",
	} {
		if got, err := os.Readlink(filepath.Join(dst, at)); err != nil || got != want {
			t.Errorf("%s -> %q %v, want %q", at, got, err, want)
		}
	}

}

// The destination checks the received copy again before it takes the
// stack's place, so a link that slipped into the archive never lands.
func TestMoveInstallRefusesUnsupportedLinks(t *testing.T) {
	requireLinkTar(t)
	from, to := t.TempDir(), t.TempDir()
	src, dst := filepath.Join(from, "pangolin"), filepath.Join(to, "pangolin")
	if !hostcheck.ValidStackPath(src) || !hostcheck.ValidStackPath(dst) {
		t.Skip("temporary folders are not plain paths")
	}
	stockCrowdSecStack(t, src, src)
	if err := os.Symlink("../../../../../../etc/hostname", filepath.Join(src, "config/crowdsec/parsers/h")); err != nil {
		t.Fatal(err)
	}
	if _, err := runMoveScript(t, src, backupSource, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := os.ReadFile(filepath.Join(from, ".pabu-source", "stack.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runMoveScript(t, dst, receiveBackup, archive); err != nil {
		t.Fatal(err)
	}
	dstCompose := "FAKE_COMPOSE=" + stockCrowdSecStack(t, t.TempDir(), dst)
	_, err = runMoveScript(t, dst, installBackup, nil, dstCompose)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("install with an outside link: %v, want exit 3", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused copy took the stack's place: %v", err)
	}
}
