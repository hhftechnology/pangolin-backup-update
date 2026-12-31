package hostcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The acceptance test (QS-04) found a stack with Compose and SQLite but no
// config/config.yml reported ready, then failed its first backup.
func TestProbeReportsPangolinConfigFile(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(stack string)
		want    string
	}{
		{"missing", nil, "missing"},
		{"present", func(stack string) { write(t, filepath.Join(stack, "config", "config.yml"), "app: {}\n") }, "ok"},
		{"link", func(stack string) {
			write(t, filepath.Join(stack, "elsewhere.yml"), "app: {}\n")
			if err := os.Symlink("../elsewhere.yml", filepath.Join(stack, "config", "config.yml")); err != nil {
				t.Fatal(err)
			}
		}, "link"},
		{"folder", func(stack string) {
			if err := os.Mkdir(filepath.Join(stack, "config", "config.yml"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, "other"},
	}
	for _, c := range cases {
		facts := probeLayoutWith(t, []string{"docker-compose.yml"}, "{}", c.prepare)
		if facts["config_file"] != c.want {
			t.Fatalf("%s: config_file %q, want %q", c.name, facts["config_file"], c.want)
		}
	}
}

func TestProbeOpensTheDatabase(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	valid := func(stack string) {
		path := filepath.Join(stack, "config", "db", "db.sqlite")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", "-I", "-c", "import sqlite3,sys; d=sqlite3.connect(sys.argv[1]); d.execute('create table t (x int)'); d.commit()", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if facts := probeLayoutWith(t, []string{"docker-compose.yml"}, "{}", valid); facts["db_open"] != "ok" {
		t.Fatalf("valid database: %v", facts)
	}
	garbage := func(stack string) {
		path := filepath.Join(stack, "config", "db", "db.sqlite")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, path, strings.Repeat("not a database ", 100))
	}
	if facts := probeLayoutWith(t, []string{"docker-compose.yml"}, "{}", garbage); facts["db_open"] != "bad" {
		t.Fatalf("damaged database: %v", facts)
	}
	if facts := probeLayout(t, []string{"docker-compose.yml"}, "{}"); facts["db_open"] != "" {
		t.Fatalf("missing database reported as %q", facts["db_open"])
	}
	// A healthy database that a writer keeps locked is busy, not damaged.
	locked := func(stack string) {
		valid(stack)
		path := filepath.Join(stack, "config", "db", "db.sqlite")
		hold := exec.Command("python3", "-I", "-c", "import sqlite3,sys,time; d=sqlite3.connect(sys.argv[1],isolation_level=None); d.execute('begin exclusive'); print('locked',flush=True); time.sleep(60)", path)
		out, err := hold.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := hold.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hold.Process.Kill(); _ = hold.Wait() })
		line := make([]byte, 7)
		if _, err := out.Read(line); err != nil || string(line[:6]) != "locked" {
			t.Fatalf("lock holder did not start: %q %v", line, err)
		}
	}
	if facts := probeLayoutWith(t, []string{"docker-compose.yml"}, "{}", locked); facts["db_open"] != "busy" {
		t.Fatalf("locked database: %v", facts)
	}
}

func TestEvaluateRefusesStackWithoutConfigFile(t *testing.T) {
	ready := Facts{
		"os_id": "ubuntu", "python": "3.12", "python_sqlite": "ok", "uid": "1000", "sudo": "helper", "helper": "ok",
		"stack": "present", "compose_file": "ok", "db": "readable", "stack_write": "ok", "config_links": "no",
		"docker": "ok", "compose": "ok", "config_bytes": "1024", "opt_free": "10737418240",
	}
	if !Evaluate(ready, "pabu").Features[Backups].Ready {
		t.Fatalf("an older probe without the config fact must not block: %+v", Evaluate(ready, "pabu").Features[Backups])
	}
	// Start from facts where every feature is ready, so each one's refusal
	// below comes from its own config check and nothing else.
	all := good()
	all["config_file"] = "ok"
	for _, name := range []string{Backups, Upgrades, MigrationSource} {
		if f := Evaluate(all, "pabu").Features[name]; !f.Ready {
			t.Fatalf("%s not ready with every fact good: %v", name, missing(f))
		}
	}
	for value, detail := range map[string]string{
		"missing": "config/config.yml was not found",
		"link":    "is a symbolic link",
		"other":   "is not a regular file",
	} {
		f := good()
		f["config_file"] = value
		r := Evaluate(f, "pabu")
		for _, name := range []string{Backups, Upgrades, MigrationSource} {
			if r.Features[name].Ready || !slices.Contains(missing(r.Features[name]), "config_file") {
				t.Fatalf("%s with config_file=%s: missing %v", name, value, missing(r.Features[name]))
			}
		}
		var found bool
		for _, c := range r.Features[Backups].Checks {
			if c.ID == "config_file" {
				found = !c.OK && strings.Contains(c.Detail, detail) && c.Fix != ""
			}
		}
		if !found {
			t.Fatalf("config_file=%s: %+v", value, r.Features[Backups].Checks)
		}
	}
	f := Facts{}
	for k, v := range ready {
		f[k] = v
	}
	f["config_file"], f["db_open"] = "ok", "bad"
	if r := Evaluate(f, "pabu"); r.Features[Backups].Ready || !strings.Contains(strings.Join(r.Missing(Backups), " "), "database") {
		t.Fatalf("damaged database: %+v", r.Features[Backups])
	}
	// A database a writer kept locked is not ready, and the advice is to retry.
	f["db"], f["db_open"] = "readable", "busy"
	for _, c := range Evaluate(f, "pabu").Features[Upgrades].Checks {
		if c.ID == "db" && (c.OK || !strings.Contains(c.Detail, "locked") || !strings.Contains(c.Fix, "check again") || strings.Contains(c.Fix, "damaged")) {
			t.Fatalf("locked database: %+v", c)
		}
	}
	f["db_open"] = "bad"
	// A database the SSH user can't read keeps the access diagnostic, even
	// though the probe could not open it either.
	f["db"] = "unreadable"
	r := Evaluate(f, "pabu")
	for _, c := range r.Features[Backups].Checks {
		if c.ID == "db" && (c.OK || !strings.Contains(c.Detail, "cannot read") || strings.Contains(c.Fix, "damaged")) {
			t.Fatalf("unreadable database lost its access diagnostic: %+v", c)
		}
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
