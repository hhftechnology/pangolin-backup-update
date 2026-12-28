package controller

import (
	"context"
	"net/netip"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type moveProvider interface {
	lookup(context.Context, state.Domain, string) string
	change(context.Context, state.Domain, string, string) bool
}

// observeDNS checks public DNS before a move. Tests replace it.
var observeDNS = dnsobserve.Check

func (e *inventoryEndpoints) runManagedMove(ctx context.Context, p movePlan, source, dest ssh.Signer, token string, report func(moveStatus)) {
	src, err := dialMove(ctx, p.src, source)
	if err != nil {
		report(moveStatus{Stage: "Source SSH identity or authentication", Outcome: "unchanged"})
		return
	}
	src.stack = p.stack()
	defer func() { _ = src.Close() }()
	dst, err := dialMove(ctx, p.dst, dest)
	if err != nil {
		report(moveStatus{Stage: "Destination SSH identity or authentication", Outcome: "unchanged"})
		return
	}
	dst.stack = p.stack()
	defer func() { _ = dst.Close() }()
	probe := func(ip string) bool {
		return migration.ProbeStagedPangolin(ctx, p.dashboard, netip.AddrPortFrom(netip.MustParseAddr(ip), 443), nil) == nil
	}
	for _, d := range p.records {
		observation, err := observeDNS(ctx, nil, d.Name, netip.MustParseAddr(p.srcIP))
		if err != nil || observation.Status != "match" {
			report(moveStatus{Stage: "Public source DNS for " + d.Name, Outcome: "unchanged"})
			return
		}
	}
	// A reviewed VPS can lose a prerequisite before the operator confirms.
	checkCtx, cancel := context.WithTimeout(ctx, 2*hostCheckTimeout)
	defer cancel()
	if gaps := e.checkMovePair(checkCtx, p, &src, &dst); gaps != "" {
		report(moveStatus{Stage: "VPS prerequisites changed. Review Hosts & DNS.", Outcome: "unchanged"})
		return
	}
	executeMove(ctx, p, src, dst, newMoveDNS(token), probe, report)
}

// sourceLinksStage names the source check's refusal of a link, device, pipe
// or socket, so the owner sees why before anything stops.
const sourceLinksStage = "Source folder holds a link, device, pipe or socket a move can't copy. Moves keep only CrowdSec's own links. Review Hosts & DNS."

// sourceUnreadStage names the source check's failure to read every entry of
// the folder. That is no unsupported entry, so it gets its own advice.
const sourceUnreadStage = "The source folder could not be read in full: a folder in it is unreadable, or a file changed during the check. Nothing was stopped. Try again, and check the folder's permissions if it repeats."

// localProofStage says the destination's address answered, but only the
// destination itself saw it, so public reachability is unverified.
const localProofStage = "The destination's public IPv4 answered only from the destination itself, so reachability from the Internet is unverified. Allow TCP 443 on the destination from the source's public IPv4 while the move checks it, then try again."

func executeMove(ctx context.Context, p movePlan, src, dst moveHost, dns moveProvider, probe func(string) bool, report func(moveStatus)) {
	status := moveStatus{Running: true}
	step := func(s string) { status.Stage = s; report(status) }
	outcome := "unchanged"
	defer func() {
		if outcome == "restart" {
			outcome = "check-source"
			if src.run(restartSource, nil, nil) == nil && probe(p.srcIP) {
				outcome = "restored"
			}
		}
		status.Running = false
		status.Outcome = outcome
		report(status)
	}()
	step("Source layout, running services and free space")
	size, exit := measureMoveStatus(src, sourceCheck)
	switch exit {
	case sourceLinksRefused:
		step(sourceLinksStage)
		return
	case sourceLinksUnread:
		step(sourceUnreadStage)
		return
	}
	if size <= 0 || size > 1<<60 {
		return
	}
	step("Destination ports, empty install path and free space")
	if measureMove(dst, destinationCheck) < size*3+(1<<30) {
		return
	}
	step("Source Pangolin HTTPS and initial setup")
	if !probe(p.srcIP) {
		return
	}
	step("Verifying source resource markers, Newt peers and protection profile")
	if !p.verify(ctx, p.srcIP, src) {
		return
	}
	ids := map[int64]string{}
	for _, d := range p.records {
		if p.assisted {
			break
		}
		step("Checking Cloudflare for " + d.Name)
		ids[d.ID] = dns.lookup(ctx, d, p.srcIP)
		if ids[d.ID] == "" {
			return
		}
	}
	step("Rechecking saved identities")
	if !p.current(ctx) {
		return
	}
	step("Rechecking destination folder, sudo, owner, group and mode")
	if access, ok := verifyAccess(src, dst, p.dst.SSHUser, p.stack()); !ok || access != p.access {
		return
	}
	step("Proving the destination's public IPv4 reaches it")
	switch p.proveDestination(ctx, src, dst) {
	case proofIndependent:
	case proofLocalOnly:
		step(localProofStage)
		return
	default:
		return
	}
	step("Stopping source services")
	outcome = "restart"
	if src.run(stopSource, nil, nil) != nil {
		return
	}
	step("Confirming the source's public IPv4 stopped answering")
	if !p.sourceWentDark(ctx) {
		return
	}
	step("Creating, transferring and verifying the offline backup")
	if !copyMove(src, dst) {
		return
	}
	step("Confirming restored folder ownership and permissions")
	if access, ok := readAccess(dst, p.dst.SSHUser, p.stack()); !ok || access != p.access || !p.current(ctx) || src.run(sourceStopped, nil, nil) != nil {
		return
	}
	// A lost SSH reply may mean the destination already started. Never
	// automatically bring the old writer online beyond this boundary.
	outcome = "check-destination"
	step("Starting destination services")
	if dst.run(startDestination, nil, nil) != nil {
		return
	}
	// sourceIsStopped only reads the source; oneWriter also records the
	// outcome. The assisted wait runs checks it may abandon, so it gets the
	// read alone and decides the outcome itself.
	sourceIsStopped := func() bool { return src.run(sourceStopped, nil, nil) == nil }
	oneWriter := func() bool {
		if !sourceIsStopped() {
			outcome = "check-writers"
			return false
		}
		return true
	}
	step("Verifying destination dashboard, resource markers, Newt and CrowdSec")
	ready := func() bool {
		return probe(p.dstIP) && p.verify(ctx, p.dstIP, dst) && p.checks.verifyDenial(src, p.srcIP, p.dstIP)
	}
	for attempt := 0; ; attempt++ {
		if !oneWriter() {
			return
		}
		if ready() {
			break
		}
		if attempt >= 11 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	step("Rechecking DNS and saved identities before cutover")
	if !p.current(ctx) {
		return
	}
	if p.assisted {
		outcome = p.awaitOperatorDNS(ctx, &status, report, sourceIsStopped, ready)
		switch outcome {
		case "complete":
			status.Stage = "Public DNS shows the destination for every name"
		case "check-writers":
		default:
			outcome = "check-dns"
		}
		return
	}
	for _, d := range p.records {
		if dns.lookup(ctx, d, p.srcIP) != ids[d.ID] {
			return
		}
	}
	for _, d := range p.records {
		step("Updating and verifying " + d.Name)
		if !oneWriter() || !ready() || !p.current(ctx) || !oneWriter() ||
			dns.lookup(ctx, d, p.srcIP) != ids[d.ID] || ctx.Err() != nil {
			return
		}
		outcome = "check-dns"
		if !dns.change(ctx, d, ids[d.ID], p.dstIP) {
			return
		}
		status.Changed++
	}
	step("Confirming services and source shutdown after DNS changes")
	if !oneWriter() || !ready() {
		return
	}
	outcome = "complete"
	status.Stage = "Destination healthy and Cloudflare records verified"
}

// assistedWait is how long an assisted move waits for the operator's DNS
// change before it ends and leaves the rest to them.
var assistedWait = 4 * time.Hour

// assistedPoll is how often an assisted move reads public DNS.
var assistedPoll = 30 * time.Second

// awaitOperatorDNS waits until public DNS shows the destination's proven
// public IPv4 for every name, keeping the source stopped and checking the
// destination now and then. It returns complete, check-writers or check-dns.
// Stop waiting also ends a host check that is still running, so a stuck SSH
// command cannot hold the move after the operator stopped it.
func (p movePlan) awaitOperatorDNS(ctx context.Context, status *moveStatus, report func(moveStatus), sourceIsStopped, ready func() bool) string {
	wait := p.waitCtx
	if wait == nil {
		wait = ctx
	}
	status.Waiting, status.Changed = true, 0
	status.Stage = "Change each record to " + p.dstIP + " at your DNS provider. The source stays stopped."
	report(*status)
	defer func() { status.Waiting = false }()
	stopped := func() string {
		status.Stage = "Stopped waiting. Finish the DNS change yourself."
		return "check-dns"
	}
	// writers reports check-writers when the source no longer reads as
	// stopped, so the operator is told to stop writes on both hosts.
	writers := func() string {
		ok, ended := untilStopped(wait, sourceIsStopped)
		switch {
		case ended:
			return stopped()
		case !ok:
			status.Stage = "The source no longer reads as stopped. Stop writes on both hosts."
			return "check-writers"
		}
		return ""
	}
	target := netip.MustParseAddr(p.dstIP)
	deadline := time.Now().Add(assistedWait)
	for round := 1; ; round++ {
		if o := writers(); o != "" {
			return o
		}
		changed := 0
		for _, d := range p.records {
			if p.observe == nil {
				break
			}
			if o, err := p.observe(wait, d.Name, target); err == nil && o.Status == "match" {
				changed++
			}
		}
		if wait.Err() != nil {
			return stopped()
		}
		if changed != status.Changed {
			status.Changed = changed
			report(*status)
		}
		if changed == len(p.records) || round%10 == 0 {
			ok, ended := untilStopped(wait, ready)
			if ended {
				return stopped()
			}
			if !ok {
				status.Stage = "The destination's checks failed while waiting for DNS"
				if changed == len(p.records) {
					status.Stage = "Public DNS shows the destination, but its checks failed"
				}
				return "check-dns"
			}
		}
		if changed == len(p.records) {
			if o := writers(); o != "" {
				return o
			}
			return "complete"
		}
		if time.Now().After(deadline) {
			status.Stage = "Stopped waiting after " + assistedWait.String() + ". Finish the DNS change yourself."
			return "check-dns"
		}
		select {
		case <-wait.Done():
			return stopped()
		case <-time.After(assistedPoll):
		}
	}
}

// untilStopped runs a host check but gives up when the wait ends. A check
// left running ends when the move closes its SSH connections and context.
func untilStopped(wait context.Context, check func() bool) (ok, ended bool) {
	if wait.Err() != nil {
		return false, true
	}
	done := make(chan bool, 1)
	go func() { done <- check() }()
	select {
	case ok := <-done:
		return ok, false
	case <-wait.Done():
		return false, true
	}
}
