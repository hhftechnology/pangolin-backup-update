package controller

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsprovider"
	"github.com/hhftechnology/pangolin-backup-update/internal/provideraccess"
)

type providerRead struct {
	credentials *provideraccess.Bindings
	check       func(context.Context, dnsprovider.Query, dnsprovider.Credentials) (dnsprovider.Observation, error)
}

func (e *inventoryEndpoints) checkProvider(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) || !noRequestBody(w, r) {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	domain, err := e.db.Domain(r.Context(), id)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	if strings.HasPrefix(domain.Name, "*.") && (domain.Provider != "cloudflare" || domain.RecordType != "A") {
		problem(w, http.StatusBadRequest, "Review this wildcard owner in its provider dashboard")
		return
	}
	if !e.provider.credentials.Configured(domain.Provider, domain.Name, domain.ZoneID) {
		problem(w, http.StatusConflict, "Configure a read credential for this exact provider zone on the controller first")
		return
	}
	select {
	case e.dnsSlot <- struct{}{}:
		defer func() { <-e.dnsSlot }()
	default:
		problem(w, http.StatusTooManyRequests, "Another DNS check is already running")
		return
	}
	key, err := e.provider.credentials.Resolve(domain.Provider, domain.Name, domain.ZoneID)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "The enrolled DNS read credential is not available")
		return
	}
	expected, err := netip.ParseAddr(domain.ExpectedIP)
	if err != nil {
		problem(w, http.StatusConflict, "Save a valid expected public IP before checking")
		return
	}
	result, err := e.provider.check(r.Context(), dnsprovider.Query{
		Provider: domain.Provider, Zone: key.Zone, ZoneID: domain.ZoneID,
		Name: domain.Name, Type: domain.RecordType, ExpectedIP: expected,
	}, dnsprovider.Credentials{
		CloudflareToken: key.CloudflareToken, PorkbunAPIKey: key.PorkbunAPIKey, PorkbunSecretKey: key.PorkbunSecretKey,
	})
	if err != nil {
		problem(w, http.StatusBadGateway, "Could not read the record from the enrolled provider")
		return
	}
	current, err := e.db.Domain(r.Context(), id)
	if err != nil || current != domain {
		problem(w, http.StatusConflict, "This domain changed during the check. Review it and check again.")
		return
	}
	respondJSON(w, http.StatusOK, struct {
		dnsprovider.Observation
		ObservedAt time.Time `json:"observedAt"`
	}{Observation: result, ObservedAt: time.Now().UTC()})
}
