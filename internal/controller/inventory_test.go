package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const inventoryOrigin = "https://controller.example.test"
const inventoryToken = "inventory-fixture-token-not-a-real-credential"
const fixturePin = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
const fixtureEnrollment = `{"lab_key":{"address":"100.64.7.90:22","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin + `"}}`

func inventoryFixture(t *testing.T, opts InventoryOptions) (http.Handler, *inventoryEndpoints) {
	t.Helper()
	db, err := state.Open(filepath.Join(t.TempDir(), "private", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	defaults := Overview{Project: "pangolin", BackupDirectory: "/data/backups"}
	settings := &settingsEndpoints{defaults: defaults, origin: inventoryOrigin, db: db, notificationStatus: opts.NotificationStatus}
	e, err := makeInventory(settings, db, opts)
	if err != nil {
		t.Fatal(err)
	}
	settings.inventory = e
	h, err := handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("fixture")}}, inventoryToken, settings)
	if err != nil {
		t.Fatal(err)
	}
	return h, e
}

func inventoryRequest(t *testing.T, h http.Handler, method, path string, body any, origin string, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	switch v := body.(type) {
	case nil:
		reader = bytes.NewReader(nil)
	case string:
		reader = bytes.NewReader([]byte(v))
	default:
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	r := httptest.NewRequest(method, inventoryOrigin+"/api/v1"+path, reader)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if auth {
		r.SetBasicAuth("operator", inventoryToken)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func assertStatus(t *testing.T, r *httptest.ResponseRecorder, status int) {
	t.Helper()
	if r.Code != status {
		t.Fatalf("expected status %d, got %d: %s", status, r.Code, r.Body.String())
	}
}

func assertDecoded[T any](t *testing.T, r *httptest.ResponseRecorder, status int) T {
	t.Helper()
	assertStatus(t, r, status)
	var result T
	if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func fixtureHost() hostPayload {
	return hostPayload{Name: "Origin", Role: "source", IP: "93.184.216.34", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin}
}
func fixtureDomain(hostID int64) domainPayload {
	return domainPayload{Name: "App.Example.org.", Provider: "manual", HostID: hostID, RecordType: "A", ExpectedIP: "8.8.8.8"}
}

func TestInventoryCRUDAndDependencies(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	req := func(method, path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
	}
	first := assertDecoded[state.Host](t, req("POST", "/hosts", fixtureHost()), 201)
	secondInput := fixtureHost()
	secondInput.IP = "93.184.216.35"
	secondInput.Name = "Destination"
	secondInput.Role = "destination"
	second := assertDecoded[state.Host](t, req("POST", "/hosts", secondInput), 201)
	if first.ID == 0 || first.ID == second.ID {
		t.Fatalf("bad host IDs: %+v %+v", first, second)
	}
	assertStatus(t, req("POST", "/hosts", fixtureHost()), 409)
	firstInput := fixtureHost()
	firstInput.Name = "destination"
	assertStatus(t, req("PUT", "/hosts/1", firstInput), 409)
	firstInput.Name = "Origin renamed"
	firstInput.Role = "either"
	if got := assertDecoded[state.Host](t, req("PUT", "/hosts/1", firstInput), 200); got.Name != "Origin renamed" || got.Role != "either" {
		t.Fatal(got)
	}
	d1 := fixtureDomain(first.ID)
	firstDomain := assertDecoded[state.Domain](t, req("POST", "/domains", d1), 201)
	if firstDomain.Name != "app.example.org" || firstDomain.ExpectedIP == first.IP {
		t.Fatal(firstDomain)
	}
	d2 := d1
	d2.RecordType = "AAAA"
	d2.ExpectedIP = "2606:4700:4700:0000::1111"
	d2.Provider = "cloudflare"
	d2.ZoneID = strings.Repeat("A", 32)
	secondDomain := assertDecoded[state.Domain](t, req("POST", "/domains", d2), 201)
	if secondDomain.Name != firstDomain.Name || secondDomain.ExpectedIP != "2606:4700:4700::1111" || secondDomain.ZoneID != strings.Repeat("a", 32) {
		t.Fatal(secondDomain)
	}
	assertStatus(t, req("POST", "/domains", d1), 409)
	assertStatus(t, req("DELETE", "/hosts/1", nil), 409)
	d1.HostID = 999
	assertStatus(t, req("PUT", "/domains/1", d1), 409)
	d1.HostID = second.ID
	if got := assertDecoded[state.Domain](t, req("PUT", "/domains/1", d1), 200); got.HostID != second.ID {
		t.Fatal(got)
	}
	list := assertDecoded[struct {
		Domains []state.Domain `json:"domains"`
	}](t, req("GET", "/domains", nil), 200)
	if len(list.Domains) != 2 {
		t.Fatal(list)
	}
	assertStatus(t, req("DELETE", "/domains/2", nil), 204)
	assertStatus(t, req("DELETE", "/hosts/1", nil), 204)
	assertStatus(t, req("DELETE", "/hosts/1", nil), 404)
	assertStatus(t, req("DELETE", "/hosts/2", nil), 409)
	assertStatus(t, req("DELETE", "/domains/1", nil), 204)
	assertStatus(t, req("DELETE", "/hosts/2", nil), 204)
	if got := req("GET", "/domains", nil).Body.String(); got != `{"domains":[]}` {
		t.Fatal(got)
	}
	history := req("GET", "/activity", nil).Body.String()
	for _, action := range []string{"host_added", "host_updated", "host_deleted", "domain_added", "domain_updated", "domain_deleted"} {
		if !strings.Contains(history, action) {
			t.Fatalf("no audit action %s", action)
		}
	}
	for _, sensitive := range []string{fixturePin, firstInput.IP, "app.example.org", "Origin renamed"} {
		if strings.Contains(history, sensitive) {
			t.Fatal("inventory value leaked into redacted audit history")
		}
	}
}

func TestInventorySecurityBoundaries(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	hInput := fixtureHost()
	e.preflight = func(context.Context, hostssh.Config) (hostssh.Report, error) {
		t.Error("unexpected SSH connection")
		return hostssh.Report{}, errors.New("not expected")
	}
	e.observe = func(context.Context, string, netip.Addr) (dnsobserve.Observation, error) {
		t.Error("unexpected DNS lookup")
		return dnsobserve.Observation{}, errors.New("not expected")
	}
	assertStatus(t, inventoryRequest(t, h, "GET", "/hosts", nil, "", false), 401)
	for _, route := range []struct{ method, path string }{
		{"POST", "/hosts"}, {"PUT", "/hosts/1"}, {"DELETE", "/hosts/1"}, {"POST", "/hosts/1/preflight"},
		{"POST", "/domains"}, {"PUT", "/domains/1"}, {"DELETE", "/domains/1"}, {"POST", "/domains/1/check"},
	} {
		assertStatus(t, inventoryRequest(t, h, route.method, route.path, nil, "https://wrong.test", true), 403)
	}
	good, err := json.Marshal(hInput)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{string(good) + `{}`, strings.Replace(string(good), `"name":`, `"name":"duplicate","name":`, 1), strings.Replace(string(good), `"name":`, `"privateKey":"secret","name":`, 1)} {
		assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", payload, inventoryOrigin, true), 400)
	}
	assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", strings.Repeat(" ", maxInventoryBody+1), inventoryOrigin, true), 413)
	for _, ip := range []string{"127.0.0.1", "::1", "10.0.0.3", "169.254.169.254", "100.100.100.100", "192.0.2.3", "[::ffff:127.0.0.1]", "origin.example.org"} {
		candidate := hInput
		candidate.IP = ip
		assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", candidate, inventoryOrigin, true), 400)
	}
	badUser := hInput
	badUser.SSHUser = "root"
	assertStatus(t, inventoryRequest(t, h, "POST", "/hosts", badUser, inventoryOrigin, true), 400)
	hSaved := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", hInput, inventoryOrigin, true), 201)
	assertStatus(t, inventoryRequest(t, h, "POST", "/hosts/1/preflight", nil, inventoryOrigin, true), 409)
	for _, p := range []domainPayload{
		{Name: "app.*.example.org", Provider: "manual", HostID: hSaved.ID, RecordType: "A", ExpectedIP: "8.8.8.8"},
		{Name: "app.example.org", Provider: "manual", HostID: hSaved.ID, RecordType: "AAAA", ExpectedIP: "8.8.8.8"},
		{Name: "app.example.org", Provider: "cloudflare", HostID: hSaved.ID, RecordType: "A", ExpectedIP: "8.8.8.8"},
		{Name: "app.example.org", Provider: "manual", HostID: hSaved.ID, RecordType: "A", ExpectedIP: "100.64.0.1"},
	} {
		assertStatus(t, inventoryRequest(t, h, "POST", "/domains", p, inventoryOrigin, true), 400)
	}
	p := fixtureDomain(hSaved.ID)
	p.Name = "intranet.internal"
	assertStatus(t, inventoryRequest(t, h, "POST", "/domains", p, inventoryOrigin, true), 201)
	assertStatus(t, inventoryRequest(t, h, "POST", "/domains/1/check", nil, inventoryOrigin, true), 400)
}

func TestEnrolledChecksUseTrustedIdentitiesAndStoreNoSecrets(t *testing.T) {
	dir := t.TempDir()
	const demoKey = "not a real SSH key; check integration fixture"
	if err := os.WriteFile(filepath.Join(dir, "lab_key"), []byte(demoKey), 0600); err != nil {
		t.Fatal(err)
	}
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: fixtureEnrollment, SSHSecretDirectory: dir})
	req := func(method, path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
	}
	p := fixtureHost()
	p.IP = "100.64.7.90"
	p.CredentialRef = "lab_key"
	for _, change := range []func(*hostPayload){
		func(x *hostPayload) { x.IP = "100.64.7.91" },
		func(x *hostPayload) { x.SSHUser = "wrong" },
		func(x *hostPayload) { x.SSHPort = 2222 },
		func(x *hostPayload) { x.CredentialRef = "../lab_key" },
	} {
		mismatch := p
		change(&mismatch)
		assertStatus(t, req("POST", "/hosts", mismatch), 400)
	}
	hSaved := assertDecoded[state.Host](t, req("POST", "/hosts", p), 201)
	listed := req("GET", "/hosts", nil)
	if !strings.Contains(listed.Body.String(), `"credentialRefs":["lab_key"]`) || strings.Contains(listed.Body.String(), dir) || strings.Contains(listed.Body.String(), demoKey) {
		t.Fatal("credential inventory did not redact the key location/content")
	}
	if !strings.Contains(listed.Body.String(), `"mountedKeyHosts":[`+strconv.FormatInt(hSaved.ID, 10)+`]`) {
		t.Fatalf("matching host not listed as using its mounted key: %s", listed.Body.String())
	}
	e.preflight = func(_ context.Context, cfg hostssh.Config) (hostssh.Report, error) {
		if cfg.Address != "100.64.7.90:22" || cfg.User != "pabu" || cfg.HostKeyFingerprint != fixturePin || string(cfg.PrivateKey) != demoKey {
			t.Error("preflight did not use the trusted host enrollment")
		}
		return hostssh.Report{Version: 1, Project: "pangolin", FreeBytes: 1, Ports: []hostssh.Listener{}}, nil
	}
	scored := assertDecoded[hostssh.Report](t, req("POST", "/hosts/1/preflight", nil), 200)
	if scored.Project != "pangolin" {
		t.Fatal(scored)
	}
	assertStatus(t, req("POST", "/hosts/1/preflight", `{}`), 400)
	e.preflight = func(_ context.Context, _ hostssh.Config) (hostssh.Report, error) {
		return hostssh.Report{Project: "another-project"}, nil
	}
	assertStatus(t, req("POST", "/hosts/1/preflight", nil), 409)
	e.preflight = func(_ context.Context, _ hostssh.Config) (hostssh.Report, error) {
		return hostssh.Report{}, errors.New(demoKey)
	}
	bad := req("POST", "/hosts/1/preflight", nil)
	assertStatus(t, bad, 502)
	if strings.Contains(bad.Body.String(), demoKey) {
		t.Fatal("transport error leaked private data")
	}

	dInput := fixtureDomain(hSaved.ID)
	d := assertDecoded[state.Domain](t, req("POST", "/domains", dInput), 201)
	e.observe = func(_ context.Context, name string, ip netip.Addr) (dnsobserve.Observation, error) {
		if name != "app.example.org" || ip.String() != dInput.ExpectedIP {
			t.Error("DNS check used SSH address or unnormalized name")
		}
		return dnsobserve.Observation{Status: "match", ExpectedIP: ip.String(), Answers: []string{ip.String()}}, nil
	}
	result := assertDecoded[dnsobserve.Observation](t, req("POST", "/domains/1/check", nil), 200)
	if result.Status != "match" {
		t.Fatal(result)
	}
	e.observe = func(ctx context.Context, _ string, _ netip.Addr) (dnsobserve.Observation, error) {
		d.ExpectedIP = "1.1.1.1"
		_, err := e.db.PutDomain(ctx, d)
		return dnsobserve.Observation{Status: "match"}, err
	}
	assertStatus(t, req("POST", "/domains/1/check", nil), 409)

	if err := os.Remove(filepath.Join(dir, "lab_key")); err != nil {
		t.Fatal(err)
	}
	assertStatus(t, req("POST", "/hosts/1/preflight", nil), 503)
}

func TestMountedKeyRejectsSymlinkAndOversize(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "key")
	if err := os.WriteFile(file, bytes.Repeat([]byte("x"), sshKeyLimit+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPreflightKey(dir, "key"); err == nil {
		t.Fatal("accepted oversized key")
	}
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("key", filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := readPreflightKey(dir, "linked"); err == nil {
		t.Fatal("followed key symlink")
	}
}

func TestRejectsMalformedEnrollmentConfiguration(t *testing.T) {
	for _, test := range []string{
		`null`, `{"duplicate":{},"duplicate":{}}`,
		strings.Replace(fixtureEnrollment, `"pabu"`, `"root"`, 1),
		strings.Replace(fixtureEnrollment, "100.64.7.90:22", "127.0.0.1:22", 1),
		strings.Replace(fixtureEnrollment, "`ignored`", "x", 1) + `{}`,
	} {
		_, err := makeInventory(nil, nil, InventoryOptions{EnrollmentsJSON: test})
		if err == nil {
			t.Fatal("accepted invalid trusted enrollment configuration")
		}
	}
}

func TestWildcardAOwnerRemainsMetadataNotPublicLookup(t *testing.T) {
	h, endpoint := inventoryFixture(t, InventoryOptions{})
	host := assertDecoded[state.Host](t, inventoryRequest(t, h, http.MethodPost, "/hosts", fixtureHost(), inventoryOrigin, true), http.StatusCreated)
	payload := fixtureDomain(host.ID)
	payload.Name = "*.Development.Example.org."
	row := assertDecoded[state.Domain](t, inventoryRequest(t, h, http.MethodPost, "/domains", payload, inventoryOrigin, true), http.StatusCreated)
	if row.Name != "*.development.example.org" {
		t.Fatalf("did not preserve the wildcard owner: %+v", row)
	}
	endpoint.observe = func(context.Context, string, netip.Addr) (dnsobserve.Observation, error) {
		t.Error("a wildcard review must never initiate a public resolver lookup")
		return dnsobserve.Observation{}, nil
	}
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/domains/1/check", nil, inventoryOrigin, true), http.StatusBadRequest)
	payload.RecordType, payload.ExpectedIP = "AAAA", "2001:4860:4860::8844"
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/domains", payload, inventoryOrigin, true), http.StatusBadRequest)
}

func TestHostWhoseEnrollmentChangedIsNotOfferedItsMountedKey(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: fixtureEnrollment, SSHSecretDirectory: t.TempDir()})
	p := fixtureHost()
	p.IP = "100.64.7.90"
	p.CredentialRef = "lab_key"
	saved := assertDecoded[state.Host](t, inventoryRequest(t, h, "POST", "/hosts", p, inventoryOrigin, true), 201)
	// The operator moves the enrollment to another address and restarts the
	// controller; the saved host keeps its reference and old address.
	moved, err := parseEnrollments(`{"lab_key":{"address":"100.64.7.91:22","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin + `"}}`)
	if err != nil {
		t.Fatal(err)
	}
	e.enrollments = moved
	listed := inventoryRequest(t, h, "GET", "/hosts", nil, inventoryOrigin, true)
	body := listed.Body.String()
	if !strings.Contains(body, `"credentialRefs":["lab_key"]`) || !strings.Contains(body, `"credentialRef":"lab_key"`) {
		t.Fatalf("reference should still be listed: %s", body)
	}
	if !strings.Contains(body, `"mountedKeyHosts":[]`) {
		t.Fatalf("host %d no longer matches its enrollment but is offered its mounted key: %s", saved.ID, body)
	}
	if _, err := mountedHostKey(saved, moved, ""); !errors.Is(err, errNoMountedEnrollment) {
		t.Fatalf("server should refuse the mounted key too, got %v", err)
	}
}
