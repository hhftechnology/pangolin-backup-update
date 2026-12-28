package hostcheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func good() Facts {
	return Facts{
		"os_id": "ubuntu", "os_like": "debian", "os_version": "24.04", "uid": "1000", "sudo": "ok", "sudo_sqlite": "ok",
		"bash": "ok", "tools": "ok", "move_python": "ok", "ports": "free", "move_docker": "ok", "stage": "free", "source": "free", "python": "3.12", "python_sqlite": "ok", "docker": "ok", "compose": "ok", "gnu_tar": "ok", "ss": "ok",
		"stack": "present", "compose_file": "ok", "db": "readable", "stack_write": "ok", "config_links": "no",
		"config_bytes": "1048576", "stack_bytes": "2097152", "opt_free": "21474836480", "done": "1",
	}
}

func missing(f Feature) []string {
	var out []string
	for _, c := range f.Checks {
		if !c.OK {
			out = append(out, c.ID)
		}
	}
	return out
}

func TestParse(t *testing.T) {
	facts, err := Parse(strings.NewReader("os_id=debian\nbad line\nUPPER=x\npython=3.11\nevil=$(rm -rf)\ndone=1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if facts["os_id"] != "debian" || facts["python"] != "3.11" || facts["evil"] != "" || facts["UPPER"] != "" {
		t.Fatalf("unexpected facts %v", facts)
	}
	if _, err := Parse(strings.NewReader("os_id=debian\n")); err == nil {
		t.Fatal("incomplete output accepted")
	}
	long := strings.Repeat("x=y\n", MaxOutput) + "done=1\n"
	if _, err := Parse(strings.NewReader(long)); err == nil {
		t.Fatal("output past the limit accepted")
	}
	if _, err := Parse(strings.NewReader(strings.Repeat("a", 70000) + "\ndone=1\n")); err == nil {
		t.Fatal("overlong line accepted")
	}
}

func TestHostProbeRejectsAmbiguousMeasurements(t *testing.T) {
	if _, err := Parse(strings.NewReader("done=1\n" + strings.Repeat("x", MaxOutput))); err == nil {
		t.Fatal("oversize output accepted after terminator")
	}
	for _, key := range []string{"uid", "bash", "tools", "move_python", "source", "move_docker", "stack_bytes", "opt_free"} {
		f := good()
		delete(f, key)
		r := Evaluate(f, "pabu")
		if r.Features[MigrationSource].Ready || !r.Features[Backups].Ready {
			t.Errorf("wrong features for missing %s", key)
		}
	}
	f := good()
	f["stack_bytes"] = "9223372036854775807"
	if Evaluate(f, "pabu").Features[MigrationSource].Ready {
		t.Fatal("stack size overflow")
	}
}

func TestFamily(t *testing.T) {
	for id, want := range map[string]string{
		"ubuntu": "debian", "debian": "debian", "rocky": "rhel", "fedora": "rhel", "alpine": "alpine",
		"arch": "arch", "opensuse-leap": "suse", "gentoo": "unknown", "": "unknown",
	} {
		if got := Family(Facts{"os_id": id}); got != want {
			t.Errorf("%q: got %s want %s", id, got, want)
		}
	}
	if got := Family(Facts{"os_id": "pop", "os_like": "ubuntu_debian"}); got != "debian" {
		t.Fatalf("ID_LIKE fallback: %s", got)
	}
	if got := Family(Facts{"os_id": "custom", "os_like": "rhel_centos_fedora"}); got != "rhel" {
		t.Fatalf("ID_LIKE list: %s", got)
	}
}

func TestRuntimeAndPairedMoveRequirements(t *testing.T) {
	source, dest := good(), good()
	dest["stack"] = "absent"
	dest["opt_free"] = "1073741824"
	report := Evaluate(dest, "deploy")
	if !report.Features[MigrationDestination].Ready {
		t.Fatal("single-host baseline should pass")
	}
	report.CheckMoveSpace(source, dest)
	if report.Features[MigrationDestination].Ready {
		t.Fatal("ignored actual source size")
	}
	for _, key := range []string{"stage", "ports", "move_docker", "move_python"} {
		f := good()
		f["stack"] = "absent"
		f[key] = "busy"
		if Evaluate(f, "deploy").Features[MigrationDestination].Ready {
			t.Fatalf("ignored %s", key)
		}
	}
	source["db"], source["sudo_sqlite"] = "sudo", "missing"
	report = Evaluate(source, "deploy")
	if report.Features[Backups].Ready || report.Features[Upgrades].Ready {
		t.Fatal("accepted a broken privileged interpreter")
	}
}

func TestEvaluateReadyHost(t *testing.T) {
	r := Evaluate(good(), "pabu")
	if r.OS != "ubuntu 24.04" || r.Family != "debian" {
		t.Fatalf("os %q family %q", r.OS, r.Family)
	}
	for _, name := range []string{Backups, Upgrades, MigrationSource} {
		if !r.Features[name].Ready {
			t.Errorf("%s not ready: %v", name, missing(r.Features[name]))
		}
	}
	if r.Features[MigrationDestination].Ready {
		t.Fatal("a host with a stack cannot be a destination")
	}
	if got := missing(r.Features[MigrationDestination]); len(got) != 1 || got[0] != "stack_absent" {
		t.Fatalf("destination gaps %v", got)
	}
}

func TestEvaluateFreshUbuntu(t *testing.T) {
	f := Facts{"os_id": "ubuntu", "os_version": "22.04", "uid": "1001", "sudo": "password", "python": "missing",
		"python_sqlite": "missing", "docker": "missing", "compose": "missing", "gnu_tar": "ok", "ss": "ok",
		"stack": "absent", "compose_file": "missing", "db": "missing", "stack_write": "no", "opt_free": "50000000000", "done": "1"}
	r := Evaluate(f, "deploy")
	dest := r.Features[MigrationDestination]
	if dest.Ready {
		t.Fatal("destination without python, docker and sudo reported ready")
	}
	fixes := map[string]string{}
	for _, c := range dest.Checks {
		fixes[c.ID] = c.Fix
	}
	if !strings.Contains(fixes["python"], "apt-get install -y python3") {
		t.Fatalf("python fix %q", fixes["python"])
	}
	if !strings.Contains(fixes["docker"], "docker-ce") {
		t.Fatalf("docker fix %q", fixes["docker"])
	}
	if !strings.Contains(fixes["compose"], "docker-compose-plugin") {
		t.Fatalf("compose fix %q", fixes["compose"])
	}
	if !strings.Contains(fixes["sudo"], "'deploy ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *'") {
		t.Fatalf("sudo fix %q", fixes["sudo"])
	}
	if r.Features[Backups].Ready || r.Features[Upgrades].Ready {
		t.Fatal("source features ready without a stack")
	}
}

func TestEvaluateEdgeCases(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(Facts)
		user    string
		feature string
		want    string
		fix     string
	}{
		{"root user", func(f Facts) { f["uid"] = "0"; f["sudo"] = "root" }, "root", Upgrades, "non_root", "adduser"},
		{"old python", func(f Facts) { f["python"] = "3.6" }, "pabu", Backups, "python", "Python 3.8"},
		{"broken python", func(f Facts) { f["python"] = "broken" }, "pabu", Backups, "python", "apt-get"},
		{"no sqlite module", func(f Facts) { f["python_sqlite"] = "missing" }, "pabu", Backups, "python_sqlite", "python3"},
		{"db needs sudo is fine", func(f Facts) { f["db"] = "sudo" }, "pabu", Backups, "", ""},
		{"db unreadable", func(f Facts) { f["db"] = "unreadable" }, "pabu", Backups, "db", "NOPASSWD"},
		{"db missing", func(f Facts) { f["db"] = "missing" }, "pabu", Backups, "db", "SQLite edition"},
		{"docker denied", func(f Facts) { f["docker"] = "denied" }, "pabu", Upgrades, "docker", "'pabu ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *'"},
		{"docker denied bad user", func(f Facts) { f["docker"] = "denied" }, "Bad User", Upgrades, "docker", "<ssh-user>"},
		{"docker down", func(f Facts) { f["docker"] = "down" }, "pabu", Upgrades, "docker", "systemctl enable --now docker"},
		{"docker via sudo", func(f Facts) { f["docker"] = "sudo" }, "pabu", Upgrades, "", ""},
		{"config links", func(f Facts) { f["config_links"] = "yes" }, "pabu", Upgrades, "config_links", "find /opt/pangolin/config ! -type d ! -type f"},
		{"config unknown", func(f Facts) { delete(f, "config_links") }, "pabu", Upgrades, "config_links", "NOPASSWD"},
		{"no write", func(f Facts) { f["stack_write"] = "no" }, "pabu", Upgrades, "stack_write", "NOPASSWD"},
		{"full disk", func(f Facts) { f["opt_free"] = "1000" }, "pabu", Upgrades, "disk", "df -h /opt"},
		{"unknown size", func(f Facts) { delete(f, "config_bytes") }, "pabu", Upgrades, "disk", "NOPASSWD"},
		{"no sudo installed", func(f Facts) { f["sudo"] = "missing" }, "pabu", MigrationSource, "sudo", "apt-get install -y sudo"},
		{"unknown sudo", func(f Facts) { f["sudo"] = "" }, "pabu", MigrationSource, "sudo", "NOPASSWD"},
		{"no gnu tar", func(f Facts) { f["gnu_tar"] = "missing" }, "pabu", MigrationSource, "gnu_tar", "tar"},
		{"no stack", func(f Facts) { f["stack"] = "absent" }, "pabu", MigrationSource, "stack", "official installer"},
		{"destination disk", func(f Facts) { f["stack"] = "absent"; f["opt_free"] = "10" }, "pabu", MigrationDestination, "disk", "df -h"},
		{"destination ss", func(f Facts) { f["stack"] = "absent"; f["ss"] = "missing" }, "pabu", MigrationDestination, "ss", "iproute2"},
		{"no compose", func(f Facts) { f["compose"] = "missing" }, "pabu", Upgrades, "compose", "docker-compose-plugin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := good()
			tc.edit(f)
			feature := Evaluate(f, tc.user).Features[tc.feature]
			gaps := missing(feature)
			if tc.want == "" {
				if !feature.Ready {
					t.Fatalf("expected ready, gaps %v", gaps)
				}
				return
			}
			var found *Check
			for i := range feature.Checks {
				if feature.Checks[i].ID == tc.want && !feature.Checks[i].OK {
					found = &feature.Checks[i]
				}
			}
			if found == nil || feature.Ready {
				t.Fatalf("expected %s to fail, gaps %v", tc.want, gaps)
			}
			if !strings.Contains(found.Fix, tc.fix) && !strings.Contains(found.Detail, tc.fix) {
				t.Fatalf("fix %q / detail %q does not mention %q", found.Fix, found.Detail, tc.fix)
			}
		})
	}
}

func TestInstallCommandsPerFamily(t *testing.T) {
	want := map[string]string{"rhel": "dnf install -y python3", "alpine": "apk add python3", "arch": "pacman -S --needed python",
		"suse": "zypper install -y python3", "unknown": "package manager", "debian": "apt-get"}
	for family, fragment := range want {
		if got := install(family, "python"); !strings.Contains(got, fragment) {
			t.Errorf("%s python: %q", family, got)
		}
	}
	if got := install("alpine", "docker"); !strings.Contains(got, "rc-update") {
		t.Fatalf("alpine docker %q", got)
	}
	if got := install("rhel", "docker"); !strings.Contains(got, "docker-ce") {
		t.Fatalf("rhel docker %q", got)
	}
	if got := install("unknown", "docker"); !strings.Contains(got, "Docker Engine") {
		t.Fatalf("unknown docker %q", got)
	}
	if got := addUser("rhel"); !strings.Contains(got, "useradd -m pabu") {
		t.Fatalf("rhel add user %q", got)
	}
	f := good()
	f["uid"], f["sudo"], f["docker"] = "0", "root", "down"
	f["os_id"], f["os_like"] = "alpine", ""
	r := Evaluate(f, "root")
	for _, c := range r.Features[Upgrades].Checks {
		if c.ID == "docker" && !strings.Contains(c.Fix, "rc-update") {
			t.Fatalf("alpine docker service fix %q", c.Fix)
		}
	}
	if Evaluate(Facts{}, "x").OS != "unknown Linux" {
		t.Fatal("empty facts should report unknown Linux")
	}
}

func TestSudoDecisions(t *testing.T) {
	f := good()
	if NeedsSudo(f) || DatabaseNeedsSudo(f) {
		t.Fatal("a fully permitted user needs no sudo")
	}
	f["docker"] = "sudo"
	if !NeedsSudo(f) {
		t.Fatal("docker through sudo needs sudo")
	}
	f["uid"] = "0"
	if NeedsSudo(f) {
		t.Fatal("root never needs sudo")
	}
	f = good()
	f["db"] = "sudo"
	if !DatabaseNeedsSudo(f) {
		t.Fatal("database readable only through sudo")
	}
}

func TestProbeWithoutPythonOrDocker(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	dir := t.TempDir()
	for _, name := range []string{"sed", "head", "tr", "awk", "grep", "sh"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"id": "echo 1000",
		"df": "printf 'Filesystem 1024-blocks Used Available Capacity Mounted\\nfixture 99999999 1 87654321 1%% /opt\\n'",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"ubuntu", "debian"} {
		if err := os.WriteFile(filepath.Join(dir, "release"), []byte("ID="+id+"\n"), 0600); err != nil {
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
		free, ok := number(facts, "opt_free")
		if err != nil || !ok || free != 87654321*1024 || facts["python"] != "missing" || facts["docker"] != "missing" {
			t.Fatalf("unexpected %s report %v: %v", id, facts, err)
		}
		result := Evaluate(facts, "operator")
		for name, f := range result.Features {
			found := false
			for _, c := range f.Checks {
				if c.ID == "python" && !c.OK && strings.Contains(c.Fix, "apt-get install -y python3") {
					found = true
				}
				if strings.Contains(c.Fix, "| sudo sh") || (strings.Contains(c.Fix, "NOPASSWD") && !strings.Contains(c.Fix, "visudo -f /etc/sudoers.d/")) {
					t.Fatal("unsafe administrator command")
				}
			}
			if !found || f.Ready {
				t.Errorf("%s %s missing Python guidance", id, name)
			}
		}
	}
}

func TestScriptRunsLocally(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	out, err := exec.Command(sh, "-c", Script).Output()
	if err != nil {
		t.Fatalf("script failed: %v", err)
	}
	facts, err := Parse(strings.NewReader(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"uid", "sudo", "python", "docker", "gnu_tar", "stack", "opt_free"} {
		if _, ok := facts[key]; !ok {
			t.Errorf("missing fact %s in %q", key, out)
		}
	}
	if n, ok := number(facts, "opt_free"); !ok || n < 0 {
		t.Fatalf("invalid free space %q", facts["opt_free"])
	}
	_ = Evaluate(facts, "pabu")
}

func TestCommandQuotesScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	out, err := exec.Command(sh, "-c", Command()).Output()
	if err != nil {
		t.Fatalf("command failed: %v", err)
	}
	if _, err := Parse(strings.NewReader(string(out))); err != nil {
		t.Fatal(err)
	}
	f := good()
	f["python"] = "missing"
	r := Evaluate(f, "pabu")
	if got := r.Missing(Backups); len(got) != 1 || !strings.Contains(got[0], "Python") {
		t.Fatalf("missing %v", got)
	}
	if len(r.Missing(Upgrades)) != 1 {
		t.Fatal("upgrades should miss only Python")
	}
}
