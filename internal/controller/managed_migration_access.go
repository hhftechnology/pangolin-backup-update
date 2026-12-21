package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

// The archive preserves numeric ownership. Never guess accounts or chown the
// extracted tree to the SSH login, which may be a different operator.
type moveAccess struct {
	Path    string `json:"path"`
	SSHUser string `json:"sshUser"`
	Owner   string `json:"owner"`
	Group   string `json:"group"`
	UID     int64  `json:"uid"`
	GID     int64  `json:"gid"`
	Mode    string `json:"mode"`
}

const readMoveAccess = `python3 -I -c '
import grp,json,os,pwd,stat
path=os.environ["S"]
s=os.lstat(path)
mode=stat.S_IMODE(s.st_mode)
if os.geteuid()!=0 or not stat.S_ISDIR(s.st_mode) or os.path.realpath(path)!=path: raise SystemExit(1)
if mode & 0o700 != 0o700 or mode & 0o7002: raise SystemExit(1)
print(json.dumps(dict(path=path,owner=pwd.getpwuid(s.st_uid).pw_name,group=grp.getgrgid(s.st_gid).gr_name,uid=s.st_uid,gid=s.st_gid,mode=format(mode,"04o"))))
'`

const checkMoveAccess = `python3 -I -c '
import grp,json,os,pwd,sys
a=json.load(sys.stdin)
if os.geteuid()!=0 or os.environ.get("SUDO_USER")!=a["sshUser"]: sys.exit(1)
if pwd.getpwnam(a["owner"]).pw_uid!=a["uid"] or grp.getgrnam(a["group"]).gr_gid!=a["gid"]: sys.exit(1)
if pwd.getpwuid(a["uid"]).pw_name!=a["owner"] or grp.getgrgid(a["gid"]).gr_name!=a["group"]: sys.exit(1)
parent=os.environ["P"]
s=os.stat(parent)
if os.path.realpath(parent)!=parent or s.st_uid!=0 or s.st_mode & 0o022: sys.exit(1)
if os.statvfs(parent).f_flag & os.ST_RDONLY or not os.access(parent,os.W_OK|os.X_OK): sys.exit(1)
if a["path"]!=os.environ["S"] or os.path.lexists(a["path"]) or os.path.lexists(parent+"/.pabu-stage"): sys.exit(1)
'`

func readAccess(host moveHost, user, stack string) (moveAccess, bool) {
	var b moveBuffer
	var a moveAccess
	if host.run(readMoveAccess, nil, &b) != nil || json.Unmarshal(b.Bytes(), &a) != nil ||
		a.Path != stack || a.Owner == "" || a.Group == "" || a.Mode == "" || user == "" {
		return moveAccess{}, false
	}
	a.SSHUser = user
	return a, true
}

func verifyAccess(src, dst moveHost, user, stack string) (moveAccess, bool) {
	a, ok := readAccess(src, user, stack)
	if !ok {
		return moveAccess{}, false
	}
	data, err := json.Marshal(a)
	return a, err == nil && dst.run(checkMoveAccess, bytes.NewReader(data), nil) == nil
}

func (e *inventoryEndpoints) reviewMoveAccess(w http.ResponseWriter, r *http.Request, plan movePlan, review moveReview, source, dest ssh.Signer) {
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	src, err := dialMove(ctx, plan.src, source)
	if err != nil {
		problem(w, 409, "Check the source SSH login and pinned host key.")
		return
	}
	src.stack = plan.stack()
	defer func() { _ = src.Close() }()
	dst, err := dialMove(ctx, plan.dst, dest)
	if err != nil {
		problem(w, 409, "Check the destination SSH login and pinned host key.")
		return
	}
	dst.stack = plan.stack()
	defer func() { _ = dst.Close() }()
	if gaps := e.checkMoveHosts(ctx, plan, src.Client, dst.Client); gaps != "" {
		problem(w, 409, gaps)
		return
	}
	access, ok := verifyAccess(src, dst, plan.dst.SSHUser, plan.stack())
	if !ok {
		stack := plan.stack()
		problem(w, 409, "Check non-interactive sudo, the source directory mode, matching user and group IDs, and an unused "+stack+" under a writable root-owned "+hostcheck.StackParent(stack)+".")
		return
	}
	if !plan.current(ctx) {
		problem(w, 409, "The saved move or recovery evidence changed. Review again.")
		return
	}
	e.jobs.Lock()
	defer e.jobs.Unlock()
	if e.jobs.review != review {
		problem(w, 409, "The migration review changed. Review again.")
		return
	}
	e.jobs.review.access = access
	respondJSON(w, 200, access)
}

// checkMoveHosts runs the prerequisite probe on both hosts as their SSH users
// and saves the reports for the dashboard. It returns a summary of any gap.
func (e *inventoryEndpoints) checkMoveHosts(ctx context.Context, plan movePlan, src, dst *ssh.Client) string {
	var gaps []string
	var sourceFacts hostcheck.Facts
	for _, side := range []struct {
		host    state.Host
		client  *ssh.Client
		feature string
		label   string
	}{
		{plan.src, src, hostcheck.MigrationSource, "Source"},
		{plan.destinationForStack(), dst, hostcheck.MigrationDestination, "Destination"},
	} {
		if side.client == nil {
			continue
		}
		rec, facts, err := probeHost(ctx, side.host, sshRunner(side.client))
		if err != nil {
			e.jobs.failedCheck(side.host)
			gaps = append(gaps, side.label+" prerequisite check did not finish")
			continue
		}
		if side.feature == hostcheck.MigrationSource {
			sourceFacts = facts
		} else {
			rec.Result.CheckMoveSpace(sourceFacts, facts)
		}
		e.jobs.recordCheck(rec)
		if missing := rec.Result.Missing(side.feature); len(missing) > 0 {
			gaps = append(gaps, side.label+" is missing "+strings.Join(missing, ", "))
		}
	}
	if len(gaps) == 0 {
		return ""
	}
	return fitProblem(strings.Join(gaps, ". ")+". Open Hosts & DNS to see how to install them.",
		"Some prerequisites are missing on the source or destination. Open Hosts & DNS to see how to install them.")
}
