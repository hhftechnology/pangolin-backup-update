package controller

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type moveReview struct {
	revision                  int64
	digest, identity, project string
	expires                   time.Time
}
type moveStatus struct {
	Revision int64  `json:"revision"`
	Running  bool   `json:"running"`
	Stage    string `json:"stage"`
	Outcome  string `json:"outcome"`
	Changed  int    `json:"changed"`
}

func (e *inventoryEndpoints) rememberMoveReview(d *state.RehearsalDraft, digest, project string) {
	e.jobs.Lock()
	defer e.jobs.Unlock()
	e.jobs.review = moveReview{d.Revision, digest, d.InventoryIdentitySHA256, project, time.Now().Add(10 * time.Minute)}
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
	src, dst  state.Host
	records   []state.Domain
	dashboard string
	current   func(context.Context) bool
}

func (e *inventoryEndpoints) movePlan(ctx context.Context, d *state.RehearsalDraft, review moveReview, dashboard string) (movePlan, bool) {
	var p movePlan
	if d.Stale || d.Revision != review.revision || d.InventoryIdentitySHA256 != review.identity || !time.Now().Before(review.expires) {
		return p, false
	}
	for _, b := range d.Blockers {
		switch b {
		case "source_and_destination_preflight_required", "authoritative_dns_required", "verified_restore_required", "cutover_not_available":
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
	for _, h := range []state.Host{src, dst} {
		ip, err := netip.ParseAddr(h.IP)
		if err != nil || !ip.Is4() || !publicAddress(ip) || h.SSHPort == 0 || h.SSHUser == "root" {
			return p, false
		}
	}
	if dst.IP != d.Selection.DestinationIPv4 || src.IP == dst.IP || src.HostKeyFingerprint == dst.HostKeyFingerprint {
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
		if !slices.Contains(d.Selection.DomainIDs, v.ID) || v.RecordType != "A" || v.Provider != "cloudflare" || !zoneIDPattern.MatchString(v.ZoneID) || v.ExpectedIP != src.IP || !valid || name != v.Name {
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
	p.src, p.dst = src, dst
	p.current = func(ctx context.Context) bool {
		settings, err := e.settings.db.Get(ctx)
		if err != nil || e.settings.effective(settings).Project != review.project {
			return false
		}
		latest, err := e.db.Rehearsal(ctx)
		return err == nil && latest != nil && !latest.Stale && latest.Revision == review.revision && latest.InventoryIdentitySHA256 == review.identity && sameRecoveryReference(latest.RecoveryReference, d.RecoveryReference)
	}
	return p, p.current(ctx)
}

func (e *inventoryEndpoints) startManagedMigration(w http.ResponseWriter, r *http.Request) {
	if e.settings.readOnly || !e.settings.acceptsPrivateNotificationSetup(r) {
		problem(w, 403, "Use a private controller origin with write access.")
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var body struct {
		Digest         string `json:"planSha256"`
		Confirmation   string `json:"confirmation"`
		Dashboard      string `json:"dashboard"`
		SourceKey      string `json:"sourceKey"`
		DestinationKey string `json:"destinationKey"`
		Token          string `json:"token"`
	}
	if !decodeInventory(w, r, &body) {
		return
	}
	d := e.currentRehearsal(w, r, id)
	if d == nil {
		return
	}
	e.jobs.Lock()
	review := e.jobs.review
	e.jobs.Unlock()
	if body.Digest == "" || body.Digest != review.digest || body.Confirmation != "MOVE "+d.Selection.DestinationIPv4 {
		problem(w, 409, "Review the saved move and confirm the exact destination")
		return
	}
	plan, ok := e.movePlan(r.Context(), d, review, body.Dashboard)
	if !ok {
		problem(w, 409, "Review again and select all source names with exact public host addresses")
		return
	}
	source, err1 := ssh.ParsePrivateKey([]byte(body.SourceKey))
	dest, err2 := ssh.ParsePrivateKey([]byte(body.DestinationKey))
	if err1 != nil || err2 != nil || body.Token == "" || len(body.Token) > 512 {
		problem(w, 400, "Provide two unencrypted SSH private keys and a Cloudflare token")
		return
	}
	release, ok := beginHostOperation()
	if !ok {
		problem(w, 409, "A host operation is already running")
		return
	}
	status := moveStatus{Revision: id, Running: true, Stage: "Preflight"}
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
	go func(token string) {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Minute)
		defer cancel()
		runManagedMove(ctx, plan, source, dest, token, func(s moveStatus) {
			s.Revision = id
			e.jobs.reportMove(s)
		})
	}(body.Token)
	respondJSON(w, 202, status)
}
