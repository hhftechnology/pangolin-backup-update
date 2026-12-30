package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

const (
	maxHostChecks      = 64
	hostCheckTimeout   = 25 * time.Second
	backupHostInterval = 12 * time.Hour
)

// hostCheckRecord is the latest prerequisite report for one saved host.
type hostCheckRecord struct {
	Failed    bool             `json:"failed,omitempty"`
	HostID    int64            `json:"hostId"`
	Revision  int64            `json:"revision"`
	CheckedAt time.Time        `json:"checkedAt"`
	Result    hostcheck.Result `json:"result"`
	// FoundStack is where a running Pangolin was found, when that differs
	// from the saved stack folder.
	FoundStack string `json:"foundStack,omitempty"`
}

// recordCheck keeps the newest report per host and persists it.
func (h *operationHistory) recordCheck(rec hostCheckRecord) {
	if h == nil {
		return
	}
	h.Lock()
	defer h.Unlock()
	if h.Checks == nil {
		h.Checks = map[int64]hostCheckRecord{}
	}
	h.Checks[rec.HostID] = rec
	if len(h.Checks) > maxHostChecks {
		oldest := int64(0)
		for id, r := range h.Checks {
			if oldest == 0 || r.CheckedAt.Before(h.Checks[oldest].CheckedAt) {
				oldest = id
			}
		}
		delete(h.Checks, oldest)
	}
	if h.persist() != nil {
		slog.Error("Could not persist host prerequisite check")
	}
}

// A failed refresh must not leave a green report on the dashboard.
func (h *operationHistory) failedCheck(host state.Host) {
	if h == nil {
		return
	}
	h.Lock()
	defer h.Unlock()
	if rec, ok := h.Checks[host.ID]; ok && rec.Revision == host.Revision && !rec.Failed {
		rec.Failed = true
		h.Checks[host.ID] = rec
		if h.persist() != nil {
			slog.Warn("Could not persist failed prerequisite check")
		}
	}
}

func (h *operationHistory) checks() []hostCheckRecord {
	if h == nil {
		return nil
	}
	h.Lock()
	defer h.Unlock()
	out := make([]hostCheckRecord, 0, len(h.Checks))
	for _, r := range h.Checks {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b hostCheckRecord) int { return int(a.HostID - b.HostID) })
	return out
}

// boundedBuffer keeps at most limit bytes and fails the remote copy after that.
type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errors.New("unexpected remote output")
	}
	return b.buf.Write(p)
}

// probeHost runs the read-only prerequisite probe through run and evaluates it.
func probeHost(ctx context.Context, h state.Host, run func(context.Context, string, io.Writer) error) (hostCheckRecord, hostcheck.Facts, error) {
	out := &boundedBuffer{limit: hostcheck.MaxOutput}
	dir := hostcheck.StackDir(h.StackPath)
	if err := run(ctx, hostcheck.CommandFor(dir), out); err != nil {
		return hostCheckRecord{}, nil, err
	}
	facts, err := hostcheck.Parse(&out.buf)
	if err != nil {
		return hostCheckRecord{}, nil, err
	}
	rec := hostCheckRecord{HostID: h.ID, Revision: h.Revision, CheckedAt: time.Now().UTC(), Result: hostcheck.Evaluate(facts, h.SSHUser)}
	if found := facts["found_stack"]; found != dir {
		rec.FoundStack = found
	}
	return rec, facts, nil
}

// sshRunner runs fixed commands as the SSH user over one pinned connection.
func sshRunner(client *ssh.Client) func(context.Context, string, io.Writer) error {
	return func(ctx context.Context, command string, out io.Writer) error {
		s, err := client.NewSession()
		if err != nil {
			return err
		}
		defer func() { _ = s.Close() }()
		stop := context.AfterFunc(ctx, func() { _ = s.Close() })
		defer stop()
		s.Stdout = out
		return s.Run(command)
	}
}

// dialPinned opens an SSH connection that only accepts the saved host key.
var dialPinned = func(ctx context.Context, h state.Host, signer ssh.Signer) (*ssh.Client, error) {
	c, err := connectMove(ctx, h, signer)
	if err != nil {
		return nil, err
	}
	return c.Client, nil
}

func missingSummary(r hostcheck.Result, feature string) string {
	missing := r.Missing(feature)
	if len(missing) == 0 {
		return ""
	}
	return fitProblem("Missing on the VPS: "+strings.Join(missing, ", ")+". Open Hosts & DNS to see how to install them.",
		"Some prerequisites are missing on the VPS. Open Hosts & DNS to see how to install them.")
}

// fitProblem keeps a message within what the UI shows (240 characters).
func fitProblem(message, short string) string {
	if len(message) <= 240 {
		return message
	}
	return short
}

type hostCheckView struct {
	hostCheckRecord
	HostName string `json:"hostName"`
	Role     string `json:"role"`
	Current  bool   `json:"current"`
}

func (e *inventoryEndpoints) hostCheckViews(ctx context.Context) ([]hostCheckView, error) {
	if e.db == nil {
		return []hostCheckView{}, nil
	}
	hosts, err := e.db.Hosts(ctx)
	if err != nil {
		return nil, err
	}
	views := []hostCheckView{}
	for _, rec := range e.jobs.checks() {
		i := slices.IndexFunc(hosts, func(h state.Host) bool { return h.ID == rec.HostID })
		if i < 0 {
			continue
		}
		age := time.Since(rec.CheckedAt)
		current := !rec.Failed && hosts[i].Revision == rec.Revision && age >= 0 && age < 2*backupHostInterval
		views = append(views, hostCheckView{hostCheckRecord: rec, HostName: hosts[i].Name, Role: hosts[i].Role, Current: current})
	}
	return views, nil
}

func (e *inventoryEndpoints) listHostChecks(w http.ResponseWriter, r *http.Request) {
	views, err := e.hostCheckViews(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the saved hosts")
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"checks": views})
}

// checkHostPrerequisites probes one saved host with a one-time key, the stored
// backup key for the unchanged backup source, or the operator-mounted key of a
// matching enrollment, in that order. It changes nothing.
func (e *inventoryEndpoints) checkHostPrerequisites(w http.ResponseWriter, r *http.Request) {
	if e.settings.refusePrivate(w, r, "Check hosts from the private controller origin") {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var in struct {
		Revision   int64  `json:"revision"`
		PrivateKey string `json:"privateKey"`
	}
	if !decodeInventory(w, r, &in) {
		return
	}
	h, err := e.db.Host(r.Context(), id)
	if err != nil {
		inventoryProblem(w, err)
		return
	}
	ip, ipErr := netip.ParseAddr(h.IP)
	if ipErr != nil || !allowedSSHAddress(ip) || h.SSHPort == 0 || !hostssh.ValidFingerprint(h.HostKeyFingerprint) {
		problem(w, http.StatusConflict, "Save the VPS with its SSH port and verified host fingerprint first")
		return
	}
	if h.Revision != in.Revision {
		problem(w, http.StatusConflict, "The VPS changed. Refresh and check again")
		return
	}
	key := in.PrivateKey
	in.PrivateKey = ""
	if key == "" {
		key = e.storedKeyFor(h)
	}
	if key == "" && h.CredentialRef != "" {
		mounted, err := mountedHostKey(h, e.enrollments, e.secretDirectory)
		switch {
		case errors.Is(err, errNoMountedEnrollment):
			problem(w, http.StatusConflict, "This VPS names a mounted SSH key, but its address, SSH user or fingerprint does not match that enrollment. Choose a key for this check or fix the enrollment")
			return
		case err != nil:
			problem(w, http.StatusServiceUnavailable, "Could not read the mounted SSH key for this enrollment")
			return
		}
		defer clear(mounted)
		key = string(mounted)
	}
	if key == "" {
		problem(w, http.StatusBadRequest, "Choose the SSH private key for this VPS. It is used once and not stored")
		return
	}
	signer, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		problem(w, http.StatusBadRequest, "Choose an unencrypted OpenSSH private key")
		return
	}
	select {
	case e.sshSlot <- struct{}{}:
		defer func() { <-e.sshSlot }()
	default:
		problem(w, http.StatusConflict, "Another host check is running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), hostCheckTimeout)
	defer cancel()
	client, err := dialPinned(ctx, h, signer)
	if err != nil {
		e.jobs.failedCheck(h)
		problem(w, http.StatusBadGateway, "Could not sign in. Check the SSH user, key and pinned host fingerprint")
		return
	}
	defer func() { _ = client.Close() }()
	rec, _, err := probeHost(ctx, h, sshRunner(client))
	if err != nil {
		e.jobs.failedCheck(h)
		problem(w, http.StatusBadGateway, "Signed in, but the prerequisite check did not finish. Check that the VPS runs Linux with a POSIX shell")
		return
	}
	e.jobs.recordCheck(rec)
	respondJSON(w, http.StatusOK, hostCheckView{hostCheckRecord: rec, HostName: h.Name, Role: h.Role, Current: true})
}

// storedKeyFor returns the saved backup key only for the unchanged backup host.
func (e *inventoryEndpoints) storedKeyFor(h state.Host) string {
	if e.managed == nil {
		return ""
	}
	if b := e.managed.config.Backup; b != nil && b.ID != "" && b.Host == h {
		return b.PrivateKey
	}
	return ""
}

// watchBackupHost refreshes the backup source's report so the dashboard shows
// a missing prerequisite before a scheduled backup fails on it. Like a
// capture, it signs in only while the saved host and its enrollment still
// match the activated source.
func watchBackupHost(ctx context.Context, b *remoteSource, jobs *operationHistory, every time.Duration, db any) {
	check := func() {
		probe, cancel := context.WithTimeout(ctx, hostCheckTimeout)
		defer cancel()
		if !b.currentSource(probe, db) {
			slog.Warn("backup host no longer matches its saved profile or enrollment; prerequisite check skipped")
			// Stop the last report counting as current while captures refuse this source.
			jobs.failedCheck(b.Host)
			return
		}
		if _, err := b.checkBackupHost(probe, jobs, db); err != nil {
			slog.Warn("backup host prerequisite check failed")
		}
	}
	check()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}

type auditRecorder interface {
	RecordAudit(context.Context, string, string, time.Time) error
}

// recordAudit writes a lifecycle event outside the request's lifetime so a
// closed browser tab never drops it. Failures are logged, never fatal.
func recordAudit(db any, action, subject string) {
	a, ok := db.(auditRecorder)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.RecordAudit(ctx, action, subject, time.Now()); err != nil {
		slog.Warn("could not record lifecycle event", "action", action)
	}
}

// backupsNewlyMissing reports a backup source that just lost a prerequisite.
func backupsNewlyMissing(previous *hostCheckRecord, current hostCheckRecord) bool {
	if current.Result.Features[hostcheck.Backups].Ready {
		return false
	}
	return previous == nil || previous.Result.Features[hostcheck.Backups].Ready
}

func (h *operationHistory) check(id int64) *hostCheckRecord {
	if h == nil {
		return nil
	}
	h.Lock()
	defer h.Unlock()
	if r, ok := h.Checks[id]; ok {
		return &r
	}
	return nil
}

type operationsSummary struct {
	Running   bool          `json:"running"`
	Upgrade   upgradeStatus `json:"upgrade"`
	Migration moveStatus    `json:"migration"`
}

// operations reports the last upgrade and migration for the Overview banner.
func (e *inventoryEndpoints) operations() *operationsSummary {
	if e.jobs == nil {
		return nil
	}
	e.jobs.Lock()
	defer e.jobs.Unlock()
	return &operationsSummary{Running: HostOperationRunning(), Upgrade: e.jobs.Upgrade, Migration: e.jobs.Move}
}

type hostCheckSummary struct {
	HostID     int64           `json:"hostId"`
	HostName   string          `json:"hostName"`
	CheckedAt  time.Time       `json:"checkedAt"`
	Current    bool            `json:"current"`
	BackupHost bool            `json:"backupHost,omitempty"`
	Ready      map[string]bool `json:"ready"`
	Missing    int             `json:"missing"`
}

// relevantFeatures picks the features a host's role uses, so a destination
// never reports backup gaps. A host saved as either role counts as a source
// once Pangolin is installed on it.
func relevantFeatures(role string, r hostcheck.Result) []string {
	installed := false
	for _, c := range r.Features[hostcheck.MigrationDestination].Checks {
		if c.ID == "stack_absent" && !c.OK {
			installed = true
		}
	}
	switch {
	case role == "destination", role == "either" && !installed:
		return []string{hostcheck.MigrationDestination}
	default:
		return []string{hostcheck.Backups, hostcheck.Upgrades, hostcheck.MigrationSource}
	}
}

// hostCheckSummaries gives Overview one line per checked host with the
// features its role uses and how many distinct prerequisites they miss.
func (e *inventoryEndpoints) hostCheckSummaries(ctx context.Context) []hostCheckSummary {
	views, err := e.hostCheckViews(ctx)
	if err != nil {
		return nil
	}
	backupHost := int64(0)
	if e.managed != nil {
		if b := e.managed.config.Backup; b != nil && b.ID != "" {
			backupHost = b.Host.ID
		}
	}
	out := make([]hostCheckSummary, 0, len(views))
	for _, v := range views {
		s := hostCheckSummary{HostID: v.HostID, HostName: v.HostName, CheckedAt: v.CheckedAt, Current: v.Current,
			BackupHost: v.HostID == backupHost, Ready: map[string]bool{}}
		seen := map[string]bool{}
		for _, name := range relevantFeatures(v.Role, v.Result) {
			s.Ready[name] = v.Result.Features[name].Ready
			for _, label := range v.Result.Missing(name) {
				seen[label] = true
			}
		}
		s.Missing = len(seen)
		out = append(out, s)
	}
	return out
}

// currentSource reports whether the activated backup source still matches the
// saved host row and the controller's current enrollments. Without a store to
// read the host from, it fails closed.
func (b *remoteSource) currentSource(ctx context.Context, db any) bool {
	if !enrolledSource(b.Host, b.enrollments) {
		return false
	}
	store, ok := db.(interface {
		Host(context.Context, int64) (state.Host, error)
	})
	if !ok {
		return false
	}
	h, err := store.Host(ctx, b.Host.ID)
	return err == nil && h == b.Host
}
