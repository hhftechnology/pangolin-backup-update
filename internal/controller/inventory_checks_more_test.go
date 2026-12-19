package controller

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestCanonicalDomainAndAddresses(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"App.Example.org.", "app.example.org", true},
		{"localhost", "", false},
		{"bücher.example.org", "", false},
		{"bad\tname.example.org", "", false},
		{"numeric.123", "", false},
		{strings.Repeat("a.", 130) + "org", "", false},
		{"-bad.example.org", "", false},
	} {
		got, ok := canonicalDomain(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("canonicalDomain(%q) = %q, %t", c.in, got, ok)
		}
	}
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "10.1.2.3": true, "100.64.0.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "fe80::1": false, "::ffff:8.8.8.8": false, "fc00::1": true, "3fff::1": false,
	} {
		if got := allowedSSHAddress(netip.MustParseAddr(addr)); got != want {
			t.Errorf("allowedSSHAddress(%s) = %t", addr, got)
		}
	}
}

func TestHostAndDomainChecksNoticeChanges(t *testing.T) {
	p := newPairedPreflight(t)
	p.e.preflight = func(ctx context.Context, _ hostssh.Config) (hostssh.Report, error) {
		if _, err := p.e.db.(*state.Store).Put(ctx, state.Settings{Project: "renamed", BackupDirectory: "/data/backups"}); err != nil {
			t.Error(err)
		}
		return hostssh.Report{Version: 1, Project: "pangolin"}, nil
	}
	assertStatus(t, inventoryRequest(t, p.h, http.MethodPost, "/hosts/1/preflight", nil, inventoryOrigin, true), http.StatusConflict)
	p.e.sshSlot <- struct{}{}
	assertStatus(t, inventoryRequest(t, p.h, http.MethodPost, "/hosts/1/preflight", nil, inventoryOrigin, true), http.StatusTooManyRequests)
	<-p.e.sshSlot

	p.e.dnsSlot <- struct{}{}
	assertStatus(t, inventoryRequest(t, p.h, http.MethodPost, "/domains/1/check", nil, inventoryOrigin, true), http.StatusTooManyRequests)
	<-p.e.dnsSlot
	p.e.observe = func(context.Context, string, netip.Addr) (dnsobserve.Observation, error) {
		return dnsobserve.Observation{}, errors.New("resolver timed out")
	}
	assertStatus(t, inventoryRequest(t, p.h, http.MethodPost, "/domains/1/check", nil, inventoryOrigin, true), http.StatusBadGateway)
	p.e.observe = func(ctx context.Context, _ string, _ netip.Addr) (dnsobserve.Observation, error) {
		domain, err := p.e.db.Domain(ctx, 1)
		if err != nil {
			t.Error(err)
		}
		if err := p.e.db.DeleteDomain(ctx, domain.ID); err != nil {
			t.Error(err)
		}
		return dnsobserve.Observation{Status: "match"}, nil
	}
	assertStatus(t, inventoryRequest(t, p.h, http.MethodPost, "/domains/1/check", nil, inventoryOrigin, true), http.StatusNotFound)
}
