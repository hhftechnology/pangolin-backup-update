package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/controller"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// controllerConfig is the typed controller configuration. The controller and
// check-config both build it with loadControllerConfig and check it with
// validate, so check-config accepts exactly what the controller accepts.
type controllerConfig struct {
	addr          *net.TCPAddr
	origin        string
	privateBind   bool
	generateToken bool
	tokenPath     string
	statePath     string
	uiDirectory   string
	stageDir      string
	auditKeep     int
	defaults      controller.Overview
	managed       controller.ManagedOptions
}

// envFlag reads an on/off switch. Unset, empty and 0 mean off; 1 means on.
// Anything else is refused, so a mistyped safety switch such as
// PABU_READ_ONLY=true stops the controller instead of quietly meaning off.
func envFlag(name string) (bool, error) {
	switch value := env(name, ""); value {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 1 (on), 0 or unset (off)", name)
	}
}

func loadControllerConfig() (controllerConfig, error) {
	var c controllerConfig
	flags := map[string]*bool{}
	for _, name := range []string{
		"PABU_ALLOW_PRIVATE_BIND", "PABU_GENERATE_OPERATOR_TOKEN", "PABU_READ_ONLY",
		"PABU_BACKUP_CATCHUP", "PABU_BACKUP_ALLOW_OPERATOR_PAUSE", "PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE",
		"PABU_NOTIFICATION_ALLOW_DNS",
	} {
		on, err := envFlag(name)
		if err != nil {
			return c, err
		}
		flags[name] = &on
	}
	releaseCheck := env("PABU_CONTROLLER_RELEASE_CHECK", "")
	if releaseCheck != "" && releaseCheck != "on" && releaseCheck != "off" {
		return c, errors.New("PABU_CONTROLLER_RELEASE_CHECK must be on, off or unset")
	}
	autoQuarantine := env("PABU_ARCHIVE_AUTO_QUARANTINE", "")
	if autoQuarantine != "" && autoQuarantine != "1" {
		return c, errors.New("PABU_ARCHIVE_AUTO_QUARANTINE must be empty or 1")
	}

	c.origin = env("PABU_PUBLIC_ORIGIN", "")
	c.privateBind = *flags["PABU_ALLOW_PRIVATE_BIND"]
	addr, err := controllerListen(env("PABU_LISTEN", "127.0.0.1:8080"), c.origin, c.privateBind)
	if err != nil {
		return c, err
	}
	c.addr = addr
	trustedProxies, err := parseTrustedProxies(env("PABU_TRUSTED_PROXIES", ""))
	if err != nil {
		return c, err
	}
	project := env("PABU_PROJECT", "pangolin")
	_, projectLocked := os.LookupEnv("PABU_PROJECT")
	if !controller.ValidProject(project) {
		return c, errors.New("PABU_PROJECT must be a valid lowercase Compose project name")
	}
	directory := env("PABU_BACKUP_DIRECTORY", "/data/backups")
	_, directoryLocked := os.LookupEnv("PABU_BACKUP_DIRECTORY")
	if !controller.ValidBackupDirectory(directory) {
		return c, errors.New("PABU_BACKUP_DIRECTORY must be a normalized absolute subdirectory")
	}
	c.defaults = controller.Overview{
		Version: version, Project: project, BackupDirectory: directory,
		ProjectLocked: projectLocked, BackupDirectoryLocked: directoryLocked,
	}
	c.statePath = env("PABU_STATE_PATH", "/data/controller.sqlite")
	c.tokenPath = env("PABU_OPERATOR_TOKEN_FILE", "/run/secrets/operator_token")
	c.generateToken = *flags["PABU_GENERATE_OPERATOR_TOKEN"]
	if c.generateToken && (c.tokenPath != "/data/operator_token" || c.statePath != "/data/controller.sqlite") {
		return c, errors.New("generated credentials require the standard Compose data paths")
	}
	c.uiDirectory = env("PABU_UI_DIRECTORY", "/app/ui")
	c.stageDir = env("PABU_ARCHIVE_STAGE_DIRECTORY", "")
	if c.auditKeep, err = parseOptionalIntEnv("PABU_AUDIT_RETENTION", 0); err != nil {
		return c, err
	}
	maxRetries, err := parseOptionalIntEnv("PABU_BACKUP_MAX_RETRIES", 0)
	if err != nil {
		return c, err
	}
	freshnessHours, err := parseOptionalIntEnv("PABU_BACKUP_FRESHNESS_HOURS", 0)
	if err != nil {
		return c, err
	}
	pinnedIP := env("PABU_NOTIFICATION_PINNED_IP", "")
	if pinnedIP == "" {
		pinnedIP = env("PABU_NOTIFICATION_PUBLIC_IPV4", "")
	}
	c.managed = controller.ManagedOptions{
		LoopbackBridge: c.privateBind,
		Version:        env("PABU_AUTO_UPDATE_INSTALLED_VERSION", ""),
		StatePath:      c.statePath,
		Schedule: controller.BackupScheduleOptions{
			AutoQuarantine:   autoQuarantine == "1",
			MaxRetries:       maxRetries,
			CatchUp:          *flags["PABU_BACKUP_CATCHUP"],
			FreshnessHours:   freshnessHours,
			ReplicaDirectory: env("PABU_ARCHIVE_SECONDARY_DIRECTORY", ""),
			ReplicaMarker:    env("PABU_ARCHIVE_SECONDARY_MARKER", ""),
			AllowPause:       *flags["PABU_BACKUP_ALLOW_OPERATOR_PAUSE"],
			AllowEdit:        *flags["PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE"],
			LegacyDailyUTC:   env("PABU_BACKUP_DAILY_UTC", ""),
			Time:             env("PABU_BACKUP_TIME", ""),
			Timezone:         env("PABU_BACKUP_TIMEZONE", ""),
			Weekday:          env("PABU_BACKUP_WEEKDAY", ""),
			Weekdays:         env("PABU_BACKUP_WEEKDAYS", ""),
		},
		Receiver: notices.Options{
			Endpoint:     env("PABU_NOTIFICATION_HTTPS_URL", ""),
			EndpointFile: env("PABU_NOTIFICATION_HTTPS_URL_FILE", ""),
			Address:      pinnedIP,
			SecretFile:   env("PABU_NOTIFICATION_SECRET_FILE", ""),
			Preset:       env("PABU_NOTIFICATION_PRESET", ""),
			AllowDNS:     *flags["PABU_NOTIFICATION_ALLOW_DNS"],
			EgressProxy:  env("PABU_EGRESS_PROXY", ""),
		},
		Inventory: controller.InventoryOptions{
			UpdateSnapshotPath:            env("PABU_UPDATE_SNAPSHOT", ""),
			MoveChecksJSON:                env("PABU_MOVE_CHECKS", ""),
			ReadOnly:                      *flags["PABU_READ_ONLY"],
			TrustedProxies:                trustedProxies,
			DisableControllerReleaseCheck: releaseCheck == "off",
			StageArchive: controller.StageArchiveOptions{
				ID:                     env("PABU_ARCHIVE_STAGE_ID", ""),
				StageDirectory:         c.stageDir,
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
		},
	}
	return c, nil
}

// validate runs every check the controller makes on its environment at
// startup, against a throwaway state store, without starting any worker.
// It opens the configured UI build read-only, as startup serves it.
func (c controllerConfig) validate(token string) (result error) {
	if c.auditKeep > 0 {
		if err := state.CheckAuditRetention(c.auditKeep); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(c.uiDirectory)
	if err != nil {
		return errors.New("could not open the UI build directory")
	}
	defer func() {
		if err := root.Close(); err != nil {
			result = errors.Join(result, errors.New("could not close UI directory"))
		}
	}()
	return controller.ValidateManagedOptions(root.FS(), c.defaults, token, c.origin, c.managed)
}

// httpsOriginWithoutProxyWarning covers issue 73. The controller listens on
// plain HTTP, so an HTTPS origin means a TLS proxy sits in front. Unless the
// controller trusts that proxy, sign-in works through it but host checks,
// notification setup and managed updates are refused, which is easy to
// miss until the first Check prerequisites.
func httpsOriginWithoutProxyWarning(origin string, trustedProxies int) string {
	if trustedProxies > 0 || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(origin)), "https://") {
		return ""
	}
	return "PABU_PUBLIC_ORIGIN is HTTPS but PABU_TRUSTED_PROXIES is empty: sign-in works through the HTTPS proxy, but host checks, notification setup and managed updates will be refused. Set PABU_TRUSTED_PROXIES to the proxy's address as the controller sees it, usually the Compose network gateway (see the README)."
}
