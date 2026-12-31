package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type backupTransport func(context.Context, *remoteSource, string, io.Writer) error

type remoteSource struct {
	transport                       backupTransport
	Host                            state.Host
	ID, Recipient, PrivateKey, Time string
	// Timezone is the IANA zone of Time. Empty means UTC for older settings.
	Timezone string `json:",omitempty"`
	// Sudo runs the read-only database snapshot through sudo -n when the SSH
	// user cannot read the database directly.
	Sudo bool `json:",omitempty"`
	// Helper runs every root step through the pabu-host helper instead.
	Helper bool `json:",omitempty"`
	// enrollments are the operator's SSH enrollments, checked again before
	// every capture so a private source stays exactly the enrolled machine.
	enrollments map[string]enrollment
}

func (b *remoteSource) zone() string {
	if b.Timezone == "" {
		return "UTC"
	}
	return b.Timezone
}

// python returns the fixed snapshot command, run through sudo when needed.
// Only a validated stack folder replaces the default database path.
func (b *remoteSource) python(script string) string {
	if b.Helper {
		name := "sqlite-snapshot"
		if script == probeSQLite {
			name = "sqlite-probe"
		}
		return b.helperCommand(name)
	}
	if dir := b.Host.StackPath; dir != "" && hostcheck.ValidStackPath(dir) {
		script = strings.ReplaceAll(script, "'"+hostcheck.DefaultStack+"/config/db/db.sqlite'", "'"+dir+"/config/db/db.sqlite'")
	}
	if b.Sudo {
		return "sudo -n " + script
	}
	return script
}

// helperCommand asks the pabu-host helper to run one fixed step. An invalid
// folder yields a command that fails, never one that runs something else.
func (b *remoteSource) helperCommand(name string) string {
	command, err := hostops.Invocation(name, hostcheck.StackDir(b.Host.StackPath))
	if err != nil {
		return "false"
	}
	return command
}

// scopeID binds archives to the connection identity only, so renaming the
// host or another edit that keeps the same machine keeps its archives in scope.
func (b *remoteSource) scopeID() string {
	identity := fmt.Sprint(b.Host.IP, "|", b.Host.SSHPort, "|", b.Host.SSHUser, "|", b.Host.HostKeyFingerprint)
	return fmt.Sprintf("ssh-%x", sha256.Sum256([]byte(identity)))[:42]
}

func (m *Managed) checkSource(parent context.Context, in workerChange) (*remoteSource, error) {
	h, err := m.db.Host(parent, in.HostID)
	if err != nil || h.Revision != in.HostRevision || h.Role == "destination" {
		return nil, errors.New("select a current source VPS profile with a verified host fingerprint")
	}
	if !enrolledSource(h, m.enrollments) {
		return nil, errors.New("this VPS uses a private or tailnet address, or a key reference, that does not match an operator SSH enrollment. Add it to PABU_SSH_ENROLLMENTS with this exact address, SSH user and host fingerprint")
	}
	if backup.ValidateRecipient(in.Recipient) != nil {
		return nil, errors.New("provide a public hybrid age recipient")
	}
	zone := in.Timezone
	if zone == "" {
		zone = "UTC"
	}
	if in.Time != "" {
		if _, err := NewBackupSchedule(BackupScheduleOptions{Time: in.Time, Timezone: zone}); err != nil {
			return nil, errors.New("select a valid daily time and time zone")
		}
	}
	if in.PrivateKey == "" && m.config.Backup != nil && m.config.Backup.Host == h {
		in.PrivateKey = m.config.Backup.PrivateKey
	}
	if in.PrivateKey == "" && h.CredentialRef != "" {
		mounted, err := mountedHostKey(h, m.enrollments, m.opts.Inventory.SSHSecretDirectory)
		if err != nil {
			return nil, errors.New("could not read the mounted SSH key for this enrollment")
		}
		defer clear(mounted)
		in.PrivateKey = string(mounted)
	}
	if _, err := ssh.ParsePrivateKey([]byte(in.PrivateKey)); err != nil {
		return nil, errors.New("choose a valid, unencrypted SSH private key for this VPS")
	}
	var nonce [10]byte
	rand.Read(nonce[:])
	b := &remoteSource{transport: m.opts.backupTransport, enrollments: m.enrollments, Host: h, ID: "vps-" + hex.EncodeToString(nonce[:]), Recipient: in.Recipient, PrivateKey: in.PrivateKey, Time: in.Time}
	if in.Time != "" && zone != "UTC" {
		b.Timezone = zone
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	rec, facts, err := probeHost(ctx, h, b.run)
	if err != nil {
		m.jobs.failedCheck(h)
		return nil, errors.New("could not sign in to the VPS. Check the SSH user, key and pinned host fingerprint")
	}
	m.jobs.recordCheck(rec)
	if summary := missingSummary(rec.Result, hostcheck.Backups); summary != "" {
		return nil, errors.New(summary)
	}
	b.Sudo = hostcheck.DatabaseNeedsSudo(facts)
	b.Helper = hostcheck.UsesHelper(facts)
	var result strings.Builder
	if err := b.run(ctx, b.python(probeSQLite), &boundedSnapshot{dst: &result, left: 16}); err != nil || result.String() != "ready\n" {
		return nil, errors.New("the VPS passed its prerequisite check, but the Pangolin database could not be opened read-only. Check that Pangolin uses SQLite in " + hostcheck.StackDir(h.StackPath))
	}
	return b, nil
}

// stackFilesCommand streams the Compose file, its optional override and .env,
// and the config folder without the live database. The folder is validated.
func (b *remoteSource) stackFilesCommand() string {
	if b.Helper {
		return b.helperCommand("stack-files")
	}
	dir := hostcheck.StackDir(b.Host.StackPath)
	if !hostcheck.ValidStackPath(dir) {
		dir = hostcheck.DefaultStack
	}
	script := strings.Replace(hostops.StackFilesScript, "cd "+hostcheck.DefaultStack+" ", "cd "+dir+" ", 1)
	command := "sh -c '" + script + "'"
	if b.Sudo {
		return "sudo -n " + command
	}
	return command
}

// All paths and commands are fixed. The remote SQLite online backup API
// includes committed WAL entries without stopping the live server.
const probeSQLite = hostops.ProbeSQLite
const snapshotSQLite = hostops.SnapshotSQLite

type boundedSnapshot struct {
	dst  io.Writer
	left int64
}

func (b *boundedSnapshot) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		return 0, errCaptureSize
	}
	n, err := b.dst.Write(p)
	b.left -= int64(n)
	return n, err
}
func (b *remoteSource) run(ctx context.Context, command string, out io.Writer) error {
	err := b.runCommand(ctx, command, out)
	if err != nil && ctx.Err() != nil {
		// A deadline closes the connection, so the SSH error alone reads as
		// a lost connection. Keep the deadline in the chain.
		err = errors.Join(err, ctx.Err())
	}
	return err
}

func (b *remoteSource) runCommand(ctx context.Context, command string, out io.Writer) error {
	if b.transport != nil {
		return b.transport(ctx, b, command, out)
	}
	signer, err := ssh.ParsePrivateKey([]byte(b.PrivateKey))
	if err != nil {
		return err
	}
	target := net.JoinHostPort(b.Host.IP, strconv.Itoa(int(b.Host.SSHPort)))
	var stops []func() bool
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	dial := func() (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
		if err != nil {
			return nil, err
		}
		stops = append(stops, context.AfterFunc(ctx, func() { _ = raw.Close() }))
		return raw, nil
	}
	alg := ssh.SupportedAlgorithms()
	raw, c, err := hostssh.Handshake(dial, target, ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		User:   b.Host.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
	}, b.Host.HostKeyFingerprint)
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	defer func() { _ = c.Close() }()
	s, err := c.NewSession()
	if err != nil {
		return err
	}
	s.Stdout = out
	return s.Run(command)
}

// Recheck on each capture as well as on the background schedule. Never
// silently elevate the snapshot command beyond the original enrollment.
func (b *remoteSource) checkBackupHost(ctx context.Context, jobs *operationHistory, db any) (hostCheckRecord, error) {
	rec, facts, err := probeHost(ctx, b.Host, b.run)
	if err != nil {
		jobs.failedCheck(b.Host)
		return hostCheckRecord{}, err
	}
	if (hostcheck.DatabaseNeedsSudo(facts) != b.Sudo || hostcheck.UsesHelper(facts) != b.Helper) && rec.Result.Features[hostcheck.Backups].Ready {
		feature := rec.Result.Features[hostcheck.Backups]
		feature.Ready = false
		feature.Checks = append(feature.Checks, hostcheck.Check{ID: "backup_access", Label: "Database access changed", Fix: "Review the new database permissions and activate the backup source again in Settings."})
		rec.Result.Features[hostcheck.Backups] = feature
	}
	previous := jobs.check(rec.HostID)
	jobs.recordCheck(rec)
	if backupsNewlyMissing(previous, rec) {
		recordAudit(db, "host_prerequisites_missing", fmt.Sprintf("host %d backups", rec.HostID))
	}
	return rec, nil
}

func (b *remoteSource) capture(ctx context.Context, store inventoryStore, jobs *operationHistory, stage string, limit int64) error {
	release, ok := beginHostOperation()
	if !ok {
		return errCaptureBusy
	}
	defer release()
	h, err := store.Host(ctx, b.Host.ID)
	if err != nil || h != b.Host || !enrolledSource(h, b.enrollments) {
		return errCaptureEnrollment
	}
	probe, cancel := context.WithTimeout(ctx, hostCheckTimeout)
	rec, err := b.checkBackupHost(probe, jobs, store)
	cancel()
	if err != nil {
		return fmt.Errorf("%w: %w", errCaptureProbe, err)
	}
	if summary := missingSummary(rec.Result, hostcheck.Backups); summary != "" {
		return fmt.Errorf("%w: %s", errCapturePrereq, summary)
	}
	dir := filepath.Join(stage, "config", "db")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "db.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = b.run(ctx, b.python(snapshotSQLite), &boundedSnapshot{dst: f, left: limit})
	// The fixed snapshot exits 3, having written nothing, for a database
	// over its size limit (an *ssh.ExitError over SSH). An expired deadline
	// keeps its error chain instead, so the attempt reads as a timeout.
	var exit interface{ ExitStatus() int }
	if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitStatus() == 3 {
		return errors.Join(errCaptureRemoteSize, f.Close())
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("%w: %w", errCaptureDatabase, err)
	}
	if err := backup.VerifyManagedSQLite(ctx, path); err != nil {
		return fmt.Errorf("%w: %w", errCaptureDatabase, err)
	}
	// The rest of the stack makes the archive a full recovery bundle that an
	// enrolled recovery worker can restore and sign a receipt for.
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return b.captureStackFiles(ctx, stage, limit-info.Size())
}

func (b *remoteSource) captureStackFiles(ctx context.Context, stage string, budget int64) error {
	if budget <= 0 {
		return fmt.Errorf("%w: the database leaves no room for the stack files", errCaptureSize)
	}
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := b.run(ctx, b.stackFilesCommand(), w)
		_ = w.CloseWithError(err)
		done <- err
	}()
	extractErr := backup.ExtractStackFiles(ctx, r, stage, budget, 999)
	_ = r.CloseWithError(extractErr)
	if runErr := <-done; extractErr == nil && runErr != nil {
		return errors.Join(backup.ErrStackFiles, runErr)
	}
	return extractErr
}
