package controller

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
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
	script := strings.Replace(upgradeScript, "Path(stack)", "Path.cwd()", 1)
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
conn.execute("insert into app values (1)")
conn.commit()
conn.close()
before = ("fosrl/pangolin:1.2.3", "old")
after = ("fosrl/pangolin:1.2.4", "new")
stopped = False
started = []
restart_disabled = False
def current():
    check(not stopped)
    return after if override.exists() else before
def docker(*args, **kwargs):
    global stopped, restart_disabled
    if args[0] == "pull":
        check(mode != "pull")
    elif args[0] == "image":
        return "old" if args[-1] == before[0] else "new"
    elif args[0] == "update":
        assert stopped and args[1:] == ("--restart=no", "candidate")
        restart_disabled = True
    elif args[0] == "inspect":
        return "exited" if stopped else "running"
    elif args[1] == "config":
        return after[0] if override.exists() else before[0]
    elif args[1] == "stop":
        if started and mode == "unrecoverable":
            raise RuntimeError("stop failed")
        stopped = True
        if mode == "backup":
            db.write_text("invalid")
    elif args[1] == "ps":
        if "-aq" in args:
            return "candidate"
        return "" if stopped else "candidate"
    elif args[1] == "up":
        started.append("candidate" if override.exists() else "old")
        stopped = False
        if override.exists():
            check((backup / "manifest.json").is_file())
            # Other services keep running and writing under config/ while
            # the candidate runs: CrowdSec adds a decision and a hub link.
            for name, text in later.items():
                Path(name).parent.mkdir(parents=True, exist_ok=True)
                Path(name).write_text(text)
            if links:
                Path("config/crowdsec/parsers/y.yaml").symlink_to("/etc/crowdsec/hub/parsers/x.yaml")
            if mode != "success":
                with sqlite3.connect(db) as candidate:
                    candidate.execute("update app set id = 2")
                candidate.close()
                # A migration can rewrite config.yml and leave files beside
                # the database.
                Path("config/config.yml").write_text("migrated")
                Path("config/db/db.sqlite.bak").write_text("candidate")
                if mode == "plant":
                    # A link the candidate leaves is moved aside, never
                    # written through.
                    Path("config/config.yml").unlink()
                    Path("config/config.yml").symlink_to(Path.cwd() / "outside")
            if mode == "norestore":
                (backup / "config/config.yml").write_text("changed")
            check(mode == "success")
    else:
        raise RuntimeError(args)
if mode == "symlink":
    Path("config/db/link").symlink_to("db.sqlite")
# CrowdSec's stock links (F12): a hub link and a data link to an image file.
stock = {"config/crowdsec/parsers/x.yaml": "/etc/crowdsec/hub/parsers/x.yaml",
         "config/crowdsec/db/GeoLite2-City.mmdb": "/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb"}
if links:
    Path("config/crowdsec/hub/parsers").mkdir(parents=True)
    Path("config/crowdsec/hub/parsers/x.yaml").write_text("parser")
    for name, dest in stock.items():
        Path(name).parent.mkdir(parents=True, exist_ok=True)
        Path(name).symlink_to(dest)
if mode == "escape":
    Path("config/config.yml").unlink()
    Path("config/config.yml").symlink_to("/etc/passwd")
# Files of other services that are written while the candidate runs.
later = {"config/crowdsec/decisions.txt": "ban 192.0.2.1",
         "config/traefik/dynamic.yml": "routers: {}"}
folders = {name: os.lstat(name).st_ino for name in ("config", "config/db")}
if mode == "plant":
    Path("outside").write_text("keep")
if mode == "disk":
    os.statvfs = lambda path: type("S", (), {"f_bavail": 1, "f_frsize": 1})()
if mode == "success":
    backup.parent.mkdir(mode=0o700)
    for i in range(4):
        old_job = backup.parent / ("pabu-old%d" % i)
        old_job.mkdir()
        os.utime(old_job, (i, i))
result = upgrade()
assert result == expected, result
if links and mode != "escape":
    for name, dest in stock.items():
        assert os.readlink(name) == dest, name
if "candidate" in started:
    # The snapshot holds only Pangolin's files, and the config folder is
    # never renamed, so other services' files and links stay where their
    # bind mounts see them.
    assert os.lstat("config").st_ino == folders["config"], "config folder was replaced"
    for name, text in later.items():
        assert Path(name).is_file() and Path(name).read_text() == text, "lost " + name
    if links:
        assert os.readlink("config/crowdsec/parsers/y.yaml") == "/etc/crowdsec/hub/parsers/x.yaml", "lost CrowdSec's new hub link"
    assert sorted(json.loads((backup / "manifest.json").read_text())) == [
        "config/config.yml", "config/db/db.sqlite", "docker-compose.yml"], "snapshot holds more than Pangolin's files"
    assert not (backup / "config/crowdsec").exists(), "snapshot copied config/crowdsec"
if mode == "success":
    # The three newest snapshots stay, this job's among them.
    assert sorted(p.name for p in backup.parent.iterdir()) == sorted([job, "pabu-old2", "pabu-old3"])
if mode == "backup":
    assert not (backup / "config").exists()
if mode == "unhealthy":
    # The failed start is rolled back to the exact pre-update files.
    assert sqlite3.connect(db).execute("select id from app").fetchone() == (1,)
    assert sqlite3.connect(backup / "failed" / db).execute("select id from app").fetchone() == (2,)
    assert started == ["candidate", "old"], (started, result)
    assert not override.exists() and not stopped and not restart_disabled
    assert Path("config/config.yml").read_text() == "config"
    assert sorted(os.listdir("config/db")) == ["db.sqlite"]
    assert (backup / "failed/config/config.yml").read_text() == "migrated"
    assert (backup / "failed/config/db/db.sqlite.bak").read_text() == "candidate"
    # Only Pangolin's database folder was swapped.
    assert os.lstat("config/db").st_ino != folders["config/db"]
elif mode == "plant":
    assert Path("outside").read_text() == "keep"
    assert not Path("config/config.yml").is_symlink() and Path("config/config.yml").read_text() == "config"
    assert (backup / "failed/config/config.yml").is_symlink()
elif mode in ("norestore", "unrecoverable"):
    assert sqlite3.connect(backup / db).execute("select id from app").fetchone() == (1,)
    assert started == ["candidate"], (started, result)
    assert stopped == (mode == "norestore")
    assert restart_disabled == stopped
    if mode == "unrecoverable":
        assert override.exists()
        assert sqlite3.connect(db).execute("select id from app").fetchone() == (2,)
    else:
        assert sqlite3.connect(backup / "failed" / db).execute("select id from app").fetchone() == (2,)
else:
    assert override.exists() == (result == 0)
    assert not stopped
assert result == expected, result
`
	// The updater's job ids look like this one (hostops jobPattern).
	const job = "pabu-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for _, tc := range []struct {
		mode, code string
		links      bool
	}{
		{"success", "0", false}, {"pull", "20", false}, {"symlink", "20", false}, {"disk", "20", false}, {"backup", "21", false},
		{"unhealthy", "22", false}, {"plant", "22", false}, {"norestore", "24", false}, {"unrecoverable", "23", false},
		// F12: CrowdSec's stock links survive an update and a rollback, since
		// neither touches config/crowdsec, and a link among Pangolin's own
		// files stops the update before Pangolin stops.
		{"success", "0", true}, {"unhealthy", "22", true}, {"escape", "20", true},
	} {
		name := tc.mode
		if tc.links {
			name += " with CrowdSec links"
		}
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(py, "-I", "-")
			cmd.Dir = t.TempDir()
			links := "False"
			if tc.links {
				links = "True"
			}
			cmd.Stdin = strings.NewReader("old,target,job,stack,mode,expected,links='1.2.3','1.2.4','" + job + "','/unused','" + tc.mode + "'," + tc.code + "," + links + "\n" + script + mock)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v", out, err)
			}
			if tc.links && tc.mode != "escape" {
				expectMovable(t, py, cmd.Dir)
			}
		})
	}
}

// expectMovable runs the move's link check on a folder the updater has just
// left behind: the live CrowdSec links it never touched, and its recovery
// copies under .pabu/, must still pass for the next move.
func expectMovable(t *testing.T, py, d string) {
	t.Helper()
	compose, _ := json.Marshal(map[string]any{"services": map[string]any{"crowdsec": map[string]any{
		"image": "crowdsecurity/crowdsec:v1.8.3",
		"volumes": []map[string]string{
			{"type": "bind", "source": filepath.Join(d, "config/crowdsec"), "target": "/etc/crowdsec"},
			{"type": "bind", "source": filepath.Join(d, "config/crowdsec/db"), "target": "/var/lib/crowdsec/data"},
		},
	}}})
	cmd := exec.Command(py, "-I", "-c", hostcheck.StackLinksProgram, d, "probe")
	cmd.Stdin = strings.NewReader(string(compose))
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "stack_links=crowdsec" {
		t.Fatalf("after the update the move check says %q (%v), want stack_links=crowdsec", out, err)
	}
}
