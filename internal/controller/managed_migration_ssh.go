package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type moveSSH struct{ *ssh.Client }

// dialMove opens the pinned SSH session for a move. Tests replace it to reach
// in-process hosts.
var dialMove = connectMove

func connectMove(ctx context.Context, h state.Host, signer ssh.Signer) (moveSSH, error) {
	addr := net.JoinHostPort(h.IP, strconv.Itoa(int(h.SSHPort)))
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return moveSSH{}, err
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	alg := ssh.SupportedAlgorithms()
	c, ch, req, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		User:   h.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: alg.HostKeys,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if ssh.FingerprintSHA256(k) != h.HostKeyFingerprint {
				return errors.New("SSH identity changed")
			}
			return nil
		},
	})
	if err != nil {
		_ = conn.Close()
		return moveSSH{}, err
	}
	_ = conn.SetDeadline(time.Time{})
	return moveSSH{ssh.NewClient(c, ch, req)}, nil
}

type moveHost interface {
	run(string, io.Reader, io.Writer) error
}

func (h moveSSH) run(script string, in io.Reader, out io.Writer) error {
	s, err := h.NewSession()
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	s.Stdin = in
	s.Stdout = out
	// Scripts are fixed constants. No inventory or request data is interpolated.
	return s.Run("sudo -n bash -euo pipefail -c '" + strings.ReplaceAll("umask 077\n"+script, "'", "'\"'\"'") + "'")
}

const (
	sourceCheck = `cd /opt/pangolin
test "$(pwd -P)" = /opt/pangolin
test ! -e /opt/.pabu-source && test ! -L /opt/.pabu-source || exit 1
docker compose config --format json | python3 -I -c '
import json,sys,os
p=json.load(sys.stdin)
s=p["services"]
if p["name"]!="pangolin" or not {"pangolin","gerbil","traefik"}<=set(s) or any(p.get(k) for k in ("volumes","secrets","configs")): sys.exit(1)
for v in s.values():
 if v.get("build") or v.get("volumes_from") or v.get("profiles"): sys.exit(1)
 for m in v.get("volumes",[]):
  if m["type"]!="bind" or not (m["source"]=="/var/run/docker.sock" or os.path.realpath(m["source"]).startswith("/opt/pangolin/")): sys.exit(1)
'
test "$(docker compose config --services | sort)" = "$(docker compose ps --status running --services | sort)"
special=$(find . ! -type d ! -type f -print -quit)
test -z "$special"
n=$(du -sb . | cut -f1)
test "$(df -B1 --output=avail /opt | tail -1)" -gt "$((n*2+1073741824))"
echo "$n"`
	destinationCheck = `cd /opt
test "$(pwd -P)" = /opt
for p in pangolin .pabu-stage; do test ! -e "$p"; test ! -L "$p"; done
docker compose version >/dev/null
existing=$(docker ps -aq --filter label=com.docker.compose.project=pangolin)
test -z "$existing"
ports=$(ss -Hlnut 'sport = :80 or sport = :443 or sport = :51820 or sport = :21820')
test -z "$ports"
df -B1 --output=avail /opt | tail -1`
	sourceStopped = `cd /opt/pangolin
ids=$(docker compose ps -aq)
test -n "$ids"
for id in $ids; do
  test "$(docker inspect -f '{{.State.Status}}' "$id")" = exited
done`
	stopSource = `cd /opt/pangolin
docker compose stop --timeout 60
` + sourceStopped
	backupSource = `cd /opt
mkdir -m700 .pabu-source
tar --numeric-owner --acls --xattrs -cf .pabu-source/stack.tar pangolin
cd .pabu-source
sha256sum stack.tar | cut -d" " -f1`
	readBackup    = `cat /opt/.pabu-source/stack.tar`
	receiveBackup = `cd /opt
mkdir -m700 .pabu-stage
cd .pabu-stage
cat > stack.tar
sha256sum stack.tar | cut -d" " -f1`
	installBackup = `cd /opt/.pabu-stage
tar --numeric-owner --acls --xattrs -xf stack.tar
tar --numeric-owner --acls --xattrs -df stack.tar
test ! -L pangolin
test -d pangolin
mv -nT pangolin /opt/pangolin
test ! -e pangolin
cd /opt/pangolin
docker compose config -q`
	startDestination = `cd /opt/pangolin
docker compose up -d --wait --wait-timeout 180`
	restartSource = `cd /opt/pangolin
docker compose start --wait --wait-timeout 180`
)

type moveBuffer struct{ bytes.Buffer }

func (b *moveBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 256 {
		return 0, errors.New("unexpected remote output")
	}
	return b.Buffer.Write(p)
}

func measureMove(h moveHost, command string) int64 {
	var b moveBuffer
	if h.run(command, nil, &b) != nil {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(b.String()), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func copyMove(src, dst moveHost) bool {
	var from, to moveBuffer
	if src.run(backupSource, nil, &from) != nil || !isRetentionDigest(strings.TrimSpace(from.String())) {
		return false
	}
	pipe, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := src.run(readBackup, nil, out)
		_ = out.CloseWithError(err)
		done <- err
	}()
	err := dst.run(receiveBackup, pipe, &to)
	_ = pipe.Close()
	return <-done == nil && err == nil && from.String() == to.String() && dst.run(installBackup, nil, nil) == nil
}
