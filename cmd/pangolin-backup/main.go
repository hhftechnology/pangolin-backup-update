package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/controller"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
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

func run(ctx context.Context) (result error) {
	origin := env("PABU_PUBLIC_ORIGIN", "")
	addr, err := controllerListen(env("PABU_LISTEN", "127.0.0.1:8080"), origin, env("PABU_ALLOW_PRIVATE_BIND", "") == "1")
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
	token, err := readCredential(env("PABU_OPERATOR_TOKEN_FILE", "/run/secrets/operator_token"))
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
	db, err := state.Open(env("PABU_STATE_PATH", "/data/controller.sqlite"))
	if err != nil {
		return fmt.Errorf("open controller state: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close SQLite state"))
		}
	}()
	autoQuarantine := env("PABU_ARCHIVE_AUTO_QUARANTINE", "")
	if autoQuarantine != "" && autoQuarantine != "1" {
		return errors.New("PABU_ARCHIVE_AUTO_QUARANTINE must be empty or 1")
	}
	schedule, err := controller.NewBackupSchedule(controller.BackupScheduleOptions{
		AutoQuarantine:   autoQuarantine == "1",
		ReplicaDirectory: env("PABU_ARCHIVE_SECONDARY_DIRECTORY", ""),
		ReplicaMarker:    env("PABU_ARCHIVE_SECONDARY_MARKER", ""),
		AllowPause:       env("PABU_BACKUP_ALLOW_OPERATOR_PAUSE", "") == "1",
		AllowEdit:        env("PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE", "") == "1",
		LegacyDailyUTC:   env("PABU_BACKUP_DAILY_UTC", ""),
		Time:             env("PABU_BACKUP_TIME", ""),
		Timezone:         env("PABU_BACKUP_TIMEZONE", ""),
		Weekday:          env("PABU_BACKUP_WEEKDAY", ""),
		Weekdays:         env("PABU_BACKUP_WEEKDAYS", ""),
	})
	if err != nil {
		return err
	}
	automatic, err := controller.NewAutomaticUpdate(env("PABU_AUTO_UPDATE_INSTALLED_VERSION", ""), db)
	if err != nil {
		return err
	}
	setup, stopSetup := context.WithTimeout(ctx, 2*time.Second)
	webhook, webhookErr := notices.Configure(setup, env("PABU_NOTIFICATION_HTTPS_URL", ""), env("PABU_NOTIFICATION_PUBLIC_IPV4", ""), db)
	stopSetup()
	if webhookErr != nil {
		return webhookErr
	}
	handler, err := controller.WithSettings(root.FS(), controller.Overview{
		Version: version, Project: project, BackupDirectory: directory,
		ProjectLocked: projectLocked, BackupDirectoryLocked: backupDirectoryLocked,
	}, token, origin, db, controller.InventoryOptions{
		BackupSchedule:     schedule,
		NotificationStatus: webhook.Status,
		AutomaticUpdate:    automatic,
		UpdateSnapshotPath: env("PABU_UPDATE_SNAPSHOT", ""),
		StageArchive: controller.StageArchiveOptions{
			ID: env("PABU_ARCHIVE_STAGE_ID", ""), StageDirectory: env("PABU_ARCHIVE_STAGE_DIRECTORY", ""),
			SQLiteSourceDirectory: env("PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY", ""),
			StackStageDirectory:   env("PABU_ARCHIVE_STACK_STAGE_DIRECTORY", ""),
			RetentionScopeID:      env("PABU_ARCHIVE_RETENTION_SCOPE", ""), RetentionKeep: env("PABU_ARCHIVE_KEEP_RECENT", ""),
			RecoveryVerifier:     env("PABU_ARCHIVE_RECOVERY_VERIFIER", ""),
			RecoveryProfile:      env("PABU_ARCHIVE_RECOVERY_PROFILE", ""),
			RescueMailbox:        env("PABU_ARCHIVE_RESCUE_MAILBOX", ""),
			RetentionQuarantine:  env("PABU_ARCHIVE_RETENTION_QUARANTINE", ""),
			AllowEncryptedExport: env("PABU_ARCHIVE_ALLOW_ENCRYPTED_EXPORT", ""),
			VaultDirectory:       env("PABU_ARCHIVE_VAULT_DIRECTORY", ""), Recipient: env("PABU_ARCHIVE_PUBLIC_RECIPIENT", ""),
		},
		DNSReadEnrollmentsJSON: env("PABU_DNS_READ_ENROLLMENTS", ""),
		DNSSecretDirectory:     env("PABU_DNS_SECRET_DIR", "/run/secrets"),
		EnrollmentsJSON:        env("PABU_SSH_ENROLLMENTS", ""),
		SSHSecretDirectory:     env("PABU_SSH_SECRET_DIR", ""),
	})
	if err != nil {
		return fmt.Errorf("web controller: %w", err)
	}
	server := &http.Server{
		Addr:              addr.String(),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listener, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if schedule != nil {
		scheduleCtx, cancelSchedule := context.WithCancel(ctx)
		scheduleDone := make(chan struct{})
		go func() {
			defer close(scheduleDone)
			schedule.Run(scheduleCtx)
		}()
		defer func() {
			cancelSchedule()
			<-scheduleDone
		}()
	}
	slog.Info("controller listening", "address", listener.Addr().String(), "origin_configured", origin != "", "version", version)
	exit := make(chan error, 1)
	go func() { exit <- server.Serve(listener) }()
	if webhook != nil {
		notifyCtx, cancelNotify := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); webhook.Run(notifyCtx) }()
		defer func() { cancelNotify(); <-done }()
	}
	if automatic != nil {
		updateCtx, cancelUpdate := context.WithCancel(ctx)
		updateDone := make(chan struct{})
		go func() {
			defer close(updateDone)
			automatic.Run(updateCtx)
		}()
		defer func() {
			cancelUpdate()
			<-updateDone
		}()
	}
	select {
	case err := <-exit:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := func() error { return run(ctx) }
	if len(os.Args) > 1 {
		start = func() error { return command(ctx, os.Args[1:], os.Stdout) }
	}
	if err := start(); err != nil {
		slog.Error("cannot run Pangolin Backup", "error", err)
		os.Exit(1)
	}
}
