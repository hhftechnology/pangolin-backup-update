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
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("PABU_OPERATOR_TOKEN_FILE must reference a regular file readable by the app")
	}
	f, err := os.Open(name)
	if err != nil {
		return "", errors.New("could not open the operator credential file")
	}
	value, readErr := io.ReadAll(io.LimitReader(f, 260))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return "", errors.New("could not read the operator credential file")
	}
	return strings.TrimRight(string(value), "\r\n"), nil
}

func run(ctx context.Context) (result error) {
	listen := env("PABU_LISTEN", ":8080")
	addr, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil || addr.Port == 0 {
		return errors.New("PABU_LISTEN must specify a TCP address with a nonzero port")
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
	handler, err := controller.WithSettings(root.FS(), controller.Overview{
		Version: version, Project: project, BackupDirectory: directory,
		ProjectLocked: projectLocked, BackupDirectoryLocked: backupDirectoryLocked,
	}, token, env("PABU_PUBLIC_ORIGIN", ""), db, controller.InventoryOptions{
		StageArchive: controller.StageArchiveOptions{
			ID: env("PABU_ARCHIVE_STAGE_ID", ""), StageDirectory: env("PABU_ARCHIVE_STAGE_DIRECTORY", ""),
			VaultDirectory: env("PABU_ARCHIVE_VAULT_DIRECTORY", ""), Recipient: env("PABU_ARCHIVE_PUBLIC_RECIPIENT", ""),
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
	exit := make(chan error, 1)
	go func() { exit <- server.Serve(listener) }()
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
