package rescueboot

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuardArchiveRejectsUnpinnedAndUnsafeEntries(t *testing.T) {
	if err := stagePinnedBouncer([]byte("not the approved plugin"), t.TempDir()); err == nil {
		t.Fatal("accepted unpinned code")
	}
	for _, entry := range []tar.Header{
		{Name: crowdSecBouncerArchiveRoot + "/../outside", Typeflag: tar.TypeReg},
		{Name: crowdSecBouncerArchiveRoot + "/linked", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: crowdSecBouncerArchiveRoot + "/hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
	} {
		var body bytes.Buffer
		w := tar.NewWriter(&body)
		if err := w.WriteHeader(&entry); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := extractGuardTar(dir, tar.NewReader(&body)); err == nil {
			t.Fatal("accepted unexpected source archive entry")
		}
		if _, err := os.Lstat(filepath.Join(dir, "linked")); !os.IsNotExist(err) {
			t.Fatal("wrote an unexpected link")
		}
	}
}

func TestGuardLifecycleUsesOnlyDisposableCommands(t *testing.T) {
	const marker = "tunnel-marker"
	var actions []string
	var fresh, paused bool
	compose := func(_ context.Context, _ time.Duration, _ io.Reader, args ...string) ([]byte, error) {
		action := strings.Join(args, " ")
		actions = append(actions, action)
		switch action {
		case "exec -T crowdsec sh -ec umask 077; cscli machines add --auto --url http://127.0.0.1:8080/ --file /etc/crowdsec/local_api_credentials.yaml":
		case "exec -T crowdsec cscli decisions add --ip 172.29.237.5 --duration 3m":
			fresh = true
		case "exec -T crowdsec cscli decisions delete --ip 172.29.237.5":
			fresh = false
		case "pause crowdsec":
			paused = true
		case "unpause crowdsec":
			paused = false
		default:
			t.Fatalf("unexpected isolated command: %q", action)
		}
		return nil, nil
	}
	probe := func(_ context.Context, client string, status bool) ([]byte, error) {
		if paused || client == "guard-denied" || (fresh && client == "guard-unlisted") {
			if status {
				return []byte("403"), nil
			}
			return nil, errors.New("HTTP 403")
		}
		return []byte(marker), nil
	}
	if err := verifyGuardLifecycle(t.Context(), compose, probe, marker); err != nil {
		t.Fatal(err)
	}
	if len(actions) != 5 || fresh || paused {
		t.Fatalf("fixture ended in an unsafe or unverified state: %v", actions)
	}
}

func TestGuardUnpausesOnStaleCheckCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attemptedResume bool
	compose := func(ctx context.Context, _ time.Duration, _ io.Reader, args ...string) ([]byte, error) {
		switch args[0] {
		case "pause":
			cancel()
		case "unpause":
			attemptedResume = ctx.Err() == nil
		}
		return nil, nil
	}
	probe := func(_ context.Context, client string, status bool) ([]byte, error) {
		if client == "guard-denied" || (client == "guard-unlisted" && status) {
			return []byte("403"), nil
		}
		return []byte("marker"), nil
	}
	if err := verifyGuardLifecycle(ctx, compose, probe, "marker"); err == nil || !attemptedResume {
		t.Fatalf("canceled stale check did not fail and unpause: %v", err)
	}
}
