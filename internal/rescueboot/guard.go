package rescueboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

const crowdSecBouncerArchiveSHA256 = "159b617a2a7d79d1325a20b2a91b73583c5ed1ba7cc437ea1a92f8d213532fd6"
const crowdSecBouncerArchiveRoot = "crowdsec-bouncer-traefik-plugin-b0431e2e530cadd629583288909b462c8a6e9669"

func stagePinnedBouncer(content []byte, project string) (resultErr error) {
	if len(content) == 0 || len(content) > 16<<20 {
		return errors.New("expected the bounded pinned CrowdSec bouncer archive")
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != crowdSecBouncerArchiveSHA256 {
		return errors.New("the supplied CrowdSec bouncer archive does not match the pinned SHA-256")
	}
	reader, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return errors.New("could not open the pinned CrowdSec bouncer archive")
	}
	defer func() { resultErr = errors.Join(resultErr, reader.Close()) }()
	dest := filepath.Join(project, "guard-plugin")
	if err := os.Mkdir(dest, 0700); err != nil {
		return fmt.Errorf("create private bouncer directory: %w", err)
	}
	return extractGuardTar(dest, tar.NewReader(io.LimitReader(reader, 64<<20)))
}

func extractGuardTar(dest string, stream *tar.Reader) error {
	prefix := crowdSecBouncerArchiveRoot + "/"
	count := 0
	for {
		header, err := stream.Next()
		if errors.Is(err, io.EOF) {
			if count == 0 {
				return errors.New("the pinned bouncer archive has no regular files")
			}
			return nil
		}
		if err != nil {
			return errors.New("could not read the pinned bouncer archive")
		}
		if header.Typeflag == tar.TypeXGlobalHeader ||
			(header.Typeflag == tar.TypeDir && strings.TrimSuffix(header.Name, "/") == crowdSecBouncerArchiveRoot) {
			continue
		}
		name := strings.TrimSuffix(header.Name, "/")
		rel, ok := strings.CutPrefix(name, prefix)
		if !ok || !fs.ValidPath(rel) || rel == "." || len(rel) > 255 || path.Clean(rel) != rel || count >= 6000 {
			return errors.New("the pinned bouncer archive contains an unsupported path")
		}
		local := filepath.Join(dest, filepath.FromSlash(rel))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(local, 0700); err != nil {
				return fmt.Errorf("prepare private bouncer directory: %w", err)
			}
		case tar.TypeReg:
			if header.Size < 0 || header.Size > 4<<20 {
				return errors.New("the pinned bouncer archive contains an oversized entry")
			}
			if err := os.MkdirAll(filepath.Dir(local), 0700); err != nil {
				return fmt.Errorf("prepare bouncer file directory: %w", err)
			}
			f, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return fmt.Errorf("create private bouncer file: %w", err)
			}
			_, err = io.CopyN(f, stream, header.Size)
			if err := errors.Join(err, f.Close()); err != nil {
				return fmt.Errorf("copy pinned bouncer file: %w", err)
			}
			count++
		default:
			return errors.New("the pinned bouncer archive contains an unsupported file type")
		}
	}
}

func stageGuardInputs(ctx context.Context, compose composeCall, ca []byte, key string) error {
	if _, err := compose(ctx, 8*time.Second, strings.NewReader(key), "exec", "-T", "guard", "sh", "-ec",
		"umask 077; cat > /tmp/pabu-bouncer.pending; mv /tmp/pabu-bouncer.pending /tmp/pabu-bouncer-key"); err != nil {
		return errors.New("could not stage the original bouncer key in the isolated guard")
	}
	for _, client := range []string{"guard-denied", "guard-unlisted", "guard-control"} {
		if _, err := compose(ctx, 8*time.Second, bytes.NewReader(ca), "exec", "-T", client, "sh", "-ec",
			"umask 077; cat > /tmp/pabu-guard-ca.pem"); err != nil {
			return errors.New("could not stage the trusted CA in an isolated guard client")
		}
	}
	return nil
}

type guardProbe func(context.Context, string, bool) ([]byte, error)

func verifyGuard(ctx context.Context, compose composeCall, origin, pin, marker string) error {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Hostname() == "" {
		return errors.New("guard requires the verified HTTPS origin")
	}
	dial := parsed.Hostname() + ":" + backup.RescueOriginPort(origin) + ":guard:8443"
	call := func(ctx context.Context, client string, statusOnly bool) ([]byte, error) {
		args := []string{"exec", "-T", client, "curl", "-qsS", "--max-time", "3", "--max-filesize", "4096",
			"--noproxy", "*", "--cacert", "/tmp/pabu-guard-ca.pem", "--pinnedpubkey", pin, "--connect-to", dial}
		if statusOnly {
			args = append(args, "-o", "/dev/null", "-w", "%{http_code}")
		} else {
			args = append(args, "--fail")
		}
		return compose(ctx, 8*time.Second, nil, append(args, origin+backup.RescueMarkerPath)...)
	}
	return verifyGuardLifecycle(ctx, compose, call, marker)
}

// All writes below target fixed addresses in a generated, internal-only
// rehearsal and run against its private temporary database. None can target
// the restored source, an operator-selected container, or the original vault.
func verifyGuardLifecycle(ctx context.Context, compose composeCall, call guardProbe, marker string) error {
	await := func(client, want string, status bool) error {
		bounded, cancel := context.WithTimeout(ctx, 18*time.Second)
		defer cancel()
		return awaitNewtMarker(bounded, []byte(want), func(ctx context.Context) ([]byte, error) {
			return call(ctx, client, status)
		})
	}
	exact := func(client, want string, status bool) bool {
		got, err := call(ctx, client, status)
		return err == nil && string(got) == want
	}
	if err := await("guard-unlisted", marker, false); err != nil || !exact("guard-control", marker, false) {
		return errors.New("the isolated guard did not serve the marker to both unlisted clients")
	}
	if !exact("guard-denied", "403", true) {
		return errors.New("the isolated guard did not deny the archived banned client")
	}
	run := func(args ...string) error {
		_, err := compose(ctx, 8*time.Second, nil, args...)
		return err
	}
	// Stock LAPI-only startup intentionally does not load archived agent
	// credentials. Enroll a fresh temporary loopback agent in the copied DB
	// so cscli can write test decisions without the original agent credential.
	if err := run("exec", "-T", "crowdsec", "sh", "-ec",
		"umask 077; cscli machines add --auto --url http://127.0.0.1:8080/ --file /etc/crowdsec/local_api_credentials.yaml"); err != nil {
		return errors.New("could not enroll the temporary local decision writer")
	}
	if err := run("exec", "-T", "crowdsec", "cscli", "decisions", "add", "--ip", backup.RescueGuardUnlistedIP, "--duration", "3m"); err != nil {
		return errors.New("could not add a fresh ban in the disposable CrowdSec database")
	}
	if err := await("guard-unlisted", "403", true); err != nil || !exact("guard-control", marker, false) {
		return errors.New("the guard did not enforce the fresh ban while still allowing the control client")
	}
	if err := run("exec", "-T", "crowdsec", "cscli", "decisions", "delete", "--ip", backup.RescueGuardUnlistedIP); err != nil {
		return errors.New("could not remove the temporary ban in the disposable CrowdSec database")
	}
	if err := await("guard-unlisted", marker, false); err != nil || !exact("guard-denied", "403", true) {
		return errors.New("the guard did not retract only the fresh ban")
	}
	pausedErr := run("pause", "crowdsec")
	var staleErr error
	if pausedErr == nil {
		staleErr = await("guard-control", "403", true)
	}
	// Always unpause, even when the enclosing rehearsal expired. Leaving a
	// paused service behind can prevent Compose from cleaning up the project.
	cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, resumedErr := compose(cleanup, 7*time.Second, nil, "unpause", "crowdsec")
	if pausedErr != nil {
		return errors.New("could not pause the isolated CrowdSec API for the stale-stream check")
	}
	if resumedErr != nil {
		return errors.New("could not resume the isolated CrowdSec API")
	}
	if staleErr != nil {
		return errors.New("the guard did not fail closed when the isolated decision stream became stale")
	}
	if err := await("guard-control", marker, false); err != nil || !exact("guard-denied", "403", true) {
		return errors.New("the guard did not recover control traffic while preserving the original ban")
	}
	return nil
}
