package rescueboot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

const Image = backup.PangolinRescueImage
const previousImage = "docker.io/fosrl/pangolin:1.28.2@sha256:3f6f057c912f0527c5082e415749e633b3e32f0135233acaa4ab703d6885610f"
const maxOutput = 16 << 10

var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Report struct {
	ArchiveSHA256  string `json:"archiveSHA256"`
	Image          string `json:"image"`
	SetupComplete  bool   `json:"setupComplete"`
	AccountPresent bool   `json:"accountPresent"`
}

// Run proves standalone Pangolin boot against a disposable copy of the
// restored database. It never boots restored Compose or other services.
func Run(ctx context.Context, input io.Reader, identity, archiveDigest, accountDigest string) (Report, error) {
	return boot(ctx, input, identity, archiveDigest, accountDigest, Image)
}

func boot(ctx context.Context, input io.Reader, identity, archiveDigest, accountDigest, image string) (_ Report, resultErr error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		return Report{}, errors.New("isolated boot proof requires Linux amd64 and a non-root operator with access to a disposable local Docker engine")
	}
	if !digestPattern.MatchString(archiveDigest) || !digestPattern.MatchString(accountDigest) {
		return Report{}, errors.New("trusted archive and account ID SHA-256 values are required")
	}
	docker, err := rescueDocker()
	if err != nil {
		return Report{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	work, err := os.MkdirTemp("/tmp", "pabu-rescue-boot-")
	if err != nil {
		return Report{}, fmt.Errorf("create private boot workspace: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(work)) }()
	prepared := filepath.Join(work, "prepared")
	if _, err := backup.PreparePangolinRescue(ctx, input, prepared, backup.Limits{MaxBytes: 64 << 20, MaxFiles: 1000}, identity, archiveDigest); err != nil {
		return Report{}, err
	}
	config := filepath.Join(work, "config")
	database, err := stageConfig(prepared, config)
	if err != nil {
		return Report{}, err
	}
	return bootConfig(ctx, docker, work, config, database, archiveDigest, accountDigest, image)
}

func bootConfig(ctx context.Context, docker, work, config, database, archiveDigest, accountDigest, image string) (_ Report, resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	if err := checkAccount(ctx, database, accountDigest); err != nil {
		return Report{}, err
	}
	engine := localDocker{bin: docker, conf: filepath.Join(work, "docker")}
	if err := os.MkdirAll(engine.conf, 0700); err != nil {
		return Report{}, fmt.Errorf("create private Docker CLI configuration: %w", err)
	}
	name := "pabu-boot-" + strings.ToLower(rand.Text())
	created := false
	defer func() { resultErr = errors.Join(resultErr, engine.clean(name, created)) }()
	if _, err := engine.call(ctx, createArgs(name, config, fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid()), image)...); err != nil {
		return Report{}, errors.New("could not create the isolated container from the locally pinned Pangolin image")
	}
	created = true
	if _, err := engine.call(ctx, "start", name); err != nil {
		return Report{}, errors.New("could not start the isolated Pangolin container")
	}
	if err := engine.waitForSetup(ctx, name); err != nil {
		return Report{}, err
	}
	if _, err := engine.call(ctx, "stop", "--time", "6", name); err != nil {
		return Report{}, errors.New("could not stop the isolated Pangolin container for its final database check")
	}
	if err := checkAccount(ctx, database, accountDigest); err != nil {
		return Report{}, err
	}
	return Report{ArchiveSHA256: archiveDigest, Image: image, SetupComplete: true, AccountPresent: true}, nil
}

func createArgs(name, config, uid, image string) []string {
	return []string{
		"create", "--name", name, "--label", "org.hhf.pabu.rescue-owner=" + name,
		"--pull=never", "--platform=linux/amd64", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges=true",
		"--user", uid, "--log-driver=none", "--pids-limit=256", "--memory=1536m",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,mode=1777,size=64m",
		"--mount", "type=bind,source=" + config + ",target=/app/config",
		"--env", "HOME=/tmp", "--env", "NEXT_TELEMETRY_DISABLED=1", image,
	}
}

func stageConfig(prepared, config string) (string, error) {
	if err := os.MkdirAll(filepath.Join(config, "db"), 0700); err != nil {
		return "", fmt.Errorf("create disposable boot config: %w", err)
	}
	database := filepath.Join(config, "db", "db.sqlite")
	if err := copySQLiteSnapshot(filepath.Join(prepared, "config", "db", "db.sqlite"), database); err != nil {
		return "", fmt.Errorf("select the restored SQLite database: %w", err)
	}
	secret := sha256.Sum256([]byte(rand.Text()))
	body := `gerbil:
  base_endpoint: "relay.boot.invalid"
app:
  dashboard_url: "https://pangolin.boot.invalid"
  telemetry:
    anonymous_usage: false
domains:
  fixture:
    base_domain: "boot.invalid"
server:
  secret: "` + hex.EncodeToString(secret[:]) + `"
flags:
  require_email_verification: false
`
	if err := os.WriteFile(filepath.Join(config, "config.yml"), []byte(body), 0600); err != nil {
		return "", fmt.Errorf("write disposable standalone config: %w", err)
	}
	return database, nil
}

func copySQLiteSnapshot(source, destination string) (resultErr error) {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, in.Close()) }()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, out.Close()) }()
	const limit = 64 << 20
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err == nil && n > limit {
		return errors.New("SQLite snapshot exceeds the rehearsal copy limit")
	}
	return err
}

func checkAccount(ctx context.Context, database, expected string) (resultErr error) {
	uri := url.URL{Scheme: "file", Path: database, RawQuery: "mode=ro&_pragma=trusted_schema%28OFF%29"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return errors.New("could not open the restored Pangolin database")
	}
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	rows, err := db.QueryContext(ctx, `SELECT id FROM "user" WHERE length(id) BETWEEN 1 AND 128 LIMIT 100001`)
	if err != nil {
		return errors.New("could not read account identity from the restored Pangolin database")
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for i := 0; rows.Next(); i++ {
		if i >= 100000 {
			return errors.New("restored account check exceeded its row budget")
		}
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.New("could not read a restored account identity")
		}
		sum := sha256.Sum256([]byte(id))
		if hex.EncodeToString(sum[:]) == expected {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return errors.New("restored account lookup did not complete")
	}
	return errors.New("the expected preexisting account was not found in the restored database")
}

type localDocker struct{ bin, conf string }

func (e localDocker) call(ctx context.Context, args ...string) ([]byte, error) {
	return e.callInput(ctx, 9*time.Second, nil, args...)
}

func (e localDocker) callInput(ctx context.Context, deadline time.Duration, input io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	args = append([]string{"--config", e.conf, "--host=unix:///var/run/docker.sock"}, args...)
	cmd := exec.CommandContext(ctx, e.bin, args...)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{"HOME=" + e.conf, "PATH=/usr/bin:/bin", "LANG=C"}
	var out cappedOutput
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, &out, io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.overflow {
		return nil, errors.New("isolated Docker command exceeded its response limit")
	}
	return out.data, nil
}

type cappedOutput struct {
	data     []byte
	overflow bool
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	w.overflow = w.overflow || len(p) > maxOutput-len(w.data)
	w.data = append(w.data, p[:min(len(p), maxOutput-len(w.data))]...)
	return len(p), nil
}

func (e localDocker) clean(name string, created bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	label, err := e.call(ctx, "inspect", "--type=container", "--format", `{{ index .Config.Labels "org.hhf.pabu.rescue-owner" }}`, name)
	if err != nil || strings.TrimSpace(string(label)) != name {
		if created {
			return fmt.Errorf("could not confirm cleanup ownership for isolated container %s", name)
		}
		return nil
	}
	if _, err := e.call(ctx, "rm", "--force", "--volumes", name); err != nil {
		return fmt.Errorf("could not clean up owned isolated container %s", name)
	}
	return nil
}

func (e localDocker) waitForSetup(ctx context.Context, name string) error {
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for {
		health, err := e.call(ctx, "exec", name, "curl", "-qfsS", "--max-time", "3", "--noproxy", "*", "http://127.0.0.1:3000/api/v1/")
		var h struct {
			Message string `json:"message"`
		}
		if err == nil && json.Unmarshal(health, &h) == nil && h.Message == "Healthy" {
			setup, err := e.call(ctx, "exec", name, "curl", "-qfsS", "--max-time", "3", "--noproxy", "*", "http://127.0.0.1:3000/api/v1/auth/initial-setup-complete")
			var state struct {
				Success bool `json:"success"`
				Data    struct {
					Complete bool `json:"complete"`
				} `json:"data"`
			}
			if err == nil && json.Unmarshal(setup, &state) == nil && state.Success && state.Data.Complete {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("isolated Pangolin did not report healthy and setup complete before the deadline")
		case <-tick.C:
		}
	}
}
