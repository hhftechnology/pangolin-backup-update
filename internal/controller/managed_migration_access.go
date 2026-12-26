package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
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

const readMoveAccess = hostops.ReadMoveAccess

const checkMoveAccess = hostops.CheckMoveAccess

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
	if gaps := e.checkMovePair(ctx, plan, &src, &dst); gaps != "" {
		problem(w, 409, gaps)
		return
	}
	access, ok := verifyAccess(src, dst, plan.dst.SSHUser, plan.stack())
	if !ok {
		stack := plan.stack()
		problem(w, 409, "Check non-interactive sudo, the source directory mode, matching user and group IDs, and an unused "+stack+" under a writable root-owned "+hostcheck.StackParent(stack)+".")
		return
	}
	switch plan.proveDestination(ctx, &src, &dst) {
	case proofIndependent:
	case proofLocalOnly:
		problem(w, 409, "The destination's public IPv4 "+plan.dstIP+" answered, but only from the destination itself, so reachability from the Internet is unverified. This controller may run on the destination. Allow TCP 443 on the destination from the source's public IPv4 while you check, then check again.")
		return
	default:
		problem(w, 409, "The destination's public IPv4 "+plan.dstIP+" did not answer from this destination. Check the address, its firewall for port 443 from this controller, and that nothing else uses port 443 there.")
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
	gaps, _ := e.checkMoveFacts(ctx, plan, src, dst)
	return gaps
}

// checkMovePair checks both hosts and has each connection use the pabu-host
// helper when its probe ran through it.
func (e *inventoryEndpoints) checkMovePair(ctx context.Context, plan movePlan, src, dst *moveSSH) string {
	gaps, helpers := e.checkMoveFacts(ctx, plan, src.Client, dst.Client)
	src.helper, dst.helper = helpers[0], helpers[1]
	return gaps
}

func (e *inventoryEndpoints) checkMoveFacts(ctx context.Context, plan movePlan, src, dst *ssh.Client) (string, [2]bool) {
	var gaps []string
	var helpers [2]bool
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
			helpers[0] = hostcheck.UsesHelper(facts)
		} else {
			helpers[1] = hostcheck.UsesHelper(facts)
			rec.Result.CheckMoveSpace(sourceFacts, facts)
		}
		e.jobs.recordCheck(rec)
		if missing := rec.Result.Missing(side.feature); len(missing) > 0 {
			gaps = append(gaps, side.label+" is missing "+strings.Join(missing, ", "))
		}
	}
	if len(gaps) == 0 {
		return "", helpers
	}
	return fitProblem(strings.Join(gaps, ". ")+". Open Hosts & DNS to see how to install them.",
		"Some prerequisites are missing on the source or destination. Open Hosts & DNS to see how to install them."), helpers
}
