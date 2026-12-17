package upstream

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

func TestServiceDiscoveryUsesOnlyOfficialSourcesAndDeduplicates(t *testing.T) {
	calls := make(map[string]int)
	client := newClient()
	client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" || req.URL.Scheme != "https" || req.Method != http.MethodGet ||
			req.Header.Get("Authorization") != "" || req.URL.RawQuery != "" {
			t.Fatal("unexpected request:", req.URL)
		}
		calls[req.URL.Path]++
		switch req.URL.Path {
		case "/repos/fosrl/pangolin/releases/latest":
			return response(http.StatusOK, nil, io.NopCloser(strings.NewReader(releaseBody("1.28.3", false, false)))), nil
		case "/repos/traefik/traefik/releases/latest":
			return response(http.StatusTooManyRequests, nil, io.NopCloser(strings.NewReader("private error"))), nil
		case "/repos/crowdsecurity/crowdsec/releases/latest":
			return response(http.StatusOK, nil, io.NopCloser(strings.NewReader(releaseBody("v1.9.0-beta", false, true)))), nil
		default:
			t.Fatal("unexpected repository:", req.URL.Path)
			return nil, nil
		}
	})
	now := time.Now()
	report := checkServices(t.Context(), client, serviceinventory.Report{Services: []serviceinventory.Service{
		{Container: "old", State: "running", ConfiguredImage: "docker.io/fosrl/pangolin:1.28.2@sha256:" + strings.Repeat("1", 64)},
		{Container: "new", State: "running", ConfiguredImage: "fosrl/pangolin:1.28.3"},
		{Container: "router", State: "running", ConfiguredImage: "traefik:v3.8.2"},
		{Container: "shield", State: "running", ConfiguredImage: "crowdsecurity/crowdsec:v1.8.3"},
		{Container: "newt", State: "running", ConfiguredImage: "docker.io/fosrl/newt:latest"},
		{Container: "relay", State: "exited", ConfiguredImage: "fosrl/gerbil:1.6.1"},
		{Container: "other", State: "running", ConfiguredImage: "registry.example:5043/fosrl/pangolin:1.28.3"},
	}}, now)
	want := []string{"update_available", "current", "rate_limited", "release_unavailable", "unknown_version_tag", "not_running", "unsupported_image"}
	if report.CanApply || !report.ObservedAt.Equal(now) || len(report.Services) != len(want) || len(calls) != 3 {
		t.Fatalf("bad report: %+v, calls: %v", report, calls)
	}
	for i, status := range want {
		if report.Services[i].Status != status {
			t.Errorf("row %d: %+v, want %s", i, report.Services[i], status)
		}
	}
	if calls["/repos/fosrl/pangolin/releases/latest"] != 1 || report.Services[0].Release == nil ||
		report.Services[0].Release.ReleaseURL != "https://github.com/fosrl/pangolin/releases/tag/1.28.3" {
		t.Fatal("missing canonical comparison or redundant request")
	}
}
