//go:build unix

package hostops

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

func TestCatalogIsFixedAndValidated(t *testing.T) {
	if len(Names()) != len(operations) || !slices.IsSorted(Names()) {
		t.Fatal("names are not the sorted catalogue")
	}
	first := Digest()
	if len(first) != 16 || first != Digest() || hostcheck.HelperDigest != first {
		t.Fatal("digest is not stable or not shared with the probe")
	}
	if name, ok := MoveOperation(InstallBackup); !ok || name != "move-install-backup" {
		t.Fatalf("move lookup %q %v", name, ok)
	}
	if _, ok := MoveOperation("id"); ok {
		t.Fatal("arbitrary text matched a move step")
	}
	if _, ok := MoveOperation(ProbeSQLite); ok {
		t.Fatal("a non-move script matched a move step")
	}
	got, err := Invocation("move-stop-source", "/srv/pangolin")
	if err != nil || got != "sudo -n "+HelperPath+" root move-stop-source /srv/pangolin" {
		t.Fatalf("invocation %q %v", got, err)
	}
	got, err = Invocation("upgrade", "/opt/pangolin", "1.28.3", "1.29.0", "pabu-"+strings.Repeat("A", 26))
	if err != nil || !strings.HasSuffix(got, "upgrade /opt/pangolin 1.28.3 1.29.0 pabu-"+strings.Repeat("A", 26)) {
		t.Fatalf("upgrade invocation %q %v", got, err)
	}
	for _, bad := range []struct {
		name, stack string
		extra       []string
	}{
		{"sh", "/opt/pangolin", nil},
		{"probe", "/etc", nil},
		{"probe", "/opt/pangolin;id", nil},
		{"probe", "/opt/pangolin", []string{"x"}},
		{"upgrade", "/opt/pangolin", []string{"1.0.0", "2.0.0"}},
		{"upgrade", "/opt/pangolin", []string{"1.0.0'", "2.0.0", "pabu-" + strings.Repeat("A", 26)}},
		{"upgrade", "/opt/pangolin", []string{"1.0.0", "2.0.0", "pabu-abc"}},
	} {
		if _, err := Invocation(bad.name, bad.stack, bad.extra...); err == nil {
			t.Errorf("%s %s %v accepted", bad.name, bad.stack, bad.extra)
		}
		if _, err := Command(bad.name, bad.stack, bad.extra...); err == nil {
			t.Errorf("command %s %s %v accepted", bad.name, bad.stack, bad.extra)
		}
	}
	if _, err := Invocation("nope", "/opt/pangolin"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown operation: %v", err)
	}
	if !strings.Contains(CheckInvocation("/srv/p"), " root check /srv/p "+Digest()) || !strings.Contains(CheckInvocation("bad"), " root check /opt/pangolin ") {
		t.Fatal("check invocation")
	}
}

func TestCommandsMatchTheLegacyScripts(t *testing.T) {
	argv, err := Command("move-install-backup", "/srv/pangolin")
	if err != nil || argv[0] != "bash" || !strings.HasPrefix(argv[4], "S=/srv/pangolin P=/srv N=pangolin\nexport S P N\numask 077\n") || !strings.HasSuffix(argv[4], InstallBackup) {
		t.Fatalf("move %q %v", argv, err)
	}
	argv, _ = Command("sqlite-snapshot", "/srv/pangolin")
	if argv[0] != "sh" || !strings.Contains(argv[2], "'/srv/pangolin/config/db/db.sqlite'") || strings.Contains(argv[2], "/opt/pangolin") {
		t.Fatalf("snapshot %q", argv)
	}
	argv, _ = Command("stack-files", "/srv/pangolin")
	if !strings.HasPrefix(argv[2], "cd /srv/pangolin && ") {
		t.Fatalf("stack files %q", argv)
	}
	argv, _ = Command("probe", "/srv/pangolin")
	if !strings.Contains(argv[2], "\nd=/srv/pangolin\n") {
		t.Fatalf("probe %q", argv[2][:80])
	}
	argv, _ = Command("upgrade", "/srv/pangolin", "1.0.0", "1.1.0", "pabu-"+strings.Repeat("B", 26))
	if argv[0] != "python3" || !strings.HasPrefix(argv[3], "old, target, job, stack = '1.0.0', '1.1.0', 'pabu-"+strings.Repeat("B", 26)+"', '/srv/pangolin'\n") {
		t.Fatalf("upgrade %q", argv[:3])
	}
}

type fakeExec struct {
	path       string
	argv, env  []string
	err        error
	calledWith bool
}

func (f *fakeExec) exec(path string, argv, env []string) error {
	f.path, f.argv, f.env, f.calledWith = path, argv, env, true
	return f.err
}

// testEnv stands in for root: the files belong to the test user.
func testEnv(t *testing.T, config string) (helperEnv, *fakeExec) {
	env, f, _ := testStackEnv(t, config)
	return env, f
}

// testStackEnv also makes a Pangolin folder inside the private tree and puts
// its path in place of /srv/pangolin in config.
func testStackEnv(t *testing.T, config string) (helperEnv, *fakeExec, string) {
	t.Helper()
	dir := t.TempDir()
	// Folders above the temp dir belong to root on test machines; own the
	// whole chain by checking from a private tree instead.
	root := filepath.Join(dir, "etc")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	stack := filepath.Join(dir, "srv", "pangolin")
	if err := os.MkdirAll(stack, 0o755); err != nil {
		t.Fatal(err)
	}
	config = strings.ReplaceAll(config, "/srv/pangolin", stack)
	path := filepath.Join(root, "root.json")
	if config != "" {
		if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	self := filepath.Join(root, "pabu-host")
	if err := os.WriteFile(self, []byte("#!"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fakeExec{}
	env := helperEnv{
		euid:       0,
		owner:      uint32(os.Getuid()),
		top:        dir,
		config:     path,
		executable: func() (string, error) { return self, nil },
		getenv: func(key string) string {
			return map[string]string{"SUDO_USER": "pabu", "SUDO_UID": "1001", "SUDO_GID": "1001\nX=1"}[key]
		},
		exec: f.exec,
	}
	return env, f, stack
}

func TestHelperRunsOnlyListedFoldersAsRoot(t *testing.T) {
	env, f, stack := testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	run := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := env.run(args, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	code, out, errOut := run("check", stack, Digest())
	if code != 0 || out != "ok\n" || errOut != "" {
		t.Fatalf("check %d %q", code, out)
	}
	if _, out, _ := run("check", stack, "0000"); out != "stale\n" {
		t.Fatalf("old helper %q", out)
	}
	if _, out, _ := run("check", "/opt/pangolin", Digest()); out != "stack\n" {
		t.Fatalf("unlisted folder %q", out)
	}
	if code, _, errOut := run("move-start-destination", "/opt/pangolin"); code != 2 || !strings.Contains(errOut, "not listed") || f.calledWith {
		t.Fatalf("unlisted folder ran: %d %q", code, errOut)
	}
	if code, _, _ := run("bash", stack); code != 2 || f.calledWith {
		t.Fatal("unknown operation ran")
	}
	if code, _, _ := run("probe"); code != 2 {
		t.Fatal("missing folder accepted")
	}
	if code, _, errOut := run("probe", stack); code != 0 || errOut != "" || !f.calledWith {
		t.Fatalf("probe %d %q", code, errOut)
	}
	if filepath.Base(f.path) != "sh" || !slices.Contains(f.env, "PABU_VIA_HELPER=1") || !slices.Contains(f.env, "SUDO_USER=pabu") ||
		slices.ContainsFunc(f.env, func(v string) bool { return strings.HasPrefix(v, "SUDO_GID") }) {
		t.Fatalf("probe exec %q %q", f.path, f.env)
	}
	f.calledWith = false
	if code, _, _ := run("move-read-backup", stack); code != 0 || f.argv[0] != "bash" || slices.Contains(f.env, "PABU_VIA_HELPER=1") {
		t.Fatalf("move exec %q %q", f.argv, f.env)
	}
	f.err = errors.New("exec failed")
	if code, _, _ := run("move-read-backup", stack); code != 126 {
		t.Fatalf("failed exec %d", code)
	}
}

func TestHelperRefusesUnsafeSetups(t *testing.T) {
	var out, errOut bytes.Buffer
	env, f := testEnv(t, `{"stacks":["/srv/pangolin"]}`)
	env.euid = 1000
	if code := env.run([]string{"probe", "/srv/pangolin"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "sudo") || f.calledWith {
		t.Fatal("ran without root")
	}
	env, f = testEnv(t, `{"stacks":["/srv/pangolin"]}`)
	env.owner = 4242 // the files belong to someone else
	errOut.Reset()
	if code := env.run([]string{"probe", "/srv/pangolin"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "owned by root") || f.calledWith {
		t.Fatalf("ran from a file someone else owns: %q", errOut.String())
	}
	env, _ = testEnv(t, "")
	env.executable = func() (string, error) { return "", errors.New("unknown") }
	if code := env.run([]string{"probe", "/srv/pangolin"}, &out, &errOut); code != 2 {
		t.Fatal("ran without knowing its own path")
	}
	for _, config := range []string{"", "not json", `{"stacks":[]}`, `{"stacks":["relative"]}`, `{"stacks":["/srv/pangolin"],"other":1}`,
		`{"stacks":["/a/b","/a/c","/a/d","/a/e","/a/f","/a/g","/a/h","/a/i","/a/j"]}`} {
		env, f := testEnv(t, config)
		if _, err := env.loadConfig(); err == nil {
			t.Errorf("config %q accepted", config)
		}
		_ = f
	}
	if _, err := lookPath("definitely-not-a-program"); err == nil {
		t.Fatal("found a missing program")
	}
	if path, err := lookPath("sh"); err != nil || !filepath.IsAbs(path) {
		t.Fatalf("sh %q %v", path, err)
	}
	// A folder anyone can write to above the settings file is refused.
	env, _ = testEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.Chmod(filepath.Dir(env.config), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := env.loadConfig(); err == nil {
		t.Fatal("a world-writable folder was trusted")
	}
	env, _ = testEnv(t, `{"stacks":["/srv/pangolin"]}`)
	link := env.config + ".link"
	if err := os.Symlink(env.config, link); err != nil {
		t.Fatal(err)
	}
	env.config = link
	if _, err := env.loadConfig(); err == nil {
		t.Fatal("a symbolic link was trusted")
	}
	errOut.Reset()
	out.Reset()
	env, _ = testEnv(t, "")
	if code := env.run([]string{"check", "/srv/pangolin", Digest()}, &out, &errOut); code != 0 || out.String() != "config\n" {
		t.Fatalf("missing settings %q", out.String())
	}
	if code := env.run([]string{"probe", "/srv/pangolin"}, &out, &errOut); code != 2 {
		t.Fatal("ran without settings")
	}
	if code := RunHelper(nil, &out, &errOut); code != 2 {
		t.Fatal("helper ran with no arguments")
	}
}

// The SSH user must not be able to swap the Pangolin folder, or the
// .pabu-source and .pabu-stage folders beside it, under root.
func TestHelperRefusesFoldersOthersCanChange(t *testing.T) {
	run := func(env helperEnv, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := env.run(args, &out, &errOut)
		return code, out.String(), errOut.String()
	}
	// A parent anyone can write to.
	env, f, stack := testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.Chmod(filepath.Dir(stack), 0o777); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(env, "check", stack, Digest()); out != "owner\n" {
		t.Fatalf("writable parent check %q", out)
	}
	if code, _, errOut := run(env, "move-read-backup", stack); code != 2 || !strings.Contains(errOut, "owned by root") || f.calledWith {
		t.Fatalf("writable parent ran: %d %q", code, errOut)
	}
	// A parent the SSH user owns.
	env, f, stack = testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.Chmod(stack, 0o777); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(env, "stack-files", stack); code != 2 || f.calledWith {
		t.Fatal("a writable Pangolin folder was trusted")
	}
	// A Pangolin folder that is a link, or a file.
	env, f, stack = testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.Remove(stack); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(env.config), stack); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(env, "probe", stack); code != 2 || f.calledWith {
		t.Fatal("a linked Pangolin folder was trusted")
	}
	if err := os.Remove(stack); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stack, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(env, "probe", stack); code != 2 || !strings.Contains(errOut, "not a folder") || f.calledWith {
		t.Fatalf("a file was trusted as the Pangolin folder: %q", errOut)
	}
	// A destination that does not exist yet, under a parent only root can change.
	env, f, stack = testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.Remove(stack); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := run(env, "move-destination-check", stack); code != 0 || !f.calledWith {
		t.Fatalf("a new destination was refused: %d %q", code, errOut)
	}
	// A parent that does not exist.
	env, f, stack = testStackEnv(t, `{"stacks":["/srv/pangolin"]}`)
	if err := os.RemoveAll(filepath.Dir(stack)); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run(env, "probe", stack); code != 2 || f.calledWith {
		t.Fatal("ran with a missing parent folder")
	}
}
