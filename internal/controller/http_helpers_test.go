package controller

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func TestAuthFailureLimiter(t *testing.T) {
	l := newAuthFailureLimiter()
	now := time.Unix(1_800_000_000, 0)
	allowed, warn := l.allowAttempt("192.0.2.1", now)
	if !allowed || !warn {
		t.Fatal("first failure should be allowed and logged")
	}
	for i := range 9 {
		if allowed, warn := l.allowAttempt("192.0.2.1", now); !allowed || warn {
			t.Fatalf("attempt %d: allowed=%t warn=%t", i+2, allowed, warn)
		}
	}
	if allowed, _ := l.allowAttempt("192.0.2.1", now); allowed {
		t.Fatal("eleventh attempt in a burst was allowed")
	}
	later := now.Add(2 * time.Minute)
	if allowed, warn := l.allowAttempt("192.0.2.1", later); !allowed || !warn {
		t.Fatalf("tokens did not refill: allowed=%t warn=%t", allowed, warn)
	}
	// Refill never goes past the burst.
	if l.buckets["192.0.2.1"].tokens > 10 {
		t.Fatal("bucket overfilled")
	}
	drained := now.Add(3 * time.Minute)
	l.buckets["192.0.2.9"] = &authBucket{tokens: 0, lastTick: drained}
	if allowed, warn := l.allowAttempt("192.0.2.9", drained); allowed || !warn {
		t.Fatalf("first refusal should be logged: allowed=%t warn=%t", allowed, warn)
	}
	if allowed, warn := l.allowAttempt("192.0.2.9", drained); allowed || warn {
		t.Fatalf("repeat refusal should be quiet: allowed=%t warn=%t", allowed, warn)
	}
	// Old idle buckets are dropped once the table is large.
	for i := range 4100 {
		l.buckets["10.0."+strconv.Itoa(i/256)+"."+strconv.Itoa(i%256)] = &authBucket{tokens: 10, lastTick: now}
	}
	l.allowAttempt("192.0.2.200", now.Add(time.Hour))
	if len(l.buckets) > 10 {
		t.Fatalf("stale buckets kept: %d", len(l.buckets))
	}
}

func TestClientAddressAndOrigin(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	req := func(remote string, headers map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://controller.example.org/", nil)
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return r
	}
	if got := clientAddress(req("10.0.0.2:5000", map[string]string{"X-Forwarded-For": "198.51.100.7, 10.0.0.9"}), proxies); got != "198.51.100.7" {
		t.Fatalf("forwarded client %q", got)
	}
	if got := clientAddress(req("10.0.0.2:5000", map[string]string{"X-Forwarded-For": "10.0.0.8, 10.0.0.9"}), proxies); got != "10.0.0.8" {
		t.Fatalf("all-proxy chain %q", got)
	}
	if got := clientAddress(req("203.0.113.5:5000", map[string]string{"X-Forwarded-For": "198.51.100.7"}), proxies); got != "203.0.113.5" {
		t.Fatalf("untrusted forwarder honoured: %q", got)
	}
	if got := clientAddress(req("not-an-address", nil), nil); got != "unknown" {
		t.Fatalf("bad remote %q", got)
	}
	if got := remoteAddrIP("[::ffff:192.0.2.1]:80"); got.String() != "192.0.2.1" {
		t.Fatalf("mapped address %v", got)
	}
	if got := remoteAddrIP("192.0.2.1"); got.String() != "192.0.2.1" {
		t.Fatalf("address without port %v", got)
	}

	forwarded := req("10.0.0.2:5000", map[string]string{"X-Forwarded-Host": "backup.example.org", "X-Forwarded-Proto": "HTTPS"})
	if got := effectiveRequestOrigin(forwarded, proxies); got != "https://backup.example.org" {
		t.Fatalf("forwarded origin %q", got)
	}
	spoofed := req("10.0.0.2:5000", map[string]string{"X-Forwarded-Host": "a.example.org, b.example.org", "X-Forwarded-Proto": "gopher"})
	if got := effectiveRequestOrigin(spoofed, proxies); got != "http://controller.example.org" {
		t.Fatalf("malformed forwarded headers used: %q", got)
	}
	secure := req("203.0.113.5:5000", nil)
	secure.TLS = &tls.ConnectionState{}
	if got := effectiveRequestOrigin(secure, proxies); got != "https://controller.example.org" {
		t.Fatalf("TLS origin %q", got)
	}
	empty := req("203.0.113.5:5000", nil)
	empty.Host = ""
	if got := effectiveRequestOrigin(empty, nil); got != "" {
		t.Fatalf("empty host origin %q", got)
	}
	for raw, want := range map[string]string{
		"https://Example.org:443": "https://example.org",
		"http://example.org:80":   "http://example.org",
		"http://[::1]:8080":       "http://[::1]:8080",
		"ftp://example.org":       "",
		"https://":                "",
	} {
		if got := canonicalOriginString(raw); got != want {
			t.Errorf("canonicalOriginString(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestAssetsAndReleaseObservations(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "releases.json")
	report := upstream.ServiceReport{ObservedAt: time.Now().UTC(), Services: []upstream.ServiceRelease{{Container: "pangolin", Component: "Pangolin", State: "running", Status: "update_available", VersionTag: "1.28.2", Release: &upstream.Report{Tag: "1.28.3"}}}}
	if err := upstream.PublishSnapshot(snapshot, report); err != nil {
		t.Fatal(err)
	}
	web := fstest.MapFS{
		"index.html":             {Data: []byte("<!doctype html>")},
		"logo.svg":               {Data: []byte("<svg/>")},
		"assets/app-abc123.js":   {Data: []byte("console.log(1)")},
		"assets/plain.css":       {Data: []byte("body{}")},
		"assets/folder/inner.js": {Data: []byte("x")},
	}
	settings := &settingsEndpoints{defaults: Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, origin: inventoryOrigin, updateSnapshot: snapshot}
	h, err := handler(web, inventoryToken, settings)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, inventoryOrigin+path, nil)
		r.RemoteAddr = "127.0.0.1:5000"
		r.SetBasicAuth("operator", inventoryToken)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("/assets/app-abc123.js"); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("hashed asset %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w := get("/assets/plain.css"); w.Code != 200 || strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("unhashed asset %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	for _, missing := range []string{"/assets/none.js", "/assets/folder"} {
		if w := get(missing); w.Code != 404 {
			t.Fatalf("%s returned %d", missing, w.Code)
		}
	}
	if w := get("/logo.svg"); w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("logo %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get("/theme-init.js"); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("theme script %d", w.Code)
	}
	if w := get("/api/v1/service-release-observations"); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"fresh"`) {
		t.Fatalf("release observations %d %s", w.Code, w.Body.String())
	}
	noLogo, err := handler(fstest.MapFS{"index.html": {Data: []byte("x")}}, inventoryToken, &settingsEndpoints{origin: inventoryOrigin})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, inventoryOrigin+"/logo.svg", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.SetBasicAuth("operator", inventoryToken)
	w := httptest.NewRecorder()
	noLogo.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("missing logo returned %d", w.Code)
	}
}
