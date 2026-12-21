package controller

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func stubLocalHost(t *testing.T, addrs []netip.Addr, err error) {
	t.Helper()
	old := lookupLocalHost
	lookupLocalHost = func(context.Context) ([]netip.Addr, error) { return addrs, err }
	t.Cleanup(func() { lookupLocalHost = old })
}

func TestLocalHostAddress(t *testing.T) {
	addr := netip.MustParseAddr
	for _, tc := range []struct {
		name  string
		addrs []netip.Addr
		err   error
		want  string
	}{
		{"docker bridge", []netip.Addr{addr("172.17.0.1")}, nil, "172.17.0.1"},
		{"prefers IPv4", []netip.Addr{addr("fd00::1"), addr("fd00::2"), addr("::ffff:192.168.65.254")}, nil, "192.168.65.254"},
		{"IPv6 only", []netip.Addr{addr("fd00::1"), addr("fd00::2")}, nil, "fd00::1"},
		{"skips loopback", []netip.Addr{addr("127.0.0.1")}, nil, ""},
		{"not provided", nil, errors.New("no such host"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubLocalHost(t, tc.addrs, tc.err)
			if got := localHostAddress(t.Context()); got != tc.want {
				t.Fatalf("localHostAddress = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLookupLocalHostAnswersQuickly(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if addrs, err := lookupLocalHost(ctx); err == nil && len(addrs) > 0 && !addrs[0].IsValid() {
		t.Fatalf("lookup returned an invalid address: %v", addrs)
	}
}

func TestHostsListNamesTheLocalHost(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	type hostsReply struct {
		LocalHost string `json:"localHost"`
	}
	stubLocalHost(t, []netip.Addr{netip.MustParseAddr("172.17.0.1")}, nil)
	if got := assertDecoded[hostsReply](t, inventoryRequest(t, h, "GET", "/hosts", nil, "", true), 200); got.LocalHost != "172.17.0.1" {
		t.Fatalf("localHost = %q", got.LocalHost)
	}
	stubLocalHost(t, nil, errors.New("no such host"))
	if got := assertDecoded[hostsReply](t, inventoryRequest(t, h, "GET", "/hosts", nil, "", true), 200); got.LocalHost != "" {
		t.Fatalf("localHost without Docker's name = %q", got.LocalHost)
	}
}
