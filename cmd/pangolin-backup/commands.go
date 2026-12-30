package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/controller"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueboot"
	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func command(ctx context.Context, args []string, out io.Writer) error {
	const usage = "expected archive, stage-pangolin-sqlite, host-preflight, check-host, verify-staged-https, verify-route-parity, probe-staged-pangolin, boot-rescue, check-upstream, service-inventory, discover-updates, plan-update, recheck-update, rehearse-sqlite-update, prepare-https-rescue, rehearse-https-rescue, stage-enrolled-rescue, serve-enrolled-rescue, verify-enrolled-rescue, operator-token, healthcheck, check-config, or doctor"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "operator-token":
		info, err := os.Stdout.Stat()
		if len(args) != 1 || env("PABU_GENERATE_OPERATOR_TOKEN", "") != "1" || env("PABU_OPERATOR_TOKEN_FILE", "") != "/data/operator_token" || err != nil || info.Mode()&os.ModeCharDevice == 0 || out != os.Stdout {
			return errors.New("use docker compose exec controller /pangolin-backup operator-token in a private interactive terminal on a generated-token installation")
		}
		token, err := readCredential("/data/operator_token")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, token)
		return err
	case "healthcheck":
		return healthcheckCommand(args[1:], out)
	case "check-config":
		return checkConfigCommand(out)
	case "doctor":
		return doctorCommand(ctx, out)
	case "archive":
		return archiveCommand(ctx, args[1:], out)
	case "stage-pangolin-sqlite":
		return stagePangolinSQLite(ctx, args[1:], out)
	case "check-host":
		return checkHost(ctx, args[1:], out)
	case "host-preflight":
		return hostPreflight(ctx, args[1:], out)
	case "verify-route-parity":
		return verifyRouteParity(ctx, args[1:], out)
	case "verify-staged-https":
		return verifyStagedHTTPS(ctx, args[1:], out)
	case "probe-staged-pangolin":
		return probeStagedPangolin(ctx, args[1:], out)
	case "boot-rescue":
		return bootRescue(ctx, args[1:], out)
	case "service-inventory":
		return serviceInventory(ctx, args[1:], out)
	case "discover-updates":
		return discoverUpdates(ctx, args[1:], out, observeUpdateServices, upstream.CheckServices)
	case "plan-update":
		return planUpdate(ctx, args[1:], out)
	case "recheck-update":
		return recheckUpdate(ctx, args[1:], out, serviceinventory.RunLocal, serviceinventory.ResolveLocalTargets)
	case "rehearse-sqlite-update":
		return rehearseSQLiteUpdate(ctx, args[1:], out, rescueboot.ObserveSQLiteUpdate, rescueboot.RehearseSQLiteUpdate)
	case "verify-enrolled-rescue":
		return verifyEnrolledRescue(ctx, args[1:], out)
	case "serve-enrolled-rescue":
		return serveEnrolledRescue(ctx, args[1:])
	case "stage-enrolled-rescue":
		return runEnrolledRescue(ctx, args[1:], out)
	case "prepare-https-rescue":
		return httpsRescueCommand(ctx, args[1:], out, false)
	case "rehearse-https-rescue":
		return httpsRescueCommand(ctx, args[1:], out, true)
	case "check-upstream":
		return checkUpstream(ctx, args[1:], out, upstream.Check)
	default:
		return errors.New(usage)
	}
}

func checkUpstream(ctx context.Context, args []string, out io.Writer, check func(context.Context, string) (upstream.Report, error)) error {
	f := flagsFor("check-upstream")
	installed := f.String("installed", "", "exact installed Pangolin version")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *installed == "" {
		return errors.New("use check-upstream --installed X.Y.Z")
	}
	report, err := check(ctx, *installed)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

func flagsFor(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func stagePangolinSQLite(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("stage-pangolin-sqlite")
	root := f.String("compose-dir", "", "trusted Pangolin Compose directory for a confirmed SQLite deployment")
	dest := f.String("new-stage", "", "new private staging tree; must not exist")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *root == "" || *dest == "" {
		return errors.New("use stage-pangolin-sqlite --compose-dir DIR --new-stage NEWDIR")
	}
	if err := backup.StagePangolinSQLite(ctx, *root, *dest); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "Consistent Pangolin SQLite snapshot staged; this is not a full stack backup")
	return err
}

func verifyStagedHTTPS(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("verify-staged-https")
	hostname := f.String("hostname", "", "unchanged service hostname")
	address := f.String("address", "", "literal staged IPv4 endpoint with TCP port")
	path := f.String("path", "", "path to the known read-only marker")
	digest := f.String("sha256", "", "expected SHA-256 of the exact response body")
	caFile := f.String("ca-file", "", "optional trusted lab CA PEM; replaces system roots for this check")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return errors.New("use verify-staged-https --hostname NAME --address IP:PORT --path PATH --sha256 DIGEST")
	}
	addr, err := netip.ParseAddrPort(*address)
	if err != nil {
		return errors.New("staged address must be a literal IPv4 endpoint with a TCP port")
	}
	roots, err := stagedRoots(*caFile)
	if err != nil {
		return err
	}
	if err := migration.VerifyStagedHTTPS(ctx, migration.StagedHTTPSCheck{
		Hostname: *hostname, Endpoint: addr, Path: *path, SHA256: *digest, Roots: roots,
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Staged HTTPS certificate and marker verified; no DNS change or cutover approval")
	return err
}

func stagedRoots(caFile string) (*x509.CertPool, error) {
	if caFile == "" {
		return nil, nil
	}
	pem, err := readBounded(caFile, false, 64<<10)
	if err != nil {
		return nil, errors.New("could not read the trusted lab CA file")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("trusted lab CA file contains no usable certificate")
	}
	return roots, nil
}

func probeStagedPangolin(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("probe-staged-pangolin")
	hostname := f.String("hostname", "", "unchanged Pangolin hostname")
	address := f.String("address", "", "literal staged IPv4 endpoint with TCP port")
	caFile := f.String("ca-file", "", "optional trusted lab CA PEM; replaces system roots for this check")
	if err := f.Parse(args); err != nil || f.NArg() != 0 {
		return errors.New("use probe-staged-pangolin --hostname NAME --address IP:PORT [--ca-file CA]")
	}
	addr, err := netip.ParseAddrPort(*address)
	if err != nil {
		return errors.New("staged address must be a literal IPv4 endpoint with a TCP port")
	}
	roots, err := stagedRoots(*caFile)
	if err != nil {
		return err
	}
	if err := migration.ProbeStagedPangolin(ctx, *hostname, addr, roots); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Pangolin is healthy over trusted staged HTTPS and reports setup complete. Login and routes were not checked.")
	return err
}

func bootRescue(ctx context.Context, args []string, out io.Writer) (resultErr error) {
	f := flagsFor("boot-rescue")
	run := f.Bool("isolated-local-docker", false, "permit a temporary no-network container on a disposable local Linux Docker engine")
	path := f.String("archive", "", "encrypted Pangolin recovery bundle")
	identityFile := f.String("identity-file", "", "private recovery identity file")
	digest := f.String("expected-sha256", "", "trusted ciphertext SHA-256")
	account := f.String("account-sha256", "", "SHA-256 of a preexisting account ID from an independent record")
	source := f.String("source-version", "", "exact supported version of the source before recovery")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || !*run || *source != "1.28.3" || *path == "" || *identityFile == "" || *digest == "" || *account == "" {
		return errors.New("use boot-rescue --isolated-local-docker --source-version 1.28.3 --archive FILE --identity-file FILE --expected-sha256 DIGEST --account-sha256 DIGEST")
	}
	key, err := readAgeKey(*identityFile, true)
	if err != nil {
		return err
	}
	input, err := openRegular(*path, false)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, input.Close()) }()
	result, err := rescueboot.Run(ctx, cancelReader{ctx, input}, key, *digest, *account)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func archiveCommand(ctx context.Context, args []string, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("expected archive create, verify, restore, check-stack, or prepare-rescue")
	}
	limits := backup.DefaultLimits()
	switch args[0] {
	case "create":
		f := flagsFor("archive create")
		directory := f.String("staged", "", "already consistent private staging directory")
		recipientFile := f.String("recipient-file", "", "age ML-KEM-768 + X25519 public recipient file")
		output := f.String("output", "", "new encrypted archive outside staging")
		if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || *directory == "" || *recipientFile == "" || *output == "" {
			return errors.New("use archive create --staged DIR --recipient-file FILE --output ARCHIVE")
		}
		key, err := readAgeKey(*recipientFile, false)
		if err != nil {
			return err
		}
		if err := backup.PublishEncrypted(ctx, *directory, *output, limits, key); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "Encrypted archive created")
		return err
	case "check-stack":
		return checkStack(args[1:], out)
	case "verify", "restore", "prepare-rescue":
		f := flagsFor("archive " + args[0])
		input := f.String("archive", "", "encrypted backup file")
		expected := f.String("expected-sha256", "", "trusted lowercase SHA-256 of the encrypted backup")
		identityFile := f.String("identity-file", "", "private age ML-KEM-768 + X25519 recovery identity file")
		var destination *string
		if args[0] != "verify" {
			destination = f.String("destination", "", "new directory; must not already exist")
		}
		var dryRun, jsonReport bool
		if args[0] == "prepare-rescue" {
			f.BoolVar(&jsonReport, "json", false, "emit a path-free report after successful preparation")
			f.BoolVar(&dryRun, "dry-run", false, "check the bundle using private local scratch without preparing the destination")
		}
		if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || *input == "" || *identityFile == "" || (destination != nil && *destination == "") {
			return errors.New("use archive verify, restore, or prepare-rescue with --archive ARCHIVE and --identity-file FILE; extraction also needs --destination NEWDIR; prepare-rescue accepts --dry-run or --json")
		}
		if dryRun && jsonReport {
			return errors.New("use --dry-run for preview JSON or --json for successful preparation JSON, not both")
		}
		provided := false
		f.Visit(func(option *flag.Flag) { provided = provided || option.Name == "expected-sha256" })
		if (provided || args[0] == "prepare-rescue") && *expected == "" {
			return errors.New("expected SHA-256 must not be empty")
		}
		key, err := readAgeKey(*identityFile, true)
		if err != nil {
			return err
		}
		return checkEncrypted(ctx, *input, destination, limits, key, *expected, args[0], dryRun, jsonReport, out)
	default:
		return errors.New("expected archive create, verify, restore, check-stack, or prepare-rescue")
	}
}

func openRegular(path string, private bool) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || private && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("expected a regular file; private inputs must not be accessible to other users")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open input file")
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.Join(errors.New("input file changed while opening"), f.Close())
	}
	return f, nil
}

func readBounded(path string, private bool, limit int64) ([]byte, error) {
	f, err := openRegular(path, private)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return nil, errors.New("could not read input file")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("input file exceeds its size limit")
	}
	return data, nil
}

func readAgeKey(path string, private bool) (string, error) {
	data, err := readBounded(path, private, 4096)
	if err != nil {
		return "", err
	}
	var key string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key != "" {
			return "", errors.New("expected exactly one age ML-KEM-768 + X25519 key")
		}
		key = line
	}
	if key == "" {
		return "", errors.New("age key file is empty")
	}
	return key, nil
}

func checkEncrypted(ctx context.Context, input string, destination *string, limits backup.Limits, identity, expected, operation string, dryRun, jsonReport bool, out io.Writer) (resultErr error) {
	f, err := openRegular(input, false)
	if err != nil {
		return err
	}
	defer func() {
		if err := f.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close encrypted archive: %w", err))
		}
	}()
	if destination == nil {
		if _, err := backup.VerifyEncryptedDigest(cancelReader{ctx, f}, limits, identity, expected); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "Encrypted archive verified")
		return err
	}
	if dryRun {
		manifest, err := backup.PreviewPangolinRescue(ctx, cancelReader{ctx, f}, *destination, limits, identity, expected)
		if err != nil {
			return err
		}
		return writeRescueSummary(out, manifest, expected, false)
	}
	if operation == "prepare-rescue" {
		manifest, err := backup.PreparePangolinRescue(ctx, cancelReader{ctx, f}, *destination, limits, identity, expected)
		if err != nil {
			return err
		}
		if jsonReport {
			return writeRescueSummary(out, manifest, expected, true)
		}
		_, err = fmt.Fprintln(out, "Rescue directory prepared: archive identity, Compose files, and Pangolin SQLite checked. No service was started.")
		return err
	}
	manifest, err := backup.RestoreEncryptedDigest(cancelReader{ctx, f}, *destination, limits, identity, expected)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "Encrypted archive restored into the new directory"); err != nil {
		return err
	}
	return restoreOwnerNote(out, manifest, *destination, os.Geteuid())
}

// restoreOwnerNote tells the operator what a full-stack restore needs before
// it can run: root must own it, because Gerbil can't read a key another user
// owns. It suggests one narrow chown of the new folder, not a wider mode.
func restoreOwnerNote(out io.Writer, manifest backup.Manifest, destination string, euid int) error {
	if euid == 0 || !slices.ContainsFunc(manifest.Entries, func(e backup.Entry) bool { return e.Path == "docker-compose.yml" }) {
		return nil
	}
	_, err := fmt.Fprintf(out, "The restored files belong to user %d and only that user can read them. "+
		"Pangolin's containers run as root, and Gerbil can't read a key another user owns. Before you start this folder as a stack, make root its owner:\n"+
		"  sudo chown -R 0:0 -- %s\n"+
		"Then check it as root with: sudo pangolin-backup archive check-stack --stack %s\n"+
		"(or run archive check-stack through Docker with --user 0:0, as the README shows)\n", euid, shellQuote(destination), shellQuote(destination))
	return err
}

// shellQuote quotes a path for a command the operator copies.
func shellQuote(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// checkStack reports whether a restored Pangolin folder can start as a stack.
func checkStack(args []string, out io.Writer) error {
	f := flagsFor("archive check-stack")
	stack := f.String("stack", "", "restored Pangolin folder")
	owner := f.Uint("owner", 0, "numeric user that must own every file (default root)")
	jsonReport := f.Bool("json", false, "print the report as JSON")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *stack == "" || *owner > math.MaxUint32 {
		return errors.New("use archive check-stack --stack DIR, with --owner UID if the stack runs as another user and --json for a report")
	}
	report, err := backup.CheckStackOwner(*stack, uint32(*owner))
	if err != nil {
		return err
	}
	if *jsonReport {
		if err := json.NewEncoder(out).Encode(report); err != nil {
			return err
		}
	} else if report.Ready {
		_, err := fmt.Fprintf(out, "Ready: user %d owns every file, nothing is writable by others, and the only links are CrowdSec's stock links.\n", *owner)
		return err
	} else {
		var b strings.Builder
		fmt.Fprintln(&b, "Not ready to start as a stack:")
		for _, item := range []struct {
			label string
			paths []string
		}{{fmt.Sprintf("not owned by user %d", *owner), report.WrongOwner}, {"writable by group or others", report.Writable}, {"links or special files", report.Unsafe}} {
			if len(item.paths) > 0 {
				fmt.Fprintf(&b, "  %s: %s\n", item.label, strings.Join(item.paths, ", "))
			}
		}
		if report.More > 0 {
			fmt.Fprintf(&b, "  and %d more\n", report.More)
		}
		if len(report.WrongOwner) > 0 || report.More > 0 {
			fmt.Fprintf(&b, "Fix the owner with: sudo chown -R %d:%d -- %s\n", *owner, *owner, shellQuote(*stack))
		}
		if len(report.Writable) > 0 {
			fmt.Fprintf(&b, "Remove write access for others with: sudo chmod -R go-w -- %s\n", shellQuote(*stack))
		}
		if len(report.Unsafe) > 0 {
			fmt.Fprintln(&b, "Remove the links or special files, which a backup never contains. A backup keeps only CrowdSec's stock links in config/crowdsec.")
		}
		if _, err := io.WriteString(out, b.String()); err != nil {
			return err
		}
	}
	if !report.Ready {
		return errors.New("the restored folder is not ready to start as a stack")
	}
	return nil
}

// writeRescueSummary reports only bundle identity and counts. It never
// discloses local destinations or file names, or attests to service startup.
func writeRescueSummary(out io.Writer, manifest backup.Manifest, expected string, prepared bool) error {
	var files int
	var bytes int64
	for _, entry := range manifest.Entries {
		if !entry.Directory && entry.Link == "" {
			files++
			bytes += entry.Size
		}
	}
	return json.NewEncoder(out).Encode(struct {
		DryRun              bool   `json:"dryRun"`
		CiphertextSHA256    string `json:"ciphertextSHA256"`
		BundleFiles         int    `json:"bundleFiles"`
		BundleBytes         int64  `json:"bundleBytes"`
		DestinationAbsent   bool   `json:"destinationAbsent"`
		DestinationPrepared bool   `json:"destinationPrepared"`
	}{DryRun: !prepared, CiphertextSHA256: expected, BundleFiles: files, BundleBytes: bytes,
		DestinationAbsent: !prepared, DestinationPrepared: prepared})
}

func hostPreflight(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("host-preflight")
	address := f.String("address", "", "numeric IP and SSH port")
	user := f.String("user", "", "dedicated SSH user")
	pin := f.String("host-key", "", "pinned SHA256 host key fingerprint")
	privateKeyFile := f.String("key-file", "", "private SSH identity file")
	project := f.String("project", "", "expected enrolled project")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *address == "" || *user == "" || *pin == "" || *privateKeyFile == "" || !controller.ValidProject(*project) {
		return errors.New("use host-preflight --address IP:PORT --user USER --host-key SHA256:PIN --key-file FILE --project NAME")
	}
	key, err := readBounded(*privateKeyFile, true, 32<<10)
	if err != nil {
		return err
	}
	defer clear(key)
	report, err := hostssh.Preflight(ctx, hostssh.Config{
		Address: *address, User: *user, HostKeyFingerprint: *pin, PrivateKey: key, Timeout: 10 * time.Second,
	})
	if err != nil {
		return err
	}
	if report.Project != *project {
		return errors.New("connected host reports a different enrolled project")
	}
	return json.NewEncoder(out).Encode(report)
}

type cancelReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
