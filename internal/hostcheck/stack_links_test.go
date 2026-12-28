package hostcheck

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// stockCrowdSec lays out a stack the way Pangolin's installer and CrowdSec's
// stock image leave it: hub links inside /etc/crowdsec and data links into
// the image's staging folder.
func stockCrowdSec(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	file := func(rel string) {
		p := filepath.Join(d, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, rel string) {
		p := filepath.Join(d, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	file("docker-compose.yml")
	file("config/config.yml")
	file("config/crowdsec/config.yaml")
	file("config/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml")
	file("config/crowdsec/hub/scenarios/crowdsecurity/http-probing.yaml")
	if err := os.MkdirAll(filepath.Join(d, "config/crowdsec/hub/collections"), 0o700); err != nil {
		t.Fatal(err)
	}
	file("config/crowdsec/db/crowdsec.db")
	link("/etc/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml", "config/crowdsec/parsers/s01-parse/sshd-logs.yaml")
	link("../hub/scenarios/crowdsecurity/http-probing.yaml", "config/crowdsec/scenarios/http-probing.yaml")
	link("/etc/crowdsec/hub/collections", "config/crowdsec/collections-dir")
	link("/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb", "config/crowdsec/db/GeoLite2-City.mmdb")
	link("/staging/var/lib/crowdsec/data/trace", "config/crowdsec/db/trace")
	return d
}

func composeFor(d, image string, binds map[string]string) []byte {
	volumes := []map[string]string{}
	for source, target := range binds {
		volumes = append(volumes, map[string]string{"type": "bind", "source": source, "target": target})
	}
	b, _ := json.Marshal(map[string]any{
		"name": "pangolin",
		"services": map[string]any{
			"pangolin": map[string]any{"image": "fosrl/pangolin:1.10.0", "volumes": []map[string]string{{"type": "bind", "source": filepath.Join(d, "config"), "target": "/app/config"}}},
			"crowdsec": map[string]any{"image": image, "volumes": volumes},
		},
	})
	return b
}

func stockBinds(d string) map[string]string {
	return map[string]string{
		filepath.Join(d, "config/crowdsec"):    "/etc/crowdsec",
		filepath.Join(d, "config/crowdsec/db"): "/var/lib/crowdsec/data",
	}
}

func runStackLinks(t *testing.T, compose []byte, args ...string) (string, int) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	cmd := exec.Command("python3", append([]string{"-I", "-c", StackLinksProgram}, args...)...)
	cmd.Stdin = strings.NewReader(string(compose))
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return string(out), exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(out), 0
}

func expectLinks(t *testing.T, d string, compose []byte, want string, extra ...string) {
	t.Helper()
	out, code := runStackLinks(t, compose, append([]string{d, "probe"}, extra...)...)
	if code != 0 || strings.TrimSpace(out) != "stack_links="+want {
		t.Fatalf("probe = %q (exit %d), want stack_links=%s", out, code, want)
	}
	_, code = runStackLinks(t, compose, append([]string{d, "move"}, extra...)...)
	// An unsupported entry exits 3 and an entry it could not read exits 4,
	// so the move can tell the owner which one to fix.
	wantCode := map[string]int{"none": 0, "crowdsec": 0, "other": 3, "unknown": 4}[want]
	if code != wantCode {
		t.Fatalf("move exit %d, want %d", code, wantCode)
	}
}

func TestStackLinksAcceptsStockCrowdSec(t *testing.T) {
	d := stockCrowdSec(t)
	for _, image := range []string{"crowdsecurity/crowdsec:v1.8.3", "docker.io/crowdsecurity/crowdsec:latest", "crowdsecurity/crowdsec@sha256:0123"} {
		expectLinks(t, d, composeFor(d, image, stockBinds(d)), "crowdsec")
	}
}

func TestStackLinksPlainFolder(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "docker-compose.yml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	expectLinks(t, d, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", nil), "none")
}

// A staged copy is checked before it takes the stack's place, while its
// Compose file may still name the final folder.
func TestStackLinksStagedCopyUsesFinalPath(t *testing.T) {
	d := stockCrowdSec(t)
	final := "/opt/pangolin-not-here"
	binds := map[string]string{final + "/config/crowdsec": "/etc/crowdsec", final + "/config/crowdsec/db": "/var/lib/crowdsec/data"}
	compose := composeFor(d, "crowdsecurity/crowdsec:v1.8.3", binds)
	expectLinks(t, d, compose, "crowdsec", final)
	expectLinks(t, d, compose, "other")
}

func TestStackLinksRefusesEverythingElse(t *testing.T) {
	cases := map[string]struct {
		target, at string
		image      string
		binds      func(d string) map[string]string
	}{
		"outside the stack":            {target: "/etc/passwd", at: "config/crowdsec/parsers/passwd"},
		"absolute outside the mount":   {target: "/etc/crowdsec-other/x", at: "config/crowdsec/parsers/x"},
		"relative traversal":           {target: "../../../../etc/hostname", at: "config/crowdsec/parsers/s01-parse/h"},
		"dangling hub link":            {target: "/etc/crowdsec/hub/missing.yaml", at: "config/crowdsec/parsers/missing.yaml"},
		"chained link":                 {target: "/etc/crowdsec/parsers/s01-parse/sshd-logs.yaml", at: "config/crowdsec/parsers/chain.yaml"},
		"into the other mount":         {target: "/var/lib/crowdsec/data/crowdsec.db", at: "config/crowdsec/parsers/db"},
		"link at the stack root":       {target: "config/config.yml", at: "config.yml"},
		"in pangolin's own config":     {target: "config.yml", at: "config/other.yml"},
		"staging link with a new name": {target: "/staging/var/lib/crowdsec/data/other.mmdb", at: "config/crowdsec/db/GeoLite2-ASN.mmdb"},
		"staging link to the database": {target: "/staging/var/lib/crowdsec/data/crowdsec.db", at: "config/crowdsec/db/crowdsec.db-wal"},
		"staging link in a subfolder":  {target: "/staging/var/lib/crowdsec/data/x.txt", at: "config/crowdsec/db/sub/x.txt"},
		"staging link in /etc":         {target: "/staging/var/lib/crowdsec/data/y.txt", at: "config/crowdsec/y.txt"},
		"another image":                {target: "/etc/crowdsec/hub/collections", at: "config/crowdsec/c2", image: "evil/crowdsec:v1.8.3"},
		"a look-alike image":           {target: "/etc/crowdsec/hub/collections", at: "config/crowdsec/c3", image: "crowdsecurity/crowdsec-evil:v1"},
		"crowdsec mount outside": {target: "/etc/crowdsec/hub/collections", at: "config/crowdsec/c4", binds: func(d string) map[string]string {
			return map[string]string{"/etc/crowdsec": "/etc/crowdsec"}
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d := stockCrowdSec(t)
			p := filepath.Join(d, tc.at)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.target, p); err != nil {
				t.Fatal(err)
			}
			image, binds := tc.image, stockBinds(d)
			if image == "" {
				image = "crowdsecurity/crowdsec:v1.8.3"
			}
			if tc.binds != nil {
				binds = tc.binds(d)
			}
			expectLinks(t, d, composeFor(d, image, binds), "other")
		})
	}
	t.Run("pipe", func(t *testing.T) {
		d := stockCrowdSec(t)
		if err := syscall.Mkfifo(filepath.Join(d, "config/crowdsec/db/pipe"), 0o600); err != nil {
			t.Skip(err)
		}
		expectLinks(t, d, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d)), "other")
	})
	t.Run("unreadable folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads every folder")
		}
		d := stockCrowdSec(t)
		locked := filepath.Join(d, "config/locked")
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		expectLinks(t, d, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d)), "unknown")
		// An unsupported entry found beside the unreadable folder is still
		// reported as unsupported to a move.
		if err := os.Symlink("/etc/passwd", filepath.Join(d, "config/passwd")); err != nil {
			t.Fatal(err)
		}
		if _, code := runStackLinks(t, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d)), d, "move"); code != 3 {
			t.Fatalf("move exit %d, want 3", code)
		}
	})
}

func checkByID(t *testing.T, f Feature, id string) Check {
	t.Helper()
	for _, c := range f.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", id, f.Checks)
	return Check{}
}

func TestEvaluateStackLinks(t *testing.T) {
	for value, ok := range map[string]bool{"none": true, "crowdsec": true, "": true, "unknown": true, "other": false} {
		f := good()
		f["stack_links"] = value
		c := checkByID(t, Evaluate(f, "pabu").Features[MigrationSource], "stack_links")
		if c.OK != ok {
			t.Errorf("stack_links=%q: OK = %v, want %v", value, c.OK, ok)
		}
		if !ok && !strings.Contains(c.Fix, "! -type d ! -type f") {
			t.Errorf("stack_links=%q: fix %q does not list the entries", value, c.Fix)
		}
	}
	// Backups keep CrowdSec's stock links and refuse any other link, and
	// updates are held on the same check.
	for value, ok := range map[string]bool{"no": true, "crowdsec": true, "yes": false} {
		f := good()
		f["config_links"] = value
		r := Evaluate(f, "pabu")
		for _, feature := range []string{Backups, Upgrades} {
			c := checkByID(t, r.Features[feature], "config_links")
			if c.OK != ok {
				t.Errorf("%s with config_links=%s: %+v", feature, value, c)
			}
			if value == "crowdsec" && !strings.Contains(c.Detail, "CrowdSec") {
				t.Errorf("%s doesn't say CrowdSec's links are kept: %+v", feature, c)
			}
		}
	}
}

// The probe's config_links fact: "no" for none, "crowdsec" for only stock
// CrowdSec links, "yes" for anything else.
func TestStockConfigLinksProgram(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	run := func(d string) string {
		out, err := exec.Command("python3", "-I", "-c", StockConfigLinksProgram, d).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	plain := t.TempDir()
	if err := os.MkdirAll(filepath.Join(plain, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := run(plain); got != "no" {
		t.Fatalf("plain config: %q", got)
	}
	// A linked config/ holding only plain files: os.walk follows the root,
	// but a backup stream carries the link itself, which restores refuse.
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(plain, "config"), filepath.Join(linked, "config")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, "config", "config.yml"), []byte("app: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(linked); got != "yes" {
		t.Fatalf("linked config: %q", got)
	}
	d := stockCrowdSec(t)
	if got := run(d); got != "crowdsec" {
		t.Fatalf("stock CrowdSec: %q", got)
	}
	for name, c := range map[string]struct{ target, at string }{
		"outside":          {"/etc/passwd", "config/crowdsec/parsers/passwd"},
		"dangling hub":     {"/etc/crowdsec/hub/missing.yaml", "config/crowdsec/parsers/missing.yaml"},
		"chained":          {"/etc/crowdsec/parsers/s01-parse/sshd-logs.yaml", "config/crowdsec/parsers/chain.yaml"},
		"pangolin config":  {"config.yml", "config/other.yml"},
		"staging renamed":  {"/staging/var/lib/crowdsec/data/other.mmdb", "config/crowdsec/db/GeoLite2-ASN.mmdb"},
		"staging database": {"/staging/var/lib/crowdsec/data/crowdsec.db", "config/crowdsec/db/crowdsec.db-wal"},
	} {
		t.Run(name, func(t *testing.T) {
			d := stockCrowdSec(t)
			p := filepath.Join(d, c.at)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.target, p); err != nil {
				t.Fatal(err)
			}
			if got := run(d); got != "yes" {
				t.Fatalf("got %q", got)
			}
		})
	}
	t.Run("pipe", func(t *testing.T) {
		d := stockCrowdSec(t)
		if err := syscall.Mkfifo(filepath.Join(d, "config/crowdsec/pipe"), 0o600); err != nil {
			t.Skip(err)
		}
		if got := run(d); got != "yes" {
			t.Fatalf("got %q", got)
		}
	})
}

// A ".." after a link climbs from where that link points, so a target that
// cleaned as text names a decoy inside CrowdSec's folder can resolve outside
// it. Both programs walk the target as the kernel does and refuse it, while
// the hub link it climbs through (a link to a plain folder) still passes.
func TestStackLinksRefuseAClimbThroughALink(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	type link struct{ at, target string }
	for name, c := range map[string]struct {
		jump, escape link
		decoy        string
	}{
		"through a deep hub link": {link{"config/crowdsec/hub/a/b/jump", "../../../empty"},
			link{"config/crowdsec/selected", "hub/a/b/jump/../../../../passwd"}, "config/crowdsec/passwd"},
		"through a short hub link": {link{"config/crowdsec/hub/jump", "../empty"},
			link{"config/crowdsec/leak.txt", "hub/jump/../../secret.txt"}, "config/crowdsec/secret.txt"},
		"absolute through a hub link": {link{"config/crowdsec/hub/jump", "../empty"},
			link{"config/crowdsec/leak.txt", "/etc/crowdsec/hub/jump/../../secret.txt"}, "config/crowdsec/secret.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			d := stockCrowdSec(t)
			addLink := func(l link) {
				p := filepath.Join(d, l.at)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(l.target, p); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(d, "config/crowdsec/empty"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, c.decoy), []byte("decoy"), 0o600); err != nil {
				t.Fatal(err)
			}
			addLink(c.jump)
			compose := composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d))
			expectLinks(t, d, compose, "crowdsec")
			if out, err := exec.Command("python3", "-I", "-c", StockConfigLinksProgram, d).Output(); err != nil || strings.TrimSpace(string(out)) != "crowdsec" {
				t.Fatalf("config links with only the hub link: %q %v", out, err)
			}
			addLink(c.escape)
			if out, err := exec.Command("python3", "-I", "-c", StockConfigLinksProgram, d).Output(); err != nil || strings.TrimSpace(string(out)) != "yes" {
				t.Fatalf("config links: %q %v", out, err)
			}
			expectLinks(t, d, compose, "other")
		})
	}
}

// recoveryCopy copies config/ the way the updater's snapshot() does
// (shutil.copytree with symlinks=True) into base/config, so CrowdSec's stock
// links are kept as links in the copy.
func recoveryCopy(t *testing.T, d, base string) {
	t.Helper()
	dst := filepath.Join(d, base, "config")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-I", "-c", "import shutil,sys;shutil.copytree(sys.argv[1],sys.argv[2],symlinks=True)", filepath.Join(d, "config"), dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("copy: %v %s", err, out)
	}
}

// Managed updaters before Pangolin-only snapshots kept a copy of the whole
// config/ under .pabu/<job>/config, and a rolled-back one also kept the
// candidate's config under .pabu/<job>/failed/config. Both hold CrowdSec's
// stock links and stay on hosts until pruned, and the move copies the whole
// folder, so the next move must accept them by the same rule, judged against
// the copy's own CrowdSec folders.
func TestStackLinksAcceptUpdateRecoveryCopies(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	const job = ".pabu/pabu-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	d := stockCrowdSec(t)
	recoveryCopy(t, d, job)
	recoveryCopy(t, d, job+"/failed")
	compose := composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d))
	expectLinks(t, d, compose, "crowdsec")
	// The staged copy on the destination still names the final folder.
	final := "/opt/pangolin-not-here"
	staged := composeFor(d, "crowdsecurity/crowdsec:v1.8.3", map[string]string{final + "/config/crowdsec": "/etc/crowdsec", final + "/config/crowdsec/db": "/var/lib/crowdsec/data"})
	expectLinks(t, d, staged, "crowdsec", final)
}

// Only the updater's own job folders count as recovery copies, and inside
// them every link that is not a stock CrowdSec link is still refused.
func TestStackLinksRefuseOtherLinksInRecoveryCopies(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	const job = ".pabu/pabu-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for name, c := range map[string]struct{ base, target, at string }{
		"outside the stack":         {job, "/etc/passwd", job + "/config/crowdsec/parsers/passwd"},
		"climb out of the copy":     {job, "../../config.yml", job + "/config/crowdsec/parsers/c.yml"},
		"into the live stack":       {job, "../../../../../config/config.yml", job + "/config/crowdsec/live.yml"},
		"dangling in the copy":      {job, "/etc/crowdsec/hub/missing.yaml", job + "/config/crowdsec/parsers/missing.yaml"},
		"in the copy's own config":  {job, "config.yml", job + "/config/other.yml"},
		"in the job folder":         {job, "config/config.yml", job + "/config.yml"},
		"in a folder not a job":     {".pabu/other", "/etc/crowdsec/hub/collections", ".pabu/other/config/crowdsec/c"},
		"in a look-alike job":       {".pabu/pabu-abcdefghijklmnopqrstuvwxyz", "/etc/crowdsec/hub/collections", ".pabu/pabu-abcdefghijklmnopqrstuvwxyz/config/crowdsec/c"},
		"in a copy's other folder":  {job, "/etc/crowdsec/hub/collections", job + "/failed/x/config/crowdsec/c"},
		"staging link renamed":      {job, "/staging/var/lib/crowdsec/data/other.mmdb", job + "/config/crowdsec/db/GeoLite2-ASN.mmdb"},
		"staging link to the db":    {job, "/staging/var/lib/crowdsec/data/crowdsec.db", job + "/config/crowdsec/db/crowdsec.db-wal"},
		"staging link outside data": {job, "/staging/var/lib/crowdsec/data/y.txt", job + "/config/crowdsec/y.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			d := stockCrowdSec(t)
			recoveryCopy(t, d, c.base)
			p := filepath.Join(d, c.at)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.target, p); err != nil {
				t.Fatal(err)
			}
			expectLinks(t, d, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d)), "other")
		})
	}
	t.Run("copy folder is a link", func(t *testing.T) {
		d := stockCrowdSec(t)
		if err := os.MkdirAll(filepath.Join(d, job), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../config", filepath.Join(d, job, "config")); err != nil {
			t.Fatal(err)
		}
		expectLinks(t, d, composeFor(d, "crowdsecurity/crowdsec:v1.8.3", stockBinds(d)), "other")
	})
}
