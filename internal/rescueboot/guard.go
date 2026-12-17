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
	for _, client := range []string{"guard-denied", "guard-unlisted"} {
		if _, err := compose(ctx, 8*time.Second, bytes.NewReader(ca), "exec", "-T", client, "sh", "-ec",
			"umask 077; cat > /tmp/pabu-guard-ca.pem"); err != nil {
			return errors.New("could not stage the trusted CA in an isolated guard client")
		}
	}
	return nil
}

func verifyGuard(ctx context.Context, compose composeCall, origin, pin, marker string) error {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Hostname() == "" {
		return errors.New("guard requires the verified HTTPS origin")
	}
	dial := parsed.Hostname() + ":8443:guard:8443"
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
	if err := awaitNewtMarker(ctx, []byte(marker), func(ctx context.Context) ([]byte, error) {
		return call(ctx, "guard-unlisted", false)
	}); err != nil {
		return errors.New("the isolated guard did not serve the correct marker to the unlisted client")
	}
	denied, err := call(ctx, "guard-denied", true)
	if err != nil || string(denied) != "403" {
		return errors.New("the isolated guard did not deny the archived banned client")
	}
	return nil
}
