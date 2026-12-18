package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
	"golang.org/x/crypto/ssh"
)

type upgradeRequest struct {
	HostID       int64  `json:"hostId"`
	Revision     int64  `json:"revision"`
	Fingerprint  string `json:"fingerprint"`
	Installed    string `json:"installed"`
	Target       string `json:"target"`
	Confirmation string `json:"confirmation"`
	PrivateKey   string `json:"privateKey"`
}

type upgradeStatus struct {
	State     string    `json:"state"`
	HostID    int64     `json:"hostId"`
	Host      string    `json:"host"`
	Installed string    `json:"installed"`
	Target    string    `json:"target"`
	Backup    string    `json:"backup,omitempty"`
	At        time.Time `json:"at"`
}

var lastUpgrade = struct {
	sync.Mutex
	status upgradeStatus
}{status: upgradeStatus{State: "idle"}}

func publishUpgrade(s upgradeStatus) {
	lastUpgrade.Lock()
	defer lastUpgrade.Unlock()
	lastUpgrade.status = s
}

func (e *inventoryEndpoints) managedUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	lastUpgrade.Lock()
	result := lastUpgrade.status
	lastUpgrade.Unlock()
	respondJSON(w, http.StatusOK, result)
}

func (e *inventoryEndpoints) applyManagedUpgrade(w http.ResponseWriter, r *http.Request) {
	if e.settings.readOnly || !e.settings.acceptsPrivateNotificationSetup(r) {
		problem(w, http.StatusForbidden, "Use the private controller origin with write access")
		return
	}
	var in upgradeRequest
	if !decodeInventory(w, r, &in) {
		return
	}
	if !validID(in.HostID) || in.Revision <= 0 || !upstream.ValidInstalled(in.Installed) || !upstream.ValidInstalled(in.Target) {
		problem(w, 400, "Select a saved VPS and enter two stable versions")
		return
	}
	release, ok := beginHostOperation()
	if !ok {
		problem(w, 409, "Another host operation is running")
		return
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	host, err := e.db.Host(r.Context(), in.HostID)
	ip, parseErr := netip.ParseAddr(host.IP)
	enrolled, found := e.enrollments[host.CredentialRef]
	if err != nil || parseErr != nil || !allowedSSHAddress(ip) || host.SSHPort == 0 ||
		host.Revision != in.Revision || host.Role == "destination" || !hostssh.ValidUser(host.SSHUser) ||
		!hostssh.ValidFingerprint(host.HostKeyFingerprint) || host.HostKeyFingerprint != in.Fingerprint ||
		((host.CredentialRef != "" || !publicAddress(ip)) && (!found || !enrolled.matches(host, ip))) ||
		in.Confirmation != "UPDATE "+host.IP+" TO "+in.Target {
		problem(w, 409, "Review the saved source VPS, host fingerprint and exact confirmation again")
		return
	}
	signer, err := ssh.ParsePrivateKey([]byte(in.PrivateKey))
	in.PrivateKey = ""
	if err != nil {
		problem(w, 400, "Choose an unencrypted OpenSSH private key for the saved SSH user")
		return
	}
	s := upgradeStatus{State: "running", HostID: host.ID, Host: host.IP, Target: strings.TrimPrefix(in.Target, "v"), At: time.Now().UTC()}
	installed := strings.TrimPrefix(in.Installed, "v")
	peer := enrollment{Address: netip.AddrPortFrom(ip, host.SSHPort).String(), SSHUser: host.SSHUser, HostKeyFingerprint: host.HostKeyFingerprint}
	publishUpgrade(s)
	started = true
	go func(s upgradeStatus) {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		report, err := upstream.Check(ctx, installed)
		if err != nil || !approvedUpgrade(report, installed, s.Target) {
			s.State = "release_rejected"
		} else {
			s.Backup = "pabu-" + rand.Text()
			s.State = runUpgrade(ctx, peer, signer, installed, s.Target, s.Backup)
			if s.State == "updated" {
				s.Installed = s.Target
			}
		}
		s.At = time.Now().UTC()
		publishUpgrade(s)
	}(s)
	respondJSON(w, http.StatusAccepted, s)
}

func approvedUpgrade(report upstream.Report, installed, target string) bool {
	return report.Status == upstream.UpdateAvailable && report.SameMajor && report.Installed == installed && report.Latest == target && upstream.ValidInstalled(target)
}

//go:embed managed_upgrade.py
var upgradeScript string

func runUpgrade(ctx context.Context, peer enrollment, signer ssh.Signer, installed, target, id string) string {
	raw, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", peer.Address)
	if err != nil {
		return "connection_failed"
	}
	defer func() { _ = raw.Close() }()
	if raw.SetDeadline(time.Now().Add(20*time.Second)) != nil {
		return "connection_failed"
	}
	alg := ssh.SupportedAlgorithms()
	conn, channels, requests, err := ssh.NewClientConn(raw, peer.Address, &ssh.ClientConfig{
		Config:            ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		HostKeyAlgorithms: alg.HostKeys, User: peer.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if ssh.FingerprintSHA256(k) != peer.HostKeyFingerprint {
				return hostssh.ErrHostKey
			}
			return nil
		},
	})
	if err != nil {
		return "connection_failed"
	}
	client := ssh.NewClient(conn, channels, requests)
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		return "connection_failed"
	}
	deadline, _ := ctx.Deadline()
	if raw.SetDeadline(deadline) != nil {
		return "connection_failed"
	}
	// The command never includes request input. Only normalized numeric tags
	// and a server-generated base32 identifier enter the script.
	session.Stdin = strings.NewReader("old, target, job = '" + installed + "', '" + target + "', '" + id + "'\n" + upgradeScript)
	// Only the fixed script's exit status is accepted. Discard diagnostics.
	var receipt bytes.Buffer
	session.Stdout = &upgradeReceipt{buf: &receipt}
	err = session.Run("python3 -I -")
	if receipt.String() != id+"\n" {
		return "unknown"
	}
	if err == nil {
		return "updated"
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitStatus() {
		case 20:
			return "preflight_failed"
		case 21:
			return "backup_failed"
		case 22:
			return "rolled_back"
		case 23:
			return "rollback_failed"
		}
	}
	return "unknown"
}

type upgradeReceipt struct{ buf *bytes.Buffer }

func (w *upgradeReceipt) Write(p []byte) (int, error) {
	if len(p)+w.buf.Len() > 64 {
		return 0, io.ErrShortWrite
	}
	return w.buf.Write(p)
}
