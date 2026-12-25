package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/controller"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

var version = "dev"

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func readCredential(name string) (string, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("PABU_OPERATOR_TOKEN_FILE must reference a regular file, not a link")
	}
	if info.Mode().Perm()&0037 != 0 {
		return "", errors.New("PABU_OPERATOR_TOKEN_FILE must not grant access to others or group write or execute permissions")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", errors.New("could not open the operator credential file")
	}
	opened, statErr := f.Stat()
	current, pathErr := os.Lstat(name)
	if statErr != nil || pathErr != nil || !opened.Mode().IsRegular() || opened.Mode().Perm()&0037 != 0 ||
		!current.Mode().IsRegular() || current.Mode().Perm()&0037 != 0 ||
		!os.SameFile(info, opened) || !os.SameFile(current, opened) {
		return "", errors.Join(errors.New("operator credential file changed while opening"), f.Close())
	}
	const maxBytes = 258 // 256-byte token plus one optional CRLF.
	value, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return "", errors.New("could not read the operator credential file")
	}
	defer clear(value)
	if len(value) > maxBytes {
		return "", errors.New("operator credential file exceeds its size limit")
	}
	token := string(value)
	if strings.HasSuffix(token, "\n") {
		token = strings.TrimSuffix(strings.TrimSuffix(token, "\n"), "\r")
	}
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, "\r\n\x00") {
		return "", errors.New("operator credential must be a single line of 32 to 256 bytes")
	}
	return token, nil
}

// Only a fresh Compose installation can bootstrap an operator credential.
// Never replace a missing password for an existing controller.
func bootstrapOperator(path, statePath string) error {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return err
	}
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		return errors.New("operator credential missing for existing state, restore the original credential")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, rand.Text()+rand.Text())
	return errors.Join(err, f.Sync(), f.Close())
}

func controllerListen(listen, origin string, privateBind bool) (*net.TCPAddr, error) {
	addr, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil || addr.Port == 0 {
		return nil, errors.New("PABU_LISTEN must specify a TCP address with a nonzero port")
	}
	if origin != "" && !controller.ValidOrigin(origin) {
		return nil, errors.New("PABU_PUBLIC_ORIGIN must be the exact HTTPS origin or a loopback HTTP origin")
	}
	if !addr.IP.IsLoopback() && (!privateBind || origin == "") {
		return nil, errors.New("non-loopback PABU_LISTEN requires PABU_ALLOW_PRIVATE_BIND=1 and PABU_PUBLIC_ORIGIN; use only a private bridge or trusted TLS ingress")
	}
	return addr, nil
}

var knownEnvVars = map[string]bool{
	"PABU_LISTEN":                          true,
	"PABU_ALLOW_PRIVATE_BIND":              true,
	"PABU_PUBLIC_ORIGIN":                   true,
	"PABU_PROJECT":                         true,
	"PABU_BACKUP_DIRECTORY":                true,
	"PABU_OPERATOR_TOKEN_FILE":             true,
	"PABU_GENERATE_OPERATOR_TOKEN":         true,
	"PABU_UI_DIRECTORY":                    true,
	"PABU_STATE_PATH":                      true,
	"PABU_READ_ONLY":                       true,
	"PABU_TRUSTED_PROXIES":                 true,
	"PABU_AUDIT_RETENTION":                 true,
	"PABU_ARCHIVE_STAGE_ID":                true,
	"PABU_ARCHIVE_STAGE_DIRECTORY":         true,
	"PABU_ARCHIVE_VAULT_DIRECTORY":         true,
	"PABU_ARCHIVE_PUBLIC_RECIPIENT":        true,
	"PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY": true,
	"PABU_ARCHIVE_STACK_STAGE_DIRECTORY":   true,
	"PABU_ARCHIVE_STACK_STAGE_MAX_AGE":     true,
	"PABU_ARCHIVE_RETENTION_SCOPE":         true,
	"PABU_ARCHIVE_RETIRED_SCOPES":          true,
	"PABU_ARCHIVE_KEEP_RECENT":             true,
	"PABU_ARCHIVE_RECOVERY_VERIFIER":       true,
	"PABU_ARCHIVE_RECOVERY_PROFILE":        true,
	"PABU_ARCHIVE_RESCUE_MAILBOX":          true,
	"PABU_ARCHIVE_RETENTION_QUARANTINE":    true,
	"PABU_ARCHIVE_ALLOW_ENCRYPTED_EXPORT":  true,
	"PABU_ALLOW_QUARANTINE_DELETE":         true,
	"PABU_ARCHIVE_AUTO_QUARANTINE":         true,
	"PABU_ARCHIVE_SECONDARY_DIRECTORY":     true,
	"PABU_ARCHIVE_SECONDARY_MARKER":        true,
	"PABU_ARCHIVE_LEDGER_EXPORT":           true,
	"PABU_MAX_ARCHIVE_MB":                  true,
	"PABU_CAPTURE_TIMEOUT":                 true,
	"PABU_BACKUP_ALLOW_OPERATOR_PAUSE":     true,
	"PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE":  true,
	"PABU_BACKUP_DAILY_UTC":                true,
	"PABU_BACKUP_TIME":                     true,
	"PABU_BACKUP_TIMEZONE":                 true,
	"PABU_BACKUP_WEEKDAY":                  true,
	"PABU_BACKUP_WEEKDAYS":                 true,
	"PABU_BACKUP_MAX_RETRIES":              true,
	"PABU_BACKUP_CATCHUP":                  true,
	"PABU_BACKUP_FRESHNESS_HOURS":          true,
	"PABU_AUTO_UPDATE_INSTALLED_VERSION":   true,
	"PABU_UPDATE_SNAPSHOT":                 true,
	"PABU_MOVE_CHECKS":                     true,
	"PABU_MOVE_MODES":                      true,
	"PABU_NOTIFICATION_HTTPS_URL":          true,
	"PABU_NOTIFICATION_HTTPS_URL_FILE":     true,
	"PABU_NOTIFICATION_PUBLIC_IPV4":        true,
	"PABU_NOTIFICATION_PINNED_IP":          true,
	"PABU_NOTIFICATION_ALLOW_DNS":          true,
	"PABU_NOTIFICATION_SECRET_FILE":        true,
	"PABU_NOTIFICATION_PRESET":             true,
	"PABU_EGRESS_PROXY":                    true,
	"PABU_DNS_READ_ENROLLMENTS":            true,
	"PABU_DNS_SECRET_DIR":                  true,
	"PABU_SSH_ENROLLMENTS":                 true,
	"PABU_SSH_SECRET_DIR":                  true,
}

func warnUnknownEnvVars() {
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if ok && strings.HasPrefix(name, "PABU_") && !knownEnvVars[name] {
			slog.Warn("unrecognized controller environment variable ignored", "name", name)
		}
	}
}

func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for _, item := range strings.Split(raw, ",") {
		part := strings.TrimSpace(item)
		if part == "" {
			continue
		}
		if strings.Contains(part, "/") {
			p, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("invalid PABU_TRUSTED_PROXIES entry %q", part)
			}
			out = append(out, p)
			continue
		}
		addr, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("invalid PABU_TRUSTED_PROXIES address %q", part)
		}
		out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return out, nil
}

func parseOptionalIntEnv(name string, fallback int) (int, error) {
	raw := env(name, "")
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || strconv.Itoa(n) != raw {
		return 0, fmt.Errorf("%s must be a whole integer", name)
	}
	return n, nil
}

func run(ctx context.Context) (result error) {
	warnUnknownEnvVars()
	origin := env("PABU_PUBLIC_ORIGIN", "")
	addr, err := controllerListen(env("PABU_LISTEN", "127.0.0.1:8080"), origin, env("PABU_ALLOW_PRIVATE_BIND", "") == "1")
	if err != nil {
		return err
	}
	trustedProxies, err := parseTrustedProxies(env("PABU_TRUSTED_PROXIES", ""))
	if err != nil {
		return err
	}

	project := env("PABU_PROJECT", "pangolin")
	_, projectLocked := os.LookupEnv("PABU_PROJECT")
	if !controller.ValidProject(project) {
		return errors.New("PABU_PROJECT must be a valid lowercase Compose project name")
	}
	directory := env("PABU_BACKUP_DIRECTORY", "/data/backups")
	_, backupDirectoryLocked := os.LookupEnv("PABU_BACKUP_DIRECTORY")
	if !controller.ValidBackupDirectory(directory) {
		return errors.New("PABU_BACKUP_DIRECTORY must be a normalized absolute subdirectory")
	}
	statePath := env("PABU_STATE_PATH", "/data/controller.sqlite")
	tokenPath := env("PABU_OPERATOR_TOKEN_FILE", "/run/secrets/operator_token")
	if env("PABU_GENERATE_OPERATOR_TOKEN", "") == "1" {
		if tokenPath != "/data/operator_token" || statePath != "/data/controller.sqlite" {
			return errors.New("generated credentials require the standard Compose data paths")
		}
		if err := bootstrapOperator(tokenPath, statePath); err != nil {
			return err
		}
	}
	token, err := readCredential(tokenPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(env("PABU_UI_DIRECTORY", "/app/ui"))
	if err != nil {
		return errors.New("could not open the UI build directory")
	}
	defer func() {
		if err := root.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close UI directory"))
		}
	}()
	db, err := state.Open(statePath)
	if err != nil {
		return fmt.Errorf("open controller state: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close SQLite state"))
		}
	}()
	if auditRetention, err := parseOptionalIntEnv("PABU_AUDIT_RETENTION", 0); err != nil {
		return err
	} else if auditRetention > 0 {
		if err := db.SetAuditRetention(auditRetention); err != nil {
			return err
		}
	}
	// Startup janitor (B-8): mark abandoned 'reserved' runs as unconfirmed/interrupted
	// and remove orphaned '.pabu-capture-*' stage scratch directories.
	if swept, sweepErr := db.SweepInterruptedArchives(ctx, time.Now()); sweepErr != nil {
		slog.Warn("could not sweep interrupted archive reservations at startup", "error", sweepErr)
	} else if swept > 0 {
		slog.Warn("marked interrupted archive reservations as unconfirmed at startup", "count", swept)
	}
	if stageDir := env("PABU_ARCHIVE_STAGE_DIRECTORY", ""); stageDir != "" {
		_, _ = backup.SweepStageWorkspaces(stageDir)
	}

	autoQuarantine := env("PABU_ARCHIVE_AUTO_QUARANTINE", "")
	if autoQuarantine != "" && autoQuarantine != "1" {
		return errors.New("PABU_ARCHIVE_AUTO_QUARANTINE must be empty or 1")
	}
	maxRetries, err := parseOptionalIntEnv("PABU_BACKUP_MAX_RETRIES", 0)
	if err != nil {
		return err
	}
	freshnessHours, err := parseOptionalIntEnv("PABU_BACKUP_FRESHNESS_HOURS", 0)
	if err != nil {
		return err
	}
	schedule := controller.BackupScheduleOptions{
		AutoQuarantine:   autoQuarantine == "1",
		MaxRetries:       maxRetries,
		CatchUp:          env("PABU_BACKUP_CATCHUP", "") == "1",
		FreshnessHours:   freshnessHours,
		ReplicaDirectory: env("PABU_ARCHIVE_SECONDARY_DIRECTORY", ""),
		ReplicaMarker:    env("PABU_ARCHIVE_SECONDARY_MARKER", ""),
		AllowPause:       env("PABU_BACKUP_ALLOW_OPERATOR_PAUSE", "") == "1",
		AllowEdit:        env("PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE", "") == "1",
		LegacyDailyUTC:   env("PABU_BACKUP_DAILY_UTC", ""),
		Time:             env("PABU_BACKUP_TIME", ""),
		Timezone:         env("PABU_BACKUP_TIMEZONE", ""),
		Weekday:          env("PABU_BACKUP_WEEKDAY", ""),
		Weekdays:         env("PABU_BACKUP_WEEKDAYS", ""),
	}
	pinnedIP := env("PABU_NOTIFICATION_PINNED_IP", "")
	if pinnedIP == "" {
		pinnedIP = env("PABU_NOTIFICATION_PUBLIC_IPV4", "")
	}
	receiver := notices.Options{
		Endpoint:     env("PABU_NOTIFICATION_HTTPS_URL", ""),
		EndpointFile: env("PABU_NOTIFICATION_HTTPS_URL_FILE", ""),
		Address:      pinnedIP,
		SecretFile:   env("PABU_NOTIFICATION_SECRET_FILE", ""),
		Preset:       env("PABU_NOTIFICATION_PRESET", ""),
		AllowDNS:     env("PABU_NOTIFICATION_ALLOW_DNS", "") == "1",
		EgressProxy:  env("PABU_EGRESS_PROXY", ""),
	}
	drafts, draftErr := notices.OpenNotificationDrafts(statePath)
	if draftErr == nil {
		defer func() {
			if err := drafts.Close(); err != nil {
				slog.Warn("could not close notification draft storage")
			}
		}()
	}
	draining := controller.NewDrainGate()
	handler, err := controller.NewManaged(ctx, root.FS(), controller.Overview{
		Version: version, Project: project, BackupDirectory: directory,
		ProjectLocked: projectLocked, BackupDirectoryLocked: backupDirectoryLocked,
	}, token, origin, db, controller.ManagedOptions{LoopbackBridge: env("PABU_ALLOW_PRIVATE_BIND", "") == "1", Schedule: schedule, Version: env("PABU_AUTO_UPDATE_INSTALLED_VERSION", ""), StatePath: statePath, Receiver: receiver, Inventory: controller.InventoryOptions{
		NotificationDrafts:            drafts,
		UpdateSnapshotPath:            env("PABU_UPDATE_SNAPSHOT", ""),
		MoveChecksJSON:                env("PABU_MOVE_CHECKS", ""),
		ReadOnly:                      env("PABU_READ_ONLY", "") == "1",
		Draining:                      draining,
		TrustedProxies:                trustedProxies,
		DisableControllerReleaseCheck: env("PABU_CONTROLLER_RELEASE_CHECK", "") == "off",
		StageArchive: controller.StageArchiveOptions{
			ID:                     env("PABU_ARCHIVE_STAGE_ID", ""),
			StageDirectory:         env("PABU_ARCHIVE_STAGE_DIRECTORY", ""),
			SQLiteSourceDirectory:  env("PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY", ""),
			StackStageDirectory:    env("PABU_ARCHIVE_STACK_STAGE_DIRECTORY", ""),
			StackStageMaxAge:       env("PABU_ARCHIVE_STACK_STAGE_MAX_AGE", ""),
			RetentionScopeID:       env("PABU_ARCHIVE_RETENTION_SCOPE", ""),
			RetiredRetentionScopes: env("PABU_ARCHIVE_RETIRED_SCOPES", ""),
			RetentionKeep:          env("PABU_ARCHIVE_KEEP_RECENT", ""),
			RecoveryVerifier:       env("PABU_ARCHIVE_RECOVERY_VERIFIER", ""),
			RecoveryProfile:        env("PABU_ARCHIVE_RECOVERY_PROFILE", ""),
			RescueMailbox:          env("PABU_ARCHIVE_RESCUE_MAILBOX", ""),
			RetentionQuarantine:    env("PABU_ARCHIVE_RETENTION_QUARANTINE", ""),
			AllowEncryptedExport:   env("PABU_ARCHIVE_ALLOW_ENCRYPTED_EXPORT", ""),
			AllowQuarantineDelete:  env("PABU_ALLOW_QUARANTINE_DELETE", ""),
			VaultDirectory:         env("PABU_ARCHIVE_VAULT_DIRECTORY", ""),
			Recipient:              env("PABU_ARCHIVE_PUBLIC_RECIPIENT", ""),
			MaxArchiveMB:           env("PABU_MAX_ARCHIVE_MB", ""),
			CaptureTimeout:         env("PABU_CAPTURE_TIMEOUT", ""),
			LedgerExport:           env("PABU_ARCHIVE_LEDGER_EXPORT", ""),
		},
		DNSReadEnrollmentsJSON: env("PABU_DNS_READ_ENROLLMENTS", ""),
		DNSSecretDirectory:     env("PABU_DNS_SECRET_DIR", "/run/secrets"),
		EnrollmentsJSON:        env("PABU_SSH_ENROLLMENTS", ""),
		SSHSecretDirectory:     env("PABU_SSH_SECRET_DIR", ""),
		MoveModes:              env("PABU_MOVE_MODES", ""),
	}})
	if err != nil {
		return fmt.Errorf("web controller: %w", err)
	}
	defer handler.Close()
	server := &http.Server{
		Addr:              addr.String(),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      40 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listener, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	slog.Info("controller listening", "address", listener.Addr().String(), "origin_configured", origin != "", "version", version)
	exit := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		exit <- err
	}()
	select {
	case err := <-exit:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
		// Flip readiness probe and refuse new mutations while draining HTTP handlers
		// and background workers within the 30s grace window before db.Close() (M-3).
		draining.Store(true)
		if controller.HostOperationRunning() {
			slog.Error("A backup over SSH, Pangolin upgrade or VPS migration is still running. Stopping now leaves it unfinished; check the VPS and the Overview page after the controller starts again")
		}
		deadline, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		shutdownErr := server.Shutdown(deadline)
		cancel()
		serveErr := <-exit
		if err := errors.Join(shutdownErr, serveErr); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	}
}

func healthcheckCommand(args []string, out io.Writer) error {
	listen := env("PABU_LISTEN", "127.0.0.1:8080")
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		port = "8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	target := "http://" + net.JoinHostPort(host, port) + "/healthz"
	if len(args) > 0 && strings.HasPrefix(args[0], "http://") {
		target = args[0]
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(target)
	if err != nil {
		return fmt.Errorf("healthz probe failed: %w", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned HTTP %d", res.StatusCode)
	}
	_, _ = fmt.Fprintln(out, "ok")
	return nil
}

func checkConfigCommand(out io.Writer) error {
	origin := env("PABU_PUBLIC_ORIGIN", "")
	if _, err := controllerListen(env("PABU_LISTEN", "127.0.0.1:8080"), origin, env("PABU_ALLOW_PRIVATE_BIND", "") == "1"); err != nil {
		return err
	}
	if !controller.ValidProject(env("PABU_PROJECT", "pangolin")) {
		return errors.New("PABU_PROJECT must be a valid lowercase Compose project name")
	}
	if !controller.ValidBackupDirectory(env("PABU_BACKUP_DIRECTORY", "/data/backups")) {
		return errors.New("PABU_BACKUP_DIRECTORY must be a normalized absolute subdirectory")
	}
	if _, err := parseTrustedProxies(env("PABU_TRUSTED_PROXIES", "")); err != nil {
		return err
	}
	maxRetries, err := parseOptionalIntEnv("PABU_BACKUP_MAX_RETRIES", 0)
	if err != nil {
		return err
	}
	freshnessHours, err := parseOptionalIntEnv("PABU_BACKUP_FRESHNESS_HOURS", 0)
	if err != nil {
		return err
	}
	if _, err := controller.NewBackupSchedule(controller.BackupScheduleOptions{
		AutoQuarantine:   env("PABU_ARCHIVE_AUTO_QUARANTINE", "") == "1",
		MaxRetries:       maxRetries,
		CatchUp:          env("PABU_BACKUP_CATCHUP", "") == "1",
		FreshnessHours:   freshnessHours,
		ReplicaDirectory: env("PABU_ARCHIVE_SECONDARY_DIRECTORY", ""),
		ReplicaMarker:    env("PABU_ARCHIVE_SECONDARY_MARKER", ""),
		AllowPause:       env("PABU_BACKUP_ALLOW_OPERATOR_PAUSE", "") == "1",
		AllowEdit:        env("PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE", "") == "1",
		LegacyDailyUTC:   env("PABU_BACKUP_DAILY_UTC", ""),
		Time:             env("PABU_BACKUP_TIME", ""),
		Timezone:         env("PABU_BACKUP_TIMEZONE", ""),
		Weekday:          env("PABU_BACKUP_WEEKDAY", ""),
		Weekdays:         env("PABU_BACKUP_WEEKDAYS", ""),
	}); err != nil {
		return err
	}
	if _, err := readCredential(env("PABU_OPERATOR_TOKEN_FILE", "/run/secrets/operator_token")); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "Configuration valid")
	return nil
}

func doctorCommand(ctx context.Context, out io.Writer) error {
	report := struct {
		OK      bool              `json:"ok"`
		Checks  map[string]string `json:"checks"`
		Version string            `json:"version"`
	}{OK: true, Checks: map[string]string{}, Version: version}
	if err := checkConfigCommand(io.Discard); err != nil {
		report.OK = false
		report.Checks["config"] = err.Error()
	} else {
		report.Checks["config"] = "ok"
	}
	if root, err := os.OpenRoot(env("PABU_UI_DIRECTORY", "/app/ui")); err != nil {
		report.OK = false
		report.Checks["ui"] = "missing"
	} else {
		_ = root.Close()
		report.Checks["ui"] = "ok"
	}
	if err := state.InspectOffline(ctx, env("PABU_STATE_PATH", "/data/controller.sqlite")); err != nil {
		report.OK = false
		report.Checks["sqlite"] = err.Error()
	} else {
		report.Checks["sqlite"] = "ok (offline)"
	}
	if mailbox := env("PABU_ARCHIVE_RESCUE_MAILBOX", ""); mailbox != "" {
		profile := env("PABU_ARCHIVE_RECOVERY_PROFILE", "")
		if profile == "" {
			profile = "with-crowdsec"
		}
		hb, fresh, err := rescuestage.ReadHeartbeat(mailbox, time.Now(), 2*time.Minute)
		if err != nil || hb == nil || !fresh || hb.Profile != profile {
			report.OK = false
			report.Checks["rescue_worker"] = "no fresh heartbeat matching the enrolled profile"
		} else {
			report.Checks["rescue_worker"] = "fresh heartbeat matches enrollment"
		}
	}
	if vault := env("PABU_ARCHIVE_VAULT_DIRECTORY", ""); vault != "" {
		if info, err := os.Lstat(vault); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			report.OK = false
			report.Checks["vault"] = "unavailable or non-private"
		} else {
			report.Checks["vault"] = "ok"
		}
	}
	_ = json.NewEncoder(out).Encode(report)
	if !report.OK {
		return errors.New("doctor detected failed checks")
	}
	return nil
}

func main() {
	// The prerequisite check offers the pabu-host helper of this exact release.
	hostcheck.HelperRelease = strings.TrimPrefix(version, "v")
	os.Exit(start(os.Args[1:], os.Stdout))
}

// start runs the controller, or one command when arguments are given, until
// an interrupt or SIGTERM, and returns the process exit code.
func start(args []string, out io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	work := func() error { return run(ctx) }
	if len(args) > 0 {
		work = func() error { return command(ctx, args, out) }
	}
	if err := work(); err != nil {
		slog.Error("cannot run Pangolin Backup", "error", err)
		return 1
	}
	return 0
}
