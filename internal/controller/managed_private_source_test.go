package controller

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestEnrolledSourceMatchesManagedUpdate(t *testing.T) {
	pin := "SHA256:" + strings.Repeat("B", 42) + "E"
	other := "SHA256:" + strings.Repeat("C", 42) + "E"
	lab := state.Host{IP: "10.246.88.5", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin, CredentialRef: "lab"}
	enrollments := map[string]enrollment{
		"lab":     {Address: "10.246.88.5:22", SSHUser: "pabu", HostKeyFingerprint: pin},
		"tailnet": {Address: "100.101.102.103:2222", SSHUser: "pabu", HostKeyFingerprint: pin},
	}
	with := func(edit func(*state.Host)) state.Host { h := lab; edit(&h); return h }
	for name, c := range map[string]struct {
		host state.Host
		want bool
	}{
		"enrolled private":        {lab, true},
		"enrolled tailnet":        {state.Host{IP: "100.101.102.103", SSHPort: 2222, SSHUser: "pabu", HostKeyFingerprint: pin, CredentialRef: "tailnet"}, true},
		"public, no reference":    {state.Host{IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin}, true},
		"public, unknown ref":     {state.Host{IP: "1.1.1.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin, CredentialRef: "nope"}, false},
		"private, no enrollment":  {with(func(h *state.Host) { h.CredentialRef = "" }), false},
		"changed host key":        {with(func(h *state.Host) { h.HostKeyFingerprint = other }), false},
		"changed user":            {with(func(h *state.Host) { h.SSHUser = "admin" }), false},
		"changed port":            {with(func(h *state.Host) { h.SSHPort = 2200 }), false},
		"another private address": {with(func(h *state.Host) { h.IP = "10.246.88.9" }), false},
		"other enrollment's ref":  {with(func(h *state.Host) { h.CredentialRef = "tailnet" }), false},
		"loopback":                {with(func(h *state.Host) { h.IP = "127.0.0.1" }), false},
		"link-local":              {with(func(h *state.Host) { h.IP = "169.254.1.1" }), false},
		"cloud metadata":          {with(func(h *state.Host) { h.IP = "169.254.169.254" }), false},
		"unspecified":             {with(func(h *state.Host) { h.IP = "0.0.0.0" }), false},
		"not an address":          {with(func(h *state.Host) { h.IP = "lab.internal" }), false},
		"no port":                 {with(func(h *state.Host) { h.SSHPort = 0 }), false},
		"invalid fingerprint":     {with(func(h *state.Host) { h.HostKeyFingerprint = "MD5:aa" }), false},
	} {
		if got := enrolledSource(c.host, enrollments); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
	// A loopback or metadata enrollment can't be configured at all.
	for _, raw := range []string{
		`{"x":{"address":"127.0.0.1:22","sshUser":"pabu","hostKeyFingerprint":"` + pin + `"}}`,
		`{"x":{"address":"169.254.169.254:22","sshUser":"pabu","hostKeyFingerprint":"` + pin + `"}}`,
		`{"x":{"address":"10.0.0.1:22","sshUser":"pabu","hostKeyFingerprint":"` + pin + `"},"y":{"address":"10.0.0.1:22","sshUser":"pabu","hostKeyFingerprint":"` + pin + `"}}`,
	} {
		if _, err := parseEnrollments(raw); err == nil {
			t.Errorf("accepted enrollment %s", raw)
		}
	}
}

func TestPrivateBackupSourceNeedsExactEnrollment(t *testing.T) {
	pin := "SHA256:" + strings.Repeat("B", 42) + "E"
	f := newManagedFixture(t, func(o *ManagedOptions) {
		o.Inventory.EnrollmentsJSON = `{"lab":{"address":"10.246.88.5:22","sshUser":"pabu","hostKeyFingerprint":"` + pin + `"}}`
		o.backupTransport = func(_ context.Context, _ *remoteSource, cmd string, w io.Writer) error {
			switch {
			case isStackFiles(cmd):
				return writeStackFiles(w)
			case cmd == hostcheck.Command():
				_, err := io.WriteString(w, readyHostFacts)
				return err
			case cmd == probeSQLite:
				_, err := io.WriteString(w, "ready\n")
				return err
			}
			return errors.New("unexpected command")
		}
	})
	ctx := t.Context()
	lab, err := f.db.PutHost(ctx, state.Host{Name: "Lab", Role: "source", IP: "10.246.88.5", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin, CredentialRef: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	stray, err := f.db.PutHost(ctx, state.Host{Name: "Stray", Role: "source", IP: "10.246.88.9", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: pin})
	if err != nil {
		t.Fatal(err)
	}
	server := newFakeSSH(t, probeAnswer(readyHostFacts))
	recipient := generateRecoveryRecipient(t, f)
	in := workerChange{HostID: lab.ID, HostRevision: lab.Revision, PrivateKey: server.clientPEM, Recipient: recipient}
	b, err := f.m.checkSource(ctx, in)
	if err != nil {
		t.Fatalf("enrolled private source refused: %v", err)
	}
	in.HostID, in.HostRevision = stray.ID, stray.Revision
	if _, err := f.m.checkSource(ctx, in); err == nil || !strings.Contains(err.Error(), "PABU_SSH_ENROLLMENTS") {
		t.Fatalf("unapproved private address accepted: %v", err)
	}
	// Each capture checks the enrollment again, so a later change stops it.
	b.enrollments = map[string]enrollment{}
	if err := b.capture(ctx, f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), 1<<20); err == nil || !strings.Contains(err.Error(), "enrollment changed") {
		t.Fatalf("capture ran without its enrollment: %v", err)
	}
	b.enrollments = f.m.enrollments
	lab.HostKeyFingerprint = "SHA256:" + strings.Repeat("D", 42) + "E"
	if _, err := f.db.PutHost(ctx, lab); err != nil {
		t.Fatal(err)
	}
	if err := b.capture(ctx, f.db, f.m.jobs, filepath.Join(t.TempDir(), "stage"), 1<<20); err == nil || !strings.Contains(err.Error(), "enrollment changed") {
		t.Fatalf("capture ran after the host key changed: %v", err)
	}
}

func TestManagedRefusesBadEnrollments(t *testing.T) {
	f := newManagedFixture(t, nil)
	f.opts.Inventory.EnrollmentsJSON = "{"
	if _, err := NewManaged(t.Context(), nil, Overview{}, "", "", f.db, f.opts); err == nil {
		t.Fatal("bad PABU_SSH_ENROLLMENTS accepted")
	}
}

func generateRecoveryRecipient(t *testing.T, f *managedFixture) string {
	t.Helper()
	raw := f.call("POST", "managed/recovery-key", workerChange{Revision: f.m.revision, Action: "generate"}, 200)
	i := strings.Index(raw, `"recipient":"`)
	if i < 0 {
		i = strings.Index(raw, `"Recipient":"`)
	}
	if i < 0 {
		t.Fatalf("no recipient in %s", raw)
	}
	rest := raw[i+len(`"recipient":"`):]
	return rest[:strings.IndexByte(rest, '"')]
}
