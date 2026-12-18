package controller

import (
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
	client, err := netip.ParseAddr(clientAddress(r, e.trustedProxies))
	if err != nil || !client.IsLoopback() && !client.IsPrivate() && !tailnetIPv4.Contains(client) {
		return false
	}
	requestOrigin := effectiveRequestOrigin(r, e.trustedProxies)
	if e.canonicalOrigin == "" {
		return client.IsLoopback() && peer.IsLoopback() && loopbackHost(r.Host)
	}
	if requestOrigin != e.canonicalOrigin {
		return false
	}
	return strings.HasPrefix(requestOrigin, "https://") || (client.IsLoopback() && peer.IsLoopback())
}

func (e *settingsEndpoints) notificationSetup(w http.ResponseWriter, r *http.Request) {
	mode := "off"
	if e.notificationEnv {
		mode = "environment"
	}
	respondJSON(w, http.StatusOK, struct {
		Mode            string `json:"mode"`
		ReviewAvailable bool   `json:"reviewAvailable"`
	}{Mode: mode, ReviewAvailable: mode == "off" && !e.readOnly && !e.isDraining() && e.privateNotificationReview(r)})
}

func (e *settingsEndpoints) reviewNotificationSetup(w http.ResponseWriter, r *http.Request) {
	if e.notificationEnv {
		problem(w, http.StatusConflict, "Notification enrollment is managed by the controller environment")
		return
	}
	origins := r.Header.Values("Origin")
	if !e.privateNotificationReview(r) || len(origins) != 1 || origins[0] != effectiveRequestOrigin(r, e.trustedProxies) {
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
