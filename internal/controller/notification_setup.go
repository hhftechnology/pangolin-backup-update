package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
)

// Tailnet IPv4 peers use shared-address space, which is not IsPrivate.
var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")

func (e *settingsEndpoints) privateNotificationReview(r *http.Request) bool {
	return e.privateReviewRefusal(r) == ""
}

// maxForwardedFor bounds the X-Forwarded-For chain a trusted proxy may send.
const maxForwardedFor = 512

// maxProblemMessage is the longest error the dashboard shows as-is
// (MAX_PROBLEM_LENGTH in ui/src/api.ts). A refusal names both origins only
// while they fit in maxNamedOrigins, so even 253-character hostnames stay
// within it.
const (
	maxProblemMessage = 600
	maxNamedOrigins   = 300
)

const loopbackWithTrustedProxies = "PABU_TRUSTED_PROXIES is set, so the loopback Compose port is not accepted for this step. Open the dashboard through your HTTPS proxy, or remove PABU_TRUSTED_PROXIES."

// privateReviewRefusal says why a request may not use the private steps
// (host checks, notification setup, managed updates and moves), or returns
// "" when it may. Sign-in only checks the Origin header, so an operator who
// is signed in still needs to know which part of this rule failed (issue 73).
func (e *settingsEndpoints) privateReviewRefusal(r *http.Request) string {
	peer := remoteAddrIP(r.RemoteAddr)
	trustedPeer := ipInPrefixes(peer, e.trustedProxies)
	if trustedPeer {
		forwarded := r.Header.Values("X-Forwarded-For")
		// Docker's port forwarding delivers the loopback port (an SSH tunnel,
		// say) from the gateway, which may be the trusted proxy. No forwarding
		// header and a loopback Host means the proxy was not used at all.
		if len(forwarded) == 0 && loopbackHost(r.Host) && len(r.Header.Values("Forwarded")) == 0 {
			return loopbackWithTrustedProxies
		}
		if len(forwarded) != 1 {
			return fmt.Sprintf("The trusted proxy at %s must send exactly one X-Forwarded-For header.", peer)
		}
		if len(forwarded[0]) > maxForwardedFor {
			return fmt.Sprintf("The trusted proxy at %s sent an X-Forwarded-For header over %d bytes. Have it replace the header instead of appending to it.", peer, maxForwardedFor)
		}
		for addr := range strings.SplitSeq(forwarded[0], ",") {
			if _, err := netip.ParseAddr(strings.TrimSpace(addr)); err != nil {
				return fmt.Sprintf("The trusted proxy at %s sent an X-Forwarded-For header that is not a list of IP addresses.", peer)
			}
		}
	}
	// An unreadable chain resolves to the proxy's own private address,
	// which would let a public client in; refuse it instead.
	client, resolved := resolvedClientAddress(r, e.trustedProxies)
	if !resolved {
		return "The forwarded address chain could not be read, so the browser's address is unknown."
	}
	if !client.IsLoopback() && !client.IsPrivate() && !tailnetIPv4.Contains(client) {
		return fmt.Sprintf("This request comes from the public address %s. Open the dashboard from your private network, through an SSH tunnel or over Tailscale.", client)
	}
	requestOrigin := effectiveRequestOrigin(r, e.trustedProxies)
	if e.canonicalOrigin == "" {
		if client.IsLoopback() && peer.IsLoopback() && loopbackHost(r.Host) {
			return ""
		}
		return "PABU_PUBLIC_ORIGIN is not set, so this works only at a loopback address on the controller's own machine."
	}
	if !e.originMatches(requestOrigin) {
		return e.originMismatchReason(requestOrigin, peer, trustedPeer)
	}
	// The loopback-only Compose port is NATed from the private bridge.
	// Require the exact configured loopback authority, no forwarding headers
	// and an explicitly private binding for this deployment mode.
	bridge := e.managed != nil && e.managed.opts.LoopbackBridge && loopbackHost(r.Host) &&
		peer.IsPrivate() && len(e.trustedProxies) == 0 && len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 && len(r.Header.Values("X-Forwarded-Host")) == 0 &&
		len(r.Header.Values("X-Forwarded-Proto")) == 0
	if strings.HasPrefix(requestOrigin, "https://") || (client.IsLoopback() && peer.IsLoopback()) || bridge {
		return ""
	}
	if len(e.trustedProxies) > 0 && loopbackHost(r.Host) {
		return loopbackWithTrustedProxies
	}
	return "Open the dashboard over HTTPS, or at a loopback address on the controller's own machine."
}

// originMismatchReason explains an effective request origin that is not the
// configured one. The commonest case is an HTTPS proxy that the controller
// does not trust, so it sees plain HTTP and ignores the forwarded scheme.
func (e *settingsEndpoints) originMismatchReason(requestOrigin string, peer netip.Addr, trustedPeer bool) string {
	seen := requestOrigin
	if seen == "" {
		seen = "an address it cannot read"
	}
	reason := "The controller sees this request at another address than PABU_PUBLIC_ORIGIN."
	if len(seen)+len(e.canonicalOrigin) <= maxNamedOrigins {
		reason = fmt.Sprintf("The controller sees this request as %s, not %s.", seen, e.canonicalOrigin)
	}
	switch {
	case trustedPeer:
		reason += " Check that the proxy forwards the browser's Host header, port included, and X-Forwarded-Proto."
	case strings.HasPrefix(e.canonicalOrigin, "https://") && !strings.HasPrefix(requestOrigin, "https://") && peer.IsValid():
		reason += fmt.Sprintf(" Behind an HTTPS proxy, set PABU_TRUSTED_PROXIES to its address as the controller sees it, %s.", peer)
	}
	return reason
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
	if e.refusePrivate(w, r, "Review notification settings from the private controller origin") {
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

// privateSetupRefusal adds the Origin rule to privateReviewRefusal: an exact
// Origin header that is the configured origin, or, with none configured, the
// request address. It returns "" when the request may change private settings.
func (e *settingsEndpoints) privateSetupRefusal(r *http.Request) string {
	if reason := e.privateReviewRefusal(r); reason != "" {
		return reason
	}
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return "Send exactly one Origin header with the controller's address."
	}
	got, exact := exactOrigin(origins[0])
	if !exact {
		return "The Origin header is not an exact origin."
	}
	if e.canonicalOrigin != "" {
		if e.originMatches(got) {
			return ""
		}
		if len(got)+len(e.canonicalOrigin) > maxNamedOrigins {
			return "The Origin header is not PABU_PUBLIC_ORIGIN."
		}
		return fmt.Sprintf("The Origin header is %s, not %s.", got, e.canonicalOrigin)
	}
	if got == effectiveRequestOrigin(r, e.trustedProxies) {
		return ""
	}
	return "The Origin header is not the address this request was sent to."
}

// refusePrivate writes a 403 that starts with what was refused and ends with
// why, and reports whether it did. It writes nothing for an allowed request.
func (e *settingsEndpoints) refusePrivate(w http.ResponseWriter, r *http.Request, lead string) bool {
	reason := e.privateSetupRefusal(r)
	if reason == "" {
		return false
	}
	problem(w, http.StatusForbidden, lead+". "+reason)
	return true
}

func (e *settingsEndpoints) saveNotificationDraft(w http.ResponseWriter, r *http.Request) {
	if e.refusePrivate(w, r, "Save notification settings from the private controller origin") {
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
