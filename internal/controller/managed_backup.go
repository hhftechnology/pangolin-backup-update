package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

type backupTransport func(context.Context, *remoteSource, string, io.Writer) error

type remoteSource struct {
	transport                       backupTransport
	Host                            state.Host
	ID, Recipient, PrivateKey, Time string
}

func (b *remoteSource) scopeID() string {
	return fmt.Sprintf("ssh-%x", sha256.Sum256([]byte(fmt.Sprint(b.Host))))[:42]
}

func (m *Managed) checkSource(parent context.Context, in workerChange) (*remoteSource, error) {
	h, err := m.db.Host(parent, in.HostID)
	addr, ipErr := netip.ParseAddr(h.IP)
	if err != nil || ipErr != nil || !publicAddress(addr) || h.Revision != in.HostRevision || h.Role == "destination" {
		return nil, errors.New("select a current public source VPS profile with a verified host fingerprint")
	}
	if backup.ValidateRecipient(in.Recipient) != nil {
		return nil, errors.New("provide a public hybrid age recipient")
	}
	if in.Time != "" {
		if _, err := NewBackupSchedule(BackupScheduleOptions{Time: in.Time, Timezone: "UTC"}); err != nil {
			return nil, errors.New("select a valid daily time in UTC")
		}
	}
	if in.PrivateKey == "" && m.config.Backup != nil && m.config.Backup.Host == h {
		in.PrivateKey = m.config.Backup.PrivateKey
	}
	if _, err := ssh.ParsePrivateKey([]byte(in.PrivateKey)); err != nil {
		return nil, errors.New("choose a valid, unencrypted SSH private key for this VPS")
	}
	var nonce [10]byte
	rand.Read(nonce[:])
	b := &remoteSource{transport: m.opts.backupTransport, Host: h, ID: "vps-" + hex.EncodeToString(nonce[:]), Recipient: in.Recipient, PrivateKey: in.PrivateKey, Time: in.Time}
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	var result strings.Builder
	if err := b.run(ctx, probeSQLite, &boundedSnapshot{dst: &result, left: 16}); err != nil || result.String() != "ready\n" {
		return nil, errors.New("could not verify the host, SSH login or readable Pangolin SQLite database. Check the SSH fingerprint, permissions and Python 3")
	}
	return b, nil
}

// All paths and commands are fixed. The remote SQLite online backup API
// includes committed WAL entries without stopping the live server.
const probeSQLite = `python3 -I - <<'PY'
import os,sqlite3
p='/opt/pangolin/config/db/db.sqlite'
assert os.path.realpath(p)==p and os.path.isfile(p)
db=sqlite3.connect('file:'+p+'?mode=ro',uri=True,timeout=2)
assert db.execute('pragma page_count').fetchone()[0]>0
print('ready')
PY`
const snapshotSQLite = `python3 -I - <<'PY'
import os,sqlite3,tempfile,sys,shutil,time
p='/opt/pangolin/config/db/db.sqlite'
if os.path.realpath(p)!=p or not os.path.isfile(p): raise ValueError()
src=sqlite3.connect('file:'+p+'?mode=ro',uri=True,timeout=3)
end=time.monotonic()+24
size=src.execute('pragma page_size').fetchone()[0]
def check(code,left,total):
 if time.monotonic()>end or total*size>67108864: raise ValueError()
with tempfile.TemporaryDirectory() as work:
 f=work+'/snapshot'
 dst=sqlite3.connect(f)
 src.backup(dst,pages=256,progress=check)
 dst.close()
 with open(f,'rb') as data: shutil.copyfileobj(data,sys.stdout.buffer)
PY`

type boundedSnapshot struct {
	dst  io.Writer
	left int64
}

func (b *boundedSnapshot) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		return 0, errors.New("snapshot exceeded size limit")
	}
	n, err := b.dst.Write(p)
	b.left -= int64(n)
	return n, err
}
func (b *remoteSource) run(ctx context.Context, command string, out io.Writer) error {
	if b.transport != nil {
		return b.transport(ctx, b, command, out)
	}
	signer, err := ssh.ParsePrivateKey([]byte(b.PrivateKey))
	if err != nil {
		return err
	}
	target := net.JoinHostPort(b.Host.IP, strconv.Itoa(int(b.Host.SSHPort)))
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		return err
	}
	defer func() { _ = raw.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	alg := ssh.SupportedAlgorithms()
	conn, ch, req, err := ssh.NewClientConn(raw, target, &ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		User:   b.Host.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: alg.HostKeys,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != b.Host.HostKeyFingerprint {
				return errors.New("unexpected host identity")
			}
			return nil
		}})
	if err != nil {
		return err
	}
	c := ssh.NewClient(conn, ch, req)
	defer func() { _ = c.Close() }()
	s, err := c.NewSession()
	if err != nil {
		return err
	}
	s.Stdout = out
	return s.Run(command)
}

func (b *remoteSource) capture(ctx context.Context, store inventoryStore, stage string, limit int64) error {
	release, ok := beginHostOperation()
	if !ok {
		return errors.New("host operation busy")
	}
	defer release()
	h, err := store.Host(ctx, b.Host.ID)
	if err != nil || h != b.Host {
		return errors.New("VPS enrollment changed")
	}
	dir := filepath.Join(stage, "config", "db")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "db.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = b.run(ctx, snapshotSQLite, &boundedSnapshot{dst: f, left: limit})
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return backup.VerifyManagedSQLite(ctx, path)
}
