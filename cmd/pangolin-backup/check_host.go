package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
)

// checkHostResult is what check-host prints for the guided installer, which
// runs it in the controller's own Docker network before it trusts a host.
type checkHostResult struct {
	OK            bool   `json:"ok"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message"`
	HelperVersion string `json:"helperVersion,omitempty"`
}

// checkHost signs in with the pinned host key and the enrolled key, and asks
// pabu-host for its release. It changes nothing on either machine.
func checkHost(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("check-host")
	address := f.String("address", "", "numeric IP and SSH port")
	user := f.String("user", "", "dedicated SSH user")
	pin := f.String("host-key", "", "pinned SHA256 host key fingerprint")
	keyFile := f.String("key-file", "", "private SSH identity file")
	want := f.String("want-version", "", "release pabu-host must report")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *address == "" || *user == "" || *pin == "" || *keyFile == "" || *want == "" {
		return errors.New("use check-host --address IP:PORT --user USER --host-key SHA256:PIN --key-file FILE --want-version VERSION")
	}
	file, err := openRegular(*keyFile, false)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil || info.Mode().Perm()&0o007 != 0 {
		return errors.Join(errors.New("the SSH key file must not be readable by other users"), file.Close())
	}
	key, readErr := io.ReadAll(io.LimitReader(file, 16<<10+1))
	if err := errors.Join(readErr, file.Close()); err != nil || len(key) > 16<<10 {
		return errors.New("could not read the SSH key file")
	}
	defer clear(key)
	version, err := hostssh.HelperVersion(ctx, hostssh.Config{
		Address: *address, User: *user, HostKeyFingerprint: *pin, PrivateKey: key, Timeout: 20 * time.Second,
	})
	result := describeHostCheck(*address, *user, *pin, *want, version, err)
	if encodeErr := json.NewEncoder(out).Encode(result); encodeErr != nil {
		return encodeErr
	}
	if !result.OK {
		return errors.New(result.Message)
	}
	return nil
}

// describeHostCheck says which part of the check failed, in words an
// operator can act on. Transport details stay out: they can hold untrusted text.
func describeHostCheck(address, user, pin, want, version string, err error) checkHostResult {
	switch {
	case errors.Is(err, hostssh.ErrConfig):
		return checkHostResult{Reason: "config", Message: "The saved address, user, fingerprint or key is not valid."}
	case errors.Is(err, hostssh.ErrHostKey):
		return checkHostResult{Reason: "host_key", Message: "The SSH server at " + address + " has a different host key than " + pin + ". Nothing was trusted."}
	case errors.Is(err, hostssh.ErrUnreachable):
		return checkHostResult{Reason: "unreachable", Message: "The controller's network could not reach SSH at " + address + "."}
	case errors.Is(err, context.DeadlineExceeded):
		return checkHostResult{Reason: "timeout", Message: "SSH at " + address + " did not finish answering in time."}
	case errors.Is(err, hostssh.ErrConnection):
		return checkHostResult{Reason: "sign_in", Message: "SSH at " + address + " did not accept this controller's key for " + user + "."}
	case errors.Is(err, hostssh.ErrNoHelperVersion):
		return checkHostResult{Reason: "helper", Message: "Signed in, but pabu-host on that VPS did not report its release, so it is older than " + want + " or missing."}
	case err != nil:
		return checkHostResult{Reason: "failed", Message: "The SSH check of " + address + " did not finish."}
	case version != want:
		return checkHostResult{Reason: "helper", HelperVersion: version, Message: "pabu-host on that VPS is " + version + ", not " + want + "."}
	}
	return checkHostResult{OK: true, HelperVersion: version, Message: "Signed in with the pinned host key; pabu-host is " + version + "."}
}
