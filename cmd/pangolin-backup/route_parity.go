package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"

	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
)

func verifyRouteParity(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("verify-route-parity")
	source := f.String("source", "", "exact source IPv4 endpoint with HTTPS port")
	destination := f.String("destination", "", "exact staged IPv4 endpoint with HTTPS port")
	scope := f.String("scope-domain", "", "exact approved parent DNS name")
	roster := f.String("roster", "", "private JSON roster of approved, read-only HTTPS markers")
	caFile := f.String("ca-file", "", "optional trusted lab CA PEM; replaces system roots for this check")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *roster == "" {
		return errors.New("use verify-route-parity --source IP:PORT --destination IP:PORT --scope-domain NAME --roster PRIVATE_JSON [--ca-file CA]")
	}
	from, fromErr := netip.ParseAddrPort(*source)
	to, toErr := netip.ParseAddrPort(*destination)
	if fromErr != nil || toErr != nil {
		return errors.New("both route-check addresses must be literal IPv4 endpoints with a TCP port")
	}
	raw, err := readBounded(*roster, true, migration.MaxRouteRosterBytes)
	if err != nil {
		return err
	}
	roots, err := stagedRoots(*caFile)
	if err != nil {
		return err
	}
	report, err := migration.VerifyRouteParity(ctx, from, to, *scope, raw, roots)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if !report.AllListedMarkersVerified {
		return errors.New("one or more listed HTTPS markers were not verified; no traffic was moved")
	}
	return nil
}
