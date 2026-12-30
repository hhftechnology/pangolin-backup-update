package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/dnsprovider"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/provideraccess"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxInventoryBody = 16 << 10

type InventoryOptions struct {
	managed             *Managed
	NotificationStatus  func(context.Context) (state.WebhookStatus, error)
	NotificationTest    func(context.Context) state.WebhookStatus
	NotificationHistory func(context.Context) ([]state.WebhookAttempt, error)
	NotificationEnv     bool
	NotificationDrafts  *notices.NotificationDrafts
	StageArchive        StageArchiveOptions
	BackupSchedule      *BackupSchedule
	AutomaticUpdate     *AutomaticUpdate
	UpdateSnapshotPath  string
	MoveChecksJSON      string
	ReadOnly            bool
	Draining            *atomic.Bool
	TrustedProxies      []netip.Prefix
	// DisableControllerReleaseCheck stops the dashboard from asking GitHub
	// for newer controller releases.
	DisableControllerReleaseCheck bool
	// EnrollmentsJSON maps key names to operator-provisioned SSH peer identities.
	// This environment-provided mapping cannot be extended through the UI.
	EnrollmentsJSON    string
	SSHSecretDirectory string
	// MoveModes is PABU_MOVE_MODES: a comma-separated list of the move modes
	// this controller offers (automatic, assisted, manual). Empty offers all.
	MoveModes              string
	DNSReadEnrollmentsJSON string
	DNSSecretDirectory     string
}

type inventoryStore interface {
	Hosts(context.Context) ([]state.Host, error)
	Host(context.Context, int64) (state.Host, error)
	PutHost(context.Context, state.Host) (state.Host, error)
	DeleteHost(context.Context, int64) error
	Domains(context.Context) ([]state.Domain, error)
	Domain(context.Context, int64) (state.Domain, error)
	PutDomain(context.Context, state.Domain) (state.Domain, error)
	DeleteDomain(context.Context, int64) error
	Rehearsal(context.Context) (*state.RehearsalDraft, error)
	SaveRehearsal(context.Context, int64, state.RehearsalSelection) (state.RehearsalDraft, error)
}

type inventoryExtendedStore interface {
	DeleteHostAtRevision(context.Context, int64, int64) error
	DeleteDomainAtRevision(context.Context, int64, int64) error
	SaveObservation(context.Context, string, int64, string, string, string, time.Time) error
	AllObservations(context.Context, time.Time, time.Duration) ([]state.Observation, error)
}

type inventoryEndpoints struct {
	moveChecksJSON string
	// moveModes are the offered move modes, in display order, by their
	// API names: automatic, assisted and manual.
	moveModes       []string
	managed         *Managed
	jobs            *operationHistory
	provider        providerRead
	settings        *settingsEndpoints
	db              inventoryStore
	archive         *stagedArchiveEndpoints
	schedule        *BackupSchedule
	enrollments     map[string]enrollment
	secretDirectory string
	sshSlot         chan struct{}
	dnsSlot         chan struct{}
	preflight       func(context.Context, hostssh.Config) (hostssh.Report, error)
	observe         func(context.Context, string, netip.Addr) (dnsobserve.Observation, error)
}

type enrollment struct {
	Address            string `json:"address"`
	SSHUser            string `json:"sshUser"`
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
	// ServiceIPv4 is the public IPv4 that serves Pangolin on this host when
	// it differs from the SSH address, such as a private VPC or tailnet SSH
	// address. Only the operator's enrollment can set it, so a dashboard
	// session cannot redirect a move's DNS to another address.
	ServiceIPv4 string `json:"serviceIPv4,omitempty"`
}

// parseEnrollments reads PABU_SSH_ENROLLMENTS: key reference IDs mapped to the
// exact address, SSH user and host fingerprint the operator provisioned.
func parseEnrollments(raw string) (map[string]enrollment, error) {
	const badEnrollment = "PABU_SSH_ENROLLMENTS must map key reference IDs to an address, sshUser and hostKeyFingerprint, and an optional distinct public serviceIPv4"
	enrollments := map[string]enrollment{}
	if raw == "" {
		return enrollments, nil
	}
	if len(raw) > maxInventoryBody || jsonv2.Unmarshal([]byte(raw), &enrollments, jsonv2.RejectUnknownMembers(true)) != nil || enrollments == nil || len(enrollments) > 64 {
		return nil, errors.New(badEnrollment)
	}
	endpoints := make(map[string]bool, len(enrollments))
	services := make(map[string]bool, len(enrollments))
	for ref, p := range enrollments {
		target, err := netip.ParseAddrPort(p.Address)
		if err != nil || target.Port() == 0 || !allowedSSHAddress(target.Addr()) || !referenceName.MatchString(ref) ||
			!hostssh.ValidUser(p.SSHUser) || !hostssh.ValidFingerprint(p.HostKeyFingerprint) || endpoints[target.String()] {
			return nil, errors.New(badEnrollment)
		}
		if p.ServiceIPv4 != "" {
			service, err := netip.ParseAddr(p.ServiceIPv4)
			// serviceIPv4 exists for SSH over another address. Naming the
			// SSH address again is refused (F07), so the field always means
			// "a different public address" and is never redundant.
			if err != nil || !service.Is4() || !publicAddress(service) || services[service.String()] || service == target.Addr().Unmap() {
				return nil, errors.New(badEnrollment)
			}
			p.ServiceIPv4 = service.String()
			services[p.ServiceIPv4] = true
		}
		p.Address = target.String()
		enrollments[ref] = p
		endpoints[p.Address] = true
	}
	return enrollments, nil
}

// enrolledSource applies one address rule to every managed SSH step: a public
// address needs no enrollment, while a private or tailnet address, or any host
// that names a key reference, must match its operator enrollment exactly.
func enrolledSource(h state.Host, enrollments map[string]enrollment) bool {
	ip, err := netip.ParseAddr(h.IP)
	if err != nil || !allowedSSHAddress(ip) || h.SSHPort == 0 || !hostssh.ValidUser(h.SSHUser) || !hostssh.ValidFingerprint(h.HostKeyFingerprint) {
		return false
	}
	if h.CredentialRef == "" && publicAddress(ip) {
		return true
	}
	p, found := enrollments[h.CredentialRef]
	return found && p.matches(h, ip)
}

// mountedKeyHosts lists the hosts whose mounted key the controller will use:
// each names a key reference and still matches that enrollment exactly, the
// same rule as mountedHostKey. A host saved before its enrollment changed
// keeps its reference but is left out, so the dashboard asks for a key.
func mountedKeyHosts(hosts []state.Host, enrollments map[string]enrollment) []int64 {
	ids := []int64{}
	for _, h := range hosts {
		if h.CredentialRef != "" && enrolledSource(h, enrollments) {
			ids = append(ids, h.ID)
		}
	}
	return ids
}

// serviceAddress is the public IPv4 that serves Pangolin on h, or "" when
// there is none a move may use. An enrolled serviceIPv4 wins; otherwise only a
// public IPv4 SSH address doubles as the service address. Every host must
// still pass the same enrollment rule as backups and updates.
func serviceAddress(h state.Host, enrollments map[string]enrollment) string {
	if !enrolledSource(h, enrollments) {
		return ""
	}
	if p, found := enrollments[h.CredentialRef]; found && p.ServiceIPv4 != "" {
		return p.ServiceIPv4
	}
	ip, err := netip.ParseAddr(h.IP)
	if err != nil || !ip.Is4() || !publicAddress(ip) {
		return ""
	}
	return ip.String()
}

func untrimmed(values ...string) bool {
	for _, v := range values {
		if v != strings.TrimSpace(v) {
			return true
		}
	}
	return false
}

func (p enrollment) matches(h state.Host, ip netip.Addr) bool {
	return p.Address == netip.AddrPortFrom(ip, h.SSHPort).String() &&
		p.SSHUser == h.SSHUser && p.HostKeyFingerprint == h.HostKeyFingerprint
}

var referenceName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var hostLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
var zoneIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func makeInventory(settings *settingsEndpoints, db inventoryStore, opts InventoryOptions) (*inventoryEndpoints, error) {
	path := opts.SSHSecretDirectory
	if path == "" {
		path = "/run/secrets"
	}
	if len(path) > 512 || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Dir(path) == path || controlPattern.MatchString(path) {
		return nil, errors.New("PABU_SSH_SECRET_DIR must be a normalized absolute directory")
	}
	e := &inventoryEndpoints{
		moveChecksJSON: opts.MoveChecksJSON,
		db:             db, settings: settings, secretDirectory: path,
		enrollments: map[string]enrollment{}, sshSlot: make(chan struct{}, 1), dnsSlot: make(chan struct{}, 1),
		preflight: hostssh.Preflight,
		observe: func(ctx context.Context, name string, ip netip.Addr) (dnsobserve.Observation, error) {
			return dnsobserve.Check(ctx, nil, name, ip)
		},
	}
	e.jobs = &operationHistory{Upgrade: upgradeStatus{State: "idle"}}
	if opts.managed != nil {
		e.jobs = opts.managed.jobs
		e.managed = opts.managed
	}
	providerDir := opts.DNSSecretDirectory
	if providerDir == "" {
		providerDir = "/run/secrets"
	}
	bindings, bindErr := provideraccess.Parse(opts.DNSReadEnrollmentsJSON, providerDir)
	if bindErr != nil {
		return nil, errors.New("PABU_DNS_READ_ENROLLMENTS must bind a trusted provider zone to mounted credential references")
	}
	e.provider = providerRead{credentials: bindings, check: dnsprovider.Check}
	archive, err := configureStageArchive(settings, db, opts.StageArchive)
	if err != nil {
		return nil, err
	}
	e.archive = archive
	if err := opts.BackupSchedule.configure(archive); err != nil {
		return nil, err
	}
	e.schedule = opts.BackupSchedule
	modes, err := parseMoveModes(opts.MoveModes)
	if err != nil {
		return nil, err
	}
	e.moveModes = modes
	enrollments, err := parseEnrollments(opts.EnrollmentsJSON)
	if err != nil {
		return nil, err
	}
	e.enrollments = enrollments
	return e, nil
}

func (e *inventoryEndpoints) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/managed-migration/{id}", e.startManagedMigration)
	mux.HandleFunc("POST /api/v1/managed-migration/{id}/preflight", e.startManagedMigration)
	mux.HandleFunc("POST /api/v1/managed-migration/{id}/stop-waiting", e.stopWaitingForDNS)
	mux.HandleFunc("GET /api/v1/managed-migration/{id}", e.managedMigrationStatus)
	mux.HandleFunc("POST /api/v1/updates/apply", e.applyManagedUpgrade)
	mux.HandleFunc("GET /api/v1/updates/apply", e.managedUpgradeStatus)
	mux.HandleFunc("GET /api/v1/host-checks", e.listHostChecks)
	mux.HandleFunc("POST /api/v1/hosts/{id}/prerequisites", e.checkHostPrerequisites)
	mux.HandleFunc("GET /api/v1/backup-schedule", e.schedule.status)
	mux.HandleFunc("PUT /api/v1/backup-schedule/pause", e.setSchedulePause)
	mux.HandleFunc("PUT /api/v1/backup-schedule/cadence", e.setScheduleCadence)
	mux.HandleFunc("GET /api/v1/staged-archive", e.archive.status)
	mux.HandleFunc("GET /api/v1/staged-archive/preflight", e.archive.reviewArchive)
	mux.HandleFunc("POST /api/v1/staged-archive", e.archive.create)
	mux.HandleFunc("POST /api/v1/staged-archive/allocate", e.archive.allocateManualStage)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/acknowledge", e.archive.acknowledgeAttempt)
	mux.HandleFunc("PUT /api/v1/staged-archives/{id}/protection", e.archive.protect)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/check-copy", e.archive.checkCopy)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/export", e.archive.exportEncrypted)
	mux.HandleFunc("POST /api/v1/retention-plan", e.archive.retentionPlan)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/quarantine", e.archive.quarantineArchive)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/quarantine-review", e.archive.reviewQuarantine)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/quarantine-delete", e.archive.deleteQuarantine)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/return-from-quarantine", e.archive.returnArchive)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/retire-missing", e.archive.retireMissingArchive)
	mux.HandleFunc("GET /api/v1/staged-archives/{id}/rescue-stage", e.archive.rescueJobStatus)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/rescue-stage", e.archive.rescueStageRequest)
	mux.HandleFunc("DELETE /api/v1/staged-archives/{id}/rescue-stage", e.archive.abandonRescueJob)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/recovery-challenge", e.archive.issueRecoveryChallenge)
	mux.HandleFunc("DELETE /api/v1/staged-archives/{id}/recovery-challenge", e.archive.cancelRecoveryChallenge)
	mux.HandleFunc("POST /api/v1/staged-archives/{id}/recovery-receipt", e.archive.acceptRecoveryReceipt)
	mux.HandleFunc("GET /api/v1/rehearsal-draft", e.readRehearsal)
	mux.HandleFunc("GET /api/v1/rehearsal-draft/migration-gate/{id}", e.readMigrationGate)
	mux.HandleFunc("PUT /api/v1/rehearsal-draft", e.saveRehearsal)
	mux.HandleFunc("POST /api/v1/rehearsal-draft/preflight", e.checkRehearsalHosts)
	mux.HandleFunc("POST /api/v1/rehearsal-draft/recovery-reference", e.bindRehearsalRecovery)
	mux.HandleFunc("GET /api/v1/export-inventory", e.exportInventory)
	mux.HandleFunc("GET /api/v1/hosts", e.hosts)
	mux.HandleFunc("POST /api/v1/hosts", e.putHost)
	mux.HandleFunc("PUT /api/v1/hosts/{id}", e.putHost)
	mux.HandleFunc("DELETE /api/v1/hosts/{id}", e.deleteHost)
	mux.HandleFunc("POST /api/v1/hosts/{id}/preflight", e.checkHost)
	mux.HandleFunc("GET /api/v1/domains", e.domains)
	mux.HandleFunc("POST /api/v1/domains", e.putDomain)
	mux.HandleFunc("PUT /api/v1/domains/{id}", e.putDomain)
	mux.HandleFunc("DELETE /api/v1/domains/{id}", e.deleteDomain)
	mux.HandleFunc("POST /api/v1/domains/{id}/check", e.checkDomain)
	mux.HandleFunc("POST /api/v1/domains/{id}/provider-check", e.checkProvider)
}

func (e *inventoryEndpoints) hosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := e.db.Hosts(r.Context())
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	if hosts == nil {
		hosts = []state.Host{}
	}
	refs := make([]string, 0, len(e.enrollments))
	for ref := range e.enrollments {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	var obs []state.Observation
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		if saved, err := ext.AllObservations(r.Context(), time.Now(), 15*time.Minute); err == nil {
			obs = observationsOfKind(saved, "preflight")
		}
	}
	services := map[int64]string{}
	for _, h := range hosts {
		if ip := serviceAddress(h, e.enrollments); ip != "" {
			services[h.ID] = ip
		}
	}
	respondJSON(w, http.StatusOK, struct {
		Hosts        []state.Host        `json:"hosts"`
		Refs         []string            `json:"credentialRefs"`
		Mounted      []int64             `json:"mountedKeyHosts"`
		Services     map[int64]string    `json:"serviceIpv4"`
		Observations []state.Observation `json:"observations,omitempty"`
		LocalHost    string              `json:"localHost,omitempty"`
	}{hosts, refs, mountedKeyHosts(hosts, e.enrollments), services, obs, localHostAddress(r.Context())})
}

func (e *inventoryEndpoints) domains(w http.ResponseWriter, r *http.Request) {
	domains, err := e.db.Domains(r.Context())
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	if domains == nil {
		domains = []state.Domain{}
	}
	hosts, hostErr := e.db.Hosts(r.Context())
	// A records compare with the host's public service IPv4 when it has one,
	// so an enrolled private SSH address is not flagged. Other records, such
	// as AAAA, compare with the saved host address.
	hostIPs := make(map[int64]string, len(hosts))
	serviceIPs := make(map[int64]string, len(hosts))
	if hostErr == nil {
		for _, h := range hosts {
			hostIPs[h.ID] = h.IP
			if ip := serviceAddress(h, e.enrollments); ip != "" {
				serviceIPs[h.ID] = ip
			}
		}
	}
	mismatch := func(d state.Domain) bool {
		ip := hostIPs[d.HostID]
		if service := serviceIPs[d.HostID]; service != "" && d.RecordType == "A" {
			ip = service
		}
		return ip != "" && ip != d.ExpectedIP
	}
	type domainResponse struct {
		state.Domain
		HostIPMismatch bool `json:"hostIpMismatch,omitempty"`
	}
	var out any = domains
	anyMismatch := false
	for _, d := range domains {
		if mismatch(d) {
			anyMismatch = true
			break
		}
	}
	var obs []state.Observation
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		if saved, err := ext.AllObservations(r.Context(), time.Now(), 15*time.Minute); err == nil {
			obs = observationsOfKind(saved, "dns")
		}
	}
	if anyMismatch {
		annotated := make([]domainResponse, len(domains))
		for i, d := range domains {
			annotated[i] = domainResponse{
				Domain:         d,
				HostIPMismatch: mismatch(d),
			}
		}
		out = annotated
	}
	if len(obs) > 0 {
		respondJSON(w, http.StatusOK, struct {
			Domains      any                 `json:"domains"`
			Observations []state.Observation `json:"observations,omitempty"`
		}{out, obs})
		return
	}
	respondJSON(w, http.StatusOK, struct {
		Domains any `json:"domains"`
	}{out})
}

func (e *inventoryEndpoints) exportInventory(w http.ResponseWriter, r *http.Request) {
	hosts, err := e.db.Hosts(r.Context())
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	domains, err := e.db.Domains(r.Context())
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	payload := struct {
		ExportedAt string         `json:"exportedAt"`
		Hosts      []state.Host   `json:"hosts"`
		Domains    []state.Domain `json:"domains"`
	}{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Hosts:      hosts,
		Domains:    domains,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		problem(w, http.StatusInternalServerError, "Could not encode inventory snapshot")
		return
	}
	sum := sha256.Sum256(data)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pabu-inventory-export.json"`)
	w.Header().Set("X-PABU-Content-SHA256", hex.EncodeToString(sum[:]))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type hostPayload struct {
	ExpectedRevision   int64  `json:"expectedRevision,omitempty"`
	Name               string `json:"name"`
	Role               string `json:"role"`
	IP                 string `json:"ip"`
	SSHPort            uint16 `json:"sshPort"`
	SSHUser            string `json:"sshUser"`
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
	CredentialRef      string `json:"credentialRef"`
	StackPath          string `json:"stackPath"`
}

func (e *inventoryEndpoints) putHost(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	id, status, ok := inventoryWriteID(w, r)
	if !ok {
		return
	}
	var p hostPayload
	if !decodeInventory(w, r, &p) {
		return
	}
	if p.ExpectedRevision < 0 || (id == 0 && p.ExpectedRevision != 0) {
		problem(w, http.StatusBadRequest, "Invalid host revision")
		return
	}
	// The API takes every field exactly as sent and refuses surrounding
	// whitespace rather than trimming it (F08); the dashboard trims what the
	// operator types before it sends.
	if untrimmed(p.Name, p.IP, p.SSHUser, p.HostKeyFingerprint, p.CredentialRef, p.StackPath) {
		problem(w, http.StatusBadRequest, "Remove the spaces before or after the host's values")
		return
	}
	ip, err := netip.ParseAddr(p.IP)
	if err != nil || !allowedSSHAddress(ip) || !hostLabel.MatchString(p.Name) || p.SSHPort == 0 ||
		!hostssh.ValidUser(p.SSHUser) || !hostssh.ValidFingerprint(p.HostKeyFingerprint) ||
		(p.Role != "source" && p.Role != "destination" && p.Role != "either") {
		problem(w, http.StatusBadRequest, "Use a host name, source/destination role, literal IP, SSH port, dedicated username and SHA256 host key fingerprint")
		return
	}
	if p.StackPath == hostcheck.DefaultStack {
		p.StackPath = ""
	}
	if p.StackPath != "" && !hostcheck.ValidStackPath(p.StackPath) {
		problem(w, http.StatusBadRequest, "Use an absolute Pangolin folder such as /opt/pangolin, with only letters, digits, dots, dashes and underscores")
		return
	}
	h := state.Host{ID: id, Revision: p.ExpectedRevision, Name: p.Name, Role: p.Role, IP: ip.String(), SSHPort: p.SSHPort, SSHUser: p.SSHUser,
		HostKeyFingerprint: p.HostKeyFingerprint, CredentialRef: p.CredentialRef, StackPath: p.StackPath}
	trusted, found := e.enrollments[p.CredentialRef]
	if p.CredentialRef != "" && (!found || !trusted.matches(h, ip)) {
		problem(w, http.StatusBadRequest, "The SSH key reference does not match this host's enrolled address, username and fingerprint")
		return
	}
	if !publicAddress(ip) && (!found || !trusted.matches(h, ip)) {
		problem(w, http.StatusBadRequest, "Private or tailnet SSH addresses require an exact operator enrollment")
		return
	}
	h, err = e.db.PutHost(r.Context(), h)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	respondJSON(w, status, h)
}

type domainPayload struct {
	ExpectedRevision int64  `json:"expectedRevision,omitempty"`
	Name             string `json:"name"`
	Provider         string `json:"provider"`
	ZoneID           string `json:"zoneId"`
	HostID           int64  `json:"hostId"`
	RecordType       string `json:"recordType"`
	ExpectedIP       string `json:"expectedIp"`
}

func (e *inventoryEndpoints) putDomain(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	id, status, ok := inventoryWriteID(w, r)
	if !ok {
		return
	}
	var p domainPayload
	if !decodeInventory(w, r, &p) {
		return
	}
	if p.ExpectedRevision < 0 || (id == 0 && p.ExpectedRevision != 0) {
		problem(w, http.StatusBadRequest, "Invalid domain revision")
		return
	}
	name, valid := canonicalDomain(p.Name)
	if prefix, wildcard := strings.CutPrefix(p.Name, "*."); wildcard && p.RecordType == "A" {
		domain, exact := canonicalDomain(prefix)
		name, valid = "*."+domain, exact && len(domain)+2 <= 253
	}
	ip, err := netip.ParseAddr(p.ExpectedIP)
	if !valid || !validID(p.HostID) || err != nil || !publicAddress(ip) ||
		(p.RecordType != "A" || !ip.Is4()) && (p.RecordType != "AAAA" || !ip.Is6()) {
		problem(w, http.StatusBadRequest, "Use a DNS name, an assigned host and a public IP matching the A or AAAA record type")
		return
	}
	switch p.Provider {
	case "cloudflare":
		p.ZoneID = strings.ToLower(p.ZoneID)
		if !zoneIDPattern.MatchString(p.ZoneID) {
			problem(w, http.StatusBadRequest, "Cloudflare requires a 32-character zone ID")
			return
		}
	case "porkbun", "manual":
		if p.ZoneID != "" {
			problem(w, http.StatusBadRequest, "Zone ID is only used with Cloudflare")
			return
		}
	default:
		problem(w, http.StatusBadRequest, "Select Cloudflare, Porkbun or Manual DNS")
		return
	}
	d, err := e.db.PutDomain(r.Context(), state.Domain{ID: id, Revision: p.ExpectedRevision, Name: name, Provider: p.Provider, ZoneID: p.ZoneID, HostID: p.HostID,
		RecordType: p.RecordType, ExpectedIP: ip.String()})
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	respondJSON(w, status, d)
}

func (e *inventoryEndpoints) deleteHost(w http.ResponseWriter, r *http.Request) {
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		e.deleteAtRevision(w, r, e.db.DeleteHost, ext.DeleteHostAtRevision)
		return
	}
	e.delete(w, r, e.db.DeleteHost)
}

func (e *inventoryEndpoints) deleteDomain(w http.ResponseWriter, r *http.Request) {
	if ext, ok := e.db.(inventoryExtendedStore); ok {
		e.deleteAtRevision(w, r, e.db.DeleteDomain, ext.DeleteDomainAtRevision)
		return
	}
	e.delete(w, r, e.db.DeleteDomain)
}

func (e *inventoryEndpoints) deleteAtRevision(w http.ResponseWriter, r *http.Request, remove func(context.Context, int64) error, removeRev func(context.Context, int64, int64) error) {
	if !e.requireOrigin(w, r) || !noRequestBody(w, r) {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	if revRaw := strings.TrimSpace(r.URL.Query().Get("revision")); revRaw != "" {
		rev, err := strconv.ParseInt(revRaw, 10, 64)
		if err != nil || !validID(rev) {
			problem(w, http.StatusBadRequest, "Invalid expected revision")
			return
		}
		if err := removeRev(r.Context(), id, rev); err != nil {
			inventoryProblem(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := remove(r.Context(), id); err != nil {
		inventoryProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (e *inventoryEndpoints) delete(w http.ResponseWriter, r *http.Request, remove func(context.Context, int64) error) {
	if !e.requireOrigin(w, r) || !noRequestBody(w, r) {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	if err := remove(r.Context(), id); err != nil {
		inventoryProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (e *inventoryEndpoints) requireOrigin(w http.ResponseWriter, r *http.Request) bool {
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Inventory can only be changed or checked from the configured controller origin")
		return false
	}
	return true
}

func decodeInventory(w http.ResponseWriter, r *http.Request, payload any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Expected application/json")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInventoryBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		problem(w, http.StatusRequestEntityTooLarge, "Inventory payload is limited to 16 KiB")
		return false
	}
	if err != nil || jsonv2.Unmarshal(body, payload, jsonv2.RejectUnknownMembers(true)) != nil {
		problem(w, http.StatusBadRequest, "Invalid inventory payload")
		return false
	}
	return true
}

func noRequestBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		problem(w, http.StatusBadRequest, "This operation does not accept a request body")
		return false
	}
	return true
}

func inventoryWriteID(w http.ResponseWriter, r *http.Request) (int64, int, bool) {
	if r.Method == http.MethodPost {
		return 0, http.StatusCreated, true
	}
	id, ok := requestID(w, r)
	return id, http.StatusOK, ok
}

func requestID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || !validID(id) || strconv.FormatInt(id, 10) != raw {
		problem(w, http.StatusNotFound, "Inventory record not found")
		return 0, false
	}
	return id, true
}
func validID(id int64) bool { return id > 0 && id <= 1<<53-1 }

func inventoryProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, state.ErrInventoryMissing):
		problem(w, http.StatusNotFound, "Inventory record not found")
	case errors.Is(err, state.ErrInventoryInUse):
		problem(w, http.StatusConflict, "Reassign or remove this host's domains before deleting it")
	case errors.Is(err, state.ErrInventoryHost):
		problem(w, http.StatusConflict, "The assigned host no longer exists")
	case errors.Is(err, state.ErrInventoryConflict):
		problem(w, http.StatusConflict, state.ErrInventoryConflict.Error())
	case errors.Is(err, state.ErrInventoryRevision):
		problem(w, http.StatusConflict, "The record was modified by another session; reload before saving or deleting.")
	case errors.Is(err, state.ErrInventoryInvalid):
		problem(w, http.StatusBadRequest, "Inventory value violates schema constraints")
	case errors.Is(err, state.ErrInventoryLimit):
		problem(w, http.StatusConflict, state.ErrInventoryLimit.Error())
	default:
		problem(w, http.StatusServiceUnavailable, "Could not access inventory")
	}
}

// observationsOfKind keeps the saved checks for one list (hosts or domains).
func observationsOfKind(all []state.Observation, kind string) []state.Observation {
	out := make([]state.Observation, 0, len(all))
	for _, o := range all {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}
