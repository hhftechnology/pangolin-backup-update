package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/controller"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
)

func command(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected archive or host-preflight command")
	}
	switch args[0] {
	case "archive":
		return archiveCommand(ctx, args[1:], out)
	case "host-preflight":
		return hostPreflight(ctx, args[1:], out)
	default:
		return errors.New("expected archive or host-preflight command")
	}
}

func flagsFor(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func archiveCommand(ctx context.Context, args []string, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("expected archive create, verify, or restore")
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
		if err := writeEncrypted(ctx, *directory, *output, limits, key); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "Encrypted archive created")
		return err
	case "verify", "restore":
		f := flagsFor("archive " + args[0])
		input := f.String("archive", "", "encrypted backup file")
		identityFile := f.String("identity-file", "", "private age ML-KEM-768 + X25519 recovery identity file")
		var destination *string
		if args[0] == "restore" {
			destination = f.String("destination", "", "new directory; must not already exist")
		}
		if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || *input == "" || *identityFile == "" || (destination != nil && *destination == "") {
			return errors.New("use archive verify --archive ARCHIVE --identity-file FILE, or archive restore with --destination NEWDIR")
		}
		key, err := readAgeKey(*identityFile, true)
		if err != nil {
			return err
		}
		return checkEncrypted(ctx, *input, destination, limits, key, out)
	default:
		return errors.New("expected archive create, verify, or restore")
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

func writeEncrypted(ctx context.Context, stage, output string, limits backup.Limits, recipient string) (resultErr error) {
	stage, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return errors.New("could not resolve staged directory")
	}
	stage, err = filepath.Abs(stage)
	if err != nil {
		return errors.New("could not resolve staged directory")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil {
		return errors.New("encrypted archive parent must already exist")
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return errors.New("could not resolve encrypted archive parent")
	}
	rel, err := filepath.Rel(stage, parent)
	if err != nil {
		return errors.New("could not check encrypted archive location")
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("archive must be outside its own staging directory")
	}
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return errors.New("archive destination must be in a trusted non-group-writable directory")
	}
	tmp, err := os.CreateTemp(parent, ".pabu-archive-")
	if err != nil {
		return fmt.Errorf("create archive stage: %w", err)
	}
	defer func() {
		if err := os.Remove(tmp.Name()); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove archive stage: %w", err))
		}
	}()
	_, writeErr := backup.CreateEncrypted(cancelWriter{ctx, tmp}, stage, limits, recipient)
	if writeErr != nil {
		return errors.Join(writeErr, tmp.Close())
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("commit encrypted bytes: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(parent, filepath.Base(output))
	if err := os.Link(tmp.Name(), target); err != nil {
		return fmt.Errorf("publish new encrypted file without overwriting: %w", err)
	}
	dir, err := os.Open(parent)
	if err != nil {
		return fmt.Errorf("archive exists but parent could not be opened for sync: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return fmt.Errorf("archive exists but parent sync failed: %w", err)
	}
	return nil
}

func checkEncrypted(ctx context.Context, input string, destination *string, limits backup.Limits, identity string, out io.Writer) (resultErr error) {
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
		if _, err := backup.VerifyEncrypted(cancelReader{ctx, f}, limits, identity); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "Encrypted archive verified")
		return err
	}
	if _, err := backup.RestoreEncrypted(cancelReader{ctx, f}, *destination, limits, identity); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Encrypted archive restored into the new directory")
	return err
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

type cancelWriter struct {
	ctx    context.Context
	writer io.Writer
}

func (w cancelWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.writer.Write(p)
}
