// Package hostops names every command the controller runs as root on a VPS.
//
// Without the helper, the SSH user needs full passwordless sudo, because the
// controller sends each script as text to sudo bash or sudo python3. With the
// pabu-host helper installed, sudo allows only the helper. The helper carries
// the same scripts, runs one of them by name, and accepts nothing but the
// operation name, a Pangolin folder that root listed in a root-owned file, and
// for the upgrade two version numbers and a job id. It never runs script text
// sent over SSH.
package hostops

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

const (
	// HelperPath is where an administrator installs the root-owned helper.
	HelperPath = "/usr/local/libexec/pabu-host"
	// ConfigPath lists the Pangolin folders the helper may act on.
	ConfigPath = "/etc/pabu-host/root.json"
	// SudoersPath is the sudoers drop-in that allows only the helper.
	SudoersPath = "/etc/sudoers.d/pangolin-backup"
)

// UpgradeScript is the fixed Pangolin upgrade. The caller supplies old,
// target, job and stack as a first Python line.
//
//go:embed upgrade.py
var UpgradeScript string

type kind int

const (
	// shell runs the script with sh -c. Its text may hold a here-document.
	shell kind = iota
	// move runs the script with bash -euo pipefail after S, P and N are set.
	move
	// upgrade runs the upgrade with Python after its parameters are set.
	upgrade
)

type operation struct {
	kind   kind
	script string
}

// The keys are what sudo logs and what the helper accepts.
var operations = map[string]operation{
	"probe":                  {shell, hostcheck.Script},
	"sqlite-probe":           {shell, ProbeSQLite},
	"sqlite-snapshot":        {shell, SnapshotSQLite},
	"stack-files":            {shell, StackFilesScript},
	"upgrade":                {upgrade, UpgradeScript},
	"move-read-access":       {move, ReadMoveAccess},
	"move-check-access":      {move, CheckMoveAccess},
	"move-check-peers":       {move, CheckPeers},
	"move-check-denial":      {move, CheckDenial},
	"move-source-check":      {move, SourceCheck},
	"move-destination-check": {move, DestinationCheck},
	"move-source-stopped":    {move, SourceStopped},
	"move-stop-source":       {move, StopSource},
	"move-backup-source":     {move, BackupSource},
	"move-read-backup":       {move, ReadBackup},
	"move-receive-backup":    {move, ReceiveBackup},
	"move-install-backup":    {move, InstallBackup},
	"move-start-destination": {move, StartDestination},
	"move-restart-source":    {move, RestartSource},
	"move-prove-address":     {move, ProveServiceAddress},
	"move-peer-proof":        {move, ReadPeerProof},
}

// StackFilesScript streams the Compose file, its optional override and .env,
// and the config folder without the live database. S is the stack folder.
// CrowdSec keeps writing its own SQLite database while this runs, so where
// tar is GNU tar a stock config/crowdsec/db/crowdsec.db is sent as an online
// SQLite backup taken first, under the same name, in place of the live file
// and its sidecars, which could otherwise be read at different moments. Any
// failure there fails the stream. BusyBox tar has no --transform and no
// positional -C, so there the live file is sent as before. The script holds
// no single quote, so it can be quoted for sh -c.
const StackFilesScript = `cd /opt/pangolin && set -- docker-compose.yml config && for f in docker-compose.override.yml .env; do if [ -f "$f" ]; then set -- "$@" "$f"; fi; done && w= && c=config/crowdsec/db/crowdsec.db && if [ -f "$c" ] && [ ! -L "$c" ] && tar --version 2>/dev/null | grep -q "GNU tar"; then w=$(mktemp -d) && python3 -I - "$c" "$w/db" <<\PY || { rm -rf "$w"; exit 1; }
` + crowdSecSnapshot + `
PY
set -- "--exclude=$c" "--exclude=$c-*" "--transform=s,^db\$,$c,S" "$@" -C "$w" db; fi && tar -cf - --exclude=config/db "$@"; s=$?; if [ -n "$w" ]; then rm -rf "$w"; fi; exit $s`

// crowdSecSnapshot copies the SQLite database in argv[1] to argv[2] with the
// online backup API, in one step so a busy CrowdSec cannot restart it, and
// checks the copy. It refuses a linked path, a database larger than the
// largest archive (2048 MiB) and a copy that takes over two minutes.
const crowdSecSnapshot = `import os,pathlib,sqlite3,sys,time
p=pathlib.Path(sys.argv[1]).absolute()
if os.path.realpath(p)!=str(p) or not p.is_file(): sys.exit(1)
src=sqlite3.connect(p.as_uri()+"?mode=ro",uri=True,timeout=10)
if src.execute("pragma page_count").fetchone()[0]*src.execute("pragma page_size").fetchone()[0]>2147483648: sys.exit(1)
end=time.monotonic()+120
def check(status,left,total):
    if time.monotonic()>end: raise TimeoutError()
dst=sqlite3.connect(sys.argv[2])
src.backup(dst,progress=check)
ok=dst.execute("pragma quick_check").fetchall()==[("ok",)]
dst.close()
src.close()
sys.exit(0 if ok else 1)`

var (
	versionPattern = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){1,3}$`)
	jobPattern     = regexp.MustCompile(`^pabu-[A-Z2-7]{26}$`)
)

// ErrUnknown is returned for an operation the helper does not carry.
var ErrUnknown = errors.New("unknown operation")

// Names lists the operations in a stable order.
func Names() []string {
	names := make([]string, 0, len(operations))
	for name := range operations {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Digest identifies this exact set of scripts. The controller and the helper
// must match, so a helper from another release is never used.
func Digest() string {
	h := sha256.New()
	for _, name := range Names() {
		op := operations[name]
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00%s\x00", name, op.kind, len(op.script), op.script)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// MoveOperation returns the helper name of one fixed migration script.
func MoveOperation(script string) (string, bool) {
	for _, name := range Names() {
		if op := operations[name]; op.kind == move && op.script == script {
			return name, true
		}
	}
	return "", false
}

// validArgs checks everything that reaches the helper's command line.
func validArgs(name, stack string, extra []string) error {
	op, ok := operations[name]
	if !ok {
		return ErrUnknown
	}
	if !hostcheck.ValidStackPath(stack) {
		return errors.New("invalid Pangolin folder")
	}
	switch {
	case op.kind == upgrade:
		if len(extra) != 3 || !versionPattern.MatchString(extra[0]) || !versionPattern.MatchString(extra[1]) || !jobPattern.MatchString(extra[2]) {
			return errors.New("the upgrade takes two version numbers and a job id")
		}
	case len(extra) != 0:
		return errors.New("this operation takes only the Pangolin folder")
	}
	return nil
}

// Invocation is the SSH command that asks the helper, through sudo, to run
// one operation. Every argument is validated, so nothing needs quoting.
func Invocation(name, stack string, extra ...string) (string, error) {
	if err := validArgs(name, stack, extra); err != nil {
		return "", err
	}
	return strings.Join(append([]string{"sudo", "-n", HelperPath, "root", name, stack}, extra...), " "), nil
}

// CheckInvocation asks the helper whether it can serve this folder with this
// controller's scripts. It prints ok, stale, stack or config.
func CheckInvocation(stack string) string {
	if !hostcheck.ValidStackPath(stack) {
		stack = hostcheck.DefaultStack
	}
	return "sudo -n " + HelperPath + " root check " + stack + " " + Digest()
}

// stackVars defines S (the stack folder), P (its parent) and N (its name).
func stackVars(stack string) string {
	parent := hostcheck.StackParent(stack)
	return "S=" + stack + " P=" + parent + " N=" + stack[len(parent)+1:] + "\nexport S P N\n"
}

// Command returns the program and arguments the helper executes for one
// operation, after the same validation as Invocation.
func Command(name, stack string, extra ...string) ([]string, error) {
	if err := validArgs(name, stack, extra); err != nil {
		return nil, err
	}
	op := operations[name]
	switch op.kind {
	case move:
		return []string{"bash", "-euo", "pipefail", "-c", stackVars(stack) + "umask 077\n" + op.script}, nil
	case upgrade:
		return []string{"python3", "-I", "-c", "old, target, job, stack = '" + extra[0] + "', '" + extra[1] + "', '" + extra[2] + "', '" + stack + "'\n" + op.script}, nil
	}
	script := op.script
	switch name {
	case "probe":
		script = strings.Replace(script, "d="+hostcheck.DefaultStack+"\n", "d="+stack+"\n", 1)
	case "sqlite-probe", "sqlite-snapshot":
		script = strings.ReplaceAll(script, "'"+hostcheck.DefaultStack+"/config/db/db.sqlite'", "'"+stack+"/config/db/db.sqlite'")
	case "stack-files":
		script = strings.Replace(script, "cd "+hostcheck.DefaultStack+" ", "cd "+stack+" ", 1)
	}
	return []string{"sh", "-c", script}, nil
}

func init() { hostcheck.HelperDigest = Digest() }
