package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const sshKeyLimit = 16 << 10

var (
	sharedAddress     = netip.MustParsePrefix("100.64.0.0/10")
	globalV6          = netip.MustParsePrefix("2000::/3")
	reservedAddresses = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

func allowedSSHAddress(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" {
		return false
	}
	if ip.IsPrivate() || sharedAddress.Contains(ip) {
		return true
	}
	if ip.Is6() && !globalV6.Contains(ip) {
		return false
	}
	for _, reserved := range reservedAddresses {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

func publicAddress(ip netip.Addr) bool {
	return allowedSSHAddress(ip) && !ip.IsPrivate() && !sharedAddress.Contains(ip)
}

func canonicalDomain(name string) (string, bool) {
	if len(name) > 254 || controlPattern.MatchString(name) {
		return "", false
	}
	for i := range len(name) {
		if name[i] >= 128 {
			return "", false
		}
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	labels := strings.Split(name, ".")
	if len(name) > 253 || len(labels) < 2 {
		return "", false
	}
	for _, label := range labels {
		if !dnsLabelPattern.MatchString(label) {
			return "", false
		}
	}
	for _, r := range labels[len(labels)-1] {
		if r < '0' || r > '9' {
			return name, true
		}
	}
	return "", false
}

// Avoid asking a resolver about common internal and special-use suffixes,
// even when the recorded expected address happens to be globally routable.
func publicLookupName(name string) bool {
	for _, suffix := range []string{"arpa", "example", "internal", "invalid", "lan", "local", "localdomain", "localhost", "onion", "test"} {
		if strings.HasSuffix(name, "."+suffix) {
			return false
		}
	}
	return true
}

func (e *inventoryEndpoints) checkHost(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) || !noRequestBody(w, r) {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	h, err := e.db.Host(r.Context(), id)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	select {
	case e.sshSlot <- struct{}{}:
		defer func() { <-e.sshSlot }()
	default:
		problem(w, http.StatusTooManyRequests, "An SSH preflight is already running")
		return
	}
	settings, err := e.settings.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not load the configured Compose project")
		return
	}
	project := e.settings.effective(settings).Project
	report, ok := e.probeEnrolledHost(w, r, h, project)
	if !ok {
		return
	}
	current, err := e.db.Host(r.Context(), id)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	currentSettings, err := e.settings.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the configured Compose project")
		return
	}
	if current != h || e.settings.effective(currentSettings).Project != project {
		problem(w, http.StatusConflict, "Host or Compose project changed during preflight; run it again")
		return
	}
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		if encoded, err := json.Marshal(report); err == nil {
			fp := state.HostObservationFingerprint(current, project)
			_ = ext.SaveObservation(r.Context(), "preflight", current.ID, fp, "ok", string(encoded), report.ObservedAt)
		}
	}
	respondJSON(w, http.StatusOK, report)
}

type hostObservation struct {
	hostssh.Report
	ObservedAt time.Time `json:"observedAt"`
}

func (e *inventoryEndpoints) probeEnrolledHost(w http.ResponseWriter, r *http.Request, h state.Host, project string) (hostObservation, bool) {
	ip, err := netip.ParseAddr(h.IP)
	enrolled, found := e.enrollments[h.CredentialRef]
	if err != nil || !allowedSSHAddress(ip) || !found || !enrolled.matches(h, ip) {
		problem(w, http.StatusConflict, "This host needs a mounted key and a matching operator SSH enrollment before preflight")
		return hostObservation{}, false
	}
	key, err := readPreflightKey(e.secretDirectory, h.CredentialRef)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the mounted SSH key for this enrollment")
		return hostObservation{}, false
	}
	defer clear(key)
	report, err := e.preflight(r.Context(), hostssh.Config{
		Address: enrolled.Address, User: enrolled.SSHUser, HostKeyFingerprint: enrolled.HostKeyFingerprint,
		PrivateKey: key, Timeout: 8 * time.Second,
	})
	if err != nil {
		switch {
		case errors.Is(err, hostssh.ErrHostKey):
			problem(w, http.StatusBadGateway, "SSH host key does not match the enrollment; verify the host independently")
		case errors.Is(err, context.DeadlineExceeded):
			problem(w, http.StatusGatewayTimeout, "SSH preflight did not finish within the time limit")
		case errors.Is(err, hostssh.ErrConfig):
			problem(w, http.StatusServiceUnavailable, "The mounted SSH key is not usable for this enrollment")
		default:
			problem(w, http.StatusBadGateway, "SSH preflight could not get a valid report from the enrolled helper")
		}
		return hostObservation{}, false
	}
	if report.Project != project {
		problem(w, http.StatusConflict, "The enrolled helper reports a different Compose project")
		return hostObservation{}, false
	}
	return hostObservation{Report: report, ObservedAt: time.Now().UTC()}, true
}

// errNoMountedEnrollment means the host names no key reference, or its saved
// address, SSH user or fingerprint no longer matches that enrollment. It is
// a configuration problem, unlike a key file that cannot be read.
var errNoMountedEnrollment = errors.New("host has no matching mounted SSH enrollment")

// mountedHostKey reads the operator-mounted key for a host whose saved profile
// still matches its enrollment exactly. The caller clears the returned bytes.
func mountedHostKey(h state.Host, enrollments map[string]enrollment, directory string) ([]byte, error) {
	if h.CredentialRef == "" || !enrolledSource(h, enrollments) {
		return nil, errNoMountedEnrollment
	}
	if directory == "" {
		directory = "/run/secrets"
	}
	return readPreflightKey(directory, h.CredentialRef)
}

// The operator must keep the mounted secrets directory immutable by the
// application user. os.Root additionally confines reads to that directory.
func readPreflightKey(directory, ref string) (key []byte, resultErr error) {
	if !referenceName.MatchString(ref) {
		return nil, errors.New("invalid SSH key reference")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := root.Close(); err != nil {
			clear(key)
			key = nil
			resultErr = errors.Join(resultErr, err)
		}
	}()
	info, err := root.Lstat(ref)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > sshKeyLimit {
		return nil, errors.New("mounted key must be a bounded regular file")
	}
	f, err := root.Open(ref)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			clear(key)
			key = nil
			resultErr = errors.Join(resultErr, err)
		}
	}()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return nil, errors.New("mounted key file changed while opening")
	}
	b, err := io.ReadAll(io.LimitReader(f, sshKeyLimit+1))
	if err != nil || len(b) == 0 || len(b) > sshKeyLimit {
		clear(b)
		return nil, errors.New("could not read a bounded SSH key")
	}
	return b, nil
}

func (e *inventoryEndpoints) checkDomain(w http.ResponseWriter, r *http.Request) {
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
	if strings.HasPrefix(domain.Name, "*.") {
		problem(w, http.StatusBadRequest, "A public DNS check needs a concrete hostname; review the wildcard owner separately")
		return
	}
	ip, err := netip.ParseAddr(domain.ExpectedIP)
	name, valid := canonicalDomain(domain.Name)
	if err != nil || !publicAddress(ip) || !valid || !publicLookupName(name) ||
		(domain.RecordType != "A" || !ip.Is4()) && (domain.RecordType != "AAAA" || !ip.Is6()) {
		problem(w, http.StatusBadRequest, "DNS observation requires a public hostname and expected public address")
		return
	}
	select {
	case e.dnsSlot <- struct{}{}:
		defer func() { <-e.dnsSlot }()
	default:
		problem(w, http.StatusTooManyRequests, "A DNS observation is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	result, err := e.observe(ctx, name, ip)
	if err != nil {
		problem(w, http.StatusBadGateway, "Could not obtain a complete DNS observation")
		return
	}
	current, err := e.db.Domain(r.Context(), id)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	if current != domain {
		problem(w, http.StatusConflict, "Domain settings changed during the check; run it again")
		return
	}
	out := struct {
		dnsobserve.Observation
		ObservedAt time.Time `json:"observedAt"`
	}{Observation: result, ObservedAt: time.Now().UTC()}
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		if encoded, err := json.Marshal(out); err == nil {
			fp := state.DomainObservationFingerprint(current)
			_ = ext.SaveObservation(r.Context(), "dns", current.ID, fp, result.Status, string(encoded), out.ObservedAt)
		}
	}
	respondJSON(w, http.StatusOK, out)
}
