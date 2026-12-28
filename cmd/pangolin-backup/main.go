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
	if pending, err := operatorBootstrapPending(path, statePath); !pending {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, rand.Text()+rand.Text())
	return errors.Join(err, f.Sync(), f.Close())
}

// operatorBootstrapPending reports whether startup would generate the
// operator credential: none exists yet and neither does controller state.
// It writes nothing, so check-config can apply the same refusals.
func operatorBootstrapPending(path, statePath string) (bool, error) {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return false, err
	}
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		return false, errors.New("operator credential missing for existing state, restore the original credential")
	}
	return true, nil
}

func controllerListen(listen, origin string, privateBind bool) (*net.TCPAddr, error) {
	addr, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil || addr.Port == 0 {
		return nil, errors.New("PABU_LISTEN must specify a TCP address with a nonzero port")
	}
	if origin != "" && !controller.ValidOrigin(origin) {
		if fixed, ok := controller.BrowserIPv6Origin(origin); ok {
			return nil, fmt.Errorf("PABU_PUBLIC_ORIGIN must write the IPv6 address as browsers send it: use %s", fixed)
		}
		return nil, errors.New(controller.OriginRuleMessage)
	}
	if !addr.IP.IsLoopback() && (!privateBind || origin == "") {
		return nil, errors.New("non-loopback PABU_LISTEN requires PABU_ALLOW_PRIVATE_BIND=1 and PABU_PUBLIC_ORIGIN set to the exact address you open the dashboard at; use only a private bridge or trusted TLS ingress")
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
	"PABU_CONTROLLER_RELEASE_CHECK":        true,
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
	return controller.ParseTrustedProxies(raw)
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
	cfg, err := loadControllerConfig()
	if err != nil {
		return err
	}
	if cfg.generateToken {
		if err := bootstrapOperator(cfg.tokenPath, cfg.statePath); err != nil {
			return err
		}
	}
	token, err := readCredential(cfg.tokenPath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(cfg.uiDirectory)
	if err != nil {
		return errors.New("could not open the UI build directory")
	}
	defer func() {
		if err := root.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close UI directory"))
		}
	}()
	db, err := state.Open(cfg.statePath)
	if err != nil {
		return fmt.Errorf("open controller state: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close SQLite state"))
		}
	}()
	if cfg.auditKeep > 0 {
		if err := db.SetAuditRetention(cfg.auditKeep); err != nil {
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
	if cfg.stageDir != "" {
		_, _ = backup.SweepStageWorkspaces(cfg.stageDir)
	}
	// Check the whole configuration exactly as check-config does, before any
	// worker or listener starts, so a bad setting never serves a controller.
	if err := cfg.validate(token); err != nil {
		return fmt.Errorf("web controller: %w", err)
	}
	drafts, draftErr := notices.OpenNotificationDrafts(cfg.statePath)
	if draftErr == nil {
		defer func() {
			if err := drafts.Close(); err != nil {
				slog.Warn("could not close notification draft storage")
			}
		}()
	}
	draining := controller.NewDrainGate()
	opts := cfg.managed
	opts.Inventory.NotificationDrafts = drafts
	opts.Inventory.Draining = draining
	handler, err := controller.NewManaged(ctx, root.FS(), cfg.defaults, token, cfg.origin, db, opts)
	if err != nil {
		return fmt.Errorf("web controller: %w", err)
	}
	defer handler.Close()
	server := &http.Server{
		Addr:              cfg.addr.String(),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      40 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listener, err := net.ListenTCP("tcp", cfg.addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	slog.Info("controller listening", "address", listener.Addr().String(), "origin_configured", cfg.origin != "", "read_only", opts.Inventory.ReadOnly, "version", version)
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
	cfg, err := loadControllerConfig()
	if err != nil {
		return err
	}
	pending := false
	if cfg.generateToken {
		if pending, err = operatorBootstrapPending(cfg.tokenPath, cfg.statePath); err != nil {
			return err
		}
	}
	// On a first Compose start the controller generates a random
	// credential, so check against a stand-in of the same form and create
	// nothing.
	token := rand.Text() + rand.Text()
	if !pending {
		if token, err = readCredential(cfg.tokenPath); err != nil {
			return err
		}
	}
	if err := cfg.validate(token); err != nil {
		return err
	}
	mode := "writable"
	if cfg.managed.Inventory.ReadOnly {
		mode = "read-only"
	}
	_, _ = fmt.Fprintf(out, "Configuration valid\nMode: %s\n", mode)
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
