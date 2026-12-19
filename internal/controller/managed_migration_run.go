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

func runManagedMove(ctx context.Context, p movePlan, source, dest ssh.Signer, token string, report func(moveStatus)) {
	src, err := connectMove(ctx, p.src, source)
	if err != nil {
		report(moveStatus{Stage: "Source SSH identity or authentication", Outcome: "unchanged"})
		return
	}
	defer func() { _ = src.Close() }()
	dst, err := connectMove(ctx, p.dst, dest)
	if err != nil {
		report(moveStatus{Stage: "Destination SSH identity or authentication", Outcome: "unchanged"})
		return
	}
	defer func() { _ = dst.Close() }()
	probe := func(ip string) bool {
		return migration.ProbeStagedPangolin(ctx, p.dashboard, netip.AddrPortFrom(netip.MustParseAddr(ip), 443), nil) == nil
	}
	for _, d := range p.records {
		observation, err := dnsobserve.Check(ctx, nil, d.Name, netip.MustParseAddr(p.src.IP))
		if err != nil || observation.Status != "match" {
			report(moveStatus{Stage: "Public source DNS for " + d.Name, Outcome: "unchanged"})
			return
		}
	}
	executeMove(ctx, p, src, dst, newMoveDNS(token), probe, report)
}

func executeMove(ctx context.Context, p movePlan, src, dst moveHost, dns moveProvider, probe func(string) bool, report func(moveStatus)) {
	status := moveStatus{Running: true}
	step := func(s string) { status.Stage = s; report(status) }
	outcome := "unchanged"
	defer func() {
		if outcome == "restart" {
			outcome = "check-source"
			if src.run(restartSource, nil, nil) == nil && probe(p.src.IP) {
				outcome = "restored"
			}
		}
		status.Running = false
		status.Outcome = outcome
		report(status)
	}()
	step("Source layout, running services and free space")
	size := measureMove(src, sourceCheck)
	if size <= 0 || size > 1<<60 {
		return
	}
	step("Destination ports, empty install path and free space")
	if measureMove(dst, destinationCheck) < size*3+(1<<30) {
		return
	}
	step("Source Pangolin HTTPS and initial setup")
	if !probe(p.src.IP) {
		return
	}
	ids := map[int64]string{}
	for _, d := range p.records {
		step("Checking Cloudflare for " + d.Name)
		ids[d.ID] = dns.lookup(ctx, d, p.src.IP)
		if ids[d.ID] == "" {
			return
		}
	}
	step("Rechecking saved identities")
	if !p.current(ctx) {
		return
	}
	step("Stopping source services")
	outcome = "restart"
	if src.run(stopSource, nil, nil) != nil {
		return
	}
	step("Creating, transferring and verifying the offline backup")
	if !copyMove(src, dst) || !p.current(ctx) {
		return
	}
	// A lost SSH reply may mean the destination already started. Never
	// automatically bring the old writer online beyond this boundary.
	outcome = "check-destination"
	step("Starting destination services")
	if dst.run(startDestination, nil, nil) != nil {
		return
	}
	step("Verifying destination Pangolin over trusted HTTPS")
	for attempt := 0; !probe(p.dst.IP); attempt++ {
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
	for _, d := range p.records {
		if dns.lookup(ctx, d, p.src.IP) != ids[d.ID] {
			return
		}
	}
	for _, d := range p.records {
		step("Updating and verifying " + d.Name)
		if !p.current(ctx) || dns.lookup(ctx, d, p.src.IP) != ids[d.ID] {
			return
		}
		outcome = "check-dns"
		if !dns.change(ctx, d, ids[d.ID], p.dst.IP) {
			return
		}
		status.Changed++
	}
	step("Confirming Pangolin after DNS changes")
	if !probe(p.dst.IP) {
		return
	}
	outcome = "complete"
	status.Stage = "Destination healthy and Cloudflare records verified"
}
