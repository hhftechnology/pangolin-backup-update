package controller

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
)

// Tailnet IPv4 peers use shared-address space, which is not IsPrivate.
var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func (e *settingsEndpoints) privateNotificationReview(r *http.Request) bool {
	peer := remoteAddrIP(r.RemoteAddr)
	if ipInPrefixes(peer, e.trustedProxies) {
		forwarded := r.Header.Values("X-Forwarded-For")
		if len(forwarded) != 1 || len(forwarded[0]) > 512 {
			return false
		}
		for addr := range strings.SplitSeq(forwarded[0], ",") {
			if _, err := netip.ParseAddr(strings.TrimSpace(addr)); err != nil {
				return false
			}
		}
	}
	// An unreadable chain resolves to the proxy's own private address,
	// which would let a public client in; refuse it instead.
	client, resolved := resolvedClientAddress(r, e.trustedProxies)
	if !resolved || !client.IsLoopback() && !client.IsPrivate() && !tailnetIPv4.Contains(client) {
		return false
	}
	requestOrigin := effectiveRequestOrigin(r, e.trustedProxies)
	if e.canonicalOrigin == "" {
		return client.IsLoopback() && peer.IsLoopback() && loopbackHost(r.Host)
	}
	if !e.originMatches(requestOrigin) {
		return false
	}
	// The loopback-only Compose port is NATed from the private bridge.
	// Require the exact configured loopback authority, no forwarding headers
	// and an explicitly private binding for this deployment mode.
	bridge := e.managed != nil && e.managed.opts.LoopbackBridge && loopbackHost(r.Host) &&
		peer.IsPrivate() && len(e.trustedProxies) == 0 && len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 && len(r.Header.Values("X-Forwarded-Host")) == 0 &&
		len(r.Header.Values("X-Forwarded-Proto")) == 0
	return strings.HasPrefix(requestOrigin, "https://") || (client.IsLoopback() && peer.IsLoopback()) || bridge
}

func (e *settingsEndpoints) notificationSetup(w http.ResponseWriter, r *http.Request) {
	mode := "off"
	if e.notificationEnv {
		mode = "environment"
	}
	private := e.privateNotificationReview(r)
	canReview := private && mode == "off" && !e.readOnly && !e.isDraining()
	var saved *notices.DraftMetadata
	var draftAvailable bool
	if private && e.notificationDrafts != nil {
		var err error
		saved, err = e.notificationDrafts.Metadata()
		draftAvailable = err == nil && canReview
	}
	respondJSON(w, http.StatusOK, struct {
		Mode            string                 `json:"mode"`
		ReviewAvailable bool                   `json:"reviewAvailable"`
		DraftAvailable  bool                   `json:"draftAvailable"`
		SavedDraft      *notices.DraftMetadata `json:"savedDraft,omitempty"`
	}{Mode: mode, ReviewAvailable: canReview, DraftAvailable: draftAvailable, SavedDraft: saved})
}

func (e *settingsEndpoints) reviewNotificationSetup(w http.ResponseWriter, r *http.Request) {
	if e.notificationEnv {
		problem(w, http.StatusConflict, "Notification enrollment is managed by the controller environment")
		return
	}
	if !e.acceptsPrivateNotificationSetup(r) {
		problem(w, http.StatusForbidden, "Review notification settings from the private controller origin")
		return
	}
	var candidate struct {
		Endpoint string `json:"endpoint"`
		PinnedIP string `json:"pinnedIP"`
		Preset   string `json:"preset"`
	}
	if !decodeInventory(w, r, &candidate) {
		return
	}
	review, err := notices.ReviewReceiver(candidate.Endpoint, candidate.PinnedIP, candidate.Preset)
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, review)
}

func (e *settingsEndpoints) acceptsPrivateNotificationSetup(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if !e.privateNotificationReview(r) || len(origins) != 1 {
		return false
	}
	if e.canonicalOrigin == "" {
		return origins[0] == effectiveRequestOrigin(r, e.trustedProxies)
	}
	// With an origin configured, use the same rule as sign-in and changes,
	// so the request address and the Origin header may each use either the
	// browser's or the configured spelling of an IPv6 origin.
	got, exact := exactOrigin(origins[0])
	return exact && e.originMatches(got)
}

func (e *settingsEndpoints) saveNotificationDraft(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsPrivateNotificationSetup(r) {
		problem(w, http.StatusForbidden, "Save notification settings from the private controller origin")
		return
	}
	if e.notificationEnv {
		problem(w, http.StatusConflict, "Notification enrollment is managed by the controller environment")
		return
	}
	if e.notificationDrafts == nil {
		problem(w, http.StatusServiceUnavailable, "Private notification draft storage is not available")
		return
	}
	var candidate struct {
		Revision      *int64 `json:"revision"`
		Endpoint      string `json:"endpoint"`
		PinnedIP      string `json:"pinnedIP"`
		Preset        string `json:"preset"`
		SigningSecret string `json:"signingSecret"`
	}
	if !decodeInventory(w, r, &candidate) {
		return
	}
	if candidate.Revision == nil {
		problem(w, http.StatusBadRequest, "Expected a notification draft revision")
		return
	}
	saved, err := e.notificationDrafts.Save(notices.DraftInput{
		Revision: *candidate.Revision, Endpoint: candidate.Endpoint, PinnedIP: candidate.PinnedIP,
		Preset: candidate.Preset, SigningSecret: candidate.SigningSecret,
	})
	switch {
	case errors.Is(err, notices.ErrInvalidDraft):
		problem(w, http.StatusBadRequest, "Use an approved exact HTTPS receiver, pinned public IP, and 16–1024 printable non-space signing characters")
	case errors.Is(err, notices.ErrStaleDraft), errors.Is(err, notices.ErrDraftBusy):
		problem(w, http.StatusConflict, "Notification draft changed or is being saved; reload before saving")
	case err != nil:
		problem(w, http.StatusServiceUnavailable, "Could not save the encrypted notification draft")
	default:
		respondJSON(w, http.StatusOK, saved)
	}
}
