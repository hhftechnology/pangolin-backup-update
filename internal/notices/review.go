package notices

import (
	"errors"
	"net/netip"
	"strings"
)

type ReceiverReview struct {
	Preset         string `json:"preset"`
	PinnedIPFamily string `json:"pinnedIPFamily"`
	State          string `json:"state"`
}

// ReviewReceiver checks only the proposal's shape. It performs no DNS lookup,
// HTTP call or store operation, and never echoes the URL or address.
func ReviewReceiver(endpoint, pinnedIP, preset string) (ReceiverReview, error) {
	if _, err := endpointHost(endpoint); err != nil {
		return ReceiverReview{}, err
	}
	addr, err := netip.ParseAddr(pinnedIP)
	if err != nil || !publicIP(addr) {
		return ReceiverReview{}, errors.New("notification receiver requires a pinned public IPv4 or IPv6 literal")
	}
	preset, err = normalizePreset(preset)
	if err != nil {
		return ReceiverReview{}, err
	}
	family := "ipv6"
	if addr.Is4() {
		family = "ipv4"
	}
	return ReceiverReview{Preset: preset, PinnedIPFamily: family, State: "reviewed"}, nil
}

func normalizePreset(preset string) (string, error) {
	switch preset = strings.ToLower(strings.TrimSpace(preset)); preset {
	case "", "standard":
		return "standard", nil
	case "slack", "discord", "ntfy", "healthchecks":
		return preset, nil
	default:
		return "", errors.New("notification preset must be standard, slack, discord, ntfy, or healthchecks")
	}
}
