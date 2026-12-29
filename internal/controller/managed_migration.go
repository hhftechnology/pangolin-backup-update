package controller

import (
	"context"
	"encoding/hex"
	"fmt"
	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type moveReview struct {
	revision                  int64
	digest, identity, project string
	expires                   time.Time
	access                    moveAccess
}
type moveStatus struct {
	Revision int64  `json:"revision"`
	Running  bool   `json:"running"`
	Stage    string `json:"stage"`
	Outcome  string `json:"outcome"`
	Changed  int    `json:"changed"`
	// Mode is the move's mode: automatic or assisted.
	Mode string `json:"mode,omitempty"`
	// Waiting is set while an assisted move waits for the operator's DNS
	// change. Changed then counts names public DNS already shows at the
	// destination.
	Waiting bool `json:"waiting,omitempty"`
}

func (e *inventoryEndpoints) rememberMoveReview(d *state.RehearsalDraft, gate migrationGate, project string) {
	e.jobs.Lock()
	defer e.jobs.Unlock()
	e.jobs.review = moveReview{}
	if gate.ManagedDashboard != "" && gate.Recovery == "isolated-only" {
		e.jobs.review = moveReview{revision: d.Revision, digest: gate.PlanSHA256, identity: d.InventoryIdentitySHA256, project: project, expires: time.Now().Add(10 * time.Minute)}
	}
}
func (e *inventoryEndpoints) managedMigrationStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	e.jobs.Lock()
	status := e.jobs.Move
	e.jobs.Unlock()
	if status.Revision != id {
		status = moveStatus{Revision: id, Stage: "idle"}
	}
	respondJSON(w, 200, status)
}

type movePlan struct {
	src, dst state.Host
	// srcIP and dstIP are the public service IPv4 addresses. SSH uses
	// src.IP and dst.IP, which may be private enrolled addresses.
	srcIP, dstIP string
	records      []state.Domain
	dashboard    string
	current      func(context.Context) bool
	marker       func(context.Context, migration.StagedHTTPSCheck) error
	checks       moveChecks
	access       moveAccess
	// answer reads what an address answers on port 443 for the destination
	// proof, and listening reports whether the source still accepts
	// connections. A plan without them refuses to move.
	answer    func(context.Context, string) string
	listening func(context.Context, string) bool
	// assisted moves wait for the operator to change DNS instead of writing
	// Cloudflare records. observe reads public DNS for that wait.
	assisted bool
	observe  func(context.Context, string, netip.Addr) (dnsobserve.Observation, error)
	// waitCtx ends the DNS wait early when the operator stops waiting.
	waitCtx context.Context
}

// stack is the source's Pangolin folder. The move installs it at the same
// path on the destination.
func (p movePlan) stack() string { return hostcheck.StackDir(p.src.StackPath) }

// destinationForStack is the destination checked for the source's folder.
func (p movePlan) destinationForStack() state.Host {
	h := p.dst
	h.StackPath = p.src.StackPath
	return h
}

func (e *inventoryEndpoints) movePlan(ctx context.Context, d *state.RehearsalDraft, review moveReview, dashboard string) (movePlan, bool) {
	var p movePlan
	checks, valid := parseMoveChecks(e.moveChecksJSON, d)
	assisted := d.Selection.MoveMode == state.MoveAssisted
	if (d.Selection.MoveMode != "" && !assisted) || !e.offersMoveMode(d.Selection.MoveMode) {
		return p, false
	}
	if !valid || dashboard != checks.Dashboard || e.archive == nil || e.archive.verifier == nil ||
		d.Stale || d.Revision != review.revision || d.InventoryIdentitySHA256 != review.identity || !time.Now().Before(review.expires) {
		return p, false
	}
	// The saved snapshot always includes verified_restore_required. Only
	// current() below can discharge it, including immediately before writes.
	for _, b := range d.Blockers {
		switch b {
		case "source_and_destination_preflight_required", "authoritative_dns_required", "verified_restore_required", "cutover_not_available":
		case "manual_dns_record":
			// The operator changes these records in an assisted move.
			if !assisted {
				return p, false
			}
		default:
			return p, false
		}
	}
	src, err := e.db.Host(ctx, d.Selection.SourceID)
	if err != nil {
		return p, false
	}
	dst, err := e.db.Host(ctx, d.Selection.DestinationID)
	if err != nil {
		return p, false
	}
	srcIP, dstIP := serviceAddress(src, e.enrollments), serviceAddress(dst, e.enrollments)
	for _, h := range []state.Host{src, dst} {
		if h.SSHPort == 0 || h.SSHUser == "root" {
			return p, false
		}
	}
	if srcIP == "" || dstIP == "" || dstIP != d.Selection.DestinationIPv4 || srcIP == dstIP ||
		src.IP == dst.IP || src.HostKeyFingerprint == dst.HostKeyFingerprint {
		return p, false
	}
	domains, err := e.db.Domains(ctx)
	if err != nil {
		return p, false
	}
	for _, v := range domains {
		if v.HostID != src.ID {
			continue
		}
		name, valid := canonicalDomain(v.Name)
		cloudflare := v.Provider == "cloudflare" && zoneIDPattern.MatchString(v.ZoneID)
		if !slices.Contains(d.Selection.DomainIDs, v.ID) || v.RecordType != "A" || (!cloudflare && !assisted) || v.ExpectedIP != srcIP || !valid || name != v.Name {
			return p, false
		}
		if name == dashboard {
			p.dashboard = name
		}
		p.records = append(p.records, v)
	}
	if p.dashboard == "" || len(p.records) != len(d.Selection.DomainIDs) {
		return p, false
	}
	hash, err := state.ComputeRehearsalIdentityV1(src, dst, p.records, d.Selection)
	if err != nil || hex.EncodeToString(hash[:]) != review.identity {
		return p, false
	}
	p.src, p.dst, p.srcIP, p.dstIP, p.checks, p.marker = src, dst, srcIP, dstIP, checks, migration.VerifyStagedHTTPS
	p.access = review.access
	p.answer, p.listening = answerProof, serviceListening
	p.assisted = assisted
	p.observe = func(ctx context.Context, name string, ip netip.Addr) (dnsobserve.Observation, error) {
		return observeDNS(ctx, nil, name, ip)
	}
	p.current = func(ctx context.Context) bool {
		select {
		case e.archive.slot <- struct{}{}:
			defer func() { <-e.archive.slot }()
		default:
			return false
		}
		signature, err := e.archive.recheckGateRecovery(ctx, *d.RecoveryReference)
		if err != nil || signature == "" || e.moveDigest(d, review.project, signature) != review.digest {
			return false
		}
		settings, err := e.settings.db.Get(ctx)
		if err != nil || e.settings.effective(settings).Project != review.project {
			return false
		}
		latest, err := e.db.Rehearsal(ctx)
		return err == nil && latest != nil && !latest.Stale && latest.Revision == review.revision && latest.InventoryIdentitySHA256 == review.identity && sameRecoveryReference(latest.RecoveryReference, d.RecoveryReference) && time.Now().Before(review.expires)
	}
	return p, p.current(ctx)
}

func (e *inventoryEndpoints) startManagedMigration(w http.ResponseWriter, r *http.Request) {
	if e.settings.readOnly {
		problem(w, 403, "Use a private controller origin with write access. This controller runs read-only (PABU_READ_ONLY).")
		return
	}
	if e.settings.refusePrivate(w, r, "Use a private controller origin with write access") {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var body struct {
		Digest         string     `json:"planSha256"`
		Confirmation   string     `json:"confirmation"`
		Dashboard      string     `json:"dashboard"`
		SourceKey      string     `json:"sourceKey"`
		DestinationKey string     `json:"destinationKey"`
		Token          string     `json:"token"`
		Access         moveAccess `json:"confirmedAccess"`
	}
	if !decodeInventory(w, r, &body) {
		return
	}
	d := e.currentRehearsal(w, r, id)
	if d == nil {
		return
	}
	if d.Selection.MoveMode == state.MoveManual || !e.offersMoveMode(d.Selection.MoveMode) {
		problem(w, 409, "This move is set to "+apiMoveMode(d.Selection.MoveMode)+", which this controller does not run. Change the move mode and save the draft again, or follow the manual steps.")
		return
	}
	e.jobs.Lock()
	review := e.jobs.review
	e.jobs.Unlock()
	preflight := r.Pattern == "POST /api/v1/managed-migration/{id}/preflight"
	if body.Digest == "" || body.Digest != review.digest {
		problem(w, 409, "Review current recovery evidence and configured route checks, then confirm the exact destination")
		return
	}
	if preflight {
		if body.Token != "" || body.Confirmation != "" || body.Access != (moveAccess{}) {
			problem(w, 400, "Only SSH keys and review details are needed to check access.")
			return
		}
	} else if review.access.Path == "" || body.Access != review.access || body.Confirmation != "MOVE "+d.Selection.DestinationIPv4 {
		problem(w, 409, "Check and confirm the destination folder, owner, group and mode first.")
		return
	}
	plan, ok := e.movePlan(r.Context(), d, review, body.Dashboard)
	if !ok {
		problem(w, 409, "Review again. Select every source name pointing at the source's public IPv4, and enroll any private SSH address with its public serviceIPv4.")
		return
	}
	if plan.assisted && body.Token != "" {
		problem(w, 400, "An assisted move takes no DNS token. You change the records yourself.")
		return
	}
	source, err1 := ssh.ParsePrivateKey([]byte(body.SourceKey))
	dest, err2 := ssh.ParsePrivateKey([]byte(body.DestinationKey))
	if err1 != nil || err2 != nil || (!preflight && !plan.assisted && body.Token == "") || len(body.Token) > 512 {
		problem(w, 400, "Check both unencrypted SSH keys and the token for cutover.")
		return
	}
	release, ok := beginHostOperation()
	if !ok {
		problem(w, 409, "A host operation is already running")
		return
	}
	if preflight {
		defer release()
		e.reviewMoveAccess(w, r, plan, review, source, dest)
		return
	}
	status := moveStatus{Revision: id, Running: true, Stage: "Preflight", Mode: apiMoveMode(d.Selection.MoveMode)}
	e.jobs.Lock()
	if e.jobs.review != review || (e.jobs.Move.Revision == id && e.jobs.Move.Outcome != "" && e.jobs.Move.Outcome != "unchanged" && e.jobs.Move.Outcome != "restored") {
		e.jobs.Unlock()
		release()
		problem(w, 409, "Review the saved move again")
		return
	}
	e.jobs.review = moveReview{}
	previous := e.jobs.Move
	e.jobs.Move = status
	if e.jobs.persist() != nil {
		e.jobs.Move = previous
		e.jobs.Unlock()
		release()
		problem(w, 503, "Could not record the operation before starting.")
		return
	}
	e.jobs.Unlock()
	recordAudit(e.db, "migration_started", fmt.Sprintf("revision %d", id))
	total := len(plan.records)
	go func(token string) {
		defer release()
		limit := 90 * time.Minute
		if plan.assisted {
			limit += assistedWait
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		wait, stop := context.WithCancel(ctx)
		defer stop()
		e.jobs.Lock()
		e.jobs.stopWaiting = stop
		e.jobs.Unlock()
		defer func() {
			e.jobs.Lock()
			e.jobs.stopWaiting = nil
			e.jobs.Unlock()
		}()
		plan.waitCtx = wait
		e.runManagedMove(ctx, plan, source, dest, token, func(s moveStatus) {
			s.Revision = id
			s.Mode = status.Mode
			// Record the outcome before publishing it, so anyone who sees the
			// final status also finds it in the activity log.
			if !s.Running && s.Outcome != "" {
				recordAudit(e.db, "migration_finished", fmt.Sprintf("%s %d/%d records", s.Outcome, s.Changed, total))
			}
			e.jobs.reportMove(s)
		})
	}(body.Token)
	respondJSON(w, 202, status)
}

// stopWaitingForDNS ends an assisted move's wait for the operator's DNS
// change. Nothing on either host changes: the destination keeps running, the
// source stays stopped, and the operator finishes the records by hand.
func (e *inventoryEndpoints) stopWaitingForDNS(w http.ResponseWriter, r *http.Request) {
	if e.settings.readOnly {
		problem(w, 403, "Use a private controller origin with write access. This controller runs read-only (PABU_READ_ONLY).")
		return
	}
	if e.settings.refusePrivate(w, r, "Use a private controller origin with write access") {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	e.jobs.Lock()
	defer e.jobs.Unlock()
	if e.jobs.Move.Revision != id || !e.jobs.Move.Running || !e.jobs.Move.Waiting || e.jobs.stopWaiting == nil {
		problem(w, 409, "This move is not waiting for a DNS change.")
		return
	}
	e.jobs.stopWaiting()
	// No body: the dashboard reads the move's status for what happens next.
	w.WriteHeader(http.StatusNoContent)
}
