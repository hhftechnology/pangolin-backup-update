package controller

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestManagedUpgradeRelease(t *testing.T) {
	r := upstream.Report{Installed: "1.2.3", Latest: "1.2.4", Status: upstream.UpdateAvailable, SameMajor: true}
	if !approvedUpgrade(r, "1.2.3", "1.2.4") || approvedUpgrade(r, "1.2.3", "1.2.5") || approvedUpgrade(r, "1.2.4", "1.2.4") {
		t.Fatal("release must match both versions")
	}
	r.SameMajor = false
	if approvedUpgrade(r, "1.2.3", "1.2.4") {
		t.Fatal("major update")
	}
}

// Exercise the actual embedded state transitions in a temporary directory.
// Mock every Docker call and disable sync so this never touches a running stack.
func TestManagedUpgradeScript(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 unavailable")
	}
	script := strings.Replace(upgradeScript, `Path("/opt/pangolin")`, "Path.cwd()", 1)
	script, _, found := strings.Cut(script, "code = upgrade()")
	if !found || !strings.Contains(script, "root = Path.cwd()") {
		t.Fatal("missing test boundary")
	}
	const mock = `
os.sync = lambda: None
os.environ.pop("COMPOSE_FILE", None)
Path("docker-compose.yml").write_text("services: {}")
db.parent.mkdir(parents=True)
Path("config/config.yml").write_text("config")
conn = sqlite3.connect(db)
conn.execute("create table app(id)")
conn.close()
before = ("fosrl/pangolin:1.2.3", "old")
after = ("fosrl/pangolin:1.2.4", "new")
stopped = False
def current():
    check(not stopped)
    return after if override.exists() else before
def docker(*args, **kwargs):
    global stopped
    if args[0] == "pull":
        check(mode != "pull")
    elif args[0] == "image":
        return "old" if args[-1] == before[0] else "new"
    elif args[1] == "config":
        return after[0] if override.exists() else before[0]
    elif args[1] == "stop":
        stopped = True
        if mode == "backup":
            db.write_text("invalid")
    elif args[1] == "ps":
        return ""
    elif args[1] == "up":
        if override.exists():
            check((backup / "manifest.json").is_file())
            check(mode == "success")
        check(mode != "unrecoverable")
        stopped = False
    else:
        raise RuntimeError(args)
result = upgrade()
assert result == expected, result
assert override.exists() == (result == 0)
assert stopped == (result == 23)
`
	for _, tc := range []struct{ mode, code string }{{"success", "0"}, {"pull", "20"}, {"backup", "21"}, {"unhealthy", "22"}, {"unrecoverable", "23"}} {
		t.Run(tc.mode, func(t *testing.T) {
			cmd := exec.Command(py, "-I", "-")
			cmd.Dir = t.TempDir()
			cmd.Stdin = strings.NewReader("old,target,job,mode,expected='1.2.3','1.2.4','mock','" + tc.mode + "'," + tc.code + "\n" + script + mock)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v", out, err)
			}
		})
	}
}
