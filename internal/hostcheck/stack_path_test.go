package hostcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidStackPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/opt/pangolin": true, "/srv/pangolin": true, "/home/deploy/stacks/pangolin-1.2_a": true,
		"": false, "/": false, "/pangolin": false, "opt/pangolin": false, "/opt/pangolin/": false,
		"/opt/../etc": false, "/opt/./pangolin": false, "/opt/pan golin": false, "/opt/pan'golin": false,
		"/opt/$(id)": false, "/opt/-rf": false, "/" + strings.Repeat("a", 200) + "/b": false,
	} {
		if got := ValidStackPath(path); got != want {
			t.Errorf("%q: got %t", path, got)
		}
	}
	if StackDir("") != DefaultStack || StackDir("/srv/pangolin") != "/srv/pangolin" || StackParent("/srv/pangolin") != "/srv" {
		t.Fatal("stack folder helpers")
	}
	if CommandFor("not valid") != Command() || CommandFor("/srv/pangolin") == Command() || !strings.Contains(CommandFor("/srv/pangolin"), "d=/srv/pangolin\n") {
		t.Fatal("command does not use the stack folder")
	}
}

func TestParseKeepsOnlyCleanStackPaths(t *testing.T) {
	facts, err := Parse(strings.NewReader("stack_dir=/srv/pangolin\nfound_stack=/srv/x y\nfound_stack=/srv/stack\nos_id=/etc\ndone=1\n"))
	if err != nil || facts["stack_dir"] != "/srv/pangolin" || facts["found_stack"] != "/srv/stack" || facts["os_id"] != "" {
		t.Fatalf("parsed %v %v", facts, err)
	}
}

func TestEvaluateNamesTheSavedAndRunningStack(t *testing.T) {
	f := good()
	f["stack_dir"] = "/srv/pangolin"
	r := Evaluate(f, "pabu")
	if !r.Features[Backups].Ready || r.Features[Backups].Checks[0].Label != "Pangolin installed in /srv/pangolin" {
		t.Fatalf("saved folder: %+v", r.Features[Backups])
	}
	for _, c := range r.Features[MigrationSource].Checks {
		if c.ID == "source" && c.Label != "/srv/.pabu-source is unused" {
			t.Fatalf("staging label %q", c.Label)
		}
	}
	f["stack"], f["found_stack"] = "absent", "/home/deploy/pangolin"
	stack := Evaluate(f, "pabu").Features[Backups].Checks[0]
	if stack.OK || stack.Detail != "Pangolin is running from /home/deploy/pangolin" || !strings.Contains(stack.Fix, "Set the Pangolin folder for this VPS to /home/deploy/pangolin") {
		t.Fatalf("found stack: %+v", stack)
	}
	f["found_stack"] = ""
	if stack := Evaluate(f, "pabu").Features[Backups].Checks[0]; !strings.Contains(stack.Fix, "official installer") {
		t.Fatalf("missing stack: %+v", stack)
	}
}

func TestScriptChecksAnotherStackFolder(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	dir := filepath.Join(t.TempDir(), "stack")
	if err := os.MkdirAll(filepath.Join(dir, "config", "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker-compose.yml", "config/db/db.sqlite"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !ValidStackPath(dir) {
		t.Skip("temporary folder name is not a plain path")
	}
	script := strings.Replace(Script, "d=/opt/pangolin\n", "d="+dir+"\n", 1)
	out, err := exec.Command(sh, "-c", script).Output()
	if err != nil {
		t.Fatal(err)
	}
	facts, err := Parse(strings.NewReader(string(out)))
	if err != nil || facts["stack_dir"] != dir || facts["stack"] != "present" || facts["compose_file"] != "ok" || facts["db"] != "readable" {
		t.Fatalf("facts %v %v", facts, err)
	}
}

func TestBackupsRefuseLinkedConfigOnly(t *testing.T) {
	f := good()
	delete(f, "config_links")
	if !Evaluate(f, "pabu").Features[Backups].Ready {
		t.Fatal("an uninspected config folder blocked backups")
	}
	f["config_links"] = "yes"
	if Evaluate(f, "pabu").Features[Backups].Ready {
		t.Fatal("a linked config folder passed")
	}
}
