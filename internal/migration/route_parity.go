package migration

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const MaxRouteRosterBytes = 8192
const maxParityRoutes = 8

type routeMarker struct {
	Hostname string `json:"hostname"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
}

type RouteParityResult struct {
	Hostname    string `json:"hostname"`
	Path        string `json:"path"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

type RouteParityReport struct {
	ScopeDomain              string              `json:"scopeDomain"`
	SourceEndpoint           netip.AddrPort      `json:"sourceEndpoint"`
	DestinationEndpoint      netip.AddrPort      `json:"destinationEndpoint"`
	RosterSHA256             string              `json:"rosterSha256"`
	CompletedAt              time.Time           `json:"completedAt"`
	Results                  []RouteParityResult `json:"results"`
	AllListedMarkersVerified bool                `json:"allListedMarkersVerified"`
	CanCutOver               bool                `json:"canCutOver"`
}

type verifyMarker func(context.Context, StagedHTTPSCheck) error

// VerifyRouteParity takes a private, explicit roster of operator-approved
// read-only markers. It performs no enumeration, application login or DNS
// change. A matching roster is not proof that every real route is covered.
func VerifyRouteParity(ctx context.Context, source, destination netip.AddrPort, scope string, raw []byte, roots *x509.CertPool) (RouteParityReport, error) {
	return verifyRouteParity(ctx, source, destination, scope, raw, roots, VerifyStagedHTTPS)
}

func verifyRouteParity(ctx context.Context, source, destination netip.AddrPort, scope string, raw []byte,
	roots *x509.CertPool, verify verifyMarker) (RouteParityReport, error) {
	var roster struct {
		Routes []routeMarker `json:"routes"`
	}
	if source == destination || !validStagedAuthority(scope, source) || !validStagedAuthority(scope, destination) {
		return RouteParityReport{}, errors.New("provide an exact lowercase scope domain and two distinct literal IPv4 endpoints")
	}
	if len(raw) > MaxRouteRosterBytes || jsonv2.Unmarshal(raw, &roster, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(roster.Routes) < 1 || len(roster.Routes) > maxParityRoutes {
		return RouteParityReport{}, errors.New("route roster must contain one to eight exact HTTPS marker records")
	}
	seen := make(map[[2]string]bool, len(roster.Routes))
	for _, marker := range roster.Routes {
		check := StagedHTTPSCheck{Hostname: marker.Hostname, Endpoint: source, Path: marker.Path, SHA256: marker.SHA256, Roots: roots}
		key := [2]string{marker.Hostname, marker.Path}
		if !check.valid() || seen[key] || (marker.Hostname != scope && !strings.HasSuffix(marker.Hostname, "."+scope)) {
			return RouteParityReport{}, errors.New("route roster must use unique exact hostname/path pairs inside the scope and lowercase marker digests")
		}
		seen[key] = true
	}
	sum := sha256.Sum256(raw)
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	out := RouteParityReport{
		ScopeDomain: scope, SourceEndpoint: source, DestinationEndpoint: destination, RosterSHA256: hex.EncodeToString(sum[:]),
		Results: make([]RouteParityResult, len(roster.Routes)), AllListedMarkersVerified: true,
	}
	for i, marker := range roster.Routes {
		out.Results[i] = RouteParityResult{Hostname: marker.Hostname, Path: marker.Path, Source: "not_checked", Destination: "not_checked"}
	}
	// Uniform limits: one sequential worker per endpoint, at most two
	// simultaneous requests; each validated route is attempted once per side.
	var workers sync.WaitGroup
	run := func(endpoint netip.AddrPort, save func(int, string)) {
		for i, marker := range roster.Routes {
			if ctx.Err() != nil {
				return
			}
			status := "not_verified"
			if err := verify(ctx, StagedHTTPSCheck{
				Hostname: marker.Hostname, Endpoint: endpoint, Path: marker.Path, SHA256: marker.SHA256, Roots: roots,
			}); err == nil && ctx.Err() == nil {
				status = "verified"
			}
			save(i, status)
		}
	}
	workers.Go(func() { run(source, func(i int, status string) { out.Results[i].Source = status }) })
	workers.Go(func() { run(destination, func(i int, status string) { out.Results[i].Destination = status }) })
	workers.Wait()
	for _, result := range out.Results {
		if result.Source != "verified" || result.Destination != "verified" {
			out.AllListedMarkersVerified = false
		}
	}
	out.CompletedAt = time.Now().UTC()
	return out, nil
}
