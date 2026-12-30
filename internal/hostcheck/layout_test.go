package hostcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// probeLayout runs the probe against a fake Pangolin folder with a fake
// docker that reports Compose version and config.
func probeLayout(t *testing.T, files []string, config string) Facts {
	t.Helper()
	return probeLayoutWith(t, files, config, nil)
}

// probeLayoutWith runs prepare on the fake Pangolin folder before the probe.
func probeLayoutWith(t *testing.T, files []string, config string, prepare func(stack string)) Facts {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	dir := t.TempDir()
	for _, name := range []string{"sed", "head", "tr", "awk", "grep", "sh", "python3", "cat"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skip(name + " is not installed")
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	docker := `case "$*" in
info) exit 0;;
"compose version --short") echo v2.40.3;;
"compose version") echo "Docker Compose version v2.40.3";;
"compose start --help") echo "Usage: docker compose start [SERVICE...]";;
*" config --format json") echo "$*" > ./compose-args; cat ./compose-config.json;;
*) exit 1;;
esac`
	for name, body := range map[string]string{"id": "echo 1000", "docker": docker} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stack := filepath.Join(dir, "opt", "pangolin")
	if err := os.MkdirAll(filepath.Join(stack, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(stack, name), []byte("services: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if prepare != nil {
		prepare(stack)
	}
	config = strings.ReplaceAll(config, "STACK", stack)
	if err := os.WriteFile(filepath.Join(dir, "compose-config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), []byte("ID=ubuntu\nID_LIKE=debian\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(Script, "/etc/os-release", "./release")
	script = strings.Replace(script, "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", ".", 1)
	script = strings.ReplaceAll(script, "/opt", "./opt")
	cmd := exec.Command(sh, "-c", script)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	facts, err := Parse(strings.NewReader(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	if args, err := os.ReadFile(filepath.Join(dir, "compose-args")); err == nil {
		facts["test_compose_args"] = strings.TrimSpace(string(args))
	}
	return facts
}

func TestProbeNamesAnUnsupportedComposeFile(t *testing.T) {
	facts := probeLayout(t, []string{"compose.yaml"}, "{}")
	if facts["compose_file"] != "missing" || facts["compose_alt"] != "compose.yaml" || facts["compose_version"] != "2.40.3" {
		t.Fatalf("facts %v", facts)
	}
	_, hasMounts := facts["named_volumes"]
	if hasMounts {
		t.Fatal("mounts read without docker-compose.yml")
	}
	r := Evaluate(facts, "pabu")
	for _, name := range []string{Backups, Upgrades, MigrationSource} {
		for _, c := range r.Features[name].Checks {
			if c.ID == "stack" && (c.OK || !strings.Contains(c.Detail, "uses compose.yaml") || !strings.Contains(c.Fix, "Nothing was changed")) {
				t.Fatalf("%s stack check %+v", name, c)
			}
		}
	}
}

func TestProbeReportsDataOutsideTheFolder(t *testing.T) {
	inside := `{"services":{"pangolin":{"volumes":[{"type":"bind","source":"STACK/config"}]}}}`
	facts := probeLayout(t, []string{"docker-compose.yml"}, inside)
	if facts["named_volumes"] != "no" || facts["outside_mounts"] != "0" {
		t.Fatalf("inside facts %v", facts)
	}
	// The Docker socket is not stack data, as the move step also allows it.
	socket := `{"services":{"traefik":{"volumes":[{"type":"bind","source":"/var/run/docker.sock"},{"type":"bind","source":"/run/docker.sock"}]}}}`
	facts = probeLayout(t, []string{"docker-compose.yml"}, socket)
	if facts["outside_mounts"] != "0" {
		t.Fatalf("socket facts %v", facts)
	}
	outside := `{"services":{"crowdsec":{"volumes":[{"type":"volume","source":"crowdsec-db"},{"type":"bind","source":"/var/log"},{"type":"bind","source":"STACK/../elsewhere"}]}},"volumes":{"crowdsec-db":{"external":true}}}`
	facts = probeLayout(t, []string{"docker-compose.yml"}, outside)
	if facts["named_volumes"] != "yes" || facts["outside_mounts"] != "2" {
		t.Fatalf("outside facts %v", facts)
	}
	// The override managed operations use is read too.
	facts = probeLayout(t, []string{"docker-compose.yml", "docker-compose.override.yml"}, inside)
	if !strings.Contains(facts["test_compose_args"], "docker-compose.yml -f ") || !strings.HasSuffix(facts["test_compose_args"], "docker-compose.override.yml config --format json") {
		t.Fatalf("override not read: %q", facts["test_compose_args"])
	}
}

func TestEvaluateLayoutAndComposeMessages(t *testing.T) {
	f := good()
	f["named_volumes"], f["outside_mounts"] = "yes", "2"
	r := Evaluate(f, "pabu")
	if !r.Features[Backups].Ready || r.Features[MigrationSource].Ready {
		t.Fatalf("mounts: backups %v, source %v", r.Features[Backups].Ready, missing(r.Features[MigrationSource]))
	}
	for _, c := range r.Features[Backups].Checks {
		if c.ID == "stack_mounts" && !strings.Contains(c.Detail, "back it up separately") {
			t.Fatalf("backup note %+v", c)
		}
	}
	for _, c := range r.Features[MigrationSource].Checks {
		if c.ID == "stack_mounts" && (c.Detail != "The stack uses named volumes and 2 mount(s) outside the folder." || !strings.Contains(c.Fix, "Moves copy only")) {
			t.Fatalf("move check %+v", c)
		}
	}
	for want, facts := range map[string]Facts{
		"The stack uses named volumes, secrets or configs.": {"named_volumes": "yes", "outside_mounts": "0"},
		"The stack mounts 3 path(s) outside the folder.":    {"named_volumes": "no", "outside_mounts": "3"},
	} {
		g := good()
		for k, v := range facts {
			g[k] = v
		}
		for _, c := range Evaluate(g, "pabu").Features[MigrationSource].Checks {
			if c.ID == "stack_mounts" && c.Detail != want {
				t.Fatalf("got %q, want %q", c.Detail, want)
			}
		}
	}
	// No mount facts (an older helper): reported, not blocking.
	r = Evaluate(good(), "pabu")
	if !r.Features[MigrationSource].Ready {
		t.Fatalf("unknown mounts blocked a move: %v", missing(r.Features[MigrationSource]))
	}

	// F11: a distribution Compose without start --wait still supports moves;
	// the move waits with its own bounded readiness check.
	f = good()
	f["move_docker"], f["compose_wait"], f["compose_version"] = "ok", "poll", "2.40.3"
	for _, feature := range []string{MigrationSource, MigrationDestination} {
		r := Evaluate(f, "pabu").Features[feature]
		if feature == MigrationSource && !r.Ready {
			t.Fatalf("%s blocked by Compose 2.40.3: %v", feature, missing(r))
		}
		for _, c := range r.Checks {
			if c.ID == "compose" && (!c.OK || !strings.Contains(c.Detail, "Compose 2.40.3 can't wait") || c.Fix != "") {
				t.Fatalf("%s compose check %+v", feature, c)
			}
		}
	}
	f["move_docker"] = "missing"
	delete(f, "compose_wait")
	for _, c := range Evaluate(f, "pabu").Features[MigrationSource].Checks {
		if c.ID == "compose" && (c.OK || !strings.Contains(c.Fix, "sudo -n docker compose start --help")) {
			t.Fatalf("unusable Compose check %+v", c)
		}
	}
}

func TestProbeReportsComposeWaitCapability(t *testing.T) {
	facts := probeLayout(t, []string{"docker-compose.yml"}, `{"services":{}}`)
	if facts["move_docker"] != "ok" || facts["compose_wait"] != "poll" {
		t.Fatalf("facts %v", facts)
	}
}

// F12: the probe reports CrowdSec's stock links apart from any other link.
func TestProbeReportsStackLinks(t *testing.T) {
	config := `{"name":"pangolin","services":{"crowdsec":{"image":"crowdsecurity/crowdsec:v1.8.3","volumes":[{"type":"bind","source":"STACK/config","target":"/etc/crowdsec"}]}}}`
	f := probeLayout(t, []string{"docker-compose.yml"}, config)
	if f["stack_links"] != "none" {
		t.Fatalf("plain folder: stack_links=%q", f["stack_links"])
	}
	if got := Evaluate(f, "pabu").Features[MigrationSource]; !checkByID(t, got, "stack_links").OK {
		t.Fatalf("plain folder refused: %+v", got)
	}
}
